package importer

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/chordpli/tmula/server/internal/mask"
)

// Some values cannot be told from page names by looking at one: /products/umbrella
// is a product, /products/search is not. They are told by their number and by the
// company they keep. The paths that worked form a tree; where a position in it has
// more different segments than a program has pages, the segments are values.
//
// Every segment votes by how much it looks like a value, and a position with enough
// votes is folded into one placeholder.
const (
	enoughVotes = 100
	plainVote   = 2  // umbrella: fifty of these are enough
	partVote    = 5  // per separator or number, so twenty names like red-shoes are enough
	maxPartVote = 25 // a title is one value, however long it is
	randomVote  = 40 // aZ3kP9: short, but nobody names a page like that
	// Below a word like "products" or "tags" values are what one expects.
	enoughInCollection = 20
	// The top of a site is where its own pages are, dozens of them; but some sites
	// have their articles or their members there. An API has nothing but names of its
	// own at the top. In both places it takes many names of the same kind.
	//
	// Folding too much costs less than folding too little: the paths stay in the
	// scenario as inputs, while steps beyond the limit are lost.
	enoughOnSite = 250
	enoughInAPI  = 1000
)

// The kinds of segments that are no certain value.
const (
	plainKind  = iota // one word
	slugKind          // two parts: red-shoes
	titleKind         // three
	longKind          // more
	randomKind        // short and random
	verbKind          // getUser says what it does, so it is a call
	allKinds
)

// branch is a position in the tree of paths.
type branch struct {
	next map[string]*branch
	uses int
	read bool // somebody GETs this path or one below it
	// folded maps the segments that became a placeholder to it.
	folded map[string]string
	// values and names say, by ending, what a value and what a name nobody has seen
	// working become here.
	values, names map[string]string
}

// put makes seg lead to kid. Most branches are ends, a million of them in the log of a
// wiki, so a map is only made for those that are not.
func (b *branch) put(seg string, kid *branch) {
	if b.next == nil {
		b.next = map[string]*branch{}
	}
	b.next[seg] = kid
}

func (b *branch) add(segs []string, uses int, read bool) {
	b.uses += uses
	b.read = b.read || read
	if len(segs) == 0 {
		return
	}
	kid := b.next[segs[0]]
	if kid == nil {
		kid = &branch{}
		b.put(segs[0], kid)
	}
	kid.add(segs[1:], uses, read)
}

func (b *branch) merge(o *branch) {
	b.uses += o.uses
	b.read = b.read || o.read
	for seg, kid := range o.next {
		if have := b.next[seg]; have != nil {
			have.merge(kid)
		} else {
			b.put(seg, kid)
		}
	}
}

// foldAll goes through the tree from the top, so that what a fold brings together
// counts as evidence for the positions below it.
func (b *branch) foldAll(parent string) {
	if b.next == nil {
		return
	}
	b.folded, b.values, b.names = map[string]string{}, map[string]string{}, map[string]string{}
	b.foldLanguages(parent)
	byEnding := map[string][]string{} // /news/{name}.html and /news/archive stay apart
	for seg := range b.next {
		if !strings.HasPrefix(seg, "@") { // /@alice is a profile, whatever else is there
			_, ending := splitType(seg)
			byEnding[ending] = append(byEnding[ending], seg)
		}
	}
	for ending, segs := range byEnding {
		slices.Sort(segs)
		b.fold(parent, ending, segs)
	}
	for seg, kid := range b.next {
		kid.foldAll(seg)
	}
}

