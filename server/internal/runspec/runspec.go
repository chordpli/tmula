// Package runspec holds RunSpec, the self-contained experiment definition the
// control plane runs. It lives in its own leaf package (depending only on
// domain, load, auth and obs) so config producers like scenariofile can name
// the type without importing the whole api control plane.
package runspec

import (
	"context"
	"fmt"
	"strings"

	"github.com/chordpli/tmula/server/internal/auth"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
)

// RunSpec is a self-contained experiment definition: everything needed to run.
type RunSpec struct {
	Experiment domain.Experiment                `json:"experiment"`
	TargetEnv  domain.TargetEnv                 `json:"targetEnv"`
	Graph      domain.ScenarioGraph             `json:"graph"`
	Templates  map[domain.ID]domain.APITemplate `json:"templates"`
	Start      domain.ID                        `json:"start"`
	MaxSteps   int                              `json:"maxSteps"`
	Users      []load.VirtualUser               `json:"users"`
	// UserCount sizes the closed-model virtual-user pool when Users is empty: the
	// server synthesizes u0..u{UserCount-1} at run (and shard) time instead of the
	// client shipping one object per user, so a huge closed run fits in a small
	// request body rather than overflowing the create-request size limit. An
	// explicit Users list always wins; the open model ignores it (it generates its
	// own sessions from the arrival rate).
	UserCount int   `json:"userCount,omitempty"`
	Seed      int64 `json:"seed"`
	// Workers lists gRPC worker addresses to distribute the run across. When
	// empty the run executes locally in-process; when set, the control plane
	// dials each worker, fans the virtual users out across them, and aggregates
	// their streamed results identically to the local path.
	Workers []string `json:"workers,omitempty"`

	// AggregateWorkers makes a distributed run aggregate on the workers: each
	// worker adds up its whole shard and the master merges the totals, instead of
	// streaming every request. That costs the same however many requests there are, but
	// nobody can tell afterwards which step went wrong. Ignored unless Workers is set.
	AggregateWorkers bool `json:"aggregateWorkers,omitempty"`

	// Workload selects the user-generation model. Nil or a closed model runs a
	// fixed set of users (the default); an open model generates sessions at an
	// arrival rate over time so concurrency emerges organically.
	Workload *domain.WorkloadModel `json:"workload,omitempty"`

	// Probe, when set, plays the run in three phases — one visitor alone, a
	// climbing crowd, the failed visits again alone — which is what tells load from
	// a bug (see domain.Probe). Without an explicit Workload the crowd is derived
	// from it. Only runs that execute in this process can be probed.
	Probe *domain.Probe `json:"probe,omitempty"`

	// Skip lists steps to leave out of the journey. Visitors go straight on to
	// whatever came after them, so one step that cannot be tested (a payment
	// provider, a missing request body) does not hide the rest.
	Skip []domain.ID `json:"skip,omitempty"`

	// Segments is the persona mix for an open run: weighted behavioral profiles
	// (entry node, step bound, think time) the arrivals are drawn from. It only
	// applies to the open model; the closed path ignores it.
	Segments []domain.Segment `json:"segments,omitempty"`

	// Metrics, when set, opts the run into server-side metric correlation: after
	// the run finishes the named PromQL queries are fetched from Prometheus over
	// the run's window and attached to the report beside the client-side stats.
	// It is observability only — a fetch failure becomes a note on the report,
	// never a run failure. The Prometheus host must be in the target allowlist,
	// like every other host the engine reaches.
	Metrics *domain.MetricsSource `json:"metrics,omitempty"`

	// Limits, when set, are what the run may not exceed. Going over one is a problem of
	// its own, whether or not a step broke.
	Limits *domain.Limits `json:"limits,omitempty"`

	// CredentialPool, when set, authenticates the run: each virtual user (closed)
	// or session (open) is assigned a credential by index from the pool, so the
	// simulated traffic carries real auth material instead of running anonymously.
	// The pool strategy must be "pool" (pre-supplied entries) on this path;
	// bootstrap-signup is a documented follow-up (it needs a signup transport this
	// path does not yet wire). The credential secret carries json:"-" (domain), so
	// a persisted or streamed spec never leaks it. Nil leaves the run
	// unauthenticated, exactly as before.
	CredentialPool *domain.CredentialPool `json:"credentialPool,omitempty"`

	// LoginFlow carries the standalone login flow a CredLogin pool mints tokens
	// from: its own graph, templates, start node and the response captures that
	// become the token (and subject). It is a sibling of the main scenario graph —
	// never a node in it — so the simulated traffic never observes the login. It is
	// required when the pool's strategy is "login" and ignored otherwise. The
	// orchestrator compiles it (above the load runner) into the login transport;
	// runspec stays a leaf and only carries the declarative domain types.
	LoginFlow *LoginFlowSpec `json:"loginFlow,omitempty"`

	// AuthAdvisories are import-time hints about the document's auth the importer
	// could not act on (managed-IdP mint footgun, openIdConnect discovery pointer),
	// surfaced by the /import response so the UI can warn before the operator picks
	// a strategy that cannot work. Advisory only: the run path never reads them.
	AuthAdvisories []domain.AuthAdvisory `json:"authAdvisories,omitempty"`

	// id is internal run-bookkeeping: the run identifier the control plane assigns
	// after creation (see SetID). It is never serialized and never read back out
	// of the spec by the run path.
	id domain.ID
}

