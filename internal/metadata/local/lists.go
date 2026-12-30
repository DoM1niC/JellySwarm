package local

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// XMLProvider ist der Name des Anbieters für collection.xml und playlist.xml.
const XMLProvider = "Emby Xml"

// LinkedChild ist ein Verweis aus einer Sammlung oder Wiedergabeliste. Relative Pfade gelten ab dem Ordner der Datei.
type LinkedChild struct {
	Path   string
	ItemID string // nur in alten Dateien
}

// ListPath ist die XML-Datei einer Sammlung oder Wiedergabeliste; leer bei anderen Arten.
func ListPath(it *store.Item) string {
	switch {
	case !isFile(it.Path):
	case it.Kind == kBoxSet:
		return filepath.Join(it.Path, "collection.xml")
	case it.Kind == kPlaylist && isPlaylistFile(it.Path):
		return changeExt(it.Path, ".xml")
	case it.Kind == kPlaylist:
		return filepath.Join(it.Path, "playlist.xml")
	}
	return ""
}

// ListChanged meldet, ob die XML-Datei jünger ist als der gespeicherte Eintrag.
func ListChanged(it *store.Item) bool {
	st, err := os.Stat(ListPath(it))
	return err == nil && st.ModTime().After(it.DateLastSaved.Time)
}

