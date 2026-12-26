package domain

import "slices"

// EnvClass classifies a target environment. prod is locked by default and
// requires an explicit unlock (policy §1) before any traffic is sent there.
type EnvClass string

const (
	EnvDev        EnvClass = "dev"
	EnvStaging    EnvClass = "staging"
	EnvProdLocked EnvClass = "prod-locked"
)

// Valid reports whether e is a known environment class.
func (e EnvClass) Valid() bool {
	switch e {
	case EnvDev, EnvStaging, EnvProdLocked:
		return true
	default:
		return false
	}
}

// Protocol of an API template. REST is implemented first; gRPC/WS are reserved
// so the protocol adapter can grow without a model change.
type Protocol string

const (
	ProtocolREST Protocol = "rest"
	ProtocolGRPC Protocol = "grpc"
	ProtocolWS   Protocol = "ws"
)

// Valid reports whether p is a known protocol.
func (p Protocol) Valid() bool {
	switch p {
	case ProtocolREST, ProtocolGRPC, ProtocolWS:
		return true
	default:
		return false
	}
}

// CredentialStrategy selects how virtual users obtain auth credentials.
type CredentialStrategy string

const (
	// CredPool injects pre-supplied credentials (JWT/session/member info).
	CredPool CredentialStrategy = "pool"
	// CredBootstrapSignup registers accounts up front, one per virtual user.
	CredBootstrapSignup CredentialStrategy = "bootstrap-signup"
	// CredLogin mints a token at run time by walking a standalone login flow
	// (POST a login/token endpoint, capture the token from the response) and
	// hands it to a virtual user. It composes above the pool/bootstrap providers:
	// the login flow is referenced by LoginFlowID, never inlined as a node in the
	// main scenario graph, so the simulated traffic never observes the login.
	CredLogin CredentialStrategy = "login"
	// CredMint SELF-ISSUES a JWT per virtual user by signing one locally with a key
	// the operator holds — the M1 case (a service whose tokens are self-issued JWTs,
	// the operator controls the signing key). It SKIPS token acquisition entirely:
	// no login, refresh or capture, each VU gets a token instantly. It is keyed by
	// MintSpec on the pool. It does NOT help third-party/managed-IdP (Auth0/Cognito/
	// Firebase) or opaque tokens — only self-issued JWT, because you cannot sign for
	// a key you do not hold.
	CredMint CredentialStrategy = "mint"
	// CredExec runs an operator-supplied COMMAND per virtual user and uses its stdout
	// as the credential — the universal bring-your-own-token escape hatch for services
	// tmula cannot authenticate to declaratively (social/SDK login, third-party IdP
	// consent flows, exotic auth). It is keyed by ExecSpec on the pool. It is
	// SECURITY-SENSITIVE: it runs ARBITRARY local commands, so a run is rejected unless
	// the OPERATOR explicitly opts in (a CLI flag / env at run start) — merely having
	// strategy:"exec" in an untrusted scenario file MUST NOT run anything. The command
	// is run via argv (NEVER a shell), under a timeout and an output cap, and its egress
	// is NOT governed by safety.Guard — the operator owns that risk.
	CredExec CredentialStrategy = "exec"
)

// Valid reports whether s is a known credential strategy.
func (s CredentialStrategy) Valid() bool {
	switch s {
	case CredPool, CredBootstrapSignup, CredLogin, CredMint, CredExec:
		return true
	default:
		return false
	}
}

// LoginScope selects how many principals a login (CredLogin) pool mints. per-user
// (the default) runs the login flow once per virtual user so each authenticates
// as a distinct principal; shared runs it once and hands the single token to every
// session (the client_credentials machine-to-machine case).
type LoginScope string

const (
	// LoginPerUser mints one token per virtual user (the default).
	LoginPerUser LoginScope = "per-user"
	// LoginShared mints one token shared by every session (client_credentials).
	LoginShared LoginScope = "shared"
)

// Valid reports whether s is a known login scope. The empty value is NOT valid
// here (callers treat "" as the per-user default before validating); pass an
// explicit scope to Valid.
func (s LoginScope) Valid() bool {
	switch s {
	case LoginPerUser, LoginShared:
		return true
	default:
		return false
	}
}

// RunMode is the execution topology of a run.
type RunMode string

const (
	RunLocal       RunMode = "local"
	RunDistributed RunMode = "distributed"
)

// Valid reports whether m is a known run mode.
func (m RunMode) Valid() bool {
	switch m {
	case RunLocal, RunDistributed:
		return true
	default:
		return false
	}
}

// RunStatus is the lifecycle state of a run.
type RunStatus string

const (
	RunPending   RunStatus = "pending"
	RunRunning   RunStatus = "running"
	RunCompleted RunStatus = "completed"
	RunKilled    RunStatus = "killed"
	RunFailed    RunStatus = "failed"
)

// Valid reports whether s is a known run status.
func (s RunStatus) Valid() bool {
	switch s {
	case RunPending, RunRunning, RunCompleted, RunKilled, RunFailed:
		return true
	default:
		return false
	}
}

// FindingCategory says what kind of trouble a finding is about.
type FindingCategory string

const (
	// FindingBreaks: the journey gives way as the load rises. A run has one of these at
	// the most, about the step that goes first. What breaks after it may be nothing but
	// a consequence.
	FindingBreaks FindingCategory = "breaks"
	// FindingFails: requests of a step fail, with a crowd or without one.
	FindingFails FindingCategory = "fails"
	// FindingLimit: a limit that was set for the run was exceeded, see Limits.
	FindingLimit FindingCategory = "limit"
)

// Valid reports whether c is a known finding category.
func (c FindingCategory) Valid() bool {
	return slices.Contains([]FindingCategory{FindingBreaks, FindingFails, FindingLimit}, c)
}