// LoginFlowSpec is the declarative login flow a CredLogin pool walks to mint a
// token. It carries only domain types (graph, templates, capture variable names),
// so runspec stays a leaf the orchestrator compiles into a runnable login
// transport. It holds no secret — the token is captured at run time from the live
// login response and never round-trips through a spec.
type LoginFlowSpec struct {
	Graph     domain.ScenarioGraph             `json:"graph"`
	Templates map[domain.ID]domain.APITemplate `json:"templates"`
	Start     domain.ID                        `json:"start"`
	MaxSteps  int                              `json:"maxSteps,omitempty"`
	// TokenVar names the captured variable that becomes the credential's secret.
	// Optional: an empty TokenVar means the runner auto-detects the token from the
	// login response (see load.DetectCredential). SubjectVar, when set, names the
	// captured variable that becomes the non-sensitive subject.
	TokenVar   string `json:"tokenVar,omitempty"`
	SubjectVar string `json:"subjectVar,omitempty"`
	// RefreshRequest / RefreshBody are an OPTIONAL explicit refresh-grant override the
	// orchestrator builds the mid-run refresh transport from. When RefreshBody is set it
	// WINS over the auto-derivation from the login's form grant — so even a login that
	// auto-derive cannot rewrite (a JSON-body login, or a form login with no grant_type)
	// still gets a real grant_type=refresh_token exchange. RefreshRequest is the
	// "METHOD /path" the refresh POSTs to; it is OPTIONAL and defaults to the login token
	// endpoint when empty. Both empty is the unchanged auto-derive / re-login behavior.
	// Neither carries a secret — the refresh token is captured at run time from the live
	// login response, consistent with how the access token never round-trips.
	RefreshRequest string `json:"refreshRequest,omitempty"`
	RefreshBody    string `json:"refreshBody,omitempty"`
}

// Validate checks the login flow is well-formed: a non-empty graph and a start node
// present in it. The token capture variable is optional — an empty TokenVar means
// the runner auto-detects the token from the login response — so a flow without an
// explicit capture is valid.
func (f LoginFlowSpec) Validate() error {
	if err := f.Graph.Validate(); err != nil {
		return fmt.Errorf("login flow: %w", err)
	}
	if f.Start == "" {
		return fmt.Errorf("login flow: a start node is required")
	}
	known := false
	for _, n := range f.Graph.Nodes {
		if n.ID == f.Start {
			known = true
			break
		}
	}
	if !known {
		return fmt.Errorf("login flow: start node %q is not in the login graph", f.Start)
	}
	// The explicit refresh override carries no secret (the refresh token is captured at
	// run time), so only its request line is shape-checked, and ONLY when set: an empty
	// RefreshRequest is valid — it either defers to the login token endpoint (body-only
	// override) or, with an empty RefreshBody too, keeps the auto-derive / re-login path.
	if strings.TrimSpace(f.RefreshRequest) != "" {
		if err := validateMethodPath(f.RefreshRequest); err != nil {
			return fmt.Errorf("login flow: refresh request: %w", err)
		}
	}
	return nil
}

