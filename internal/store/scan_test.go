package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Nicht nebenläufig: PostgreSQL teilt sich der Test mit den anderen.
func TestScanQueries(t *testing.T) {
	a := referenz(t)
	for name, s := range map[string]*Store{"sqlite": a, "postgres": postgres(t, a)} {
		if s != nil {
			t.Run(name, func(t *testing.T) { scanQueries(t, s) })
		}
	}
}

func scanQueries(t *testing.T, s *Store) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	all, name := alle(t, s), map[dto.ID]string{}
	for _, i := range all {
		name[i.ID] = i.Name
	}
	one := func(k Kind, n string) *Item {
		t.Helper()
		i := slices.IndexFunc(all, func(i *Item) bool { return i.Kind == k && i.Name == n && i.PrimaryVersionID.IsEmpty() })
		if i < 0 {
			t.Fatalf("%s %s fehlt", k, n)
		}
		return all[i]
	}
	names := func(ids []dto.ID) string {
		var l []string
		for _, id := range ids {
			l = append(l, name[id])
		}
		slices.Sort(l)
		return strings.Join(l, ", ")
	}
	same := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %s, erwartet %s", what, got, want)
		}
	}
	library := one(dto.BaseItemKindCollectionFolder, "Filme")
	films, series := one(dto.BaseItemKindFolder, "Filme"), one(dto.BaseItemKindFolder, "Serien")
	inception, matrix, heat := one(dto.BaseItemKindMovie, "Inception"), one(dto.BaseItemKindMovie, "Matrix"), one(dto.BaseItemKindMovie, "Heat (aus NFO)")

	rows, err := s.ScanRows(ctx, films.ID)
	must(err)
	var ids []dto.ID
	for id, r := range rows {
		ids = append(ids, id)
		i := all[slices.IndexFunc(all, func(i *Item) bool { return i.ID == id })]
		if r.Kind != i.Kind || r.Path != i.Path || r.OwnerID != i.OwnerID || r.PrimaryVersionID != i.PrimaryVersionID || dto.V(r.Size) != dto.V(i.Size) || r.Remote ||
			!r.DateModified.Equal(i.DateModified.Time) || !slices.Equal(r.Data.SubtitleFiles, i.Data.SubtitleFiles) {
			t.Errorf("Zeile %+v passt nicht zu %+v", r, i)
		}
	}
	same("Zeilen", names(ids), "Fight Club, Filme, Heat (aus NFO), Inception, Inception, Interstellar, Matrix, Trailer")
	l, err := s.ScanRowsByID(ctx, ids[:3])
	must(err)
	if len(l) != 3 {
		t.Errorf("%d statt 3 Zeilen", len(l))
	}

	below, err := s.Below(ctx, Load{}, series.ID)
	must(err)
	seen := map[dto.ID]bool{series.ID: true}
	for _, i := range below {
		if seen[i.ID] || !seen[i.ParentID] {
			t.Errorf("%s steht vor seinem Ordner oder doppelt", i.Name)
		}
		seen[i.ID] = true
	}
	same("darunter", fmt.Sprint(len(below)), "17")
	bad, err := s.SeriesItems(ctx, one(dto.BaseItemKindSeries, "Breaking Bad").ID)
	must(err)
	same("Breaking Bad", fmt.Sprint(len(bad)), "9")

	images, err := s.ImageFiles(ctx, films.ID, s.Paths.Metadata)
	must(err)
	if len(images[matrix.ID]) == 0 {
		t.Error("Bilder von Matrix fehlen")
	}
	images, err = s.ImageFiles(ctx, films.ID, s.Paths.Metadata+"x")
	must(err)
	same("fremde Bilder", fmt.Sprint(len(images)), "0")

	local, err := s.LocalVersions(ctx, inception.ID)
	must(err)
	linked, err := s.LinkedVersions(ctx, inception.ID)
	must(err)
	same("Fassungen", fmt.Sprint(names(local), len(linked)), "Inception0")

	for range 2 {
		must(s.SetVersions(ctx, inception.ID, local, []dto.ID{matrix.ID, dto.MD5ID("gibt es nicht")}))
	}
	i, err := s.Item(ctx, inception.ID)
	must(err)
	if want := []Link{{local[0], LinkLocalAlternateVersion}, {matrix.ID, LinkLinkedAlternateVersion}}; !slices.Equal(i.Links, want) {
		t.Errorf("Fassungen verknüpft: %v", i.Links)
	}

	artists, err := s.OwnArtists(ctx)
	must(err)
	if !artists["testkünstler"] {
		t.Errorf("Künstler: %v", artists)
	}
	for _, i := range all {
		if i.IsAudio() || i.Kind == dto.BaseItemKindMusicAlbum {
			must(s.SaveRemoteLinks(ctx, RemoteLink{ItemID: i.ID, Server: library.ID, Key: i.ID.String()}))
		}
	}
	artists, err = s.OwnArtists(ctx)
	must(err)
	same("nur noch fremde Künstler", fmt.Sprint(len(artists)), "0")

	inside := func() string {
		t.Helper()
		ids, err := s.ids(ctx, `SELECT "ItemId" FROM "AncestorIds" WHERE "ParentItemId" = ?`, library.ID)
		must(err)
		return names(ids)
	}
	must(s.LinkLibrary(ctx, library.ID, nil))
	same("ohne Ordner", inside(), "")
	for range 2 {
		must(s.LinkLibrary(ctx, library.ID, []dto.ID{films.ID}))
		same("mit Ordner", inside(), "Fight Club, Heat (aus NFO), Inception, Inception, Interstellar, Matrix, Trailer")
	}

	_, err = s.DB.Exec(ctx, `INSERT INTO "ItemValues" ("ItemValueId", "Type", "Value", "CleanValue") VALUES (?, 6, 'Probe-Erbe', 'probe erbe')`, matrix.ID)
	must(err)
	_, err = s.DB.Exec(ctx, `INSERT INTO "ItemValuesMap" ("ItemId", "ItemValueId") VALUES (?, ?)`, heat.ID, matrix.ID)
	must(err)
	count := func(q string) (n int) {
		t.Helper()
		must(s.DB.QueryRow(ctx, q).Scan(&n))
		return n
	}
	before := count(`SELECT COUNT(*) FROM "ItemValuesMap"`)
	must(s.ClearInheritedTags(ctx))
	same("vererbte Schlagworte", fmt.Sprint(before-count(`SELECT COUNT(*) FROM "ItemValuesMap"`)), "1")

	keys, err := s.KeysFor(ctx, []*Item{matrix, bad[len(bad)-1]})
	must(err)
	if !slices.Equal(keys[matrix.ID], UserDataKeys(matrix, nil)) || len(keys[bad[len(bad)-1].ID]) == 0 {
		t.Errorf("Schlüssel: %v", keys)
	}

	// Abgebrochen bleibt alles, wie es ist.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.LinkLibrary(gone, library.ID, nil); err == nil {
		t.Error("Abbruch nicht gemeldet")
	}
	same("nach Abbruch", fmt.Sprint(strings.Count(inside(), ",")), "6")
}