// fold decides which of the segments with one ending are values.
func (b *branch) fold(parent, ending string, segs []string) {
	type value struct{ seg, name string }
	var values []value
	numbers := 0             // uses of the numbers among the certain values
	titles := false          // whether there are titles among them
	lengths := map[int]int{} // how many random ids have which length
	for _, seg := range segs {
		stem := strings.TrimSuffix(seg, ending)
		length, isValue := placeholder(stem)
		if isValue {
			values = append(values, value{seg, withoutLength(stem)})
			lengths[length] += 3
			titles = titles || stem == "{name}"
			if stem == "{id}" {
				numbers += b.next[seg].uses
			}
		} else if kind, _ := kindOf(stem); kind == randomKind {
			lengths[utf8.RuneCountInString(stem)]++
		}
	}
	certain := len(values)

	var kinds [allKinds][]value
	var votes [allKinds]int
	sum := 0
	for _, seg := range segs {
		stem := strings.TrimSuffix(seg, ending)
		if _, isValue := placeholder(stem); isValue || pageNames[strings.ToLower(stem)] {
			continue
		}
		kind, vote := kindOf(stem)
		if n := utf8.RuneCountInString(stem); n >= 5 && lengths[n] >= 3 && !strings.Contains(stem, ".") {
			// As long as the random ids beside it: one that happens to have no digit.
			kind, vote = randomKind, randomVote
		}
		if kind == plainKind && (!b.next[seg].read || 2*numbers > b.uses) {
			// A word that is only written to is an action, and so is a word among
			// numbers: /orders/57, /orders/export.
			continue
		}
		v := value{seg, "{name}"}
		if kind == randomKind {
			v.name = "{id}"
		}
		if kind == longKind && titles {
			values = append(values, v)
			continue
		}
		kinds[kind] = append(kinds[kind], v)
		votes[kind] += vote
		sum += vote
	}

	need, together := enoughVotes, true
	switch {
	case isAPIRoot(parent) || programTypes[ending]:
		need, together = enoughInAPI, false
	case parent == "" || isLanguage(parent):
		need, together = enoughOnSite, false
	case isCollection(parent):
		need = enoughInCollection
	}
	if together {
		if sum >= need {
			values = append(values, slices.Concat(kinds[:]...)...)
		}
	} else if slices.Max(votes[:]) >= need {
		for kind, k := range kinds {
			if votes[kind] >= enoughVotes {
				values = append(values, k...)
			}
		}
	}
	if len(values) == 0 {
		return
	}

	// A position holds one kind of value: /users/42 and /users/alice are the same
	// page. The commoner one gives the name.
	name, most := "", -1
	uses := map[string]int{}
	into := &branch{}
	for _, v := range values {
		if uses[v.name] += b.next[v.seg].uses; uses[v.name] > most {
			name, most = v.name, uses[v.name]
		}
		into.merge(b.next[v.seg])
	}
	name += ending
	for _, v := range values {
		delete(b.next, v.seg)
		b.folded[v.seg] = name
	}
	b.next[name] = into
	b.values[ending] = name
	if len(values) > certain {
		b.names[ending] = name
	}
}

// foldLanguages folds /en/… and /ko/… into /{lang}/…: the same pages twice, which
// would make every step of the journey twice.
func (b *branch) foldLanguages(parent string) {
	if parent != "" && !isAPIRoot(parent) {
		return
	}
	var langs []string
	pages := map[string]int{}
	shared := false
	for seg, kid := range b.next {
		if !isLanguage(seg) {
			continue
		}
		langs = append(langs, seg)
		for page := range kid.next {
			pages[page]++
			shared = shared || pages[page] > 1
		}
	}
	if !shared {
		return
	}
	into := &branch{}
	for _, seg := range langs {
		into.merge(b.next[seg])
		delete(b.next, seg)
		b.folded[seg] = "{lang}"
	}
	b.next["{lang}"] = into
}

// resolve gives a path its final pattern.
func (b *branch) resolve(segs []string) string {
	if len(segs) == 0 {
		return "/"
	}
	var out strings.Builder
	for _, seg := range segs {
		if b != nil {
			if b.next[seg] == nil {
				seg = b.replace(seg)
			}
			b = b.next[seg]
		}
		out.WriteByte('/')
		out.WriteString(withoutLength(seg))
	}
	return out.String()
}

// replace returns the placeholder for a segment. One that no working path has, such
// as a product that is gone, is a value where such values are expected.
func (b *branch) replace(seg string) string {
	if to, ok := b.folded[seg]; ok {
		return to
	}
	stem, ending := splitType(seg)
	if _, isValue := placeholder(stem); isValue {
		if to, ok := b.values[ending]; ok {
			return to
		}
	} else if _, vote := kindOf(stem); vote > plainVote {
		if to, ok := b.names[ending]; ok {
			return to
		}
	}
	return seg
}