// validateMethodPath shape-checks a "METHOD /path" request line: exactly two
// whitespace-separated fields, with the path rooted and free of a scheme/authority/
// control characters (reusing validateTemplatePath). It is the same shape the
// scenariofile "METHOD /path" shorthand parses into, checked here so a malformed
// refresh-override request line is rejected up front rather than at compile time.
func validateMethodPath(req string) error {
	fields := strings.Fields(req)
	if len(fields) != 2 {
		return fmt.Errorf("must be \"METHOD /path\"")
	}
	return validateTemplatePath(fields[1])
}

// ID returns the run identifier the control plane assigned to this spec.
func (r RunSpec) ID() domain.ID { return r.id }

// SetID records the run identifier on the spec. It is internal run-bookkeeping,
// set by the control plane after the spec is created.
func (r *RunSpec) SetID(id domain.ID) { r.id = id }

// Validate checks the spec is runnable.
func (r RunSpec) Validate() error {
	if err := r.TargetEnv.Validate(); err != nil {
		return err
	}
	if err := r.Graph.Validate(); err != nil {
		return err
	}
	if err := r.Experiment.Validate(); err != nil {
		return err
	}
	// Validate every template's path so a static authority/scheme/CRLF cannot be
	// smuggled into the request URL. (A variable that renders into the path is
	// additionally caught at request time by the guard's allowlist check.)
	for id, t := range r.Templates {
		if t.Method == "" {
			return fmt.Errorf("api: template %q: method is required", id)
		}
		if err := validateTemplatePath(t.Path); err != nil {
			return fmt.Errorf("api: template %q path %q: %w", id, t.Path, err)
		}
		for path := range t.Seen {
			if err := validateTemplatePath(path); err != nil {
				return fmt.Errorf("api: template %q seen path %q: %w", id, path, err)
			}
		}
	}
	if r.Start == "" {
		return fmt.Errorf("api: start node is required")
	}
	if r.Workload != nil {
		if err := r.Workload.Validate(); err != nil {
			return err
		}
	}
	if r.Probe != nil {
		if err := r.Probe.Validate(); err != nil {
			return err
		}
		if len(r.Workers) > 0 || r.AggregateWorkers {
			return fmt.Errorf("api: a probe compares one visitor with a crowd, which needs both to run in one process; remove the workers or the probe")
		}
		if !r.IsOpen() {
			return fmt.Errorf("api: a probe needs visitors arriving over time (the open workload model)")
		}
	}
	// The open model generates its own sessions from the arrival rate, so it
	// needs no user list; every other path needs at least one user — supplied
	// either as an explicit pool or as a positive UserCount the server expands.
	if !r.IsOpen() && r.PoolSize() <= 0 {
		return fmt.Errorf("api: at least one virtual user is required")
	}
	// The open model runs in-process only; refuse worker fields rather than
	// silently dropping them and running locally.
	if r.IsOpen() && (len(r.Workers) > 0 || r.AggregateWorkers) {
		return fmt.Errorf("api: distributed workers are not supported with the open workload model")
	}
	if len(r.Segments) > 0 {
		if !r.IsOpen() {
			return fmt.Errorf("api: segments (personas) apply only to the open workload model")
		}
		if err := domain.ValidateSegments(r.Segments); err != nil {
			return err
		}
		// A segment's entry node must exist in the graph, else its sessions would
		// fail to walk at runtime; reject up front with a clear message.
		nodes := make(map[domain.ID]bool, len(r.Graph.Nodes))
		for _, n := range r.Graph.Nodes {
			nodes[n.ID] = true
		}
		for _, seg := range r.Segments {
			if seg.Start != "" && !nodes[seg.Start] {
				return fmt.Errorf("api: segment %q start node %q is not in the graph", seg.Name, seg.Start)
			}
		}
	}
	if err := r.validateCredentialPool(); err != nil {
		return err
	}
	if err := r.Limits.Validate(); err != nil {
		return fmt.Errorf("api: %w", err)
	}
	if r.Metrics != nil {
		if err := r.Metrics.Validate(); err != nil {
			return fmt.Errorf("api: %w", err)
		}
	}
	return nil
}

