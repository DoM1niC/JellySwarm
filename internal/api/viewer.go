package api

import (
	"cmp"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/stats"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Wege der eigenen Oberfläche unter /app für alle Benutzer: die eigene Statistik, was neu dazugekommen ist und was hier gerade beliebt ist.
// Jeder sieht nur Eigenes und nur Titel, die er öffnen darf.
func init() {
	legacy = append(legacy,
		ContractRoute{"GET", "/Instant/Me/Stats", "GetMyStats", angemeldet},
		ContractRoute{"GET", "/Instant/Me/History", "GetMyHistory", angemeldet},
		ContractRoute{"GET", "/Instant/News", "GetNews", angemeldet},
		ContractRoute{"GET", "/Instant/News/Items", "GetNewsItems", angemeldet},
		ContractRoute{"GET", "/Instant/Popular", "GetPopular", angemeldet},
		ContractRoute{"POST", "/Instant/Users/{userId}/DisplayName", "SetDisplayName", []string{"RequiresElevation"}},
		ContractRoute{"GET", "/Instant/Web", "GetWebOptions", nil},
		ContractRoute{"POST", "/Instant/Web", "SetWebOptions", []string{"RequiresElevation"}},
	)
}

const settingHome = "web.home"

// appPresent: Ohne die Dateien der eigenen Oberfläche gibt es sie nicht.
func (s *Server) appPresent() bool {
	if s.Config.App == "" {
		return false
	}
	i, err := os.Stat(filepath.Join(s.Config.App, "index.html"))
	return err == nil && i.Mode().IsRegular()
}

const (
	homeClassic = "classic"
	homeApp     = "app"
	homeOnly    = "only" // wie app, und im Browser geht es auch auf Wunsch nicht mehr zur Oberfläche des Originals
)

// home sagt, welche Oberfläche Browser bekommen; ohne Wahl die eigene. Den Einrichtungsassistenten hat nur die des Originals.
func (s *Server) home(ctx context.Context) string {
	v, err := s.Store.Setting(ctx, settingHome)
	if err != nil || !s.appPresent() || !s.Config.Server().IsStartupWizardCompleted {
		return homeClassic
	}
	return cmp.Or(v, homeApp)
}

type webOptionsDto struct {
	Home        string  // classic, app oder only
	Present     bool    // ist die eigene Oberfläche da?
	Name        string  // eingestellter Name des Servers; leer, wenn es keinen gibt (ServerName nennt dann den Rechner)
	Description *string // Text für Linkvorschauen; fehlt er beim Speichern, bleibt der bisherige
}

func timeZone(c *Ctx) *time.Location {
	if n := c.Str("timeZone"); n != "" {
		if l, err := time.LoadLocation(n); err == nil {
			return l
		}
	}
	return time.Local
}

// since liefert den Anfang von days ganzen Tagen (heute zählt mit); ohne Angabe gilt sonst, 0 heißt alles.
func since(c *Ctx, now time.Time, sonst int) time.Time {
	d := sonst
	if n := c.Int("days"); n != nil {
		d = *n
	}
	if d <= 0 {
		return time.Time{}
	}
	t := now.In(timeZone(c))
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).AddDate(0, 0, 1-min(d, 36500))
}

func pageOf(c *Ctx, limit, most int) (start, n int) {
	start, n = max(0, dto.V(c.Int("startIndex"))), limit
	if v := c.Int("limit"); v != nil {
		n = max(1, min(*v, most))
	}
	return start, n
}

func cut[T any](l []T, start, n int) []T { return l[min(start, len(l)):min(start+n, len(l))] }

var newsKinds = map[string][]store.Kind{
	"movies": {dto.BaseItemKindMovie}, "series": {dto.BaseItemKindEpisode}, "music": {dto.BaseItemKindAudio},
	"": {dto.BaseItemKindMovie, dto.BaseItemKindSeries, dto.BaseItemKindEpisode, dto.BaseItemKindMusicAlbum, dto.BaseItemKindAudio},
}

type newsCounts struct {
	Movies, Series, Episodes, Albums, Songs int
	Seconds, Bytes                          int64
}

