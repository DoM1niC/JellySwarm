package api

import (
	"cmp"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // der Browser nennt seine Zeitzone, das Abbild kennt nicht unbedingt eine

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/session"
	"git.3dns.eu/3DNS/instant-server/internal/stats"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Wege der Verwaltung unter /admin. Alles andere dort läuft über die Schnittstelle des Originals.
func init() {
	admin := []string{"RequiresElevation"}
	legacy = append(legacy,
		ContractRoute{"GET", "/Instant/Status", "GetInstantStatus", admin},
		ContractRoute{"GET", "/Instant/Stats/Overview", "GetStatsOverview", admin},
		ContractRoute{"GET", "/Instant/Stats/Titles", "GetStatsTitles", admin},
		ContractRoute{"GET", "/Instant/Stats/Titles/{itemId}", "GetStatsTitle", admin},
		ContractRoute{"GET", "/Instant/Stats/History", "GetStatsHistory", admin},
		ContractRoute{"GET", "/Instant/Stats/Clients", "GetStatsClients", admin},
		ContractRoute{"DELETE", "/Instant/Stats/History", "ClearStatsHistory", admin},
		ContractRoute{"DELETE", "/Instant/Stats/History/{id}", "DeleteStatsHistory", admin},
		ContractRoute{"GET", "/Instant/Stats/Untouched", "GetStatsUntouched", admin},
		ContractRoute{"GET", "/Instant/Stats/Options", "GetStatsOptions", admin},
		ContractRoute{"POST", "/Instant/Stats/Options", "SetStatsOptions", admin},
	)
}

type statsOptionsDto struct {
	Enabled       bool
	KeepDays      int
	ExcludedUsers dto.List[dto.ID]
}

type historyDto struct {
	Id, UserId, ItemId, SeriesId            dto.ID
	UserName, Name, SeriesName              string
	Kind                                    store.Kind
	Season, Episode                         *int
	Client, Device, Method, Detail          string
	DateStarted, DateEnded                  dto.Time
	Seconds                                 int64
	StartTicks, PositionTicks, RunTimeTicks int64
	IsCompleted                             bool
	Source                                  string
}

func historyOf(p *store.Playback, user string) historyDto {
	return historyDto{p.ID, p.UserID, p.ItemID, p.SeriesID, user, p.Name, p.SeriesName, p.Kind, p.Season, p.Episode, p.Client, p.Device, p.Method, p.Detail,
		p.Started, p.Ended, p.Seconds, p.StartTicks, p.PositionTicks, p.RunTimeTicks, p.Completed, p.Source}
}

// streams zählt laufende Wiedergaben.
func (s *Server) streams() (all, transcoding int) {
	l, err := s.Sessions.Sessions(context.Background(), session.Filter{})
	if err != nil {
		return 0, 0
	}
	for _, x := range l {
		if x.NowPlayingItem == nil {
			continue
		}
		if all++; x.PlayState != nil && dto.V(x.PlayState.PlayMethod) == dto.PlayMethodTranscode {
			transcoding++
		}
	}
	return all, transcoding
}

func (s *Server) databaseSize(ctx context.Context) (n int64) {
	if s.Store.DB.Dialect() == db.Postgres {
		_ = s.Store.DB.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&n)
		return n
	}
	for _, x := range []string{"", "-wal"} {
		if i, err := os.Stat(filepath.Join(s.Config.Data(), "jellyfin.db"+x)); err == nil {
			n += i.Size()
		}
	}
	return n
}

