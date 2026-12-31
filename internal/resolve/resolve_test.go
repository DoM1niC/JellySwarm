package resolve

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/naming"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// memFS ist ein Dateisystem im Speicher: Pfad → Inhalt, Ordner enden auf /.
type memFS struct {
	files map[string]string
	bad   map[string]error // Ordner, die sich nicht lesen lassen
}

func newFS(paths ...string) *memFS {
	m := &memFS{files: map[string]string{}, bad: map[string]error{}}
	for _, p := range paths {
		m.files[p] = "x"
	}
	return m
}

var errPanic = errors.New("Panik") // in bad: Das Lesen stürzt ab, statt einen Fehler zu melden

func (m *memFS) ReadDir(path string) ([]Entry, error) {
	if err := m.bad[path]; err == errPanic {
		panic(err)
	} else if err != nil {
		return nil, err
	}
	prefix := strings.TrimRight(path, "/") + "/"
	found := map[string]bool{}
	for p := range m.files {
		if rest, ok := strings.CutPrefix(p, prefix); ok && rest != "" {
			name, _, isDir := strings.Cut(rest, "/")
			found[name] = found[name] || isDir
		}
	}
	var out []Entry
	for _, name := range slices.Sorted(maps.Keys(found)) {
		e, _ := m.Stat(prefix + name)
		out = append(out, e)
	}
	return out, nil
}

func (m *memFS) Stat(path string) (Entry, error) {
	e := Entry{Path: path, Name: naming.Base(path)}
	if data, ok := m.files[path]; ok {
		e.Size, e.Modified, e.Created = int64(len(data)), time.Unix(2000, 0), time.Unix(1000, 0)
		if data == "kaputt" {
			e.Err = fs.ErrNotExist
		}
		return e, nil
	}
	for p := range m.files {
		if strings.HasPrefix(p, strings.TrimRight(path, "/")+"/") {
			e.IsDir = true
			return e, nil
		}
	}
	return e, fs.ErrNotExist
}

func (m *memFS) ReadFile(path string, limit int64) ([]byte, error) {
	if err := m.bad[path]; err != nil {
		return nil, err
	}
	if data, ok := m.files[path]; ok {
		return []byte(data)[:min(int64(len(data)), limit)], nil
	}
	return nil, fs.ErrNotExist
}

// dump schreibt einen Baum als „Art Pfad“ je Zeile, eingerückt; + Extra, = Fassung, & Teil.
func dump(n *Node, indent string, b *strings.Builder) {
	b.WriteString(indent + string(n.Item.Kind) + " " + n.Item.Path + "\n")
	for _, g := range []struct {
		mark string
		list []*Node
	}{{"= ", n.Versions}, {"& ", n.Parts}, {"+ ", n.Extras}, {"  ", n.Children}} {
		for _, c := range g.list {
			dump(c, indent+g.mark, b)
		}
	}
}

