package online

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// --- Zerlegen von Dateinamen (Emby.Naming: CleanDateTimeParser, CleanStringParser) ---

const nameSeps = "_,.()[]-"

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// cleanDateTime trennt „Titel (2010) …“ in Titel und Jahr. Entspricht den beiden CleanDateTimes-Ausdrücken des
// Originals; die brauchen Vorausschau, die es in Go nicht gibt, deshalb von Hand: es zählt das letzte Jahr im Namen.
func cleanDateTime(s string) (string, int, bool) {
	for _, multi := range []bool{false, true} {
		for i := len(s) - 4; i >= 3; i-- {
			if !(s[i:i+2] == "19" || s[i:i+2] == "20") || !isDigit(s[i+2]) || !isDigit(s[i+3]) || !yearEnds(s[i+4:]) {
				continue
			}
			j := i - 1
			if multi {
				for j >= 0 && (s[j] == ' ' || strings.IndexByte("_.()[]-", s[j]) >= 0) {
					j--
				}
				if j == i-1 {
					continue
				}
			} else {
				if strings.IndexByte("_.()[]-", s[j]) < 0 {
					continue
				}
				j--
			}
			if j < 1 || strings.IndexByte(nameSeps, s[j]) >= 0 {
				continue
			}
			y, _ := strconv.Atoi(s[i : i+4])
			return strings.TrimRight(s[:j+1], " "), y, true
		}
	}
	return s, 0, false
}

// yearEnds schließt längere Zahlen und Datumsangaben (2010-05-01) aus.
func yearEnds(rest string) bool {
	if rest == "" {
		return true
	}
	if isDigit(rest[0]) {
		return false
	}
	word := func(b byte) bool {
		return isDigit(b) || b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
	}
	return !(len(rest) >= 6 && !word(rest[0]) && isDigit(rest[1]) && isDigit(rest[2]) &&
		!word(rest[3]) && isDigit(rest[4]) && isDigit(rest[5]))
}

const sepClass = `[ _,.()\[\]-]`

var (
	// CleanStrings des Originals; die Vorausschau am Ende darf hier mitgelesen werden, weil nur der Anfang zählt.
	cleanTagRe = regexp.MustCompile(`(?i)^\s*(.+?)` + sepClass + `(?:3d|sbs|tab|hsbs|htab|mvc|HDR|HDC|UHD|UltraHD|4k|ac3|dts|custom|dc|divx|divx5|dsr|dsrip|dutch|dvd|dvdrip|dvdscr|dvdscreener|screener|dvdivx|cam|fragment|fs|hdtv|hdrip|hdtvrip|internal|limited|multi|subs|ntsc|ogg|ogm|pal|pdtv|proper|repack|rerip|retail|cd[1-9]|r5|bd5|bd|se|svcd|swedish|german|read.nfo|nfofix|unrated|ws|web-dl|telesync|ts|telecine|tc|brrip|bdrip|480p|480i|576p|576i|720p|720i|1080p|1080i|2160p|hrhd|hrhdtv|hddvd|bluray|blu-ray|x264|x265|h264|h265|xvid|xvidvd|xxx|www.www|AAC)(?:` + sepClass + `|$)`)
	cleanRes   = []*regexp.Regexp{
		regexp.MustCompile(`^\s*(.+?)(?:\s*\[[^\]]+\]\s*)+(?:\.[^\s]+)?$`),
		regexp.MustCompile(`(?i)^\s*(.+?)\WE[0-9]+[-~]E?[0-9]+(?:\W|$)`),
		regexp.MustCompile(`^\s*\[[^\]]+\]\s*([^.\s].*)`),
		regexp.MustCompile(`^\s*(.+?)\s+-\s+[0-9]+\s*$`),
	}
	// Zusätzlich zum Original: eindeutige Kennzeichen von Release-Namen, die in keinem Titel stehen.
	releaseRe = regexp.MustCompile(`(?i)^\s*(.+?)` + sepClass + `+(?:480p|576p|720p|1080[pi]|2160p|4320p|(?:x|h)[ .]?26[45]|hevc|avc|av1|xvid|divx|blu-?ray|bd-?rip|br-?rip|web-?rip|web-?dl|web[ .]h26[45]|hd-?rip|dvd-?rip|hdtv|remux|10bit|e?ac3d?|ddp?[57][ .]1|dts(?:-?hd)?|truehd|atmos|hdr10\+?|dolby|uhd|[dm]l|dubbed|amzn|dsnp)(?:` + sepClass + `|$)`)
	// Fassungen am Ende des Namens
	editionRe = regexp.MustCompile(`(?i)[ ._,(\[-]+(?:extended|uncut|unrated|remastered|theatrical|imax|german|deutsch|dual|multi|complete|komplett|kinofassung|langfassung|(?:directors?|director'?s|final|extended|theatrical)[ ._]cut|(?:special|extended|collectors?|collector'?s|ultimate|anniversary)[ ._]edition)[)\]]?\s*$`)
	seasonRe  = regexp.MustCompile(`(?i)[ ._,(\[-]+(?:s[0-9]{1,2}(?:[ ._-]?e[0-9]+)*(?:-?s?[0-9]{1,2})?|(?:staffel|season|series)[ ._]*[0-9]+|[0-9]+\.?[ ._]*staffel)(?:[ ._)\]-].*|$)`)
	idTagRe   = regexp.MustCompile(`(?i)[\[({](?:(?:imdb|tmdb|tvdb|tvmaze|anilist|anidb)(?:id)?[-= ](?:tt)?[0-9]+|tt[0-9]+)[\])}]`)
	akaRe     = regexp.MustCompile(`(?i)\s+(?:aka|a\.k\.a\.?|alias)\s+|\s+/\s+`)
	parenRe   = regexp.MustCompile(`^(.+?)\s*[(\[]([^()\[\]]+)[)\]]\s*$`)
	countryRe = regexp.MustCompile(`^(.+?)[ ._]+[(\[]?(US|USA|UK|GB|AU|NZ|CA)[)\]]?$`)
	splitRe   = regexp.MustCompile(`\s*:\s+|\s+[-–—|]\s+`)
	yearTail  = regexp.MustCompile(`\s*\((?:19|20)[0-9]{2}\)\s*$`)
)

