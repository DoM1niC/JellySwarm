package library

import (
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Nach MetadataServiceTests.cs, EpisodeMetadataServiceTests.cs und MetadataLanguageUtilsTests.cs.

func TestMergeSettings(t *testing.T) {
	t.Parallel()
	neu, old := dto.Now(), dto.At(time.Unix(0, 0))
	for _, x := range []struct{ settings, noDate bool }{{false, false}, {true, false}, {true, true}} {
		from := &store.Item{Kind: dto.BaseItemKindMovie, LockedFields: []dto.MetadataField{dto.MetadataFieldGenres, dto.MetadataFieldCast}, IsLocked: true,
			PreferredMetadataCountryCode: "new", PreferredMetadataLanguage: "new", DateCreated: neu}
		if x.noDate {
			from.DateCreated = dto.Time{}
		}
		to := &store.Item{Kind: dto.BaseItemKindMovie, LockedFields: []dto.MetadataField{dto.MetadataFieldGenres}, PreferredMetadataCountryCode: "old",
			PreferredMetadataLanguage: "old", DateCreated: old}
		merge(&gathered{Item: from}, &gathered{Item: to}, nil, true, x.settings, false)
		want := []any{[]dto.MetadataField{dto.MetadataFieldGenres}, false, "old", "old", old}
		if x.settings {
			want = []any{from.LockedFields, true, "new", "new", neu}
		}
		if x.noDate {
			want[4] = old
		}
		same(t, "Einstellungen", []any{to.LockedFields, to.IsLocked, to.PreferredMetadataCountryCode, to.PreferredMetadataLanguage, to.DateCreated}, want)
	}
}

func TestMergeFields(t *testing.T) {
	t.Parallel()
	type field struct {
		name     string
		kind     store.Kind
		at       func(i *store.Item) any // Zeiger auf das Feld
		old, new any
		lock     dto.MetadataField
		keeps    bool // ein leerer neuer Wert ersetzt nicht
	}
	series, movie, audio := dto.BaseItemKindSeries, dto.BaseItemKindMovie, dto.BaseItemKindAudio
	old, neu := dto.At(time.Unix(0, 0)), dto.Now()
	list := func(at func(i *store.Item) *[]string, name string, lock dto.MetadataField) field {
		return field{name: name, kind: audio, at: func(i *store.Item) any { return at(i) }, old: []string{"Old"}, new: []string{"New"}, lock: lock}
	}
	fields := []field{
		{"Name", series, func(i *store.Item) any { return &i.Name }, "Old", "New", dto.MetadataFieldName, true},
		{"OriginalTitle", series, func(i *store.Item) any { return &i.OriginalTitle }, "Old", "New", "", false},
		{"OfficialRating", series, func(i *store.Item) any { return &i.OfficialRating }, "Old", "New", dto.MetadataFieldOfficialRating, false},
		{"CustomRating", series, func(i *store.Item) any { return &i.CustomRating }, "Old", "New", "", false},
		{"Tagline", series, func(i *store.Item) any { return &i.Tagline }, "Old", "New", "", false},
		{"Overview", series, func(i *store.Item) any { return &i.Overview }, "Old", "New", dto.MetadataFieldOverview, false},
		{"DisplayOrder", series, func(i *store.Item) any { return &i.Data.DisplayOrder }, "Old", "New", "", true},
		{"ForcedSortName", series, func(i *store.Item) any { return &i.ForcedSortName }, "Old", "New", "", true},
		{"IndexNumber", movie, func(i *store.Item) any { return &i.IndexNumber }, dto.P(1), dto.P(2), "", false},
		{"ParentIndexNumber", movie, func(i *store.Item) any { return &i.ParentIndexNumber }, dto.P(1), dto.P(2), "", false},
		{"ProductionYear", movie, func(i *store.Item) any { return &i.ProductionYear }, dto.P(1), dto.P(2), "", false},
		{"EndDate", movie, func(i *store.Item) any { return &i.EndDate }, old, neu, "", false},
		{"PremiereDate", movie, func(i *store.Item) any { return &i.PremiereDate }, old, neu, "", false},
		{"Video3DFormat", movie, func(i *store.Item) any { return &i.Data.Video3DFormat }, dto.Video3DFormatHalfSideBySide, dto.Video3DFormatFullSideBySide, "", true},
		{"RemoteTrailers", movie, func(i *store.Item) any { return &i.Data.RemoteTrailers }, []store.Trailer{{Url: "1"}}, []store.Trailer{{Url: "2"}}, "", false},
		list(func(i *store.Item) *[]string { return &i.Genres }, "Genres", dto.MetadataFieldGenres),
		list(func(i *store.Item) *[]string { return &i.Studios }, "Studios", dto.MetadataFieldStudios),
		list(func(i *store.Item) *[]string { return &i.Tags }, "Tags", dto.MetadataFieldTags),
		list(func(i *store.Item) *[]string { return &i.ProductionLocations }, "ProductionLocations", dto.MetadataFieldProductionLocations),
		list(func(i *store.Item) *[]string { return &i.AlbumArtists }, "AlbumArtists", ""),
	}
	for _, f := range fields {
		zero := reflect.Zero(reflect.TypeOf(f.new)).Interface()
		taken := func(old, new any, locked, replace bool) bool {
			from, to := &store.Item{Kind: f.kind}, &store.Item{Kind: f.kind}
			reflect.ValueOf(f.at(from)).Elem().Set(reflect.ValueOf(new))
			reflect.ValueOf(f.at(to)).Elem().Set(reflect.ValueOf(old))
			var l []dto.MetadataField
			if locked {
				l = append(l, f.lock)
			}
			merge(&gathered{Item: from}, &gathered{Item: to}, l, replace, false, false)
			got := reflect.ValueOf(f.at(to)).Elem()
			if got.Kind() == reflect.Slice && got.Len() == 0 {
				return reflect.ValueOf(new).Len() == 0
			}
			return reflect.DeepEqual(got.Interface(), new)
		}
		for _, x := range []struct {
			what          string
			old, new      any
			lock, replace bool
			want          bool
		}{
			{"vorhanden", f.old, f.new, false, false, false},
			{"ersetzen", f.old, f.new, false, true, true},
			{"Lücke", zero, f.new, false, false, true},
			{"gesperrt ersetzen", f.old, f.new, true, true, false},
			{"gesperrte Lücke", zero, f.new, true, false, false},
			{"durch nichts ersetzen", f.old, zero, false, true, !f.keeps},
		} {
			if x.lock && f.lock == "" {
				continue
			}
			if got := taken(x.old, x.new, x.lock, x.replace); got != x.want {
				t.Errorf("%s, %s: übernommen %v", f.name, x.what, got)
			}
		}
	}
}

func TestMergeProviderIDs(t *testing.T) {
	t.Parallel()
	for _, x := range []struct {
		old, new map[string]string
		replace  bool
		want     map[string]string
	}{
		{map[string]string{"p1": "1"}, map[string]string{"p1": "2"}, false, map[string]string{"p1": "1"}},
		{map[string]string{"p1": "1"}, map[string]string{"p1": "2"}, true, map[string]string{"p1": "2"}},
		{map[string]string{"p1": "1"}, map[string]string{"p1": "2", "p2": "3"}, false, map[string]string{"p1": "1", "p2": "3"}},
		{map[string]string{"p1": "1"}, nil, true, map[string]string{"p1": "1"}},
		{map[string]string{"Tmdb": "nm0000123"}, map[string]string{"Tmdb": "12", "Imdb": "tt0113375"}, false, map[string]string{"Tmdb": "12", "Imdb": "tt0113375"}},
		{map[string]string{}, map[string]string{"Tmdb": "nm0000123"}, true, map[string]string{}},
	} {
		to := &store.Item{ProviderIDs: x.old}
		merge(&gathered{Item: &store.Item{ProviderIDs: x.new}}, &gathered{Item: to}, nil, x.replace, false, false)
		if !maps.Equal(to.ProviderIDs, x.want) {
			t.Errorf("%v statt %v", to.ProviderIDs, x.want)
		}
	}
}

func TestMergePeople(t *testing.T) {
	t.Parallel()
	have := func() []store.Person {
		return []store.Person{{Name: "Name 1", ProviderIDs: map[string]string{"P1": "1234"}}}
	}
	do := func(old, new []store.Person, replace bool, locked ...dto.MetadataField) []store.Person {
		to := &gathered{Item: &store.Item{Kind: dto.BaseItemKindMovie}, People: old}
		merge(&gathered{Item: &store.Item{Kind: dto.BaseItemKindMovie}, People: new}, to, locked, replace, false, false)
		return to.People
	}
	other := []store.Person{{Name: "Name 2"}}
	same(t, "neue kommen nicht dazu", do(have(), other, false), have())
	same(t, "ersetzen", do(have(), other, true), other)
	same(t, "leer", do([]store.Person{}, other, false), other)
	same(t, "unbekannt", do(nil, other, false), other)
	same(t, "gesperrt", do(have(), other, true, dto.MetadataFieldCast), have())
	same(t, "durch nichts ersetzen", len(do(have(), []store.Person{}, true)), 0)
	l := do(have(), []store.Person{{Name: "name 1", Role: "R", ImageURL: "U1", ProviderIDs: map[string]string{"P1": "5678", "P2": "5678"}}}, false)
	same(t, "ergänzen", l, []store.Person{{Name: "Name 1", Role: "R", ImageURL: "U1", ProviderIDs: map[string]string{"P1": "1234", "P2": "5678"}}})
	same(t, "Bild bleibt", do(l, []store.Person{{Name: "Name 1", ImageURL: "U2"}}, false)[0].ImageURL, "U1")
	// Dieselbe Person in zwei Rollen gehört der Reihe nach zusammen.
	l = do([]store.Person{{Name: "A"}, {Name: "A"}}, []store.Person{{Name: "A", Role: "eins"}, {Name: "Á", Role: "zwei"}}, false)
	same(t, "Doppelrolle", []string{l[0].Role, l[1].Role}, []string{"eins", "zwei"})
	for _, replace := range []bool{true, false} { // RefreshWithProviders_ForeignPersonProviderId_NotStored
		l = do([]store.Person{{Name: "Some Actor", Type: dto.PersonKindActor}}, []store.Person{{Name: "Some Actor", Type: dto.PersonKindActor,
			ProviderIDs: map[string]string{"Tmdb": "nm0000123", "Imdb": "nm0000123"}}}, replace)
		same(t, "fremde Kennung", l[0].ProviderIDs, map[string]string{"Imdb": "nm0000123"})
	}
}

func TestMergeEpisode(t *testing.T) {
	t.Parallel()
	for _, x := range []struct {
		from, to *int
		settings bool
		want     int
	}{{dto.P(2), dto.P(1), true, 2}, {dto.P(1), dto.P(2), false, 2}, {nil, dto.P(1), true, 1}} {
		to := &store.Item{Kind: dto.BaseItemKindEpisode, ParentIndexNumber: x.to}
		merge(&gathered{Item: &store.Item{Kind: dto.BaseItemKindEpisode, ParentIndexNumber: x.from}}, &gathered{Item: to}, nil, false, x.settings, false)
		same(t, "Staffel", *to.ParentIndexNumber, x.want)
	}
}

func TestEpisodeRange(t *testing.T) {
	t.Parallel()
	s := analyzeService(t)
	for _, x := range []struct {
		first     *int
		last      int
		wantRange bool
	}{{dto.P(2), 1, false}, {dto.P(22), 21, false}, {dto.P(21), 2, false}, {nil, 2, false}, {dto.P(1), 2, true}, {dto.P(1), 1, true}} {
		i := &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindEpisode, Name: "x", IndexNumber: x.first}
		i.Data.IndexNumberEnd = dto.P(x.last)
		r, err := s.newRun(t.Context(), i, RefreshOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.beforeSave(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		if (i.Data.IndexNumberEnd != nil) != x.wantRange || i.IndexNumber != x.first || !x.wantRange && r.reason&event.ReasonImport == 0 {
			t.Errorf("%v bis %d: %v, Grund %d", dto.V(x.first), x.last, i.Data.IndexNumberEnd, r.reason)
		}
	}
}

func TestSameLanguage(t *testing.T) {
	t.Parallel()
	for _, x := range []struct {
		got, want string
		same      bool
	}{{"es", "es", true}, {"es", "es-ES", true}, {"es-MX", "es-ES", true}, {"ES", "es", true}, {"en", "en", true}, {"en", "es-ES", false}, {"en", "es", false},
		{"", "es", true}, {"en", "", true}} {
		if sameLanguage(x.got, x.want) != x.same {
			t.Errorf("%q zu %q: %v", x.got, x.want, !x.same)
		}
	}
}

func TestProviderOrder(t *testing.T) {
	t.Parallel()
	all := []string{"P0", "P1", "P2"}
	id := func(s string) string { return s }
	for _, x := range []struct{ order, want []string }{{nil, all}, {[]string{"P1"}, []string{"P1", "P0", "P2"}}, {[]string{"P2", "P1", "P0"}, []string{"P2", "P1", "P0"}},
		{[]string{"unbekannt", "P2"}, []string{"P2", "P0", "P1"}}} {
		if got := arrange(all, x.order, id); !slices.Equal(got, x.want) {
			t.Errorf("%v: %v", x.order, got)
		}
	}
	if got := first(all, "p2", id); !slices.Equal(got, []string{"P2", "P0", "P1"}) {
		t.Error("gewählter Anbieter:", got)
	}
	// Legt die Bibliothek für die Art etwas fest, zählt nur sie; sonst der Server.
	k := dto.BaseItemKindMovie
	lib := &dto.LibraryOptions{TypeOptions: []dto.TypeOptions{{Type: "Movie", MetadataFetchers: []string{"P1"}, ImageFetchers: []string{"P2"}, MetadataFetcherOrder: []string{"P1"}}}}
	server := &dto.MetadataOptions{DisabledMetadataFetchers: []string{"p1"}, DisabledImageFetchers: []string{"P2"}, MetadataFetcherOrder: []string{"P2"}}
	c := choice{kind: k, library: lib, typ: &lib.TypeOptions[0], server: server}
	same(t, "Bibliothek", []any{c.metadataEnabled("p1"), c.metadataEnabled("P2"), c.imagesEnabled("P2"), c.imagesEnabled("P1"), c.order(false)}, []any{true, false, true, false, []string{"P1"}})
	c.typ = nil
	same(t, "Server", []any{c.metadataEnabled("P1"), c.metadataEnabled("P2"), c.imagesEnabled("P2"), c.imagesEnabled("P1"), c.order(false)}, []any{false, true, false, true, []string{"P2"}})
}