func resolveTree(t *testing.T, m FS, root, ctype string) *Node {
	t.Helper()
	r := &Resolver{FS: m}
	n, err := r.Resolve(context.Background(), root, ctype, nil)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func wantTree(t *testing.T, m FS, root, ctype, want string) *Node {
	t.Helper()
	n := resolveTree(t, m, root, ctype)
	var b strings.Builder
	for _, c := range n.Children {
		dump(c, "", &b)
	}
	if got, want := strings.TrimSpace(b.String()), strings.TrimSpace(strings.ReplaceAll(want, "\n\t\t", "\n")); got != want {
		t.Errorf("%s:\n%s\nerwartet:\n%s", ctype, got, want)
	}
	return n
}

func walk(n *Node, do func(*Node)) {
	do(n)
	for _, l := range [][]*Node{n.Versions, n.Parts, n.Extras, n.Children} {
		for _, c := range l {
			walk(c, do)
		}
	}
}

func TestReference(t *testing.T) {
	t.Parallel()
	disk := t.TempDir()
	data, err := os.ReadFile("testdata/referenz.txt")
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2026, 12, 30, 8, 26, 15, 469851699, time.UTC)
	want := map[string][]string{}
	create := func(path string) {
		p := filepath.Join(disk, path)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte("12345"), 0o644), os.Chtimes(p, stamp, stamp)); err != nil {
			t.Fatal(err)
		}
	}
	for line := range strings.Lines(string(data)) {
		f := strings.Split(strings.TrimSuffix(line, "\n"), "|")
		if line[0] == '#' {
			continue
		}
		if len(f) != 15 {
			t.Fatal(line)
		}
		want[f[0]] = f
		if ext := naming.Ext(f[0]); len(ext) >= 4 && len(ext) <= 5 {
			create(f[0])
		}
	}
	for _, p := range []string{"Heat (1995).nfo", "Heat (1995).fr.srt", "poster.jpg", "fanart.jpg"} {
		create("/medien/Filme/Heat (1995)/" + p)
	}
	create("/medien/Musik/Testkünstler/Erstes Album (2001)/cover.jpg")

	r := &Resolver{FS: Disk{Root: disk}}
	seen := map[string]bool{}
	for root, ctype := range map[string]string{"/medien/Filme": "movies", "/medien/Serien": "tvshows", "/medien/Musik": "music", "/medien/Fotos": "homevideos"} {
		n, err := r.Resolve(t.Context(), root, ctype, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(n.Unreadable) > 0 {
			t.Errorf("unlesbar: %v", n.Unreadable)
		}
		walk(n, func(n *Node) {
			it := n.Item
			seen[it.Path] = true
			if it.Path == root {
				return // eigener Vergleich unten
			}
			compareReference(t, it, want[it.Path])
			if !it.IsFolder && (it.DateModified.Time != stamp.Truncate(100) || it.DateCreated.Time != it.DateModified.Time || *it.Size != 5) {
				t.Errorf("%s: Zeiten %v %v, Größe %d", it.Path, it.DateCreated, it.DateModified, *it.Size)
			}
			switch it.Path {
			case "/medien/Serien/BoJack.Horseman":
				s := r.VirtualSeason(it, dto.P(1), nil)
				seen[""] = true
				compareReference(t, s, want[""])
			case "/medien/Serien/BoJack.Horseman/S01E02-E03.mp4":
				if dto.V(it.Data.IndexNumberEnd) != 3 {
					t.Error("letzte Folge fehlt")
				}
			case "/medien/Filme/Heat (1995)/Heat (1995).mkv":
				if !slices.Equal(it.Data.SubtitleFiles, []string{"/medien/Filme/Heat (1995)/Heat (1995).fr.srt"}) {
					t.Error("Untertitel", it.Data.SubtitleFiles)
				}
			case "/medien/Filme/Inception (2010)/Inception (2010) - 1080p.mkv":
				if !slices.Equal(it.Data.LocalAlternateVersions, []string{"/medien/Filme/Inception (2010)/Inception (2010) - 720p.mkv"}) {
					t.Error("Fassungen", it.Data.LocalAlternateVersions)
				}
			}
			if strings.Contains(it.Path, "Fight Club (1999).mkv") && it.Provider("Imdb") != "tt0137523" {
				t.Error("IMDb-ID fehlt")
			}
		})
	}
	for path := range want {
		if !seen[path] {
			t.Errorf("fehlt: %q", path)
		}
	}
	for path, id := range map[string]string{"/medien/Filme": "66d26d77-4d88-a817-15b8-89c184b69007", "/medien/Fotos": "9a8ef946-fb5f-effe-148f-c3ef85ca1971",
		"/medien/Musik": "3eb85728-edec-58d2-2529-39cae7a10f79", "/medien/Serien": "98beaa9f-ec80-8efa-1b63-a63ac39e5d7b"} {
		n, err := r.Resolve(t.Context(), path, "", nil)
		if err != nil || n.Item.ID.Dashed() != id || n.Item.TopParentID != n.Item.ID || n.Item.Name != naming.Base(path) || n.Item.Kind != dto.BaseItemKindFolder {
			t.Errorf("%s: %v %+v", path, err, n)
		}
	}
}