// cleanString entfernt wie CleanStringParser, was hinter dem Titel steht.
func cleanString(s string) string {
	s = strings.TrimSpace(s)
	for _, re := range append([]*regexp.Regexp{releaseRe, cleanTagRe}, cleanRes...) {
		if m := re.FindStringSubmatch(s); m != nil {
			if t := strings.TrimSpace(m[1]); t != "" {
				s = t
			}
		}
	}
	return s
}

// guess ist eine Lesart des gesuchten Namens.
type guess struct {
	name    string
	aliases []string // „Titel aka Originaltitel“, „Titel (Originaltitel)“
	year    int
	country string // Zusatz wie „(US)“ bei Serien
	fromDir bool   // aus dem Pfad geraten: nur mit passendem Jahr verwenden
}

// guesses liefert die möglichen Lesarten, die wahrscheinlichste zuerst.
func guesses(name, path string, year int, series bool) []guess {
	var out []guess
	limit := time.Now().Year() + 2
	add := func(n string, y int, dir bool) {
		n = idTagRe.ReplaceAllString(n, " ")
		if series {
			n = seasonRe.ReplaceAllString(n, "")
		}
		if n = strings.Trim(n, " ._-"); n == "" || normalizeTitle(n) == "" {
			return
		}
		g := guess{name: n, year: y, fromDir: dir}
		if p := akaRe.Split(n, -1); len(p) > 1 {
			g.name, g.aliases = p[0], p[1:]
		} else if m := parenRe.FindStringSubmatch(n); m != nil && !yearTail.MatchString(n) && !isNumber(m[2]) {
			if countryRe.MatchString(n) {
				g.aliases = nil
			} else {
				g.name, g.aliases = m[1], []string{n}
				// „Alien (Director's Cut)“ ist nicht der Film „Director's Cut“.
				if !editionRe.MatchString(" "+m[2]) && (y > 0 || len(significant(strings.Fields(fold(m[2])))) > 1) {
					g.aliases = append(g.aliases, m[2])
				}
			}
		}
		push := func(g guess) {
			for _, o := range out {
				if o.name == g.name && o.year == g.year && o.country == g.country {
					return
				}
			}
			out = append(out, g)
		}
		push(g)
		if m := countryRe.FindStringSubmatch(n); series && m != nil {
			c := map[string]string{"USA": "US", "UK": "GB"}[m[2]]
			if c == "" {
				c = m[2]
			}
			push(guess{name: m[1], year: y, country: c, fromDir: dir})
		}
	}
	read := func(n string, y int, dir bool) {
		n = strings.TrimSpace(n)
		title, inName, ok := cleanDateTime(n)
		switch {
		case ok && inName <= limit && (y == 0 || y == inName):
			add(cleanString(title), inName, dir)
			if t := cleanString(title); t != title && !releaseRe.MatchString(n) {
				add(title, inName, dir)
			}
			// „Blade Runner 2049“: das Jahr gehört zum Titel
			if y == 0 && !dir && !releaseRe.MatchString(n) {
				add(cleanString(n), 0, dir)
			}
		default:
			c := cleanString(n)
			if c != n && !releaseRe.MatchString(n) {
				add(n, y, dir) // „The Good German“ ist kein deutsches Release
			}
			add(c, y, dir)
		}
	}
	read(name, year, false)
	for _, g := range out {
		if n := editionRe.ReplaceAllString(g.name, ""); n != g.name && len(n) > 1 {
			add(n, g.year, false)
		}
	}
	if path != "" {
		parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' })
		if n := len(parts); n > 0 {
			base := parts[n-1]
			if i := strings.LastIndexByte(base, '.'); i > 0 && len(base)-i <= 5 && !series {
				base = base[:i]
			}
			from := []string{base}
			if n > 1 && !series {
				from = append(from, parts[n-2])
			}
			for _, p := range from {
				if _, y, ok := cleanDateTime(p); ok && y <= limit {
					read(p, 0, true)
				}
			}
		}
	}
	return out
}

