package resolve

import (
	"bytes"
	"errors"
	"io/fs"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"git.3dns.eu/3DNS/instant-server/internal/naming"
)

// ---- Feste Muster (IgnorePatterns) ----

// Ordner dieser Namen werden samt Inhalt übergangen.
var ignoredFolders = set("metadata", "ps3_update", "ps3_vprm", "extrafanart", "extrathumbs", ".actors", ".wd_tv", "lost+found",
	"subs", ".snapshots", ".snapshot", "temprec", "tempsbe", "eadir", "@eadir", "#recycle", "@recycle", ".@__thumb", "$recycle.bin",
	"system volume information", ".grab", ".zfs")

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// IgnoredByName meldet Pfade, die nie in die Bibliothek kommen: Beispielvideos, Papierkörbe, versteckte Dateien usw.
// Wie im Original zählt der ganze Pfad, ein Ordner „metadata“ oberhalb der Bibliothek blendet sie also aus.
func IgnoredByName(path string) bool {
	path = strings.ToLower(path)
	parent := ""
	for {
		segment, rest, more := strings.Cut(path, "/")
		if ignoredFolders[segment] || strings.HasSuffix(segment, ".trickplay") {
			return true
		}
		if !more {
			return parent == "sample" || parent == "minta" || ignoredFile(segment)
		}
		parent, path = segment, rest
	}
}

func ignoredFile(name string) bool {
	if name == "small.jpg" || name == "albumart.jpg" || name == "thumbs.db" || strings.HasPrefix(name, ".") ||
		strings.HasSuffix(name, ".bts") || strings.HasSuffix(name, ".sync") {
		return true
	}
	// sample.mkv und film.sample.mkv; minta ist das ungarische Wort dafür
	rest := name
	for range 5 {
		_, n := utf8.DecodeLastRuneInString(rest)
		if rest = rest[:len(rest)-n]; rest == "" {
			break
		}
		for _, w := range [...]string{"sample.", "minta."} {
			if before, ok := strings.CutSuffix(rest, w); ok && (before == "" || strings.HasSuffix(before, ".")) {
				return true
			}
		}
	}
	return false
}

// ---- .ignore ----

const (
	maxIgnoreSize  = 256 << 10
	maxIgnoreRules = 2000
)

// ignoreRules sind die Regeln einer .ignore-Datei in der Schreibweise von .gitignore. Das Original nutzt dafür die
// Bibliothek „Ignore“; ihre Umformung in einen regulären Ausdruck ist hier samt Eigenheiten nachgebaut. Geprüft wird
// immer der ganze Pfad, nicht der relative.
type ignoreRules struct {
	list []ignoreRule
	all  bool // leer oder ohne gültige Regel: alles übergehen
}

type ignoreRule struct {
	re     *regexp.Regexp // nil: Kommentar
	negate bool
}

func parseIgnore(data []byte) *ignoreRules {
	text := string(bytes.TrimPrefix(data, []byte("\ufeff")))
	r := &ignoreRules{}
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if rule, ok := newIgnoreRule(line); ok {
			r.list = append(r.list, rule)
		}
		if len(r.list) == maxIgnoreRules {
			break
		}
	}
	r.all = len(r.list) == 0
	return r
}

var (
	escapedSpace  = regexp.MustCompile(`\\\s`)
	middleSlash   = regexp.MustCompile(`^([^/^]+/[^/]+)`)
	trailingSlash = regexp.MustCompile(`^([^/]+)/$`)
	lastPart      = regexp.MustCompile(`([^/$]+)$`)
)

func newIgnoreRule(p string) (rule ignoreRule, ok bool) {
	switch {
	case p[0] == '#':
		return rule, true
	case strings.HasPrefix(p, `\!`), strings.HasPrefix(p, `\#`):
		p = p[1:]
	case p[0] == '!':
		rule.negate, p = true, p[1:]
	}
	p = escapedSpace.ReplaceAllString(p, " ")
	p = strings.ReplaceAll(p, ".", `\.`)
	p = strings.ReplaceAll(p, "+", `\+`)
	p = strings.ReplaceAll(p, "?", "[^/]")
	if !strings.Contains(p, "/") {
		p = "(^|/)" + p
	}
	p = singleStars(p)
	if rest, ok := strings.CutPrefix(p, "**/"); ok {
		p = ".*" + rest
	} else if rest, ok := strings.CutPrefix(p, "**"); ok {
		p = ".*" + rest
	}
	for i := strings.LastIndex(p, "/**/"); i >= 0; i = strings.LastIndex(p, "/**/") {
		p = p[:i+1] + "(.*/)?" + p[i+4:]
	}
	if strings.HasPrefix(p, "/") {
		p = "^" + p[1:]
	}
	if rest, ok := strings.CutSuffix(p, "**"); ok {
		p = rest + ".*$"
	}
	p = strings.ReplaceAll(p, "**", "[^/]*")
	p = middleSlash.ReplaceAllString(p, "^${1}")
	p = trailingSlash.ReplaceAllString(p, "(/|^)${1}/")
	p = lastPart.ReplaceAllString(p, "${1}(/.*)?$$")
	p = lastPart.ReplaceAllString(p, "${1}$$")
	re, err := regexp.Compile("(?i)" + p)
	rule.re = re
	return rule, err == nil
}

// singleStars ersetzt einzelne Sterne; ** bleibt stehen.
func singleStars(p string) string {
	var b strings.Builder
	for i := range len(p) {
		switch {
		case p[i] != '*' || i > 0 && p[i-1] == '*' || i+1 < len(p) && p[i+1] == '*':
			b.WriteByte(p[i])
		case i == 0:
			b.WriteString(".*")
		default:
			b.WriteString("[^/]*")
		}
	}
	return b.String()
}

func (r *ignoreRules) ignores(path string, isDir bool) bool {
	if r.all {
		return true
	}
	if isDir {
		path = strings.TrimRight(path, "/") + "/"
	}
	ignored := false
	for _, rule := range r.list {
		if rule.negate == ignored && rule.re != nil && rule.re.MatchString(path) {
			ignored = !ignored
		}
	}
	return ignored
}

// ignoreFiles merkt sich je Ordner, welche .ignore gilt: die nächste nach oben, bis zur Wurzel des Dateisystems.
type ignoreFiles struct {
	fs   FS
	dirs sync.Map // Ordner → func() (*ignoreRules, error)
}

func (f *ignoreFiles) find(dir string) (*ignoreRules, error) {
	load, ok := f.dirs.Load(dir)
	if !ok {
		load, _ = f.dirs.LoadOrStore(dir, sync.OnceValues(func() (*ignoreRules, error) {
			data, err := f.fs.ReadFile(join(dir, ".ignore"), maxIgnoreSize)
			switch {
			case err == nil:
				return parseIgnore(data), nil
			case !errors.Is(err, fs.ErrNotExist):
				return nil, err
			case dir == "/" || dir == "":
				return nil, nil
			}
			return f.find(naming.Dir(dir))
		}))
	}
	return load.(func() (*ignoreRules, error))()
}
