package auth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/chordpli/tmula/server/internal/domain"
)

// SignupFunc registers one account and returns its credential. It is injected
// so the bootstrap provider is independent of any concrete signup transport. An error
// with a method MadeAccount() domain.Credential tells that the target has made an account
// all the same, with what is known of it.
type SignupFunc func(ctx context.Context, userIndex int) (domain.Credential, error)

// TeardownFunc deletes one account, which has the same userIndex as in Acquire and the
// credential of its sign-up. If the run has not made it for sure, see
// domain.Credential.Made, it must keep its hands off anything that may be somebody's, and
// return an error.
type TeardownFunc func(ctx context.Context, userIndex int, cred domain.Credential) error

// signupCall tracks one in-flight signup so concurrent Acquire calls for the
// same user share a single signup instead of all serializing on one lock.
type signupCall struct {
	done chan struct{}
	cred domain.Credential
	err  error
}

// BootstrapSignupProvider provisions an account per virtual user by running a
// signup up front, caching the result so each user keeps a stable identity.
type BootstrapSignupProvider struct {
	signup   SignupFunc
	teardown TeardownFunc
	mu       sync.Mutex
	cache    map[int]domain.Credential
	inflight map[int]*signupCall
	// stranded are the accounts that nobody uses, but that have to be deleted like the others:
	// those of sign-ups that went wrong after the target had made one, and those that could
	// not be deleted yet.
	stranded []account
	// shared are the ids that more than one sign-up had at the same time, see disown.
	shared map[string]bool
}

// account is one that a sign-up has made.
type account struct {
	index int
	cred  domain.Credential
}

// NewBootstrapSignupProvider builds a provider that signs up accounts on demand.
func NewBootstrapSignupProvider(signup SignupFunc) (*BootstrapSignupProvider, error) {
	if signup == nil {
		return nil, fmt.Errorf("auth: bootstrap provider needs a signup function")
	}
	return &BootstrapSignupProvider{
		signup:   signup,
		cache:    make(map[int]domain.Credential),
		inflight: make(map[int]*signupCall),
		shared:   make(map[string]bool),
	}, nil
}

// Acquire returns the credential for userIndex, signing up (once) if needed.
// The signup runs without holding the lock, so different users sign up in
// parallel and concurrent callers for the same user share one signup. A failed
// signup is not cached, so it can be retried.
func (b *BootstrapSignupProvider) Acquire(ctx context.Context, userIndex int) (domain.Credential, error) {
	b.mu.Lock()
	if c, ok := b.cache[userIndex]; ok {
		b.mu.Unlock()
		return c, nil
	}
	if call, ok := b.inflight[userIndex]; ok {
		b.mu.Unlock()
		<-call.done
		return call.cred, call.err
	}
	call := &signupCall{done: make(chan struct{})}
	b.inflight[userIndex] = call
	b.mu.Unlock()

	cred, err := b.signup(ctx, userIndex)

	b.mu.Lock()
	if err != nil {
		call.err = err
		var made interface{ MadeAccount() domain.Credential }
		if errors.As(err, &made) {
			b.stranded = append(b.stranded, account{index: userIndex, cred: made.MadeAccount()})
		}
	} else {
		cred = b.reclaim(userIndex, cred)
		call.cred = cred
		b.cache[userIndex] = cred
	}
	delete(b.inflight, userIndex)
	b.mu.Unlock()
	close(call.done)
	return call.cred, call.err
}

// reclaim looks whether a visitor has got the account of an earlier try that went wrong.
// The server then says that it was there before, but the run has made it. The caller holds
// b.mu.
func (b *BootstrapSignupProvider) reclaim(userIndex int, cred domain.Credential) domain.Credential {
	b.stranded = slices.DeleteFunc(b.stranded, func(a account) bool {
		known := a.cred.Subject != "" && cred.Subject != ""
		same := a.index == userIndex && a.cred.Visitor == cred.Visitor &&
			(known && a.cred.Subject == cred.Subject || !known && !cred.Made)
		if same {
			cred.Subject = cmp.Or(cred.Subject, a.cred.Subject)
			cred.Made, cred.Unsure = cred.Made || a.cred.Made, cred.Unsure || a.cred.Unsure
		}
		return same
	})
	return cred
}

