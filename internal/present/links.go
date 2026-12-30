package present

import (
	"strconv"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// externalURLs verweist auf die Seiten der Anbieter, nach deren Namen sortiert (IExternalUrlProvider).
func (b *batch) externalURLs(i *store.Item) ([]dto.ExternalUrl, error) {
	l := []dto.ExternalUrl{}
	add := func(name, anfang, id, ende string) {
		if id != "" {
			l = append(l, dto.ExternalUrl{Name: name, Url: anfang + id + ende})
		}
	}
	var serie, staffel *store.Item
	if i.Is(dto.BaseItemKindSeason, dto.BaseItemKindEpisode) {
		var err error
		if serie, err = b.get(i.SeriesID); err != nil {
			return nil, err
		}
		if staffel, err = b.get(i.SeasonID); err != nil {
			return nil, err
		}
	}
	kennung := func(name string) string { return i.Provider(name) }
	const mb, audio = "https://musicbrainz.org", "https://www.theaudiodb.com/"
	person, album := i.Is(dto.BaseItemKindPerson, dto.BaseItemKindMusicArtist), i.Kind == dto.BaseItemKindMusicAlbum

	if i.Is(dto.BaseItemKindPerson, dto.BaseItemKindBook) {
		add("Comic Vine", "https://comicvine.gamespot.com/", kennung("ComicVine"), "")
	}
	if i.Kind == dto.BaseItemKindBook {
		add("Google Books", "https://books.google.com/books?id=", kennung("GoogleBooks"), "")
	}
	switch {
	case i.Kind == dto.BaseItemKindSeason:
		if serie != nil && i.IndexNumber != nil {
			add("IMDb", "https://www.imdb.com/title/", serie.Provider("Imdb"), "/episodes/?season="+strconv.Itoa(*i.IndexNumber))
		}
	case i.Kind == dto.BaseItemKindPerson:
		add("IMDb", "https://www.imdb.com/name/", kennung("Imdb"), "")
	default:
		add("IMDb", "https://www.imdb.com/title/", kennung("Imdb"), "")
	}
	if i.Kind == dto.BaseItemKindBook {
		add("ISBN", "https://search.worldcat.org/search?q=bn:", kennung("ISBN"), "")
	}
	if album {
		add("MusicBrainz Album", mb+"/release/", kennung("MusicBrainzAlbum"), "")
		add("MusicBrainz Album Artist", mb+"/artist/", kennung("MusicBrainzAlbumArtist"), "")
	}
	if person {
		add("MusicBrainz Artist", mb+"/artist/", kennung("MusicBrainzArtist"), "")
	}
	if album {
		add("MusicBrainz Release Group", mb+"/release-group/", kennung("MusicBrainzReleaseGroup"), "")
	}
	if i.IsAudio() {
		add("MusicBrainz Track", mb+"/track/", kennung("MusicBrainzTrack"), "")
	}
	if album {
		add("TheAudioDb Album", audio+"album/", kennung("AudioDbAlbum"), "")
	}
	if person {
		add("TheAudioDb Artist", audio+"artist/", kennung("AudioDbArtist"), "")
	}
	const tmdb = "https://www.themoviedb.org/"
	switch i.Kind {
	case dto.BaseItemKindSeries:
		add("TMDB", tmdb+"tv/", kennung("Tmdb"), "")
	case dto.BaseItemKindSeason, dto.BaseItemKindEpisode:
		// Nur bei der Zählung nach Ausstrahlung stimmen die Nummern mit TMDb überein.
		if serie == nil || serie.Data.DisplayOrder != "" && serie.Data.DisplayOrder != "originalAirDate" && serie.Data.DisplayOrder != "OriginalAirDate" {
			break
		}
		nummer := i.IndexNumber
		if i.Kind == dto.BaseItemKindEpisode {
			nummer = nil
			if staffel != nil {
				nummer = staffel.IndexNumber
			}
		}
		if nummer == nil || i.Kind == dto.BaseItemKindEpisode && i.IndexNumber == nil {
			break
		}
		ende := "/season/" + strconv.Itoa(*nummer)
		if i.Kind == dto.BaseItemKindEpisode {
			ende += "/episode/" + strconv.Itoa(*i.IndexNumber)
		}
		add("TMDB", tmdb+"tv/", serie.Provider("Tmdb"), ende)
	case dto.BaseItemKindMovie:
		add("TMDB", tmdb+"movie/", kennung("Tmdb"), "")
	case dto.BaseItemKindPerson:
		add("TMDB", tmdb+"person/", kennung("Tmdb"), "")
	case dto.BaseItemKindBoxSet:
		add("TMDB", tmdb+"collection/", kennung("Tmdb"), "")
	}
	if b.p.Trakt && kennung("Imdb") != "" {
		switch {
		case i.Kind == dto.BaseItemKindMovie:
			add("Trakt", "https://trakt.tv/movies/", kennung("Imdb"), "")
		case i.Kind == dto.BaseItemKindSeries:
			add("Trakt", "https://trakt.tv/shows/", kennung("Imdb"), "")
		case i.Kind == dto.BaseItemKindEpisode && serie != nil && i.ParentIndexNumber != nil && i.IndexNumber != nil:
			add("Trakt", "https://trakt.tv/shows/", serie.Provider("Imdb"), "/seasons/"+strconv.Itoa(*i.ParentIndexNumber)+"/episodes/"+strconv.Itoa(*i.IndexNumber))
		}
	}
	add("Zap2It", "http://tvlistings.zap2it.com/overview.html?programSeriesId=", kennung("Zap2It"), "")
	return l, nil
}