func (n *newsCounts) add(a *store.Added) {
	switch a.Kind {
	case dto.BaseItemKindMovie:
		n.Movies++
	case dto.BaseItemKindSeries:
		n.Series++
		return // Laufzeit und Größe stehen bei den Folgen
	case dto.BaseItemKindEpisode:
		n.Episodes++
	case dto.BaseItemKindMusicAlbum:
		n.Albums++
		return
	case dto.BaseItemKindAudio:
		n.Songs++
	}
	n.Seconds += a.RunTimeTicks / 10_000_000
	n.Bytes += a.Size
}

type newsDay struct {
	Date   string
	Counts newsCounts
}

type newsDto struct {
	Library, Added newsCounts  // alles und davon im Zeitraum
	Previous       *newsCounts `json:",omitzero"` // gleich langer Zeitraum davor
	Days           dto.List[newsDay]
}

type newsEntry struct {
	Date  string
	Count int // neue Folgen einer Serie oder Lieder eines Albums an diesem Tag
	Item  dto.BaseItemDto
}

// added liefert, was der Benutzer von der Mediathek sehen darf, jüngste zuerst.
func (s *Server) added(ctx context.Context, u *store.User, kinds []store.Kind, from time.Time) ([]store.Added, error) {
	f := store.NewQuery(u)
	f.IncludeTypes, f.IsVirtual, f.GroupByKey = kinds, dto.P(false), false
	if !from.IsZero() {
		f.MinDateCreated = dto.At(from)
	}
	if err := s.restrict(ctx, f); err != nil {
		return nil, err
	}
	return s.Store.Added(ctx, f)
}

func (s *Server) getNews(c *Ctx) error {
	u, err := c.NeedUser("userId")
	if err != nil {
		return err
	}
	now := time.Now()
	from, loc := since(c, now, 30), timeZone(c)
	l, err := s.added(c.R.Context(), u, newsKinds[""], time.Time{})
	if err != nil {
		return err
	}
	r := newsDto{Days: dto.List[newsDay]{}}
	var before newsCounts
	start := from.Add(-now.Sub(from))
	for n := range l {
		a := &l[n]
		r.Library.add(a)
		switch {
		case !a.Created.Before(from):
			r.Added.add(a)
			d := a.Created.In(loc).Format(time.DateOnly)
			if k := len(r.Days); k == 0 || r.Days[k-1].Date != d {
				r.Days = append(r.Days, newsDay{Date: d})
			}
			r.Days[len(r.Days)-1].Counts.add(a)
		case !a.Created.Before(start):
			before.add(a)
		}
	}
	if !from.IsZero() {
		r.Previous = &before
	}
	slices.Reverse(r.Days)
	return c.JSON(r)
}

// getNewsItems nennt die Zugänge einzeln; Folgen einer Serie und Lieder eines Albums vom selben Tag stehen in einer Zeile.
func (s *Server) getNewsItems(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.NeedUser("userId")
	if err != nil {
		return err
	}
	kinds := []store.Kind{dto.BaseItemKindMovie, dto.BaseItemKindEpisode, dto.BaseItemKindAudio}
	if k := newsKinds[c.Str("kind")]; c.Str("kind") != "" && k != nil {
		kinds = k
	}
	l, err := s.added(ctx, u, kinds, since(c, time.Now(), 30))
	if err != nil {
		return err
	}
	type key struct {
		day string
		id  dto.ID
	}
	type row struct {
		key
		count int
	}
	var rows []*row
	seen, loc := map[key]*row{}, timeZone(c)
	for _, a := range l {
		k := key{a.Created.In(loc).Format(time.DateOnly), a.ID}
		switch a.Kind {
		case dto.BaseItemKindEpisode:
			k.id = cmp.Or(a.SeriesID, a.ID)
		case dto.BaseItemKindAudio:
			k.id = cmp.Or(a.ParentID, a.ID)
		}
		if x := seen[k]; x != nil {
			x.count++
			continue
		}
		x := &row{k, 1}
		seen[k], rows = x, append(rows, x)
	}
	start, n := pageOf(c, 60, 200)
	r := struct {
		Items            dto.List[newsEntry]
		TotalRecordCount int
	}{dto.List[newsEntry]{}, len(rows)}
	rows = cut(rows, start, n)
	ids := make([]dto.ID, 0, len(rows))
	for _, x := range rows {
		ids = append(ids, x.id)
	}
	items, err := s.presentIDs(c, u, ids)
	if err != nil {
		return err
	}
	for _, x := range rows {
		if i, ok := items[x.id]; ok {
			r.Items = append(r.Items, newsEntry{x.day, x.count, i})
		}
	}
	return c.JSON(r)
}