// placeholder reports whether a segment is one that valueName put there, and the
// length it carries for a random id.
func placeholder(stem string) (length int, ok bool) {
	if !strings.HasPrefix(stem, "{") {
		return 0, false
	}
	if i := strings.IndexByte(stem, ':'); i >= 0 {
		for _, c := range stem[i+1 : len(stem)-1] {
			length = 10*length + int(c-'0')
		}
	}
	return length, true
}

var lengthRE = regexp.MustCompile(`:\d+\}`)

func withoutLength(seg string) string { return lengthRE.ReplaceAllString(seg, "}") }

// kindOf tells how a segment that is no certain value looks, and how strongly that
// speaks for a value.
func kindOf(stem string) (kind, vote int) {
	t := traitsOf(stem)
	n := t.letters + t.digits
	if t.digits > 0 && n >= 5 && (2*t.parts >= n || t.hex && n >= 7) {
		return randomKind, randomVote
	}
	parts := strings.Count(stem, "-") + strings.Count(stem, "_")
	if t.digits > 0 {
		parts++
	}
	if names := mask.Words(stem); len(names) > 1 && parts < longKind && verbs[names[0]] {
		return verbKind, 0
	}
	if parts == 0 {
		return plainKind, plainVote
	}
	return min(parts, longKind), min(parts*partVote, maxPartVote)
}

var (
	verbs = words(`get set list create add new update edit modify change delete remove clear reset find search query fetch load save
		store submit send post put check validate verify confirm cancel approve reject start stop run execute process sync import
		export upload download calculate compute count generate convert is has can register login logout sign forgot refresh
		request mark move copy toggle enable disable assign apply track log batch bulk`)
	// pageNames are pages wherever they are found, also between values.
	pageNames = words(`new create add edit update delete remove search filter sort list all me self mine current
		login logout signin signout signup register password forgot reset profile account settings preferences
		notifications messages dashboard admin home index about contact help faq support terms privacy legal pricing features
		cart basket checkout order orders payment payments shipping history favorites wishlist compare popular trending
		latest recent featured bestsellers sale deals count stats summary overview export import upload download batch bulk
		validate verify confirm cancel feed rss archive archives page pages category categories tag tags explore discover
		reviews comments
		로그인 로그아웃 회원가입 검색 목록 전체 신상품 인기 추천 베스트 할인 장바구니 주문 결제 배송 주문내역 마이페이지 찜 설정 알림 메시지
		소개 문의 고객센터 후기 리뷰 댓글`)
	apiRoots = words(`api apis rest rpc ajax internal external public private service services app apps web mobile admin
		backend gateway wp-json`)
	languages   = words(`en ko ja zh de fr es it pt nl sv no nb da fi pl cs sk hu ro bg el tr ru uk ar he fa hi bn th vi id ms`)
	regionRE    = regexp.MustCompile(`^[a-z]{2}[-_][A-Za-z]{2,4}$`)
	collections = words(`product item category collection tag topic brand user member people author artist blog post article news
		story entry doc wiki guide event place city country location recipe course job company org organization team project
		repo package movie genre album playlist channel hotel room restaurant listing campaign coupon file image media catalog
		c p r s t u w
		상품 제품 카테고리 분류 태그 브랜드 회원 작가 글 게시글 게시판 기사 뉴스 이벤트 블로그 지역 도서 강의 영화 숙소 맛집`)
	// notMany end in "s" but have a fixed set of pages below them.
	notMany = words(`settings preferences notifications analytics statistics stats terms features options permissions tools`)
)

// isAPIRoot reports whether the segments below parent are names that a program gave
// to its endpoints: /api/…, /v1/….
func isAPIRoot(parent string) bool {
	parent = strings.ToLower(parent)
	return apiRoots[parent] || versionRE.MatchString(parent)
}

func isLanguage(seg string) bool {
	return seg == "{lang}" || languages[seg] || regionRE.MatchString(seg)
}

// isCollection reports whether parent names many things of a kind.
func isCollection(parent string) bool {
	parent = strings.ToLower(parent)
	if collections[parent] {
		return true
	}
	many := strings.HasSuffix(parent, "s") && len(parent) > 3
	for _, one := range []string{"ss", "us", "is"} { // access, status, analysis
		many = many && !strings.HasSuffix(parent, one)
	}
	return many && !notMany[parent]
}
