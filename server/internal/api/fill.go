package api

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/fill"
)

// fillBlanks answers POST /fill {graph, templates, curl} with the templates after
// the pasted requests were put into the steps they belong to, and with the steps
// that still have no body.
func (s *Server) fillBlanks(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, importMaxBytes)
	var in struct {
		Graph     domain.ScenarioGraph             `json:"graph"`
		Templates map[domain.ID]domain.APITemplate `json:"templates"`
		Curl      string                           `json:"curl"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("decode: %w", err))
		return
	}
	reqs, err := fill.Parse(in.Curl)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	templates, res := fill.Apply(in.Graph, in.Templates, reqs)
	missing := fill.Missing(in.Graph, templates)
	if missing == nil {
		missing = []domain.ID{}
	}
	writeJSON(w, http.StatusOK, struct {
		fill.Result
		Templates map[domain.ID]domain.APITemplate `json:"templates"`
		// Missing are the steps that still send no body.
		Missing []domain.ID `json:"missing"`
	}{res, templates, missing})
}
