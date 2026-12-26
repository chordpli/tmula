package load

import (
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

// A number that came as a number goes out as a number. One that came as text stays text,
// and so does what stands inside a longer text.
func TestValuesKeepTheirType(t *testing.T) {
	vars, err := ExtractVariables([]byte(`{"id":5,"big":12345678901234567890,"price":1.10,"ok":true,"none":null,"cart":{"id":"{{a}}"},"code":"0042"}`),
		map[string]string{"id": "id", "big": "big", "price": "price", "ok": "ok", "none": "none", "cart": "cart", "code": "code"})
	if err != nil {
		t.Fatal(err)
	}
	vars["changed"], vars[asRead("changed")] = "seven", "7"
	for body, want := range map[string]string{
		`{"id":"{{.id}}","big":"{{ .big }}","price": "{{.price}}"}`:      `{"id":5,"big":12345678901234567890,"price": 1.10}`,
		`["{{.ok}}","{{.none}}" , "{{.cart}}"]`:                          `[true,null , {"id":"{{a}}"}]`,
		`{"code":"{{.code}}","id":{{.id}}}`:                              `{"code":"0042","id":5}`,
		`{"note":"item {{.id}}","all":"{{.id}}{{.id}}"}`:                 `{"note":"item 5","all":"55"}`,
		`{"said":"\"{{.id}}\"","{{.id}}":1,"a":{"b":0,"{{.id}}" : "x"}}`: `{"said":"\"5\"","5":1,"a":{"b":0,"5" : "x"}}`,
		`{"now":"{{.changed}}"}`:                                         `{"now":"seven"}`,
		`<a id="{{.id}}">`:                                               `<a id="5">`,
		`{{with .id}}{"id":"{{.}}"}{{end}}`:                              `{"id":"5"}`,
		`id={{.id}}&none={{.none}}`:                                      `id=5&none=`,
	} {
		req, err := Render(domain.APITemplate{Method: "POST", Path: "/p/{{.id}}", PayloadTemplate: body}, "http://t", domain.Credential{}, vars)
		if err != nil {
			t.Errorf("%s: %v", body, err)
			continue
		}
		if string(req.Body) != want || req.URL != "http://t/p/5" {
			t.Errorf("%s became %s for %s, want %s", body, req.Body, req.URL, want)
		}
	}
}

// A path with a value in it was written by a person, who does not want the addresses of the
// log any more. They used to be asked for all the same.
func TestAPathWithAValueGoesBeforeTheSeenOnes(t *testing.T) {
	seen := map[string]int{"/orders/7": 3, "/orders/8": 1}
	got := newPathPickers(map[domain.ID]domain.APITemplate{
		"learned": {Path: "/orders/7", Seen: seen},
		"edited":  {Path: "/orders/{{.orderId}}", Seen: seen},
	})
	if got["learned"] == nil || got["edited"] != nil {
		t.Errorf("addresses are picked for %v, want only the learned step", got)
	}
}
