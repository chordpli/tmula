package auth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

// provisionedProvider returns a bootstrap provider that has made n accounts (indices
// 0..n-1), and deletes them with teardown.
func provisionedProvider(t *testing.T, n int, teardown TeardownFunc) *BootstrapSignupProvider {
	t.Helper()
	signup := func(_ context.Context, i int) (domain.Credential, error) {
		return domain.Credential{Subject: fmt.Sprintf("acct-%d", i), Secret: fmt.Sprintf("tok-%d", i), Made: true}, nil
	}
	b, err := NewBootstrapSignupProvider(signup)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	b.SetTeardown(teardown)
	for i := 0; i < n; i++ {
		if _, err := b.Acquire(context.Background(), i); err != nil {
			t.Fatalf("acquire %d: %v", i, err)
		}
	}
	return b
}

func nobodyListens() {}

// TestTeardownDeprovisionsEveryAccount confirms Teardown walks each cached identity
// through the teardown func exactly once, with the provisioned credential.
func TestTeardownDeprovisionsEveryAccount(t *testing.T) {
	var mu sync.Mutex
	torn := map[int]domain.Credential{}
	b := provisionedProvider(t, 3, func(_ context.Context, idx int, cred domain.Credential) error {
		mu.Lock()
		torn[idx] = cred
		mu.Unlock()
		return nil
	})

	var gone atomic.Int64
	out := b.Teardown(context.Background(), 2, func() { gone.Add(1) })
	if out.Made != 3 || len(out.Left) > 0 || out.Why != nil || gone.Load() != 3 {
		t.Fatalf("teardown: %+v, heard of %d", out, gone.Load())
	}
	if len(torn) != 3 {
		t.Fatalf("torn down %d accounts, want 3", len(torn))
	}
	for i := 0; i < 3; i++ {
		if torn[i].Secret != fmt.Sprintf("tok-%d", i) {
			t.Errorf("account %d torn down with secret %q, want tok-%d", i, torn[i].Secret, i)
		}
	}
}

type cameIn struct{ error }

func (cameIn) LetIn() string { return "POST /admin/login" }

// TestTheNextTryKnowsWhoCameIn: the first try has let an admin in, and the next one has to hear of it.
// What was known before stays.
func TestTheNextTryKnowsWhoCameIn(t *testing.T) {
	heard := map[int][]string{}
	b := provisionedProvider(t, 3, func(_ context.Context, i int, cred domain.Credential) error {
		heard[i] = append(heard[i], cred.Others)
		if i == 0 {
			return errors.New("no")
		}
		return fmt.Errorf("no: %w", cameIn{errors.New("503")})
	})
	b.cache[2] = domain.Credential{Subject: "acct-2", Made: true, Others: "X-Api-Key"}
	for range 2 {
		b.Teardown(context.Background(), 1, nobodyListens)
	}
	want := map[int][]string{0: {"", ""}, 1: {"", "POST /admin/login"}, 2: {"X-Api-Key", "X-Api-Key"}}
	if fmt.Sprint(heard) != fmt.Sprint(want) {
		t.Errorf("heard %v, want %v", heard, want)
	}
}

// TestTeardownIsIdempotent proves a second Teardown is a no-op: the cache is
// cleared by the first, so the teardown func is never called again.
func TestTeardownIsIdempotent(t *testing.T) {
	var calls int
	b := provisionedProvider(t, 2, func(_ context.Context, _ int, _ domain.Credential) error {
		calls++
		return nil
	})
	if out := b.Teardown(context.Background(), 1, nobodyListens); out.Made != 2 || calls != 2 {
		t.Fatalf("first teardown called the func %d times, want 2: %+v", calls, out)
	}
	if out := b.Teardown(context.Background(), 1, nobodyListens); out.Made != 0 || b.Accounts() != 0 {
		t.Fatalf("teardown 2: %+v, %d accounts", out, b.Accounts())
	}
	if calls != 2 {
		t.Errorf("second teardown called the func again (total %d), want it to be a no-op", calls)
	}
}

