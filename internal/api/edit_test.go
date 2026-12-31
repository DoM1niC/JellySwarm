package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/online"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// editEnv ist ein vollständiger Server mit den Daten des Vergleichs, aber ohne Anbieter aus dem Netz.
type editEnv struct {
	*App
	t   *testing.T
	h   *httptest.Server
	ids map[string]string
	dir string
}

// Anmeldungen aus der Aufnahme; kind sieht nur einen Teil, gast darf nichts verwalten.
const (
	boss  = "x9"
	child = "x10"
	guest = "x11"
)

func editServer(t *testing.T) *editEnv {
	t.Helper()
	e := &editEnv{t: t, dir: t.TempDir()}
	e.ids = auspacken(t, e.dir).IDs
	p, err := config.NewPaths(e.dir, filepath.Join(e.dir, "config"), filepath.Join(e.dir, "cache"), filepath.Join(e.dir, "log"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if e.App, err = Build(t.Context(), Options{Paths: p, Log: slog.New(slog.DiscardHandler)}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.App.Close)
	e.Library.Online = &online.Set{}
	e.h = httptest.NewServer(e.Server)
	t.Cleanup(e.h.Close)
	return e
}

func (e *editEnv) do(status int, method, path, tok string, body any, to ...any) string {
	e.t.Helper()
	text, ok := body.(string)
	if !ok && body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		text = string(b)
	}
	st, _, b := call(e.t, e.h, method, path, tok, text)
	if st != status {
		e.t.Fatalf("%s %s: %d statt %d: %s", method, path, st, status, b)
	}
	for _, x := range to {
		if err := json.Unmarshal(b, x); err != nil {
			e.t.Fatalf("%s %s: %v: %s", method, path, err, b)
		}
	}
	return string(b)
}

func (e *editEnv) item(id string) *store.Item { e.t.Helper(); return itemOf(e.t, e.Server, id) }

func (e *editEnv) save(items ...*store.Item) {
	e.t.Helper()
	if err := e.Store.Save(e.t.Context(), items...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *editEnv) wait(what string, ok func() bool) {
	e.t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			e.t.Fatal(what, "kam nicht")
		}
	}
}

func equal[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if g, w := fmt.Sprintf("%v", got), fmt.Sprintf("%v", want); g != w {
		t.Errorf("%s: %s statt %s", what, g, w)
	}
}

func TestEditOperations(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	for _, op := range strings.Fields(`RefreshItem RefreshLibrary GetPhysicalPaths DeleteItem DeleteItems PostUpdatedMedia PostAddedMovies PostUpdatedMovies PostAddedSeries
		PostUpdatedSeries MergeVersions DeleteAlternateSources UpdateItem GetMetadataEditorInfo UpdateItemContentType GetExternalIdInfos GetMovieRemoteSearchResults
		GetTrailerRemoteSearchResults GetMusicVideoRemoteSearchResults GetSeriesRemoteSearchResults GetBoxSetRemoteSearchResults GetMusicArtistRemoteSearchResults
		GetMusicAlbumRemoteSearchResults GetPersonRemoteSearchResults GetBookRemoteSearchResults ApplySearchCriteria GetRemoteImages GetRemoteImageProviders DownloadRemoteImage
		GetVirtualFolders AddVirtualFolder RemoveVirtualFolder RenameVirtualFolder AddMediaPath UpdateMediaPath RemoveMediaPath UpdateLibraryOptions GetLibraryOptionsInfo
		CreateCollection AddToCollection RemoveFromCollection CreatePlaylist UpdatePlaylist GetPlaylist GetPlaylistUsers GetPlaylistUser UpdatePlaylistUser RemoveUserFromPlaylist
		AddItemToPlaylist MoveItem RemoveItemFromPlaylist GetPlaylistItems`) {
		if s.ops[op] == nil {
			t.Error(op, "fehlt")
		}
	}
}

func golden(t *testing.T, name string, to any) {
	t.Helper()
	b, err := os.ReadFile("testdata/edit/" + name)
	if err == nil {
		err = json.Unmarshal(b, to)
	}
	if err != nil {
		t.Fatal(name, err)
	}
}