// validateCredentialPool checks that the visitors can get their logins where the run is
// sent from.
func (r RunSpec) validateCredentialPool() error {
	if r.CredentialPool == nil {
		return nil
	}
	p := *r.CredentialPool
	if err := p.Validate(); err != nil {
		return fmt.Errorf("api: %w", err)
	}
	switch p.Strategy {
	case domain.CredBootstrapSignup:
		if p.SignupFlow == nil {
			return fmt.Errorf("api: the %q strategy needs a signupFlow that says how to make an account", p.Strategy)
		}
		if !p.SignupFlow.HasTeardown() && !p.KeepAccounts {
			return domain.Tell(
				"the accounts made for the test have to be deleted afterwards: say how under auth.signup.teardown, or add --keep-accounts to leave them there",
				"시험하려고 만든 계정은 끝나고 지워야 해요. auth.signup.teardown에 지우는 방법을 적거나, 그대로 두려면 --keep-accounts를 붙이세요")
		}
	case domain.CredLogin:
		if r.LoginFlow == nil {
			return fmt.Errorf("api: the %q strategy needs a loginFlow that says how to log in", p.Strategy)
		}
		if err := r.LoginFlow.Validate(); err != nil {
			return fmt.Errorf("api: %w", err)
		}
	}
	if len(r.Workers) > 0 || r.AggregateWorkers {
		return spreadable(p)
	}
	if p.Source != nil {
		// The command line reads the file or the variable itself before it gets here. An
		// engine that did so would hand out its secrets to whoever names them.
		return domain.Tell(
			"this engine sends from one machine only, and it does not read a file or a variable that somebody else names (auth.source). Run the scenario without --engine",
			"이 엔진은 한 대에서만 보내고, 남이 적어 보낸 파일이나 환경 변수(auth.source)는 읽지 않아요. --engine 없이 실행하세요")
	}
	return nil
}

// spreadable says why the visitors of a run with logins cannot be sent from several
// machines, nil if they can. The network between them only sees what is no secret: the
// name of a file or a variable with tokens (auth.source) or with the key to sign them
// (auth.mint). Every machine has to have it, and looks it up for itself.
func spreadable(p domain.CredentialPool) error {
	switch {
	case p.Source != nil || p.Strategy == domain.CredMint:
		return nil
	case p.Strategy == domain.CredPool:
		return domain.Tell(
			"only this machine knows the tokens, so the visitors cannot be sent from several. Put the tokens into a file or a variable that every machine has, and name it under auth.source",
			"토큰을 이 컴퓨터만 알고 있어서 여러 컴퓨터에서 나눠 보낼 수 없어요. 모든 컴퓨터에 있는 파일이나 환경 변수에 토큰을 넣고 auth.source에 그 이름을 적으세요")
	}
	return domain.Tell(
		"visitors who have to get a login first cannot be sent from several machines yet. Send them from one, or give them tokens with auth.source or auth.mint",
		"로그인 정보를 먼저 받아야 하는 방문자는 아직 여러 컴퓨터에서 나눠 보낼 수 없어요. 한 대에서 보내거나, auth.source나 auth.mint로 토큰을 주세요")
}

