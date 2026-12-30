package online

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// fakeAPI beantwortet Anfragen aller Anbieter. Adresse: /<anbieter>/…; Werte sind Dateien in testdata oder JSON.
type fakeAPI struct {
	*httptest.Server
	mu    sync.Mutex
	calls []string
}

func newFake(t *testing.T, routes map[string]string) (*fakeAPI, *Set) {
	t.Helper()
	f := &fakeAPI{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls = append(f.calls, r.URL.String()+" "+string(body))
		f.mu.Unlock()
		best := ""
		for k := range routes {
			// Schlüssel ist der Pfad, wahlweise mit einem Stück aus Abfrage oder Inhalt: „/tmdb/find|tt0137523“
			p, part, _ := strings.Cut(k, "|")
			if r.URL.Path == p && strings.Contains(r.URL.RawQuery+string(body), part) && len(k) > len(best) {
				best = k
			}
		}
		v := routes[best]
		if best == "" {
			http.NotFound(w, r)
			return
		}
		if !strings.HasPrefix(v, "{") && !strings.HasPrefix(v, "[") {
			b, err := os.ReadFile(filepath.Join("testdata", v))
			if err != nil {
				t.Error(err)
			}
			v = string(b)
		}
		_, _ = io.WriteString(w, v)
	}))
	t.Cleanup(f.Close)
	base := map[string]string{}
	for _, n := range []string{"tmdb", "omdb", "tvdb", "tvmaze", "anilist", "fanart", "musicbrainz", "audiodb", "studios"} {
		base[n] = f.URL + "/" + n
	}
	return f, New(Config{base: base, backoff: time.Millisecond, OMDb: OMDbConfig{CastAndCrew: true}})
}

func (s *Set) provider(name string) metadata.Provider {
	for _, p := range s.Metadata {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

func (s *Set) images(name string) metadata.ImageProvider {
	for _, p := range s.Images {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

func lookup(k store.Kind) metadata.Lookup {
	return metadata.Lookup{Kind: k, Language: "de", Country: "DE", IsAutomated: true}
}

func fetch(t *testing.T, p metadata.Provider, l metadata.Lookup) *metadata.Result {
	t.Helper()
	r, err := p.Metadata(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	if r == nil {
		t.Fatal("kein Treffer")
	}
	return r
}

func eq[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %v, erwartet %v", what, got, want)
	}
}

func contains(t *testing.T, what, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("%s: %q enthält nicht %q", what, got, want)
	}
}

func roles(p []store.Person) string {
	var out []string
	for _, x := range p {
		out = append(out, string(x.Type)+":"+x.Name+"="+x.Role)
	}
	return strings.Join(out, "|")
}

// --- Zugang ---

func testSource(t *testing.T, dir string, h http.HandlerFunc) (*source, string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &source{name: "test", client: srv.Client(), userAgent: "x", cache: newCache(dir), log: slog.New(slog.DiscardHandler),
		retries: defaultRetries, minDelay: time.Millisecond, maxDelay: 50 * time.Millisecond, secrets: []string{"geheim+1"}}, srv.URL
}

func TestRetry(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	s, u := testSource(t, "", func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1:
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			_, _ = io.WriteString(w, "<html>Wartung</html>")
		default:
			_, _ = io.WriteString(w, `{"a":1}`)
		}
	})
	var v struct{ A int }
	ok, err := s.get(t.Context(), request{url: u, ttl: time.Minute}, &v)
	if !ok || err != nil || v.A != 1 || n.Load() != 3 {
		t.Fatal(ok, err, v, n.Load())
	}
}

// Ein Anbieter, der nie antwortet, hält nicht länger auf als erlaubt.
func TestPatience(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	s, u := testSource(t, "", func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, `{"a":1}`)
	})
	s.patience, s.retries = 100*time.Millisecond, 1
	var v struct{ A int }
	start := time.Now()
	if ok, err := s.get(t.Context(), request{url: u}, &v); !ok || err != nil || v.A != 1 || n.Load() != 2 {
		t.Fatal(ok, err, v, n.Load())
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatal(d)
	}
}

func TestLenientFields(t *testing.T) {
	t.Parallel()
	s, u := testSource(t, "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/liste" {
			_, _ = io.WriteString(w, `[1]`)
			return
		}
		_, _ = io.WriteString(w, `{"a":{"b":"x"},"c":"da"}`)
	})
	var v struct {
		A struct{ B int }
		C string
	}
	if ok, err := s.get(t.Context(), request{url: u}, &v); !ok || err != nil || v.C != "da" {
		t.Error(ok, err, v)
	}
	if ok, err := s.get(t.Context(), request{url: u + "/liste"}, &v); ok || err == nil {
		t.Error("ganz andere Antwort angenommen")
	}
}

func TestErrorsHideKeys(t *testing.T) {
	t.Parallel()
	s, u := testSource(t, "", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	_, err := s.get(t.Context(), request{url: u + "/geheim+1/x?api_key=geheim%2B1"}, &struct{}{})
	var se *StatusError
	if !errors.As(err, &se) || se.Status != http.StatusBadGateway || strings.Contains(err.Error(), "geheim") {
		t.Fatal(err)
	}
	s.client = &http.Client{Timeout: time.Second}
	_, err = s.get(t.Context(), request{url: "http://127.0.0.1:1/geheim+1?api_key=geheim%2B1"}, &struct{}{})
	if err == nil || strings.Contains(err.Error(), "geheim") {
		t.Fatal(err)
	}
	if k := s.redact("http://x/?api_key=geheim%2B1"); strings.Contains(k, "geheim") {
		t.Fatal(k)
	}
}

// Fälle aus MusicBrainzQueryExtensionsTests
func TestDelay(t *testing.T) {
	t.Parallel()
	s := &source{minDelay: time.Second, maxDelay: 15 * time.Second}
	now := time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		header, value string
		try           int
		want          time.Duration
	}{
		{"", "", 0, time.Second},
		{"", "", 1, 2 * time.Second},
		{"", "", 2, 4 * time.Second},
		{"Retry-After", "5", 0, 5 * time.Second},
		{"Retry-After", "0", 0, time.Second},
		{"Retry-After", "120", 0, 15 * time.Second},
		{"Retry-After", now.Add(7 * time.Second).UTC().Format(http.TimeFormat), 0, 7 * time.Second},
		{"X-RateLimit-Reset", "1800000003", 0, 3 * time.Second},
		{"X-RateLimit-Reset", "1700000000", 0, time.Second},
	} {
		h := http.Header{}
		h.Set(c.header, c.value)
		eq(t, c.header+" "+c.value, s.delay(h, c.try, now), c.want)
	}
}

