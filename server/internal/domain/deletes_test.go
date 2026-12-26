package domain

import "testing"

func TestDeletes(t *testing.T) {
	for request, want := range map[[2]string]bool{
		{"DELETE", "/items/7"}:                        true,
		{"delete", "/items/{id}"}:                     true,
		{"POST", "/account/delete"}:                   true,
		{"POST", "/posts/{id}/delete"}:                true,
		{"POST", "/posts/delete/7?sure=1"}:            true,
		{"POST", "/deleteUser"}:                       true,
		{"POST", "/api/user_delete.do"}:               true,
		{"PUT", "/cart/remove-from-cart"}:             true,
		{"POST", "/%EA%B8%80/%EC%82%AD%EC%A0%9C"}:     true, // /글/삭제
		{"GET", "/board/delete.php?no=7"}:             true, // old ones do it with a mere link
		{"GET", "/posts/7/delete"}:                    true,
		{"POST", "/orders"}:                           false,
		{"POST", "/orders/7/cancel"}:                  false,
		{"POST", "/search?q=delete"}:                  false,
		{"POST", "/undelete"}:                         false,
		{"GET", "/items/{delete}"}:                    false,
		{"GET", "/items/removed"}:                     false,
		{"GET", "/items/remove-before-flight-tag"}:    false,
		{"GET", "/help/how-to-delete-a-post"}:         false,
		{"POST", "/help/how-to-delete-a-post/thanks"}: false,
		{"GET", "/"}:                                  false,
	} {
		if got := Deletes(request[0], request[1], ""); got != want {
			t.Errorf("%s %s: %v", request[0], request[1], got)
		}
	}
	if !Deletes("POST", "/users/{id}/off", "deleteUser") || Deletes("POST", "/users/{id}/off", "switchUserOff") {
		t.Error("the name of the operation does not count")
	}
}