// TestTeardownContinuesOnPartialFailure: one account can't be deleted. The others are, and
// the one that is left is named.
func TestTeardownContinuesOnPartialFailure(t *testing.T) {
	var mu sync.Mutex
	var attempted []int
	b := provisionedProvider(t, 3, func(_ context.Context, idx int, _ domain.Credential) error {
		mu.Lock()
		attempted = append(attempted, idx)
		mu.Unlock()
		if idx == 1 {
			return fmt.Errorf("DELETE 500")
		}
		return nil
	})

	out := b.Teardown(context.Background(), 1, nobodyListens)
	if out.Made != 3 || len(out.Left) != 1 || out.Left[0].Subject != "acct-1" || out.Why == nil {
		t.Fatalf("acct-1 is still there, got %+v", out)
	}

	mu.Lock()
	sort.Ints(attempted)
	mu.Unlock()
	if len(attempted) != 3 {
		t.Fatalf("teardown attempted %d accounts, want all 3 despite the failure (no abort)", len(attempted))
	}

	// The next time only that one is left to delete.
	var again []domain.ID
	b.SetTeardown(func(_ context.Context, idx int, cred domain.Credential) error {
		again = append(again, domain.ID(fmt.Sprintf("%d %s", idx, cred.Subject)))
		return nil
	})
	if n := b.Accounts(); n != 1 {
		t.Errorf("%d accounts are there, want 1", n)
	}
	out = b.Teardown(context.Background(), 1, nobodyListens)
	if !slices.Equal(again, []domain.ID{"1 acct-1"}) || out.Made != 1 || len(out.Left) > 0 || b.Accounts() != 0 {
		t.Errorf("then %v are deleted: %+v", again, out)
	}
}

// TestTeardownWithoutFuncIsNoop proves a provider with no teardown func leaves the
// accounts alone (--keep-accounts).
func TestTeardownWithoutFuncIsNoop(t *testing.T) {
	b := provisionedProvider(t, 2, nil)
	if out := b.Teardown(context.Background(), 1, nobodyListens); out.Made != 0 || out.Left != nil {
		t.Fatalf("teardown with no func: %+v", out)
	}
}

// TestOnlyWhatTheRunHasMadeCanBeLeft: what was there before is not a leftover of the run,
// and of a sign-up without an answer nobody knows.
func TestOnlyWhatTheRunHasMadeCanBeLeft(t *testing.T) {
	creds := []domain.Credential{
		{Subject: "mine", Made: true}, {Subject: "yours"}, {Subject: "whose", Unsure: true}, {Subject: "gone"},
	}
	b, err := NewBootstrapSignupProvider(func(_ context.Context, i int) (domain.Credential, error) { return creds[i], nil })
	if err != nil {
		t.Fatal(err)
	}
	b.SetTeardown(func(_ context.Context, _ int, cred domain.Credential) error {
		if cred.Subject == "gone" {
			return nil
		}
		return errors.New("no")
	})
	for i := range creds {
		_, _ = b.Acquire(context.Background(), i)
	}
	gone := 0
	out := b.Teardown(context.Background(), 1, func() { gone++ })
	if out.Made != 1 || len(out.Left) != 1 || out.Left[0].Subject != "mine" || len(out.Found) != 1 || out.Unsure != 1 || gone != 1 {
		t.Errorf("%+v, %d gone", out, gone)
	}
}

// TestAnAccountOfSeveralIsNobodys: when several sign-ups say that they have made the same
// account, it was there before, or it is somebody else's. Everybody may have signed in as the
// same person, or the answer names the first of all users.
func TestAnAccountOfSeveralIsNobodys(t *testing.T) {
	type cred = domain.Credential
	for name, c := range map[string]struct {
		creds []cred
		want  []string // those that are deleted
		found int      // and those that are left, because they may be somebody's
	}{
		"each has one": {[]cred{{Subject: "a", Made: true}, {Subject: "b", Made: true}}, []string{"a", "b"}, 0},
		"all the same": {[]cred{{Subject: "a", Made: true}, {Subject: "a", Made: true}, {Subject: "a", Made: true}}, nil, 3},
		"two of them":  {[]cred{{Subject: "a", Made: true}, {Subject: "b", Made: true}, {Subject: "a", Made: true}}, []string{"b"}, 2},
		"the first has made it, the others found it": {
			[]cred{{Subject: "a", Made: true}, {Subject: "a"}, {Subject: "a"}}, []string{"a"}, 2},
		"the same token, and no names":   {[]cred{{Secret: "t", Made: true}, {Secret: "t", Made: true}}, nil, 2},
		"tokens of their own":            {[]cred{{Secret: "t", Made: true}, {Secret: "u", Made: true}}, []string{"t", "u"}, 0},
		"nothing is known but the maker": {[]cred{{Visitor: "kim", Made: true}, {Visitor: "lee", Made: true}}, []string{"kim", "lee"}, 0},
	} {
		b, err := NewBootstrapSignupProvider(func(_ context.Context, i int) (cred, error) { return c.creds[i], nil })
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		b.SetTeardown(func(_ context.Context, _ int, c cred) error {
			if !c.Made {
				return errors.New("not ours")
			}
			got = append(got, cmp.Or(c.Subject, c.Secret, c.Visitor))
			return nil
		})
		for i := range c.creds {
			_, _ = b.Acquire(context.Background(), i)
		}
		out := b.Teardown(context.Background(), 1, nobodyListens)
		if !slices.Equal(got, c.want) || out.Made != len(c.want) || len(out.Found) != c.found || len(out.Left) > 0 {
			t.Errorf("%s: %q deleted, want %q: %+v", name, got, c.want, out)
		}
	}
}