// --- Vergleichsformen eines Titels ---

var (
	nonSearchRe     = regexp.MustCompile(`[^\p{L}\p{N}\p{M}·]+`)
	nonComparableRe = regexp.MustCompile(`[^\p{L}\p{N}\p{M}]+`)
)

// cleanName ist TmdbUtils.CleanName: durch Leerzeichen getrennte Wörter für die Suche.
func cleanName(s string) string { return strings.TrimSpace(nonSearchRe.ReplaceAllString(s, " ")) }

// normalizeTitle ist TmdbUtils.NormalizeTitle.
func normalizeTitle(s string) string {
	return strings.ToLower(strings.TrimSpace(nonComparableRe.ReplaceAllString(s, " ")))
}

var foldReplacer = strings.NewReplacer("ß", "ss", "æ", "ae", "œ", "oe", "ø", "o", "đ", "d", "ł", "l", "ı", "i", "þ", "th",
	"'", "", "’", "", "‘", "", "`", "", "´", "", "ʻ", "", "&", " and ", "+", " and ")

// fold gleicht Akzente, Auslassungszeichen, ß und „&“ an.
func fold(s string) string {
	s = foldReplacer.Replace(strings.ToLower(s))
	s = strings.Map(func(r rune) rune {
		if r >= 0x300 && r <= 0x36f {
			return -1
		}
		return r
	}, norm.NFD.String(s))
	t := strings.Fields(nonComparableRe.ReplaceAllString(norm.NFC.String(s), " "))
	for i, w := range t {
		if w == "und" {
			t[i] = "and"
		}
	}
	return strings.Join(t, " ")
}

var umlautReplacer = strings.NewReplacer("ae", "a", "oe", "o", "ue", "u", " ", "")

// squash macht außerdem „ae“ und „ä“ gleich und lässt Leerzeichen weg (WALL-E, Wall E, WALLE).
func squash(folded string) string { return umlautReplacer.Replace(folded) }

var (
	partWords = words("teil part pt vol volume kapitel chapter episode folge film movie")
	noWords   = words("no nr number nummer")
	articles  = words("the a an der die das ein eine le la les el il lo")
	// Füllwörter zählen nicht, wenn es darum geht, wie viel zweier Titel übereinstimmt.
	fillers = words("the a an der die das den dem des ein eine einer eines le la les el il lo and of in im to zu zum zur von vom mit for fur on at")
	numbers = map[string]int{
		"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10,
		"eins": 1, "zwei": 2, "drei": 3, "vier": 4, "funf": 5, "sechs": 6, "sieben": 7, "acht": 8, "neun": 9, "zehn": 10,
	}
	romanRe = regexp.MustCompile(`^x{0,3}(?:ix|iv|v?i{0,3})$`)
)

func words(s string) map[string]bool {
	m := map[string]bool{}
	for w := range strings.FieldsSeq(s) {
		m[w] = true
	}
	return m
}

func roman(w string) (int, bool) {
	if w == "" || !romanRe.MatchString(w) {
		return 0, false
	}
	n, last := 0, 0
	for i := len(w) - 1; i >= 0; i-- {
		v := map[byte]int{'i': 1, 'v': 5, 'x': 10}[w[i]]
		if v < last {
			n -= v
		} else {
			n, last = n+v, v
		}
	}
	return n, true
}

