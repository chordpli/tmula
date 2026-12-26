package api

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/verdict"
	"github.com/chordpli/tmula/server/internal/workload"
)

// TestRejectedTokensAreMentioned: answers with 401 and 403 may only mean that a token
// expired, which is worth a remark and no reason to fail a run.
func TestRejectedTokensAreMentioned(t *testing.T) {
	for _, c := range []struct {
		counts map[int]int
		want   string // the number to be told, "" when there is nothing to say
	}{
		{map[int]int{}, ""},
		{map[int]int{200: 480, 500: 20}, ""},
		{map[int]int{200: 400, 401: 100}, "100"},
		{map[int]int{200: 400, 403: 50}, "50"},
		{map[int]int{200: 400, 401: 30, 403: 20}, "50"},
	} {
		notes := notesFor(obs.Stats{StatusCounts: c.counts})
		if c.want == "" {
			if len(notes) > 0 {
				t.Errorf("%v: %v, want nothing", c.counts, notes)
			}
			continue
		}
		if len(notes) != 1 {
			t.Fatalf("%v: %v, want one remark", c.counts, notes)
		}
		for _, lang := range []string{"en", "ko"} {
			if !strings.Contains(notes[0][lang], c.want) || !strings.Contains(notes[0][lang], "401") {
				t.Errorf("%v in %s: %q", c.counts, lang, notes[0][lang])
			}
		}
	}
}

// TestSharedLoginsAreMentioned: with fewer logins than visitors the server sees fewer
// people than were sent.
func TestSharedLoginsAreMentioned(t *testing.T) {
	pool := func(n int) *domain.CredentialPool {
		entries := make([]domain.Credential, n)
		for i := range entries {
			entries[i] = domain.Credential{Subject: "u", Secret: "t"}
		}
		return &domain.CredentialPool{ID: "p", Strategy: domain.CredPool, Entries: entries}
	}
	open := specAuth("http://127.0.0.1:1", 0, pool(2))
	open.Workload = &domain.WorkloadModel{Kind: domain.WorkloadOpen}
	for name, spec := range map[string]RunSpec{
		"one each":  specAuth("http://127.0.0.1:1", 2, pool(2)),
		"some left": specAuth("http://127.0.0.1:1", 1, pool(2)),
		"no logins": specAuth("http://127.0.0.1:1", 5, nil),
		"open":      open,
	} {
		if notes := startNotesFor(spec, spec); len(notes) > 0 {
			t.Errorf("%s: %v, want nothing", name, notes)
		}
	}
	five := specAuth("http://127.0.0.1:1", 5, pool(2))
	notes := startNotesFor(five, five)
	want := domain.Text{
		"en": "There were 2 logins for 5 visitors, so up to 3 visitors shared one and look like the same person to the server.",
		"ko": "방문자는 5명인데 로그인 정보는 2개라, 많게는 3명이 하나를 함께 썼어요. 서버에는 같은 사람으로 보여요.",
	}
	if len(notes) != 1 || !maps.Equal(notes[0], want) {
		t.Errorf("got %v", notes)
	}
}

