package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/chordpli/tmula/server/internal/auth"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
	"github.com/chordpli/tmula/server/internal/runspec"
	"github.com/chordpli/tmula/server/internal/safety"
)

// bootstrapMaxConcurrency caps the prewarm provisioning burst regardless of how
// generous the run's rate cap is, so even a high-concurrency run does not slam a
// fragile signup endpoint with thousands of simultaneous registrations. The
// effective prewarm concurrency is min(this, RateCap.MaxConcurrency).
const bootstrapMaxConcurrency = 16

// signupRetryAttempts and signupRetryBaseDelay tune the idempotent provisioning
// retry: a transient 429/5xx is retried a few times with exponential backoff
// starting at the base delay, so a flaky or rate-limited signup endpoint does not
// fail the run on the first hiccup. A deterministic 409 is success and is never
// retried.
const (
	signupRetryAttempts  = 4
	signupRetryBaseDelay = 200 * time.Millisecond
)

// bootstrapAuth bundles the runtime pieces a bootstrap-signup run is driven by: the
// signup provider (cache-by-index + in-flight dedup + Prewarm) and the
// effective prewarm concurrency. It is built once per run, above the load runner,
// from the spec's compiled signup flow.
type bootstrapAuth struct {
	provider *auth.BootstrapSignupProvider
	// prewarmConcurrency bounds the provisioning burst: min(RateCap.MaxConcurrency,
	// bootstrapMaxConcurrency), always at least 1.
	prewarmConcurrency int
	// keepAccounts records the run's opt-out: when true the provider was built with
	// no teardown func, so its Teardown is a cache-clearing no-op and the accounts
	// are intentionally left in place, to look at them after the run.
	keepAccounts bool
	// patience and limit bound the deleting, see runTeardown.
	patience, limit time.Duration
	// stuck is what is left after tryOut could not delete anything. Nobody tries it again.
	stuck *auth.Cleanup
}

// bootstrapAuthFor builds the bootstrap-signup provider for a CredBootstrapSignup
// run by compiling the pool's declarative SignupFlow into a signup transport and
// wrapping it in a BootstrapSignupProvider. It returns (nil, nil) for any
// non-bootstrap pool, so callers can branch on it. The signup runner is guarded by
// the run's safety policy so the signup endpoint obeys the same allowlist and rate
// cap as the simulated traffic, and carries no result/event sink, so making the
// accounts is not counted as traffic of the visitors.
func (s *Server) bootstrapAuthFor(rs *runState, spec RunSpec) (*bootstrapAuth, error) {
	if spec.CredentialPool == nil || spec.CredentialPool.Strategy != domain.CredBootstrapSignup {
		return nil, nil
	}
	if spec.CredentialPool.SignupFlow == nil {
		// Validate rejects this on the runnable path; guard against a programming
		// error reaching the runtime with no flow to provision from.
		return nil, fmt.Errorf("api: bootstrap run has no signup flow to provision from")
	}
	sf := *spec.CredentialPool.SignupFlow
	flow, err := compileSignupFlow(sf)
	if err != nil {
		return nil, fmt.Errorf("api: compile signup flow: %w", err)
	}
	// Idempotent provisioning: retry a transient 429/5xx with bounded, cancellable
	// backoff (a deterministic 409 = success is handled inside the walk). Every retry
	// still flows through the guarded runner, so the burst respects the run's rate
	// cap. The default clock is a real cancellable timer. Visitors who sign up on
	// arrival try once: a second try would hide that the first one was turned away.
	retry := load.SignupRetry{MaxAttempts: signupRetryAttempts, BaseDelay: signupRetryBaseDelay}
	if spec.IsOpen() {
		retry.MaxAttempts = 1
	}
	signup, err := load.NewSignupRunner(s.signInRunner(spec, flow.Templates, rs.guard, load.WithCorrelationIDs(rs.exec.ID, "")), flow, spec.Seed, load.WithSignupRetry(retry))
	if err != nil {
		return nil, fmt.Errorf("api: compile signup flow: %w", err)
	}
	provider, err := auth.NewBootstrapSignupProvider(rs.saysWhatIsShared(spec, signup))
	if err != nil {
		return nil, fmt.Errorf("api: build bootstrap provider: %w", err)
	}
	// Wire the teardown transport when the flow declares a teardown journey and the
	// run did not opt out with keep-accounts. A nil teardown makes the provider's
	// Teardown a cache-clearing no-op (the keep-accounts path), which is exactly the
	// gating-safety contract: a runnable bootstrap pool either has a teardown or an
	// explicit keep-accounts opt-out (enforced by Validate on the run path).
	if sf.HasTeardown() && !spec.CredentialPool.KeepAccounts {
		teardown, err := s.teardownFuncFor(spec, sf, rs.guard)
		if err != nil {
			return nil, fmt.Errorf("api: compile teardown flow: %w", err)
		}
		provider.SetTeardown(teardown)
	}
	return &bootstrapAuth{
		provider:           provider,
		prewarmConcurrency: effectivePrewarmConcurrency(spec.TargetEnv.RateCap.MaxConcurrency),
		keepAccounts:       spec.CredentialPool.KeepAccounts,
		patience:           teardownPatience,
		limit:              teardownLimit,
	}, nil
}

