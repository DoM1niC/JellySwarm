package store

import (
	"slices"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// AiredEpisodeOrderComparer und FilterEpisodesBySeason: Specials stehen dort, wo sie ausgestrahlt wurden.
func TestSeriesEpisodes(t *testing.T) {
	t.Parallel()
	s := referenz(t)
	ctx := t.Context()
	l, err := s.Users(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u := l[0]
	id := dto.MustID
	serie, special := id("2a34b3e06ee118fa816641f4932b37ff"), id("b6a59bdede897535b3c00d1f1427bd74")
	e11, e12, e13 := id("6aef81ecb2e7dc25c117d2a02617d167"), id("fdf4ed685bee31ffb0ef8783d4ec55cf"), id("5a67260bbd2502e99c14532995124210")
	i, err := s.Item(ctx, serie)
	if err != nil || i == nil {
		t.Fatal(err)
	}
	folgen := func(specials bool) (ids []dto.ID) {
		t.Helper()
		l, err := s.SeriesEpisodes(ctx, u, i, specials, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range l {
			ids = append(ids, e.ID)
		}
		return ids
	}
	if f := folgen(true); len(f) != 6 || f[0] != special || !slices.Equal(f[1:4], []dto.ID{e11, e12, e13}) {
		t.Errorf("%v", f)
	}
	for name, x := range map[string]struct {
		f    func(*Item)
		soll []dto.ID
	}{
		"vor Folge 2":     {func(i *Item) { i.Data.AirsBeforeSeasonNumber, i.Data.AirsBeforeEpisodeNumber = dto.P(1), dto.P(2) }, []dto.ID{e11, special, e12, e13}},
		"vor Staffel 1":   {func(i *Item) { i.Data.AirsBeforeSeasonNumber = dto.P(1) }, []dto.ID{special, e11, e12, e13}},
		"nach Staffel 1":  {func(i *Item) { i.Data.AirsAfterSeasonNumber = dto.P(1) }, []dto.ID{e11, e12, e13, special}},
		"nur im Vorspann": {func(i *Item) {}, []dto.ID{special, e11, e12, e13}},
	} {
		k, err := s.Item(ctx, special)
		if err != nil {
			t.Fatal(err)
		}
		k.Data.AirsAfterSeasonNumber, k.Data.AirsBeforeSeasonNumber, k.Data.AirsBeforeEpisodeNumber = nil, nil, nil
		x.f(k)
		if err := s.Save(ctx, k); err != nil {
			t.Fatal(err)
		}
		if f := folgen(true); len(f) != 6 || !slices.Equal(f[:4], x.soll) {
			t.Errorf("%s: %v", name, f)
		}
		if f := folgen(false); len(f) != 6 || f[0] != special {
			t.Errorf("%s ohne Specials: %v", name, f)
		}
	}
}

// UserDataManagerTests: Es zählt der Stand unter dem ersten heutigen Schlüssel, unter alten nur, wenn es sonst keinen gibt.
func TestUserDataKeyOrder(t *testing.T) {
	t.Parallel()
	s := referenz(t)
	ctx := t.Context()
	l, err := s.Users(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, andere := l[0], NewUser("andere")
	if err := s.AddUser(ctx, andere); err != nil {
		t.Fatal(err)
	}
	const alt = "Author-Old Album-0001Old File Name"
	schreibe := func(i *Item, user dto.ID, key string, pos int64) {
		t.Helper()
		if _, err := s.DB.Exec(ctx, upsertUserData, (&UserData{ItemID: i.ID, UserID: user, Key: key, PlaybackPositionTicks: pos}).values()...); err != nil {
			t.Fatal(err)
		}
	}
	for name, x := range map[string]struct {
		zeilen func(i *Item, keys []string)
		pos    int64
	}{
		"heutiger vor altem":   {func(i *Item, k []string) { schreibe(i, u.ID, alt, 111); schreibe(i, u.ID, k[0], 222) }, 222},
		"zweiter vor altem":    {func(i *Item, k []string) { schreibe(i, u.ID, alt, 111); schreibe(i, u.ID, k[1], 333) }, 333},
		"erster vor zweitem":   {func(i *Item, k []string) { schreibe(i, u.ID, k[1], 111); schreibe(i, u.ID, k[0], 222) }, 222},
		"nur alter":            {func(i *Item, k []string) { schreibe(i, u.ID, alt, 111) }, 111},
		"keiner":               {func(i *Item, k []string) {}, 0},
		"anderer Benutzer":     {func(i *Item, k []string) { schreibe(i, andere.ID, k[0], 999); schreibe(i, u.ID, k[0], 222) }, 222},
		"nur anderer Benutzer": {func(i *Item, k []string) { schreibe(i, andere.ID, k[0], 999) }, 0},
	} {
		i := &Item{ID: dto.NewID(), Kind: dto.BaseItemKindAudioBook, Name: "Book Title", Album: "Series", AlbumArtists: []string{"Author"}, IndexNumber: dto.P(1), Path: "/" + name}
		if err := s.Save(ctx, i); err != nil {
			t.Fatal(err)
		}
		k, err := s.KeysOf(ctx, i)
		if err != nil || !slices.Equal(k, []string{"Author-Series-0001Book Title", i.ID.Dashed()}) {
			t.Fatal(k, err)
		}
		x.zeilen(i, k)
		d, err := s.UserData(ctx, u.ID, i)
		if err != nil || d.PlaybackPositionTicks != x.pos {
			t.Errorf("%s: %+v %v", name, d, err)
		}
		if x.pos == 0 && d.Key != k[0] {
			t.Errorf("%s: Schlüssel %q", name, d.Key)
		}
		// Beim Speichern ziehen alle Zeilen mit, sonst hielte eine alte den Titel in „Weiterschauen“.
		d.Played, d.PlaybackPositionTicks = true, 0
		if err := s.SaveUserData(ctx, i, d); err != nil {
			t.Fatal(err)
		}
		var offen int
		if err := s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM "UserData" WHERE "ItemId" = ? AND "UserId" = ? AND ("PlaybackPositionTicks" <> 0 OR NOT "Played")`, i.ID, u.ID).Scan(&offen); err != nil || offen != 0 {
			t.Errorf("%s: %d Zeilen weichen ab, %v", name, offen, err)
		}
	}
}