// compareReference vergleicht mit einer Zeile der Referenz. Ausgenommen ist, was dort Metadaten überschrieben haben:
// Namen aus TMDB, NFO oder Tags, Jahre von Staffeln, Folgen, Liedern und dem Trailer (erbt vom Film) sowie der Serien
// ohne Jahr im Ordnernamen, Titelnummern der Lieder.
func compareReference(t *testing.T, it *store.Item, want []string) {
	t.Helper()
	if want == nil {
		t.Errorf("zu viel: %s %s", it.Kind, it.Path)
		return
	}
	id := func(v dto.ID) string {
		if v.IsEmpty() {
			return ""
		}
		return v.Dashed()
	}
	num := func(v *int) string {
		if v == nil {
			return ""
		}
		return strconv.Itoa(*v)
	}
	extra := ""
	if it.ExtraType != nil {
		extra = map[dto.ExtraType]string{dto.ExtraTypeTrailer: "2"}[*it.ExtraType]
	}
	mixed := map[bool]string{false: "0", true: "1"}[it.IsInMixedFolder]
	got := []string{it.Path, string(it.Kind), id(it.ID), id(it.ParentID), id(it.OwnerID), id(it.PrimaryVersionID), id(it.SeriesID), id(it.SeasonID),
		id(it.TopParentID), mixed, extra, num(it.IndexNumber), num(it.ParentIndexNumber), num(it.ProductionYear), it.Name}
	names := []string{"Pfad", "Art", "Id", "ParentId", "OwnerId", "PrimaryVersionId", "SeriesId", "SeasonId", "TopParentId", "IsInMixedFolder", "ExtraType",
		"IndexNumber", "ParentIndexNumber", "ProductionYear", "Name"}
	for i, v := range got {
		switch names[i] {
		case "SeasonId":
			if v == "" && it.ParentID == it.SeriesID {
				continue // virtuelle Staffel, vergibt der Scanner
			}
		case "IndexNumber":
			if it.IsAudio() {
				continue
			}
		case "ProductionYear":
			if !it.Is(dto.BaseItemKindMovie) && !strings.HasSuffix(it.Path, "(2008)") {
				continue
			}
		case "Name":
			if !it.Is(dto.BaseItemKindPhoto, dto.BaseItemKindPhotoAlbum, dto.BaseItemKindTrailer, dto.BaseItemKindMusicArtist) && it.Path != "" && it.Name != "Specials" {
				continue
			}
		}
		if v != want[i] {
			t.Errorf("%s: %s %q, erwartet %q", it.Path, names[i], v, want[i])
		}
	}
}

func TestMovies(t *testing.T) {
	t.Parallel()
	n := wantTree(t, newFS(
		"/f/A (2001)/A (2001).mkv", "/f/A (2001)/A (2001)-trailer.mkv", "/f/A (2001)/sample.mkv", "/f/A (2001)/theme.mp3",
		"/f/B/B cd1.avi", "/f/B/B cd2.avi",
		"/f/C (2003)/C (2003).mkv", "/f/C (2003)/C (2003) - 720p part1.mkv", "/f/C (2003)/C (2003) - 720p part2.mkv",
		"/f/D (2004) [tmdbid=5]/VIDEO_TS/VTS_01_1.VOB",
		"/f/E/BDMV/index.bdmv",
		"/f/F (2006)/F (2006) cd1/VIDEO_TS/a.vob", "/f/F (2006)/F (2006) cd2/VIDEO_TS/a.vob",
		"/f/Reihe/G (2007).mkv", "/f/Reihe/H (2008).mkv", "/f/Reihe/extras/x.mkv",
		"/f/leer/", "/f/I (2009).mkv",
	), "/f", "movies", `Movie /f/I (2009).mkv
		Movie /f/A (2001)/A (2001).mkv
		+ Trailer /f/A (2001)/A (2001)-trailer.mkv
		+ Audio /f/A (2001)/theme.mp3
		Movie /f/B/B cd1.avi
		& Video /f/B/B cd2.avi
		Movie /f/C (2003)/C (2003).mkv
		= Movie /f/C (2003)/C (2003) - 720p part1.mkv
		= & Video /f/C (2003)/C (2003) - 720p part2.mkv
		Movie /f/D (2004) [tmdbid=5]
		Movie /f/E
		Movie /f/F (2006)/F (2006) cd1
		Folder /f/Reihe
		  Movie /f/Reihe/G (2007).mkv
		  Movie /f/Reihe/H (2008).mkv
		Folder /f/leer`)
	d := n.Children[4].Item
	if d.Data.VideoType != dto.VideoTypeDvd || d.Provider("Tmdb") != "5" || dto.V(d.ProductionYear) != 2004 || d.Size != nil || !d.DateModified.IsZero() {
		t.Errorf("DVD-Ordner: %+v", d)
	}
	if a := n.Children[1].Item; a.Name != "A (2001)" || dto.V(a.ProductionYear) != 2001 || a.IsInMixedFolder {
		t.Errorf("Film im Ordner: %+v", a)
	}
	if f := n.Children[6].Item; f.Name != "F (2006)" || !slices.Equal(f.Data.AdditionalParts, []string{"/f/F (2006)/F (2006) cd2"}) {
		t.Errorf("mehrere Discs: %q %v", f.Name, f.Data.AdditionalParts)
	}
}