// errNotOurs is why an account stays that the run has not made for sure.
var errNotOurs = errors.New("the run has not made this account, as far as anybody knows")

// errNameless is why an account stays that nobody can name.
var errNameless = domain.Tell(
	"the answer to the sign-up did not say which account it is",
	"가입 응답에 어느 계정인지 적혀 있지 않았어요")

// teardownFuncFor makes what deletes an account again: it plays the teardown of the
// scenario, with the {{.subject}}, the {{.userIndex}} and the {{.visitor}} of the account.
// What it sends is not counted as traffic of the visitors.
//
// Only an account that the run has made for sure is deleted, or one that goes by the name
// of a visitor, which nobody else has. Any other may be somebody's.
//
// It obeys the same allowlist and limits as the run, but by a guard of its own. The one of
// the run is closed for good when somebody stops it, and that is when there are accounts
// to delete. The requests of both count together.
func (s *Server) teardownFuncFor(spec RunSpec, sf domain.SignupFlow, run *safety.Guard) (auth.TeardownFunc, error) {
	guard, err := safety.NewGuardForEnv(spec.TargetEnv, nil, false)
	if err != nil {
		return nil, err
	}
	guard.CountWith(run)
	graph, templates, err := compileSignupSteps(sf.Teardown, "teardown")
	if err != nil {
		return nil, err
	}
	start := sf.TeardownStart
	if start == "" {
		start = sf.Teardown[0].ID
	}
	runner := s.signInRunner(spec, templates, guard)
	nodeTmpl, err := runner.ResolveNodeTemplates(graph)
	if err != nil {
		return nil, fmt.Errorf("api: compile teardown flow: %w", err)
	}
	needs := runspec.Needs(slices.Collect(maps.Values(templates))...)
	byName := needs[load.VisitorVar] && !needs["subject"] && !needs["userIndex"] && !needs["token"]
	maxSteps := len(sf.Teardown)
	others := "" // the step of the journey that may have given the session of the visitor to somebody else
	for _, n := range spec.Graph.Nodes {
		if t, sends := spec.Templates[n.APITemplateID]; others == "" && sends && load.LetsSomebodyIn(t) {
			others = t.Name()
		}
	}
	return func(ctx context.Context, userIndex int, cred domain.Credential) error {
		switch {
		case !cred.Made && !byName:
			return errNotOurs
		case needs["subject"] && cred.Subject == "":
			return errNameless
		}
		if len(cred.Cookies) > 0 {
			cred.Others = cmp.Or(cred.Others, others)
		}
		user := load.VirtualUser{
			ID:   "teardown-" + strconv.Itoa(userIndex),
			Cred: cred,
			Vars: map[string]string{
				"userIndex":     strconv.Itoa(userIndex),
				"subject":       cred.Subject,
				load.VisitorVar: cred.Visitor,
			},
		}
		// Seeded off the run seed + index, like the signup walk for the same identity.
		err := runner.Teardown(ctx, graph, nodeTmpl, start, maxSteps, user, spec.Seed+int64(userIndex))
		var no load.Refusal
		if !cred.Made && errors.As(err, &no) && (no.Status == http.StatusNotFound || no.Status == http.StatusGone) {
			return nil // it was never made
		}
		if err != nil && ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return err
	}, nil
}

// effectivePrewarmConcurrency resolves the provisioning burst width:
// min(RateCap.MaxConcurrency, bootstrapMaxConcurrency), floored at 1 so a zero/
// negative cap still makes progress (sequentially).
func effectivePrewarmConcurrency(rateCapMaxConcurrency int) int {
	return prewarmConcurrencyFor(rateCapMaxConcurrency, bootstrapMaxConcurrency)
}

