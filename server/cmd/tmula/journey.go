package main

import (
	"fmt"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/domain"
	walk "github.com/chordpli/tmula/server/internal/engine"
	"github.com/chordpli/tmula/server/internal/fill"
)

// showJourney implements `tmula <file>` without a target: what visitors do, as learned
// from the file, and the command that sends such visitors to a server. words is that
// command. Nothing is sent, so it is the one thing everybody can try at once.
func showJourney(s screen, l lang, words []string, src source, ready api.RunSpec) error {
	whatWasRead(s, l, src, stepCount(ready))
	share, err := reach(ready)
	if err != nil {
		return err
	}
	empty := make(map[domain.ID]bool)
	for _, id := range fill.Missing(ready.Graph, ready.Templates) {
		empty[id] = true
	}
	var rows [][]string
	everybody := true
	for _, id := range ready.Graph.Order(ready.Start) {
		if _, step := share[id]; !step {
			continue
		}
		row := []string{ready.StepLabel(id), percent(share[id]), ""}
		if empty[id] {
			row[2] = l.say("goes out empty", "빈 채로 보내요")
		}
		everybody = everybody && share[id] > 0.999
		rows = append(rows, row)
	}
	if everybody || len(ready.Segments) > 0 { // with groups of visitors, each has a way of its own
		for _, row := range rows {
			row[1] = none
		}
	}
	fmt.Fprintln(s.w)
	printTable(s, []string{l.say("Step", "단계"), l.say("Visitors", "방문자"), ""}, rows, make([]style, len(rows)), make([]string, len(rows)))
	if st := src.log; st != nil && st.VisitSeconds > 0 && st.Requests > st.Sessions {
		// A visit of n requests has n-1 pauses.
		pause := millis(l, 1000*st.VisitSeconds*float64(st.Sessions)/float64(st.Requests-st.Sessions))
		fmt.Fprintf(s.w, "\n%s\n", l.say(
			"Between two steps they pause "+pause+" on average.",
			"한 단계에서 다음 단계로 가기까지 평균 "+pause+" 쉬어요."))
	}
	fmt.Fprintf(s.w, "\n%s\n  %s\n",
		s.paint(bold, l.say("Nothing was sent yet. To test a server with these visitors", "아직 아무것도 보내지 않았어요. 이 방문자들로 서버를 시험하려면")),
		commandLine(words))
	return nil
}

// reach is the share of visitors who get to each step that sends something.
func reach(ready api.RunSpec) (map[domain.ID]float64, error) {
	w, err := walk.NewWalker(ready.Graph, 1)
	if err != nil {
		return nil, err
	}
	share := w.Reach(ready.Start, ready.MaxSteps, walk.DeviationPolicy{
		Rate: ready.Experiment.Params.DeviationRate, Abandon: true, Explore: true,
	})
	for _, n := range ready.Graph.Nodes {
		if n.APITemplateID == "" {
			delete(share, n.ID)
		}
	}
	return share, nil
}

// percent writes a share. A step that hardly anybody gets to is not one that nobody does.
func percent(share float64) string {
	if share > 0 && share < 0.01 {
		return "<1%"
	}
	return fmt.Sprintf("%.0f%%", 100*share)
}