func TestMixedLibrary(t *testing.T) {
	t.Parallel()
	wantTree(t, newFS("/g/Film (2001)/Film (2001).mkv", "/g/Serie/Season 1/S01E01.mkv", "/g/Mit NFO/tvshow.nfo", "/g/Mit NFO/1x02.mkv",
		"/g/lied.mp3", "/g/liste.m3u", "/g/Liste [playlist]/x.mp3", "/g/Reihe [boxset]/F1 (2001).mkv", "/g/Reihe [boxset]/F2 (2002).mkv",
	), "/g", "", `Movie /g/Film (2001)/Film (2001).mkv
		Playlist /g/Liste [playlist]
		Series /g/Mit NFO
		  Episode /g/Mit NFO/1x02.mkv
		BoxSet /g/Reihe [boxset]
		  Movie /g/Reihe [boxset]/F1 (2001).mkv
		  Movie /g/Reihe [boxset]/F2 (2002).mkv
		Series /g/Serie
		  Season /g/Serie/Season 1
		    Episode /g/Serie/Season 1/S01E01.mkv
		Audio /g/lied.mp3
		Playlist /g/liste.m3u`)
}

func TestSeries(t *testing.T) {
	t.Parallel()
	n := wantTree(t, newFS(
		"/s/A (2001)/Season 1/A S01E01 [tvdbid=7] - 1080p.mkv", "/s/A (2001)/Season 1/A S01E01 [tvdbid=7] - 720p.mkv", "/s/A (2001)/Season 1/A S01E02.mkv",
		"/s/A (2001)/Season 1/trailers/t.mkv", "/s/A (2001)/theme.mp3", "/s/A (2001)/Bonus/Film.mkv", "/s/A (2001)/Leer/x.txt",
		"/s/A (2001)/2019-10-21 Tag.mkv", "/s/A (2001)/S02E03/VIDEO_TS/a.vob",
	), "/s", "tvshows", `Series /s/A (2001)
		+ Audio /s/A (2001)/theme.mp3
		  Episode /s/A (2001)/2019-10-21 Tag.mkv
		  Season /s/A (2001)/Bonus
		    Episode /s/A (2001)/Bonus/Film.mkv
		  Folder /s/A (2001)/Leer
		  Episode /s/A (2001)/S02E03
		  Season /s/A (2001)/Season 1
		  + Trailer /s/A (2001)/Season 1/trailers/t.mkv
		    Episode /s/A (2001)/Season 1/A S01E01 [tvdbid=7] - 1080p.mkv
		    = Episode /s/A (2001)/Season 1/A S01E01 [tvdbid=7] - 720p.mkv
		    Episode /s/A (2001)/Season 1/A S01E02.mkv`)
	series := n.Children[0]
	daily, bonus, dvd, season := series.Children[0].Item, series.Children[1].Item, series.Children[3].Item, series.Children[4]
	if daily.PremiereDate.In(time.Local).Format(time.DateOnly) != "2019-10-21" || dto.V(daily.ProductionYear) != 2019 || daily.IndexNumber != nil {
		t.Errorf("Folge nach Datum: %+v", daily)
	}
	if bonus.Name != "Bonus" || bonus.IndexNumber != nil {
		t.Errorf("Staffel ohne Nummer: %+v", bonus)
	}
	if dto.V(dvd.ParentIndexNumber) != 2 || dto.V(dvd.IndexNumber) != 3 || dvd.Data.VideoType != dto.VideoTypeDvd {
		t.Errorf("Folge als DVD: %+v", dvd)
	}
	if season.Item.Name != "Season 1" || season.Item.SeriesName != "A" {
		t.Errorf("Staffel: %+v", season.Item)
	}
	alt := season.Children[0].Versions[0].Item
	if alt.Provider("Tvdb") != "7" || dto.V(alt.IndexNumber) != 1 || alt.SeasonName != "Season 1" || alt.PrimaryVersionID != season.Children[0].Item.ID {
		t.Errorf("Fassung: %+v", alt)
	}
}

