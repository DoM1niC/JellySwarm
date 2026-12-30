package naming

import (
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Episode ist, was ein Pfad über eine Folge verrät.
type Episode struct {
	Season, Episode, EpisodeEnd *int
	Series                      string
	Year, Month, Day            *int // nur bei Folgen nach Sendedatum
	IsByDate                    bool
	Success                     bool

	// Nur bei ResolveEpisode:
	Path      string
	Container string
	Format3D  string
	IsStub    bool
	StubType  string
}

// EpisodeFilter schränkt die Regeln ein; nil = beide Arten.
type EpisodeFilter struct {
	Named      *bool
	Optimistic *bool // false lässt geratene Nummern weg
	Absolute   *bool // durchgehend nummerierte Folgen (Anime)
	Quick      bool  // ohne Suche nach Serienname und letzter Folge
}

func (f *EpisodeFilter) allows(e *episodeExpr) bool {
	return (f.Absolute == nil || *f.Absolute == !e.noAbsolute) &&
		(f.Named == nil || *f.Named == e.named) &&
		(f.Optimistic == nil || *f.Optimistic == e.optimistic)
}

// ResolveEpisode liest eine Videodatei als Folge; nil, wenn es keine ist.
func (o *Options) ResolveEpisode(path string, isDir bool, filter EpisodeFilter) *Episode {
	stub := false
	if !isDir && !o.IsVideoFile(path) {
		if stub = o.IsStubFile(path); !stub {
			return nil
		}
	}
	e := o.ParseEpisode(path, isDir, filter)
	if !e.Success && !stub {
		return nil
	}
	e.Path, e.IsStub, e.Format3D = path, stub, o.Format3D(path)
	if stub {
		e.StubType = o.StubType(path)
	}
	if !isDir {
		e.Container = container(path)
	}
	return &e
}

// ParseEpisode liest Staffel, Folge und Serie aus einem Pfad.
func (o *Options) ParseEpisode(path string, isDir bool, filter EpisodeFilter) Episode {
	if isDir {
		path += ".mp4" // manche Ausdrücke verlangen eine Endung
	}
	var e Episode
	for _, x := range o.episodes {
		if filter.allows(x) {
			if r := x.parse(path); r.Success {
				e = r
				break
			}
		}
	}
	if e.Success && !filter.Quick {
		o.fillEpisode(path, &e)
		e.Series = strings.TrimSpace(strings.Trim(strings.TrimSpace(e.Series), "_.-"))
	}
	return e
}

func (x *episodeExpr) parse(name string) (e Episode) {
	if x.byDate {
		name = strings.ReplaceAll(name, "_", "-")
	}
	m, ok := x.re.match(name)
	if !ok {
		return e
	}
	switch {
	case x.byDate:
		e.IsByDate, e.Success = true, true
		e.Year, e.Month, e.Day = matchDate(m)
		return e
	case x.named:
		e.Season = parseInt(m.text("seasonnumber"))
		e.Episode = parseInt(m.text("epnumber"))
		if end, ok := m.named("endingepnumber"); ok {
			// Folgt noch eine Ziffer oder p/i, ist es eine Auflösung: „series-s09e14-1080p.mkv“ geht nicht bis Folge 108.
			g := m.re.names["endingepnumber"]
			next := m.caps[2*g+1]
			if next >= len(name) || strings.IndexByte("0123456789iIpP", name[next]) < 0 {
				if n := parseInt(end); atLeast(n, e.Episode) {
					e.EpisodeEnd = n
				}
			}
		}
		e.Series = m.text("seriesname")
	default:
		e.Season, e.Episode = parseInt(m.value(1)), parseInt(m.value(2))
	}
	e.Success = e.Episode != nil && !implausibleSeason(e.Season)
	return e
}

// atLeast ist a >= b, falls beide bekannt sind.
func atLeast(a, b *int) bool { return a != nil && b != nil && *a >= *b }

// implausibleSeason: „Special (1920x1080).mkv“ ist nicht Staffel 1920, Folge 1080.
func implausibleSeason(n *int) bool { return n != nil && (*n >= 200 && *n < 1928 || *n > 2500) }

// matchDate prüft, dass die Trennzeichen gleich sind und es den Tag gibt.
func matchDate(m match) (year, month, day *int) {
	year, month, day = parseInt(m.text("year")), parseInt(m.text("month")), parseInt(m.text("day"))
	if year == nil || month == nil || day == nil {
		return nil, nil, nil
	}
	text, a, b := m.value(0), 4, 7
	if text[2] < '0' || text[2] > '9' { // Tag zuerst
		a, b = 2, 5
	}
	if text[a] != text[b] || !validDate(*year, *month, *day) {
		return nil, nil, nil
	}
	return year, month, day
}

func validDate(y, m, d int) bool {
	if y < 1 || m < 1 || m > 12 || d < 1 {
		return false
	}
	days := [...]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}[m-1]
	if m == 2 && y%4 == 0 && (y%100 != 0 || y%400 == 0) {
		days = 29
	}
	return d <= days
}

