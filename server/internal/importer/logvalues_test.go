package importer

import (
	"fmt"
	"math/rand"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// patternsOf runs paths through the two stages that turn them into steps. Every
// path is one that was read and worked.
func patternsOf(paths []string) []string {
	root := &branch{}
	shapes := make([][]string, 0, len(paths))
	for _, p := range paths {
		segs, _ := shapeOf(p)
		root.add(segs, 1, true)
		shapes = append(shapes, segs)
	}
	root.foldAll("")
	seen := map[string]bool{}
	var out []string
	for _, segs := range shapes {
		if pattern := root.resolve(segs); !seen[pattern] {
			seen[pattern] = true
			out = append(out, pattern)
		}
	}
	slices.Sort(out)
	return out
}

// namer invents words and ids. They are made up on the spot so that no list of
// known words can recognize them.
type namer struct{ *rand.Rand }

func (n namer) word() string {
	var b strings.Builder
	for range 2 + n.Intn(2) {
		b.WriteByte("bdfgklmnprstvz"[n.Intn(14)])
		b.WriteByte("aeiou"[n.Intn(5)])
	}
	b.WriteByte("lnrst"[n.Intn(5)])
	return b.String()
}

func (n namer) slug(words int) string {
	parts := make([]string, words)
	for i := range parts {
		parts[i] = n.word()
	}
	return strings.Join(parts, "-")
}

func (n namer) random(alphabet string, length int) string {
	b := make([]byte, length)
	for i := range b {
		b[i] = alphabet[n.Intn(len(alphabet))]
	}
	return string(b)
}

const (
	hexDigits = "0123456789abcdef"
	base32    = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	base62    = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

// many makes n paths of one kind.
func many(n int, path func(i int) string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = path(i)
	}
	return out
}

func TestValuesFoldAndStructureStays(t *testing.T) {
	n := namer{rand.New(rand.NewSource(3))}
	fixed := func(paths string) []string { return strings.Fields(paths) }
	join := func(lists ...[]string) []string { return slices.Concat(lists...) }

	nouns := fixed(`users orders products carts invoices payments refunds shipments returns reviews coupons
		banners categories brands stores warehouses suppliers employees roles permissions audits reports exports
		imports settings features flags sessions devices notifications messages threads comments likes follows
		feeds searches tags uploads webhooks`)
	calls := []string{}
	for _, verb := range fixed("get list create update delete") {
		for _, noun := range fixed("user order product cart invoice payment refund shipment") {
			calls = append(calls, verb+"-"+noun)
		}
	}
	camel := make([]string, len(calls))
	for i, c := range calls {
		verb, noun, _ := strings.Cut(c, "-")
		camel[i] = verb + strings.ToUpper(noun[:1]) + noun[1:]
	}
	under := func(prefix string, names []string) []string {
		return many(len(names), func(i int) string { return prefix + names[i] })
	}
	pairs := many(40, func(i int) string { return strings.TrimSuffix(nouns[i], "s") + "-" + nouns[(i+7)%40] })
	programs := many(60, func(i int) string { return nouns[i%40] + []string{"List.do", "View.do"}[i/40] })
	sorted := func(paths []string) []string {
		out := slices.Clone(paths)
		slices.Sort(out)
		return out
	}

	cases := []struct {
		name  string
		paths []string
		want  []string
	}{
		{"forty endpoints of a REST API stay forty", under("/api/", nouns), sorted(under("/api/", nouns))},
		{"forty endpoints with longer names", under("/api/", pairs), sorted(under("/api/", pairs))},
		{"forty calls in kebab case", under("/api/", calls), sorted(under("/api/", calls))},
		{"forty calls in camel case", under("/api/", camel), sorted(under("/api/", camel))},
		{"calls below a version", under("/v1/", camel), sorted(under("/v1/", camel))},
		{"dotted calls", under("/rpc/", many(40, func(i int) string { return strings.ReplaceAll(calls[i], "-", ".") })),
			sorted(under("/rpc/", many(40, func(i int) string { return strings.ReplaceAll(calls[i], "-", ".") })))},
		{"calls below what they are for", under("/shop/orders/", camel), sorted(under("/shop/orders/", camel))},
		{"pages of a program", under("/shop/", programs), sorted(under("/shop/", programs))},

		{"numbers and what is below them",
			join(many(30, func(i int) string { return fmt.Sprintf("/users/%d", i+1) }),
				many(30, func(i int) string { return fmt.Sprintf("/users/%d/orders/%d", i+1, 900+i) }),
				fixed("/users/me /users/search /users")),
			fixed("/users /users/me /users/search /users/{id} /users/{id}/orders/{id}")},
		{"product names",
			join(many(60, func(int) string { return "/products/" + n.word() }), fixed("/products/search /products/new /products /cart /checkout")),
			fixed("/cart /checkout /products /products/new /products/search /products/{name}")},
		{"product names in two words",
			join(many(12, func(int) string { return "/product/" + n.slug(2) }), fixed("/product/search")),
			fixed("/product/search /product/{name}")},
		{"what belongs to a product",
			join(many(40, func(int) string { return "/shop/items/" + n.slug(2) + "/reviews" }), many(40, func(int) string { return "/shop/items/" + n.slug(2) })),
			fixed("/shop/items/{name} /shop/items/{name}/reviews")},
		{"user names",
			many(80, func(i int) string {
				return "/users/" + []string{n.word(), n.word() + "_" + n.word(), n.word() + fmt.Sprint(n.Intn(99))}[i%3] + "/profile"
			}),
			fixed("/users/{name}/profile")},
		{"handles, and titles with an id behind them",
			join(many(30, func(int) string { return "/@" + n.word() + "/" + n.slug(5) + "-" + n.random(hexDigits, 12) }), fixed("/@alice/how-i-learned-to-love-dfdccde112bf")),
			fixed("/@{name}/{name}")},
		{"order numbers", many(20, func(i int) string { return fmt.Sprintf("/orders/ORD-2024-%04d", i) }), fixed("/orders/{id}")},
		{"dates", many(20, func(i int) string { return fmt.Sprintf("/calendar/2024-05-%02d", i+1) }), fixed("/calendar/{date}")},
		{"e-mail addresses", many(5, func(int) string { return "/accounts/" + n.word() + "@example.com" }), fixed("/accounts/{email}")},
		{"UUIDs", many(5, func(int) string {
			return fmt.Sprintf("/orders/%s-%s-4%s-a%s-%s", n.random(hexDigits, 8), n.random(hexDigits, 4), n.random(hexDigits, 3), n.random(hexDigits, 3), n.random(hexDigits, 12))
		}), fixed("/orders/{id}")},
		{"ULIDs", many(20, func(int) string { return "/orders/01" + n.random(base32, 24) }), fixed("/orders/{id}")},
		{"nanoids", many(200, func(int) string { return "/r/" + n.random(base62+"_-", 21) }), fixed("/r/{id}")},
		{"short links, also one that has no digit",
			join(many(200, func(int) string { return "/" + n.random(base62, 8) }), fixed("/VxStGXRw /login /imprint")), fixed("/imprint /login /{id}")},
		{"short random ids", many(200, func(int) string { return "/r/" + n.random(base62, 8) }), fixed("/r/{id}")},
		{"ids with a prefix", many(100, func(int) string { return "/customers/cus_" + n.random(base62, 14) }), fixed("/customers/{id}")},
		{"mongo ids", many(20, func(int) string { return "/posts/" + n.random(hexDigits, 24) }), fixed("/posts/{id}")},
		{"Korean product names",
			join(many(60, func(i int) string {
				return "/상품/" + url.PathEscape(string(rune('가'+i*37))+string(rune('나'+i*11)))
			}), fixed("/장바구니 /상품/전체")),
			fixed("/상품/{name} /상품/전체 /장바구니")},
		{"pages with names that are not English stay like all others",
			fixed("/ /%EA%B2%B0%EC%A0%9C /%ea%b2%b0%ec%a0%9c /결제 /장바구니 /로그인 /カート /kasse/übersicht /оплата /café"),
			fixed("/ /café /kasse/übersicht /оплата /カート /결제 /로그인 /장바구니")},
		{"titles that are not English, at the top of the site",
			join(many(60, func(i int) string {
				return "/" + string([]rune{'가' + rune(i*37), '나' + rune(i*11), '-', '다' + rune(i*53), '라' + rune(i*7)})
			}), fixed("/장바구니 /소개")),
			fixed("/{name} /소개 /장바구니")},
		{"a blog",
			join(many(60, func(i int) string { return fmt.Sprintf("/2024/%02d/%s/", 1+i%12, n.slug(4)) }),
				many(20, func(int) string { return "/category/" + n.word() }), many(30, func(int) string { return "/tag/" + n.word() }), fixed("/about /contact")),
			fixed("/about /category/{name} /contact /tag/{name} /{year}/{month}/{name}")},
		{"articles at the top of the site",
			join(many(60, func(int) string { return "/" + n.slug(5) }), fixed("/about /contact /cart /my-account")),
			fixed("/about /cart /contact /my-account /{name}")},
		{"products ending in .html",
			join(many(60, func(int) string { return "/" + n.slug(3) + ".html" }), fixed("/checkout/cart /customer/account")),
			fixed("/checkout/cart /customer/account /{name}.html")},
		{"the pages of a site", fixed("/about /contact /pricing /blog /careers /team /press /security /customers /partners /login /signup /docs /status /terms-of-service /privacy-policy /cookie-policy /how-it-works"),
			sorted(fixed("/about /contact /pricing /blog /careers /team /press /security /customers /partners /login /signup /docs /status /terms-of-service /privacy-policy /cookie-policy /how-it-works"))},
		{"a site in several languages",
			join(many(30, func(i int) string { return fmt.Sprintf("/%s/products/%d", []string{"en", "ko", "pt-BR"}[i%3], i) }), fixed("/en/cart /ko/cart /pt-BR/cart")),
			fixed("/{lang}/cart /{lang}/products/{id}")},
		{"controllers and actions",
			join(many(20, func(i int) string { return fmt.Sprintf("/Product/Details/%d", i) }), fixed("/Home/Index /Product/List /Account/Login /Cart/Add")),
			fixed("/Account/Login /Cart/Add /Home/Index /Product/Details/{id} /Product/List")},
		{"actions among numbers",
			join(many(40, func(i int) string { return fmt.Sprintf("/orders/%d", i) }), fixed("/orders/export /orders/pending /orders/unpaid /orders/late /orders/today /orders/disputed /orders/drafts /orders/open /orders/closed /orders/returned /orders/paid /orders/shipped")),
			fixed("/orders/closed /orders/disputed /orders/drafts /orders/export /orders/late /orders/open /orders/paid /orders/pending /orders/returned /orders/shipped /orders/today /orders/unpaid /orders/{id}")},
		{"versions stay", fixed("/api/v1/users/1 /api/v2/users/2 /api/v2beta1/users/3"), fixed("/api/v1/users/{id} /api/v2/users/{id} /api/v2beta1/users/{id}")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := patternsOf(tc.paths)
			if !slices.Equal(got, tc.want) {
				t.Errorf("%d paths became %d steps, want %d\ngot  %s\nwant %s", len(tc.paths), len(got), len(tc.want), strings.Join(got, " "), strings.Join(tc.want, " "))
			}
		})
	}
}