func TestMusicBooksPhotos(t *testing.T) {
	t.Parallel()
	wantTree(t, newFS("/m/K/Album/1.mp3", "/m/K/Album/1.lrc", "/m/K/Doppel/CD 1/1.mp3", "/m/K/Doppel/CD 2/1.mp3", "/m/K/lose.mp3", "/m/Nur Album/1.mp3",
		"/m/Allein/live/1.mp3", "/m/Sampler/a.m3u"), "/m", "music", `MusicArtist /m/Allein
		  MusicAlbum /m/Allein/live
		    Audio /m/Allein/live/1.mp3
		MusicArtist /m/K
		  MusicAlbum /m/K/Album
		    Audio /m/K/Album/1.mp3
		  MusicAlbum /m/K/Doppel
		    Folder /m/K/Doppel/CD 1
		      Audio /m/K/Doppel/CD 1/1.mp3
		    Folder /m/K/Doppel/CD 2
		      Audio /m/K/Doppel/CD 2/1.mp3
		  Audio /m/K/lose.mp3
		MusicAlbum /m/Nur Album
		  Audio /m/Nur Album/1.mp3
		Folder /m/Sampler
		  Playlist /m/Sampler/a.m3u`)
	n := wantTree(t, newFS("/b/Autor/Reihe #2 (2001).epub", "/b/Einzeln/Buch.pdf", "/b/Hörbuch/teil.mp3", "/b/Zwei/01.mp3", "/b/Zwei/02.mp3"), "/b", "books",
		`Book /b/Autor/Reihe #2 (2001).epub
		Book /b/Einzeln/Buch.pdf
		AudioBook /b/Hörbuch/teil.mp3
		Folder /b/Zwei
		  AudioBook /b/Zwei/01.mp3
		  AudioBook /b/Zwei/02.mp3`)
	if n.Children[1].Item.Name != "Einzeln" || n.Children[2].Item.Name != "Hörbuch" {
		t.Errorf("Buchnamen: %q %q", n.Children[1].Item.Name, n.Children[2].Item.Name)
	}
	wantTree(t, newFS("/p/U/a.jpg", "/p/U/film.mp4", "/p/U/film.jpg", "/p/U/film-2.jpg", "/p/U/poster.jpg", "/p/V/v.mp4", "/p/b.png"), "/p", "homevideos",
		`PhotoAlbum /p/U
		  Video /p/U/film.mp4
		  Photo /p/U/a.jpg
		Folder /p/V
		  Video /p/V/v.mp4
		Photo /p/b.png`)
}