func TestCache(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	h := func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if strings.HasSuffix(r.URL.Path, "/fehlt") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		time.Sleep(20 * time.Millisecond)
		_, _ = io.WriteString(w, `{"a":1}`)
	}
	dir := t.TempDir()
	s, u := testSource(t, dir, h)
	get := func(s *source, path string) bool {
		var v struct{ A int }
		ok, err := s.get(t.Context(), request{url: u + path + "?api_key=geheim%2B1", ttl: time.Hour}, &v)
		if err != nil {
			t.Error(err)
		}
		return ok
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { get(s, "/da") })
	}
	wg.Wait()
	eq(t, "gleiche Anfragen", n.Load(), 1)

	// Nach einem Neustart kommt die Antwort aus der Datei, auch die leere.
	eq(t, "fehlt", get(s, "/fehlt"), false)
	eq(t, "Anfragen", n.Load(), 2)
	again := newCache(dir)
	s2 := &source{name: s.name, client: s.client, cache: again, log: s.log, secrets: s.secrets}
	eq(t, "da", get(s2, "/da"), true)
	eq(t, "fehlt", get(s2, "/fehlt"), false)
	eq(t, "Anfragen", n.Load(), 2)

	files, _ := filepath.Glob(filepath.Join(dir, "test", "*.json"))
	eq(t, "Dateien", len(files), 2)

	// Abgelaufen
	s2.cache.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	eq(t, "da", get(s2, "/da"), true)
	eq(t, "Anfragen", n.Load(), 3)
}

func TestCanceledWaiterDoesNotStopOthers(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	s, u := testSource(t, "", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, `{"a":1}`)
	})
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan error, 1)
	go func() {
		_, err := s.get(ctx, request{url: u}, &struct{}{})
		first <- err
	}()
	<-started
	second := make(chan error, 1)
	go func() {
		_, err := s.get(t.Context(), request{url: u}, &struct{}{})
		second <- err
	}()
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	close(release)
	if err := <-second; err != nil {
		t.Fatal(err)
	}
}

func TestLimiter(t *testing.T) {
	t.Parallel()
	l := limiter{every: 20 * time.Millisecond, burst: 2}
	start := time.Now()
	for range 4 {
		if err := l.wait(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 35*time.Millisecond {
		t.Fatal(d)
	}
}

func TestIDs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		key, in, want string
	}{
		{idTmdb, "11", "11"}, {idTmdb, "nm0000123", ""}, {idTmdb, "11.0", ""}, {idTmdb, "-11", ""}, {idTmdb, "0", ""}, {idTmdb, "", ""},
		{idImdb, "tt0137523", "tt0137523"}, {idImdb, "0137523", "tt0137523"}, {idImdb, "abc", ""},
		{idMBArtist, "f27ec8db-af05-4f36-916e-3d57f91ecf5e", "f27ec8db-af05-4f36-916e-3d57f91ecf5e"}, {idMBArtist, "x/../y", ""},
	} {
		eq(t, c.key+" "+c.in, idOf(map[string]string{strings.ToLower(c.key): c.in}, c.key), c.want)
	}
	l := lookup(dto.BaseItemKindMovie)
	l.Path = "/filme/Matrix (1999) [tmdbid-603]/Matrix {imdb-tt0133093}.mkv"
	eq(t, "Pfad", lookupID(l, idTmdb), "603")
	eq(t, "Pfad", lookupID(l, idImdb), "tt0133093")
	eq(t, "Pfad", lookupID(l, idTvdb), "")
}

// --- TMDb ---

func TestTMDbLanguage(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"de": "de", "En": "En", "de-de": "de-DE", "en-US": "en-US", "de-CH": "de", "": ""} {
		eq(t, in, tmdbLanguage(in, ""), want)
	}
	eq(t, "es-419", tmdbLanguage("es-419", "AR"), "es-AR")
	for _, c := range [][4]string{
		{"pt", "BR", "pt-BR", "pt-BR"}, {"pt", "PT", "pt-BR", "pt-PT"}, {"en", "GB", "en-US", "en-GB"}, {"en", "US", "en-US", "en-US"},
		{"en", "", "en-US", "en-US"}, {"en", "US", "en", "en"}, {"pt", "PT", "pt", "pt"}, {"en", "US", "pt-BR", "en"},
		{"de", "DE", "en-US", "de"}, {"xx", "US", "en-US", ""}, {"", "US", "en-US", ""}, {"", "", "en-US", ""},
	} {
		eq(t, c[0]+c[1]+c[2], tmdbImageLanguage(c[0], c[1], c[2]), c[3])
	}
}

func TestCleanName(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"The Amityville Horror": "The Amityville Horror", "WALL-E": "WALL E", "WALL·E": "WALL·E",
		"50-50": "50 50", "A Christmas No. 1": "A Christmas No 1", "8½": "8½", "  Léon: The Professional  ": "Léon The Professional"} {
		eq(t, in, cleanName(in), want)
	}
	for in, want := range map[string]string{"WALL-E": "wall e", "WALL·E": "wall e", "8½": "8½", "Ocean's Eleven": "ocean s eleven", "   ": ""} {
		eq(t, in, normalizeTitle(in), want)
	}
	for in, want := range map[string]bool{"": true, "original": true, "Original": true, "w500": false, "original2": false} {
		eq(t, in, originalSize(in), want)
	}
}

