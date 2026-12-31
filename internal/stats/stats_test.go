package stats

import (
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func fresh(t *testing.T) *Service {
	t.Helper()
	d := t.TempDir()
	p, err := config.NewPaths(d, filepath.Join(d, "config"), filepath.Join(d, "cache"), filepath.Join(d, "log"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	k, err := config.New(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Data(), 0o755); err != nil {
		t.Fatal(err)
	}
	target := os.Getenv("TEST_POSTGRES")
	if target == "" {
		b, err := os.ReadFile("../store/testdata/referenz.db")
		if err != nil {
			t.Fatal(err)
		}
		target = filepath.Join(p.Data(), "jellyfin.db")
		if err := os.WriteFile(target, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	x, err := db.Open(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	for _, q := range []string{`DELETE FROM "InstantPlaybacks"`, `DELETE FROM "InstantSettings"`} {
		if _, err := x.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	s, err := New(t.Context(), k, store.New(x, store.Paths{Data: p.Data(), Metadata: p.Metadata()}), &event.Bus{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

const minute = 60 * dto.TicksPerSecond

// player spielt einen Titel: Jeder Schritt ist eine Meldung des Clients.
type player struct {
	t    *testing.T
	s    *Service
	live map[string]*running
	at   time.Time
	user *store.User
	item *store.Item
}

func (p *player) say(k event.PlaybackKind, after time.Duration, pos *int64, paused bool) {
	p.at = p.at.Add(after)
	m := dto.PlayMethodDirectPlay
	p.s.handle(p.live, report{event.Playback{Kind: k, Item: p.item, Users: []*store.User{p.user}, PositionTicks: pos, IsPaused: paused,
		Session: dto.SessionInfoDto{Id: "s", Client: "Test", DeviceName: "TV", PlayState: &dto.PlayerStateInfo{PlayMethod: &m}}}, p.at})
}

// watch meldet alle zehn Sekunden den Fortschritt.
func (p *player) watch(from, to int64) {
	for x := from + 10*dto.TicksPerSecond; x <= to; x += 10 * dto.TicksPerSecond {
		p.say(event.PlaybackProgress, 10*time.Second, dto.P(x), false)
	}
}

func (p *player) rows(want int) []*store.Playback {
	l, err := p.s.Store.Playbacks(p.t.Context(), store.PlaybackFilter{Item: p.item.ID})
	if err != nil || len(l) != want {
		p.t.Helper()
		p.t.Fatalf("%d statt %d Wiedergaben, %v", len(l), want, err)
	}
	return l
}

func TestRecord(t *testing.T) {
	s := fresh(t)
	play := func(run int64) *player {
		return &player{t, s, map[string]*running{}, time.Now().Add(-48 * time.Hour), &store.User{ID: dto.NewID(), Name: "anna"},
			&store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindMovie, Name: "Film", RunTimeTicks: &run}}
	}
	check := func(name string, p *store.Playback, seconds, pos int64, done bool) {
		t.Helper()
		if d := p.Seconds - seconds; d < -1 || d > 1 || p.PositionTicks/minute != pos || p.Completed != done {
			t.Errorf("%s: %d s bis Minute %d, fertig %v; erwartet %d s, %d, %v", name, p.Seconds, p.PositionTicks/minute, p.Completed, seconds, pos, done)
		}
	}

	p := play(20 * minute)
	p.say(event.PlaybackStarted, 0, dto.P(int64(0)), false)
	p.watch(0, 10*minute)
	p.say(event.PlaybackProgress, 5*time.Second, dto.P(10*minute), true)
	p.say(event.PlaybackProgress, 30*time.Minute, dto.P(10*minute), false) // Pause zählt nicht
	p.watch(10*minute, 19*minute)
	p.say(event.PlaybackStopped, time.Second, dto.P(19*minute), false)
	check("ganz gesehen", p.rows(1)[0], 19*60, 19, true)
	if x := p.rows(1)[0]; x.Client != "Test" || x.Device != "TV" || x.Method != "DirectPlay" || x.Source != "live" {
		t.Errorf("%+v", x)
	}

	p = play(20 * minute)
	p.say(event.PlaybackStarted, 0, dto.P(int64(0)), false)
	p.watch(0, 2*minute)
	p.say(event.PlaybackProgress, time.Second, dto.P(19*minute), false) // vorgesprungen
	p.say(event.PlaybackStopped, 10*time.Second, dto.P(19*minute+10*dto.TicksPerSecond), false)
	check("ans Ende gesprungen", p.rows(1)[0], 131, 19, false)

	p = play(20 * minute)
	p.say(event.PlaybackStarted, 0, dto.P(int64(0)), false)
	p.watch(0, 5*minute)
	p.say(event.PlaybackStopped, 5*time.Minute, dto.P(5*minute), false) // verstummt, die Leerlaufprüfung beendet an der letzten Stelle
	check("verstummt", p.rows(1)[0], 300, 5, false)
	p.say(event.PlaybackStarted, 2*time.Minute, dto.P(5*minute), false) // gleich weiter: dieselbe Wiedergabe
	p.watch(5*minute, 20*minute)
	p.say(event.PlaybackStopped, 0, nil, false)
	check("fortgesetzt", p.rows(1)[0], 20*60, 20, true)
	p.say(event.PlaybackStarted, time.Minute, dto.P(int64(0)), false) // noch einmal von vorn: eine neue
	p.watch(0, 3*minute)
	p.say(event.PlaybackStopped, 0, dto.P(3*minute), false)
	check("noch einmal", p.rows(2)[1], 180, 3, false)

	p = play(20 * minute)
	p.say(event.PlaybackStarted, 0, dto.P(int64(0)), false)
	p.say(event.PlaybackStopped, 20*time.Second, dto.P(20*dto.TicksPerSecond), false)
	p.rows(0) // nur durchgeblättert

	p = play(20 * minute)
	p.say(event.PlaybackStarted, 0, dto.P(int64(0)), false)
	p.watch(0, 19*minute)
	first, next := p.item, *p.item
	next.ID, p.item = dto.NewID(), &next
	p.say(event.PlaybackStarted, time.Second, dto.P(int64(0)), false) // die nächste Folge beginnt, ohne dass ein Ende gemeldet wurde
	p.item = first
	check("ohne Stopp", p.rows(1)[0], 19*60, 19, true)

	p = play(20 * minute)
	p.item.ExtraType = dto.P(dto.ExtraTypeTrailer)
	p.say(event.PlaybackStarted, 0, dto.P(int64(0)), false)
	p.watch(0, 2*minute)
	p.say(event.PlaybackStopped, 0, dto.P(2*minute), false)
	p.rows(0)

	if err := s.SetOptions(t.Context(), Options{Enabled: true, ExcludedUsers: []dto.ID{p.user.ID}}); err != nil {
		t.Fatal(err)
	}
	p.item.ExtraType = nil
	p.say(event.PlaybackStarted, 0, dto.P(int64(0)), false)
	p.watch(0, 2*minute)
	p.say(event.PlaybackStopped, 0, dto.P(2*minute), false)
	p.rows(0)

	// Aufbewahrung: Alles hier ist zwei Tage alt
	if err := s.SetOptions(t.Context(), Options{Enabled: true, KeepDays: 1}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Store.PlaybackCount(t.Context(), store.PlaybackFilter{}); err != nil || n != 0 {
		t.Errorf("übrig %d %v", n, err)
	}
}

func TestReportAlbums(t *testing.T) {
	s := fresh(t)
	item := func(kind store.Kind, parent dto.ID, name string) dto.ID {
		i := &store.Item{ID: dto.NewID(), ParentID: parent, Kind: kind, Name: name, IsFolder: kind != dto.BaseItemKindAudio, DateCreated: dto.Now(), DateModified: dto.Now()}
		if err := s.Store.Save(t.Context(), i); err != nil {
			t.Fatal(err)
		}
		return i.ID
	}
	one, two := item(dto.BaseItemKindMusicAlbum, dto.EmptyID, "Eins"), item(dto.BaseItemKindMusicAlbum, dto.EmptyID, "Zwei")
	for name, track := range map[string]dto.ID{"Eins": item(dto.BaseItemKindAudio, one, "Lied"), "Zwei": item(dto.BaseItemKindAudio, item(dto.BaseItemKindFolder, two, "CD 1"), "Lied"), "Weg": dto.NewID()} {
		if err := s.Store.SavePlaybacks(t.Context(), &store.Playback{ID: dto.NewID(), UserID: dto.NewID(), ItemID: track, Kind: dto.BaseItemKindAudio, Name: "Lied", SeriesName: name, Started: dto.Now(), Ended: dto.Now(), Seconds: 60, Source: "live"}); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]dto.ID{"Eins": one, "Zwei": two, "Weg": dto.EmptyID}
	o, err := s.Overview(t.Context(), store.PlaybackFilter{}, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	l, err := s.Titles(t.Context(), store.PlaybackFilter{}, "music", "plays")
	if err != nil {
		t.Fatal(err)
	}
	for _, rows := range []dto.List[Row]{o.Albums, l} {
		if len(rows) != 3 {
			t.Fatalf("%+v", rows)
		}
		for _, r := range rows {
			if r.Id != want[r.Name] {
				t.Errorf("%s: %v statt %v", r.Name, r.Id, want[r.Name])
			}
		}
	}
}

func TestReport(t *testing.T) {
	s := fresh(t)
	anna, ben := dto.NewID(), dto.NewID()
	film, series, e1, e2 := dto.NewID(), dto.NewID(), dto.NewID(), dto.NewID()
	loc, _ := time.LoadLocation("Europe/Berlin")
	now := time.Now().In(loc)
	at := func(days, hour int) dto.Time {
		return dto.At(time.Date(now.Year(), now.Month(), now.Day()-days, hour, 30, 0, 0, loc))
	}
	add := func(user, item dto.ID, kind store.Kind, name string, start dto.Time, minutes, pos int64, done bool, method, detail string) {
		t.Helper()
		p := &store.Playback{ID: dto.NewID(), UserID: user, ItemID: item, Kind: kind, Name: name, Client: "Web", Method: method, Detail: detail, Started: start, Ended: dto.At(start.Add(time.Duration(minutes) * time.Minute)),
			Seconds: minutes * 60, PositionTicks: pos * minute, RunTimeTicks: 100 * minute, Completed: done, Source: "live"}
		if kind == dto.BaseItemKindEpisode {
			p.SeriesID, p.SeriesName, p.Season = series, "Serie", dto.P(1)
			p.Episode = dto.P(map[dto.ID]int{e1: 1, e2: 2}[item])
		}
		if err := s.Store.SavePlaybacks(t.Context(), p); err != nil {
			t.Fatal(err)
		}
	}
	add(anna, film, dto.BaseItemKindMovie, "Film", at(3, 20), 40, 40, false, "DirectPlay", "")
	add(anna, film, dto.BaseItemKindMovie, "Film", at(2, 20), 60, 100, true, "DirectPlay", "")
	add(ben, film, dto.BaseItemKindMovie, "Film", at(2, 10), 30, 35, false, "Transcode", "v:h264 a:aac VideoCodecNotSupported,AudioCodecNotSupported")
	add(ben, e1, dto.BaseItemKindEpisode, "Eins", at(1, 10), 100, 100, true, "DirectPlay", "")
	add(ben, e2, dto.BaseItemKindEpisode, "Zwei", at(1, 12), 10, 10, false, "DirectPlay", "")
	add(ben, e1, dto.BaseItemKindEpisode, "Eins", at(20, 10), 50, 50, false, "DirectPlay", "")

	from := time.Date(now.Year(), now.Month(), now.Day()-6, 0, 0, 0, 0, loc)
	f := store.PlaybackFilter{From: from, To: time.Now().Add(24 * time.Hour)}
	o, err := s.Overview(t.Context(), f, loc)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Totals{Plays: 5, Viewers: 2, Titles: 3, Seconds: 240 * 60, Finished: 2, Open: 2}); o.Totals != want {
		t.Errorf("Summe %+v", o.Totals)
	}
	if o.Previous == nil || o.Unit != "day" || len(o.Buckets) != 8 || o.Buckets[3].Movies != 40*60 || o.Buckets[4].Plays != 2 || o.Buckets[5].Episodes != 110*60 {
		t.Errorf("Verlauf %+v %+v", o.Previous, o.Buckets)
	}
	day := (int(at(3, 20).In(loc).Weekday()) + 6) % 7
	if o.Hours[day][20] != 30*60 || o.Hours[day][21] != 10*60 {
		t.Errorf("Stunden %v", o.Hours[day])
	}
	if len(o.MovieRows) != 1 || o.MovieRows[0].Finished != 1 || o.MovieRows[0].Open != 1 || len(o.SeriesRows) != 1 || o.SeriesRows[0].Id != series || len(o.Reasons) != 2 || o.Methods[0].Name != "DirectPlay" {
		t.Errorf("Ranglisten %+v %+v %+v", o.MovieRows, o.SeriesRows, o.Reasons)
	}

	x, err := s.Title(t.Context(), film, store.PlaybackFilter{})
	if err != nil || x == nil || x.Plays != 3 || len(x.Viewers) != 2 || x.Stops[3] != 1 || x.Viewers[0].Progress != 100 || x.Viewers[1].Progress != 35 {
		t.Errorf("Film %+v %v", x, err)
	}
	x, err = s.Title(t.Context(), series, store.PlaybackFilter{})
	if err != nil || x == nil || x.Name != "Serie" || len(x.Episodes) != 2 || x.Episodes[0].Plays != 2 || x.Episodes[0].Finished != 1 || x.Episodes[0].Open != 0 || x.Episodes[1].Open != 1 {
		t.Errorf("Serie %+v %v", x, err)
	}
	if x, err := s.Title(t.Context(), dto.NewID(), store.PlaybackFilter{}); x != nil || err != nil {
		t.Errorf("unbekannt: %+v %v", x, err)
	}
	for _, y := range []struct {
		what, sort, search string
		n                  int
	}{{"movies", "plays", "", 1}, {"series", "name", "ser", 1}, {"users", "seconds", "", 2}, {"music", "last", "", 0}, {"movies", "open", "%", 0}, {"users", "plays", " GELÖSCHT", 2}, {"users", "plays", "film", 0}} {
		f := f
		f.Search = y.search
		if l, err := s.Titles(t.Context(), f, y.what, y.sort); err != nil || len(l) != y.n {
			t.Errorf("%+v: %+v %v", y, l, err)
		}
	}
	for _, days := range []int{100, 900} {
		f := store.PlaybackFilter{From: now.AddDate(0, 0, -days), To: now}
		o, err := s.Overview(t.Context(), f, loc)
		var n int
		for _, b := range o.Buckets {
			n += b.Plays
		}
		if err != nil || n != 6 || o.Unit == "day" {
			t.Errorf("%d Tage: %d in %d Balken je %s, %v", days, n, len(o.Buckets), o.Unit, err)
		}
	}
	add(ben, film, dto.BaseItemKindMovie, "Film", at(30, 10), 5, 0, false, "", "")
	if _, err := s.Store.DB.Exec(t.Context(), `UPDATE "InstantPlaybacks" SET "RunTimeTicks" = 0, "Client" = 'TV' WHERE "Method" = ''`); err != nil {
		t.Fatal(err)
	}
	for _, y := range []struct {
		f store.PlaybackFilter
		n int
	}{{store.PlaybackFilter{}, 7}, {store.PlaybackFilter{Outcome: "finished"}, 2}, {store.PlaybackFilter{Outcome: "open"}, 4}, {store.PlaybackFilter{Outcome: "unknown"}, 1},
		{store.PlaybackFilter{Method: "Transcode"}, 1}, {store.PlaybackFilter{Client: "Web"}, 6}, {store.PlaybackFilter{Client: "Web", Outcome: "open", User: anna}, 1}, {store.PlaybackFilter{Client: "web'"}, 0}} {
		if n, err := s.Store.PlaybackCount(t.Context(), y.f); err != nil || n != y.n {
			t.Errorf("%+v: %d %v", y.f, n, err)
		}
	}
	if l, err := s.Store.PlaybackClients(t.Context()); err != nil || !slices.Equal(l, []string{"TV", "Web"}) {
		t.Error(l, err)
	}
}

func TestImport(t *testing.T) {
	s := fresh(t)
	d, err := sql.Open("sqlite", filepath.Join(s.Config.Data(), "playback_reporting.db"))
	if err != nil {
		t.Fatal(err)
	}
	user, movie := dto.NewID(), dto.NewID()
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := d.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE PlaybackActivity (DateCreated DATETIME NOT NULL, UserId TEXT, ItemId TEXT, ItemType TEXT, ItemName TEXT, PlaybackMethod TEXT, ClientName TEXT, DeviceName TEXT, PlayDuration INT)`)
	row := `INSERT INTO PlaybackActivity VALUES (?, ?, ?, ?, ?, ?, 'Web', 'PC', ?)`
	exec(row, "2025-05-18 19:31:33.6379301", user.String(), dto.NewID().String(), "Episode", "Die Serie - s02e05 - Titel - Teil 2", "Transcode (v:h264 a:direct)", 1200)
	exec(row, "2025-05-19 19:31:33", user.String(), movie.String(), "Movie", "Film", "DirectPlay", 10) // zu kurz
	exec(row, "2025-05-20 19:31:33", user.String(), movie.String(), "Movie", "Film", "DirectPlay", 900)
	exec(row, "kaputt", user.String(), movie.String(), "Movie", "Film", "DirectPlay", 900)
	d.Close()
	log := func(kind string, item dto.ID, at time.Time) {
		t.Helper()
		if err := s.Store.Log(t.Context(), dto.ActivityLogEntry{Name: "x", Type: kind, UserId: user, ItemId: item.String(), Date: dto.At(at)}); err != nil {
			t.Fatal(err)
		}
	}
	// Ein Film der Referenzdatenbank an zwei Abenden, dazwischen ein Wechsel der Qualität
	items, _, err := s.Store.Find(t.Context(), &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindMovie}}, store.Load{})
	if err != nil {
		t.Fatal(err)
	}
	run := 100 * time.Second
	if len(items) > 0 {
		run = time.Duration(dto.V(items[0].RunTimeTicks)) * 100
	} else {
		items = []*store.Item{{ID: dto.NewID()}}
	}
	start := time.Now().Add(-72 * time.Hour)
	log("VideoPlayback", movie, start.Add(-time.Hour)) // ohne Ende
	log("VideoPlayback", items[0].ID, start)
	log("VideoPlaybackStopped", items[0].ID, start.Add(40*time.Second))
	log("VideoPlayback", items[0].ID, start.Add(45*time.Second))
	log("VideoPlaybackStopped", items[0].ID, start.Add(75*time.Second))
	log("VideoPlaybackStopped", items[0].ID, start.Add(76*time.Second))
	if err := s.importOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	l, err := s.Store.Playbacks(t.Context(), store.PlaybackFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("TEST_POSTGRES") == "" && len(l) != 3 {
		t.Fatalf("%d Wiedergaben (Laufzeit %v)", len(l), run)
	}
	if p := l[0]; p.SeriesName != "Die Serie" || p.Name != "Titel - Teil 2" || *p.Season != 2 || *p.Episode != 5 || p.Method != "Transcode" || p.Detail != "v:h264 a:direct" || p.Seconds != 1200 || p.Source != "report" || p.Completed {
		t.Errorf("%+v", p)
	}
	if p := l[len(l)-1]; len(l) == 3 && (p.Source != "log" || p.Name != items[0].Name || p.Seconds != min(70, int64(run/time.Second))) {
		t.Errorf("%+v, Laufzeit %v", p, run)
	}
	n := len(l)
	if err := s.importOnce(t.Context()); err != nil { // nur einmal
		t.Fatal(err)
	}
	if l, _ = s.Store.Playbacks(t.Context(), store.PlaybackFilter{}); len(l) != n {
		t.Error("doppelt übernommen")
	}
	if u, err := s.Store.Untouched(t.Context(), dto.BaseItemKindSeries); err != nil {
		t.Errorf("%v %v", u, err)
	}
}

func TestMeasure(t *testing.T) {
	t.Parallel()
	total, idle := cpuTimes([]byte("cpu  10 1 5 80 4 0 0 0 3 0\ncpu0 1 1 1 1\n"))
	if total != 100 || idle != 84 {
		t.Error(total, idle)
	}
	all, used := memory([]byte("MemTotal:  1000 kB\nMemFree: 1 kB\nMemAvailable:   400 kB\n"))
	if all != 1024000 || used != 614400 {
		t.Error(all, used)
	}
	in, out := traffic([]byte("Inter-|   Receive\n face |bytes\n    lo: 5 0 0 0 0 0 0 0 5 0\n  eth0: 100 0 0 0 0 0 0 0 200 0\nveth1: 7 0 0 0 0 0 0 0 7 0\n"))
	if in != 100 || out != 200 {
		t.Error(in, out)
	}
	a := measure()
	b := a
	b.Date = dto.At(a.Date.Add(time.Second))
	b.total, b.idle, b.out = a.total+100, a.idle+25, a.out+1000
	if b.since(&a); a.MemoryTotal > 0 && (b.Cpu != 75 || b.NetOut != 1000) {
		t.Errorf("%+v", b)
	}
}
