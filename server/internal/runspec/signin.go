package runspec

import (
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
)

// signInPrefix starts the id of every request that signs a visitor in, so that a login
// is not mistaken for a step of the journey that happens to have the same id.
const signInPrefix = "sign-in/"

// SignInID is the id under which a run knows a step of its login or sign-up.
func SignInID(step domain.ID) domain.ID { return signInPrefix + step }

// IsSignIn tells whether id belongs to a login or a sign-up.
func IsSignIn(id domain.ID) bool { return strings.HasPrefix(string(id), signInPrefix) }

// SignIn lists the requests every visitor of an open run sends before the journey
// begins, in order. They are part of what the run is about: a login that gives way to
// the crowd keeps people out just as well as a broken front page. The list is empty
// when nobody signs in and when one login serves everybody.
func (r RunSpec) SignIn() []domain.Node {
	pool := r.CredentialPool
	if pool == nil || !r.IsOpen() && r.Probe == nil ||
		pool.Strategy == domain.CredLogin && pool.EffectiveLoginScope() != domain.LoginPerUser {
		return nil
	}
	before, _ := r.AroundTheJourney()
	return before
}

// AroundTheJourney lists what any run sends besides the journey itself: before it, to get
// its visitors a login or an account, and after it, to delete the accounts again.
func (r RunSpec) AroundTheJourney() (before, after []domain.Node) {
	pool := r.CredentialPool
	if pool == nil {
		return nil, nil
	}
	node := func(id domain.ID, t domain.APITemplate) domain.Node {
		return domain.Node{ID: SignInID(id), Label: t.Name(), APITemplateID: SignInID(id)}
	}
	switch {
	case pool.Strategy == domain.CredLogin && r.LoginFlow != nil:
		calls := make(map[domain.ID]domain.ID, len(r.LoginFlow.Graph.Nodes))
		for _, n := range r.LoginFlow.Graph.Nodes {
			calls[n.ID] = n.APITemplateID
		}
		for _, id := range r.LoginFlow.Graph.Order(r.LoginFlow.Start) {
			if t, ok := r.LoginFlow.Templates[calls[id]]; ok {
				before = append(before, node(id, t))
			}
		}
	case pool.Strategy == domain.CredBootstrapSignup && pool.SignupFlow != nil:
		for _, s := range pool.SignupFlow.Steps {
			before = append(before, node(s.ID, requestOf(s)))
		}
		if !pool.KeepAccounts {
			for _, s := range pool.SignupFlow.Teardown {
				after = append(after, node(s.ID, requestOf(s)))
			}
		}
	}
	return before, after
}
