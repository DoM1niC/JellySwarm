// Package localize enthält die Texte, Sprachen, Länder und Altersfreigaben von Jellyfin 12.4 (LocalizationManager).
// Die Dateien in core, ratings, countries.json und iso6392.txt stammen unverändert von dort (GPL-2.0).
package localize

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

//go:embed core ratings countries.json iso6392.txt names.json
var files embed.FS

// Default ist die Sprache, in der alle Texte vorhanden sind.
const Default = "en-US"

func readJSON(name string, ziel any) {
	b, err := files.ReadFile(name)
	if err == nil {
		err = json.Unmarshal(b, ziel)
	}
	if err != nil {
		panic(fmt.Sprintf("eingebettete Datei %s: %v", name, err))
	}
}

// texts sind die Texte je Sprache. Schlüssel sind klein geschrieben: das Original vergleicht ohne Groß-/Kleinschreibung.
var texts = func() func(datei string) map[string]string {
	var m sync.Map
	return func(datei string) map[string]string {
		if t, ok := m.Load(datei); ok {
			return t.(map[string]string)
		}
		roh := map[string]string{}
		readJSON("core/"+datei+".json", &roh)
		t := make(map[string]string, len(roh))
		for k, v := range roh {
			t[strings.ToLower(k)] = v
		}
		m.Store(datei, t)
		return t
	}
}()

// languages ordnet jeder Sprache in beiden Schreibweisen (es-419, es_419) ihre Datei zu.
var languages = sync.OnceValue(func() map[string]string {
	l, err := files.ReadDir("core")
	if err != nil {
		panic(err)
	}
	m := map[string]string{}
	for _, e := range l {
		n := strings.TrimSuffix(e.Name(), ".json")
		m[strings.ToLower(n)] = n
		m[strings.ToLower(strings.ReplaceAll(n, "_", "-"))] = n
	}
	return m
})

// Text ist GetLocalizedString: der Text zu einem Schlüssel in der Sprache culture, ersatzweise auf Englisch, zuletzt der Schlüssel selbst.
func Text(key, culture string) string {
	k := strings.ToLower(key)
	if d, ok := languages()[strings.ToLower(culture)]; ok && d != Default {
		if t, ok := texts(d)[k]; ok {
			return t
		}
	}
	if t, ok := texts(Default)[k]; ok {
		return t
	}
	return key
}

// Format setzt Werte für {0}, {1} … in den Text ein.
func Format(key, culture string, werte ...any) string {
	l := make([]string, 0, 2*len(werte))
	for i, w := range werte {
		l = append(l, "{"+strconv.Itoa(i)+"}", fmt.Sprint(w))
	}
	return strings.NewReplacer(l...).Replace(Text(key, culture))
}

// Negotiate wählt aus den gewünschten Sprachen die erste, für die es Texte gibt (auch die übergeordnete: de-AT → de); sonst leer.
func Negotiate(wunsch ...string) string {
	for _, w := range wunsch {
		for w = strings.TrimSpace(w); w != ""; {
			if d, ok := languages()[strings.ToLower(strings.ReplaceAll(w, "_", "-"))]; ok {
				return d
			}
			w = w[:max(0, strings.LastIndexAny(w, "-_"))]
		}
	}
	return ""
}

// Options sind die wählbaren Sprachen der Oberfläche. Das Ergebnis nicht verändern.
var Options = sync.OnceValue(func() []dto.LocalizationOption {
	var namen map[string]string // Eigennamen aus ICU, die das Original zur Laufzeit abfragt
	readJSON("names.json", &namen)
	l := make([]dto.LocalizationOption, 0, len(namen))
	fertig := map[string]bool{}
	for _, d := range languages() {
		if fertig[d] {
			continue
		}
		fertig[d] = true
		n := namen[d]
		if n == "" {
			n = d
		}
		l = append(l, dto.LocalizationOption{Name: n, Value: d})
	}
	slices.SortFunc(l, func(a, b dto.LocalizationOption) int {
		return strings.Compare(strings.ToUpper(a.Name), strings.ToUpper(b.Name))
	})
	return l
})

// Countries sind die wählbaren Länder. Das Ergebnis nicht verändern.
var Countries = sync.OnceValue(func() (l []dto.CountryInfo) {
	readJSON("countries.json", &l)
	return l
})

type cultures struct {
	l      []dto.CultureDto
	byName map[string]*dto.CultureDto
	bToT   map[string]string
}