func TestUnreadable(t *testing.T) {
	t.Parallel()
	denied := &fs.PathError{Op: "open", Path: "x", Err: fs.ErrPermission}
	m := newFS("/f/A/a.mkv", "/f/B/b.mkv", "/f/C/c1.mkv", "/f/C/c2.mkv", "/f/C/D/d.mkv")
	m.bad["/f/A"], m.bad["/f/C/D"] = denied, denied
	m.files["/f/weg.mkv"] = "kaputt"
	n := wantTree(t, m, "/f", "movies", `Movie /f/B/b.mkv
		Folder /f/C
		  Movie /f/C/c1.mkv
		  Movie /f/C/c2.mkv`)
	if want := []string{"/f/A", "/f/C/D", "/f/weg.mkv"}; !slices.Equal(n.Unreadable, want) {
		t.Errorf("unlesbar: %v", n.Unreadable)
	}
	if !Within("/f/A/a.mkv", n.Unreadable) || !Within("/f/weg.mkv", n.Unreadable) || Within("/f/AB", n.Unreadable) {
		t.Error("Within")
	}
	// Ob ein Ordner ein Künstler ist, hängt an seinen Alben: Sind die nicht lesbar, bleibt er unbestimmt.
	m = newFS("/m/K/Album/1.mp3", "/m/L/Album/1.mp3")
	m.bad["/m/K/Album"] = denied
	n = wantTree(t, m, "/m", "music", "MusicArtist /m/L\n  MusicAlbum /m/L/Album\n    Audio /m/L/Album/1.mp3")
	if !Within("/m/K", n.Unreadable) {
		t.Errorf("unlesbar: %v", n.Unreadable)
	}

	// Eine unlesbare .ignore könnte alles ausschließen, also ist nichts darunter sicher.
	m = newFS("/f/A/a.mkv", "/f/B/b.mkv")
	m.bad["/f/A/.ignore"] = denied
	if n = wantTree(t, m, "/f", "movies", "Movie /f/B/b.mkv"); !slices.Equal(n.Unreadable, []string{"/f/A"}) {
		t.Errorf("unlesbar: %v", n.Unreadable)
	}

	// Stürzt das Einlesen eines Ordners ab, ist auch der Ordner darüber nicht sicher; die übrigen werden trotzdem gelesen.
	m = newFS("/f/A/B/b.mkv", "/f/A/B/c.mkv", "/f/C/c1.mkv", "/f/C/c2.mkv")
	m.bad["/f/A/B"] = errPanic
	n, err := (&Resolver{FS: m, Parallel: 1, Log: slog.New(slog.DiscardHandler)}).Resolve(t.Context(), "/f", "movies", nil)
	if err != nil || !Within("/f/A/B/b.mkv", n.Unreadable) || !slices.ContainsFunc(n.Children, func(n *Node) bool { return n.Item.Path == "/f/C" }) {
		t.Errorf("nach einem Absturz: %+v, %v", n, err)
	}
	m.bad["/f"] = errPanic
	if _, err := (&Resolver{FS: m, Log: slog.New(slog.DiscardHandler)}).Resolve(t.Context(), "/f", "movies", nil); err == nil {
		t.Error("kein Fehler, obwohl die Bibliothek nicht gelesen ist")
	}

	r := &Resolver{FS: newFS("/leer/", "/x/metadata/a.mkv")}
	for root, want := range map[string]error{"/leer": ErrEmpty, "/weg": fs.ErrNotExist, "/x/metadata": ErrIgnored} {
		if _, err := r.Resolve(t.Context(), root, "movies", nil); !errors.Is(err, want) {
			t.Errorf("%s: %v", root, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.Resolve(ctx, "/x", "movies", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("Abbruch: %v", err)
	}
}

// Manche Netzlaufwerke geben allen Ordnern dieselbe Nummer. Das darf nicht als Schleife gelten.
type sameIDs struct{ *memFS }

func (s sameIDs) ReadDir(path string) ([]Entry, error) {
	list, err := s.memFS.ReadDir(path)
	for i := range list {
		list[i].ID = FileID{1, 1}
	}
	return list, err
}

func TestSameInodes(t *testing.T) {
	t.Parallel()
	wantTree(t, sameIDs{newFS("/s/X/Bonus/tief/unten/a.mkv", "/s/X/Season 1/S01E01.mkv")}, "/s", "tvshows", `Series /s/X
		  Season /s/X/Bonus
		    Folder /s/X/Bonus/tief
		      Folder /s/X/Bonus/tief/unten
		        Episode /s/X/Bonus/tief/unten/a.mkv
		  Season /s/X/Season 1
		    Episode /s/X/Season 1/S01E01.mkv`)
}

func TestVideoTypes(t *testing.T) {
	t.Parallel()
	for file, want := range map[string]store.ItemData{
		"Film.mkv":                {VideoType: dto.VideoTypeVideoFile},
		"Film.iso":                {VideoType: dto.VideoTypeIso},
		"Film DVD.ISO":            {VideoType: dto.VideoTypeIso, IsoType: dto.IsoTypeDvd},
		"Film BluRay.img":         {VideoType: dto.VideoTypeIso, IsoType: dto.IsoTypeBluRay},
		"Film.strm":               {VideoType: dto.VideoTypeVideoFile, IsShortcut: true},
		"Film.dvd.disc":           {VideoType: dto.VideoTypeDvd, IsPlaceHolder: true},
		"Film.bluray.disc":        {VideoType: dto.VideoTypeBluRay, IsPlaceHolder: true},
		"Film.3d.hsbs.mkv":        {VideoType: dto.VideoTypeVideoFile, Video3DFormat: dto.Video3DFormatHalfSideBySide},
		"Film (2001) 3d.ftab.mkv": {VideoType: dto.VideoTypeVideoFile, Video3DFormat: dto.Video3DFormatFullTopAndBottom},
	} {
		for _, f := range []*memFS{newFS("/f/" + file), newFS("/f/Ordner/"+file, "/f/Ordner/zweiter Film.mkv")} {
			n := resolveTree(t, f, "/f", "movies").Children[0]
			if len(n.Children) > 0 {
				n = n.Children[slices.IndexFunc(n.Children, func(c *Node) bool { return naming.Base(c.Item.Path) == file })]
			}
			d := n.Item.Data
			got := store.ItemData{VideoType: d.VideoType, IsoType: d.IsoType, IsShortcut: d.IsShortcut, IsPlaceHolder: d.IsPlaceHolder, Video3DFormat: d.Video3DFormat}
			if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
				t.Errorf("%s: %+v", n.Item.Path, got)
			}
		}
	}
}

func TestTexts(t *testing.T) {
	t.Parallel()
	r := &Resolver{Text: func(key string) string {
		return map[string]string{"NameSeasonNumber": "Staffel {0}", "NameExtraTrailer": "Vorschau"}[key]
	}}
	series := &store.Item{ID: dto.MD5ID("x"), Name: "Serie"}
	for want, number := range map[string]*int{"Staffel 3": dto.P(3), "Season Unknown": nil, "Specials": dto.P(0)} {
		if s := r.VirtualSeason(series, number, nil); s.Name != want || s.SeriesID != series.ID || s.ParentID != series.ID || s.Path != "" {
			t.Errorf("%s: %+v", want, s)
		}
	}
	if s := r.ExtraName(dto.ExtraTypeTrailer, 1); s != "Vorschau 2" {
		t.Error(s)
	}
}

func TestDisk(t *testing.T) {
	t.Parallel()
	disk := t.TempDir()
	for _, p := range []string{"f/A/a.mkv", "f/B/x1.mkv", "f/B/x2.mkv", "weit/weg/C/c.mkv"} {
		p = filepath.Join(disk, p)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, nil, 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{"f/B/kreis": "..", "f/C": "../weit/weg/C", "f/tot.mkv": "fehlt.mkv"} {
		if err := os.Symlink(to, filepath.Join(disk, link)); err != nil {
			t.Fatal(err)
		}
	}
	n := wantTree(t, Disk{Root: disk}, "/f", "movies", `Movie /f/A/a.mkv
		Folder /f/B
		  Movie /f/B/x1.mkv
		  Movie /f/B/x2.mkv
		Movie /f/C/c.mkv`)
	if !slices.Equal(n.Unreadable, []string{"/f/tot.mkv"}) {
		t.Errorf("unlesbar: %v", n.Unreadable)
	}
	if err := errors.Join(os.WriteFile(filepath.Join(disk, "f/B/.ignore"), nil, 0o644), os.Symlink("/dev/null", filepath.Join(disk, "f/C/.ignore"))); err != nil {
		t.Fatal(err)
	}
	wantTree(t, Disk{Root: disk}, "/f", "movies", "Movie /f/A/a.mkv")
}

func TestResolvePath(t *testing.T) {
	t.Parallel()
	m := newFS("/f/A (2001)/A (2001).mkv", "/f/A (2001)/trailers/t.mkv", "/f/lose.mkv", "/f/B/b1.mkv", "/f/B/b2.mkv",
		"/s/X/Season 1/S01E01.mkv", "/s/X/Season 1/S01E02.mkv", "/s/X/Season 1/trailers/t.mkv", "/s/X/theme.mp3", "/s/Y/S01E01.mkv")
	for _, c := range []struct {
		root, path, parents, nodes, covers, not string
	}{
		{"/f", "/f/A (2001)/A (2001).mkv", "/f", "Movie /f/A (2001)/A (2001).mkv\n+ Trailer /f/A (2001)/trailers/t.mkv", "/f/A (2001)/A (2001).mkv", "/f/lose.mkv"},
		{"/f", "/f/A (2001)/trailers", "/f", "Movie /f/A (2001)/A (2001).mkv\n+ Trailer /f/A (2001)/trailers/t.mkv", "/f/A (2001)", "/f/B"},
		{"/f", "/f/neu.mkv", "/f", "Movie /f/lose.mkv", "/f/neu.mkv", "/f/B"},
		{"/f", "/f/Weg/alt.mkv", "/f", "Movie /f/lose.mkv", "/f/Weg/alt.mkv", "/f/A (2001)/A (2001).mkv"},
		{"/f", "/f/B/b1.mkv", "/f /f/B", "Movie /f/B/b1.mkv\nMovie /f/B/b2.mkv", "/f/B/b3.mkv", "/f/lose.mkv"},
		{"/s", "/s/X/Season 1/S01E01.mkv", "/s /s/X /s/X/Season 1+", "Episode /s/X/Season 1/S01E01.mkv\nEpisode /s/X/Season 1/S01E02.mkv", "/s/X/Season 1/S01E03.mkv", "/s/X/Season 1"},
		{"/s", "/s/X/Season 1/trailers/t.mkv", "/s /s/X /s/X/Season 1+", "", "/s/X/Season 1/trailers/t.mkv", "/s/X/Season 1/S01E01.mkv"},
		{"/s", "/s/X/theme.mp3", "/s /s/X+", "", "/s/X/theme.mp3", "/s/X/Season 1/S01E01.mkv"},
		{"/s", "/s/Y", "/s", "Series /s/Y\n  Episode /s/Y/S01E01.mkv", "/s/Y/S01E01.mkv", "/s/X"},
		{"/s", "/s", "/s", "Series /s/X\n+ Audio /s/X/theme.mp3\n  Season /s/X/Season 1\n  + Trailer /s/X/Season 1/trailers/t.mkv\n" +
			"    Episode /s/X/Season 1/S01E01.mkv\n    Episode /s/X/Season 1/S01E02.mkv\nSeries /s/Y\n  Episode /s/Y/S01E01.mkv", "/s/X", "/f"},
	} {
		ctype := map[string]string{"/f": "movies", "/s": "tvshows"}[c.root]
		got, err := (&Resolver{FS: m}).ResolvePath(t.Context(), c.root, c.path, ctype, nil)
		if err != nil {
			t.Fatal(err)
		}
		var parents []string
		for _, p := range got.Parents {
			parents = append(parents, p.Item.Path+strings.Repeat("+", len(p.Extras)))
		}
		var b strings.Builder
		for _, n := range got.Nodes {
			dump(n, "", &b)
		}
		if p := strings.Join(parents, " "); p != c.parents || strings.TrimSpace(b.String()) != c.nodes {
			t.Errorf("%s: %s\n%s", c.path, p, b.String())
		}
		if !got.Covers(c.covers) || got.Covers(c.not) {
			t.Errorf("%s: Covers", c.path)
		}
		// Gleiche Einträge wie beim vollen Durchlauf
		all := map[dto.ID]*store.Item{}
		walk(resolveTree(t, m, c.root, ctype), func(n *Node) { all[n.Item.ID] = n.Item })
		for _, n := range got.Nodes {
			walk(n, func(n *Node) {
				full := all[n.Item.ID]
				if full == nil || full.Name != n.Item.Name || full.SeasonID != n.Item.SeasonID || full.ParentID != n.Item.ParentID || full.IsInMixedFolder != n.Item.IsInMixedFolder {
					t.Errorf("%s: %s weicht vom vollen Durchlauf ab: %+v", c.path, n.Item.Path, n.Item)
				}
			})
		}
	}
}

func TestResolvePathOutside(t *testing.T) {
	t.Parallel()
	r := &Resolver{FS: newFS("/f/a.mkv", "/fremd/b.mkv")}
	if _, err := r.ResolvePath(t.Context(), "/f", "/fremd/b.mkv", "movies", nil); err == nil {
		t.Error("Pfad außerhalb der Bibliothek")
	}
	c, err := r.ResolvePath(t.Context(), "/f", "/f/../fremd/b.mkv", "movies", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range c.Nodes {
		if n.Item.Path != "/f/a.mkv" {
			t.Errorf("ausgebrochen: %s", n.Item.Path)
		}
	}
}

func TestContentTypeOverride(t *testing.T) {
	t.Parallel()
	r := &Resolver{FS: newFS("/g/Serien/X/S01E01.mkv", "/g/Film/Film.mkv"), ContentTypes: []dto.NameValuePair{{Name: "/g/Serien", Value: "tvshows"}}}
	n, err := r.Resolve(t.Context(), "/g", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, c := range n.Children {
		dump(c, "", &b)
	}
	if want := "Movie /g/Film/Film.mkv\nFolder /g/Serien\n  Series /g/Serien/X\n    Episode /g/Serien/X/S01E01.mkv\n"; b.String() != want {
		t.Errorf("%s", b.String())
	}
}

func BenchmarkResolve(b *testing.B) {
	var paths []string
	for i := range 2000 {
		n := strconv.Itoa(i)
		paths = append(paths, "/f/Film "+n+" (1999)/Film "+n+" (1999) - 1080p BluRay x264.mkv", "/f/Film "+n+" (1999)/movie.nfo", "/f/Film "+n+" (1999)/poster.jpg")
	}
	disk := b.TempDir()
	for _, p := range paths {
		p = filepath.Join(disk, p)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, nil, 0o644)); err != nil {
			b.Fatal(err)
		}
	}
	r := &Resolver{FS: Disk{Root: disk}}
	for b.Loop() {
		if n, err := r.Resolve(b.Context(), "/f", "movies", nil); err != nil || len(n.Children) != 2000 {
			b.Fatal(err)
		}
	}
}