// Fälle aus TmdbUtilsCastTests
func TestTMDbCast(t *testing.T) {
	t.Parallel()
	parse := func(s string) (c []tmdbCast) {
		if err := json.Unmarshal([]byte(s), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	p := &tmdb{cfg: TMDbConfig{MaxCast: 2}}
	kind := dto.PersonKindActor
	eq(t, "mehrere Rollen", roles(p.cast(nil, parse(`[{"id":1,"name":"Megumi Toyoguchi","roles":[{"character":"Tabby (voice)","episode_count":3},{"character":"Mimiru (voice)","episode_count":12}]}]`), kind)),
		"Actor:Megumi Toyoguchi=Mimiru (voice)|Actor:Megumi Toyoguchi=Tabby (voice)")
	eq(t, "ohne Rolle", roles(p.cast(nil, parse(`[{"id":2,"name":"Uncredited Actor"}]`), kind)), "Actor:Uncredited Actor=")
	eq(t, "Höchstzahl", roles(p.cast(nil, parse(`[{"id":1,"name":"C","order":2},{"id":2,"name":"B","order":1},{"id":3,"name":"A","order":0}]`), kind)), "Actor:A=|Actor:B=")
	eq(t, "leerer Name", roles(p.cast(nil, parse(`[{"name":"Kevin Conroy","id":1,"character":" Batman (voice) "},{"name":"  ","id":2,"order":1}]`), kind)), "Actor:Kevin Conroy=Batman (voice)")
	p.cfg.HideMissingCast = true
	eq(t, "ohne Bild", roles(p.cast(nil, parse(`[{"id":1,"name":"Has Profile","profile_path":"/p.jpg"},{"id":2,"name":"No Profile"}]`), kind)), "Actor:Has Profile=")
}

func TestTMDbMovie(t *testing.T) {
	t.Parallel()
	_, set := newFake(t, map[string]string{"/tmdb/movie/603": "tmdb_movie.json", "/tmdb/find/tt0133093": `{"movie_results":[{"id":603}]}`})
	l := lookup(dto.BaseItemKindMovie)
	l.ProviderIDs = map[string]string{"Imdb": "tt0133093"}
	r := fetch(t, set.provider(tmdbName), l)
	it := r.Item
	eq(t, "Titel", it.Name, "Matrix")
	eq(t, "Originaltitel", it.OriginalTitle, "The Matrix")
	contains(t, "Handlung", it.Overview, "Hacker")
	eq(t, "Tagline", it.Tagline, "Glaube das Unglaubliche.")
	eq(t, "Freigabe", it.OfficialRating, "FSK-16")
	eq(t, "Jahr", dto.V(it.ProductionYear), 1999)
	eq(t, "Sprache", r.Language, "de")
	eq(t, "Sammlung", it.Provider(idTmdbCollection)+it.Data.TmdbCollectionName, "2344Matrix Filmreihe")
	eq(t, "IDs", it.Provider(idTmdb)+it.Provider(idImdb), "603tt0133093")
	contains(t, "Personen", roles(r.People), "Actor:Keanu Reeves=")
	contains(t, "Personen", roles(r.People), "Director:Lana Wachowski=Director")
	if len(it.Genres) == 0 || len(it.Tags) == 0 || len(it.Studios) == 0 || len(it.Data.RemoteTrailers) == 0 {
		t.Errorf("unvollständig: %+v", it)
	}
}

func TestTMDbFallbacks(t *testing.T) {
	t.Parallel()
	_, set := newFake(t, map[string]string{
		"/tmdb/movie/1": `{"id":1,"title":"千と千尋の神隠し","original_title":"千と千尋の神隠し","original_language":"ja","overview":"","tagline":"",
			"translations":{"translations":[{"iso_639_1":"en","iso_3166_1":"US","data":{"title":"Spirited Away","overview":"A girl.\n\nA bath house.","tagline":"Lost."}}]},
			"releases":{"countries":[{"iso_3166_1":"DE","certification":""},{"iso_3166_1":"US","certification":"PG"}]}}`,
		"/tmdb/movie/2": `{"id":2,"title":"Intouchables","original_title":"Intouchables","original_language":"fr","overview":"",
			"translations":{"translations":[{"iso_639_1":"en","data":{"title":"The Intouchables"}},{"iso_639_1":"fr","data":{"overview":"À la suite."}}]}}`,
		"/tmdb/tv/9/season/1/episode/3": `{"id":3,"name":"Folge 3","episode_number":3,"overview":"Text","translations":{"translations":[{"iso_639_1":"en","data":{"name":"Cat's in the Bag","overview":"x"}}]}}`,
		"/tmdb/tv/9/season/1/episode/4": `{"id":4,"name":"Episode 4","episode_number":4,"overview":"","translations":{"translations":[{"iso_639_1":"en","data":{"name":"Episode 4","overview":"English"}}]}}`,
	})
	p := set.provider(tmdbName)
	l := lookup(dto.BaseItemKindMovie)
	l.ProviderIDs = map[string]string{"Tmdb": "1"}
	r := fetch(t, p, l)
	eq(t, "Titel", r.Item.Name, "Spirited Away")
	eq(t, "Handlung", r.Item.Overview, "A girl.\nA bath house.")
	eq(t, "Tagline", r.Item.Tagline, "Lost.")
	eq(t, "Sprache", r.Language, "en")
	eq(t, "Freigabe", r.Item.OfficialRating, "PG")
	l.ProviderIDs = map[string]string{"Tmdb": "2"}
	r = fetch(t, p, l)
	eq(t, "Titel", r.Item.Name, "Intouchables")
	eq(t, "Handlung", r.Item.Overview, "À la suite.")
	eq(t, "Sprache", r.Language, "fr")

	l = lookup(dto.BaseItemKindEpisode)
	l.SeriesProviderIDs, l.ParentIndexNumber, l.IndexNumber, l.IndexNumberEnd = map[string]string{"Tmdb": "9"}, dto.P(1), dto.P(3), dto.P(4)
	r = fetch(t, p, l)
	eq(t, "Mehrfachfolge", r.Item.Name, "Cat's in the Bag / Episode 4")
	eq(t, "Mehrfachfolge", r.Item.Overview, "Text / English")
	eq(t, "Folgen", *r.Item.IndexNumber*10+*r.Item.Data.IndexNumberEnd, 34)
}

func TestTMDbSeries(t *testing.T) {
	t.Parallel()
	_, set := newFake(t, map[string]string{
		"/tmdb/tv/1396":                    "tmdb_series.json",
		"/tmdb/tv/1396/season/1/episode/2": "tmdb_episode.json",
		"/tmdb/tv/1396/season/2/episode/5": `{"id":5,"name":"Aus der Gruppe","episode_number":5,"overview":"x"}`,
		"/tmdb/tv/episode_group/g3":        `{"groups":[{"order":1,"episodes":[{"order":0,"season_number":2,"episode_number":5}]}]}`,
		"/tmdb/tv/1396/season/1":           `{"id":3572,"name":"Staffel 1","overview":"Walter White","air_date":"2008-01-20","external_ids":{"tvdb_id":30272}}`,
		"/tmdb/tv/1396/recommendations":    `{"total_pages":1,"results":[{"id":60059},{"id":1398}]}`,
	})
	p := set.provider(tmdbName)
	l := lookup(dto.BaseItemKindSeries)
	l.ProviderIDs = map[string]string{"tmdb": "1396"}
	r := fetch(t, p, l)
	eq(t, "Titel", r.Item.Name, "Breaking Bad")
	eq(t, "Status", r.Item.Data.Status, dto.SeriesStatusEnded)
	eq(t, "IDs", r.Item.Provider(idTvdb)+r.Item.Provider(idImdb), "81189tt0903747")
	contains(t, "Handlung", r.Item.Overview, "Chemielehrer")
	contains(t, "Personen", roles(r.People), "Creator:Vince Gilligan=")
	contains(t, "Freigabe", r.Item.OfficialRating, "FSK-")
	if r.Item.EndDate.IsZero() || len(r.Item.Tags) == 0 {
		t.Errorf("unvollständig: %+v", r.Item)
	}
	sim, err := set.Similar(t.Context(), l, 1)
	if err != nil || len(sim) != 1 || sim[0] != (Similar{"Tmdb", "60059"}) {
		t.Error(sim, err)
	}

	l = lookup(dto.BaseItemKindEpisode)
	l.SeriesProviderIDs, l.ParentIndexNumber, l.IndexNumber = map[string]string{"Tmdb": "1396"}, dto.P(1), dto.P(2)
	r = fetch(t, p, l)
	eq(t, "Folge", r.Item.Name, "Die Katze ist im Sack ...")
	contains(t, "Gast", roles(r.People), "GuestStar:")
	l.IndexNumber, l.SeriesDisplayOrder = dto.P(1), "dvd"
	eq(t, "DVD-Reihenfolge", fetch(t, p, l).Item.Name, "Aus der Gruppe")

	l = lookup(dto.BaseItemKindSeason)
	l.SeriesProviderIDs, l.IndexNumber = map[string]string{"Tmdb": "1396"}, dto.P(1)
	r = fetch(t, p, l)
	eq(t, "Staffel", r.Item.Name+r.Item.Overview+r.Item.Provider(idTvdb), "Walter White30272")
	l.IndexNumber = dto.P(99)
	if r, err := p.Metadata(t.Context(), l); r != nil || err != nil {
		t.Error("Staffel 99:", r, err)
	}
}

func TestTMDbImages(t *testing.T) {
	t.Parallel()
	_, set := newFake(t, map[string]string{"/tmdb/movie/603/images": `{"backdrops":[{"file_path":"/b.jpg","width":3840,"height":2160,"iso_639_1":null,"vote_average":5.5,"vote_count":3},
		{"file_path":"/t.jpg","width":1920,"height":1080,"iso_639_1":"de","iso_3166_1":"DE"}],"posters":[{"file_path":"/p.jpg","iso_639_1":"en"}],"logos":[{"file_path":"/l.svg","iso_639_1":"xx"}]}`})
	l := lookup(dto.BaseItemKindMovie)
	l.ProviderIDs = map[string]string{"Tmdb": "603"}
	in, err := set.images(tmdbName).Images(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, i := range in {
		got = append(got, string(i.Type)+" "+i.Language+" "+strings.TrimPrefix(i.URL, tmdbImage))
	}
	eq(t, "Bilder", strings.Join(got, "|"), "Primary en original/p.jpg|Backdrop  original/b.jpg|Thumb de original/t.jpg|Logo  original/l.png")
	eq(t, "Breite", in[1].Width, 3840)
}

func TestTMDbPersonAndBoxSet(t *testing.T) {
	t.Parallel()
	_, set := newFake(t, map[string]string{
		"/tmdb/search/person":     `{"results":[{"id":1,"name":"Bryan Cranston Jr"},{"id":17419,"name":"Bryan Cranston"}]}`,
		"/tmdb/person/17419":      `{"id":17419,"name":"Bryan Cranston","biography":"","birthday":"1956-03-07","place_of_birth":"Hollywood","external_ids":{"imdb_id":"nm0186505"},"translations":{"translations":[{"iso_639_1":"en","data":{"biography":"American actor."}}]}}`,
		"/tmdb/search/collection": `{"results":[{"id":2344,"name":"Matrix Filmreihe"}]}`,
		"/tmdb/collection/2344":   `{"id":2344,"name":"Matrix Filmreihe","overview":"Neo"}`,
	})
	p := set.provider(tmdbName)
	l := lookup(dto.BaseItemKindPerson)
	l.Name = "Bryan Cranston"
	r := fetch(t, p, l)
	eq(t, "Person", r.Item.Overview+r.Language+r.Item.Provider(idImdb), "American actor.ennm0186505")
	l = lookup(dto.BaseItemKindBoxSet)
	l.Name = "The Matrix Collection"
	eq(t, "Sammlung", fetch(t, p, l).Item.Provider(idTmdb), "2344")
	l.Name = "Alien Collection"
	if r, err := p.Metadata(t.Context(), l); r != nil || err != nil {
		t.Error("falsche Sammlung:", r, err)
	}
}

// --- OMDb ---

// Fälle aus OmdbProviderTests
func TestOMDbPeople(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Philip G. Epstein, Julius J. Epstein, Howard Koch":                                              "Philip G. Epstein|Julius J. Epstein|Howard Koch",
		"Mari Okada (screenplay), Mari Okada (story), Jun'ichi Satô (screenplay), Jun'ichi Satô (story)": "Mari Okada|Jun'ichi Satô",
		"Jerry Siegel (created by: Superman, Superboy), Bob Kane (created by: Batman)":                   "Jerry Siegel|Bob Kane",
		"Jack Salvatore, Jr.": "Jack Salvatore, Jr.", "Efrem Zimbalist, Jr., Tom Hanks": "Efrem Zimbalist, Jr.|Tom Hanks",
		"Tom Hanks, Sammy Davis, Jr": "Tom Hanks|Sammy Davis, Jr", "Harold Ramis, Ken Griffey, III (voice)": "Harold Ramis|Ken Griffey, III",
		"Robert Downey Jr., Gwyneth Paltrow": "Robert Downey Jr.|Gwyneth Paltrow", "Jr., Tom Hanks": "Jr.|Tom Hanks",
		"": "", "   ": "", "(uncredited)": "",
	} {
		var got []string
		for _, p := range omdbPeople(nil, in, dto.PersonKindWriter) {
			got = append(got, p.Name)
		}
		eq(t, in, strings.Join(got, "|"), want)
	}
}

func TestOMDb(t *testing.T) {
	t.Parallel()
	const movie = `{"Title":"Fight Club","Year":"1999","Rated":"R","Genre":"Drama","Plot":"An insomniac &amp; a soap maker.","Language":"English, German",
		"Director":"David Fincher","Actors":"Brad Pitt","Poster":"https://x/p.jpg","Ratings":[{"Source":"Rotten Tomatoes","Value":"81%"}],"imdbRating":"8.8","imdbID":"tt0137523","Response":"True"}`
	_, set := newFake(t, map[string]string{
		"/omdb|i=tt0137523": movie, "/omdb|s=Fight+Club": `{"Search":[{"Title":"Fight Club","Year":"1999","imdbID":"tt0137523"}],"Response":"True"}`,
		"/omdb": `{"Response":"False","Error":"Movie not found!"}`, "/omdb|season=1": `{"Response":"True","Episodes":[{"Title":"Pilot","Episode":"1","imdbID":"tt0959621","imdbRating":"N/A","Plot":"x"}]}`,
	})
	p := set.provider(omdbName)
	l := lookup(dto.BaseItemKindMovie)
	l.Name, l.Year = "Fight Club", dto.P(1999)
	r := fetch(t, p, l)
	eq(t, "deutsch", r.Item.Name+r.Item.OfficialRating+r.Item.Overview+r.Language, "An insomniac & a soap maker.en")
	eq(t, "Wertung", *r.Item.CommunityRating+*r.Item.CriticRating, 89.8)
	eq(t, "Personen", roles(r.People), "Director:David Fincher=|Actor:Brad Pitt=")
	l.Language, l.Country = "en", "US"
	eq(t, "englisch", fetch(t, p, l).Item.Name+fetch(t, p, l).Item.OfficialRating, "Fight ClubR")
	l.Name = "Gibt es nicht"
	if r, err := p.Metadata(t.Context(), l); r != nil || err != nil {
		t.Error(r, err)
	}
	l = lookup(dto.BaseItemKindEpisode)
	l.SeriesProviderIDs, l.ParentIndexNumber, l.IndexNumber = map[string]string{"Imdb": "tt0903747"}, dto.P(1), dto.P(1)
	r = fetch(t, p, l)
	eq(t, "Folge", r.Item.Provider(idImdb), "tt0959621")
	if r.Item.CommunityRating != nil {
		t.Error("N/A gelesen")
	}
}

// --- TheTVDB ---

func TestTVDB(t *testing.T) {
	t.Parallel()
	const login, ep = `{"data":{"token":"t"}}`, `{"data":{"episodes":[{"id":349232}]}}`
	f, set := newFake(t, map[string]string{
		"/tvdb/login": login, "/tvdb/series/81189/extended": "tvdb_series.json",
		"/tvdb/search":               `{"data":[{"tvdb_id":"76107","name":"Doctor Who","year":"1963","country":"gbr"},{"tvdb_id":"81189","name":"Breaking Bad","year":"2008","country":"usa"}]}`,
		"/tvdb/search/remoteid/1396": `{"data":[{"movie":{"id":7}},{"series":{"id":7}},{"series":{"id":81189}}]}`,
		"/tvdb/series/7/extended":    `{"data":{"id":7,"name":"Fremd","remoteIds":[{"id":"1396","sourceName":"TV Maze"}]}}`,
		"/tvdb/series/81189/episodes/official|episodeNumber=1&":   ep,
		"/tvdb/series/81189/episodes/absolute|episodeNumber=10":   `{"data":{"episodes":[{"id":438914}]}}`,
		"/tvdb/series/81189/episodes/official|airDate=2008-01-20": ep,
		"/tvdb/episodes/349232/extended":                          "tvdb_episode.json",
		"/tvdb/episodes/438914/extended":                          `{"data":{"id":438914,"name":"Bit by a Dead Bee","translations":{"nameTranslations":[{"name":"Ohne Text","language":"deu"}],"overviewTranslations":[{"overview":"English","language":"eng"}]}}}`,
		"/tvdb/seasons/30272/extended":                            `{"data":{"id":30272,"overviewTranslations":[],"translations":{"overviewTranslations":[{"overview":"Staffeltext","language":"deu"}]},"artwork":[{"image":"https://a/x.jpg","type":7,"language":"deu","width":680,"height":1000}]}}`,
		"/tvdb/artwork/types":                                     `{"data":[{"id":2,"name":"Poster"},{"id":3,"name":"Background"},{"id":7,"name":"Poster"}]}`,
	})
	p := set.provider(tvdbName)
	l := lookup(dto.BaseItemKindSeries)
	l.Name = "Breaking Bad"
	r := fetch(t, p, l)
	eq(t, "Titel", r.Item.Name, "Breaking Bad")
	contains(t, "Handlung", r.Item.Overview, "Chemielehrer")
	eq(t, "IDs", r.Item.Provider(idTvdb)+r.Item.Provider(idImdb)+r.Item.Provider(idTmdb), "81189tt09037471396")
	eq(t, "Status", r.Item.Data.Status, dto.SeriesStatusEnded)
	contains(t, "Personen", roles(r.People), "Actor:Anna Gunn=Skyler White")

	// Eine TMDb-ID darf nicht als TVmaze-ID einer fremden Serie gelesen werden.
	l = lookup(dto.BaseItemKindSeries)
	l.ProviderIDs = map[string]string{"Tmdb": "1396"}
	eq(t, "fremde ID", fetch(t, p, l).Item.Provider(idTvdb), "81189")

	l = lookup(dto.BaseItemKindEpisode)
	l.SeriesProviderIDs, l.ParentIndexNumber, l.IndexNumber = map[string]string{"Tvdb": "81189"}, dto.P(1), dto.P(1)
	r = fetch(t, p, l)
	eq(t, "Folge", r.Item.Name, "Der Einstieg")
	l.IndexNumber, l.SeriesDisplayOrder, l.ParentIndexNumber = dto.P(10), "absolute", dto.P(3)
	r = fetch(t, p, l)
	eq(t, "absolute Zählung", r.Item.Name+" "+r.Item.Overview+" "+r.Language, "Ohne Text English en")
	l.IndexNumber, l.ParentIndexNumber, l.SeriesDisplayOrder = nil, nil, ""
	l.PremiereDate = dto.At(time.Date(2008, 1, 20, 0, 0, 0, 0, time.Local))
	eq(t, "Sendedatum", fetch(t, p, l).Item.Provider(idTvdb), "349232")

	l = lookup(dto.BaseItemKindSeason)
	l.SeriesProviderIDs, l.IndexNumber = map[string]string{"Tvdb": "81189"}, dto.P(1)
	eq(t, "Staffel", fetch(t, p, l).Item.Overview, "Staffeltext")
	in, err := set.images(tvdbName).Images(t.Context(), l)
	if err != nil || len(in) != 1 || in[0].Language != "de" || in[0].Type != dto.ImageTypePrimary {
		t.Error(in, err)
	}
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, "/tvdb/login") {
			n++
		}
	}
	eq(t, "Anmeldungen", n, 1)
}