func (s *Server) registerStats() {
	// with sorgt dafür, dass ein Server ohne Statistik (Tests) sauber antwortet.
	with := func(h Handler) Handler {
		return func(c *Ctx) error {
			if s.Stats == nil {
				return &Error{Status: http.StatusNotImplemented, Text: "Nicht umgesetzt"}
			}
			return h(c)
		}
	}
	started := time.Now()
	s.on("GetInstantStatus", with(func(c *Ctx) error {
		type database struct {
			Kind string
			Size int64
		}
		r := struct {
			Version, Go string
			Started     dto.Time
			Cores       int
			Database    database
			Samples     dto.List[stats.Sample]
		}{Version, runtime.Version(), dto.At(started), runtime.NumCPU(), database{"SQLite", s.databaseSize(c.R.Context())}, s.Stats.Load.Samples()}
		if s.Store.DB.Dialect() == db.Postgres {
			r.Database.Kind = "PostgreSQL"
		}
		if n := c.Int("samples"); n != nil && *n >= 0 && *n < len(r.Samples) {
			r.Samples = r.Samples[len(r.Samples)-*n:]
		}
		return c.JSON(r)
	}))
	location := func(c *Ctx) *time.Location {
		if n := c.Str("timeZone"); n != "" {
			if l, err := time.LoadLocation(n); err == nil {
				return l
			}
		}
		return time.Local
	}
	filter := func(c *Ctx) store.PlaybackFilter {
		f := store.PlaybackFilter{To: time.Now(), User: c.ID("userId"), Search: c.Str("search")}
		if d := c.Int("days"); d != nil && *d > 0 { // ganze Tage: heute und die davor
			t := f.To.In(location(c))
			f.From = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).AddDate(0, 0, 1-min(*d, 36500))
		}
		switch c.Str("kind") {
		case "movies":
			f.Kinds = []store.Kind{dto.BaseItemKindMovie, dto.BaseItemKindVideo, dto.BaseItemKindMusicVideo}
		case "series":
			f.Kinds = []store.Kind{dto.BaseItemKindEpisode}
		case "music":
			f.Kinds = []store.Kind{dto.BaseItemKindAudio, dto.BaseItemKindAudioBook}
		}
		return f
	}
	page := func(c *Ctx, limit int) (start, n int) {
		start, n = max(0, dto.V(c.Int("startIndex"))), limit
		if v := c.Int("limit"); v != nil {
			n = max(1, min(*v, 1000))
		}
		return start, n
	}
	s.on("GetStatsOverview", with(func(c *Ctx) error {
		o, err := s.Stats.Overview(c.R.Context(), filter(c), location(c))
		if err != nil {
			return err
		}
		return c.JSON(o)
	}))
	s.on("GetStatsTitles", with(func(c *Ctx) error {
		what := cmp.Or(c.Str("group"), "movies")
		l, err := s.Stats.Titles(c.R.Context(), filter(c), what, c.Str("sortBy"))
		if err != nil {
			return err
		}
		if dto.V(c.Bool("reverse")) {
			slices.Reverse(l)
		}
		start, n := page(c, 50)
		total := len(l)
		l = l[min(start, total):min(start+n, total)]
		return c.JSON(struct {
			Items            dto.List[stats.Row]
			TotalRecordCount int
		}{l, total})
	}))
	s.on("GetStatsTitle", with(func(c *Ctx) error {
		t, err := s.Stats.Title(c.R.Context(), c.ID("itemId"), filter(c))
		if err != nil {
			return err
		}
		if t == nil {
			return ErrNotFound
		}
		return c.JSON(t)
	}))
	s.on("GetStatsHistory", with(func(c *Ctx) error {
		ctx, f := c.R.Context(), filter(c)
		f.Item, f.Series, f.Newest = c.ID("itemId"), c.ID("seriesId"), !dto.V(c.Bool("reverse"))
		f.Outcome, f.Method, f.Client = c.Str("outcome"), c.Str("method"), c.Str("client")
		total, err := s.Store.PlaybackCount(ctx, f)
		if err != nil {
			return err
		}
		f.Start, f.Limit = page(c, 50)
		l, err := s.Store.Playbacks(ctx, f)
		if err != nil {
			return err
		}
		names, err := s.Stats.UserNames(ctx)
		if err != nil {
			return err
		}
		r := struct {
			Items            dto.List[historyDto]
			TotalRecordCount int
		}{dto.List[historyDto]{}, total}
		for _, p := range l {
			r.Items = append(r.Items, historyOf(p, names[p.UserID]))
		}
		return c.JSON(r)
	}))
	s.on("GetStatsClients", with(func(c *Ctx) error {
		l, err := s.Store.PlaybackClients(c.R.Context())
		if err != nil {
			return err
		}
		return c.JSON(append(dto.List[string]{}, l...))
	}))
	s.on("DeleteStatsHistory", with(func(c *Ctx) error {
		id := c.ID("id")
		if id.IsEmpty() {
			return ErrNotFound
		}
		n, err := s.Store.DeletePlaybacks(c.R.Context(), id, time.Time{})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return c.NoContent()
	}))
	s.on("ClearStatsHistory", with(func(c *Ctx) error {
		n, err := s.Store.DeletePlaybacks(c.R.Context(), dto.EmptyID, time.Time{})
		if err != nil {
			return err
		}
		by := "API-Schlüssel"
		if u := c.User(); u != nil {
			by = u.Name
		}
		s.Log.Info("Wiedergabestatistik gelöscht", "anzahl", n, "von", by)
		return c.NoContent()
	}))
	s.on("GetStatsUntouched", with(func(c *Ctx) error {
		kind := dto.BaseItemKindMovie
		if c.Str("kind") == "series" {
			kind = dto.BaseItemKindSeries
		}
		l, err := s.Store.Untouched(c.R.Context(), kind)
		if err != nil {
			return err
		}
		if t := strings.ToLower(c.Str("search")); t != "" {
			l = slices.DeleteFunc(l, func(u *store.Untouched) bool { return !strings.Contains(strings.ToLower(u.Name), t) })
		}
		var size int64
		for _, u := range l {
			size += u.Size
		}
		switch c.Str("sortBy") {
		case "size":
			slices.SortStableFunc(l, func(a, b *store.Untouched) int { return cmp.Compare(b.Size, a.Size) })
		case "created":
			slices.SortStableFunc(l, func(a, b *store.Untouched) int { return a.Created.Compare(b.Created.Time) })
		}
		if dto.V(c.Bool("reverse")) {
			slices.Reverse(l)
		}
		start, n := page(c, 50)
		r := struct {
			Items            dto.List[untouchedDto]
			TotalRecordCount int
			TotalSize        int64
		}{dto.List[untouchedDto]{}, len(l), size}
		for _, u := range l[min(start, len(l)):min(start+n, len(l))] {
			r.Items = append(r.Items, untouchedDto{u.ID, u.Name, u.Year, u.Files, u.Size, u.Created})
		}
		return c.JSON(r)
	}))
	options := func(c *Ctx) error {
		o := s.Stats.Options()
		return c.JSON(statsOptionsDto{o.Enabled, o.KeepDays, append(dto.List[dto.ID]{}, o.ExcludedUsers...)})
	}
	s.on("GetStatsOptions", with(options))
	s.on("SetStatsOptions", with(func(c *Ctx) error {
		in := statsOptionsDto{Enabled: true}
		if err := c.bodyObject(&in); err != nil {
			return err
		}
		if err := s.Stats.SetOptions(c.R.Context(), stats.Options{Enabled: in.Enabled, KeepDays: in.KeepDays, ExcludedUsers: in.ExcludedUsers}); err != nil {
			return err
		}
		return options(c)
	}))
}

type untouchedDto struct {
	Id          dto.ID
	Name        string
	Year        *int
	Files       int
	Size        int64
	DateCreated dto.Time
}
