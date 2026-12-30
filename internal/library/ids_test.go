package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Die Kennungen und Ordner müssen genau die sein, die ein echter Jellyfin 12.4 vergeben hat.
func TestNameID(t *testing.T) {
	t.Parallel()
	d := t.TempDir()
	p, err := config.NewPaths(d, filepath.Join(d, "config"), filepath.Join(d, "cache"), filepath.Join(d, "log"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.New(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../store/testdata/referenz.db")
	if err != nil {
		t.Fatal(err)
	}
	datei := filepath.Join(d, "referenz.db")
	if err := os.WriteFile(datei, b, 0o644); err != nil {
		t.Fatal(err)
	}
	x, err := db.Open(t.Context(), datei)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	s := store.New(x, store.Paths{Data: p.Program, Metadata: p.Metadata()})
	f := store.NewQuery(nil)
	for k := range nameFolders {
		f.IncludeTypes = append(f.IncludeTypes, k)
	}
	l, _, err := s.Find(t.Context(), f, store.Load{})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, i := range l {
		if !strings.HasPrefix(i.Path, p.Metadata()) {
			continue
		}
		n++
		if g := NamePath(c, i.Kind, i.Name); g != i.Path {
			t.Errorf("%s %s: %s statt %s", i.Kind, i.Name, g, i.Path)
		}
		if g := NameID(c, i.Kind, i.Name); g != i.ID {
			t.Errorf("%s %s: %s statt %s", i.Kind, i.Name, g, i.ID)
		}
	}
	if n < 20 {
		t.Errorf("nur %d Einträge geprüft", n)
	}
}

func TestNameFolder(t *testing.T) {
	t.Parallel()
	lang := nameFolder(strings.Repeat("ä", 100))
	if len(lang) > 128 || !strings.HasPrefix(lang, "ää") || filepath.Base(lang) != lang {
		t.Errorf("%q", lang)
	}
	for in, want := range map[string]string{"AC/DC": "AC DC", "Robert Downey Jr.": "Robert Downey Jr", " a:b? ": "a b", "R.E.M.": "R.E.M"} {
		if g := nameFolder(in); g != want {
			t.Errorf("%q: %q", in, g)
		}
	}
	if lowerInvariant("İÄß") != "İäß" || dto.MD5ID("a") == dto.MD5ID("b") {
		t.Error("Kleinschreibung")
	}
}
