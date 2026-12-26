package load

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/engine"
)

// SignupFlow is the compiled standalone signup flow a bootstrap-signup pool
// provisions accounts from: a graph, its templates, the entry node, and the
// response captures that become the minted credential. The orchestrator compiles a
// declarative domain.SignupFlow (raw steps + a capture mapping) into this value
// ABOVE the load runner and hands it to NewSignupRunner — the same compile-high /
// run-low direction the main run path and the login transport use. It carries no
// secret: the token is captured at run time from the live signup response.
//
// SignupRunner lives in package load (not api, like the login transport) on
// purpose: load already owns Render/Send/ExtractVariables, and it imports
// neither auth nor scenariofile, so building the signup walk here introduces no import
// cycle. The orchestrator wires the returned func in
// as auth.ProviderDeps.Signup.
type SignupFlow struct {
	Graph     domain.ScenarioGraph
	Templates map[domain.ID]domain.APITemplate
	Start     domain.ID
	MaxSteps  int
	// TokenVar names the captured variable that becomes the credential's secret. It
	// is OPTIONAL: when empty (and the flow's extract does not yield it), the runner
	// auto-detects the token from the final signup response (body + Set-Cookie) via
	// DetectCredential. An explicit TokenVar is authoritative and always wins.
	TokenVar string
	// SubjectVar names the captured variable that says what the account is called. It is
	// never guessed: accounts are deleted by it, and an answer may name others as well.
	SubjectVar string
}

// signupMaxStepsDefault bounds a signup flow's walk when the flow does not set its
// own — generous enough for a multi-hop signup, small enough to stop a runaway.
const signupMaxStepsDefault = 8

// SignupFunc provisions one account and returns its credential. It mirrors
// auth.SignupFunc (load must not import auth), so the orchestrator can pass the
// value NewSignupRunner returns straight into auth.ProviderDeps.Signup.
type SignupFunc func(ctx context.Context, userIndex int) (domain.Credential, error)

// SignupRetry bounds the idempotent retry of a signup walk. A transient failure
// (429 rate-limited or a 5xx) is retried with exponential backoff up to
// MaxAttempts; a deterministic 409 (account already exists) is treated as success,
// not retried. Every retry still flows through the runner's guard, so the burst
// respects the run's rate cap. The Sleep hook is injectable so tests assert the
// backoff schedule on a virtual clock without real waiting.
type SignupRetry struct {
	// MaxAttempts is the total number of signup attempts (>=1). 1 disables retry.
	MaxAttempts int
	// BaseDelay is the first backoff; each subsequent backoff doubles it up to
	// MaxDelay. Zero defaults to a small base.
	BaseDelay time.Duration
	// MaxDelay caps the per-backoff wait so the schedule does not grow unbounded.
	// Zero defaults to a sane ceiling.
	MaxDelay time.Duration
	// Sleep waits for d or returns false if ctx is cancelled first. Defaults to a
	// real cancellable timer; tests inject a virtual clock.
	Sleep func(ctx context.Context, d time.Duration) bool
}

// signupRetryDefaults fills the zero fields of a SignupRetry with safe values: one
// attempt (no retry) is the default when MaxAttempts is unset, so an un-configured
// signup behaves exactly like the single-walk version.
func (s SignupRetry) withDefaults() SignupRetry {
	if s.MaxAttempts < 1 {
		s.MaxAttempts = 1
	}
	if s.BaseDelay <= 0 {
		s.BaseDelay = 200 * time.Millisecond
	}
	if s.MaxDelay <= 0 {
		s.MaxDelay = 30 * time.Second
	}
	if s.Sleep == nil {
		s.Sleep = sleep // the package-level cancellable real timer
	}
	return s
}

// SignupOption customizes a signup runner.
type SignupOption func(*signupConfig)

type signupConfig struct {
	retry SignupRetry
}

