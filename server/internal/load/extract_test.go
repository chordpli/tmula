package load

import (
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

func TestExtractVariablesReadsJSONPaths(t *testing.T) {
	got, err := ExtractVariables([]byte(`{
		"items": [{"id": "p7"}],
		"cart": {"id": 42},
		"ok": true,
		"tags": ["sale", "new"]
	}`), map[string]string{
		"productId": "items.0.id",
		"cartId":    "$.cart.id",
		"ok":        "ok",
		"tags":      "tags",
	})
	if err != nil {
		t.Fatalf("ExtractVariables: %v", err)
	}
	want := map[string]string{
		"productId": "p7",
		"cartId":    "42",
		"ok":        "true",
		"tags":      `["sale","new"]`,
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("extracted %s = %q, want %q", k, got[k], v)
		}
	}
}

func TestExtractVariablesMissingPathErrors(t *testing.T) {
	_, err := ExtractVariables([]byte(`{"item":{"sku":"s-9"},"ok":true}`), map[string]string{"productId": "item.id", "again": "item.sku", "cart": "cart.0"})
	words := domain.InWords(err)
	if words[domain.English] != "the answer has no cart.0 (for cart) and no item.id (for productId), but: item.sku, ok" ||
		words[domain.Korean] != "응답에 없는 값이 있어요: cart.0(cart에 쓸 값), item.id(productId에 쓸 값). 응답에 있는 것: item.sku, ok" {
		t.Errorf("got %v, want everything that is missing and the names of what is there", words)
	}
	if _, err := ExtractVariables([]byte("<html>"), map[string]string{"id": "item.id"}); err == nil || domain.InWords(err) == nil {
		t.Errorf("a page instead of JSON: %v", err)
	}
}