// presentIDs beschreibt die Titel, die der Benutzer sehen darf.
func (s *Server) presentIDs(c *Ctx, u *store.User, ids []dto.ID) (map[dto.ID]dto.BaseItemDto, error) {
	r := map[dto.ID]dto.BaseItemDto{}
	if len(ids) == 0 {
		return r, nil
	}
	ctx := c.R.Context()
	f := store.NewQuery(u)
	f.IDs, f.GroupByKey = ids, false
	if err := s.allLibraries(ctx, f); err != nil {
		return nil, err
	}
	l, _, err := s.byIDs(ctx, &listing{Query: f})
	if err != nil {
		return nil, err
	}
	d, err := s.Present.Items(ctx, l, u, c.options())
	if err != nil {
		return nil, err
	}
	for _, i := range d {
		r[i.Id] = i
	}
	return r, nil
}

// getPopular nennt, was auf diesem Server am meisten Leute sehen. Wie viele und wer es war, steht bewusst nicht dabei.
func (s *Server) getPopular(c *Ctx) error {
	u, err := c.NeedUser("userId")
	if err != nil {
		return err
	}
	what := "movies"
	if k := c.Str("kind"); k == "series" || k == "music" {
		what = k
	}
	now := time.Now()
	l, err := s.Stats.Titles(c.R.Context(), store.PlaybackFilter{From: since(c, now, 30), To: now}, what, "viewers")
	if err != nil {
		return err
	}
	_, n := pageOf(c, 10, 50)
	var ids []dto.ID
	for _, x := range cut(l, 0, 4*n) { // Reserve für Gelöschtes und Gesperrtes
		if !x.Id.IsEmpty() {
			ids = append(ids, x.Id)
		}
	}
	items, err := s.presentIDs(c, u, ids)
	if err != nil {
		return err
	}
	r := dto.List[dto.BaseItemDto]{}
	for _, id := range ids {
		if i, ok := items[id]; ok && len(r) < n {
			r = append(r, i)
		}
	}
	return c.JSON(r)
}

type myStatsDto struct {
	Overview *stats.Overview
	Genres   dto.List[stats.Share]
	Recorded bool // wird für dieses Konto aufgezeichnet?
	Streak   int  // so viele Tage hintereinander bis heute oder gestern
}

func (s *Server) getMyStats(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.NeedUser("")
	if err != nil {
		return err
	}
	now, loc := time.Now(), timeZone(c)
	f := store.PlaybackFilter{From: since(c, now, 365), To: now, User: u.ID}
	o, err := s.Stats.Overview(ctx, f, loc)
	if err != nil {
		return err
	}
	o.UserRows = dto.List[stats.Row]{} // nur man selbst
	opt := s.Stats.Options()
	r := myStatsDto{Overview: o, Genres: dto.List[stats.Share]{}, Recorded: opt.Enabled && !slices.Contains(opt.ExcludedUsers, u.ID)}
	genres := map[string]*stats.Share{}
	for _, what := range []string{"movies", "series"} {
		rows, err := s.Stats.Titles(ctx, f, what, "seconds")
		if err != nil {
			return err
		}
		by := map[dto.ID]stats.Row{}
		var ids []dto.ID
		for _, x := range rows {
			by[x.Id], ids = x, append(ids, x.Id)
		}
		items, err := s.Store.Items(ctx, ids, store.Load{})
		if err != nil {
			return err
		}
		for _, i := range items {
			for _, g := range i.Genres {
				if genres[g] == nil {
					genres[g] = &stats.Share{Name: g}
				}
				genres[g].Plays += by[i.ID].Plays
				genres[g].Seconds += by[i.ID].Seconds
			}
		}
	}
	for _, g := range genres {
		r.Genres = append(r.Genres, *g)
	}
	slices.SortFunc(r.Genres, func(a, b stats.Share) int {
		return cmp.Or(cmp.Compare(b.Seconds, a.Seconds), strings.Compare(a.Name, b.Name))
	})
	r.Genres = cut(r.Genres, 0, 12)
	if r.Streak, err = s.streak(ctx, u.ID, now, loc); err != nil {
		return err
	}
	return c.JSON(r)
}