// ReadList liest collection.xml oder playlist.xml. Ohne Datei: (nil, nil). Fehlerhaftes XML ist hier ein Fehler, damit aus einer
// halben Datei keine halbe Liste wird.
func ReadList(ctx context.Context, it *store.Item) (*Result, error) {
	path := ListPath(it)
	if path == "" {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b, err := readLimited(path, maxListSize)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	root, err := parseXML(decodeText(b))
	if err != nil {
		return nil, err
	}
	res := &Result{Path: path}
	res.Provider = XMLProvider
	res.Item = &store.Item{Kind: it.Kind}
	for e := range root.elements {
		listElement(e, res)
	}
	return res, nil
}

func listElement(e *node, res *Result) {
	it := res.Item
	each := func(name string, f func(string)) {
		for c := range e.elements {
			if v := c.trimmed(); c.name == name && v != "" {
				f(v)
			}
		}
	}
	people := func(k dto.PersonKind) {
		for _, n := range splitNames(e.content()) {
			res.People = AddPerson(res.People, store.Person{Name: n, Type: k})
		}
	}
	switch e.name {
	case "PlaylistMediaType":
		if v := dto.MediaType(e.trimmed()); slices.Contains(v.Values(), string(v)) && it.Kind == kPlaylist {
			it.Data.PlaylistMediaType = string(v)
		}
	case "PlaylistItems":
		if it.Kind == kPlaylist {
			res.Links = linkedChildren(e, "PlaylistItem")
		}
	case "CollectionItems":
		if it.Kind == kBoxSet {
			res.Links = linkedChildren(e, "CollectionItem")
		}
	case "Added":
		if t, ok := parseDateTime(e.content()); ok {
			it.DateCreated = t
		}
	case "OriginalTitle":
		it.OriginalTitle = e.trimmed()
	case "LocalTitle":
		it.Name = e.trimmed()
	case "CriticRating":
		if v, ok := parseFloat(e.content()); ok {
			it.CriticRating = &v
		}
	case "SortTitle":
		it.ForcedSortName = e.trimmed()
	case "Overview", "Description":
		it.Overview = e.trimmed()
	case "Language":
		it.PreferredMetadataLanguage = e.trimmed()
	case "CountryCode":
		it.PreferredMetadataCountryCode = e.trimmed()
	case "LockedFields":
		if v := e.trimmed(); v != "" {
			it.LockedFields = parseLockedFields(v)
		}
	case "TagLines", "Taglines": // das Original schreibt „Taglines“, liest aber „TagLines“
		each("Tagline", func(v string) { it.Tagline = v })
	case "ContentRating", "MPAARating":
		it.OfficialRating = e.trimmed()
	case "CustomRating":
		it.CustomRating = e.trimmed()
	case "RunningTime":
		setRuntimeMinutes(it, e.trimmed())
	case "LockData":
		it.IsLocked = strings.EqualFold(e.trimmed(), "true")
	case "Network":
		for _, n := range splitNames(e.content()) {
			it.Studios = addUnique(it.Studios, n)
		}
	case "Director":
		people(dto.PersonKindDirector)
	case "Writer":
		people(dto.PersonKindWriter)
	case "Actors":
		people(dto.PersonKindActor)
	case "GuestStars":
		people(dto.PersonKindGuestStar)
	case "Trailer":
		addTrailer(it, e.trimmed())
	case "Trailers":
		each("Trailer", func(v string) { addTrailer(it, v) })
	case "DisplayOrder":
		if v := e.trimmed(); v != "" && it.Kind == kBoxSet {
			it.Data.DisplayOrder = v
		}
	case "ProductionYear":
		if v, ok := parseInt(e.content()); ok && v > 1850 {
			it.ProductionYear = &v
		}
	case "Rating", "IMDBrating":
		if v, ok := parseDecimal(strings.ReplaceAll(e.content(), ",", ".")); ok {
			it.CommunityRating = &v
		}
	case "BirthDate", "PremiereDate", "FirstAired":
		if t, err := time.Parse(time.DateOnly, e.trimmed()); err == nil {
			it.PremiereDate, it.ProductionYear = dto.At(t), dto.P(t.Year())
		}
	case "DeathDate", "EndDate":
		if t, err := time.Parse(time.DateOnly, e.trimmed()); err == nil {
			it.EndDate = dto.At(t)
		}
	case "CollectionNumber":
		trySetProvider(it, "TmdbCollection", e.content())
	case "IMDB":
		trySetProvider(it, "Imdb", e.content())
	case "Genres":
		each("Genre", func(v string) { it.Genres = addUnique(it.Genres, v) })
	case "Tags":
		each("Tag", func(v string) {
			if !slices.Contains(it.Tags, v) {
				it.Tags = append(it.Tags, v)
			}
		})
	case "Studios":
		each("Studio", func(v string) { it.Studios = addUnique(it.Studios, v) })
	case "Persons":
		for c := range e.elements {
			if c.name == "Person" || c.name == "Actor" {
				res.People = AddPerson(res.People, personElement(c))
			}
		}
	case "Shares":
		if it.Kind == kPlaylist {
			it.Data.Shares = shares(e)
		}
	case "OwnerUserId":
		if id, err := dto.ParseID(e.trimmed()); err == nil && it.Kind == kPlaylist {
			it.Data.OwnerUserId = id
		}
	default:
		if name := providerForTag(it.Kind, e.name); name != "" {
			trySetProvider(it, name, e.content())
		}
	}
}

func linkedChildren(e *node, name string) []LinkedChild {
	l := []LinkedChild{}
	for c := range e.elements {
		if c.name != name {
			continue
		}
		var k LinkedChild
		for f := range c.elements {
			switch f.name {
			case "Path":
				k.Path = f.trimmed()
			case "ItemId":
				k.ItemID = f.trimmed()
			}
		}
		if k != (LinkedChild{}) {
			l = append(l, k)
		}
	}
	return l
}

func shares(e *node) []store.PlaylistShare {
	l := []store.PlaylistShare{}
	for c := range e.elements {
		if c.name != "Share" {
			continue
		}
		var s store.PlaylistShare
		for f := range c.elements {
			switch f.name {
			case "UserId":
				s.UserId, _ = dto.ParseID(f.trimmed())
			case "CanEdit":
				s.CanEdit = strings.EqualFold(f.trimmed(), "true")
			}
		}
		if !s.UserId.IsEmpty() {
			l = append(l, s)
		}
	}
	return l
}

// ListEnabledFor meldet, ob nach einer Änderung die XML-Datei zu schreiben ist.
func ListEnabledFor(it *store.Item, u UpdateType) bool {
	return SupportsLocalMetadata(it) && (it.Kind == kBoxSet && u >= UpdateMetadataDownload || it.Kind == kPlaylist && u >= UpdateMetadataImport)
}

// SaveList schreibt collection.xml oder playlist.xml; die Einträge stehen in d.LinkedPaths.
func SaveList(d *SaveData) error {
	path := ListPath(d.Item)
	if path == "" {
		return errors.New("für diese Art gibt es keine XML-Datei: " + string(d.Item.Kind))
	}
	old, err := readLimited(path, maxListSize)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return replaceFile(path, old, renderList(d))
}

func renderList(d *SaveData) []byte {
	it, w := d.Item, newXMLWriter("Item")
	optional := func(name, value string) {
		if value != "" {
			w.element(name, value)
		}
	}
	group := func(name, single string, values []string) {
		if len(values) == 0 {
			return
		}
		w.start(name)
		for _, v := range values {
			w.element(single, v)
		}
		w.end()
	}
	optional("ContentRating", it.OfficialRating)
	if !it.DateCreated.IsZero() {
		// Das Original schreibt die Ortszeit, liest sie aber als UTC; mit UTC stimmt beides.
		w.element("Added", it.DateCreated.Format("01/02/2006 15:04:05"))
	}
	w.element("LockData", lowerBool(it.IsLocked))
	optional("LockedFields", joinFields(it.LockedFields))
	if it.CriticRating != nil {
		w.element("CriticRating", formatFloat(*it.CriticRating))
	}
	optional("Overview", it.Overview)
	optional("OriginalTitle", it.OriginalTitle)
	optional("CustomRating", it.CustomRating)
	optional("LocalTitle", it.Name)
	optional("SortTitle", it.ForcedSortName)
	if !it.PremiereDate.IsZero() {
		w.element("PremiereDate", it.PremiereDate.Format(time.DateOnly))
	}
	if !it.EndDate.IsZero() {
		w.element("EndDate", it.EndDate.Format(time.DateOnly))
	}
	var trailers []string
	for _, t := range it.Data.RemoteTrailers {
		trailers = append(trailers, t.Url)
	}
	group("Trailers", "Trailer", trailers)
	group("Countries", "Country", it.ProductionLocations)
	if it.Kind == kBoxSet {
		optional("DisplayOrder", it.Data.DisplayOrder)
	}
	if it.CommunityRating != nil {
		w.element("Rating", formatFloat(*it.CommunityRating))
	}
	if it.ProductionYear != nil {
		w.integer("ProductionYear", *it.ProductionYear)
	}
	optional("Language", it.PreferredMetadataLanguage)
	optional("CountryCode", it.PreferredMetadataCountryCode)
	if it.RunTimeTicks != nil {
		w.element("RunningTime", strconv.FormatInt(*it.RunTimeTicks/(60*dto.TicksPerSecond), 10))
	}
	for _, k := range slices.Sorted(maps.Keys(it.ProviderIDs)) {
		if validName(k) {
			optional(k+"Id", it.ProviderIDs[k])
		}
	}
	if strings.TrimSpace(it.Tagline) != "" {
		group("Taglines", "Tagline", []string{it.Tagline})
	}
	group("Genres", "Genre", it.Genres)
	group("Studios", "Studio", it.Studios)
	group("Tags", "Tag", it.Tags)
	if len(d.People) > 0 {
		w.start("Persons")
		for _, p := range d.People {
			w.start("Person")
			w.element("Name", p.Name)
			w.element("Type", string(p.Type))
			w.element("Role", p.Role)
			if p.SortOrder != nil {
				w.integer("SortOrder", *p.SortOrder)
			}
			w.end()
		}
		w.end()
	}
	links := func(plural, single string) {
		if len(d.LinkedPaths) == 0 {
			return
		}
		w.start(plural)
		for _, p := range d.LinkedPaths {
			if strings.TrimSpace(p) != "" {
				w.start(single)
				w.element("Path", p)
				w.end()
			}
		}
		w.end()
	}
	if it.Kind == kBoxSet {
		links("CollectionItems", "CollectionItem")
		return w.bytes()
	}
	if !isPlaylistFile(it.Path) {
		w.element("OwnerUserId", it.Data.OwnerUserId.String())
		links("PlaylistItems", "PlaylistItem")
	}
	w.start("Shares")
	for _, s := range it.Data.Shares {
		w.start("Share")
		w.element("UserId", s.UserId.Dashed())
		w.element("CanEdit", lowerBool(s.CanEdit))
		w.end()
	}
	w.end()
	if t := it.Data.PlaylistMediaType; t != "" && t != string(dto.MediaTypeUnknown) {
		w.element("PlaylistMediaType", t)
	}
	return w.bytes()
}
