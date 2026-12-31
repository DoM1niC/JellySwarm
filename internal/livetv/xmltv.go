package livetv

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Program ist eine Sendung aus einer Programmquelle (ProgramInfo), soweit XMLTV sie beschreibt.
type Program struct {
	ID, ChannelID                        string
	Name, Overview, EpisodeTitle         *string // im Prüfwert zählt der Unterschied zwischen leer und nicht angegeben
	Start, End                           time.Time
	Genres                               []string
	OfficialRating                       string
	ImageURL, ThumbURL, BackdropURL      string
	IsRepeat, IsMovie, IsSports, IsNews  bool
	IsSeries, IsLive, IsKids, IsPremiere bool
	ProductionYear                       *int
	SeriesID, ShowID                     string
	Season, Episode                      *int
	ProviderIDs, SeriesProviderIDs       map[string]string
	Etag                                 string
}

const (
	maxNodes    = 20_000  // Elemente, Textstücke und Kommentare je Sendung oder Sender
	maxText     = 1 << 20 // Bytes Text je Sendung oder Sender
	maxPrograms = 2_000_000
)

// node ist ein Element mit seinem Inhalt. Eine Sendung ist klein genug, um sie ganz zu lesen; die Regeln für Sprachen brauchen die Nachbarn.
type node struct {
	name     string
	attrs    []xml.Attr
	text     string
	children []*node
}

func (n *node) attr(name string) string {
	for _, a := range n.attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (n *node) has(name string) bool {
	return slices.ContainsFunc(n.attrs, func(a xml.Attr) bool { return a.Name.Local == name })
}

// clean lässt Zeichen weg, die in XML nicht vorkommen dürfen; manche Programmquellen enthalten sie trotzdem.
type clean struct{ r io.Reader }

func (c clean) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	for i, x := range b[:n] {
		if x < 0x20 && x != '\n' && x != '\r' && x != '\t' {
			b[i] = ' '
		}
	}
	return n, err
}

// newXML liest ohne DTD und ohne fremde Entitäten: encoding/xml ersetzt nur die fünf eingebauten.
func newXML(r io.Reader) *xml.Decoder {
	d := xml.NewDecoder(clean{transform.NewReader(r, unicode.BOMOverride(encoding.Nop.NewDecoder()))})
	d.CharsetReader = func(label string, r io.Reader) (io.Reader, error) {
		if hasPrefixFold(label, "utf-16") {
			return r, nil // schon anhand der Marke am Anfang umgewandelt
		}
		return charset.NewReaderLabel(label, r)
	}
	d.Strict = false // unbekannte Entitäten bleiben als Text stehen
	return d
}

func readNode(d *xml.Decoder, s xml.StartElement) (*node, error) {
	root := &node{name: s.Name.Local, attrs: s.Copy().Attr}
	stack, text := []*node{root}, 0
	for range maxNodes {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		top := len(stack) - 1
		switch t := t.(type) {
		case xml.StartElement:
			if len(stack) > 32 {
				return nil, errors.New("zu tief verschachtelter Eintrag")
			}
			n := &node{name: t.Name.Local, attrs: t.Copy().Attr}
			stack[top].children = append(stack[top].children, n)
			stack = append(stack, n)
		case xml.CharData:
			if text += len(t); text > maxText {
				return nil, errors.New("zu viel Text in einem Eintrag")
			}
			stack[top].text += string(t) // fast immer nur ein Stück
		case xml.EndElement:
			if stack = stack[:top]; top == 0 {
				return root, nil
			}
		}
	}
	return nil, errors.New("zu viele Elemente in einem Eintrag")
}

// eachNode ruft f für jedes Element dieses Namens unter <tv> auf, für das want zustimmt.
func eachNode(r io.Reader, name string, want func(*node) bool, f func(*node) error) error {
	d := newXML(r)
	depth := 0
	for {
		t, err := d.Token()
		if err == io.EOF {
			if depth != 0 {
				return io.ErrUnexpectedEOF
			}
			return nil
		}
		if err != nil {
			return err
		}
		switch t := t.(type) {
		case xml.StartElement:
			if depth == 0 {
				if t.Name.Local != "tv" {
					return fmt.Errorf("kein XMLTV: Das äußere Element heißt %q", t.Name.Local)
				}
				depth = 1
				continue
			}
			if t.Name.Local != name || !want(&node{attrs: t.Attr}) {
				if err := d.Skip(); err != nil {
					return err
				}
				continue
			}
			n, err := readNode(d, t)
			if err != nil {
				return err
			}
			if err := f(n); err != nil {
				return err
			}
		case xml.EndElement:
			depth--
		}
	}
}

// groups fasst aufeinanderfolgende gleichnamige Elemente zusammen; so liest auch XmlTvReader.
func (n *node) groups(f func(name string, l []*node)) {
	for i := 0; i < len(n.children); {
		j := i + 1
		for j < len(n.children) && n.children[j].name == n.children[i].name {
			j++
		}
		f(strings.ToLower(n.children[i].name), n.children[i:j])
		i = j
	}
}

