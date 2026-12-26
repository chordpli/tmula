package load

import (
	"context"
	"fmt"
	"slices"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/engine"
)

// ResponseSnapshot is the raw shape of a flow's final response, exposed by
// RunOnceCapture so a caller can auto-detect a credential (via DetectCredential)
// the flow did not explicitly extract. It carries only the bytes/cookies needed
// for detection — never a parsed token, and never a value that is logged.
type ResponseSnapshot struct {
	// Body is the final step's response body.
	Body []byte
	// SetCookie is the final step's Set-Cookie header values.
	SetCookie []string
	// Cookies is all that the browser keeps after the whole flow.
	Cookies []domain.SetCookies
}

// RunOnceCapture walks the flow of a login exactly once and returns the variables it captured
// via each step's Extract, WITHOUT ever touching the runner's result or event sink. That traffic
// is not counted as the visitors' own. It still routes every request through the same send path
// (so the safety guard's allowlist and rate cap apply), renders with the seed user's credential
// and vars, and threads each step's extracted variables into the next step's render context
// exactly like a normal session, so a multi-step login (e.g. fetch a CSRF token, then POST it)
// works. The one way to see its requests is SigningIn.
//
// A non-2xx status or a transport/extract error on any step is returned as an error rather than
// swallowed, so the caller can fail loudly instead of authenticating as nobody. nodeTmpl is
// passed in already resolved (the caller resolves it once and reuses it across re-mints); pass
// the result of ResolveNodeTemplates for the flow.
//
// It returns the final step's raw response (body + Set-Cookie) as well, so a caller can fall back
// to DetectCredential when the flow declares no explicit capture. The snapshot reflects the LAST
// request the walk made; a flow with no request step returns a zero snapshot.
func (r *Runner) RunOnceCapture(ctx context.Context, g domain.ScenarioGraph, nodeTmpl map[domain.ID]domain.APITemplate, start domain.ID, maxSteps int, u VirtualUser, seed int64) (map[string]string, ResponseSnapshot, error) {
	return r.runOnce(ctx, g, nodeTmpl, start, maxSteps, u, seed, nil)
}

// runOnce walks the flow of a login, or that of a teardown if by is set.
func (r *Runner) runOnce(ctx context.Context, g domain.ScenarioGraph, nodeTmpl map[domain.ID]domain.APITemplate, start domain.ID, maxSteps int, u VirtualUser, seed int64, by *sender) (map[string]string, ResponseSnapshot, error) {
	walker, err := engine.NewWalker(g, seed)
	if err != nil {
		return nil, ResponseSnapshot{}, fmt.Errorf("load: runOnce build walker: %w", err)
	}
	path, err := walker.Walk(start, maxSteps)
	if err != nil {
		return nil, ResponseSnapshot{}, fmt.Errorf("load: runOnce walk: %w", err)
	}

	path = slices.DeleteFunc(path, func(id domain.ID) bool { _, sends := nodeTmpl[id]; return !sends }) // the rest only stands for a state
	w := onceWalk{runner: r, cred: u.Cred, vars: copyVars(u.Vars), jar: newLoginCookies(u.Cred.Cookies), by: by}
	for i, nodeID := range path {
		var later []domain.APITemplate
		for _, id := range path[i+1:] {
			later = append(later, nodeTmpl[id])
		}
		over, gone := by != nil && by.isOver(nodeTmpl[nodeID], later), by != nil && by.gone
		err := ctx.Err()
		if err == nil {
			err = w.step(ctx, nodeID, nodeTmpl[nodeID], later)
		}
		if err != nil && !over && !(gone && by.wasGone(err)) {
			return nil, ResponseSnapshot{}, err
		}
	}
	return w.vars, w.final, nil
}

// onceWalk is how far a login or a teardown got.
type onceWalk struct {
	runner *Runner
	cred   domain.Credential
	vars   map[string]string
	jar    *loginCookies
	final  ResponseSnapshot
	by     *sender // nil for a login
}

func (w *onceWalk) step(ctx context.Context, id domain.ID, tmpl domain.APITemplate, later []domain.APITemplate) error {
	req, err := Render(tmpl, w.runner.baseURL, w.cred, w.vars)
	if err != nil {
		return fmt.Errorf("%s: %w", tmpl.Name(), err)
	}
	req.Jar = w.jar
	if w.by != nil {
		if err := w.by.may(ctx, id, tmpl, later, req); err != nil {
			return err
		}
		w.by.last = tmpl
	}
	before := len(w.jar.given)
	resp, err := w.runner.signIn(ctx, id, req, false)
	if err != nil {
		return at(tmpl, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return refused(tmpl, resp)
	}
	// Remember the latest response so the caller can auto-detect a credential the
	// flow did not explicitly extract. The body/cookies are a secret surface; they
	// are returned, never logged.
	w.final = ResponseSnapshot{Body: resp.Body, SetCookie: resp.SetCookie, Cookies: w.jar.given}
	if w.by != nil {
		w.by.saw(tmpl, req, resp.Body, brought{cookie: w.jar.news(before)})
		if !Helps(tmpl, later) {
			w.by.shown = "" // the account may be gone, and then the server goes by whatever else it gets
		}
	}
	if len(tmpl.Extract) == 0 {
		return nil
	}
	extracted, err := ExtractVariables(resp.Body, tmpl.Extract)
	if err != nil {
		return at(tmpl, err)
	}
	for k, v := range extracted {
		w.vars[k] = v
	}
	// Whoever logs in goes on as that. Render would keep to what they came with: a password,
	// or the token of an admin who has made the account.
	if token, brings := extracted["token"]; brings {
		w.cred.Secret = token
	}
	return nil
}

// ResolveNodeTemplates exposes the runner's node→template resolution so a caller
// driving RunOnceCapture can resolve a flow's templates once (and reuse the map across
// re-mints) rather than re-resolving per login. It mirrors what Run/RunSession do
// internally before walking.
func (r *Runner) ResolveNodeTemplates(g domain.ScenarioGraph) (map[domain.ID]domain.APITemplate, error) {
	return r.resolveNodeTemplates(g)
}
