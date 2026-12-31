package livetv

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

type fakeLibrary struct{ read, deleted, refreshed atomic.Int32 }

func (*fakeLibrary) Score(*store.Item) {}
func (*fakeLibrary) Search(context.Context, library.SearchQuery) ([]dto.RemoteSearchResult, error) {
	return nil, nil
}
func (*fakeLibrary) LocalImage(context.Context, *store.Item, dto.ImageType, int) (*store.Image, error) {
	return nil, os.ErrNotExist
}
func (f *fakeLibrary) Delete(_ context.Context, _ library.DeleteOptions, l ...*store.Item) error {
	for _, i := range l {
		f.deleted.Add(1)
		_ = os.Remove(i.Path)
	}
	return nil
}
func (*fakeLibrary) PauseWatch(...string) func()   { return func() {} }
func (*fakeLibrary) ScanTop(context.Context) error { return nil }
func (f *fakeLibrary) ReadNow(p ...string)         { f.read.Add(int32(len(p))) }
func (f *fakeLibrary) QueueRefresh(dto.ID, library.RefreshOptions) {
	f.refreshed.Add(1)
}

// RecordingHelperTests.GetRecordingName_Success
func TestRecordingName(t *testing.T) {
	t.Parallel()
	day := func(y, m, d, h, min int) dto.Time {
		return dto.At(time.Date(y, time.Month(m), d, h, min, 0, 0, time.Local))
	}
	utc := func(y, m, d int) *dto.Time {
		return dto.P(dto.At(time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)))
	}
	big := "The Big Bang Theory"
	for want, x := range map[string]Timer{
		"The Incredibles 2020_04_20_21_06_00":                     {Name: "The Incredibles", StartDate: day(2020, 4, 20, 21, 6), IsMovie: true},
		"The Incredibles (2004)":                                  {Name: "The Incredibles", IsMovie: true, ProductionYear: dto.P(2004)},
		big + " 2020_04_20_21_06_00":                              {Name: big, StartDate: day(2020, 4, 20, 21, 6), IsProgramSeries: true},
		big + " S12E10":                                           {Name: big, IsProgramSeries: true, SeasonNumber: dto.P(12), EpisodeNumber: dto.P(10)},
		big + " S12E10 The VCR Illumination":                      {Name: big, IsProgramSeries: true, SeasonNumber: dto.P(12), EpisodeNumber: dto.P(10), EpisodeTitle: "The VCR Illumination"},
		big + " 2018-12-06":                                       {Name: big, IsProgramSeries: true, OriginalAirDate: dto.P(day(2018, 12, 6, 12, 0))},
		big + " 2018-12-06 - The VCR Illumination":                {Name: big, IsProgramSeries: true, OriginalAirDate: dto.P(day(2018, 12, 6, 12, 0)), EpisodeTitle: "The VCR Illumination"},
		big + " 2018_12_06_12_06_00 - The VCR Illumination":       {Name: big, IsProgramSeries: true, StartDate: day(2018, 12, 6, 12, 6), OriginalAirDate: utc(2018, 12, 6), EpisodeTitle: "The VCR Illumination"},
		"Lorem ipsum dolor sit amet: consect 2018_12_06_12_06_00": {Name: "Lorem ipsum dolor sit amet: consect", IsProgramSeries: true, StartDate: day(2018, 12, 6, 12, 6), OriginalAirDate: utc(2018, 12, 6), EpisodeTitle: strings.Repeat("Lorem ipsum ", 20)},
	} {
		if got := recordingName(&x); got != want {
			t.Errorf("%q, erwartet %q", got, want)
		}
	}
}