// inLanguage wählt einen Text: die gewünschte Sprache, sonst einen ohne Angabe, sonst den ersten (ProcessNode).
func inLanguage(l []*node, language string) string {
	for _, n := range l {
		if n.has("lang") && strings.EqualFold(n.attr("lang"), language) {
			return n.text
		}
	}
	for _, n := range l {
		if blank(n.attr("lang")) {
			return n.text
		}
	}
	return l[0].text
}

// allInLanguage liefert alle Texte der Sprache, ohne Treffer alle (ProcessMultipleNodes).
func allInLanguage(l []*node, language string) (r []string) {
	match := func(n *node) bool { return n.has("lang") && n.attr("lang") == language }
	filter := slices.ContainsFunc(l, match)
	for _, n := range l {
		if !filter || match(n) {
			r = append(r, n.text)
		}
	}
	return r
}

// icon ist die Quelle des ersten Bildes; eines ohne jede Angabe zählt nicht.
func icon(n *node) (src string, ok bool) {
	size := func(k string) bool { _, err := strconv.Atoi(n.attr(k)); return err == nil }
	src = n.attr("src")
	return src, src != "" || size("width") || size("height")
}

// readChannels liest die Sender einer XMLTV-Datei.
func readChannels(r io.Reader, language string) ([]Channel, error) {
	var l []Channel
	err := eachNode(r, "channel", func(n *node) bool { return n.attr("id") != "" }, func(n *node) error {
		c := Channel{ID: n.attr("id")}
		hasIcon := false
		n.groups(func(name string, l []*node) {
			switch name {
			case "display-name":
				c.Name = inLanguage(l, language)
				for _, x := range l {
					if v := strings.NewReplacer("-", ".", "_", ".").Replace(x.text); isNumber(v) {
						c.Number = v
					}
				}
			case "icon":
				for _, x := range l {
					if src, ok := icon(x); ok && !hasIcon {
						c.ImageURL, hasIcon = src, true
					}
				}
			}
		})
		if c.Name == "" {
			return nil
		}
		if blank(c.Number) {
			c.Number = c.ID
		}
		if len(l) >= maxChannels {
			return fmt.Errorf("mehr als %d Sender", maxChannels)
		}
		l = append(l, c)
		return nil
	})
	return l, err
}

var dateWithOffset = regexp.MustCompile(`^([0-9]{4,14})(?:\s([+-]*[0-9]{1,4}))?$`)

// parseDate ist XmlTvReader.ParseDate; fehlende Stellen werden ergänzt, ohne brauchbare Zone gilt UTC.
func parseDate(v string) (time.Time, bool) {
	m := dateWithOffset.FindStringSubmatch(v)
	if m == nil {
		return time.Time{}, false
	}
	digits := m[1] + "20000101000000"[len(m[1]):]
	layout := "20060102150405"
	if len(m[2]) == 5 {
		digits, layout = digits+" "+m[2], layout+" -0700"
	}
	t, err := time.Parse(layout, digits)
	return t, err == nil
}

// roundTrip ist das Format „O“ eines DateTimeOffset.
func roundTrip(t time.Time) string { return t.Format("2006-01-02T15:04:05.0000000-07:00") }

var seasonEpisode = regexp.MustCompile(`(?i)s([0-9]+)e([0-9]+)`)

// readPrograms liest die Sendungen der gewünschten Sender (Kennungen klein geschrieben) im Zeitraum.
func readPrograms(r io.Reader, info *dto.ListingsProviderInfo, language string, channels map[string]bool, from, to time.Time, f func(channel string, p *Program)) error {
	count := 0
	return eachNode(r, "programme", func(n *node) bool {
		if !channels[strings.ToLower(n.attr("channel"))] {
			return false
		}
		start, _ := parseDate(n.attr("start"))
		end, _ := parseDate(n.attr("stop"))
		return !end.Before(from) && start.Before(to)
	}, func(n *node) error {
		if count++; count > maxPrograms {
			return fmt.Errorf("mehr als %d Sendungen", maxPrograms)
		}
		f(strings.ToLower(n.attr("channel")), programOf(n, info, language))
		return nil
	})
}

func intPart(s string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	return n, err == nil && n >= -1<<31 && n < 1<<31-1
}

