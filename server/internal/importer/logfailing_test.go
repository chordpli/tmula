package importer

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"
)

// TestWhatWasBrokenAlready: the log knows which addresses fail whatever the load, and
// whoever reads the result should know it too.
func TestWhatWasBrokenAlready(t *testing.T) {
	const googlebot = "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
	times := func(n int, request string) []string { return slices.Repeat([]string{request}, n) }
	// Every product is asked for ten times, and one time in five it fails.
	shaky := many(100, func(i int) string {
		if i%5 == 0 {
			return fmt.Sprintf("GET /items/%d 503", i/10)
		}
		return fmt.Sprintf("GET /items/%d", i/10)
	})
	fine := many(40, func(i int) string { return fmt.Sprintf("GET /items/%d", i%8) })
	for name, c := range map[string]struct {
		visitor, crawler []string
		want             []Failing
	}{
		"one product of many": {
			visitor: slices.Concat(times(6, "GET /items/113 500"), fine),
			want:    []Failing{{"GET", "/items/113", 500, 6, 6}},
		},
		"a product that broke halfway": {
			visitor: slices.Concat(times(11, "GET /items/113"), fine, times(4, "GET /items/113 500"), fine),
			want:    []Failing{{"GET", "/items/113", 500, 4, 15}},
		},
		"a product that was repaired": {
			visitor: slices.Concat(times(2, "GET /items/113 500"), fine, fine, []string{"GET /items/113 500", "GET /items/113"}),
		},
		"two products of three": {
			visitor: slices.Concat(times(30, "GET /items/1"), times(4, "GET /items/2 500"), times(3, "GET /items/3 500")),
			want:    []Failing{{"GET", "/items/2", 500, 4, 4}, {"GET", "/items/3", 500, 3, 3}},
		},
		"a step now and then": {
			visitor: many(100, func(i int) string {
				if i%10 < 3 {
					return "POST /checkout 500"
				}
				return "POST /checkout"
			}),
			want: []Failing{{"POST", "/checkout", 500, 30, 100}},
		},
		"a step since a while ago": {
			visitor: slices.Concat(times(97, "GET /me"), times(3, "GET /me 502")),
			want:    []Failing{{"GET", "/me", 502, 3, 100}},
		},
		"every product now and then": {
			visitor: shaky,
			want:    []Failing{{"GET", "/items/{id}", 503, 20, 100}},
		},
		// One product in a hundred has three failures at the end by chance.
		"a product with bad luck": {
			visitor: slices.Concat(shaky, times(7, "GET /items/3"), times(3, "GET /items/3 503")),
			want:    []Failing{{"GET", "/items/{id}", 503, 23, 110}},
		},
		"both, the worst first": {
			visitor: slices.Concat(shaky, times(30, "GET /items/113 500")),
			want:    []Failing{{"GET", "/items/{id}", 500, 50, 130}, {"GET", "/items/113", 500, 30, 30}},
		},
		"most products": {
			visitor: []string{"GET /items/1", "GET /items/2 500", "GET /items/2 500", "GET /items/2 500", "GET /items/3 500", "GET /items/3 500", "GET /items/3 500"},
			want:    []Failing{{"GET", "/items/{id}", 500, 6, 7}},
		},
		"a step that never worked": {
			visitor: append(times(4, "GET /report 502"), "GET /"),
			want:    []Failing{{"GET", "/report", 502, 4, 4}},
		},
		// What was searched for is nobody's business.
		"with a query": {
			visitor: []string{"GET /search?q=hat", "GET /search?q=kim+minsu 500", "GET /search?q=red 500", "GET /search?q=ann 500"},
			want:    []Failing{{"GET", "/search", 500, 3, 4}},
		},
		"with several statuses": {
			visitor: []string{"GET /a 500", "GET /a 502", "GET /a 502", "GET /a 404", "GET /a", "GET /b 503", "GET /b 500", "GET /b 503", "GET /b 500"},
			want:    []Failing{{"GET", "/b", 500, 4, 4}, {"GET", "/a", 502, 3, 5}},
		},
		"bad luck": {
			visitor: slices.Concat(times(50, "GET /"), times(3, "GET / 502"), times(50, "GET /"), []string{"GET /items/1", "GET /items/2 500", "GET /items/2 500", "GET /gone 404", "GET /gone 404", "GET /gone 404"}),
		},
		"only crawlers noticed": {
			visitor: []string{"GET /"},
			crawler: times(9, "GET /old 500"),
		},
		"only a scanner noticed": {
			visitor: slices.Concat([]string{"GET /.env", "GET /.git/config", "GET /wp-login.php"}, times(9, "GET /solr/admin 502")),
			crawler: []string{"GET /"},
		},
	} {
		log := journeyOf(somebody{"198.18.0.1", safari}, 0, c.visitor...) + journeyOf(somebody{"198.18.0.2", googlebot}, 0, c.crawler...)
		if _, stats := learnFrom(t, log); !slices.Equal(stats.Failing, c.want) {
			t.Errorf("%s: %v\nwant %v", name, stats.Failing, c.want)
		}
	}
}

func TestOnlyTheWorstAreListed(t *testing.T) {
	var requests []string
	for i := range 30 {
		requests = append(requests, slices.Repeat([]string{fmt.Sprintf("GET /page-%c%c 500", 'a'+i/10, 'a'+i%10)}, 3+i%15)...)
	}
	log := journeyOf(somebody{"198.18.0.1", safari}, time.Hour, append(requests, "GET /")...)
	_, stats := learnFrom(t, log)
	if len(stats.Failing) != maxFailing {
		t.Fatalf("%d are listed, want %d", len(stats.Failing), maxFailing)
	}
	if first, last := stats.Failing[0], stats.Failing[maxFailing-1]; first.Failed != 17 || last.Failed != 13 || first.Path > stats.Failing[1].Path {
		t.Errorf("from %+v to %+v, want the worst first and those that are as bad in order of their names", first, last)
	}
	if _, again := learnFrom(t, log); !reflect.DeepEqual(again.Failing, stats.Failing) {
		t.Errorf("the same log gives two lists:\n%v\n%v", stats.Failing, again.Failing)
	}
}
