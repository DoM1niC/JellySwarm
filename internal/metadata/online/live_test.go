package online

import (
	"os"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
)

// Gegen die echten Anbieter, nur mit LIVE=1.
func TestLive(t *testing.T) {
	if os.Getenv("LIVE") != "1" {
		t.Skip("nur mit LIVE=1")
	}
	set := New(Config{CacheDir: t.TempDir()})
	show := func(t *testing.T, r *metadata.Result) {
		t.Logf("%s: %s | %v | %v | %s | %.90s…", r.Provider, r.Item.Name, dto.V(r.Item.ProductionYear), r.Item.ProviderIDs, r.Language, r.Item.Overview)
	}
	title := func(t *testing.T, provider string, l metadata.Lookup, want, text string) *metadata.Result {
		t.Helper()
		r := fetch(t, set.provider(provider), l)
		show(t, r)
		contains(t, "Titel", r.Item.Name, want)
		contains(t, "Handlung", strings.ToLower(r.Item.Overview), strings.ToLower(text))
		return r
	}
	german := func(t *testing.T, r *metadata.Result) {
		t.Helper()
		if r.Language != "de" || r.Item.Overview == "" {
			t.Errorf("%s: keine deutsche Handlung (%s)", r.Item.Name, r.Language)
		}
	}

	t.Run("The Matrix 1999", func(t *testing.T) {
		l := lookup(dto.BaseItemKindMovie)
		l.Name, l.Year = "The Matrix", dto.P(1999)
		for _, p := range []string{tmdbName, tvdbName} {
			r := title(t, p, l, "Matrix", "")
			german(t, r)
			eq(t, "Imdb", r.Item.Provider(idImdb), "tt0133093")
		}
		l.ProviderIDs = map[string]string{"Tmdb": "603"}
		for _, p := range []string{tmdbName, fanartName} {
			in, err := set.images(p).Images(t.Context(), l)
			if t.Logf("%s: %d Bilder", p, len(in)); err != nil || len(in) == 0 {
				t.Error(p, err)
			}
		}
		if s, err := set.Similar(t.Context(), l, 10); err != nil || len(s) != 10 {
			t.Error("ähnliche Titel:", s, err)
		}
	})
	t.Run("Fight Club tt0137523", func(t *testing.T) {
		l := lookup(dto.BaseItemKindMovie)
		l.ProviderIDs = map[string]string{"Imdb": "tt0137523"}
		german(t, title(t, tmdbName, l, "Fight Club", ""))
		// TheTVDB hat hierzu keinen deutschen Text (Stand 12/2026): dann Englisch, und das Ergebnis sagt es auch.
		eq(t, "TheTVDB", title(t, tvdbName, l, "Fight Club", "").Language != "", true)
		eq(t, "OMDb", fetch(t, set.provider(omdbName), l).Item.Provider(idImdb), "tt0137523")
	})
	for _, s := range []struct {
		name     string
		episodes map[int]string
	}{
		{"Breaking Bad", map[int]string{1: "Der Einstieg", 2: "Die Katze ist im Sack", 3: "und der Sack ist im Fluss"}},
		{"Dark", map[int]string{1: "Geheimnisse"}},
		{"BoJack Horseman", map[int]string{2: ""}},
	} {
		t.Run(s.name, func(t *testing.T) {
			for _, p := range []string{tmdbName, tvdbName} {
				l := lookup(dto.BaseItemKindSeries)
				l.Name = s.name
				r := title(t, p, l, s.name, "")
				german(t, r)
				ids := r.Item.ProviderIDs
				for n, want := range s.episodes {
					l = lookup(dto.BaseItemKindEpisode)
					l.SeriesProviderIDs, l.ParentIndexNumber, l.IndexNumber = ids, dto.P(1), &n
					german(t, title(t, p, l, want, ""))
				}
			}
			l := lookup(dto.BaseItemKindSeries)
			l.Name = s.name
			l.ProviderIDs = map[string]string{"Imdb": title(t, tvmazeName, l, s.name, "").Item.Provider(idImdb)}
			title(t, tvmazeName, l, s.name, "")
		})
	}
	t.Run("Übrige", func(t *testing.T) {
		l := lookup(dto.BaseItemKindSeries)
		l.Name = "Attack on Titan"
		eq(t, "AniList", title(t, anilistName, l, "Attack on Titan", "").Item.Provider(idAniList), "16498")
		l = lookup(dto.BaseItemKindMusicAlbum)
		l.Name, l.AlbumArtists = "Nevermind", []string{"Nirvana"}
		l.ProviderIDs = title(t, mbName, l, "Nevermind", "").Item.ProviderIDs
		show(t, fetch(t, set.provider(audiodbName), l))
		l = lookup(dto.BaseItemKindStudio)
		l.Name = "HBO"
		if in, err := set.images(studiosName).Images(t.Context(), l); err != nil || len(in) != 1 {
			t.Error("Studio:", in, err)
		}
	})
}