// Prewarm provisions accounts for indices [0,n) ahead of the run, bounded to the
// effective prewarm concurrency so the burst respects the run's rate guard and the
// bootstrap-specific cap. Each provision goes through the deduping provider, so a
// concurrent prewarm still signs up each index exactly once. The first error aborts
// (a failed provision must fail the run, not run it half-authenticated); a canceled
// context stops the burst. It shares the prewarmBounded spine with the login
// strategy so the two behave identically under a rate cap.
func (b *bootstrapAuth) Prewarm(ctx context.Context, n int) error {
	return prewarmBounded(ctx, n, b.prewarmConcurrency, func(ctx context.Context, idx int) error {
		_, err := b.provider.Acquire(ctx, idx)
		return err
	})
}

// Deleting the accounts goes on as long as it gets anywhere, but not forever.
const (
	teardownPatience = 30 * time.Second
	teardownLimit    = 10 * time.Minute
)

// A run makes a few accounts before all others, see tryOut. It is more than one, because what
// everybody gets was there before. Hardly a visitor has these numbers.
const (
	tried      = 2
	firstTried = 99_998
)

// tryOut makes a few accounts and deletes them again, before the run makes hundreds of them. That
// something is wrong with a teardown often shows only then: at an address that has changed, with
// a login that may not delete anybody, on a server that doesn't tell whose account it is about to
// delete. The error says why none of them could be deleted. What is wrong with the sign-up is for
// the run to find out.
func (b *bootstrapAuth) tryOut(ctx context.Context) error {
	if b == nil || b.keepAccounts {
		return nil
	}
	within, cancel := context.WithTimeoutCause(ctx, b.patience, domain.Tell(
		fmt.Sprintf("it took longer than %.0f seconds", b.patience.Seconds()),
		fmt.Sprintf("%.0f초가 지나도 끝나지 않았어요", b.patience.Seconds())))
	defer cancel()
	if prewarmBounded(within, tried, b.prewarmConcurrency, func(ctx context.Context, i int) error {
		_, err := b.provider.Acquire(ctx, firstTried+i)
		return err
	}) != nil {
		return nil
	}
	var gone atomic.Int32
	try := func() (out auth.Cleanup, fine bool) {
		out = b.provider.Teardown(within, b.prewarmConcurrency, func() { gone.Add(1) })
		return out, gone.Load() > 0 || len(out.Left) == 0 || ctx.Err() != nil
	}
	first, fine := try()
	if fine {
		return nil
	}
	select { // some servers need a moment until an account is known everywhere
	case <-time.After(time.Second):
	case <-within.Done():
	}
	out, fine := try()
	if fine {
		return nil
	}
	b.stuck = &out
	why := domain.InAnyWords(cmp.Or(first.Why, out.Why)) // the first try may have gone half the way
	return domain.Tell(
		fmt.Sprintf("it could not delete the accounts it makes, so no visitors were sent. It had made a few to try that. %s. To leave all of them there, use --keep-accounts",
			strings.TrimRight(why[domain.English], ". ")),
		fmt.Sprintf("실행이 만드는 계정을 지울 수 없어서 방문자를 보내지 않았어요. 먼저 몇 개를 만들어서 지워 봤어요. %s. 계정을 모두 남겨 둬도 되면 --keep-accounts를 붙이세요",
			strings.TrimRight(why[domain.Korean], ". ")))
}

// runTeardown deletes the accounts a run has made for its visitors, however it came to its
// end. The context of the run may be over by then, so this has one of its own. If some
// accounts can't be deleted, the result of the run stands all the same, but its report has
// to say so: somebody would have to do it by hand.
func (b *bootstrapAuth) runTeardown(rs *runState) {
	if b == nil || b.keepAccounts {
		return
	}
	if b.stuck != nil {
		b.stuck.Why = nil // it is why the run did not start
		rs.note(accountNotes(*b.stuck)...)
		return
	}
	accounts := b.provider.Accounts()
	if accounts == 0 {
		return
	}
	rs.live.tidyUp(accounts)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	stuck := time.AfterFunc(b.patience, func() {
		cancel(domain.Tell(
			fmt.Sprintf("for %.0f seconds not a single one could be deleted, so nobody tried the others", b.patience.Seconds()),
			fmt.Sprintf("%.0f초 동안 하나도 지우지 못해서 나머지는 그만뒀어요", b.patience.Seconds())))
	})
	defer stuck.Stop()
	late := time.AfterFunc(b.limit, func() {
		cancel(domain.Tell(
			fmt.Sprintf("there was no time for the others after %.0f minutes", b.limit.Minutes()),
			fmt.Sprintf("%.0f분이 지나서 나머지는 지우지 못했어요", b.limit.Minutes())))
	})
	defer late.Stop()
	rs.note(accountNotes(b.provider.Teardown(ctx, b.prewarmConcurrency, func() {
		rs.live.deleted.Add(1)
		stuck.Reset(b.patience)
	}))...)
}