// WithSignupRetry makes the signup runner retry transient failures (429/5xx) with
// bounded, cancellable backoff. Without it a signup is a single walk (a 429/5xx
// fails immediately), preserving the original behavior.
func WithSignupRetry(r SignupRetry) SignupOption {
	return func(c *signupConfig) { c.retry = r }
}

// NewSignupRunner makes a SignupFunc of a sign-up: each call plays it once and returns the
// credential that came of it. The runner must have the run's safety guard, so that the
// sign-up obeys the same allowlist and limits as the visitors.
//
// Every step may use {{.visitor}}, see VisitorVar, and {{.userIndex}}, which counts the
// accounts from 0. The same index always takes the same way. A sign-up that yields no token
// is an error, or the visitor would go on as nobody.
func NewSignupRunner(runner *Runner, flow SignupFlow, baseSeed int64, opts ...SignupOption) (SignupFunc, error) {
	if flow.Start == "" {
		return nil, fmt.Errorf("load: signup flow needs a start node")
	}
	maxSteps := flow.MaxSteps
	if maxSteps <= 0 {
		maxSteps = signupMaxStepsDefault
	}
	cfg := signupConfig{}
	for _, o := range opts {
		o(&cfg)
	}
	retry := cfg.retry.withDefaults()
	// Resolve the flow's node→template map once and reuse it across every signup,
	// mirroring how the main run path and the login transport resolve templates a
	// single time.
	nodeTmpl, err := runner.ResolveNodeTemplates(flow.Graph)
	if err != nil {
		return nil, fmt.Errorf("load: compile signup flow: %w", err)
	}
	fields := signedUpAs(nodeTmpl)

	return func(ctx context.Context, userIndex int) (domain.Credential, error) {
		name := runner.visitorName("signup-" + strconv.Itoa(userIndex))
		if a, arriving := ctx.Value(arrivalKey{}).(arrival); arriving {
			name = a.runner.visitorName(a.visitor) // the same as in the journey that follows
		}
		steps, err := signupSteps(flow, nodeTmpl, maxSteps, baseSeed+int64(userIndex))
		if err != nil {
			return domain.Credential{}, err
		}
		got := signedUp{
			vars: map[string]string{"userIndex": strconv.Itoa(userIndex), VisitorVar: name}, from: make(map[string]whose), jar: newLoginCookies(nil),
			by: runner.newSender(name, flow.TokenVar, fields),
		}
		fail := func(err error) (domain.Credential, error) {
			cred, _ := flow.account(got)
			if !cred.Made && !got.took && !got.unsure {
				return domain.Credential{}, err
			}
			cred.Unsure = !cred.Made
			return domain.Credential{}, madeAnyway{err, cred}
		}
		delay := retry.BaseDelay
		for attempt := 1; ; attempt++ {
			retryable, err := runner.signUp(ctx, steps, &got)
			switch {
			case err == nil:
				cred, source := flow.account(got)
				if cred.Secret == "" {
					_, old := flow.brought(got)
					return fail(NoToken(true, flow.TokenVar, old, got.final.Body))
				}
				if flow.TokenVar == "" {
					// Name where the token was found (a field or a cookie), never the value, so
					// that a sign-up which named none is still visible.
					LogAutoCaptureSource(source)
				}
				return cred, nil
			case ctx.Err() != nil:
				return fail(ctx.Err())
			case !retryable || retry.MaxAttempts == 1:
				// What the target turns down once, it turns down again.
				return fail(domain.TellWhy("signing up failed: ", "가입하지 못했어요. ", err))
			case attempt == retry.MaxAttempts:
				return fail(domain.TellWhy(
					fmt.Sprintf("signing up failed %d times in a row: ", retry.MaxAttempts),
					fmt.Sprintf("%d번 연달아 가입하지 못했어요. ", retry.MaxAttempts), err))
			case !retry.Sleep(ctx, delay):
				return fail(fmt.Errorf("stopped before the next try to sign up: %w", err))
			}
			delay = min(2*delay, retry.MaxDelay)
		}
	}, nil
}