// fillEpisode sucht mit den übrigen Ausdrücken nach Serienname und letzter Folge.
func (o *Options) fillEpisode(path string, e *Episode) {
	exprs := o.multiEpisodes
	if e.Series == "" {
		exprs = o.named
	}
	for _, x := range exprs {
		r := x.parse(path)
		if !r.Success {
			continue
		}
		if e.Series == "" {
			e.Series = r.Series
		}
		if e.EpisodeEnd == nil && atLeast(r.EpisodeEnd, e.Episode) {
			e.EpisodeEnd = r.EpisodeEnd
		}
		if e.Series != "" && (e.Episode == nil || e.EpisodeEnd != nil) {
			return
		}
	}
}

const seasonKeyword = `시즌|シーズン|сезон` +
	`|season|sæson|saison|staffel|series|stagione|säsong|seizoen|seasong` +
	`|sezon|sezona|sezóna|sezonul|série|séria|serie|seria|temporada|kausi`

var (
	seasonClean   = strings.NewReplacer(" ", "", ".", "", "_", "", "-", "", "[", "", "]", "")
	seasonPre     = mustRegex(`^\s*((?<seasonnumber>(?>\d+))(?:st|nd|rd|th|\.)*(?!\s*[Ee]\d+))\s*(?:`+seasonKeyword+`)\s*(?<rightpart>.*)$`, true)
	seasonPost    = mustRegex(`^\s*(?:`+seasonKeyword+`)\s*(?<seasonnumber>\d+?)(?=\d{3,4}p|[^\d]|$)(?!\s*[Ee]\d)(?<rightpart>.*)$`, true)
	seasonPrefix  = mustRegex(`[sS](\d{1,4})(?!\d|[eE]\d)(?=\.|_|-|\[|\]|\s|$)`, false)
	seasonPattern = mustRegex(seasonKeyword, true)
)

// ParseSeason liest die Staffelnummer aus einem Ordnernamen; nil, wenn es kein Staffelordner ist. parent ist der
// Ordner der Serie (leer = unbekannt). special erlaubt „Specials“ und „Extras“ als Staffel 0, numeric reine Zahlen.
func ParseSeason(path, parent string, special, numeric bool) *int {
	fileName := Base(path)
	if m, ok := seasonPrefix.match(fileName); ok {
		if n := parseInt(m.value(1)); n != nil {
			return n
		}
	}
	name := seasonClean.Replace(fileName)
	if parent != "" {
		name = removeFold(name, seasonClean.Replace(Base(strings.TrimRight(parent, "/"))))
	}
	if special && (strings.EqualFold(name, "specials") || strings.EqualFold(name, "extras")) {
		return new(int)
	}
	if numeric {
		if n := parseInt(name); n != nil {
			return n
		}
	}
	m, ok := seasonPre.match(name)
	if !ok {
		m, ok = seasonPost.match(name)
	}
	if !ok || !special && !numeric && !seasonPattern.matches(fileName) {
		return nil
	}
	return parseInt(m.text("seasonnumber"))
}

// Series ist Name und Jahr aus dem Ordner einer Serie.
type Series struct {
	Name string
	Year *int
}

var (
	// Punkte und Unterstriche zwischen Wörtern werden Leerzeichen; Abkürzungen wie „S.W.A.T.“ bleiben.
	seriesDots = mustRegex(`(?<=[^\s\._]{2})[\._]+|[\._]+(?=[^\s\._]{2})`, false)
	seriesYear = mustRegex(`(?<title>.+?)\s*\((?<year>[0-9]{4})\)`, false)
)

// ResolveSeries liest den Namen einer Serie aus ihrem Ordner.
func (o *Options) ResolveSeries(path string) Series {
	name := Base(path)
	if m, ok := seriesYear.match(name); ok {
		return Series{strings.TrimSpace(m.text("title")), parseInt(m.text("year"))}
	}
	if s, ok := o.ParseSeries(path); ok {
		if s != "" {
			name = s
		}
	}
	return Series{Name: strings.TrimSpace(seriesDots.replaceAll(name, " "))}
}

// ParseSeries liest den Seriennamen aus einem Pfad, der auch eine Staffel nennt.
func (o *Options) ParseSeries(path string) (string, bool) {
	for _, x := range o.episodes {
		if x.optimistic || !x.named {
			continue
		}
		m, ok := x.re.match(path)
		if !ok {
			continue
		}
		season, name := m.text("seasonnumber"), m.text("seriesname")
		if season != "" && name != "" && !implausibleSeason(parseInt(season)) {
			return strings.Trim(name, " _.-"), true
		}
	}
	return "", false
}

// ParseSeriesStatus deutet Angaben wie „Returning Series“ oder „Cancelled“.
func ParseSeriesStatus(s string) (dto.SeriesStatus, bool) {
	is := func(names ...string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, s) })
	}
	if v, err := dto.ParseEnum[dto.SeriesStatus](strings.TrimSpace(s)); err == nil {
		return v, true
	}
	switch {
	case is("Pilot", "Returning Series", "Returning"):
		return dto.SeriesStatusContinuing, true
	case is("Cancelled", "Canceled"):
		return dto.SeriesStatusEnded, true
	}
	return "", false
}