// Prewarm runs the bootstrap signup phase for n users ahead of the run.
func (b *BootstrapSignupProvider) Prewarm(ctx context.Context, n int) error {
	for i := 0; i < n; i++ {
		if _, err := b.Acquire(ctx, i); err != nil {
			return err
		}
	}
	return nil
}

// SetTeardown installs what deletes an account again. It is set once, before anybody
// signs up. Without it Teardown leaves every account where it is.
func (b *BootstrapSignupProvider) SetTeardown(teardown TeardownFunc) {
	b.teardown = teardown
}

// Accounts is how many accounts there are to look after when the run is over.
func (b *BootstrapSignupProvider) Accounts() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.cache) + len(b.stranded)
}

// Cleanup is what became of the accounts of a run.
type Cleanup struct {
	// Made is how many the run has made. Left are those of them that are still there, and
	// Why says what went wrong with the first one.
	Made int
	Left []domain.Credential
	Why  error
	// Found are those that were there before, or may have been. They are left alone, whoever
	// they belong to.
	Found []domain.Credential
	// Unsure is how many sign-ups went wrong in such a way that there may be an account.
	Unsure int
}

// disown gives up the accounts that several sign-ups say they have made. At most one of them
// has, and more likely it was there before: everybody signed in as the same person, or the
// answer names somebody else. Whoever comes with that id later on hasn't made it either. The
// caller holds b.mu.
func (b *BootstrapSignupProvider) disown(all []account) {
	made := make(map[string]int)
	who := func(a account) string { return cmp.Or(a.cred.Subject, a.cred.Secret) }
	for _, a := range all {
		if a.cred.Made && who(a) != "" {
			made[who(a)]++
			b.shared[who(a)] = b.shared[who(a)] || made[who(a)] > 1
		}
	}
	for i, a := range all {
		all[i].cred.Made = a.cred.Made && !b.shared[who(a)]
	}
}

// Teardown deletes the accounts of the run, atOnce at a time, and forgets those that are gone, so
// that nothing is deleted twice. One that can't be deleted does not save the others, and the next
// Teardown tries it again. gone hears of every one that is out of the way.
func (b *BootstrapSignupProvider) Teardown(ctx context.Context, atOnce int, gone func()) Cleanup {
	b.mu.Lock()
	all := b.stranded
	for i, cred := range b.cache {
		all = append(all, account{index: i, cred: cred})
	}
	b.cache, b.stranded = make(map[int]domain.Credential), nil
	b.disown(all)
	b.mu.Unlock()
	if b.teardown == nil {
		return Cleanup{}
	}
	slices.SortFunc(all, func(x, y account) int { return x.index - y.index })

	var out Cleanup
	var mu sync.Mutex
	var wg sync.WaitGroup
	turn := make(chan struct{}, max(atOnce, 1))
	for _, a := range all {
		turn <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-turn; wg.Done() }()
			err := b.teardown(ctx, a.index, a.cred)
			if err != nil {
				var in interface{ LetIn() string }
				if errors.As(err, &in) {
					a.cred.Others = cmp.Or(a.cred.Others, in.LetIn())
				}
				b.mu.Lock()
				b.stranded = append(b.stranded, a)
				b.mu.Unlock()
			}
			mu.Lock()
			defer mu.Unlock()
			if a.cred.Made {
				out.Made++
			}
			switch {
			case err == nil:
				gone()
			case a.cred.Made:
				slog.Error("an account made for the run is still there", "userIndex", a.index, "subject", a.cred.Subject, "err", err)
				out.Left = append(out.Left, a.cred)
				out.Why = cmp.Or(out.Why, err)
			case a.cred.Unsure:
				out.Unsure++
			default:
				out.Found = append(out.Found, a.cred)
			}
		}()
	}
	wg.Wait()
	return out
}