// signedUp is how far a sign-up got.
type signedUp struct {
	vars   map[string]string
	from   map[string]whose // whose account the answer was about that a value came from
	jar    *loginCookies    // what the server had the browser keep
	final  ResponseSnapshot // the last answer the server gave without an error, apart from the token of a form
	last   whose            // and whose account that one was about
	token  string           // the {{.token}} of the steps, if the flow names none, and it was found
	source string           // where that was
	done   int              // the steps that are behind it
	took   bool             // the server took what was sent, so there may be an account now
	whose  whose            // and this is whose it is, as far as anybody knows
	named  bool             // an answer has said what it is called
	signed bool             // or given the token that opens it
	doubt  bool             // the step that went wrong last may have been the one to make it
	unsure bool             // the server may have made one, but did not say so
	by     *sender          // whom the server may take the visitor for by now
}

// whose says whose account something is about. Only ours is ever deleted. A higher one is
// the better reason to keep away.
type whose int

const (
	nobodyKnows   whose = iota
	ours                // it was not there before
	perhapsTheirs       // it goes by a name that is the same in every run, and may be somebody's
	theirs              // the server said that it was there before
)

// account is what a visitor goes on with after a sign-up: what the flow names, and if it
// names no token, what looks like one in the last answer, or in the one before a step that has
// {{.token}} in it. source says where that was found.
//
// What counts is whose the name is by which the account would be deleted, or whose the token
// is if it has no name. That the sign-up has made an account as well proves nothing: a device
// may be new, and the login that follows is one that the whole team uses.
func (f SignupFlow) account(got signedUp) (cred domain.Credential, source string) {
	own, _ := f.brought(got)
	cred = domain.Credential{Secret: got.vars[f.TokenVar], Subject: got.vars[f.SubjectVar], Visitor: got.vars[VisitorVar], Cookies: own.Cookies}
	last := got.last
	if f.TokenVar == "" {
		cred.Secret, _, source = DetectCredentialSource(own.Body, own.SetCookie)
		if got.token != "" {
			cred.Secret, source, last = got.token, got.source, got.from["token"]
		}
		cred.InCookie = FromCookie(source)
	}
	whose := got.whose
	switch {
	case cred.Subject != "":
		whose = got.from[f.SubjectVar]
	case cred.Secret == "":
	case f.TokenVar != "":
		whose = got.from[f.TokenVar]
	default:
		whose = last
	}
	cred.Made = whose == ours && (cred.Subject != "" || !got.doubt)
	cred.Unsure = got.unsure && !cred.Made
	cred.Names, cred.Others = got.by.fields, got.by.others
	return cred, source
}

// brought is what the sign-up has given the visitor, see ResponseSnapshot.Own.
func (f SignupFlow) brought(got signedUp) (own ResponseSnapshot, old string) {
	got.final.Cookies = got.jar.given
	return got.final.Own(slices.Collect(maps.Values(f.Templates))...)
}

// madeAnyway is the error of a sign-up that went wrong after the server had taken it, or
// may have. There is an account now that nobody can use, and somebody has to delete it.
type madeAnyway struct {
	error
	account domain.Credential
}

func (e madeAnyway) Unwrap() error { return e.error }

// MadeAccount is what is known of the account, for auth.SignupFunc.
func (e madeAnyway) MadeAccount() domain.Credential { return e.account }

// signupStep is one request of a sign-up.
type signupStep struct {
	id   domain.ID
	tmpl domain.APITemplate
	// asks says that it only asks for something, or changes what is there. makes says that it
	// can make an account: if all of them ask, one of those does.
	asks, makes bool
	// form says that it only fetches the token of a form, and that is no login. With a key, the
	// answer may be about whoever that belongs to, see hasKey.
	form, key bool
	// who is whom it is about.
	who called
	// names is the variable that takes from the answer what the account is called, and signs the
	// one that takes its token, if any does.
	names, signs string
}