func TestTVDBRenewsToken(t *testing.T) {
	t.Parallel()
	var logins atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/login":
			_, _ = io.WriteString(w, `{"data":{"token":"t`+itoa(int(logins.Add(1)))+`"}}`)
		case r.Header.Get("Authorization") != "Bearer t2":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			_, _ = io.WriteString(w, `{"data":{"id":1,"name":"Serie"}}`)
		}
	}))
	defer srv.Close()
	set := New(Config{base: map[string]string{"tvdb": srv.URL}, backoff: time.Millisecond})
	l := lookup(dto.BaseItemKindSeries)
	l.ProviderIDs = map[string]string{"Tvdb": "1"}
	eq(t, "Titel", fetch(t, set.provider(tvdbName), l).Item.Name, "Serie")
	eq(t, "Anmeldungen", logins.Load(), 2)
}

// --- TVmaze, AniList, Fanart ---

func TestTVmaze(t *testing.T) {
	t.Parallel()
	const show = `{"id":169,"name":"Breaking Bad","status":"Ended","premiered":"2008-01-20","ended":"2019-10-11","runtime":60,"summary":"<p><b>Breaking Bad</b> follows Walter &amp; Jesse.</p>",
		"network":{"name":"AMC","country":{"code":"US"}},"externals":{"tvrage":18164,"thetvdb":81189,"imdb":"tt0903747"},"schedule":{"time":"22:00","days":["Sunday"]}}`
	_, set := newFake(t, map[string]string{
		"/tvmaze/search/shows": `[{"score":1,"show":` + show + `}]`, "/tvmaze/lookup/shows|imdb=tt0903747": show, "/tvmaze/shows/169": show,
		"/tvmaze/shows/169/cast": `[{"person":{"id":1,"name":"Bryan Cranston"},"character":{"name":"Walter White"}}]`,
		"/tvmaze/shows/169/episodes": `[{"id":1,"name":"Pilot","season":1,"number":1,"type":"regular","airdate":"2008-01-20","runtime":60},
			{"id":2,"name":"Good Cop Bad Cop","season":2,"number":null,"type":"significant_special","airdate":"2009-02-17"},
			{"id":3,"name":"Seven Thirty-Seven","season":2,"number":1,"type":"regular","airdate":"2009-03-08"}]`,
	})
	p := set.provider(tvmazeName)
	l := lookup(dto.BaseItemKindSeries)
	l.Name = "Breaking Bad"
	r := fetch(t, p, l)
	eq(t, "Text", r.Item.Overview+r.Item.Studios[0]+r.Language, "Breaking Bad follows Walter & Jesse.AMC (US)en")
	eq(t, "IDs", r.Item.Provider(idTvMaze)+r.Item.Provider(idTvRage), "16918164")
	eq(t, "Laufzeit", *r.Item.RunTimeTicks, 3600*dto.TicksPerSecond)
	l = lookup(dto.BaseItemKindEpisode)
	l.SeriesProviderIDs, l.ParentIndexNumber, l.IndexNumber = map[string]string{"Imdb": "tt0903747"}, dto.P(2), dto.P(1)
	eq(t, "Folge", fetch(t, p, l).Item.Name, "Seven Thirty-Seven")
	l.ParentIndexNumber, l.IndexNumber, l.Path = dto.P(0), dto.P(1), "/s/Breaking Bad S00E01 Good Cop, Bad Cop.mkv"
	r = fetch(t, p, l)
	eq(t, "Special", r.Item.Name, "Good Cop Bad Cop")
	eq(t, "Einordnung", *r.Item.ParentIndexNumber*10+*r.Item.Data.AirsBeforeSeasonNumber, 2)
	l.Path = "/s/Breaking Bad S00E01.mkv"
	if r, err := p.Metadata(t.Context(), l); r != nil || err != nil {
		t.Error("geraten:", r, err)
	}
}

