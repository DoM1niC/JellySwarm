// Package naming liest aus Datei- und Ordnernamen, was sie beschreiben: Titel, Jahr, Staffel und Folge, mehrteilige
// und mehrfach vorhandene Videos, Extras, Alben, Hörbücher, externe Untertitel. Es ist der Port von Emby.Naming und
// fasst keine Datei an.
package naming

import (
	"bytes"
	"cmp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// Base liefert den letzten Teil eines Pfads; endet er auf /, ist das leer.
func Base(path string) string { return path[strings.LastIndexByte(path, '/')+1:] }

// Dir liefert den Pfad ohne den letzten Teil, für „/“ und reine Namen ist das leer.
func Dir(path string) string {
	end := strings.LastIndexByte(path, '/')
	if end < 0 || path == "/" {
		return ""
	}
	for end > 0 && path[end-1] == '/' {
		end--
	}
	if end == 0 {
		return "/"
	}
	return path[:end]
}

// Ext liefert die Endung mit Punkt; „name.“ hat keine.
func Ext(path string) string {
	for i := len(path) - 1; i >= 0 && path[i] != '/'; i-- {
		if path[i] == '.' {
			if i == len(path)-1 {
				return ""
			}
			return path[i:]
		}
	}
	return ""
}

// Stem liefert den Dateinamen ohne Endung.
func Stem(path string) string {
	name := Base(path)
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[:i]
	}
	return name
}

// container liefert die Endung ohne Punkt.
func container(path string) string { return strings.TrimLeft(Ext(path), ".") }

// parseInt entspricht int.TryParse: Leerraum und Vorzeichen erlaubt, nur 32 Bit.
func parseInt(s string) *int {
	n, err := strconv.ParseInt(strings.Trim(s, " \t\n\v\f\r"), 10, 32)
	if err != nil {
		return nil
	}
	v := int(n)
	return &v
}

func hasPrefixFold(s, prefix string) bool {
	_, ok := cutPrefixFold(s, prefix)
	return ok
}

// cutPrefixFold vergleicht Zeichen für Zeichen, weil Groß- und Kleinbuchstaben verschieden lang sein können.
func cutPrefixFold(s, prefix string) (string, bool) {
	rest := s
	for _, want := range prefix {
		r, w := utf8.DecodeRuneInString(rest)
		if w == 0 || r != want && unicode.ToUpper(r) != unicode.ToUpper(want) {
			return s, false
		}
		rest = rest[w:]
	}
	return rest, true
}

func hasSuffixFold(s, suffix string) bool { // suffix ist immer ASCII
	return len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix)
}

func indexFold(s, sub string) int {
	if sub == "" {
		return 0
	}
	for i := range s {
		if hasPrefixFold(s[i:], sub) {
			return i
		}
	}
	return -1
}

func removeFold(s, sub string) string {
	if sub == "" {
		return s
	}
	var b strings.Builder
	for {
		i := indexFold(s, sub)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		s, _ = cutPrefixFold(s[i:], sub)
	}
}

// Das Original sortiert Namen sprachneutral nach Unicode, nicht nach Bytes. Ein Collator verträgt keine Nebenläufigkeit.
var (
	collators        = sync.Pool{New: func() any { return &collator{c: collate.New(language.Und)} }}
	numericCollators = sync.Pool{New: func() any { return &collator{c: collate.New(language.Und, collate.Numeric)} }}
)

type collator struct {
	c   *collate.Collator
	buf collate.Buffer
}

// sortKeys liefert Schlüssel, deren Bytes sich wie die Namen im Original ordnen.
func sortKeys(names []string, numeric bool) [][]byte {
	pool := &collators
	if numeric {
		pool = &numericCollators
	}
	c := pool.Get().(*collator)
	defer pool.Put(c)
	c.buf.Reset()
	keys := make([][]byte, len(names))
	for i, n := range names {
		keys[i] = slices.Clone(c.c.KeyFromString(&c.buf, n))
	}
	return keys
}

// SortBy ordnet wie OrderBy(string) des Originals: sprachneutral und stabil, mit numeric zählen Zahlen als Ganzes.
func SortBy[T any](list []T, numeric bool, key func(T) string) {
	if len(list) < 2 {
		return
	}
	names := make([]string, len(list))
	for i, item := range list {
		names[i] = key(item)
	}
	sortWith(list, sortKeys(names, numeric), nil)
}

// sortWith ordnet absteigend nach desc (falls angegeben), dann aufsteigend nach asc.
func sortWith[T any](list []T, asc, desc [][]byte) {
	order := make([]int, len(list))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		if desc != nil {
			if c := bytes.Compare(desc[b], desc[a]); c != 0 {
				return c
			}
		}
		return bytes.Compare(asc[a], asc[b])
	})
	old := slices.Clone(list)
	for i, from := range order {
		list[i] = old[from]
	}
}

func comparePtr(a, b *int) int { // null zuerst wie Nullable.Compare
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return cmp.Compare(*a, *b)
}