// tells says whose account the answer to a step is about, given how far the sign-up is.
// A name that is the same in every run may be somebody's, whatever the server says, and a new
// one can't be. A step that calls nobody by name is about whoever it has a value of, such as
// a token. If it has none of those either, a 201 (Created) means a new account. It doesn't
// if the step calls somebody what an earlier answer said: that account may be lent.
//
// Looking for the new account proves nothing. Many a server ignores what it doesn't know, and
// answers with everybody. So what it has found has to show the new name.
func (s signupStep) tells(resp Response, got *signedUp) whose {
	of := got.sends(s.tmpl)
	switch {
	case got.whose == theirs:
		return theirs
	case s.who == somebody:
		return perhapsTheirs
	case s.who == newcomer && s.makes:
		return ours
	case of == ours, s.who == nobody && of != nobodyKnows:
		return of
	case s.who == nobody && s.makes && resp.StatusCode == http.StatusCreated:
		return ours
	case s.asks && got.whose == ours && shows(resp.Body, "", got.vars[VisitorVar]):
		return ours
	}
	return nobodyKnows
}

// sends says whose the values are that a request has from the answers so far. What stands in
// the address or in the body says whom it is about. A header only says who asks, which may be
// somebody else: the admin who makes the accounts.
func (got *signedUp) sends(t domain.APITemplate) whose {
	header := domain.APITemplate{Headers: t.Headers}
	t.Headers = nil
	for _, part := range []domain.APITemplate{t, header} {
		is := nobodyKnows
		for name, of := range got.from {
			if uses(part, name) {
				is = max(is, of)
			}
		}
		if is != nobodyKnows {
			return is
		}
	}
	return nobodyKnows
}

// signupSteps are the requests of a sign-up in their order.
func signupSteps(flow SignupFlow, nodeTmpl map[domain.ID]domain.APITemplate, maxSteps int, seed int64) ([]signupStep, error) {
	walker, err := engine.NewWalker(flow.Graph, seed)
	if err != nil {
		return nil, fmt.Errorf("signup build walker: %w", err)
	}
	path, err := walker.Walk(flow.Start, maxSteps)
	if err != nil {
		return nil, fmt.Errorf("signup walk: %w", err)
	}
	var steps []signupStep
	var earlier []domain.APITemplate
	for _, id := range path {
		tmpl, ok := nodeTmpl[id]
		if !ok {
			continue // it sends nothing
		}
		s := signupStep{id: id, tmpl: tmpl, asks: tmpl.Method == http.MethodGet || tmpl.Method == http.MethodPatch}
		s.form = notForLogin(withoutBlanks(tmpl.Path))
		if !SignsUp(tmpl) {
			_, s.key = hasKey(tmpl)
		}
		s.who = about(tmpl, earlier...)
		earlier = append(earlier, tmpl)
		if flow.SubjectVar != "" && tmpl.Extract[flow.SubjectVar] != "" {
			s.names = flow.SubjectVar
		}
		if flow.TokenVar != "" && tmpl.Extract[flow.TokenVar] != "" {
			s.signs = flow.TokenVar
		}
		steps = append(steps, s)
	}
	onlyAsks := !slices.ContainsFunc(steps, func(s signupStep) bool { return !s.asks })
	for i, s := range steps {
		steps[i].makes = onlyAsks || !s.asks
	}
	return steps, nil
}