// compileSignupFlow turns a declarative domain.SignupFlow into a runnable
// load.SignupFlow: it compiles the signup steps into a graph + templates (the same
// compile-high/run-low direction the main run path uses) and carries the token/
// subject capture variable names. It compiles only the SIGNUP journey; the teardown
// journey is compiled separately by the teardown PR.
func compileSignupFlow(flow domain.SignupFlow) (load.SignupFlow, error) {
	graph, templates, err := compileSignupSteps(flow.Steps, "signup")
	if err != nil {
		return load.SignupFlow{}, err
	}
	start := flow.Start
	if start == "" && len(flow.Steps) > 0 {
		start = flow.Steps[0].ID
	}
	graph, start = signInSteps(graph, start)
	return load.SignupFlow{
		Graph:      graph,
		Templates:  templates,
		Start:      start,
		MaxSteps:   len(flow.Steps),
		TokenVar:   flow.Capture.Token,
		SubjectVar: flow.Capture.Subject,
	}, nil
}

// compileSignupSteps builds a scenario graph + templates from a list of signup (or
// teardown) steps: nodes in order, a transition edge between consecutive steps, and
// a dependency edge wherever a step declares DependsOn. It mirrors scenariofile's
// buildGraph/buildTemplates but works on the domain-shaped SignupStep (already
// method/path, no shorthand to parse), so the api layer can compile a flow without
// importing scenariofile.
func compileSignupSteps(steps []domain.SignupStep, kind string) (domain.ScenarioGraph, map[domain.ID]domain.APITemplate, error) {
	if len(steps) == 0 {
		return domain.ScenarioGraph{}, nil, fmt.Errorf("api: %s flow has no steps", kind)
	}
	templates := make(map[domain.ID]domain.APITemplate, len(steps))
	nodes := make([]domain.Node, 0, len(steps))
	seen := make(map[domain.ID]bool, len(steps))
	for _, st := range steps {
		if err := st.Validate(); err != nil {
			return domain.ScenarioGraph{}, nil, fmt.Errorf("api: %s flow: %w", kind, err)
		}
		if seen[st.ID] {
			return domain.ScenarioGraph{}, nil, fmt.Errorf("api: %s flow: duplicate step id %q", kind, st.ID)
		}
		seen[st.ID] = true
		tmplID := domain.ID(string(st.ID) + "__tmpl")
		templates[tmplID] = domain.APITemplate{
			ID:              tmplID,
			Protocol:        domain.ProtocolREST,
			Method:          st.Method,
			Path:            st.Path,
			Headers:         st.Headers,
			PayloadTemplate: st.Body,
			Extract:         st.Extract,
		}
		nodes = append(nodes, domain.Node{ID: st.ID, APITemplateID: tmplID})
	}

	var edges []domain.Edge
	for i := 0; i < len(steps)-1; i++ {
		from, to := steps[i], steps[i+1]
		weight := from.Weight
		if weight == 0 {
			weight = 1
		}
		edges = append(edges, domain.Edge{
			From:       from.ID,
			To:         to.ID,
			Weight:     weight,
			Dependency: to.DependsOn == from.ID,
		})
	}
	// A DependsOn pointing somewhere other than the immediately preceding step
	// becomes an explicit precondition edge (weight 0, Dependency true), matching
	// scenariofile's buildGraph.
	for i, st := range steps {
		if st.DependsOn == "" {
			continue
		}
		if !seen[st.DependsOn] {
			return domain.ScenarioGraph{}, nil, fmt.Errorf("api: %s flow: step %q dependsOn unknown step %q", kind, st.ID, st.DependsOn)
		}
		if i > 0 && steps[i-1].ID == st.DependsOn {
			continue
		}
		edges = append(edges, domain.Edge{From: st.DependsOn, To: st.ID, Weight: 0, Dependency: true})
	}
	graph := domain.ScenarioGraph{ID: domain.ID(kind), Nodes: nodes, Edges: edges}
	if err := graph.Validate(); err != nil {
		return domain.ScenarioGraph{}, nil, fmt.Errorf("api: %s flow: %w", kind, err)
	}
	return graph, templates, nil
}
