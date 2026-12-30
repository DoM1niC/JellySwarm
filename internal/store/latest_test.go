package store

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Eine ganze Staffel verdrängt in einer gemischten Bibliothek nicht die übrigen Neuzugänge.
func TestLatestMixed(t *testing.T) {
	t.Parallel()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s, now := New(d, Paths{}), time.Now()
	at := func(hours int) dto.Time { return dto.At(now.Add(-time.Duration(hours) * time.Hour)) }
	series := &Item{ID: dto.NewID(), Kind: dto.BaseItemKindSeries, Name: "Serie", IsFolder: true, PresentationUniqueKey: "serie", DateCreated: at(2)}
	twin := &Item{ID: dto.NewID(), Kind: dto.BaseItemKindSeries, Name: "Serie", IsFolder: true, PresentationUniqueKey: "serie", DateCreated: at(99)}
	season := &Item{ID: dto.NewID(), Kind: dto.BaseItemKindSeason, Name: "Staffel 1", IsFolder: true, SeriesID: series.ID, PresentationUniqueKey: "staffel", DateCreated: at(2)}
	items := []*Item{series, twin, season}
	for n := range 20 {
		items = append(items, &Item{ID: dto.NewID(), Kind: dto.BaseItemKindEpisode, Name: "Folge", SeriesName: "Serie", SeriesID: series.ID, SeasonID: season.ID, IndexNumber: dto.P(n + 1), PresentationUniqueKey: dto.NewID().String(), DateCreated: at(1)})
	}
	for n, name := range []string{"Neu", "Mittel", "Alt"} {
		items = append(items, &Item{ID: dto.NewID(), Kind: dto.BaseItemKindMovie, Name: name, PresentationUniqueKey: name, DateCreated: at(n * 3)})
	}
	if err := s.Save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	f := NewQuery(nil)
	f.IncludeTypes = []Kind{dto.BaseItemKindMovie, dto.BaseItemKindEpisode}
	l, err := s.LatestMixed(t.Context(), f, 3, Load{})
	var names []string
	for _, i := range l {
		names = append(names, i.Name)
	}
	if want := []string{"Neu", "Serie", "Mittel"}; err != nil || !slices.Equal(names, want) {
		t.Errorf("%v statt %v, %v", names, want, err)
	}
	m, err := s.SeriesFolders(t.Context(), []*Item{series, items[len(items)-1]})
	if err != nil || len(m) != 1 || len(m[series.ID]) != 2 || !slices.Contains(m[series.ID], twin.ID) {
		t.Error(m, err)
	}
}
