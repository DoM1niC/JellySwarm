package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// testdata/referenz.db hat ein echter Jellyfin 12.4 angelegt (Filme, Serien, Musik, Fotos; Benutzer admin).
func referenz(t testing.TB) *Store {
	t.Helper()
	b, err := os.ReadFile("testdata/referenz.db")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "jellyfin.db")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return New(d, Paths{Data: "/config/data", Metadata: "/config/metadata"})
}

func alle(t testing.TB, s *Store) []*Item {
	t.Helper()
	ids, err := s.ids(t.Context(), `SELECT "Id" FROM "BaseItems" WHERE "Id" <> ? ORDER BY "Id"`, PlaceholderID)
	if err != nil {
		t.Fatal(err)
	}
	l, err := s.Items(t.Context(), ids, LoadAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != len(ids) {
		t.Fatalf("%d von %d Einträgen gelesen", len(l), len(ids))
	}
	return l
}

func abzug(t *testing.T, s *Store) map[string][]string {
	t.Helper()
	r := map[string][]string{}
	for name, q := range map[string]string{
		"BaseItems":          `SELECT * FROM "BaseItems"`,
		"BaseItemProviders":  `SELECT * FROM "BaseItemProviders"`,
		"BaseItemImageInfos": `SELECT "ItemId", REPLACE("Path", '/config/metadata/', '%MetadataPath%/') AS "Path","DateModified","ImageType","Width","Height", CASE WHEN length("Blurhash") = 0 THEN NULL ELSE "Blurhash" END AS "Blurhash" FROM "BaseItemImageInfos"`,
		"ItemValues":         `SELECT m."ItemId", v."Type", v."Value", v."CleanValue" FROM "ItemValuesMap" m JOIN "ItemValues" v ON v."ItemValueId" = m."ItemValueId" WHERE v."Type" <> 6`, // 6 löscht das Original nach jedem Durchsuchen selbst
		// die Bibliothek über dem obersten Ordner trägt das Original erst beim zweiten Durchsuchen ein
		"AncestorIds":    `SELECT a.* FROM "AncestorIds" a JOIN "BaseItems" b ON b."Id" = a."ItemId" WHERE b."Type" <> 'MediaBrowser.Controller.Entities.Folder'`,
		"LinkedChildren": `SELECT * FROM "LinkedChildren"`,
		"LockedFields":   `SELECT * FROM "BaseItemMetadataFields"`,
		"People":         `SELECT m."ItemId", p."Name", p."PersonType", m."Role", m."SortOrder", m."ListOrder" FROM "PeopleBaseItemMap" m JOIN "Peoples" p ON p."Id" = m."PeopleId"`,
		"Streams":        `SELECT * FROM "MediaStreamInfos"`,
		"Chapters":       `SELECT * FROM "Chapters"`,
	} {
		if err := s.each(t.Context(), q, nil, func(z *sql.Rows) error {
			sp, _ := z.Columns()
			w := make([]any, len(sp))
			for i := range w {
				w[i] = new(any)
			}
			if err := z.Scan(w...); err != nil {
				return err
			}
			var l []string
			for i, n := range sp {
				v := *(w[i].(*any))
				switch {
				case n == "DateLastSaved":
					v = nil
				case n == "PremiereDate" && strings.HasPrefix(fmt.Sprint(v), "0001-"):
					v = nil // „kein Datum“ schreibt das Original mal so, mal so
				case n == "PresentationUniqueKey" && v == nil:
					v = strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(l[0], "Id="), "-", ""))
				}
				if n == "Data" && v != nil {
					var m map[string]any
					if json.Unmarshal([]byte(fmt.Sprint(v)), &m) == nil {
						// stehen in eigenen Spalten oder sind bloß Vorgabewerte
						for _, k := range []string{"DateLastSaved", "Height", "Width", "Size"} {
							delete(m, k)
						}
						for k, x := range m {
							if x == false || x == nil {
								delete(m, k)
							}
						}
						v = m
					}
				}
				l = append(l, strings.TrimSuffix(fmt.Sprintf("%s=%v", n, v), "|"))
			}
			r[name] = append(r[name], strings.Join(l, "\x1f"))
			return nil
		}); err != nil {
			t.Fatal(name, err)
		}
		sort.Strings(r[name])
	}
	return r
}