// TestLoginsInTheStepsAreMentioned: whoever wrote them there should know what became of them.
func TestLoginsInTheStepsAreMentioned(t *testing.T) {
	const (
		gone = "The visitors used the logins given under auth, not the one that is written in the steps (%s)."
		same = "Every visitor sends the same login here: X-Session. If the server goes by it, they are all the same person to it. In that case delete it, or write {{.token}} or {{.subject}} there if the server needs something in that place. {{.token}} then goes nowhere else, so write it into every step that needs a login."
		one  = "Every visitor uses the same id, team, from the answer to POST /login, where all of them log in as one person. If a step needs the visitor's own, write {{.subject}} there: capture takes it from the login under auth, and a list of accounts has it as subject."
		door = "Every visitor sends the same person's name and password (or code) to POST /v1/enter. If people log in there, all of them may be that person from then on: leave it out with --skip \"POST /v1/enter\"."
	)
	for header, want := range map[string][]string{
		"Accept":        nil,
		"Authorization": {fmt.Sprintf(gone, "Authorization")},
		"X-Auth-Token":  {fmt.Sprintf(gone, "X-Auth-Token")},
		"X-Session":     {same},
		"Referer":       {one},
		"Origin":        {door},
	} {
		asked := specAuth("http://127.0.0.1:1", 2, &domain.CredentialPool{ID: "p", Strategy: domain.CredPool, Entries: []domain.Credential{{Secret: "a"}, {Secret: "b"}}})
		asked.Templates = maps.Clone(asked.Templates)
		for id, tmpl := range asked.Templates {
			tmpl.Headers = map[string]string{header: "t-me"}
			asked.Templates[id] = tmpl
		}
		if header == "Origin" {
			first := asked.Graph.Nodes[0].APITemplateID
			asked.Templates[first] = domain.APITemplate{ID: first, Protocol: domain.ProtocolREST, Method: "POST", Path: "/v1/enter", PayloadTemplate: `{"user":"me","password":"pw-1"}`}
		}
		if header == "Referer" {
			first := asked.Graph.Nodes[0].APITemplateID
			asked.Templates[first] = domain.APITemplate{ID: first, Protocol: domain.ProtocolREST, Method: "POST", Path: "/login",
				PayloadTemplate: `{"user":"me","password":"pw-1"}`, Extract: map[string]string{"team": "team", "id": "id", "more": "more"}}
			asked.Graph.Nodes = append(slices.Clone(asked.Graph.Nodes), domain.Node{ID: "me", APITemplateID: "me"})
			asked.Graph.Edges = append(slices.Clone(asked.Graph.Edges), domain.Edge{From: asked.Graph.Nodes[0].ID, To: "me", Weight: 1})
			asked.Templates["me"] = domain.APITemplate{ID: "me", Protocol: domain.ProtocolREST, Method: "GET", Path: "/teams/{{.team}}/users/{{.id}}"}
		}
		spec, err := asked.Ready()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, note := range startNotesFor(asked, spec) {
			if note["ko"] == "" || note["ko"] == note["en"] {
				t.Errorf("%s: in Korean %q", header, note["ko"])
			}
			got = append(got, note["en"])
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", header, got, want)
		}
	}
}

// TestLeftOutStepsAreMentioned: the answer is passed on without the plan, and nobody
// would guess that the checkout was not in the test.
func TestLeftOutStepsAreMentioned(t *testing.T) {
	spec := func(skip ...domain.ID) RunSpec {
		s := RunSpec{Skip: skip, Templates: map[domain.ID]domain.APITemplate{}}
		s.Graph.Nodes = append(s.Graph.Nodes, domain.Node{ID: "visit"}) // where a learned journey begins
		for i := range 7 {
			id := domain.ID(fmt.Sprintf("s%d", i))
			s.Graph.Nodes = append(s.Graph.Nodes, domain.Node{ID: id, APITemplateID: id})
			s.Templates[id] = domain.APITemplate{Method: "GET", Path: fmt.Sprintf("/%d", i)}
		}
		return s
	}
	for _, c := range []struct {
		skip   []domain.ID
		en, ko string
	}{
		{nil, "", ""},
		{[]domain.ID{"s1"}, "1 of 7 steps was left out: GET /1.", "7단계 중 1단계를 빼고 돌렸어요: GET /1."},
		{[]domain.ID{"s6", "s0", "s1", "s2", "s3", "s4"},
			"6 of 7 steps were left out: GET /0, GET /1, GET /2, GET /3, GET /4 and 1 more.",
			"7단계 중 6단계를 빼고 돌렸어요: GET /0, GET /1, GET /2, GET /3, GET /4 외 1개."},
	} {
		if got := leftOutNote(spec(c.skip...)); got["en"] != c.en || got["ko"] != c.ko {
			t.Errorf("without %v: %v", c.skip, got)
		}
	}
}

