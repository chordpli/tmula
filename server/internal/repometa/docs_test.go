package repometa

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
)

var (
	fenced  = regexp.MustCompile("(?ms)^```([a-z]*)\n(.*?)^```$")
	heading = regexp.MustCompile(`(?m)^(#+) (.+)$`)
	link    = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	code    = regexp.MustCompile("`([^`\n]+)`")
)

// anchor is the name GitHub gives to a heading.
func anchor(heading string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == ' ':
			return '-'
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r):
			return unicode.ToLower(r)
		}
		return -1
	}, heading)
}

// TestLinksInTheDocs follows every link that stays in the repository.
func TestLinksInTheDocs(t *testing.T) {
	root := repoRoot(t)
	pages := []string{"README.md", "README.ko.md", "docs/guide.en.md", "docs/guide.ko.md", "examples/README.md"}
	anchors := map[string][]string{}
	for _, page := range pages {
		for _, m := range heading.FindAllStringSubmatch(fenced.ReplaceAllString(readRootFile(t, page), ""), -1) {
			anchors[page] = append(anchors[page], anchor(m[2]))
		}
	}
	pictures := map[string]bool{}
	for _, page := range pages {
		for _, m := range link.FindAllStringSubmatch(readRootFile(t, page), -1) {
			if strings.Contains(m[1], "://") {
				continue
			}
			file, section, _ := strings.Cut(m[1], "#")
			target := page
			if file != "" {
				target = filepath.ToSlash(filepath.Join(filepath.Dir(page), file))
			}
			if _, err := os.Stat(filepath.Join(root, target)); err != nil {
				t.Errorf("%s: %s leads nowhere", page, m[1])
			}
			if section != "" && !slices.Contains(anchors[target], section) {
				t.Errorf("%s: %s has no section %q, only %q", page, target, section, anchors[target])
			}
			if strings.HasSuffix(file, ".png") {
				pictures[filepath.Base(file)] = true
			}
		}
	}
	files, err := os.ReadDir(filepath.Join(root, "docs", "images"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !pictures[f.Name()] && f.Name() != ".DS_Store" {
			t.Errorf("no page shows docs/images/%s", f.Name())
		}
	}
}

// TestBothLanguagesSayTheSame: a page and its translation have the same headings, rows,
// code and names of things. Whoever changes one of them is told about the other.
func TestBothLanguagesSayTheSame(t *testing.T) {
	comment := regexp.MustCompile(`(?m)\s+# .*$`)
	quoted := regexp.MustCompile(`"[^"]*"`)
	// outline lists what does not depend on the language, section by section.
	outline := func(page string) (sections [][]string) {
		text := readRootFile(t, page)
		rest := text
		for _, m := range fenced.FindAllStringSubmatch(text, -1) {
			block := comment.ReplaceAllString(m[2], "")
			switch m[1] {
			case "": // what tmula prints is in the language of the page
				block = ""
			case "yaml":
				block = quoted.ReplaceAllString(block, `""`)
			}
			rest = strings.Replace(rest, m[0], "BLOCK "+strings.ReplaceAll(block, "\n", " | "), 1)
		}
		sections = [][]string{nil}
		for line := range strings.Lines(rest) {
			line = strings.TrimSpace(line)
			here := &sections[len(sections)-1]
			switch {
			case heading.MatchString(line):
				sections = append(sections, []string{strings.Repeat("#", strings.IndexByte(line, ' '))})
			case strings.HasPrefix(line, "BLOCK "):
				*here = append(*here, line)
			case strings.HasPrefix(line, "|"):
				*here = append(*here, "a row with "+strings.Join(names(line), ", "))
			case strings.HasPrefix(line, "!["):
				*here = append(*here, "a picture")
			}
		}
		// Sentences break elsewhere in another language, so their code counts for the
		// whole section.
		for i, part := range splitSections(rest) {
			sections[i] = append(sections[i], "code: "+strings.Join(slices.Compact(names(part)), ", "))
		}
		return sections
	}
	for en, ko := range map[string]string{"README.md": "README.ko.md", "docs/guide.en.md": "docs/guide.ko.md"} {
		a, b := outline(en), outline(ko)
		if len(a) != len(b) {
			t.Errorf("%s has %d sections, %s has %d", en, len(a), ko, len(b))
			continue
		}
		for i := range a {
			if !slices.Equal(a[i], b[i]) {
				t.Errorf("section %d differs\n%s: %q\n%s: %q", i, en, a[i], ko, b[i])
			}
		}
	}
}

func splitSections(text string) []string {
	var out []string
	last := 0
	for _, at := range heading.FindAllStringIndex(text, -1) {
		out = append(out, text[last:at[0]])
		last = at[0]
	}
	return append(out, text[last:])
}

// names are the parts of a text in code letters, which nobody translates. They are
// sorted, because the order of words is another one in every language.
func names(text string) []string {
	var out []string
	for _, m := range code.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	slices.Sort(out)
	return out
}