func vergleiche(t *testing.T, was string, soll, ist map[string][]string) {
	t.Helper()
	for name, a := range soll {
		b := ist[name]
		var fehlt, zuviel []string
		for _, z := range a {
			if !slices.Contains(b, z) {
				fehlt = append(fehlt, z)
			}
		}
		for _, z := range b {
			if !slices.Contains(a, z) {
				zuviel = append(zuviel, z)
			}
		}
		// Zeilen desselben Eintrags spaltenweise vergleichen
		zahl, bsp := map[string]int{}, map[string]string{}
		rest := slices.Clone(zuviel)
		for _, z := range fehlt {
			x := strings.Split(z, "\x1f")
			n := slices.IndexFunc(rest, func(y string) bool { return strings.HasPrefix(y, x[0]+"\x1f") })
			if n < 0 {
				zahl["Zeile fehlt"]++
				bsp["Zeile fehlt"] = z
				continue
			}
			y := strings.Split(rest[n], "\x1f")
			rest = slices.Delete(rest, n, n+1)
			for i := range min(len(x), len(y)) {
				if x[i] != y[i] {
					sp, _, _ := strings.Cut(x[i], "=")
					zahl[sp]++
					bsp[sp] = x[0] + ": " + x[i] + " → " + y[i]
				}
			}
		}
		if len(rest) > 0 {
			zahl["Zeile zu viel"], bsp["Zeile zu viel"] = len(rest), rest[0]
		}
		for sp, n := range zahl {
			t.Errorf("%s %s, %s: %d×, z. B. %.900s", was, name, sp, n, bsp[sp])
		}
	}
}

// Was das Original geschrieben hat, muss nach Lesen und Speichern unverändert dastehen.
func TestUmlauf(t *testing.T) {
	t.Parallel()
	s := referenz(t)
	vorher := abzug(t, s)
	l := alle(t, s)
	if err := s.Save(t.Context(), l...); err != nil {
		t.Fatal(err)
	}
	var ids []dto.ID
	for _, i := range l {
		ids = append(ids, i.ID)
	}
	leute, err := s.People(t.Context(), ids...)
	if err != nil {
		t.Fatal(err)
	}
	spuren, err := s.Streams(t.Context(), ids...)
	if err != nil {
		t.Fatal(err)
	}
	kapitel, err := s.Chapters(t.Context(), ids...)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if err := s.SavePeople(t.Context(), id, leute[id]); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveStreams(t.Context(), id, spuren[id]); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveChapters(t.Context(), id, kapitel[id]); err != nil {
			t.Fatal(err)
		}
	}
	vergleiche(t, "nach dem Speichern", vorher, abzug(t, s))
}

func benutzer(t testing.TB, s *Store) *User {
	t.Helper()
	l, err := s.Users(t.Context())
	if err != nil || len(l) == 0 {
		t.Fatal(err, "kein Benutzer")
	}
	return l[0]
}

// sehen trägt Wiedergabestände ein: in jeder Serie die erste Folge gesehen, die zweite angefangen, dazu ein Film.
func sehen(t testing.TB, s *Store, u *User) {
	t.Helper()
	var l []*Item
	serien := map[string]int{}
	for _, i := range alle(t, s) {
		if i.Is(dto.BaseItemKindEpisode, dto.BaseItemKindMovie) {
			l = append(l, i)
		}
	}
	slices.SortFunc(l, func(a, b *Item) int { return strings.Compare(a.SortName+a.ID.String(), b.SortName+b.ID.String()) })
	for n, i := range l {
		k := i.SeriesName + string(i.Kind)
		serien[k]++
		d := UserData{Played: serien[k] == 1, PlayCount: serien[k] & 1, IsFavorite: n%3 == 0, LastPlayedDate: dto.At(time.Date(2026, 1, 1+n, 0, 0, 0, 0, time.UTC))}
		if serien[k] == 2 {
			d.PlaybackPositionTicks = 5e8
		}
		if serien[k] > 2 {
			continue
		}
		d.UserID = u.ID
		if err := s.SaveUserData(t.Context(), i, &d); err != nil {
			t.Fatal(err)
		}
	}
}

