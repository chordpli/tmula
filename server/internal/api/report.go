package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/chordpli/tmula/server/internal/auth"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
	"github.com/chordpli/tmula/server/internal/store"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// Report is the operator-facing run report. Run.Mode reports the execution
// topology (local or distributed); Workers is the number of remote workers a
// distributed run fanned out to (0 for a local run).
type Report struct {
	Run domain.RunExecution `json:"run"`
	// Going is set until the run has come to its end. One that was stopped has the status
	// of it at once, but it still works out its answer and deletes its test accounts.
	Going bool      `json:"going,omitempty"`
	Stats obs.Stats `json:"stats"`
	// Findings are what there is to fix, one entry for each problem.
	Findings []domain.Finding `json:"findings"`
	// Verdict is the answer to what the run was started for: which step broke
	// first, at what load, and whether load or a bug did it — with the sentences to
	// say it in. Nil while the run is going on.
	Verdict *verdict.Analysis `json:"verdict,omitempty"`
	// Journey is the map the visitors walked, so a result can be drawn without
	// asking for the spec behind it.
	Journey *Journey `json:"journey,omitempty"`
	Workers int      `json:"workers"`
	// Notes are remarks that are no problems by themselves, like the one that a token may
	// have expired (a cluster of 401 and 403 answers).
	Notes []domain.Text `json:"notes,omitempty"`
	// ServerMetrics carries the Prometheus series fetched over the run's window
	// when the run opted in (RunSpec.Metrics); MetricsError notes a fetch
	// problem. Both are live-report extras: they are not persisted, so a report
	// rebuilt from the store omits them.
	ServerMetrics []domain.MetricSeries `json:"serverMetrics,omitempty"`
	MetricsError  string                `json:"metricsError,omitempty"`
}

// Journey is the steps of a run and how often visitors go from one to the next.
type Journey struct {
	Start domain.ID     `json:"start"`
	Nodes []domain.Node `json:"nodes"`
	Edges []domain.Edge `json:"edges"`
}

// journeyOf names every step, so nobody else has to work the names out again. signIn is
// what the visitors send before it begins, see RunSpec.SignIn.
func journeyOf(spec RunSpec, signIn []domain.Node) *Journey {
	j := &Journey{Start: spec.Start, Nodes: slices.Clone(spec.Graph.Nodes), Edges: slices.Clone(spec.Graph.Edges)}
	for i, n := range j.Nodes {
		if n.APITemplateID != "" {
			j.Nodes[i].Label = spec.StepLabel(n.ID)
		}
	}
	for i := len(signIn) - 1; i >= 0; i-- {
		n := signIn[i]
		j.Nodes = slices.Insert(j.Nodes, 0, n)
		j.Edges = slices.Insert(j.Edges, 0, domain.Edge{From: n.ID, To: j.Start, Weight: 1})
		j.Start = n.ID
	}
	return j
}

// authRejectionCodes are the HTTP statuses that signal an auth rejection (401
// Unauthorized, 403 Forbidden). A cluster of them across a run is the tell that a
// static credential pool expired or was rejected mid-run.
var authRejectionCodes = [...]int{401, 403}

// notesFor are the remarks that follow from the numbers of a run.
func notesFor(stats obs.Stats) []domain.Text {
	n := 0
	for _, code := range authRejectionCodes {
		n += stats.StatusCounts[code]
	}
	if n == 0 {
		return nil
	}
	return []domain.Text{{
		verdict.LangEnglish: fmt.Sprintf("The server answered %d times with 401 or 403. A token may have expired, or it was never accepted.", n),
		verdict.LangKorean:  fmt.Sprintf("서버가 401이나 403으로 %d번 답했어요. 토큰이 만료됐거나, 처음부터 받아 주지 않았을 수 있어요.", n),
	}}
}

// signInTolerance is the share of the visitors who may fail to sign in before that is a
// problem of the run and not a footnote.
const signInTolerance = 0.10

func signInNote(failed, visits int, first error) domain.Text {
	why := domain.InAnyWords(first)
	return domain.Text{
		verdict.LangEnglish: fmt.Sprintf("%d of %d visitors could not sign in and were left out. The first one because of: %s", failed, visits, why[verdict.LangEnglish]),
		verdict.LangKorean:  fmt.Sprintf("방문자 %d명 중 %d명은 로그인하지 못해서 빠졌어요. 처음 실패한 이유: %s", visits, failed, why[verdict.LangKorean]),
	}
}

// mostNamed is how many of the accounts that are left the report names.
const mostNamed = 3

