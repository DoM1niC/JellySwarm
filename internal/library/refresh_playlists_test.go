package library

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/unicode/norm"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func songs(t *testing.T, names ...string) *bed {
	b := newBed(t, nil).sources()
	for _, n := range names {
		b.file("Musik/" + n)
	}
	b.library("Musik", dto.CollectionTypeOptionsMusic, "Musik")
	b.scan()
	return b
}

// Nach PlaylistItemsProviderTests.cs.
func TestReadPlaylist(t *testing.T) {
	t.Parallel()
	const song, plain = "Música épica/Canción.mp3", "Música épica/Song.mp3"
	b := songs(t, song, plain)
	utf8 := func(s string) []byte { return []byte(s) }
	latin := func(s string) []byte { r, _ := charmap.Windows1252.NewEncoder().String(s); return []byte(r) }
	utf16 := func(s string) []byte {
		r, _ := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String(s)
		return []byte(r)
	}
	secret := filepath.Join(b.media, "anderswo", "x.mp3")
	for _, x := range []struct {
		name    string
		encode  func(string) []byte
		file    string
		entries []string
		want    []string
	}{
		{"UTF-8", utf8, "a.m3u", []string{song}, []string{song}},
		{"Windows-1252", latin, "b.m3u", []string{song}, []string{song}},
		{"zerlegt", utf8, "c.m3u", []string{norm.NFD.String(song)}, []string{song}},
		{"ASCII", utf8, "d.m3u", []string{plain}, []string{plain}},
		{"UTF-16", utf16, "e.m3u", []string{song}, []string{song}},
		{"gemischt", latin, "f.m3u", []string{song, plain, song}, []string{song, plain, song}},
		{"fehlt", utf8, "g.m3u", []string{"Música épica/Does not exist.mp3"}, nil},
		{"außerhalb", utf8, "h.m3u8", []string{secret, "../anderswo/x.mp3", "http://x/y.mp3"}, nil},
		{"Windows-Pfad", utf8, "i.m3u8", []string{`Música épica\Song.mp3`}, []string{plain}},
	} {
		f := filepath.Join(b.media, "Musik", x.file)
		text := "#EXTM3U\n"
		for _, e := range x.entries {
			text += "#EXTINF:1,Title\n" + e + "\n"
		}
		if err := os.WriteFile(f, x.encode(text), 0o644); err != nil {
			t.Fatal(err)
		}
		l, err := b.readPlaylist(t.Context(), &store.Item{Kind: dto.BaseItemKindPlaylist, Path: f})
		if err != nil {
			t.Fatal(err)
		}
		var got, want []string
		for _, y := range l {
			got = append(got, y.ItemID.String())
		}
		for _, y := range x.want {
			want = append(want, b.must("Musik/"+y).ID.String())
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v statt %v", x.name, got, want)
		}
	}
}

// Was der Server schreibt, liest er auch wieder.
func TestPlaylistFormats(t *testing.T) {
	t.Parallel()
	l := []*store.Item{{Name: "Eins & <Zwei>", Path: "/m/A/#eins & \"zwei\".mp3", Album: "Album", RunTimeTicks: dto.P(int64(65 * 1e7))}, {Name: "Ü\nZeile", Path: "/m/Übung.mp3"}}
	for _, ext := range []string{".m3u", ".m3u8", ".pls", ".wpl", ".zpl"} {
		b := renderPlaylist(ext, "/m", l)
		got := playlistEntries(ext, b)
		for n := range got {
			got[n] = filepath.Clean(got[n])
		}
		if !slices.Equal(got, []string{"A/#eins & \"zwei\".mp3", "Übung.mp3"}) {
			t.Errorf("%s: %q aus\n%s", ext, got, b)
		}
	}
}

func TestAdjustedIndex(t *testing.T) {
	t.Parallel()
	for _, x := range [][3]int{{0, 0, 0}, {2, 0, 1}, {2, 1, 3}} { // PlaylistManagerTests.cs
		if got := adjustedIndex(x[0], x[1]); got != x[2] {
			t.Errorf("(%d, %d): %d statt %d", x[0], x[1], got, x[2])
		}
	}
}