// Ein echter Jellyfin 12.4 bietet dieselbe Auswahl; zusätzliche Anbieter sind bei neuen Bibliotheken aus. TheTVDB schaltet auch das Original an,
// sobald die Erweiterung da ist.
func TestLibraryOptionsInfo(t *testing.T) {
	t.Parallel()
	e := editServer(t)
	e.Library.Online = online.New(online.Config{}) // nur für die Namen, gefragt wird niemand
	for _, typ := range []string{"books", "boxsets", "homevideos", "mixed", "movies", "music", "musicvideos", "tvshows"} {
		var want, got dto.LibraryOptionsResultDto
		golden(t, "libopts_"+typ+".json", &want)
		q := "?isNewLibrary=true&libraryContentType=" + typ
		if typ == "mixed" {
			q = "?isNewLibrary=true"
		}
		e.do(200, "GET", "/Libraries/AvailableOptions"+q, boss, nil, &got)
		infos := func(where string, want, got []dto.LibraryOptionInfoDto) {
			var kept []dto.LibraryOptionInfoDto
			for _, x := range got {
				if slices.ContainsFunc(want, func(w dto.LibraryOptionInfoDto) bool { return w.Name == x.Name }) {
					kept = append(kept, x)
				} else if x.DefaultEnabled && x.Name != "TheTVDB" {
					t.Errorf("%s %s: %s ist zusätzlich und an", typ, where, x.Name)
				}
			}
			slices.SortFunc(kept, func(a, b dto.LibraryOptionInfoDto) int { return cmp.Compare(a.Name, b.Name) })
			want = slices.Clone(want)
			slices.SortFunc(want, func(a, b dto.LibraryOptionInfoDto) int { return cmp.Compare(a.Name, b.Name) })
			equal(t, typ+" "+where, kept, want)
		}
		infos("Speicherer", want.MetadataSavers, got.MetadataSavers)
		infos("Leser", want.MetadataReaders, got.MetadataReaders)
		if len(got.TypeOptions) != len(want.TypeOptions) {
			t.Errorf("%s: %d Arten statt %d", typ, len(got.TypeOptions), len(want.TypeOptions))
			continue
		}
		for n, w := range want.TypeOptions {
			g := got.TypeOptions[n]
			equal(t, typ+" Art", g.Type, w.Type)
			infos(w.Type+" Metadaten", w.MetadataFetchers, g.MetadataFetchers)
			infos(w.Type+" Bilder", w.ImageFetchers, g.ImageFetchers)
			infos(w.Type+" Ähnliche", w.SimilarItemProviders, g.SimilarItemProviders)
			for _, x := range w.SupportedImageTypes {
				if !slices.Contains(g.SupportedImageTypes, x) {
					t.Errorf("%s %s: Bildart %s fehlt", typ, w.Type, x)
				}
			}
			equal(t, typ+" "+w.Type+" Bildvorgaben", g.DefaultImageOptions, w.DefaultImageOptions)
		}
	}
}

func TestExternalIDs(t *testing.T) {
	t.Parallel()
	text := func(x dto.ExternalIdInfo) string { return fmt.Sprint(x.Name, "/", x.Key, "/", dto.V(x.Type)) }
	for _, k := range []string{"Audio", "Episode", "Folder", "Movie", "MusicAlbum", "MusicArtist", "Person", "Season", "Series"} {
		var want []dto.ExternalIdInfo
		golden(t, "ext_"+k+".json", &want)
		var w, g []string
		for _, x := range want {
			w = append(w, text(x))
		}
		for _, x := range externalIDs(&store.Item{Kind: store.Kind(k)}) {
			if slices.Contains(w, text(x)) {
				g = append(g, text(x))
			} else if !slices.Contains([]string{"AniList", "TheTVDB", "TVmaze"}, x.Name) {
				t.Error(k, "zu viel:", text(x))
			}
		}
		equal(t, k, g, w)
	}
}

func q(pairs ...string) string {
	v := url.Values{}
	for n := 0; n < len(pairs); n += 2 {
		v.Add(pairs[n], pairs[n+1])
	}
	return "?" + v.Encode()
}

const folders = "/Library/VirtualFolders"

func (e *editEnv) libraryInfo(name string) *dto.VirtualFolderInfo {
	e.t.Helper()
	var l []dto.VirtualFolderInfo
	e.do(200, "GET", folders, boss, nil, &l)
	for n := range l {
		if l[n].Name == name {
			return &l[n]
		}
	}
	return nil
}

