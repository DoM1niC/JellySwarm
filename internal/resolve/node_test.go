package resolve

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func TestTouched(t *testing.T) {
	t.Parallel()
	disk := t.TempDir()
	old, later, latest := time.Unix(1000, 0), time.Unix(2000, 0), time.Unix(3000, 0)
	at := func(when time.Time, paths ...string) {
		t.Helper()
		for _, p := range paths {
			if err := os.Chtimes(filepath.Join(disk, p), when, when); err != nil {
				t.Fatal(err)
			}
		}
	}
	files := []string{"f/A (2001)/A (2001).mkv", "f/A (2001)/movie.nfo", "s/Serie/tvshow.nfo", "s/Serie/Season 1/S01E01.mkv"}
	for _, p := range files {
		p = filepath.Join(disk, p)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, nil, 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	at(old, append(files, "f/A (2001)", "f", "s/Serie/Season 1", "s/Serie", "s")...)
	touched := func(root, ctype string, kind store.Kind) (when time.Time) {
		t.Helper()
		walk(resolveTree(t, Disk{Root: disk}, root, ctype), func(n *Node) {
			if n.Item.Kind == kind {
				when = n.Touched
			}
		})
		return when
	}
	want := func(what string, got, want time.Time) {
		t.Helper()
		if !got.Equal(want) {
			t.Errorf("%s: %v statt %v", what, got.Unix(), want.Unix())
		}
	}
	want("unverändert", touched("/f", "movies", dto.BaseItemKindMovie), old)
	at(latest, files[0]) // eine neue Videodatei erkennt der Scanner an Größe und Zeit
	want("Video", touched("/f", "movies", dto.BaseItemKindMovie), old)
	at(later, files[1])
	want("NFO", touched("/f", "movies", dto.BaseItemKindMovie), later)
	at(latest, "f/A (2001)")
	want("Ordner", touched("/f", "movies", dto.BaseItemKindMovie), latest)

	want("Staffel", touched("/s", "tvshows", dto.BaseItemKindSeason), old)
	at(later, files[2]) // Bilder und Angaben der Staffel dürfen bei der Serie liegen
	want("Staffel nach Änderung an der Serie", touched("/s", "tvshows", dto.BaseItemKindSeason), later)
	want("Folge", touched("/s", "tvshows", dto.BaseItemKindEpisode), old)
}

func TestExtraFileName(t *testing.T) {
	t.Parallel()
	n := resolveTree(t, newFS("/f/A (2001)/A (2001).mkv", "/f/A (2001)/A (2001)-trailer.mkv", "/f/A (2001)/trailers/Teaser.mkv", "/f/A (2001)/trailer.mkv"), "/f", "movies")
	got := map[string]string{}
	walk(n, func(n *Node) {
		if n.Item.ExtraType != nil {
			got[n.Item.Path] = n.FileName + "|" + n.Item.Name
		}
	})
	for path, want := range map[string]string{
		"/f/A (2001)/A (2001)-trailer.mkv": "A|Trailer",
		"/f/A (2001)/trailer.mkv":          "trailer|Trailer 2",
		"/f/A (2001)/trailers/Teaser.mkv":  "Teaser|Teaser",
	} {
		if got[path] != want {
			t.Errorf("%s: %q statt %q", path, got[path], want)
		}
	}
}

func TestResolvePlaylists(t *testing.T) {
	t.Parallel()
	folder := &store.Item{ID: dto.MD5ID("listen"), Kind: dto.BaseItemKindPlaylistsFolder, Path: "/d/playlists", Name: "Playlists", IsFolder: true}
	r := &Resolver{FS: newFS("/d/playlists/Mein Mix/playlist.xml", "/d/playlists/Ohne Datei/", "/d/playlists/Mein Mix/folder.jpg"), DataPath: "/d"}
	n, err := r.ResolvePlaylists(t.Context(), folder)
	if err != nil {
		t.Fatal(err)
	}
	if n.Item != folder || len(n.Children) != 2 {
		t.Fatalf("%d Wiedergabelisten unter %v", len(n.Children), n.Item.Path)
	}
	for i, name := range []string{"Mein Mix", "Ohne Datei"} {
		if c := n.Children[i]; c.Item.Kind != dto.BaseItemKindPlaylist || c.Item.Name != name || c.Item.ParentID != folder.ID || len(c.Children) > 0 {
			t.Errorf("%s: %+v", name, c.Item)
		}
	}
	r = &Resolver{FS: newFS("/d/anderes/x")}
	if _, err := r.ResolvePlaylists(t.Context(), folder); err == nil {
		t.Error("fehlender Ordner nicht gemeldet")
	}
}