func TestPlaylists(t *testing.T) {
	t.Parallel()
	b := songs(t, "K/L/1.mp3", "K/L/2.mp3", "K/L/3.mp3", "K/L/4.mp3")
	id := func(n string) dto.ID { return b.must("Musik/K/L/" + n + ".mp3").ID }
	u := &store.User{ID: dto.NewID(), Name: "eins"}
	u.Policy.EnableAllFolders = true
	p, err := b.CreatePlaylist(t.Context(), PlaylistOptions{Name: "Mix: eins/zwei", Owner: u, Items: []dto.ID{id("1"), id("2")}})
	if err != nil {
		t.Fatal(err)
	}
	order := func() (r string) {
		t.Helper()
		i, err := b.Store.Item(t.Context(), p.ID)
		if err != nil || i == nil {
			t.Fatal(i, err)
		}
		for _, l := range i.Links {
			for _, n := range []string{"1", "2", "3", "4"} {
				if l.ItemID == id(n) {
					r += n
				}
			}
		}
		return r
	}
	if p.Name != "Mix: eins/zwei" || p.Data.PlaylistMediaType != string(dto.MediaTypeAudio) || p.Data.OwnerUserId != u.ID || strings.Contains(filepath.Base(p.Path), "/") || !exists(p.Path) {
		t.Errorf("%+v", p)
	}
	same(t, "angelegt", order(), "12")
	do := func(what, want string, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(what, err)
		}
		same(t, what, order(), want)
	}
	do("angehängt", "123", b.AddToPlaylist(t.Context(), p.ID, []dto.ID{id("3")}, nil, u))
	do("vorne", "4123", b.AddToPlaylist(t.Context(), p.ID, []dto.ID{id("4")}, dto.P(0), u))
	do("nach hinten", "1234", b.MoveInPlaylist(t.Context(), p.ID, id("4"), 3, u))
	do("nach vorne", "3124", b.MoveInPlaylist(t.Context(), p.ID, id("3"), 0, u))
	do("Mitte", "1324", b.MoveInPlaylist(t.Context(), p.ID, id("3"), 1, u))
	do("Album", "13241234", b.AddToPlaylist(t.Context(), p.ID, []dto.ID{b.must("Musik/K/L").ID}, nil, u))
	do("ersetzt", "2", b.UpdatePlaylist(t.Context(), p.ID, u, PlaylistChange{Items: []dto.ID{id("2")}, Name: "Neu", Public: dto.P(true)}))
	i, _ := b.Store.Item(t.Context(), p.ID)
	same(t, "geändert", []any{i.Name, i.Data.OpenAccess, i.Data.OwnerUserId}, []any{"Neu", true, u.ID})
	do("unverändert", "2", b.UpdatePlaylist(t.Context(), p.ID, u, PlaylistChange{}))
	// Der Scan liest die Liste aus ihrem Ordner wieder genauso ein.
	b.scan()
	same(t, "nach dem Scan", order(), "2")
}

func TestPlaylistLimit(t *testing.T) {
	t.Parallel()
	b := songs(t, "K/L/1.mp3", "K/L/2.mp3")
	one, album := b.must("Musik/K/L/1.mp3").ID, b.must("Musik/K/L").ID
	u := &store.User{ID: dto.NewID(), Name: "eins"}
	u.Policy.EnableAllFolders = true
	p, err := b.CreatePlaylist(t.Context(), PlaylistOptions{Name: "Lang", Owner: u, Items: slices.Repeat([]dto.ID{album}, 3)})
	if err != nil {
		t.Fatal(err)
	}
	size := func() int {
		i, err := b.Store.Item(t.Context(), p.ID)
		if err != nil || i == nil {
			t.Fatal(i, err)
		}
		return len(i.Links)
	}
	same(t, "Album dreimal", size(), 6)
	refused := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, config.ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
		same(t, what, size(), 6)
	}
	refused("in sich selbst", b.AddToPlaylist(t.Context(), p.ID, []dto.ID{one, p.ID}, nil, u))
	refused("durch sich selbst ersetzt", b.UpdatePlaylist(t.Context(), p.ID, u, PlaylistChange{Items: []dto.ID{p.ID}}))
	refused("zu viele Angaben", b.AddToPlaylist(t.Context(), p.ID, slices.Repeat([]dto.ID{one}, maxPlaylistTitles+1), nil, u))
	refused("zu viele Titel", b.AddToPlaylist(t.Context(), p.ID, slices.Repeat([]dto.ID{album}, maxPlaylistTitles/2+1), nil, u))
	refused("zu viele zusammen", b.AddToPlaylist(t.Context(), p.ID, slices.Repeat([]dto.ID{one}, maxPlaylistTitles-5), nil, u))
	if _, err := b.CreatePlaylist(t.Context(), PlaylistOptions{Name: "Neu", Owner: u, Items: slices.Repeat([]dto.ID{one}, maxPlaylistTitles+1)}); !errors.Is(err, config.ErrInvalid) {
		t.Errorf("neue Liste: %v", err)
	}
}

func TestCollections(t *testing.T) {
	t.Parallel()
	b := newBed(t, nil).sources().file("Filme/A (2001)/A (2001).mkv", "Filme/B (2002)/B (2002).mkv")
	b.library("Filme", dto.CollectionTypeOptionsMovies, "Filme")
	b.scan()
	one, two := b.must("Filme/A (2001)/A (2001).mkv").ID, b.must("Filme/B (2002)/B (2002).mkv").ID
	c, err := b.CreateCollection(t.Context(), "Reihe", false, nil, one, two)
	if err != nil {
		t.Fatal(err)
	}
	links := func() []dto.ID {
		i, err := b.Store.Item(t.Context(), c.ID)
		if err != nil || i == nil {
			t.Fatal(i, err)
		}
		return linkedIDs(i)
	}
	if err := b.RemoveFromCollection(t.Context(), c.ID, []dto.ID{one}); err != nil {
		t.Fatal(err)
	}
	same(t, "entfernt", links(), []dto.ID{two})
	b.scan()
	same(t, "nach dem Scan", links(), []dto.ID{two})
	if err := b.RemoveFromCollection(t.Context(), one, []dto.ID{two}); !errors.Is(err, config.ErrInvalid) {
		t.Error("keine Sammlung:", err)
	}
}