// programOf ist XmlTvReader.GetProgramme zusammen mit XmlTvListingsProvider.GetProgramInfo.
func programOf(n *node, info *dto.ListingsProviderInfo, language string) *Program {
	p := &Program{ChannelID: n.attr("channel"), Genres: []string{}, ProviderIDs: map[string]string{}, SeriesProviderIDs: map[string]string{}}
	start, _ := parseDate(n.attr("start"))
	end, _ := parseDate(n.attr("stop"))
	p.Start, p.End = start.UTC(), end.UTC()
	var categories []string
	var shown, isNew, hasIcon, hasRating bool
	programID := ""
	n.groups(func(name string, l []*node) {
		switch name {
		case "title":
			p.Name = dto.P(inLanguage(l, language))
		case "sub-title":
			p.EpisodeTitle = dto.P(inLanguage(l, language))
		case "desc":
			p.Overview = dto.P(inLanguage(l, language))
		case "category":
			categories = append(categories, allInLanguage(l, language)...)
		case "new":
			isNew = true
		case "live":
			p.IsLive = true
		case "premiere":
			p.IsPremiere = true
		case "previously-shown":
			for _, x := range l {
				t, _ := parseDate(x.attr("start"))
				if x.attr("start") == "" || !t.Equal(start) {
					shown = true
				}
			}
		case "date":
			for _, x := range l {
				if x.text == "" {
					p.ProductionYear = nil
				} else if t, ok := parseDate(x.text); ok {
					p.ProductionYear = dto.P(t.Year())
				}
			}
		case "rating":
			for _, x := range l {
				value, given := "", false
				for _, v := range x.children {
					if strings.EqualFold(v.name, "value") {
						value, given = v.text, true
					}
				}
				if given && value == "" || hasRating {
					continue
				}
				p.OfficialRating, hasRating = value, true
			}
		case "icon":
			for _, x := range l {
				if src, ok := icon(x); ok && !hasIcon {
					p.ImageURL, hasIcon = src, true
				}
			}
		case "image":
			for _, x := range l {
				switch typ := x.attr("type"); {
				case strings.EqualFold(typ, "still") && p.ThumbURL == "":
					p.ThumbURL = x.text
				case strings.EqualFold(typ, "backdrop") && p.BackdropURL == "":
					p.BackdropURL = x.text
				}
			}
		case "episode-num":
			for _, x := range l {
				p.episode(x.attr("system"), x.text, &programID)
			}
		}
	})
	for _, c := range categories {
		if !blank(c) {
			p.Genres = append(p.Genres, c)
		}
	}
	is := func(l []string) bool {
		return slices.ContainsFunc(p.Genres, func(g string) bool {
			return slices.ContainsFunc(l, func(k string) bool { return strings.EqualFold(k, g) })
		})
	}
	p.IsKids, p.IsMovie, p.IsNews, p.IsSports = is(info.KidsCategories), is(info.MovieCategories), is(info.NewsCategories), is(info.SportsCategories)
	p.IsSeries, p.IsRepeat = p.Episode != nil, shown && !isNew
	if p.IsSeries && p.Name != nil {
		p.SeriesID = md5(*p.Name)
	}
	if p.ShowID = programID; programID == "" {
		unique := dto.V(p.Name) + dto.V(p.EpisodeTitle)
		if p.Season != nil {
			unique = "-" + strconv.Itoa(*p.Season)
		}
		if p.Episode != nil {
			unique = "-" + strconv.Itoa(*p.Episode)
		}
		p.ShowID = md5(unique)
		if p.IsSeries && !p.IsRepeat && *p.Episode == 0 { // sonst gälten alle Folgen als dieselbe und würden nicht aufgenommen
			p.ShowID += strconv.FormatInt((p.Start.Unix()+62135596800)*dto.TicksPerSecond, 10)
		}
	}
	p.ID = p.ChannelID + "_" + roundTrip(start)
	if p.IsMovie {
		p.IsSeries, p.Episode, p.EpisodeTitle = false, nil, nil
	}
	p.Etag = etag(p)
	return p
}

// episode wertet eine <episode-num> aus (ProcessEpisodeNum).
func (p *Program) episode(system, value string, programID *string) {
	pair := func(only bool) (kind, id string) {
		l := slices.DeleteFunc(strings.Split(value, "/"), func(t string) bool { return t == "" })
		if len(l) == 2 {
			return strings.ToLower(l[0]), l[1]
		}
		if only && len(l) == 1 {
			return "episode", l[0]
		}
		return "", ""
	}
	external := func(provider string, only bool) {
		switch kind, id := pair(only); kind {
		case "series":
			p.SeriesProviderIDs[provider] = id
		case "episode":
			p.ProviderIDs[provider] = id
		}
	}
	switch system {
	case "dd_progid":
		if !blank(value) {
			*programID = value
		}
	case "icetv":
		p.ProviderIDs["icetv"] = value
	case "xmltv_ns": // „.26/0.“: Staffel, Folge und Teil, jeweils ab null gezählt, dahinter die Anzahl
		for i, t := range strings.Split(strings.ReplaceAll(value, " ", ""), ".") {
			first, _, _ := strings.Cut(t, "/")
			if x, ok := intPart(first); ok && i < 2 {
				if x++; i == 0 {
					p.Season = &x
				} else {
					p.Episode = &x
				}
			}
		}
	case "SxxExx":
		if m := seasonEpisode.FindStringSubmatch(value); m != nil {
			if x, ok := intPart(m[1]); ok {
				p.Season = &x
			}
			if x, ok := intPart(m[2]); ok {
				p.Episode = &x
			}
		}
	case "thetvdb.com":
		external("tvdb", false)
	case "imdb.com":
		external("imdb", false)
	case "themoviedb.org":
		external("tmdb", true)
	}
}
