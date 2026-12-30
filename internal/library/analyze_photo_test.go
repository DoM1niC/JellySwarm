package library

import (
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func TestPhoto(t *testing.T) {
	t.Parallel()
	const one, broken = "Fotos/Urlaub/bild1.jpg", "Fotos/Urlaub/kaputt.jpg"
	b := newBed(t, nil).file(one, broken).sources()
	b.metadata.analyze = b.Analyze
	path := filepath.Join(b.media, one)
	if err := os.WriteFile(path, plainJPEG(80, 60, color.White), 0o644); err != nil {
		t.Fatal(err)
	}
	b.library("Fotos", dto.CollectionTypeOptionsHomevideos, "Fotos")
	b.scan()
	i := b.must(one)
	if p := i.Image(dto.ImageTypePrimary, 0); p == nil || p.Path != path || i.Width != 80 || i.Height != 60 {
		t.Fatalf("%+v %d×%d", p, i.Width, i.Height)
	}
	if p := b.must(broken).Image(dto.ImageTypePrimary, 0); p == nil {
		t.Error("unlesbares Foto ohne Bild")
	}
	// Bestand aus einer Fassung, die Fotos kein Bild gab: „Metadaten aktualisieren“ holt es nach, ein Durchlauf danach ändert nichts.
	i.Images = nil
	if err := b.Store.Save(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	b.refresh(i, gaps)
	if i = b.must(one); i.Image(dto.ImageTypePrimary, 0) == nil {
		t.Fatal("nicht nachgeholt")
	}
	before := b.dump()
	b.scan()
	same(t, "unveränderter Durchlauf", b.dump(), before)
	// Weder „Bild entfernen“ noch „alle Bilder ersetzen“ darf das Foto löschen.
	if err := b.DeleteImage(t.Context(), i.ID, dto.ImageTypePrimary, 0); err != nil {
		t.Fatal(err)
	}
	o := full
	o.ReplaceAllImages, o.RemoveOldMetadata = true, true
	b.refresh(b.must(one), o)
	b.refresh(b.must(one), o)
	if i = b.must(one); !b.there(one) || i.Image(dto.ImageTypePrimary, 0) == nil {
		t.Errorf("Foto da: %v, Bild %+v", b.there(one), i.Images)
	}
}