// Nach LibraryStructureControllerTests.cs und MediaStructureControllerTests.cs.
func TestLibraryStructure(t *testing.T) {
	t.Parallel()
	e := editServer(t)
	one, two := filepath.Join(e.dir, "medien", "eins"), filepath.Join(e.dir, "medien", "zwei")
	for _, f := range []string{filepath.Join(one, "Alpha (2001)", "Alpha (2001).mkv"), filepath.Join(two, "Beta (2002)", "Beta (2002).mkv")} {
		if err := config.WriteFile(f, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"", " ", " vorn", "hinten "} {
		e.do(400, "POST", folders+q("name", name), boss, "{}")
	}
	e.do(403, "POST", folders+q("name", "x"), guest, "{}")
	e.do(401, "POST", folders+q("name", "x"), "", "{}")
	e.do(400, "POST", folders+q("name", "x", "collectionType", "quatsch"), boss, "{}")
	if e.libraryInfo("x") != nil {
		t.Error("trotz Fehler angelegt")
	}
	e.do(400, "POST", folders+q("name", "../x"), boss, "{}")
	e.do(204, "POST", folders+q("name", "AC/DC"), boss, "{}")
	e.do(204, "DELETE", folders+q("name", "AC DC"), boss, nil)

	e.do(204, "POST", folders+q("name", "Neu", "collectionType", "movies", "refreshLibrary", "true"), boss,
		map[string]any{"LibraryOptions": map[string]any{"Enabled": true, "PathInfos": []any{map[string]string{"Path": one}}}})
	x := e.libraryInfo("Neu")
	if x == nil || x.ItemId == "" || dto.V(x.CollectionType) != dto.CollectionTypeOptionsMovies || !slices.Equal(x.Locations, []string{one}) {
		t.Fatalf("angelegt: %+v", x)
	}
	film := func(dir, name string) bool {
		l, err := e.Store.ByPath(t.Context(), filepath.Join(dir, name, name+".mkv"), store.Load{})
		if err != nil {
			t.Fatal(err)
		}
		return len(l) == 1
	}
	e.wait("eingelesener Film", func() bool { return film(one, "Alpha (2001)") })
	e.wait("Ende des Scans", func() bool { return !e.Library.Scanning() })
	e.do(409, "POST", folders+"/Name"+q("name", "Neu", "newName", "Filme"), boss, nil)

	// Weitere Ordner.
	e.do(404, "POST", folders+"/Paths", boss, map[string]string{"Name": "Neu", "Path": filepath.Join(e.dir, "gibtsnicht")})
	e.do(404, "POST", folders+"/Paths", boss, map[string]string{"Name": "gibtsnicht", "Path": two})
	e.do(204, "POST", folders+"/Paths"+q("refreshLibrary", "true"), boss, map[string]any{"Name": "Neu", "PathInfo": map[string]string{"Path": two}})
	equal(t, "Ordner", len(e.libraryInfo("Neu").Locations), 2)
	e.wait("zweiter Film", func() bool { return film(two, "Beta (2002)") })
	e.wait("Ende des Scans", func() bool { return !e.Library.Scanning() })
	e.do(400, "POST", folders+"/Paths/Update", boss, map[string]any{"Name": " ", "PathInfo": map[string]string{"Path": "test"}})
	e.do(204, "POST", folders+"/Paths/Update", boss, map[string]any{"Name": "Neu", "PathInfo": map[string]string{"Path": two}})
	e.do(400, "DELETE", folders+"/Paths"+q("name", " "), boss, nil)
	e.do(404, "DELETE", folders+"/Paths"+q("name", "gibtsnicht", "path", "x"), boss, nil)
	e.do(204, "DELETE", folders+"/Paths"+q("name", "Neu", "path", two), boss, nil)
	equal(t, "Ordner danach", e.libraryInfo("Neu").Locations, []string{one})

	// Einstellungen.
	e.do(404, "POST", folders+"/LibraryOptions", boss, map[string]any{"Id": dto.NewID().String(), "LibraryOptions": map[string]any{}})
	o := x.LibraryOptions
	o.PreferredMetadataLanguage, o.PathInfos = "fr", []dto.MediaPathInfo{{Path: one}}
	e.do(204, "POST", folders+"/LibraryOptions", boss, map[string]any{"Id": x.ItemId, "LibraryOptions": o})
	equal(t, "Sprache", e.libraryInfo("Neu").LibraryOptions.PreferredMetadataLanguage, "fr")

	// Umbenennen und Löschen lassen niemanden aus dem Ordner heraus.
	e.do(400, "POST", folders+"/Name"+q("name", " ", "newName", "test"), boss, nil)
	e.do(400, "POST", folders+"/Name"+q("name", "Neu", "newName", " "), boss, nil)
	e.do(404, "POST", folders+"/Name"+q("name", "gibtsnicht", "newName", "test"), boss, nil)
	for _, n := range []string{"..", "../..", ".", "test/../..", "/var/lib/jellyfin/data"} {
		e.do(400, "POST", folders+"/Name"+q("name", "Neu", "newName", n), boss, nil)
		e.do(404, "DELETE", folders+q("name", n), boss, nil)
		if n != "." {
			e.do(404, "POST", folders+"/Name"+q("name", n, "newName", "test"), boss, nil)
		}
	}
	e.do(404, "DELETE", folders+q("name", "gibtsnicht"), boss, nil)
	if _, err := os.Stat(e.Config.Paths.Libraries()); err != nil || e.libraryInfo("Filme") == nil {
		t.Fatal("andere Bibliotheken beschädigt", err)
	}
	e.do(204, "DELETE", folders+q("name", "Neu"), boss, nil)
	if e.libraryInfo("Neu") != nil {
		t.Error("nicht gelöscht")
	}
	if _, err := os.Stat(filepath.Join(one, "Alpha (2001)", "Alpha (2001).mkv")); err != nil {
		t.Error("Medien gelöscht", err)
	}
}

// RenameLibrary_UserHasLibraryPreferences_RemapsLibraryId, RenameLibrary_CapitalizationOnly_…
func TestRenameLibrary(t *testing.T) {
	t.Parallel()
	for _, to := range []string{"Neuer Name", "ALTER NAME"} {
		t.Run(to, func(t *testing.T) {
			t.Parallel()
			e := editServer(t)
			e.do(204, "POST", folders+q("name", "Alter Name", "collectionType", "movies"), boss, "{}")
			u, err := e.Store.User(t.Context(), e.userID("kind"))
			if err != nil {
				t.Fatal(err)
			}
			id := func(name string) dto.ID {
				return library.ItemID(e.Config, dto.BaseItemKindCollectionFolder, filepath.Join(e.Config.Paths.Libraries(), name))
			}
			shadow := func(name string) dto.ID {
				return library.ItemID(e.Config, dto.BaseItemKindUserView, "38_namedview_"+name+id(name).Dashed()+"movies")
			}
			view := func(name string) dto.ID {
				return library.ItemID(e.Config, dto.BaseItemKindUserView, "38_namedview_"+u.ID.String()+id(name).String()+"movies")
			}
			const from = "Alter Name"
			old, neu, other := id(from), id(to), dto.NewID()
			p, k := &u.Policy, &u.Config
			p.EnableAllFolders, p.EnabledFolders, p.BlockedMediaFolders, p.BlockedTags = false, []dto.ID{other, old, neu}, []dto.ID{old}, []string{"keep"}
			p.EnableContentDeletionFromFolders = []string{old.String(), other.String()}
			k.LatestItemsExcludes, k.GroupedFolders = []dto.ID{old}, []dto.ID{old}
			k.MyMediaExcludes, k.OrderedViews = []dto.ID{other, old, shadow(from)}, []dto.ID{other, view(from), shadow(from), old}
			if err := e.Store.SaveUser(t.Context(), u); err != nil {
				t.Fatal(err)
			}
			e.do(204, "POST", folders+"/Name"+q("name", from, "newName", to), boss, nil)
			if e.libraryInfo(from) != nil || e.libraryInfo(to) == nil {
				t.Fatal("nicht umbenannt")
			}
			if u, err = e.Store.User(t.Context(), u.ID); err != nil {
				t.Fatal(err)
			}
			p, k = &u.Policy, &u.Config
			equal(t, "EnabledFolders", p.EnabledFolders, []dto.ID{other, neu})
			equal(t, "BlockedMediaFolders", p.BlockedMediaFolders, []dto.ID{neu})
			equal(t, "Löschen", p.EnableContentDeletionFromFolders, []string{neu.String(), other.String()})
			equal(t, "LatestItemsExcludes", k.LatestItemsExcludes, dto.List[dto.ID]{neu})
			equal(t, "GroupedFolders", k.GroupedFolders, dto.List[dto.ID]{neu})
			equal(t, "MyMediaExcludes", k.MyMediaExcludes, dto.List[dto.ID]{other, neu, shadow(to)})
			equal(t, "OrderedViews", k.OrderedViews, dto.List[dto.ID]{other, view(to), shadow(to), neu})
			equal(t, "BlockedTags", p.BlockedTags, []string{"keep"})
		})
	}
}

func (e *editEnv) userID(name string) dto.ID {
	e.t.Helper()
	l, err := e.Store.Users(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	for _, u := range l {
		if u.Name == name {
			return u.ID
		}
	}
	e.t.Fatal(name, "fehlt")
	return dto.ID{}
}

// Nach ItemUpdateControllerTests.cs.
func TestUpdateItem(t *testing.T) {
	t.Parallel()
	e := editServer(t)
	path := "/Items/" + e.ids["heat"]
	before := e.item(e.ids["heat"])
	e.do(204, "POST", path, boss, map[string]any{"Name": "Heat", "Tags": []string{" neu-1 ", "neu-2", "NEU-1"}})
	i := e.item(e.ids["heat"])
	equal(t, "Schlagworte", i.Tags, []string{"neu-1", "neu-2"})
	equal(t, "Fehlende Listen bleiben", []any{i.Genres, i.ProviderIDs, i.Studios[:2]}, []any{before.Genres, before.ProviderIDs, before.Studios[:2]})
	equal(t, "Rest geleert", []any{i.Overview, i.CommunityRating, i.IsLocked}, []any{"", (*float64)(nil), false})
	if i.RunTimeTicks == nil || *i.RunTimeTicks != *before.RunTimeTicks || i.Path != before.Path || !i.DateCreated.Equal(before.DateCreated.Time) {
		t.Error("Angaben aus der Datei geändert")
	}

	// Was die Oberfläche lädt, schickt sie vollständig zurück.
	var d map[string]any
	e.do(200, "GET", path, boss, nil, &d)
	d["Name"], d["Genres"], d["Studios"] = "Hitze", []string{"Krimi", "krimi", "Drama"}, []any{map[string]string{"Name": "Studio X"}}
	d["ProviderIds"], d["LockData"], d["LockedFields"] = map[string]string{"Imdb": "tt0113277", "Tmdb": " "}, true, []string{"Genres"}
	d["PremiereDate"], d["OfficialRating"], d["ProductionYear"] = "1995-12-15T00:00:00.0000000Z", "FSK-16", 1995
	d["People"] = []any{map[string]any{"Name": "Neue Person", "Type": "Actor", "Role": "R"}}
	e.do(204, "POST", path, boss, d)
	i = e.item(e.ids["heat"])
	equal(t, "Angaben", []any{i.Name, i.Genres, i.Studios, i.ProviderIDs, i.IsLocked, i.LockedFields, i.OfficialRating, dto.V(i.InheritedParentalRating), i.SortName},
		[]any{"Hitze", []string{"Krimi", "Drama"}, []string{"Studio X"}, map[string]string{"Imdb": "tt0113277"}, true, []dto.MetadataField{dto.MetadataFieldGenres}, "FSK-16", 16, "hitze"})
	m, err := e.Store.People(t.Context(), i.ID)
	if l := m[i.ID]; err != nil || len(l) != 1 || l[0].Name != "Neue Person" || l[0].Role != "R" {
		t.Error("Mitwirkende:", l, err)
	}
	e.do(403, "POST", path, guest, d)
	e.do(404, "POST", "/Items/"+e.ids["gibtsnicht"], boss, d)
	e.do(400, "POST", path, boss, `{"Name":`)
}

func TestUpdateItemPropagation(t *testing.T) {
	t.Parallel()
	e := editServer(t)
	series, season := e.item(e.ids["bb"]), e.item(e.ids["bb1"])
	l, err := e.Store.Descendants(t.Context(), season.ID, store.LoadAll, dto.BaseItemKindEpisode)
	if err != nil || len(l) < 2 {
		t.Fatal(len(l), err)
	}
	follows, own := l[0], l[1]
	reset := func() {
		for _, i := range []*store.Item{series, season, follows, own} {
			i.OfficialRating, i.CustomRating, i.LockedFields, i.Tags, i.IsLocked = "TV-PG", "", nil, []string{"alt"}, false
		}
		own.OfficialRating = "TV-14"
		e.save(series, season, follows, own)
	}
	ratings := func() (r []string) {
		for _, i := range []*store.Item{season, follows, own} {
			x := e.item(i.ID.String())
			r = append(r, x.OfficialRating+"|"+x.CustomRating)
		}
		return r
	}
	send := func(i *store.Item, change map[string]any) {
		t.Helper()
		change["Name"] = i.Name
		e.do(204, "POST", "/Items/"+i.ID.String(), boss, change)
	}
	reset()
	send(series, map[string]any{"OfficialRating": "TV-PG", "Overview": "neu"})
	equal(t, "unverändert", ratings(), []string{"TV-PG|", "TV-PG|", "TV-14|"})
	send(series, map[string]any{"OfficialRating": "TV-MA"})
	equal(t, "Serie", ratings(), []string{"TV-MA|", "TV-MA|", "TV-14|"})
	reset()
	follows.OfficialRating = ""
	e.save(follows)
	send(season, map[string]any{"OfficialRating": "TV-MA"})
	equal(t, "Staffel, Folge ohne eigene", ratings(), []string{"TV-MA|", "TV-MA|", "TV-14|"})
	reset()
	follows.LockedFields, own.CustomRating = []dto.MetadataField{dto.MetadataFieldOfficialRating}, "TV-Y"
	e.save(follows, own)
	send(series, map[string]any{"OfficialRating": "TV-MA", "CustomRating": "XXX"})
	equal(t, "gesperrt und eigene Freigabe", ratings(), []string{"TV-MA|XXX", "TV-PG|XXX", "TV-14|TV-Y"})
	reset()
	own.Tags = []string{"eigen", "alt"}
	e.save(own)
	send(series, map[string]any{"OfficialRating": "TV-PG", "Tags": []string{"frisch"}, "LockData": true})
	x, y := e.item(follows.ID.String()), e.item(own.ID.String())
	equal(t, "Schlagworte und Sperre", []any{x.Tags, y.Tags, x.IsLocked, y.IsLocked}, []any{[]string{"frisch"}, []string{"eigen", "frisch"}, true, true})
	e.do(204, "POST", "/Items/"+series.ID.String(), boss, map[string]any{"Name": "Anderer Name"})
	equal(t, "Serienname", e.item(own.ID.String()).SeriesName, "Anderer Name")
}

func TestContentType(t *testing.T) {
	t.Parallel()
	e := editServer(t)
	path := "/Items/" + e.ids["heat"] + "/ContentType"
	e.do(400, "POST", path+"?contentType=quatsch", boss, nil)
	e.do(204, "POST", path+"?contentType=tvshows", boss, nil)
	l := e.Config.Server().ContentTypes
	if len(l) != 1 || l[0].Value != "tvshows" || l[0].Name != filepath.Dir(e.item(e.ids["heat"]).Path) {
		t.Errorf("gespeichert: %+v", l)
	}
	e.do(204, "POST", path, boss, nil)
	equal(t, "zurückgenommen", len(e.Config.Server().ContentTypes), 0)
}

// LibraryControllerTests.cs und Rechte zum Löschen.
func TestDeleteItems(t *testing.T) {
	t.Parallel()
	e := editServer(t)
	unknown := "/Items/" + e.ids["gibtsnicht"]
	e.do(401, "DELETE", unknown, "", nil)
	e.do(404, "DELETE", unknown, boss, nil)
	dir := filepath.Join(e.dir, "medien")
	names := []string{"Alpha (2001)", "Beta (2002)", "Gamma (2003)"}
	for _, n := range names {
		if err := errors.Join(config.WriteFile(filepath.Join(dir, n, n+".mkv"), []byte("x")), config.WriteFile(filepath.Join(dir, n, n+".nfo"), []byte("<movie/>"))); err != nil {
			t.Fatal(err)
		}
	}
	e.do(204, "POST", folders+q("name", "Neu", "collectionType", "movies", "paths", dir, "refreshLibrary", "true"), boss, nil)
	id := func(n string) string {
		l, err := e.Store.ByPath(t.Context(), filepath.Join(dir, n, n+".mkv"), store.Load{})
		if err != nil {
			t.Fatal(err)
		}
		if len(l) == 0 {
			return ""
		}
		return l[0].ID.String()
	}
	e.wait("Filme", func() bool { return id(names[2]) != "" && !e.Library.Scanning() })
	a, b := id(names[0]), id(names[1])
	if text := e.do(401, "DELETE", "/Items/"+a, guest, nil); text != `"Unauthorized access"` {
		t.Errorf("Antwort: %q", text)
	}
	e.do(404, "DELETE", "/Items?ids="+a+","+e.ids["gibtsnicht"], boss, nil)
	if id(names[0]) != a {
		t.Fatal("trotz Fehler gelöscht")
	}
	e.do(204, "DELETE", "/Items?ids="+a+","+b, boss, nil)
	for n, name := range names {
		_, err := os.Stat(filepath.Join(dir, name))
		if gone := os.IsNotExist(err); gone != (n < 2) || (id(name) == "") != (n < 2) {
			t.Errorf("%s: weg %v", name, gone)
		}
	}
	info := e.libraryInfo("Neu")
	if st, _, _ := call(t, e.h, "DELETE", "/Items/"+info.ItemId, boss, ""); st != 401 && st != 403 {
		t.Error("Bibliothek lässt sich als Eintrag löschen:", st)
	}
}

func TestMediaReports(t *testing.T) {
	t.Parallel()
	e := editServer(t)
	e.do(204, "POST", "/Library/Media/Updated", guest, `{"Updates":[{"Path":"/medien/Filme/Neu","UpdateType":"Created"}]}`)
	e.do(400, "POST", "/Library/Media/Updated", guest, `{"Updates":[{"UpdateType":"Created"}]}`)
	e.do(204, "POST", "/Library/Movies/Updated?tmdbId=949", guest, nil)
	e.do(204, "POST", "/Library/Series/Added?tvdbId=81189", guest, nil)
	e.do(204, "POST", "/Library/Series/Updated", guest, nil)
}

func TestMergeVersionsAPI(t *testing.T) {
	t.Parallel()
	e := editServer(t)
	a, b := e.ids["heat"], e.ids["matrix"]
	e.do(400, "POST", "/Videos/MergeVersions?ids="+a, boss, nil)
	e.do(400, "POST", "/Videos/MergeVersions?ids="+a+","+e.ids["lied"], boss, nil)
	e.do(204, "POST", "/Videos/MergeVersions?ids="+a+","+b, boss, nil)
	x, y := e.item(a), e.item(b)
	if x.PrimaryVersionID.IsEmpty() == y.PrimaryVersionID.IsEmpty() {
		t.Fatalf("Hauptfassung: %v, %v", x.PrimaryVersionID, y.PrimaryVersionID)
	}
	var d dto.BaseItemDto
	e.do(200, "GET", "/Items/"+a, boss, nil, &d)
	equal(t, "Fassungen", dto.V(d.MediaSourceCount), 2)
	e.do(204, "DELETE", "/Videos/"+a+"/AlternateSources", boss, nil)
	if x, y = e.item(a), e.item(b); !x.PrimaryVersionID.IsEmpty() || !y.PrimaryVersionID.IsEmpty() {
		t.Error("nicht getrennt")
	}
	e.do(404, "DELETE", "/Videos/"+e.ids["lied"]+"/AlternateSources", boss, nil)
}

func TestCollectionAPI(t *testing.T) {
	t.Parallel()
	e := editServer(t)
	var r struct{ Id dto.ID }
	e.do(400, "POST", "/Collections", boss, nil)
	e.do(400, "POST", "/Collections"+q("name", "Reihe", "ids", e.ids["gibtsnicht"]), boss, nil)
	e.do(403, "POST", "/Collections"+q("name", "Reihe"), child, nil)
	e.do(200, "POST", "/Collections"+q("name", "Reihe", "ids", e.ids["heat"]), boss, nil, &r)
	links := func() (l []string) {
		for _, x := range e.item(r.Id.String()).Links {
			l = append(l, x.ItemID.String())
		}
		return l
	}
	path := "/Collections/" + r.Id.String() + "/Items?ids="
	e.do(204, "POST", path+e.ids["matrix"]+","+e.ids["heat"], boss, nil)
	equal(t, "ergänzt", links(), []string{e.ids["heat"], e.ids["matrix"]})
	e.do(400, "POST", path+e.ids["gibtsnicht"], boss, nil)
	e.do(204, "DELETE", path+e.ids["heat"], boss, nil)
	equal(t, "entfernt", links(), []string{e.ids["matrix"]})
	e.do(400, "POST", "/Collections/"+e.ids["heat"]+"/Items?ids="+e.ids["matrix"], boss, nil)
	e.do(400, "DELETE", "/Collections/"+e.ids["gibtsnicht"]+"/Items?ids="+e.ids["matrix"], boss, nil)
}

func TestPlaylistAPI(t *testing.T) {
	t.Parallel()
	e := editServer(t)
	kid, visitor := e.userID("kind"), e.userID("gast")
	var made struct{ Id string }
	heat, matrix, song := e.ids["heat"], e.ids["matrix"], e.ids["lied"]
	e.do(400, "POST", "/Playlists", boss, "{}")
	e.do(403, "POST", "/Playlists"+q("name", "x", "userId", e.userID("admin").String()), guest, nil)
	e.do(200, "POST", "/Playlists", boss, map[string]any{"Name": "Meine", "Ids": []string{heat, matrix}, "IsPublic": false}, &made)
	path := "/Playlists/" + made.Id
	entries := func(tok string) (l []string) {
		t.Helper()
		var r struct {
			Items            []struct{ Id, PlaylistItemId string }
			TotalRecordCount int
		}
		e.do(200, "GET", path+"/Items", tok, nil, &r)
		for _, x := range r.Items {
			l = append(l, x.PlaylistItemId)
		}
		equal(t, "Anzahl", r.TotalRecordCount, len(l))
		return l
	}
	equal(t, "angelegt", entries(boss), []string{heat, matrix})
	var page struct {
		Items            []struct{ Id string }
		TotalRecordCount int
	}
	e.do(200, "GET", path+"/Items?startIndex=1&limit=5", boss, nil, &page)
	equal(t, "Seite", []any{len(page.Items), page.Items[0].Id, page.TotalRecordCount}, []any{1, matrix, 2})

	// Fremde sehen eine private Liste nicht.
	for _, tok := range []string{child, guest} {
		if text := e.do(404, "GET", path, tok, nil); !strings.Contains(text, "Playlist not found") {
			t.Error(text)
		}
		e.do(404, "GET", path+"/Items", tok, nil)
		e.do(404, "POST", path+"/Items?ids="+song, tok, nil)
	}
	// Auch Suche und gemischte Listen verraten sie nicht.
	for tok, want := range map[string]bool{boss: true, guest: false, child: false} {
		for _, p := range []string{"/Search/Hints?searchTerm=Meine", "/Items?recursive=true&searchTerm=Meine", "/Items?recursive=true", "/Items?ids=" + made.Id, "/Items?recursive=true&includeItemTypes=Playlist,Movie"} {
			if text := e.do(200, "GET", p, tok, nil); strings.Contains(text, `"Name":"Meine"`) != want {
				t.Errorf("%s: sichtbar %v", p, !want)
			}
		}
	}
	// Eigene Listen löscht jeder selbst, auch ohne das Recht, Medien zu löschen. Fremde nicht, auch wenn er sie sieht.
	var own struct {
		Id        string
		CanDelete bool
	}
	e.do(200, "POST", "/Playlists", guest, map[string]any{"Name": "Vom Gast", "Ids": []string{heat}, "IsPublic": true}, &own)
	for tok, want := range map[string]bool{guest: true, boss: true, child: false} {
		e.do(200, "GET", "/Items/"+own.Id, tok, nil, &own)
		equal(t, "löschbar", own.CanDelete, want)
	}
	e.do(401, "DELETE", "/Items/"+own.Id, child, nil)
	e.do(204, "DELETE", "/Items/"+own.Id, guest, nil)
	e.do(404, "GET", "/Items/"+own.Id, boss, nil)

	// Ansehen dürfen heißt nicht ändern dürfen.
	e.do(204, "POST", path+"/Users/"+visitor.String(), boss, `{"CanEdit":false}`)
	equal(t, "Gast sieht", len(entries(guest)) > 0, true)
	for _, x := range [][2]string{{"POST", "/Items?ids=" + song}, {"DELETE", "/Items?entryIds=" + heat}, {"POST", "/Items/" + heat + "/Move/1"}, {"GET", "/Users"}, {"POST", "/Users/" + kid.String()},
		{"DELETE", "/Users/" + visitor.String()}} {
		e.do(403, x[0], path+x[1], guest, nil)
	}
	e.do(403, "POST", path, guest, `{"Name":"Gekapert"}`)
	e.do(200, "GET", path+"/Users/"+visitor.String(), guest, nil)
	e.do(204, "POST", path+"/Users/"+visitor.String(), boss, `{"CanEdit":true}`)
	e.do(204, "POST", path+"/Items?ids="+song+"&position=0", guest, nil)
	equal(t, "vorne eingefügt", entries(boss), []string{song, heat, matrix})
	e.do(204, "POST", path+"/Items/"+song+"/Move/2", boss, nil)
	equal(t, "verschoben", entries(boss), []string{heat, matrix, song})
	e.do(204, "DELETE", path+"/Items?entryIds="+heat, boss, nil)
	equal(t, "entfernt", entries(boss), []string{matrix, song})
	var shares []dto.PlaylistUserPermissions
	e.do(200, "GET", path+"/Users", boss, nil, &shares)
	equal(t, "Freigaben", shares, []dto.PlaylistUserPermissions{{UserId: visitor, CanEdit: true}})
	e.do(404, "GET", path+"/Users/"+kid.String(), guest, nil)
	e.do(204, "DELETE", path+"/Users/"+visitor.String(), boss, nil)
	e.do(404, "DELETE", path+"/Users/"+visitor.String(), boss, nil)
	e.do(404, "GET", path, guest, nil)
	e.do(204, "POST", path, boss, map[string]any{"Name": "Umbenannt", "Ids": []string{song}, "IsPublic": true})
	var d dto.PlaylistDto
	e.do(200, "GET", path, guest, nil, &d)
	equal(t, "öffentlich", []any{d.OpenAccess, d.ItemIds, e.item(made.Id).Name}, []any{true, []string{song}, "Umbenannt"})
	e.do(404, "GET", "/Playlists/"+heat, boss, nil)
	if text := e.do(400, "POST", path+"/Items?ids="+made.Id, boss, nil); !strings.Contains(text, "nicht in sich selbst") {
		t.Error(text)
	}
	// Mit Angaben in der Adresse, wie es alte Clients tun; ohne Angabe ist die Liste privat.
	e.do(200, "POST", "/Playlists"+q("name", "Alt", "ids", song), guest, nil, &made)
	i := e.item(made.Id)
	equal(t, "alter Weg", []any{i.Name, i.Data.OpenAccess, i.Data.OwnerUserId}, []any{"Alt", false, visitor})
}

// provider ist ein Anbieter ohne Netz.
type provider struct {
	seen   []metadata.Lookup
	images []metadata.RemoteImage
}

func (p *provider) Name() string             { return "Testanbieter" }
func (p *provider) Supports(store.Kind) bool { return true }
func (p *provider) Metadata(_ context.Context, l metadata.Lookup) (*metadata.Result, error) {
	p.seen = append(p.seen, l)
	return &metadata.Result{Item: &store.Item{Kind: l.Kind, Name: "Von " + l.ProviderIDs["Tmdb"], Overview: "neu", ProviderIDs: map[string]string{}}}, nil
}
func (p *provider) Search(_ context.Context, l metadata.Lookup) ([]dto.RemoteSearchResult, error) {
	p.seen = append(p.seen, l)
	return []dto.RemoteSearchResult{{Name: l.Name, ProviderIds: map[string]string{"Tmdb": "949"}}}, nil
}
func (p *provider) SupportsImages(store.Kind) []dto.ImageType {
	return []dto.ImageType{dto.ImageTypePrimary, dto.ImageTypeBackdrop}
}
func (p *provider) Images(context.Context, metadata.Lookup) ([]metadata.RemoteImage, error) {
	return slices.Clone(p.images), nil
}

func TestRemoteLookup(t *testing.T) {
	t.Parallel()
	e := editServer(t)
	p := &provider{images: []metadata.RemoteImage{{URL: "http://127.0.0.1/1", Type: dto.ImageTypePrimary, Language: "de"}, {URL: "http://127.0.0.1/2", Type: dto.ImageTypeBackdrop},
		{URL: "http://127.0.0.1/3", Type: dto.ImageTypePrimary, Language: "fr", Width: 10}, {URL: "http://127.0.0.1/4", Type: dto.ImageTypePrimary, Language: "en"}}}
	e.Library.Online = &online.Set{Metadata: []metadata.Provider{p}, Images: []metadata.ImageProvider{p}}
	heat := e.ids["heat"]

	e.do(400, "POST", "/Items/RemoteSearch/Movie", boss, "{}")
	var l []dto.RemoteSearchResult
	body := map[string]any{"ItemId": heat, "SearchInfo": map[string]any{"Name": " Heat ", "Year": 1995, "Path": "/geheim", "ProviderIds": map[string]string{"Imdb": "tt0113277"}}}
	e.do(200, "POST", "/Items/RemoteSearch/Movie", boss, body, &l)
	if len(l) != 1 || l[0].Name != "Heat" {
		t.Fatalf("Suche: %+v", l)
	}
	equal(t, "Anfrage", []any{p.seen[0].Name, *p.seen[0].Year, p.seen[0].Path, p.seen[0].ProviderIDs}, []any{"Heat", 1995, "", map[string]string{"Imdb": "tt0113277"}})
	p.seen = nil
	e.do(403, "POST", "/Items/RemoteSearch/Apply/"+heat, guest, l[0])
	e.do(204, "POST", "/Items/RemoteSearch/Apply/"+heat+"?replaceAllImages=false", boss, l[0])
	i := e.item(heat)
	equal(t, "zugeordnet", []any{i.Name, i.Overview, i.ProviderIDs, len(p.seen)}, []any{"Von 949", "neu", map[string]string{"Tmdb": "949"}, 1})

	var r dto.RemoteImageResult
	urls := func(query string) (u []string) {
		t.Helper()
		r = dto.RemoteImageResult{}
		e.do(200, "GET", "/Items/"+heat+"/RemoteImages"+query, boss, nil, &r)
		for _, b := range r.Images {
			u = append(u, b.Url[len(b.Url)-1:])
		}
		return u
	}
	equal(t, "Bilder", []any{urls("?type=Primary"), r.TotalRecordCount, r.Providers}, []any{[]string{"1", "4"}, 2, []string{"Testanbieter"}})
	equal(t, "alle Sprachen", len(urls("?type=Primary&includeAllLanguages=true")), 3)
	equal(t, "Seite", []any{len(urls("?startIndex=1&limit=1")), r.TotalRecordCount}, []any{1, 3})
	equal(t, "Anbieter ohne die Art", []any{len(urls("?type=Logo")), len(r.Providers)}, []any{0, 0})
	var info []dto.ImageProviderInfo
	e.do(200, "GET", "/Items/"+heat+"/RemoteImages/Providers", boss, nil, &info)
	equal(t, "Bildanbieter", info, []dto.ImageProviderInfo{{Name: "Testanbieter", SupportedImages: p.SupportsImages("")}})

	// Die Adresse kommt vom Client und darf nicht ins eigene Netz führen.
	hit := false
	inner := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer inner.Close()
	e.do(400, "POST", "/Items/"+heat+"/RemoteImages/Download"+q("type", "Primary", "imageUrl", inner.URL), boss, nil)
	e.do(400, "POST", "/Items/"+heat+"/RemoteImages/Download?type=Primary", boss, nil)
	if hit {
		t.Error("eigenes Netz erreicht")
	}
}

func TestRefreshAPI(t *testing.T) {
	t.Parallel()
	e := editServer(t)
	p := &provider{}
	e.Library.Online = &online.Set{Metadata: []metadata.Provider{p}}
	path := "/Items/" + e.ids["heat"] + "/Refresh"
	e.do(403, "POST", path, guest, nil)
	e.do(404, "POST", "/Items/"+e.ids["gibtsnicht"]+"/Refresh", boss, nil)
	e.do(400, "POST", path+"?metadataRefreshMode=quatsch", boss, nil)
	e.do(204, "POST", path+"?metadataRefreshMode=FullRefresh&imageRefreshMode=FullRefresh&replaceAllMetadata=true", boss, nil)
	e.wait("neue Angaben", func() bool { return e.item(e.ids["heat"]).Overview == "neu" })
}