func isNumber(w string) bool {
	for _, r := range w {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return w != ""
}

// partTokens vereinheitlicht Zählungen: „Teil II“, „Part 2“, „2“ → 2. Mit loose auch Zahlwörter und „No. 1“.
func partTokens(folded string, loose bool) []string {
	in := strings.Fields(folded)
	var out []string
	number := func(i int, afterWord bool) (string, bool) {
		if i >= len(in) {
			return "", false
		}
		w := in[i]
		if isNumber(w) {
			return strings.TrimLeft(w[:len(w)-1], "0") + w[len(w)-1:], true
		}
		if n, ok := roman(w); ok && (afterWord || i > 0 && w != "i") {
			return strconv.Itoa(n), true
		}
		if n, ok := numbers[w]; ok && (afterWord || loose) {
			return strconv.Itoa(n), true
		}
		return "", false
	}
	for i := 0; i < len(in); i++ {
		if partWords[in[i]] && (i > 0 || loose) || loose && noWords[in[i]] {
			if n, ok := number(i+1, true); ok {
				out = append(out, n)
				i++
				continue
			}
		}
		if n, ok := number(i, false); ok {
			out = append(out, n)
			continue
		}
		out = append(out, in[i])
	}
	return out
}

// numbersIn liefert die Zahlen eines Titels ohne Jahreszahlen.
func numbersIn(tokens []string) []string {
	var out []string
	for _, w := range tokens {
		if isNumber(w) && !(len(w) == 4 && (w[:2] == "19" || w[:2] == "20")) {
			out = append(out, w)
		}
	}
	return out
}

func significant(tokens []string) []string {
	return slices.DeleteFunc(slices.Clone(tokens), func(w string) bool { return fillers[w] })
}

func trimArticle(t []string) []string {
	if len(t) > 1 && articles[t[0]] {
		return t[1:]
	}
	return t
}

// segments zerlegt „Haupttitel: Untertitel“ und „Haupttitel - Untertitel“.
func segments(s string) []string {
	p := splitRe.Split(s, -1)
	return slices.DeleteFunc(p, func(x string) bool { return normalizeTitle(x) == "" })
}

var umlautBack = strings.NewReplacer("ae", "ä", "oe", "ö", "ue", "ü", "Ae", "Ä", "Oe", "Ö", "Ue", "Ü")

// searchTerms liefert Suchbegriffe, die der Reihe nach versucht werden, bis ein Treffer passt.
func searchTerms(g guess) []string {
	var out []string
	add := func(s string) {
		if s = cleanName(s); s != "" && !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, s) }) {
			out = append(out, s)
		}
	}
	add(g.name)
	if m := regexp.MustCompile(`(?i)^(.+), (the|a|an|der|die|das|le|la|les)$`).FindStringSubmatch(g.name); m != nil {
		add(m[2] + " " + m[1])
	}
	base := umlautBack.Replace(g.name)
	add(base)
	// „Teil 2“ findet TMDb nicht, wenn der Titel nur „2“ oder „II“ enthält.
	w := strings.Fields(cleanName(base))
	for i := 1; i < len(w); i++ {
		word := strings.ToLower(w[i])
		n, marked := 0, false
		next := i + 1
		if partWords[word] && next < len(w) {
			marked, word, next = true, strings.ToLower(w[i+1]), i+2
		}
		if isNumber(word) && len(word) < 3 {
			n, _ = strconv.Atoi(word)
		} else if r, ok := roman(word); ok && (marked || r > 1) {
			n = r
		} else if marked {
			n = numbers[fold(word)]
		}
		if n == 0 || n > 39 {
			continue
		}
		head, tail := strings.Join(w[:i], " "), strings.Join(w[next:], " ")
		add(head + " " + strconv.Itoa(n) + " " + tail)
		add(head + " " + toRoman(n) + " " + tail)
		if n == 1 {
			add(head + " " + tail)
		} else if tail == "" {
			add(head)
		}
		break
	}
	for _, a := range g.aliases {
		add(a)
	}
	if s := segments(g.name); len(s) > 1 {
		add(s[0])
		add(s[len(s)-1])
	}
	if len(out) > 7 {
		out = out[:7]
	}
	return out
}

func toRoman(n int) string {
	var b strings.Builder
	for _, x := range []struct {
		v int
		s string
	}{{10, "X"}, {9, "IX"}, {5, "V"}, {4, "IV"}, {1, "I"}} {
		for ; n >= x.v; n -= x.v {
			b.WriteString(x.s)
		}
	}
	return b.String()
}