// TestNotesReachTheReport: what is known before a run, and what its numbers tell.
func TestNotesReachTheReport(t *testing.T) {
	sut, _ := newAuthEchoSUT()
	defer sut.Close()
	rep := runInProcess(t, specAuth(sut.URL, 3, twoEntryPool()), 3*time.Second)
	if rep.Run.Status != domain.RunCompleted {
		t.Fatalf("status = %q, want completed", rep.Run.Status)
	}
	if len(rep.Notes) == 0 || !strings.Contains(rep.Notes[0]["en"], "2 logins for 3 visitors") {
		t.Errorf("the report should say that logins were shared, got %v", rep.Notes)
	}
}

// TestWhenANoteBlamesTheToken: a verdict that knows whether a 401 is about the login, a bug
// or the load says so, and the note would contradict it. Without a lone visitor it doesn't.
func TestWhenANoteBlamesTheToken(t *testing.T) {
	step := func(status int, cause verdict.Cause) verdict.Step {
		return verdict.Step{Cause: cause, Worst: verdict.Sample{Calls: 9, Failed: 3, Statuses: map[int]int{status: 3}}}
	}
	for name, c := range map[string]struct {
		verdict *verdict.Analysis
		noted   bool
	}{
		"no verdict":           {nil, true},
		"nothing about it":     {&verdict.Analysis{Steps: []verdict.Step{step(503, verdict.CauseLoad)}}, true},
		"nobody knows":         {&verdict.Analysis{Steps: []verdict.Step{step(401, verdict.CauseUnclear)}}, true},
		"too few to say":       {&verdict.Analysis{Steps: []verdict.Step{step(403, "")}}, true},
		"known of one of them": {&verdict.Analysis{Steps: []verdict.Step{step(401, verdict.CauseBug), step(401, verdict.CauseUnclear)}}, true},
		"a bug":                {&verdict.Analysis{Steps: []verdict.Step{step(401, verdict.CauseBug)}}, false},
		"the load":             {&verdict.Analysis{Steps: []verdict.Step{step(200, ""), step(403, verdict.CauseLoad)}}, false},
		"it has run out":       {&verdict.Analysis{Steps: []verdict.Step{step(401, verdict.CauseLasting)}}, false},
	} {
		rs := &runState{collector: obs.NewCollector(), verdict: c.verdict}
		rs.collector.Record(401, 5, "")
		notes := rs.report().Notes
		if noted := len(notes) == 1 && strings.Contains(notes[0]["en"], "A token may have expired"); noted != c.noted || len(notes) > 1 {
			t.Errorf("%s: %v", name, notes)
		}
	}
}

// TestVisitorsWhoCouldNotSignIn: a few of them are a footnote, but when a good part of
// the load never came, the run has not tested what it was asked to.
func TestVisitorsWhoCouldNotSignIn(t *testing.T) {
	rs := &runState{}
	why := errors.New("the login answered 401")
	missing := func(failed, visits int) []domain.Finding {
		return rs.missing(RunSpec{}, workload.Result{SetupErrors: failed, Launched: visits, FirstSetupError: why})
	}
	if got := missing(0, 100); got != nil || len(rs.staticNotes) > 0 {
		t.Errorf("nobody is missing: %+v, %v", got, rs.staticNotes)
	}
	if got := missing(10, 100); got != nil {
		t.Errorf("10 of 100 are a footnote, got %+v", got)
	}
	for _, needle := range []string{"10 of 100", why.Error()} {
		if len(rs.staticNotes) != 1 || !strings.Contains(rs.staticNotes[0]["en"], needle) || !strings.Contains(rs.staticNotes[0]["ko"], why.Error()) {
			t.Errorf("the footnote should say %q, got %v", needle, rs.staticNotes)
		}
	}
	got := missing(11, 100)
	if len(got) != 1 || got[0].Category != domain.FindingFails || got[0].Where != "sign-in" || got[0].Count != 11 || got[0].Calls != 100 {
		t.Fatalf("11 of 100 are a problem, got %+v", got)
	}
	for _, text := range got[0].Text {
		if !strings.Contains(text, "11") || !strings.Contains(text, "100") {
			t.Errorf("the text should say how many: %q", text)
		}
	}
}