// signUp sends what is left of a sign-up, and got learns how far that goes. A step that has
// worked is not sent again when a later one fails: the second time, it would make another
// account. Like RunOnceCapture it reports its requests to nobody, but it understands the statuses
// of a sign-up:
//
//   - 2xx: go on with what the step extracts. That there is an account now does not mean
//     that it is ours: many a server answers 200 and hands out the one that was there, see
//     signupStep.tells. So every value it brings is remembered with whose it is.
//   - 409 (Conflict): the account is there already, which is as good. A server may send its
//     token along, or a later step gets one. Such an account is never taken for one of ours,
//     whatever the later steps answer. Once ours is made and has a name, or its token from a
//     step before, a 409 is about something else, such as a team that everybody wants to found.
//   - 429 and 5xx pass, so the caller may try again.
//   - Anything else is final.
//
// retryable means something only when err is not nil.
func (r *Runner) signUp(ctx context.Context, steps []signupStep, got *signedUp) (retryable bool, err error) {
	for ; got.done < len(steps); got.done++ {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		step, tmpl := steps[got.done], steps[got.done].tmpl
		req, err := Render(tmpl, r.baseURL, domain.Credential{}, got.vars)
		if err != nil {
			return false, fmt.Errorf("%s: %w", tmpl.Name(), err)
		}
		req.Jar = got.jar
		// What is on its way is seen through, even if the run is stopped meanwhile: nobody
		// could delete an account whose id never arrived.
		got.doubt = step.makes
		before := len(got.jar.given)
		resp, err := r.signIn(context.WithoutCancel(ctx), step.id, req, true)
		if err != nil {
			got.unsure = got.unsure || step.makes && resp.Sent
			return true, at(tmpl, err)
		}
		there := resp.StatusCode == http.StatusConflict
		elsewhere := got.whose == ours && (got.named || got.signed && step.signs == "")
		now := step.tells(resp, got)
		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			// A 201 may be about a cart as well, so without a new name only the first step counts.
			if step.makes && !got.named && got.whose != ours && got.whose != theirs && (step.who == newcomer || !got.took) {
				got.whose = now
			}
			got.took = got.took || step.makes
		case there && elsewhere:
			now = perhapsTheirs
		case there:
			got.whose, got.took, now = theirs, false, theirs
		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
			// Of these only the 503 says that nothing was done.
			got.unsure = got.unsure || step.makes && resp.StatusCode >= 500 && resp.StatusCode != http.StatusServiceUnavailable
			return true, refused(tmpl, resp)
		default:
			return false, refused(tmpl, resp)
		}
		got.doubt = false
		token := "" // if the flow names none, it is the one in the last answer, or whatever a later step sends
		if next := steps[got.done+1:]; got.by.token == "" && !step.form {
			sends := slices.ContainsFunc(next, func(s signupStep) bool { return uses(s.tmpl, "token") })
			if sends || !slices.ContainsFunc(next, func(s signupStep) bool { return !s.form }) {
				found, _, source := DetectCredentialSource(resp.Body, nil)
				token = found
				if _, taken := got.vars["token"]; found != "" && (!taken || got.token != "") { // a step may call something else so
					got.vars["token"], got.from["token"], got.token, got.source = found, now, found, source
				}
			}
		}
		got.by.saw(tmpl, req, resp.Body, brought{got.jar.news(before), token != ""})
		// The caller may have to look for a token in here. It is a secret: returned, and
		// never logged.
		if !step.form {
			got.final, got.last = ResponseSnapshot{Body: resp.Body, SetCookie: resp.SetCookie}, now
		}
		if len(tmpl.Extract) == 0 {
			continue
		}
		extracted, err := ExtractVariables(resp.Body, tmpl.Extract)
		if there && elsewhere {
			delete(extracted, step.names)
		}
		for name, text := range extracted {
			if name == step.names && text != "" {
				if got.named && text == got.vars[name] {
					continue // the same one again: nothing new is known
				}
				got.named = true
			}
			got.from[name] = now
			if path := tmpl.Extract[name]; now == ours && (inList(path) || step.key && name == step.names) && !shows(resp.Body, path, got.vars[VisitorVar]) {
				got.from[name] = nobodyKnows // it may be the first of all the others, or whoever the key belongs to
			}
		}
		got.signed = got.signed || step.signs != "" && extracted[step.signs] != ""
		maps.Copy(got.vars, extracted) // even if something is missing: it may say which account to delete
		if err != nil && !there {      // a later step may get what a 409 lacks
			return false, at(tmpl, err)
		}
	}
	return false, nil
}