func TestRecordingPath(t *testing.T) {
	t.Parallel()
	s := testService(t)
	root := t.TempDir()
	c := config.Clone(s.Config.LiveTv())
	c.RecordingPath, c.EnableRecordingSubfolders = root, true
	if err := s.SaveConfig(c); err != nil {
		t.Fatal(err)
	}
	at := dto.At(time.Date(2020, 4, 20, 21, 6, 0, 0, time.Local))
	for want, x := range map[string]Timer{
		"Series/Serie (2001)/Season 2/Serie. S02E03.ts":      {Name: "Serie.", IsProgramSeries: true, SeasonNumber: dto.P(2), EpisodeNumber: dto.P(3)},
		"Movies/A B (2004)/A B (2004).ts":                    {Name: "A/B", IsMovie: true, ProductionYear: dto.P(2004)},
		"Kids/Kinder/Kinder 2020_04_20_21_06_00.ts":          {Name: "Kinder", Tags: []string{"Kids"}, StartDate: at},
		"Sports/Aufnahme/2020_04_20_21_06_00.ts":             {Name: "..", Tags: []string{"Sports"}, StartDate: at},
		"Other/etc passwd/etc passwd 2020_04_20_21_06_00.ts": {Name: "../../etc/passwd", StartDate: at},
		"Other/Aufnahme/2020_04_20_21_06_00.ts":              {Name: "", StartDate: at},
	} {
		got, _ := s.recordingPath(&x, dto.P(2001))
		if rel, err := filepath.Rel(root, got); err != nil || strings.Join(strings.Fields(rel), " ") != want {
			t.Errorf("%q, erwartet %q", rel, want)
		}
	}
	if n := fileName(strings.Repeat("ä", 300)); len(n) > 200 || !strings.HasPrefix(n, "ää") {
		t.Errorf("zu lang: %d", len(n))
	}
}

// RecordingsMetadataManagerTests.SaveRecordingMetadata_DateAddedIsUtc
func TestRecordingNfo(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 1, 23, 30, 0, 0, time.FixedZone("", 2*3600))
	x := Timer{Name: "Test", Tags: []string{"Kids"}}
	b := string(videoNfo(&x, &store.Item{Name: "Test & mehr", Overview: "<b>Fett</b> &quot;x&quot;", Genres: []string{"Kids"}, CommunityRating: dto.P(7.5)}, now, time.DateOnly))
	for _, want := range []string{"<movie>", "<title>Test &amp; mehr</title>", "<dateadded>2026-07-01 21:30:00</dateadded>", "<plot>Fett 'x'</plot>", "<rating>7.5</rating>",
		"<genre>Kids</genre>\n  <genre>Children</genre>", "<lockdata>true</lockdata>"} {
		if !strings.Contains(b, want) {
			t.Errorf("%s fehlt in\n%s", want, b)
		}
	}
	x = Timer{Name: "Serie", IsProgramSeries: true, EpisodeTitle: "Teil", SeriesProviderIDs: map[string]string{"Tvdb": "5"}}
	b = string(videoNfo(&x, &store.Item{IndexNumber: dto.P(3), ProviderIDs: map[string]string{"Imdb": "tt1"}}, now, time.DateOnly))
	if !strings.Contains(b, "<episodedetails>") || !strings.Contains(b, "<aired>") || !strings.Contains(b, "<imdbid>tt1</imdbid>") || strings.Contains(b, "<id>") || strings.Contains(b, "lockdata") {
		t.Error(b)
	}
	if b = string(seriesNfo(&x)); !strings.Contains(b, "<id>5</id>") {
		t.Error(b)
	}
}

// station ist ein Tuner mit zwei Sendern, der MPEG-TS vortäuscht, solange jemand liest.
type station struct {
	*httptest.Server
	open, opened atomic.Int32
	dead         atomic.Bool
}

func newStation(t *testing.T) *station {
	x := &station{}
	x.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/list":
			fmt.Fprintf(w, "#EXTM3U\n#EXTINF:-1 tvg-chno=\"1\",Eins\n%[1]s/1.ts\n#EXTINF:-1 tvg-chno=\"2\",Zwei\n%[1]s/2.ts\n", x.URL)
			return
		case x.dead.Load():
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		x.open.Add(1)
		x.opened.Add(1)
		defer x.open.Add(-1)
		w.Header().Set("Content-Type", "video/mp2t")
		for r.Context().Err() == nil {
			if _, err := w.Write(bytes.Repeat([]byte{0x47}, 188*20)); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(5 * time.Millisecond)
		}
	}))
	t.Cleanup(x.Server.Close)
	return x
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for range 400 {
		if f() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal(what)
}