func TestAniList(t *testing.T) {
	t.Parallel()
	const media = `"id":16498,"format":"TV","popularity":900000,"title":{"romaji":"Shingeki no Kyojin","english":"Attack on Titan","native":"進撃の巨人"},"startDate":{"year":2013,"month":4,"day":7},"coverImage":{"extraLarge":"https://a/c.jpg"}`
	_, set := newFake(t, map[string]string{
		"/anilist|SnK":             `{"data":{"Page":{"media":[]}}}`,
		"/anilist|Attack on Titan": `{"data":{"Page":{"media":[{"id":1,"format":"MOVIE","title":{"english":"Attack on Titan"}},{` + media + `}]}}}`,
		"/anilist|\"id\":16498":    `{"data":{"Media":{` + media + `,"bannerImage":"https://a/b.jpg","status":"FINISHED","description":"Several <i>hundred</i> years ago.<br>","averageScore":85,"genres":["Action"],"tags":[{"name":"Tragedy","rank":90},{"name":"Spoiler","rank":95,"isMediaSpoiler":true}],"studios":{"edges":[{"node":{"name":"Wit Studio"},"isMain":true}]},"characters":{"edges":[{"node":{"name":{"full":"Eren Yeager"}},"voiceActors":[{"id":95672,"name":{"full":"Yuuki Kaji"},"language":"Japanese"},{"id":2,"name":{"full":"Bryce Papenbrook"},"language":"English"}]}]}}}}`,
	})
	l := lookup(dto.BaseItemKindSeries)
	l.Name, l.Year = "Attack on Titan", dto.P(2013)
	r := fetch(t, set.provider(anilistName), l)
	eq(t, "Titel", r.Item.Name+r.Item.OriginalTitle+r.Item.Overview, "Attack on TitanShingeki no KyojinSeveral hundred years ago.")
	eq(t, "Angaben", strings.Join(r.Item.Genres, ",")+strings.Join(r.Item.Tags, ",")+string(r.Item.Data.Status), "Action,AnimeTragedyEnded")
	eq(t, "Personen", roles(r.People), "Actor:Yuuki Kaji=Eren Yeager")
	eq(t, "Wertung", *r.Item.CommunityRating, 8.5)
	l.ProviderIDs = r.Item.ProviderIDs
	if in, err := set.images(anilistName).Images(t.Context(), l); err != nil || len(in) != 2 || in[1].Type != dto.ImageTypeBanner {
		t.Error(in, err)
	}
}