var loadCultures = sync.OnceValue(func() *cultures {
	b, err := files.ReadFile("iso6392.txt")
	if err != nil {
		panic(err)
	}
	c := &cultures{byName: map[string]*dto.CultureDto{}, bToT: map[string]string{}}
	for z := range strings.Lines(string(b)) {
		t := strings.Split(strings.TrimRight(z, "\r\n"), "|")
		if len(t) != 5 || strings.TrimSpace(t[3]) == "" {
			continue
		}
		d := dto.CultureDto{Name: t[3], DisplayName: t[3], TwoLetterISOLanguageName: strings.TrimSpace(t[2]), ThreeLetterISOLanguageName: t[0], ThreeLetterISOLanguageNames: dto.List[string]{t[0]}}
		if strings.Contains(t[2], "-") {
			d.Name = t[2]
		}
		if t[1] != "" { // erst ISO 639-2/T, dann 639-2/B
			d.ThreeLetterISOLanguageNames = append(d.ThreeLetterISOLanguageNames, t[1])
			if _, da := c.bToT[strings.ToLower(t[1])]; !da {
				c.bToT[strings.ToLower(t[1])] = t[0]
			}
		}
		c.l = append(c.l, d)
	}
	for i := range c.l {
		d := &c.l[i]
		for _, n := range append([]string{d.DisplayName, d.Name, d.TwoLetterISOLanguageName}, d.ThreeLetterISOLanguageNames...) {
			if n = strings.ToLower(n); n != "" && c.byName[n] == nil {
				c.byName[n] = d
			}
		}
	}
	return c
})

// Cultures sind alle Sprachen in der Reihenfolge der Datei. Das Ergebnis nicht verändern.
func Cultures() []dto.CultureDto { return loadCultures().l }

// CulturesByName sind die Sprachen für Auswahllisten: jeder Name einmal, alphabetisch. Das Ergebnis nicht verändern.
var CulturesByName = sync.OnceValue(func() []dto.CultureDto {
	falten := func(t string) string { // wie der Sprachvergleich von .NET: ohne Akzente und Groß-/Kleinschreibung
		return strings.Map(func(r rune) rune {
			if unicode.Is(unicode.Mn, r) {
				return -1
			}
			return r
		}, norm.NFD.String(strings.ToLower(t)))
	}
	da := map[string]bool{}
	var l []dto.CultureDto
	for _, c := range Cultures() {
		if k := strings.ToLower(c.DisplayName); !da[k] {
			da[k], l = true, append(l, c)
		}
	}
	slices.SortStableFunc(l, func(a, b dto.CultureDto) int { return strings.Compare(falten(a.DisplayName), falten(b.DisplayName)) })
	return l
})

// Culture ist FindLanguageInfo: die Sprache zu einem Namen oder zwei- bzw. dreibuchstabigen Kürzel, sonst nil.
func Culture(name string) *dto.CultureDto {
	if d := loadCultures().byName[strings.ToLower(name)]; d != nil {
		k := *d
		return &k
	}
	return nil
}

// LanguageName ist GetLanguageDisplayName: der englische Name einer Sprache ohne Zusätze („Greek“), leer bei unbekannten.
func LanguageName(name string) string {
	d := loadCultures().byName[strings.ToLower(name)]
	if d == nil {
		return ""
	}
	n, _, _ := strings.Cut(d.DisplayName, ";")
	n, _, _ = strings.Cut(n, ",")
	return strings.TrimSpace(n)
}

// ISO6392T macht aus einem Kürzel nach ISO 639-2/B (ger) das nach 639-2/T (deu); ok ist falsch, wenn es dafür kein anderes gibt.
func ISO6392T(b string) (t string, ok bool) {
	t, ok = loadCultures().bToT[strings.ToLower(b)]
	return t, ok
}

type rating struct {
	name  string
	score *dto.ParentalRatingScore
}

// system sind die Freigaben eines Landes in der Reihenfolge der Datei.
type system struct {
	land   string
	l      []*rating
	byName map[string]*rating
}

func (s *system) find(name string) *rating {
	if s == nil {
		return nil
	}
	return s.byName[strings.ToUpper(name)]
}

type ratings struct {
	l      []*system
	byLand map[string]*system
}

func (r *ratings) land(code string) *system { return r.byLand[strings.ToLower(code)] }

// loadRatings liest die Freigaben. „0-prefer“ steht vorn und gewinnt deshalb bei mehrdeutigen Angaben.
var loadRatings = sync.OnceValue(func() *ratings {
	r := &ratings{byLand: map[string]*system{}}
	l, err := fs.Glob(files, "ratings/*.json")
	if err != nil {
		panic(err)
	}
	slices.Sort(l)
	for _, d := range l {
		var x struct {
			CountryCode string
			Ratings     []struct {
				RatingStrings []string
				RatingScore   *dto.ParentalRatingScore
			}
		}
		readJSON(path.Clean(d), &x)
		s := &system{land: x.CountryCode, byName: map[string]*rating{}}
		for _, e := range x.Ratings {
			for _, n := range e.RatingStrings {
				if alt := s.find(n); alt != nil {
					alt.score = e.RatingScore
					continue
				}
				neu := &rating{n, e.RatingScore}
				s.l, s.byName[strings.ToUpper(n)] = append(s.l, neu), neu
			}
		}
		r.l, r.byLand[strings.ToLower(s.land)] = append(r.l, s), s
	}
	return r
})