// accountNotes say which test accounts may still be on the server, and why.
func accountNotes(c auth.Cleanup) []domain.Text {
	var notes []domain.Text
	if len(c.Left) > 0 {
		notes = append(notes, leftNote(c.Left, c.Made, c.Why))
	}
	if n := c.Unsure; n > 0 {
		notes = append(notes, domain.Text{
			verdict.LangEnglish: fmt.Sprintf("It isn't clear whether %s made an account. If so, it is still there.", count(n, "sign-up")),
			verdict.LangKorean:  fmt.Sprintf("가입 %d건은 계정이 만들어졌는지 확실하지 않아요. 만들어졌다면 그대로 남아 있어요.", n),
		})
	}
	if len(c.Found) > 0 {
		notes = append(notes, foundNote(c.Found))
	}
	return notes
}

// foundNote says that accounts were left alone because they may be somebody's, and what it
// takes to have them deleted.
func foundNote(found []domain.Credential) domain.Text {
	ids := idsOf(found)
	names, namesKo := fewOf(ids, len(ids))
	en := "1 sign-up may have got an account that was there before the run%s, so it was left alone. If the run did make it, it is still there."
	if len(found) > 1 {
		en = count(len(found), "sign-up") + " may have got accounts that were there before the run%s, so those were left alone. If the run did make some of them, they are still there."
	}
	return domain.Text{
		verdict.LangEnglish: fmt.Sprintf(en, names) + " To have them deleted, put {{.visitor}} in everything that tells the server who signs up: the e-mail address, the login, the social id or the phone number. If the sign-up names nobody, the server has to answer 201 (Created). Take the id from the answer to the sign-up.",
		verdict.LangKorean:  fmt.Sprintf("가입 %d건은 전부터 있던 계정을 받았을 수 있어서, 그 계정%s은 지우지 않았어요. 이번 실행이 만든 계정이 있다면 그대로 남아 있어요. 지우게 하려면 이메일, 아이디, 소셜 로그인 id, 전화번호처럼 서버가 사람을 알아보는 값마다 {{.visitor}}를 넣으세요. 누구인지 적지 않는 가입이라면 서버가 201(Created)로 답해야 해요. id는 가입한 답에서 꺼내세요.", len(found), strings.TrimPrefix(namesKo, " ")),
	}
}

