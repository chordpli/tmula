package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/api"
	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/fill"
	"github.com/chordpli/tmula/server/internal/mask"
)

// readCurl reads the requests of --curl from a file, or from stdin for "-". There are
// passwords and tokens in them, so no message repeats anything it finds there.
func readCurl(file string, l lang) ([]fill.Request, error) {
	in := os.Stdin
	if file != "-" {
		f, err := os.Open(file)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, l.fail(fmt.Sprintf("there is no file %q", file), fmt.Sprintf("%q 파일이 없어요", file))
		}
		if err != nil {
			return nil, err
		}
		defer f.Close()
		in = f
	} else if _, tty := terminalSize(os.Stdin); tty {
		fmt.Fprintln(os.Stderr, l.say(
			"Paste the copied requests, then press Enter and Ctrl-D.",
			"복사한 요청을 붙여 넣고 Enter를 누른 다음 Ctrl-D를 누르세요."))
	}
	text, err := io.ReadAll(in)
	if err != nil {
		return nil, err
	}
	reqs, err := fill.Parse(string(text))
	for i, r := range reqs {
		if _, bad := url.Parse(r.URL); bad != nil {
			err = domain.Tell(
				fmt.Sprintf("the address of request %d is broken. Copy it once more", i+1),
				fmt.Sprintf("%d번째 요청의 주소가 깨졌어요. 다시 복사하세요", i+1))
			break
		}
	}
	if err != nil {
		return nil, l.about(pastedFrom(file, l), err)
	}
	return reqs, nil
}

func pastedFrom(file string, l lang) string {
	if file == "-" {
		return l.say("the pasted text", "붙여 넣은 내용")
	}
	return file
}

// signsIn reports whether a login came along with the pasted requests.
func signsIn(reqs []fill.Request) bool {
	for _, r := range reqs {
		for name := range r.Headers {
			if mask.Sensitive(name) {
				return true
			}
		}
	}
	return false
}

// fillIn puts the pasted requests into the steps they belong to and notes what became
// of them.
func (o *runOptions) fillIn(spec *api.RunSpec, src *source, l lang) {
	templates, res := fill.Apply(spec.Graph, spec.Templates, src.pasted)
	spec.Templates = templates
	spec.Skip = slices.DeleteFunc(slices.Clone(spec.Skip), func(id domain.ID) bool { return slices.Contains(res.Completed, id) })
	from := pastedFrom(o.curl, l)
	if len(res.Filled) > 0 {
		names := stepNames(*spec, res.Filled, l)
		src.notes = append(src.notes, l.say("Filled in "+names+" from "+from+".", from+"에서 가져와 채운 단계: "+names+"."))
	}
	kept := slices.DeleteFunc(slices.Clone(res.Filled), func(id domain.ID) bool { return res.Kept[id] == "" })
	if len(kept) > 0 {
		names := stepNames(*spec, kept, l)
		src.notes = append(src.notes, l.say(
			"Visitors ask for many addresses here, so the pasted one is not used: "+names+".",
			"여러 주소로 보내는 단계라서 붙여 넣은 주소는 쓰지 않아요: "+names+"."))
	}
	if o.authSource != "" { // every visitor brings a token, which goes there
		res.Auth = slices.DeleteFunc(res.Auth, func(name string) bool { return strings.EqualFold(name, "Authorization") })
	}
	if len(res.Auth) > 0 {
		names := strings.Join(res.Auth, ", ")
		src.notes = append(src.notes, l.say(
			"The login in "+from+" ("+names+") goes with every step.",
			from+"에 있던 로그인 정보("+names+")는 모든 단계에 함께 보내요."))
	}
	var strangers, broken []string
	for _, u := range res.Unused {
		if u.Why == nil {
			strangers = append(strangers, u.Request)
		} else {
			broken = append(broken, u.Request+" ("+u.Why[string(l)]+")")
		}
	}
	if len(strangers) > 0 {
		src.notes = append(src.notes, l.say(
			"Not used, because no step of this journey is like it: "+some(strangers, l)+".",
			"이 여정에 맞는 단계가 없어서 쓰지 않은 요청: "+some(strangers, l)+"."))
	}
	if len(broken) > 0 {
		src.notes = append(src.notes, l.say(
			"These can't be sent again: "+some(broken, l)+".",
			"다시 보낼 수 없는 요청: "+some(broken, l)+"."))
	}
}

// sentEmpty warns about steps that write something but have nothing to write, "" when
// there are none. Most servers refuse such a request, and nobody gets past the step. It
// is read before a run as well as by those who only look at the journey.
func sentEmpty(ready api.RunSpec, src source, l lang) string {
	empty := fill.Missing(ready.Graph, ready.Templates)
	if len(empty) == 0 || src.kind != kindLog && src.kind != kindRequest {
		return "" // a file of any other kind knows what is sent
	}
	names := stepNames(ready, empty, l)
	if src.pasted != nil {
		return l.say("Still empty: "+names+".", "아직 비어 있는 단계: "+names+".")
	}
	en, ko := "these steps go out empty: ", "이 단계는 빈 채로 보내요: "
	if len(empty) == 1 {
		en = "this step goes out empty: "
	}
	if src.kind == kindLog {
		en, ko = "a log does not record what people send, so "+en, "로그에는 사람들이 보낸 내용이 남지 않아서, "+ko
	}
	en = strings.ToUpper(en[:1]) + en[1:]
	return l.say(
		en+names+". To fill them in, right-click the request in the browser's network tab, choose Copy as cURL, paste it into a file and add --curl <file>. To leave them out, use --skip.",
		ko+names+". 채우려면 브라우저의 네트워크 탭에서 요청을 오른쪽 클릭하고 cURL로 복사해 파일에 붙여 넣은 뒤 --curl <파일>을 붙이세요. 빼려면 --skip을 쓰세요.")
}

func loginNote(l lang) string {
	return l.say(
		"Visitors have to sign in here. With a token at hand, put it into $TOKEN and add --auth-source env:TOKEN. Signed in in your browser? Copy a request there as cURL, paste it into a file and add --curl <file>.",
		"로그인이 필요한 여정이에요. 토큰이 있으면 $TOKEN에 넣고 --auth-source env:TOKEN을 붙이세요. 브라우저에서 로그인해 두었다면 요청 하나를 cURL로 복사해 파일에 붙여 넣고 --curl <파일>을 붙이세요.")
}

func stepNames(spec api.RunSpec, ids []domain.ID, l lang) string {
	var names []string
	for _, id := range ids {
		names = append(names, spec.StepLabel(id))
	}
	return some(names, l)
}

// some lists a few names and counts the others.
func some(names []string, l lang) string {
	const most = 5
	if more := len(names) - most; more > 0 {
		return strings.Join(names[:most], ", ") + l.say(fmt.Sprintf(" and %d more", more), fmt.Sprintf(" 외 %d개", more))
	}
	return strings.Join(names, ", ")
}