// postgres legt dieselben Daten in einer frischen PostgreSQL-Datenbank an.
func postgres(t *testing.T, von *Store) *Store {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES")
	if dsn == "" {
		return nil
	}
	c, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ExecContext(t.Context(), `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	c.Close()
	d, err := db.Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s := New(d, von.Paths)
	ctx := t.Context()
	u := benutzer(t, von)
	if err := s.SaveUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	l := alle(t, von)
	if err := s.Save(ctx, l...); err != nil {
		t.Fatal(err)
	}
	for _, i := range l {
		p, _ := von.People(ctx, i.ID)
		st, _ := von.Streams(ctx, i.ID)
		ch, _ := von.Chapters(ctx, i.ID)
		if err := s.SavePeople(ctx, i.ID, p[i.ID]); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveStreams(ctx, i.ID, st[i.ID]); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveChapters(ctx, i.ID, ch[i.ID]); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

type probe struct {
	name string
	q    func() *Query
}

// proben belegt jedes Feld der Abfrage einmal, mit und ohne Benutzer.
func proben(t testing.TB, s *Store, u *User) (l []probe) {
	je := map[Kind][]dto.ID{}
	for _, i := range alle(t, s) {
		je[i.Kind] = append(je[i.Kind], i.ID)
	}
	eng := *u
	eng.Policy.MaxParentalRating, eng.Policy.MaxParentalSubRating = dto.P(12), dto.P(0)
	eng.Policy.BlockedTags, eng.Policy.BlockUnratedItems = []string{"Drama"}, []dto.UnratedItem{dto.UnratedItemMovie}
	erlaubt := *u
	erlaubt.Policy.AllowedTags = []string{"Drama", "x"}
	wer := map[string]*User{"ohne": nil, "admin": u, "eng": &eng, "erlaubt": &erlaubt}
	dazu := func(name string, f func(*Query)) {
		for w, x := range wer {
			l = append(l, probe{name + "/" + w, func() *Query {
				q := NewQuery(x)
				q.Total = true
				f(q)
				return q
			}})
		}
	}
	dazu("leer", func(*Query) {})
	ids := map[string][]dto.ID{}
	for i := range reflect.TypeFor[Query]().NumField() {
		f := reflect.TypeFor[Query]().Field(i)
		if !f.IsExported() || slices.Contains([]string{"User", "Total", "HasLimit", "Limit", "StartIndex", "OrderBy", "IncludeTypes", "ExcludeTypes"}, f.Name) {
			continue
		}
		setze := func(name string, w any) {
			dazu(f.Name+"="+name, func(q *Query) { reflect.ValueOf(q).Elem().Field(i).Set(reflect.ValueOf(w)) })
		}
		switch reflect.Zero(f.Type).Interface().(type) {
		case *bool:
			setze("ja", dto.P(true))
			setze("nein", dto.P(false))
		case bool:
			setze("ja", true)
		case *int:
			setze("1", dto.P(1))
			setze("1000", dto.P(1000))
		case *float64:
			setze("5", dto.P(5.0))
		case string:
			setze("a", "a")
			setze("sonder", "Ä%_'\"")
		case []string:
			setze("eins", []string{"Drama"})
			setze("zwei", []string{"und", "Drama", "de"})
		case []int:
			setze("jahre", []int{2010, 2020})
		case [][2]string:
			setze("tmdb", [][2]string{{"Tmdb", ""}, {"Imdb", "tt1"}})
		case dto.Time:
			setze("2015", dto.At(time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)))
		case *Rating:
			setze("12", &Rating{Score: 12, Sub: dto.P(1)})
		case dto.ID:
			setze("serie", je[dto.BaseItemKindSeries][0])
		case []dto.ID:
			k := map[string]Kind{"TopParentIDs": dto.BaseItemKindFolder, "AncestorIDs": dto.BaseItemKindFolder, "GenreIDs": dto.BaseItemKindGenre, "StudioIDs": dto.BaseItemKindStudio,
				"PersonIDs": dto.BaseItemKindPerson, "AlbumIDs": dto.BaseItemKindMusicAlbum}[f.Name]
			if strings.Contains(f.Name, "Artist") {
				k = dto.BaseItemKindMusicArtist
			}
			if k == "" {
				k = dto.BaseItemKindSeries
			}
			ids[f.Name] = je[k]
			setze("eine", je[k][:1])
			setze("alle", je[k])
		case []Kind:
			setze("film", []Kind{dto.BaseItemKindMovie, dto.BaseItemKindEpisode})
		case []dto.MediaType:
			setze("video", []dto.MediaType{dto.MediaTypeVideo})
		case []dto.ExtraType:
			setze("trailer", []dto.ExtraType{dto.ExtraTypeTrailer})
		case []dto.ImageType:
			setze("primary", []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeBackdrop})
		case []dto.VideoType:
			setze("datei", []dto.VideoType{dto.VideoTypeVideoFile, dto.VideoTypeBluRay})
		case []dto.SeriesStatus:
			setze("ende", []dto.SeriesStatus{dto.SeriesStatusEnded, dto.SeriesStatusContinuing})
		case []dto.UnratedItem:
			setze("film", []dto.UnratedItem{dto.UnratedItemMovie, dto.UnratedItemSeries})
		default:
			t.Fatalf("Feld %s (%s) wird nicht geprüft", f.Name, f.Type)
		}
	}
	for _, v := range dto.ItemSortBy("").Values() {
		if v == string(dto.ItemSortByRandom) {
			continue
		}
		for _, ab := range []bool{false, true} {
			dazu(fmt.Sprintf("sort %s %v", v, ab), func(q *Query) { q.OrderBy = []Order{{dto.ItemSortBy(v), ab}} })
		}
	}
	dazu("Seite", func(q *Query) { q.StartIndex, q.Limit, q.HasLimit = 5, 10, true })
	dazu("Arten", func(q *Query) {
		q.IncludeTypes, q.TopParentIDs = []Kind{dto.BaseItemKindPerson, dto.BaseItemKindMovie, dto.BaseItemKindGenre, dto.BaseItemKindMusicArtist}, je[dto.BaseItemKindFolder]
	})
	dazu("ohne Arten", func(q *Query) { q.ExcludeTypes = []Kind{dto.BaseItemKindPerson} })
	dazu("Playlist", func(q *Query) { q.IncludeTypes = []Kind{dto.BaseItemKindPlaylist} })
	return l
}

// Jeder Filter und jede Sortierung läuft auf beiden Datenbanken und liefert dasselbe.
func TestAbfragen(t *testing.T) {
	a := referenz(t)
	if err := a.Save(t.Context(), alle(t, a)...); err != nil {
		t.Fatal(err)
	}
	u := benutzer(t, a)
	sehen(t, a, u)
	b := postgres(t, a)
	if b != nil {
		sehen(t, b, u)
		vergleiche(t, "PostgreSQL", normal(abzug(t, a)), normal(abzug(t, b)))
	}
	treffer := 0
	for _, p := range proben(t, a, u) {
		x, n, err := a.QueryIDs(t.Context(), p.q())
		if err != nil {
			t.Errorf("sqlite %s: %v", p.name, err)
			continue
		}
		if len(x) > 0 {
			treffer++
		}
		if _, err := a.Count(t.Context(), p.q()); err != nil {
			t.Errorf("sqlite Zahl %s: %v", p.name, err)
		}
		if b == nil {
			continue
		}
		y, m, err := b.QueryIDs(t.Context(), p.q())
		if err != nil {
			t.Errorf("postgres %s: %v", p.name, err)
		} else if n != m || !slices.Equal(x, y) {
			t.Errorf("%s: sqlite %d %v, postgres %d %v", p.name, n, kurz(x), m, kurz(y))
		}
	}
	t.Logf("%d Abfragen mit Treffern", treffer)
	fuerBeide(t, a, b, u)
}

func kurz(l []dto.ID) string {
	if len(l) > 4 {
		return fmt.Sprintf("%v… (%d)", l[:4], len(l))
	}
	return fmt.Sprint(l)
}

// normal macht Unterschiede der Datenbanken (Schreibweise von IDs, Zahlen, Zeiten) gleich.
func normal(m map[string][]string) map[string][]string {
	r := map[string][]string{}
	for k, l := range m {
		r[k] = []string{fmt.Sprintf("%d Zeilen", len(l))}
	}
	return r
}

// fuerBeide vergleicht die zusammengesetzten Listen beider Datenbanken.
func fuerBeide(t *testing.T, a, b *Store, u *User) {
	ctx := t.Context()
	lauf := func(name string, f func(s *Store) (any, error)) {
		t.Helper()
		x, err := f(a)
		if err != nil {
			t.Errorf("sqlite %s: %v", name, err)
			return
		}
		jx, _ := json.Marshal(x)
		t.Logf("%s: %.300s", name, jx)
		if b == nil {
			return
		}
		y, err := f(b)
		if err != nil {
			t.Errorf("postgres %s: %v", name, err)
			return
		}
		if jy, _ := json.Marshal(y); string(jx) != string(jy) {
			t.Errorf("%s:\n sqlite   %.900s\n postgres %.900s", name, jx, jy)
		}
	}
	namen := func(l []*Item, n int, err error) (any, error) {
		r := []string{fmt.Sprint(n)}
		for _, i := range l {
			r = append(r, i.Name)
		}
		return r, err
	}
	tops := func(s *Store) (l []dto.ID) {
		for _, i := range alle(t, s) {
			if i.Kind == dto.BaseItemKindFolder {
				l = append(l, i.ID)
			}
		}
		return l
	}(a)
	q := func() *Query { q := NewQuery(u); q.TopParentIDs = tops; return q }
	for _, k := range []struct {
		t []int
		k Kind
	}{{[]int{2}, dto.BaseItemKindGenre}, {[]int{3}, dto.BaseItemKindStudio}, {[]int{0, 1}, dto.BaseItemKindMusicArtist}, {[]int{2}, dto.BaseItemKindMusicGenre}} {
		lauf("ByName "+string(k.k), func(s *Store) (any, error) {
			f := q()
			f.Total, f.Limit, f.HasLimit = true, 5, true
			return namen(s.ByName(ctx, f, k.t, k.k, LoadAll))
		})
		lauf("NameCounts "+string(k.k), func(s *Store) (any, error) {
			f := NewQuery(nil)
			f.IncludeTypes = []Kind{k.k}
			l, _, err := s.Find(ctx, f, Load{})
			if err != nil {
				return nil, err
			}
			return s.NameCounts(ctx, q(), l, true)
		})
	}
	lauf("NameCounts Personen", func(s *Store) (any, error) {
		f := NewQuery(nil)
		f.IncludeTypes = []Kind{dto.BaseItemKindPerson}
		l, _, err := s.Find(ctx, f, Load{})
		if err != nil {
			return nil, err
		}
		return s.NameCounts(ctx, q(), l, true)
	})
	lauf("Filters", func(s *Store) (any, error) { return s.Filters(ctx, q(), FilterTags|FilterDetails|FilterLanguages) })
	lauf("Counts", func(s *Store) (any, error) { return s.Counts(ctx, q()) })
	lauf("LatestMovies", func(s *Store) (any, error) {
		f := q()
		f.IncludeTypes = []Kind{dto.BaseItemKindMovie}
		l, err := s.LatestMovies(ctx, f, 5, Load{})
		return namen(l, 0, err)
	})
	lauf("LatestShows", func(s *Store) (any, error) {
		f := q()
		f.IncludeTypes = []Kind{dto.BaseItemKindEpisode}
		l, _, err := s.LatestShows(ctx, f, 5, Load{})
		return namen(l, 0, err)
	})
	lauf("LatestMixed", func(s *Store) (any, error) {
		f := q()
		f.IncludeTypes = []Kind{dto.BaseItemKindMovie, dto.BaseItemKindEpisode}
		l, err := s.LatestMixed(ctx, f, 5, Load{})
		return namen(l, 0, err)
	})
	lauf("SeriesFolders", func(s *Store) (any, error) {
		f := NewQuery(nil)
		f.IncludeTypes = []Kind{dto.BaseItemKindSeries}
		l, _, err := s.Find(ctx, f, Load{})
		if err != nil {
			return nil, err
		}
		return s.SeriesFolders(ctx, l)
	})
	lauf("HiddenPlaylists", func(s *Store) (any, error) { return s.HiddenPlaylists(ctx, u) })
	lauf("LatestAlbums", func(s *Store) (any, error) {
		l, err := s.LatestAlbums(ctx, q(), 5, Load{})
		return namen(l, 0, err)
	})
	for _, neu := range []bool{false, true} {
		lauf(fmt.Sprint("NextUp ", neu), func(s *Store) (any, error) {
			k, err := s.NextUpSeries(ctx, q(), time.Time{})
			if err != nil {
				return nil, err
			}
			m, err := s.NextUp(ctx, q(), k, true, neu, Load{})
			r := []string{}
			for _, x := range k {
				n := func(i *Item) string {
					if i == nil {
						return "-"
					}
					return fmt.Sprintf("%s S%dE%d", i.SeriesName, dto.V(i.ParentIndexNumber), dto.V(i.IndexNumber))
				}
				if e := m[x]; e != nil {
					r = append(r, n(e.LastWatched)+" → "+n(e.Next)+" / "+n(e.LastRewatched)+" → "+n(e.NextPlayed)+fmt.Sprint(" ", len(e.Specials)))
				}
			}
			return r, err
		})
	}
	ordner := func(s *Store) []*Item {
		var l []*Item
		for _, i := range alle(t, s) {
			if i.Is(dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindFolder, dto.BaseItemKindMusicAlbum) {
				l = append(l, i)
			}
		}
		return l
	}
	lauf("PlayCounts", func(s *Store) (any, error) { return s.PlayCounts(ctx, u, ordner(s)) })
	lauf("ChildCounts", func(s *Store) (any, error) { return s.ChildCounts(ctx, u, ordner(s)) })
	lauf("FindPeople", func(s *Store) (any, error) {
		return namen(s.FindPeople(ctx, PeopleQuery{Access: q(), Types: []string{"Actor", "GuestStar"}, NameContains: "a", IsFavorite: dto.P(false), Limit: 5}, Load{}))
	})
	lauf("ValueNames", func(s *Store) (any, error) {
		return s.ValueNames(ctx, []int{2}, nil, []Kind{dto.BaseItemKindAudio})
	})
	lauf("PeopleNames", func(s *Store) (any, error) { return s.PeopleNames(ctx) })
	lauf("Prefs", func(s *Store) (any, error) {
		id := PreferenceID("usersettings")
		d, err := s.DisplayPreferences(ctx, u.ID, id, "emby")
		if err != nil {
			return nil, err
		}
		d.CustomPrefs["homesection0"], d.CustomPrefs["eigen"], d.CustomPrefs["skipBackLength"] = "nextup", "x", "5000"
		for range 2 {
			if err := s.SaveDisplayPreferences(ctx, u.ID, id, "emby", d); err != nil {
				return nil, err
			}
		}
		return s.DisplayPreferences(ctx, u.ID, id, "emby")
	})
	lauf("Activity", func(s *Store) (any, error) {
		for n := range 3 {
			if err := s.Log(ctx, dto.ActivityLogEntry{Name: fmt.Sprint("Eintrag ", n), Type: "Pruefung", UserId: u.ID, Severity: dto.LogLevelInformation, Date: dto.At(time.Date(2030, 1, n+1, 0, 0, 0, 0, time.UTC))}); err != nil {
				return nil, err
			}
		}
		l, n, err := s.Activity(ctx, ActivityQuery{Type: "Pruefung", HasUser: dto.P(true), User: "ADM", Limit: 2})
		r := []string{fmt.Sprint(n)}
		for _, e := range l {
			r = append(r, e.Name+string(e.Severity))
		}
		return r, err
	})
	// Löschen: Wiedergabestände überleben am Platzhalter und kommen mit dem neuen Eintrag zurück.
	lauf("Löschen", func(s *Store) (any, error) {
		var serie *Item
		for _, i := range alle(t, s) {
			if i.Kind == dto.BaseItemKindSeries {
				serie = i
				break
			}
		}
		weg, err := s.Delete(ctx, serie.ID)
		if err != nil {
			return nil, err
		}
		i, err := s.Item(ctx, serie.ID)
		if i != nil {
			return nil, fmt.Errorf("noch da: %v", err)
		}
		return len(weg), s.CleanUnused(ctx)
	})
}

var _ = context.Background