func TestFanart(t *testing.T) {
	t.Parallel()
	_, set := newFake(t, map[string]string{
		"/fanart/tv/81189": `{"tvposter":[{"url":"https://assets.fanart.tv/fanart/a.jpg","lang":"en","likes":"9"},{"url":"https://assets.fanart.tv/fanart/b.jpg","lang":"de","likes":"1"}],
			"seasonposter":[{"url":"https://x/s1.jpg","lang":"de","likes":"1","season":"1"},{"url":"https://x/s2.jpg","lang":"de","likes":"1","season":"2"}],
			"showbackground":[{"url":"https://x/bg.jpg","lang":"","likes":"3","width":"3840","height":"2160"}]}`,
		"/fanart/music/f27ec8db-af05-4f36-916e-3d57f91ecf5e": `{"albums":[{"release_group_id":"b1392450-e666-3926-a536-22c65f834433","albumcover":[{"url":"https://x/c.jpg","likes":"2"}]}]}`,
	})
	p := set.images(fanartName)
	l := lookup(dto.BaseItemKindSeries)
	l.ProviderIDs = map[string]string{"Tvdb": "81189"}
	in, err := p.Images(t.Context(), l)
	if err != nil || len(in) != 3 {
		t.Fatal(in, err)
	}
	eq(t, "Reihenfolge", in[0].URL+in[1].URL, "https://x/bg.jpghttps://assets.fanart.tv/fanart/b.jpg")
	eq(t, "Vorschau", in[1].ThumbURL, "https://assets.fanart.tv/bigpreview/b.jpg")
	l = lookup(dto.BaseItemKindSeason)
	l.SeriesProviderIDs, l.IndexNumber = map[string]string{"Tvdb": "81189"}, dto.P(2)
	if in, err = p.Images(t.Context(), l); err != nil || len(in) != 1 || in[0].URL != "https://x/s2.jpg" {
		t.Error(in, err)
	}
	l = lookup(dto.BaseItemKindMusicAlbum)
	l.ProviderIDs = map[string]string{idMBAlbumArtist: "f27ec8db-af05-4f36-916e-3d57f91ecf5e", idMBReleaseGroup: "b1392450-e666-3926-a536-22c65f834433"}
	if in, err = p.Images(t.Context(), l); err != nil || len(in) != 1 || in[0].Type != dto.ImageTypePrimary {
		t.Error(in, err)
	}
	l = lookup(dto.BaseItemKindMovie)
	l.ProviderIDs = map[string]string{"Tmdb": "1"}
	if in, err = p.Images(t.Context(), l); err != nil || in != nil {
		t.Error("unbekannter Film:", in, err)
	}
}

