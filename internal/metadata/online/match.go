package online

import (
	"context"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// candidate ist ein Suchtreffer eines Anbieters.
type candidate struct {
	id        string
	titles    []string // angezeigter Titel, Originaltitel, …
	year      int
	votes     int // Bekanntheit; 0 = unbekannt
	countries []string
}

// Stufen der Übereinstimmung zweier Titel. Ab scoreLead reicht die Übereinstimmung auch ohne bekanntes Jahr.
const (
	scoreExact    = 100 // gleich nach TmdbUtils.NormalizeTitle
	scoreFold     = 97  // bis auf Akzente, ß, „&“/„und“, Auslassungszeichen
	scoreSquash   = 94  // bis auf ae/ä und Leerzeichen
	scorePart     = 91  // bis auf „Teil 2“/„2“/„II“
	scoreWords    = 87  // bis auf Zahlwörter und „No. 1“/„Number One“
	scoreArticle  = 85  // bis auf den Artikel
	scoreLead     = 80  // „Iron Man 1“ für den ersten Teil
	scoreMain     = 74  // nur der Haupttitel
	scoreSegment  = 70  // nur ein Teil des gesuchten Namens bzw. nur der Untertitel
	scorePrefix   = 68
	scoreLoose    = 60 // fast gleich: Tippfehler, fehlende oder zusätzliche Wörter
	scoreOffYear  = 50 // gleicher, langer Titel, aber bis zu drei Jahre daneben
	altPenalty    = 3  // weiterer Titel des Eintrags statt des angezeigten
	knownVotes    = 50
	verifyLimit   = 3
	maxSearches   = 9
	dominantRatio = 10
	famousRatio   = 100
)

// titleScore bewertet, wie gut ein Titel zum gesuchten Namen passt; 0 = gar nicht. sameYear heißt: beide Jahre
// bekannt und höchstens eins auseinander. Ohne diese Bestätigung zählen nur (fast) gleiche Titel.
func titleScore(name, title string, sameYear bool) int {
	n, t := normalizeTitle(name), normalizeTitle(title)
	if n == "" || t == "" {
		return 0
	}
	if n == t {
		return scoreExact
	}
	fn, ft := fold(name), fold(title)
	if fn == "" || ft == "" {
		return 0
	}
	if fn == ft {
		return scoreFold
	}
	if bare := yearTail.ReplaceAllString(title, ""); bare != title && fold(bare) == fn {
		return scoreFold
	}
	if squash(fn) == squash(ft) {
		return scoreSquash
	}
	pn, pt := partTokens(fn, false), partTokens(ft, false)
	key := func(t []string) string { return squash(strings.Join(t, " ")) }
	kn, kt := key(pn), key(pt)
	if kn == kt {
		return scorePart
	}
	if key(partTokens(fn, true)) == key(partTokens(ft, true)) {
		return scoreWords
	}
	an, at := trimArticle(pn), trimArticle(pt)
	if k := key(an); k == kt || k == key(at) && (len(an) == len(pn) || len(at) == len(pt)) || kn == key(at) {
		return scoreArticle
	}
	// „Matrix, The“
	if l := len(pn) - 1; l > 0 && articles[pn[l]] && key(append([]string{pn[l]}, pn[:l]...)) == kt {
		return scoreArticle
	}
	lead := func(long, short []string) bool {
		l := len(long) - 1
		return l > 0 && long[l] == "1" && key(long[:l]) == key(short)
	}
	if lead(pn, pt) || lead(pt, pn) {
		return scoreLead
	}

	// Ab hier fehlt oder steht etwas zu viel: Zählungen müssen trotzdem stimmen, sonst wäre es ein anderer Teil.
	nn, nt := numbersIn(pn), numbersIn(pt)
	extra := func(a, b []string) bool { // Zahlen in a, die in b fehlen; ein „1“ darf fehlen
		b = slices.Clone(b)
		for _, x := range a {
			if i := slices.Index(b, x); i >= 0 {
				b = slices.Delete(b, i, i+1)
			} else if x != "1" {
				return true
			}
		}
		return false
	}
	if extra(nt, nn) || extra(nn, nt) {
		return 0
	}
	sn, st := significant(pn), significant(pt)
	if ts := segments(title); len(ts) > 1 && len(sn) > 0 {
		if key(partTokens(fold(ts[0]), false)) == kn {
			return scoreMain
		}
		if sameYear && len(sn) > 1 && key(partTokens(fold(ts[len(ts)-1]), false)) == kn {
			return scoreSegment
		}
	}
	if !sameYear {
		return 0
	}
	if ns := segments(name); len(ns) > 1 && len(st) > 0 {
		for _, s := range ns {
			if key(partTokens(fold(s), false)) == kt {
				return scoreSegment
			}
		}
	}
	if len(sn) > 1 && len(pt) > len(pn) && slices.Equal(pt[:len(pn)], pn) {
		return scorePrefix
	}
	if len(sn) >= 3 && len(st) >= 3 {
		short, long := sn, st
		if len(short) > len(long) {
			short, long = long, short
		}
		if isSubsequence(short, long) && len(short)*10 >= len(long)*6 {
			return scoreLoose
		}
	}
	if l := min(utf8.RuneCountInString(kn), utf8.RuneCountInString(kt)); l >= 8 && slices.Equal(nn, nt) &&
		distance(kn, kt) <= min(l/8, 3) {
		return scoreLoose
	}
	return 0
}

func isSubsequence(short, long []string) bool {
	i := 0
	for _, w := range long {
		if i < len(short) && short[i] == w {
			i++
		}
	}
	return i == len(short)
}

// distance ist der Levenshtein-Abstand.
func distance(a, b string) int {
	x, y := []rune(a), []rune(b)
	row := make([]int, len(y)+1)
	for j := range row {
		row[j] = j
	}
	for i := range x {
		prev := row[0]
		row[0] = i + 1
		for j := range y {
			c := prev
			if x[i] != y[j] {
				c++
			}
			prev = row[j+1]
			row[j+1] = min(c, prev+1, row[j]+1)
		}
	}
	return row[len(y)]
}

// rate bewertet einen Treffer für eine Lesart: Stufe des Titels und Gesamtwert samt Bekanntheit.
func rate(g guess, c candidate) (level int, total float64) {
	if g.country != "" && !slices.Contains(c.countries, g.country) {
		return 0, 0
	}
	off := 0
	known := g.year > 0 && c.year > 0
	if known {
		off = max(g.year-c.year, c.year-g.year)
	}
	same := known && off <= 1
	if g.fromDir && !same {
		return 0, 0
	}
	for _, t := range c.titles {
		s := titleScore(g.name, t, same)
		for _, a := range g.aliases {
			s = max(s, titleScore(a, t, same)-1)
		}
		level = max(level, s)
	}
	if known && off > 1 {
		// Falsches Jahr im Namen kommt vor; nur bei langen, gleichen Titeln und kleinem Abstand glaubhaft.
		if level < scoreSquash || off > 3 || len(significant(strings.Fields(fold(g.name)))) < 3 {
			return 0, 0
		}
		return scoreOffYear, scoreOffYear
	}
	if level == 0 || g.fromDir && level < scoreLead {
		return 0, 0
	}
	total = float64(level) + min(5*math.Log10(1+float64(max(c.votes, 0))), 20)
	if level < scoreLead && off == 0 && known {
		total += 3
	}
	return level, total
}

// best wählt den besten Treffer oder -1. Bei Gleichstand gewinnt der frühere, die Reihenfolge des Anbieters bleibt also
// erhalten. Lose Übereinstimmungen gelten nur, wenn kein anderer Treffer ebenso gut passt.
func best(g guess, cs []candidate) int {
	at, level, total := -1, 0, 0.0
	for i, c := range cs {
		if l, t := rate(g, c); l > 0 && t > total {
			at, level, total = i, l, t
		}
	}
	if at < 0 {
		return at
	}
	if level >= scoreLead {
		// „Terminator 2“ heißt genau so nur ein Nachahmer; gemeint ist ohne Jahr der bekannte „Terminator 2: Judgment Day“.
		if g.year == 0 {
			for i, c := range cs {
				if l, _ := rate(g, c); l == scoreMain && c.votes >= 1000 && c.votes >= famousRatio*max(cs[at].votes, 1) {
					return i
				}
			}
		}
		return at
	}
	for i, c := range cs {
		if i == at || c.id == cs[at].id {
			continue
		}
		l, _ := rate(g, c)
		sameYear := (c.year == g.year) == (cs[at].year == g.year)
		if l >= level && sameYear && c.votes*dominantRatio >= cs[at].votes {
			return -1
		}
	}
	return at
}

// finder sucht einen Titel bei einem Anbieter.
type finder struct {
	search func(ctx context.Context, term string, year int) ([]candidate, error)
	// titles liefert weitere Titel eines Treffers (Übersetzungen, Alternativtitel); darf fehlen.
	titles func(ctx context.Context, id string) ([]string, error)
}

// find liefert den Treffer zum gesuchten Namen oder nil, wenn keiner sicher genug ist.
func (f finder) find(ctx context.Context, gs []guess) (*candidate, error) {
	searches := 0
	var firstErr error
	checked := map[string][]string{}
	try := func(g guess, term string, year int) *candidate {
		if searches >= maxSearches || ctx.Err() != nil {
			return nil
		}
		searches++
		cs, err := f.search(ctx, term, year)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return nil
		}
		return f.pick(ctx, g, cs, checked)
	}
	for _, g := range gs {
		terms := searchTerms(g)
		for i, t := range terms {
			if c := try(g, t, g.year); c != nil {
				return c, nil
			}
			// Der Anbieter filtert nach Jahr, kennt aber oft ein anderes (Festival, Kinostart in einem anderen Land).
			if i == 0 && g.year > 0 {
				if c := try(g, t, 0); c != nil {
					return c, nil
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, firstErr
}

// pick prüft neben den angezeigten Titeln auch Übersetzungen und Alternativtitel der bekanntesten Treffer: „Spirited
// Away“ heißt auf Deutsch „Chihiros Reise ins Zauberland“ und steht in der Suche hinter Filmen über den Film.
func (f finder) pick(ctx context.Context, g guess, cs []candidate, checked map[string][]string) *candidate {
	at := best(g, cs)
	if f.titles == nil || at >= 0 && cs[at].votes >= knownVotes {
		return nth(cs, at)
	}
	order := make([]int, 0, len(cs))
	for i, c := range cs {
		off := max(g.year-c.year, c.year-g.year)
		if i == at || g.year > 0 && (c.year == 0 || off > 1) || at >= 0 && c.votes < 20*max(cs[at].votes, 5) {
			continue
		}
		order = append(order, i)
	}
	slices.SortStableFunc(order, func(a, b int) int { return cs[b].votes - cs[a].votes })
	more := slices.Clone(cs)
	for _, i := range order[:min(len(order), verifyLimit)] {
		t, ok := checked[cs[i].id]
		if !ok {
			var err error
			if t, err = f.titles(ctx, cs[i].id); err != nil {
				continue
			}
			checked[cs[i].id] = t
		}
		more[i].titles = t
	}
	alt := best(g, more)
	if alt < 0 || alt == at {
		return nth(cs, at)
	}
	if at >= 0 {
		_, a := rate(g, more[alt])
		if _, b := rate(g, cs[at]); a-altPenalty <= b {
			return nth(cs, at)
		}
	}
	return nth(cs, alt)
}

func nth(cs []candidate, i int) *candidate {
	if i < 0 {
		return nil
	}
	return &cs[i]
}
