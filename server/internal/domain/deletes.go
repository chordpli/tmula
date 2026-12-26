package domain

import (
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/mask"
)

// Deletes reports whether a request deletes something, which a test must not do unasked.
// Many servers have no method for it, but the address says so, or the name that somebody
// gave to the operation: POST /account/delete, GET /posts/remove.php?id=7, deleteUser.
func Deletes(method, address, name string) bool {
	if strings.EqualFold(method, http.MethodDelete) || namesDeleting(mask.Words(name)) {
		return true
	}
	address, _, _ = strings.Cut(address, "?")
	if plain, err := url.PathUnescape(address); err == nil {
		address = plain
	}
	reads := strings.EqualFold(method, http.MethodGet) || strings.EqualFold(method, http.MethodHead)
	return slices.ContainsFunc(strings.Split(address, "/"), func(part string) bool {
		if strings.HasPrefix(part, "{") {
			return false
		}
		words := mask.Words(strings.TrimSuffix(part, path.Ext(part)))
		// A page can have it in its title: /help/how-to-delete-a-post,
		// /items/remove-before-flight-keychain.
		return (!reads || len(words) <= 2) && namesDeleting(words)
	})
}

// namesDeleting looks where the verb of a name stands: deleteUser, user_delete.
func namesDeleting(words []string) bool {
	verb := func(w string) bool {
		return slices.Contains([]string{"delete", "remove", "destroy", "erase", "purge", "unregister", "삭제"}, w)
	}
	return len(words) > 0 && (verb(words[0]) || verb(words[len(words)-1]))
}
