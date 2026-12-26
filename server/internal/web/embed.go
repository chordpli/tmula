// Package web holds the console, so that all of tmula is a single file, and writes
// results into it, so that a result is a single file as well.
package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
)

// static is what "npm run build" in web/ writes. It is committed, so tmula builds
// without Node; CI sees to it that it fits its sources.
//
//go:embed all:static
var static embed.FS

// Handler serves the console.
func Handler() http.Handler {
	pages, err := fs.Sub(static, "static")
	if err != nil {
		panic(err) // the directory is there, or this would not have been built
	}
	files := http.FileServer(http.FS(pages))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The files keep their names from version to version, so none may be reused
		// without asking.
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}

// How the built page loads its style sheet and its script.
const (
	styleTag  = `<link rel="stylesheet" crossorigin href="/assets/app.css">`
	scriptTag = `<script type="module" crossorigin src="/assets/app.js"></script>`
)

// SavedPage is the console with a result written into it: one file that shows the
// result without the engine and without a network.
func SavedPage(report any) ([]byte, error) {
	data, err := json.Marshal(report) // writes "<" as \u003c, so nothing in it ends the script
	if err != nil {
		return nil, fmt.Errorf("web: write the result: %w", err)
	}
	page, err := static.ReadFile("static/index.html")
	if err != nil {
		return nil, fmt.Errorf("web: %w", err)
	}
	style, err := static.ReadFile("static/assets/app.css")
	if err != nil {
		return nil, fmt.Errorf("web: %w", err)
	}
	script, err := static.ReadFile("static/assets/app.js")
	if err != nil {
		return nil, fmt.Errorf("web: %w", err)
	}
	// Only in strings and patterns can a script contain these, and there \x3c is "<".
	script = bytes.ReplaceAll(script, []byte("</script"), []byte(`\x3c/script`))
	script = bytes.ReplaceAll(script, []byte("<!--"), []byte(`\x3c!--`))

	for _, part := range []struct {
		tag    string
		inline [][]byte
	}{
		{styleTag, [][]byte{[]byte("<style>"), style, []byte("</style>")}},
		{scriptTag, [][]byte{
			[]byte(`<script type="application/json" id="tmula-report">`), data, []byte("</script>\n    "),
			[]byte(`<script type="module">`), script, []byte("</script>"),
		}},
	} {
		if !bytes.Contains(page, []byte(part.tag)) {
			return nil, fmt.Errorf("web: the built page has no %s", part.tag)
		}
		page = bytes.Replace(page, []byte(part.tag), bytes.Join(part.inline, nil), 1)
	}
	return page, nil
}