// --- Musik und Studios ---

func TestMusic(t *testing.T) {
	t.Parallel()
	const artist, release, group = "f27ec8db-af05-4f36-916e-3d57f91ecf5e", "11111111-e666-3926-a536-22c65f834433", "b1392450-e666-3926-a536-22c65f834433"
	const credit = `"artist-credit":[{"name":"Michael Jackson","artist":{"id":"` + artist + `","name":"Michael Jackson"}}]`
	_, set := newFake(t, map[string]string{
		"/musicbrainz/ws/2/release":                 `{"releases":[{"id":"22222222-e666-3926-a536-22c65f834433","title":"Thriller Live"},{"id":"` + release + `","title":"Thriller","release-group":{"id":"` + group + `"},` + credit + `}]}`,
		"/musicbrainz/ws/2/release/" + release:      `{"id":"` + release + `","title":"Thriller","date":"2001-10-16","label-info":[{"label":{"name":"Epic"}}],` + credit + `}`,
		"/musicbrainz/ws/2/release-group/" + group:  `{"id":"` + group + `","title":"Thriller","first-release-date":"1982-11-29","genres":[{"name":"pop","count":2},{"name":"funk","count":9}]}`,
		"/musicbrainz/ws/2/artist":                  `{"artists":[{"id":"33333333-e666-3926-a536-22c65f834433","name":"Michael Jackson Tribute"},{"id":"` + artist + `","name":"Michael Jackson"}]}`,
		"/musicbrainz/ws/2/artist/" + artist:        `{"id":"` + artist + `","name":"Michael Jackson","area":{"name":"United States"},"life-span":{"begin":"1958-08-29","end":"2009"}}`,
		"/audiodb/195003/artist-mb.php|i=" + artist: `{"artists":[{"idArtist":"111","strArtist":"Michael Jackson","strMusicBrainzID":"` + artist + `","strBiographyEN":"The King","strBiographyDE":"Der König","strGenre":"Pop","strArtistThumb":"https://x/a.jpg"}]}`,
		"/audiodb/195003/album-mb.php|i=" + group:   `{"album":[{"idAlbum":"222","idArtist":"111","strArtist":"Michael Jackson","intYearReleased":"1982","strDescription":"Thriller is"}]}`,
	})
	l := lookup(dto.BaseItemKindMusicAlbum)
	l.Name, l.AlbumArtists = "Thriller (Special Edition)", []string{"Michael Jackson"}
	r := fetch(t, set.provider(mbName), l)
	eq(t, "Album", itoa(*r.Item.ProductionYear)+strings.Join(r.Item.Genres, ",")+strings.Join(r.Item.Studios, ","), "1982funk,popEpic")
	eq(t, "IDs", r.Item.Provider(idMBAlbum)+r.Item.Provider(idMBReleaseGroup)+r.Item.Provider(idMBAlbumArtist), release+group+artist)
	l.ProviderIDs = r.Item.ProviderIDs
	r = fetch(t, set.provider(audiodbName), l)
	eq(t, "AudioDB", r.Item.Overview+r.Language+r.Item.Provider(idAudioDBAlbum), "Thriller isen222")
	l = lookup(dto.BaseItemKindMusicArtist)
	l.Name = "Michael Jackson"
	r = fetch(t, set.provider(mbName), l)
	eq(t, "Künstler", r.Item.Provider(idMBArtist)+itoa(r.Item.EndDate.Local().Year()), artist+"2009")
	l.ProviderIDs = r.Item.ProviderIDs
	r = fetch(t, set.provider(audiodbName), l)
	eq(t, "AudioDB", r.Item.Overview+r.Language, "Der Königde")
	if in, err := set.images(audiodbName).Images(t.Context(), l); err != nil || len(in) != 1 {
		t.Error(in, err)
	}
}

func TestStudios(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "20th Century Fox\r\nWarner Bros. Pictures\n")
	}))
	defer srv.Close()
	l := lookup(dto.BaseItemKindStudio)
	l.Name = "Warner Bros Pictures"
	in, err := New(Config{StudioURL: srv.URL}).images(studiosName).Images(t.Context(), l)
	if err != nil || len(in) != 1 || in[0].URL != srv.URL+"/images/Warner%20Bros.%20Pictures/thumb.jpg" {
		t.Fatal(in, err)
	}
}

func TestAddPerson(t *testing.T) {
	t.Parallel()
	var p []store.Person
	for _, x := range []store.Person{
		{Name: "A", Type: dto.PersonKindActor}, {Name: "a ", Type: dto.PersonKindActor, Role: "Held"}, {Name: "A", Type: dto.PersonKindActor, Role: "Zwilling"},
		{Name: "A", Type: dto.PersonKindGuestStar, Role: "held"}, {Name: "A", Type: dto.PersonKindUnknown, Role: "Director"}, {Name: " "},
	} {
		p = addPerson(p, x)
	}
	eq(t, "Personen", roles(p), "GuestStar:A=Held|Actor:A=Zwilling|Director:A=Director")
}