// idsOf are the accounts by name, each of them once.
func idsOf(accounts []domain.Credential) []string {
	var ids []string
	for _, c := range accounts {
		if c.Subject != "" {
			ids = append(ids, c.Subject)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// fewOf names some of so many accounts in brackets, or none if none has a name.
func fewOf(ids []string, all int) (en, ko string) {
	if len(ids) == 0 {
		return "", ""
	}
	names := strings.Join(ids[:min(len(ids), mostNamed)], ", ")
	if n := all - min(len(ids), mostNamed); n > 0 {
		return fmt.Sprintf(" (%s and %d more)", names, n), fmt.Sprintf(" (%s 외 %d개)", names, n)
	}
	return " (" + names + ")", " (" + names + ")"
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// leftNote says that accounts made for the run are still there, and why, unless that is told
// elsewhere.
func leftNote(left []domain.Credential, made int, first error) domain.Text {
	names, namesKo := fewOf(idsOf(left), len(left))
	are := "are"
	if len(left) == 1 {
		are = "is"
	}
	note := domain.Text{
		verdict.LangEnglish: fmt.Sprintf("%d of the %d accounts made for this run could not be deleted and %s still there%s.", len(left), made, are, names),
		verdict.LangKorean:  fmt.Sprintf("시험하려고 만든 계정 %d개 중 %d개를 지우지 못해서 그대로 남아 있어요%s.", made, len(left), namesKo),
	}
	if first != nil {
		why := domain.InAnyWords(first)
		note[verdict.LangEnglish] += " The first one because of: " + strings.TrimRight(why[verdict.LangEnglish], ". ") + "."
		note[verdict.LangKorean] += " 처음 실패한 이유: " + strings.TrimRight(why[verdict.LangKorean], ". ") + "."
	}
	return note
}

// signInFinding is what there is to fix when a good part of the visitors never got a
// credential: the load that came is not the load that was asked for.
func signInFinding(run domain.ID, failed, visits int) domain.Finding {
	return domain.Finding{
		RunID: run, Category: domain.FindingFails, Where: "sign-in",
		Cause: string(verdict.CauseUnclear), Count: failed, Calls: visits,
		Text: domain.Text{
			verdict.LangEnglish: fmt.Sprintf("%d of %d visitors got no credentials to sign in with, so the load was that much smaller", failed, visits),
			verdict.LangKorean:  fmt.Sprintf("방문자 %d명 중 %d명이 로그인에 쓸 정보를 얻지 못해서 그만큼 부하가 빠졌어요", visits, failed),
		},
	}
}

// report assembles the report for a run (caller must not hold rs.mu). Workers is
// taken from the run itself (set at creation, persisted on finalize) so the live
// report and one rebuilt from the store agree on the topology.
func (rs *runState) report() Report {
	var out Report
	going := rs.look(func() {
		out = Report{
			Run: rs.exec, Verdict: rs.verdict, Journey: rs.journey, Workers: rs.exec.Workers,
			Findings:      append([]domain.Finding{}, rs.findings...), // a list even when it is empty
			Notes:         slices.Clone(rs.staticNotes),
			ServerMetrics: slices.Clone(rs.serverMetrics), MetricsError: rs.metricsErr,
		}
	})
	out.Going, out.Stats = going, rs.collector.Snapshot()
	if out.Verdict == nil || !out.Verdict.ExplainsRefusals() {
		out.Notes = append(out.Notes, notesFor(out.Stats)...)
	}
	return out
}

// startNotesFor are the remarks on a run that are known before it starts. asked is the
// spec with the steps to leave out still in it.
func startNotesFor(asked, spec RunSpec) []domain.Text {
	var notes []domain.Text
	if note := leftOutNote(asked); note != nil {
		notes = append(notes, note)
	}
	if places := strings.Join(spec.GaveWay(asked), ", "); places != "" {
		notes = append(notes, domain.Text{
			domain.English: "The visitors used the logins given under auth, not the one that is written in the steps (" + places + ").",
			domain.Korean:  "방문자는 auth로 준 로그인을 썼어요. 단계에 적혀 있던 로그인(" + places + ")은 쓰지 않았어요.",
		})
	}
	if values, step := spec.OfOne(); len(values) > 0 {
		names := strings.Join(values, ", ")
		notes = append(notes, domain.Text{
			domain.English: "Every visitor uses the same " + names + ", from the answer to " + step + ", where all of them log in as one person. If a step needs the visitor's own, write {{.subject}} there: capture takes it from the login under auth, and a list of accounts has it as subject.",
			domain.Korean:  "모든 방문자가 " + names + "에 같은 값을 써요. 모두 한 사람으로 로그인하는 " + step + " 단계의 답에서 꺼낸 값이라서예요. 방문자 자신의 값이 필요한 단계에는 {{.subject}}를 쓰세요. auth의 로그인에서 capture로 꺼낸 값이거나, 계정 목록에 subject로 적은 값이에요.",
		})
	}
	for _, step := range spec.PerhapsLogins() {
		notes = append(notes, domain.Text{
			domain.English: "Every visitor sends the same person's name and password (or code) to " + step + ". If people log in there, all of them may be that person from then on: leave it out with --skip \"" + step + "\".",
			domain.Korean:  "모든 방문자가 " + step + " 단계에 한 사람의 이름과 비밀번호(또는 인증번호)를 보내요. 로그인하는 단계라면 그 뒤로 모두가 그 사람이 될 수 있으니 --skip \"" + step + "\"로 빼세요.",
		})
	}
	if !spec.LogsIn() { // or else see saysWhatIsShared
		notes = append(notes, stillSharedNotes(spec, nil)...)
	}
	if note := sharedLoginNote(spec); note != nil {
		notes = append(notes, note)
	}
	return notes
}

// stillSharedNotes names the logins that all visitors send, see RunSpec.StillShared.
func stillSharedNotes(spec RunSpec, brought []domain.SetCookies) []domain.Text {
	names := strings.Join(spec.StillShared(brought), ", ")
	if names == "" {
		return nil
	}
	return []domain.Text{{
		domain.English: "Every visitor sends the same login here: " + names + ". If the server goes by it, they are all the same person to it. In that case delete it, or write {{.token}} or {{.subject}} there if the server needs something in that place. {{.token}} then goes nowhere else, so write it into every step that needs a login.",
		domain.Korean:  "모든 방문자가 똑같은 로그인 정보를 보내는 자리가 있어요: " + names + ". 서버가 이 값으로 사람을 알아본다면 방문자가 모두 한 사람이 돼요. 그럴 때는 그 자리를 지우거나, 비워 둘 수 없으면 {{.token}}이나 {{.subject}}로 바꾸세요. {{.token}}은 쓴 자리에만 들어가니 로그인이 필요한 단계마다 쓰세요.",
	}}
}

// saysWhatIsShared has the first login looked at that signIn brings. Only that shows which of
// the cookies that are written in the steps are replaced, and everybody still sends the others.
func (rs *runState) saysWhatIsShared(spec RunSpec, signIn func(context.Context, int) (domain.Credential, error)) func(context.Context, int) (domain.Credential, error) {
	var once sync.Once
	return func(ctx context.Context, userIndex int) (domain.Credential, error) {
		cred, err := signIn(ctx, userIndex)
		if err == nil {
			once.Do(func() { rs.note(stillSharedNotes(spec, cred.Cookies)...) })
		}
		return cred, err
	}
}

// leftOutNote says which steps nobody visited. The answer is passed on without the plan,
// and "it held" is a different thing without the checkout.
func leftOutNote(asked RunSpec) domain.Text {
	var out []string
	steps := 0
	for _, n := range asked.Graph.Nodes {
		if n.APITemplateID == "" {
			continue
		}
		steps++
		if slices.Contains(asked.Skip, n.ID) {
			out = append(out, asked.StepLabel(n.ID))
		}
	}
	if len(out) == 0 {
		return nil
	}
	const most = 5
	names, more := strings.Join(out[:min(most, len(out))], ", "), len(out)-most
	en, ko := names, names
	if more > 0 {
		en, ko = fmt.Sprintf("%s and %d more", names, more), fmt.Sprintf("%s 외 %d개", names, more)
	}
	were := "were"
	if len(out) == 1 {
		were = "was"
	}
	return domain.Text{
		domain.English: fmt.Sprintf("%d of %d steps %s left out: %s.", len(out), steps, were, en),
		domain.Korean:  fmt.Sprintf("%d단계 중 %d단계를 빼고 돌렸어요: %s.", steps, len(out), ko),
	}
}

// sharedLoginNote warns that with fewer logins than visitors several of them share one, so
// a run with 200,000 visitors may look like 1,000 people to the server. An open run has no
// fixed number to compare with, and where logins are made on the way there is one for
// everybody.
func sharedLoginNote(spec RunSpec) domain.Text {
	if spec.IsOpen() || spec.CredentialPool == nil {
		return nil
	}
	logins, visitors := len(spec.CredentialPool.Entries), spec.PoolSize()
	if logins == 0 || visitors <= logins {
		return nil
	}
	each := (visitors + logins - 1) / logins // rounded up: the busiest one
	return domain.Text{
		domain.English: fmt.Sprintf("There were %d logins for %d visitors, so up to %d visitors shared one and look like the same person to the server.", logins, visitors, each),
		domain.Korean:  fmt.Sprintf("방문자는 %d명인데 로그인 정보는 %d개라, 많게는 %d명이 하나를 함께 썼어요. 서버에는 같은 사람으로 보여요.", visitors, logins, each),
	}
}

// reportFor returns a run's report and whether it was found. A live run in the
// in-memory cache is served directly; otherwise the run is rebuilt from the
// store (the system of record), so a report stays available after the live state
// is evicted past the retention bound or lost to a restart. The bool is false
// only when neither the cache nor the store knows the run.
func (s *Server) reportFor(id domain.ID) (Report, bool) {
	s.mu.Lock()
	rs, ok := s.runs[id]
	s.mu.Unlock()
	if ok {
		return rs.report(), true
	}
	return s.reportFromStore(id)
}

// reportFromStore rebuilds a finalized run's report from persisted run + stats +
// findings. A missing run is the not-found case; stats or findings absent (an
// older snapshot, or a run that never finalized) degrade to zero-values rather
// than failing, since the run row alone still makes a meaningful report.
func (s *Server) reportFromStore(id domain.ID) (Report, bool) {
	if s.store == nil {
		return Report{}, false
	}
	run, err := s.store.GetRun(id)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slog.Warn("load run from store failed", "run", id, "err", err)
		}
		return Report{}, false
	}
	stats, err := s.store.Stats(id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Warn("load stats from store failed", "run", id, "err", err)
	}
	findings, err := s.store.Findings(id)
	if err != nil {
		slog.Warn("load findings from store failed", "run", id, "err", err)
	}
	var notes []domain.Text
	if err := s.store.Doc(id, docNotes, &notes); err != nil {
		notes = notesFor(stats) // the engine was stopped before the run could keep any
	}
	return Report{
		Run: run, Stats: stats, Findings: append([]domain.Finding{}, findings...), Verdict: s.storedVerdict(id), Journey: s.storedJourney(id),
		Workers: run.Workers, Notes: notes,
	}, true
}

func (s *Server) storedJourney(id domain.ID) *Journey {
	var walked Journey
	if err := s.store.Doc(id, docJourney, &walked); err != nil {
		return nil // the engine was stopped before the run was over
	}
	return &walked
}