// CredentialProvider builds the auth provider for an IN-PROCESS run from its
// credential pool, or returns (nil, nil) when the run is unauthenticated. Validate
// has already confirmed that the pool holds its entries by now. A run that is spread
// over several machines never gets here: see spreadable.
func (r RunSpec) CredentialProvider() (auth.Provider, error) {
	if r.CredentialPool == nil {
		return nil, nil
	}
	// The login strategy needs a token transport (the compiled login flow) that this
	// leaf package cannot build — runspec must not import load/api. The api
	// orchestrator builds the login provider itself (see api.providerFor / the login
	// transport) and never reaches here for a login pool, so a login pool arriving
	// here is a wiring bug, not a silent unauthenticated run.
	if r.CredentialPool.Strategy == domain.CredLogin {
		return nil, fmt.Errorf("api: a login credential pool's provider is built by the orchestrator, not runspec (login transport lives above this leaf)")
	}
	// Bootstrap-signup likewise needs a signup transport (the compiled SignupFlow)
	// that this leaf cannot build — the orchestrator builds the provider (see
	// api.bootstrapAuthFor) and the run path never reaches here for a bootstrap pool,
	// so a bootstrap pool arriving here is a wiring bug, not a silent unauthenticated
	// run.
	if r.CredentialPool.Strategy == domain.CredBootstrapSignup {
		return nil, fmt.Errorf("api: a bootstrap-signup credential pool's provider is built by the orchestrator, not runspec (signup transport lives above this leaf)")
	}
	// The mint strategy self-issues a JWT per virtual user; it needs NO flow (no
	// login/signup/refresh transport), so it builds RIGHT HERE at the leaf. The signing
	// key is resolved IN-PROCESS from the pool's non-secret key reference (env var read
	// verbatim, or a file confined under the process working directory) and handed to
	// the provider — only the reference ever crossed the wire, never the key (AD-011).
	// Acquire is then a pure, deterministic function of the user index, so every path
	// builds the same provider with no extra wiring.
	if r.CredentialPool.Strategy == domain.CredMint {
		if r.CredentialPool.Mint == nil {
			return nil, fmt.Errorf("api: a mint credential pool has no mint spec")
		}
		// Resolve the signing key rooted at the scenario directory the CLI recorded on the
		// spec (MintSpec.keyRoot, json:"-"), so a relative key.file resolves against the
		// scenario file — NOT the process CWD (the documented contract). An empty keyRoot
		// (an HTTP-posted spec, or a directly-built spec) falls back to the process working
		// directory, the long-standing default.
		key, err := auth.ResolveMintKey(context.Background(), *r.CredentialPool.Mint, r.CredentialPool.Mint.KeyRoot())
		if err != nil {
			return nil, fmt.Errorf("api: resolve mint signing key: %w", err)
		}
		return auth.NewProvider(*r.CredentialPool, auth.ProviderDeps{MintKey: key})
	}
	// The remaining strategies (pool today) need no signup/token function — an empty
	// ProviderDeps.
	return auth.NewProvider(*r.CredentialPool, auth.ProviderDeps{})
}

// IsOpen reports whether the spec uses the open (arrival-rate) workload model.
func (r RunSpec) IsOpen() bool {
	return r.Workload != nil && r.Workload.Kind == domain.WorkloadOpen
}

// PoolSize is the closed-model virtual-user count: the explicit Users length when
// the client shipped a pool, otherwise the UserCount it asked the server to
// synthesize. It sizes both the local pool and the distributed fan-out, so the two
// paths agree on how many users a count-only run drives.
func (r RunSpec) PoolSize() int {
	if len(r.Users) > 0 {
		return len(r.Users)
	}
	return r.UserCount
}

// ClosedUsers returns the virtual-user pool for a closed run. It returns the
// explicit Users when the client sent them; otherwise it synthesizes a stable
// u0..u{UserCount-1} pool so a large run need not ship one object per user. Callers
// reach it only after Validate has ensured PoolSize > 0, so the count is positive.
func (r RunSpec) ClosedUsers() []load.VirtualUser {
	if len(r.Users) > 0 {
		return r.Users
	}
	users := make([]load.VirtualUser, r.UserCount)
	for i := range users {
		users[i] = load.VirtualUser{ID: fmt.Sprintf("u%d", i)}
	}
	return users
}

// validateTemplatePath rejects a template path that could redirect a request off
// the target host: it must be a rooted path (start with a single "/"), carry no
// scheme or authority, and contain no control characters. A "//" prefix is
// refused because it is a protocol-relative authority.
func validateTemplatePath(path string) error {
	if !strings.HasPrefix(path, "/") {
		return fmt.Errorf("must be a rooted path starting with /")
	}
	if strings.HasPrefix(path, "//") {
		return fmt.Errorf("must not start with // (protocol-relative authority)")
	}
	if strings.Contains(path, "://") {
		return fmt.Errorf("must not contain a scheme")
	}
	if strings.ContainsAny(path, "\r\n\t") {
		return fmt.Errorf("must not contain control characters")
	}
	return nil
}