func setup(t *testing.T, tuners int) (*Service, *station, []*store.Item) {
	s, x := testService(t), newStation(t)
	s.Library = &fakeLibrary{}
	k := tuner("m3u", x.URL+"/list")
	k.TunerCount, k.AllowStreamSharing = tuners, true
	if _, err := s.SaveTuner(t.Context(), k); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshGuide(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	l, _, err := s.Store.Find(t.Context(), &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindLiveTvChannel}, OrderBy: []store.Order{{By: dto.ItemSortBySortName}}}, store.LoadAll)
	if err != nil || len(l) != 2 {
		t.Fatalf("%d Sender, %v", len(l), err)
	}
	return s, x, l
}

func TestStreams(t *testing.T) {
	t.Parallel()
	s, x, channels := setup(t, 1)
	open := func(n int) (*LiveStream, error) {
		q, err := s.Sources(t.Context(), channels[n])
		if err != nil || len(q) != 1 || !q[0].RequiresOpening {
			t.Fatalf("Quellen: %+v, %v", q, err)
		}
		return s.OpenStream(t.Context(), q[0].OpenToken)
	}
	a, err := open(0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := open(0)
	if err != nil || b != a || x.opened.Load() != 1 {
		t.Fatalf("der zweite Zuschauer teilt den Strom nicht: %v", err)
	}
	if q := a.Source(); !strings.Contains(q.Path, "/LiveTv/LiveStreamFiles/") || q.LiveStreamId != a.ID || q.Bitrate != nil && *q.Bitrate <= 0 {
		t.Errorf("Quelle: %+v", q)
	}
	if _, err := open(1); err == nil {
		t.Error("ein Tuner öffnet zwei Sender zugleich")
	}
	r, err := a.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := io.CopyN(io.Discard, r, 188*100); err != nil {
		t.Errorf("%d Bytes, %v", n, err)
	}
	s.CloseStream(a.ID)
	if s.Stream(a.ID) == nil {
		t.Fatal("der Strom endet, obwohl noch jemand zuschaut")
	}
	s.CloseStream(a.ID) // doppelt abgemeldet: Der andere Zuschauer merkt davon nichts
	if _, err := io.CopyN(io.Discard, r, 188*100); err != nil {
		t.Errorf("der Strom endet, obwohl noch jemand liest: %v", err)
	}
	old := a.ID
	if a, err = open(1); err != nil {
		t.Fatalf("der Tuner bleibt belegt: %v", err)
	}
	if _, err := io.Copy(io.Discard, r); err != nil || s.Stream(old) != nil {
		t.Errorf("Leser nach dem Ende: %v", err)
	}
	r.Close()
	eventually(t, "Tuner nicht frei", func() bool { return x.open.Load() == 1 })
	if l, _ := filepath.Glob(filepath.Join(s.Config.Transcodes(), "*.ts")); len(l) != 1 {
		t.Errorf("Datei bleibt liegen: %v", l)
	}
	// Wer verschwindet, ohne sich abzumelden, gibt den Tuner trotzdem frei.
	s.closeIdle(time.Now().Add(sharedIdle / 2))
	if s.Stream(a.ID) == nil {
		t.Error("zu früh freigegeben")
	}
	s.closeIdle(time.Now().Add(2 * sharedIdle))
	if s.Stream(a.ID) != nil {
		t.Error("nicht freigegeben")
	}
	x.dead.Store(true)
	if _, err := open(0); err == nil || strings.Contains(err.Error(), "/1.ts") {
		t.Errorf("Fehler: %v", err)
	}
	if _, err := s.OpenStream(t.Context(), "unsinn_1"); err == nil {
		t.Error("ungültiges Token angenommen")
	}
}

// Eine Sitzung hält ihren Sender in der Pause, aber nicht unbegrenzt ohne Leser.
func TestPausedStream(t *testing.T) {
	t.Parallel()
	s, _, channels := setup(t, 1)
	t.Cleanup(s.Close)
	s.InUse = func(string) bool { return true }
	open := func(n int) (*LiveStream, error) {
		q, err := s.Sources(t.Context(), channels[n])
		if err != nil {
			t.Fatal(err)
		}
		return s.OpenStream(t.Context(), q[0].OpenToken)
	}
	a, err := open(0)
	if err != nil {
		t.Fatal(err)
	}
	r, err := a.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s.closeIdle(time.Now().Add(24 * time.Hour))
	if !s.StreamOpen(a.ID) {
		t.Fatal("trotz Leser freigegeben")
	}
	r.Close()
	s.closeIdle(time.Now().Add(pausedTime - time.Minute))
	if !s.StreamOpen(a.ID) {
		t.Fatal("in der Pause freigegeben")
	}
	ago := time.Now().Add(-pausedTime / 2)
	quiet := func(at time.Time) {
		a.shared.mu.Lock()
		a.shared.last = at
		a.shared.mu.Unlock()
		a.used.Store(at.UnixNano())
	}
	if quiet(ago); s.evict(a.tuner) {
		t.Error("der Angehaltene verliert seinen Sender an einen anderen")
	}
	quiet(ago.Add(-pausedTime))
	b, err := open(1)
	if err != nil || s.StreamOpen(a.ID) {
		t.Fatalf("der vergessene Sender belegt den Tuner: %v", err)
	}
	s.closeIdle(time.Now().Add(pausedTime + time.Minute))
	if s.StreamOpen(b.ID) {
		t.Error("ohne Leser nicht freigegeben")
	}
}

// broken stürzt beim Lesen ab, nachdem einmal etwas kam.
type broken struct {
	io.ReadCloser
	n int
}

func (b *broken) Read(p []byte) (int, error) {
	if b.n++; b.n > 1 {
		panic("Lesen abgestürzt")
	}
	return b.ReadCloser.Read(p)
}

type breaking struct{ on atomic.Bool }

func (b *breaking) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && b.on.Load() {
		res.Body = &broken{ReadCloser: res.Body}
	}
	return res, err
}