// TestWhatEverybodyGotOnceIsNobodys: the run makes a few accounts and deletes them before all others.
// If they had the same id, somebody who gets it later has not made it either. An id that was free
// again is a different thing.
func TestWhatEverybodyGotOnceIsNobodys(t *testing.T) {
	ids := []string{"7", "7", "8"}
	b, err := NewBootstrapSignupProvider(func(_ context.Context, i int) (domain.Credential, error) {
		return domain.Credential{Subject: ids[i%3], Visitor: fmt.Sprint(i), Made: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	b.SetTeardown(func(_ context.Context, i int, c domain.Credential) error {
		if !c.Made {
			return errors.New("not ours")
		}
		got = append(got, fmt.Sprintf("%s by %d", c.Subject, i))
		return nil
	})
	for _, round := range [][]int{{0, 1, 2}, {3, 5}} {
		for _, i := range round {
			if _, err := b.Acquire(context.Background(), i); err != nil {
				t.Fatal(err)
			}
		}
		b.Teardown(context.Background(), 1, nobodyListens)
	}
	if want := []string{"8 by 2", "8 by 5"}; !slices.Equal(got, want) || b.Accounts() != 3 {
		t.Errorf("%q deleted, want %q, and %d accounts are left alone, want 3", got, want, b.Accounts())
	}
}

type madeAnyway struct{ cred domain.Credential }

func (madeAnyway) Error() string                    { return "no token in the answer" }
func (e madeAnyway) MadeAccount() domain.Credential { return e.cred }

// TestAccountsOfFailedSignUpsAreDeletedToo: the target made an account, and then something
// went wrong. Nobody used it, and nobody deleted it either.
func TestAccountsOfFailedSignUpsAreDeletedToo(t *testing.T) {
	type cred = domain.Credential
	half := func(c cred) error { return fmt.Errorf("signing up failed: %w", madeAnyway{c}) }
	for name, c := range map[string]struct {
		tries []any    // what the sign-ups with one index come to, in their order
		want  []string // the accounts to delete, by their name or else by their visitor
	}{
		"it never works":       {[]any{half(cred{Subject: "a", Made: true})}, []string{"a"}},
		"found again by name":  {[]any{half(cred{Subject: "a", Made: true}), cred{Subject: "a"}}, []string{"a"}},
		"makes another one":    {[]any{half(cred{Subject: "a", Made: true}), cred{Subject: "b", Made: true}}, []string{"a", "b"}},
		"nothing made at once": {[]any{errors.New("503 from the first step"), cred{Subject: "a", Made: true}}, []string{"a"}},
		"nothing at all":       {[]any{errors.New("400")}, nil},
		"found again, it has no name": {
			[]any{half(cred{Visitor: "kim", Made: true}), cred{Visitor: "kim"}}, []string{"kim"}},
		// In three rounds everybody visits under a name of their own.
		"somebody else with the same number": {
			[]any{half(cred{Visitor: "kim", Made: true}), cred{Visitor: "lee", Made: true}}, []string{"kim", "lee"}},
		"somebody else who was there before": {
			[]any{half(cred{Visitor: "kim", Made: true}), cred{Visitor: "lee"}}, []string{"kim", "lee, not ours"}},
		// The first answer never came. The second try finds what the first has made, or not.
		"nobody knows about the first": {
			[]any{half(cred{Visitor: "kim", Unsure: true}), cred{Visitor: "kim", Subject: "a"}}, []string{"a, not ours"}},
	} {
		t.Run(name, func(t *testing.T) {
			next := 0
			b, err := NewBootstrapSignupProvider(func(context.Context, int) (domain.Credential, error) {
				got := c.tries[next]
				next++
				if err, failed := got.(error); failed {
					return cred{}, err
				}
				return got.(cred), nil
			})
			if err != nil {
				t.Fatal(err)
			}
			for range c.tries {
				_, _ = b.Acquire(context.Background(), 0)
			}
			var got []string
			b.SetTeardown(func(_ context.Context, _ int, c domain.Credential) error {
				who := c.Subject
				if who == "" {
					who = c.Visitor
				}
				if !c.Made {
					who += ", not ours"
				}
				got = append(got, who)
				return nil
			})
			if n := b.Accounts(); n != len(c.want) {
				t.Errorf("%d accounts to delete, want %d", n, len(c.want))
			}
			b.Teardown(context.Background(), 1, nobodyListens)
			if sort.Strings(got); !slices.Equal(got, c.want) {
				t.Errorf("deleted %q, want %q", got, c.want)
			}
		})
	}
}
