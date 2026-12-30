package probe

import (
	"encoding/xml"
	"regexp"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	basicDelimiters = "/;"
	nameDelimiters  = `/;|\`
	genreDelimiters = "/;,"
	// Länge, bis zu der in einer WTV-Beschreibung nach dem Untertitel gesucht wird
	maxSubtitleExtraction = 100
)

// Namen, die Trennzeichen enthalten und trotzdem ein Künstler sind.
var splitWhitelist = []string{
	"AC/DC", "A/T/O/S", "As/Hi Soundworks", "Au/Ra", "Bremer/McCoy", "b/bqスタヂオ", "DOV/S", "DJ'TEKINA//SOMETHING", "IX/ON",
	"J-CORE SLi//CER", "M(a/u)SH", "Kaoru/Brilliance", "signum/ii", "Richiter(LORB/DUGEM DI BARAT)", "이달의 소녀 1/3", "R!N / Gemie",
	"LOONA 1/3", "LOONA / yyxy", "LOONA / ODD EYE CIRCLE", "K/DA", "22/7", "諭吉佳作/men", "//dARTH nULL", "Phantom/Ghost",
	"She/Her/Hers", "5/8erl in Ehr'n", "Smith/Kotzen", "We;Na", "LSR/CITY", "Kairon; IRSE!",
}

func commonTags(info *Info) {
	t := info.Tags
	if v := t.Get("genre"); v != "" {
		info.Genres = distinctFold(splitNames(v, true))
	}
	info.Name = t.First("title", "title-eng")
	info.SortName = t.First("sort_name", "title-sort", "titlesort")
	info.Overview = t.First("synopsis", "description", "desc", "comment")
	info.ParentIndexNumber = parseIntPtr(t.Get("season_number"))
	if info.IndexNumber = parseIntPtr(t.Get("episode_sort")); info.IndexNumber == nil {
		info.IndexNumber = parseIntPtr(t.Get("episode_id"))
	}
	info.ShowName = t.Get("show_name")
	info.ProductionYear = parseIntPtr(t.Get("date"))
	for _, k := range []string{"originaldate", "retaildate", "retail date", "retail_date", "date_released", "date", "creation_time"} {
		if info.PremiereDate = parseDate(t.Get(k)); info.PremiereDate != nil {
			break
		}
	}
	info.Album = t.Get("album")
	if v := t.Get("artists"); !isSpace(v) {
		info.Artists = SplitArtists(v, basicDelimiters, false)
	} else if v := t.First("artist"); v != "" {
		info.Artists = SplitArtists(v, nameDelimiters, true)
	}
	if info.ProductionYear == nil && info.PremiereDate != nil {
		info.ProductionYear = dto.P(info.PremiereDate.Year())
	}
}

// splitNames trennt an Kommas nur, wenn kein anderes Trennzeichen vorkommt: Namen können Kommas enthalten.
func splitNames(v string, comma bool) []string {
	if comma && !strings.ContainsAny(v, nameDelimiters) {
		return splitTrim(v, ",")
	}
	return splitTrim(v, nameDelimiters)
}

// SplitArtists zerlegt eine Künstlerangabe, ohne Namen wie „AC/DC“ zu zerreißen, und entfernt Doppelte.
func SplitArtists(v, delimiters string, featuring bool) []string {
	if featuring {
		v, _ = replaceFold(v, " featuring ", " | ")
		v, _ = replaceFold(v, " feat. ", " | ")
	}
	var found []string
	for _, name := range splitWhitelist {
		var ok bool
		if v, ok = replaceFold(v, name, "|"); ok {
			found = append(found, name)
		}
	}
	for _, name := range splitTrim(v, delimiters) {
		if name != "|" { // Platzhalter; im Original bleibt er bei den Trennzeichen „/;“ als Künstler übrig
			found = append(found, name)
		}
	}
	return distinct(found, removeDiacritics)
}

func fetchStudios(info *Info, tag string) {
	v := info.Tags.Get(tag)
	if v == "" {
		return
	}
	studios := []string{}
	for _, name := range splitNames(v, true) {
		same := func(a string) bool { return strings.EqualFold(a, name) }
		if !slices.ContainsFunc(info.Artists, same) && !slices.ContainsFunc(info.AlbumArtists, same) {
			studios = append(studios, name)
		}
	}
	info.Studios = distinctFold(studios)
}

var performer = regexp.MustCompile(`(.*) \((.*)\)`)

var peopleTags = []struct {
	tag  string
	kind dto.PersonKind
}{
	{"composer", dto.PersonKindComposer}, {"conductor", dto.PersonKindConductor}, {"lyricist", dto.PersonKindLyricist},
	{"performer", dto.PersonKindActor}, {"writer", dto.PersonKindWriter}, {"arranger", dto.PersonKindArranger},
	{"engineer", dto.PersonKindEngineer}, {"mixer", dto.PersonKindMixer}, {"remixer", dto.PersonKindRemixer},
}

var musicBrainzTags = []struct{ provider, name, vorbis string }{
	{"MusicBrainzAlbumArtist", "MusicBrainz Album Artist Id", "MUSICBRAINZ_ALBUMARTISTID"},
	{"MusicBrainzArtist", "MusicBrainz Artist Id", "MUSICBRAINZ_ARTISTID"},
	{"MusicBrainzAlbum", "MusicBrainz Album Id", "MUSICBRAINZ_ALBUMID"},
	{"MusicBrainzReleaseGroup", "MusicBrainz Release Group Id", "MUSICBRAINZ_RELEASEGROUPID"},
	{"MusicBrainzTrack", "MusicBrainz Release Track Id", "MUSICBRAINZ_RELEASETRACKID"},
}

func audioTags(info *Info) {
	t := info.Tags
	for _, p := range peopleTags {
		v := t.Get(p.tag)
		if isSpace(v) {
			continue
		}
		for _, name := range splitNames(v, false) {
			person := store.Person{Name: name, Type: p.kind}
			if p.tag == "performer" {
				m := performer.FindStringSubmatch(name)
				if m == nil {
					continue // ohne Instrument ist es meist der Name der Band
				}
				person.Name, person.Role = m[1], titleCase(m[2])
			}
			info.People = append(info.People, person)
		}
	}
	if v := t.First("albumartist", "album artist", "album_artist"); v != "" {
		info.AlbumArtists = SplitArtists(v, nameDelimiters, true)
	}
	if len(info.AlbumArtists) == 0 {
		info.AlbumArtists = info.Artists
	}
	info.IndexNumber = parseIntPtr(leftPart(t.Get("track"), '/'))
	info.ParentIndexNumber = parseIntPtr(leftPart(t.Get("disc"), '/'))
	for _, k := range []string{"organization", "ensemble", "publisher", "label"} {
		fetchStudios(info, k)
	}
	for _, m := range musicBrainzTags { // mehrere möglich, gespeichert wird der erste
		for _, k := range []string{m.name, m.vorbis} {
			if ids := splitTrim(t.Get(k), "/"); len(ids) > 0 {
				info.ProviderIDs[m.provider] = ids[0]
				break
			}
		}
	}
}

// wtvInfo liest die Angaben von Windows Media Center.
func wtvInfo(info *Info, t Tags) {
	if list := splitTrim(t.Get("WM/Genre"), genreDelimiters); len(list) > 0 {
		info.Genres = list
	}
	if v := t.Get("WM/ParentalRating"); !isSpace(v) {
		info.OfficialRating = v
	}
	if v := t.Get("WM/MediaCredits"); v != "" {
		info.People = nil
		for _, name := range splitTrim(v, basicDelimiters) {
			info.People = append(info.People, store.Person{Name: name, Type: dto.PersonKindActor})
		}
	}
	year := t.Get("WM/OriginalReleaseTime")
	if n := parseIntPtr(year); n != nil {
		info.ProductionYear = n
	}
	if t.Get("WM/MediaOriginalBroadcastDateTime") != "" { // wie im Original wird das Datum aus OriginalReleaseTime gelesen
		if d := parseDate(year); d != nil && len(strings.TrimSpace(year)) > 4 {
			info.PremiereDate = d
		}
	}

	// Oft fehlt der Untertitel und steckt in der Beschreibung: „4/13. The Doctor's Wife: …“ oder „CBeebies. The Mystery: …“
	description := t.Get("WM/SubTitleDescription")
	if isSpace(t.Get("WM/SubTitle")) && !isSpace(description) {
		r := []rune(description)
		if strings.ContainsRune(string(r[:min(len(r), maxSubtitleExtraction)]), ':') {
			subtitle, _, _ := strings.Cut(description, ":")
			description = strings.TrimSpace(subtitle)
			if first, rest, _ := strings.Cut(subtitle, " "); strings.Contains(subtitle, "/") {
				if n := parseIntPtr(leftPart(strings.ReplaceAll(first, ".", ""), '/')); n != nil {
					info.IndexNumber = n
					description = strings.TrimSpace(rest)
				} else if _, after, ok := strings.Cut(subtitle, "."); ok {
					description = strings.TrimSpace(after)
				}
			} else if _, after, ok := strings.Cut(subtitle, "."); ok {
				description = strings.TrimSpace(after)
			}
		}
	}
	if !isSpace(description) {
		info.Overview = description
	}
}

// plist-Knoten der iTunes-Angaben.
type plistNode struct {
	name     string
	text     string
	children []*plistNode
}

// parsePlist liest bis zum ersten Fehler; iTunMOVI ist mitunter nur „<“.
func parsePlist(v string) *plistNode {
	if i := strings.Index(strings.ToLower(v), "<plist"); i >= 0 {
		v = v[i:]
	}
	d := xml.NewDecoder(strings.NewReader(v))
	root := &plistNode{}
	stack := []*plistNode{root}
	for len(stack) < 32 {
		tok, err := d.Token()
		if err != nil {
			break
		}
		top := stack[len(stack)-1]
		switch e := tok.(type) {
		case xml.StartElement:
			n := &plistNode{name: e.Name.Local}
			top.children = append(top.children, n)
			stack = append(stack, n)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			top.text += string(e)
		}
	}
	return root
}

// itunesInfo übernimmt Studio und Personen. Wie im Original zählt für Personen der zuletzt abgeschlossene Schlüssel und der
// letzte Schlüssel des Verzeichnisses bleibt außen vor.
func itunesInfo(info *Info, v string) {
	root := parsePlist(v)
	if len(root.children) == 0 {
		return
	}
	for _, dict := range root.children[0].children {
		if dict.name != "dict" {
			continue
		}
		key, values := "", []string(nil)
		for _, n := range dict.children {
			switch n.name {
			case "key":
				if !isSpace(key) {
					itunesPair(info, key, values)
				}
				key, values = n.text, nil
			case "string":
				values = append(values, n.text)
			case "array":
				for _, e := range n.children {
					if e.name != "dict" || isSpace(key) {
						continue
					}
					var name, value string
					for _, c := range e.children {
						switch c.name {
						case "key":
							name = strings.TrimSpace(c.text)
						case "string":
							value = strings.TrimSpace(c.text)
						}
					}
					if name != "" {
						values = append(values, value)
					}
				}
			}
		}
	}
}

func itunesPair(info *Info, key string, values []string) {
	list := []string{}
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			list = append(list, v)
		}
	}
	list = distinctFold(list)
	info.People = nil
	var kind dto.PersonKind
	switch strings.ToLower(key) {
	case "studio":
		info.Studios = list
		return
	case "screenwriters":
		kind = dto.PersonKindWriter
	case "producers":
		kind = dto.PersonKindProducer
	case "directors":
		kind = dto.PersonKindDirector
	default:
		return
	}
	for _, name := range list {
		info.People = append(info.People, store.Person{Name: name, Type: kind})
	}
}