// Stürzt das Abrufen eines Senders ab, endet nur dieser Strom: Leser und Tuner werden frei, danach läuft er wieder.
func TestStreamPanic(t *testing.T) {
	t.Parallel()
	s, x, channels := setup(t, 1)
	t.Cleanup(s.Close)
	b := &breaking{}
	s.client = &http.Client{Transport: b}
	open := func() *LiveStream {
		q, err := s.Sources(t.Context(), channels[0])
		if err != nil {
			t.Fatal(err)
		}
		l, err := s.OpenStream(t.Context(), q[0].OpenToken)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	b.on.Store(true)
	l := open()
	<-l.shared.done
	if r, err := l.Open(t.Context()); err == nil {
		_, _ = io.Copy(io.Discard, r)
		r.Close()
	}
	s.CloseStream(l.ID)
	eventually(t, "Abruf bleibt offen", func() bool { return x.open.Load() == 0 })
	if l, _ := filepath.Glob(filepath.Join(s.Config.Transcodes(), "*.ts")); len(l) != 0 {
		t.Errorf("Datei bleibt liegen: %v", l)
	}
	b.on.Store(false)
	r, err := open().Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := io.CopyN(io.Discard, r, 188*100); err != nil {
		t.Error(err)
	}
}

func addProgram(t *testing.T, s *Service, c *store.Item, id, name string, start, length time.Duration, edit func(i *store.Item)) *store.Item {
	t.Helper()
	at := time.Now().Add(start)
	i := &store.Item{ID: s.ProgramID(id), Kind: dto.BaseItemKindLiveTvProgram, ExternalID: id, Name: name, ExternalSeriesID: md5(name), ParentID: c.ID, ChannelID: c.ID, IsSeries: true, IsVirtualItem: true,
		StartDate: dto.At(at), EndDate: dto.At(at.Add(length)), DateCreated: dto.Now(), Tags: []string{"Series"}, ShowID: md5("-" + id)}
	if edit != nil {
		edit(i)
	}
	if err := s.Store.Save(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	return i
}

func TestSeriesTimer(t *testing.T) {
	t.Parallel()
	s, _, c := setup(t, 0)
	episode := func(season, n int) func(*store.Item) {
		return func(i *store.Item) {
			i.ParentIndexNumber, i.IndexNumber, i.ShowID = &season, &n, md5(fmt.Sprint("-", n))
		}
	}
	h := time.Hour
	first := addProgram(t, s, c[0], "a1", "Serie", h, h, episode(1, 1))
	addProgram(t, s, c[0], "a2", "Serie", 5*h, h, episode(1, 1)) // dieselbe Folge noch einmal
	addProgram(t, s, c[0], "a3", "Serie", 9*h, h, episode(2, 1)) // gleiche Nummer, andere Staffel
	addProgram(t, s, c[0], "a4", "Serie", 12*h, h, func(i *store.Item) { episode(1, 3)(i); i.IsRepeat = true })
	addProgram(t, s, c[1], "b1", "Serie", 2*h, h, episode(1, 4)) // anderer Sender
	addProgram(t, s, c[0], "a5", "Anderes", 3*h, h, nil)
	d := s.NewSeriesTimer(first)
	d.ChannelID = c[0].ExternalID
	id, err := s.CreateSeriesTimer(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}
	state := func() string {
		l := s.allTimers()
		slices.SortFunc(l, func(a, b Timer) int { return strings.Compare(a.ProgramID, b.ProgramID) })
		var r []string
		for _, x := range l {
			r = append(r, x.ProgramID+"="+string(x.Status))
		}
		return strings.Join(r, " ")
	}
	if got := state(); got != "a1=New a2=Cancelled a3=New a4=Cancelled" {
		t.Fatal(got)
	}
	if x, _, series := s.Planned()("a1", first.ExternalSeriesID); x == "" || series != TimerID(id) {
		t.Errorf("Sendung nennt ihre Aufnahme nicht: %q, %q", x, series)
	}
	if x, _, series := s.Planned()("b1", first.ExternalSeriesID); x != "" || series != TimerID(id) {
		t.Errorf("Sendung nennt ihre Serienaufnahme nicht: %q, %q", x, series)
	}
	// Eine von Hand abgesagte Folge bleibt abgesagt, auch wenn das Programm neu eingelesen wird.
	x := s.allTimers()
	if err := s.CancelTimer(x[timerIndexOf(x, "a3")].ID); err != nil {
		t.Fatal(err)
	}
	st, _ := s.SeriesTimer(TimerID(id))
	st.RecordAnyChannel, st.RecordNewOnly, st.PrePaddingSeconds = true, false, 60
	if err := s.UpdateSeriesTimer(t.Context(), st.ID, st); err != nil {
		t.Fatal(err)
	}
	if err := s.refreshTimers(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != "a1=New a2=Cancelled a3=Cancelled a4=New b1=New" {
		t.Fatal(got)
	}
	if x := s.allTimers(); x[0].PrePaddingSeconds != 60 {
		t.Error("Vorlauf nicht übernommen")
	}
	// Eine Sendung fällt weg, eine Einzelaufnahme verschiebt sich und behält ihre Aufnahme.
	one := addProgram(t, s, c[1], "c1", "Film", 4*h, h, func(i *store.Item) { i.IsSeries, i.ExternalSeriesID = false, "" })
	if _, err := s.CreateTimer(t.Context(), Timer{ProgramID: "c1", ChannelID: c[1].ExternalID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateTimer(t.Context(), Timer{ProgramID: "c1", ChannelID: c[1].ExternalID}); err == nil {
		t.Error("dieselbe Sendung zweimal geplant")
	}
	if _, err := s.Store.Delete(t.Context(), one.ID, s.ProgramID("b1")); err != nil {
		t.Fatal(err)
	}
	addProgram(t, s, c[1], "c2", "Film", 4*h+10*time.Minute, h, func(i *store.Item) { i.IsSeries, i.ExternalSeriesID = false, "" })
	if err := s.refreshTimers(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != "a1=New a2=Cancelled a3=Cancelled a4=New c2=New" {
		t.Fatal(got)
	}
	// Die Datei lässt sich vom Original lesen: Enums als Text, keine Nullwerte, Listen nie null.
	b, err := os.ReadFile(filepath.Join(s.Config.Data(), "livetv", "timers.json"))
	var raw []map[string]any
	if err != nil || json.Unmarshal(b, &raw) != nil || raw[0]["Status"] != "New" || raw[0]["Genres"] == nil || raw[0]["KeepUntil"] != "UntilDeleted" || bytes.Contains(b, []byte("null")) {
		t.Errorf("%s, %v", b, err)
	}
	if err := s.CancelSeriesTimer(id); err != nil || len(s.SeriesTimers()) != 0 {
		t.Error(err)
	}
	if got := state(); got != "c2=New" {
		t.Error(got)
	}
}

func timerIndexOf(l []Timer, program string) int { return programIndex(l, program) }

func TestRecording(t *testing.T) {
	t.Parallel()
	s, x, c := setup(t, 1)
	var created atomic.Int32
	s.Bus = &event.Bus{}
	event.On(s.Bus, func(e event.LiveTV) {
		if e.Kind == "TimerCreated" {
			created.Add(1)
		}
	})
	s.Start()
	lib := s.Library.(*fakeLibrary)
	addProgram(t, s, c[0], "p1", "Kurz", -time.Minute, time.Minute+2*time.Second, nil)
	addProgram(t, s, c[0], "p2", "Lang", -time.Minute, time.Hour, nil)
	id, err := s.CreateTimer(t.Context(), Timer{ProgramID: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "Aufnahme beginnt nicht", func() bool { p, ok := s.ActiveRecording(id); return ok && s.Recording(p) != nil })
	long, err := s.CreateTimer(t.Context(), Timer{ProgramID: "p2"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "zweite Aufnahme beginnt nicht", func() bool { _, ok := s.ActiveRecording(long); return ok })
	if n := x.opened.Load(); n != 1 {
		t.Errorf("zwei Aufnahmen desselben Senders öffnen ihn %d-mal", n)
	}
	eventually(t, "Aufnahme endet nicht", func() bool { r, _ := s.Timer(id); return r.Status == dto.RecordingStatusCompleted })
	done, _ := s.Timer(id)
	if st, err := os.Stat(done.RecordingPath); err != nil || st.Size() == 0 || !strings.HasPrefix(done.RecordingPath, filepath.Join(s.Config.Data(), "livetv", "recordings", "Kurz")) {
		t.Errorf("Datei: %s, %v", done.RecordingPath, err)
	}
	if err := s.CancelTimer(long); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Absage beendet die Aufnahme nicht", func() bool {
		r, ok := s.Timer(long)
		return ok && r.Status == dto.RecordingStatusCompleted && x.open.Load() == 0
	})
	if len(s.Timers()) != 0 || lib.read.Load() == 0 {
		t.Error("fertige Aufnahmen stehen noch im Plan oder fehlen in der Bibliothek")
	}
	if l := s.Config.LiveTv().MediaLocationsCreated; len(l) != 1 {
		t.Errorf("Bibliothek für Aufnahmen: %v", l)
	}
	// Endet der Server, bleibt die Aufnahme stehen und geht nach dem Neustart in einer zweiten Datei weiter.
	if long, err = s.CreateTimer(t.Context(), Timer{ProgramID: "p2"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "erneute Aufnahme beginnt nicht", func() bool { // eine noch leere Datei verschwände mit dem Server, und es gäbe keine zweite
		p, _ := s.ActiveRecording(long)
		st, err := os.Stat(p)
		return err == nil && st.Size() > 0
	})
	if n := created.Load(); n != 3 {
		t.Errorf("%d von 3 angelegten Aufnahmen gemeldet", n)
	}
	s.Close()
	if r, ok := s.Timer(long); !ok || r.Status != dto.RecordingStatusInProgress {
		t.Errorf("nach dem Ende: %+v", r)
	}
	n := New(s.Deps)
	defer n.Close()
	n.Start()
	eventually(t, "geht nach dem Neustart nicht weiter", func() bool { p, ok := n.ActiveRecording(long); return ok && strings.HasSuffix(p, " - 2.ts") })
}

func TestRecordingStill(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t, 1)
	i := &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindMovie, Name: "Ohne Bild", Path: "/aufnahmen/ohne.ts", DateCreated: dto.Now(), DateModified: dto.Now()}
	if err := s.Store.Save(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	n := &s.Library.(*fakeLibrary).refreshed
	if s.still("/aufnahmen/fehlt.ts"); n.Load() != 0 {
		t.Error("fremde Datei aufgefrischt")
	}
	if s.still(i.Path); n.Load() != 1 {
		t.Error("Standbild nicht geholt")
	}
	i.Images = []store.Image{{Type: dto.ImageTypePrimary, Path: "/bild.jpg", DateModified: dto.Now()}}
	if err := s.Store.Save(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	if s.still(i.Path); n.Load() != 1 {
		t.Error("vorhandenes Bild übergangen")
	}
}

// Von einer Serie bleiben nur die neuesten Folgen; die laufende zählt mit, anderes rührt niemand an.
func TestRecordingKeepUpTo(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t, 1)
	series := filepath.Join(t.TempDir(), "Serie")
	if err := os.Mkdir(series, 0o755); err != nil {
		t.Fatal(err)
	}
	folder := &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindSeries, Name: "Serie", Path: series, IsFolder: true, DateCreated: dto.Now(), DateModified: dto.Now()}
	if err := s.Store.Save(t.Context(), folder); err != nil {
		t.Fatal(err)
	}
	var timers []Timer
	file := func(name, rule string, status dto.RecordingStatus, age time.Duration, known bool) {
		p, at := filepath.Join(series, name), dto.At(time.Now().Add(-age))
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if rule != "" {
			timers = append(timers, Timer{ID: name, SeriesTimerID: rule, Status: status, StartDate: at, EndDate: at, RecordingPath: p})
		}
		if known {
			i := &store.Item{ID: dto.NewID(), ParentID: folder.ID, Kind: dto.BaseItemKindEpisode, Name: name, Path: p, DateCreated: at, DateModified: at}
			if err := s.Store.Save(t.Context(), i); err != nil {
				t.Fatal(err)
			}
		}
	}
	file("neu", "r", dto.RecordingStatusInProgress, 0, true)
	file("a", "r", dto.RecordingStatusCompleted, time.Hour, true)
	file("b", "r", dto.RecordingStatusCompleted, 2*time.Hour, true)
	file("c", "r", dto.RecordingStatusCompleted, 3*time.Hour, true)
	file("d", "r", dto.RecordingStatusCompleted, 4*time.Hour, false) // die Bibliothek kennt sie noch nicht
	file("alt", "", "", 20*time.Hour, true)                          // nur in der Bibliothek
	file("fremd", "andere", dto.RecordingStatusCompleted, 9*time.Hour, false)
	if err := s.changeTimers(func([]Timer) ([]Timer, bool) { return timers, true }); err != nil {
		t.Fatal(err)
	}
	rule := SeriesTimer{ID: "r", Name: "Serie"}
	left := func(keep int) string {
		rule.KeepUpTo = keep
		if err := s.changeSeries(func([]SeriesTimer) ([]SeriesTimer, bool) { return []SeriesTimer{rule}, true }); err != nil {
			t.Fatal(err)
		}
		s.keepUpTo(t.Context(), &timers[0], timers[0].RecordingPath, series)
		l, err := os.ReadDir(series)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range l {
			names = append(names, e.Name())
		}
		return strings.Join(names, " ")
	}
	for _, x := range []struct {
		keep int
		want string
	}{{0, "a alt b c d fremd neu"}, {9, "a alt b c d fremd neu"}, {3, "a b fremd neu"}, {1, "fremd neu"}} {
		if got := left(x.keep); got != x.want {
			t.Errorf("behalten %d: %s, erwartet %s", x.keep, got, x.want)
		}
	}
}

// Der Titel im Dateinamen stammt aus dem Netz und darf nie als eigenes Argument oder Befehl ankommen.
func TestRecordingPostProcess(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t, 1)
	dir := t.TempDir()
	script, out, path := filepath.Join(dir, "nach.sh"), filepath.Join(dir, "aus"), filepath.Join(dir, `Film "$(touch x)" ; -rf.ts`)
	if err := os.WriteFile(script, []byte(`printf '%s|' "$@" > "$(dirname "$0")/aus"`), 0o644); err != nil {
		t.Fatal(err)
	}
	o := *s.Config.LiveTv()
	o.RecordingPostProcessor, o.RecordingPostProcessorArguments = "/bin/sh", `"`+script+`" fest "{path}"`
	if err := s.SaveConfig(&o); err != nil {
		t.Fatal(err)
	}
	s.postProcess(path, time.Minute)
	b, err := os.ReadFile(out)
	if want := "fest|" + path + "|"; err != nil || string(b) != want {
		t.Errorf("Argumente %q, erwartet %q (%v)", b, want, err)
	}
	if s.Library.(*fakeLibrary).read.Load() != 1 {
		t.Error("die Datei wird danach nicht neu gelesen")
	}

	// Ein hängendes Programm endet mit allem, was es gestartet hat.
	if err := os.WriteFile(script, []byte(`sleep 60 & echo $! > "$(dirname "$0")/aus"; wait`), 0o644); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	s.postProcess(path, time.Second)
	if d := time.Since(begin); d < time.Second || d > 20*time.Second {
		t.Errorf("beendet nach %v", d)
	}
	if b, err = os.ReadFile(out); err != nil {
		t.Fatal(err)
	}
	eventually(t, "der Kindprozess läuft weiter", func() bool {
		st, err := os.ReadFile("/proc/" + strings.TrimSpace(string(b)) + "/stat")
		return err != nil || strings.Contains(string(st), ") Z ")
	})
	if s.Library.(*fakeLibrary).read.Load() != 1 {
		t.Error("nach dem Abbruch gilt die Datei als bearbeitet")
	}
}

type panicky struct{ fakeLibrary }

func (*panicky) PauseWatch(...string) func() { panic("oh") }

// Stürzt eine Aufnahme ab, folgt wie nach einem Fehler ein neuer Versuch, und der Tuner wird frei.
func TestRecordingPanic(t *testing.T) {
	t.Parallel()
	s, x, c := setup(t, 1)
	t.Cleanup(s.Close)
	s.Library = &panicky{}
	s.Start()
	addProgram(t, s, c[0], "p", "Kaputt", -time.Minute, time.Hour, nil)
	id, err := s.CreateTimer(t.Context(), Timer{ProgramID: "p"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "kein neuer Versuch", func() bool { r, _ := s.Timer(id); return r.RetryCount == 1 && r.Status == dto.RecordingStatusNew })
	eventually(t, "der Tuner bleibt belegt", func() bool { return x.opened.Load() > 0 && x.open.Load() == 0 })
}

func TestRecordingRetry(t *testing.T) {
	t.Parallel()
	s, x, c := setup(t, 1)
	s.Start()
	x.dead.Store(true)
	addProgram(t, s, c[0], "p", "Gestört", -time.Minute, time.Hour, nil)
	id, err := s.CreateTimer(t.Context(), Timer{ProgramID: "p"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "kein neuer Versuch", func() bool { r, _ := s.Timer(id); return r.RetryCount == 1 && r.Status == dto.RecordingStatusNew })
	if r, _ := s.Timer(id); time.Until(r.StartDate.Time) < 50*time.Second {
		t.Errorf("neuer Versuch schon um %v", r.StartDate)
	}
}