// streak zählt die Tage in Folge, an denen etwas lief. Heute darf noch fehlen.
func (s *Server) streak(ctx context.Context, user dto.ID, now time.Time, loc *time.Location) (n int, err error) {
	l, err := s.Store.Playbacks(ctx, store.PlaybackFilter{User: user, From: now.AddDate(-1, 0, 0)})
	if err != nil {
		return 0, err
	}
	days := map[string]bool{}
	for _, p := range l {
		days[p.Started.In(loc).Format(time.DateOnly)] = true
	}
	d := now.In(loc)
	if !days[d.Format(time.DateOnly)] {
		d = d.AddDate(0, 0, -1)
	}
	for ; days[d.Format(time.DateOnly)]; d = d.AddDate(0, 0, -1) {
		n++
	}
	return n, nil
}

func (s *Server) getMyHistory(c *Ctx) error {
	ctx := c.R.Context()
	u, err := c.NeedUser("")
	if err != nil {
		return err
	}
	now := time.Now()
	f := store.PlaybackFilter{From: since(c, now, 0), To: now, User: u.ID, Search: c.Str("search"), Outcome: c.Str("outcome"), Newest: true}
	if k := newsKinds[c.Str("kind")]; c.Str("kind") != "" {
		f.Kinds = k
	}
	total, err := s.Store.PlaybackCount(ctx, f)
	if err != nil {
		return err
	}
	f.Start, f.Limit = pageOf(c, 50, 200)
	l, err := s.Store.Playbacks(ctx, f)
	if err != nil {
		return err
	}
	r := struct {
		Items            dto.List[historyDto]
		TotalRecordCount int
	}{dto.List[historyDto]{}, total}
	for _, p := range l {
		r.Items = append(r.Items, historyOf(p, u.Label()))
	}
	return c.JSON(r)
}

func (s *Server) registerViewer() {
	with := func(h Handler) Handler {
		return func(c *Ctx) error {
			if s.Stats == nil {
				return &Error{Status: http.StatusNotImplemented, Text: "Nicht umgesetzt"}
			}
			return h(c)
		}
	}
	s.on("SetDisplayName", func(c *Ctx) error {
		var in struct{ DisplayName string }
		if err := c.bodyObject(&in); err != nil {
			return err
		}
		name := strings.TrimSpace(in.DisplayName)
		if len([]rune(name)) > 100 || strings.ContainsFunc(name, unicode.IsControl) {
			return &Error{Status: http.StatusBadRequest, Text: "Der Anzeigename ist zu lang oder enthält Steuerzeichen"}
		}
		id := userID(c)
		if u, err := s.Store.User(c.R.Context(), id); err != nil {
			return err
		} else if u == nil {
			return ErrNotFound
		}
		if err := s.accounts().setDisplayName(c.R.Context(), id, name, true); err != nil {
			return err
		}
		return c.NoContent()
	})
	s.on("GetNews", s.getNews)
	s.on("GetNewsItems", s.getNewsItems)
	s.on("GetPopular", with(s.getPopular))
	s.on("GetMyStats", with(s.getMyStats))
	s.on("GetMyHistory", with(s.getMyHistory))
	options := func(c *Ctx) error {
		v, err := s.Store.Setting(c.R.Context(), settingHome)
		if err != nil {
			return err
		}
		d, err := s.Store.Setting(c.R.Context(), settingDescription)
		if err != nil {
			return err
		}
		present, sonst := s.appPresent(), homeClassic
		if present {
			sonst = homeApp
		}
		return c.JSON(webOptionsDto{cmp.Or(v, sonst), present, s.shareName(), &d})
	}
	s.on("GetWebOptions", options)
	s.on("SetWebOptions", func(c *Ctx) error {
		var in webOptionsDto
		if err := c.bodyObject(&in); err != nil {
			return err
		}
		if !slices.Contains([]string{homeClassic, homeApp, homeOnly}, in.Home) {
			return &Error{Status: http.StatusBadRequest, Text: "Home muss classic, app oder only sein"}
		}
		if in.Description != nil {
			d := strings.Join(strings.Fields(*in.Description), " ")
			if utf8.RuneCountInString(d) > maxDescription {
				return &Error{Status: http.StatusBadRequest, Text: "Die Beschreibung ist zu lang"}
			}
			if err := s.Store.SetSetting(c.R.Context(), settingDescription, d); err != nil {
				return err
			}
		}
		if err := s.Store.SetSetting(c.R.Context(), settingHome, in.Home); err != nil {
			return err
		}
		return options(c)
	})
}
