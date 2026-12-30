package api

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/online"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Suche bei Anbietern: „Identifizieren“ (ItemLookupController) und Bilder (RemoteImageController).

func (s *Server) registerEditLookup() {
	for op, k := range map[string]store.Kind{
		"GetMovieRemoteSearchResults": dto.BaseItemKindMovie, "GetTrailerRemoteSearchResults": dto.BaseItemKindTrailer,
		"GetMusicVideoRemoteSearchResults": dto.BaseItemKindMusicVideo, "GetSeriesRemoteSearchResults": dto.BaseItemKindSeries,
		"GetBoxSetRemoteSearchResults": dto.BaseItemKindBoxSet, "GetMusicArtistRemoteSearchResults": dto.BaseItemKindMusicArtist,
		"GetMusicAlbumRemoteSearchResults": dto.BaseItemKindMusicAlbum, "GetPersonRemoteSearchResults": dto.BaseItemKindPerson,
		"GetBookRemoteSearchResults": dto.BaseItemKindBook,
	} {
		s.on(op, func(c *Ctx) error { return s.remoteSearch(c, k) })
	}
	s.on("ApplySearchCriteria", s.applySearch)
	s.on("GetRemoteImages", s.remoteImages)
	s.on("GetRemoteImageProviders", func(c *Ctx) error {
		i, err := c.ItemParam("itemId")
		if err != nil {
			return err
		}
		return c.JSON(s.Library.ImageProviders(c.R.Context(), i))
	})
	s.on("DownloadRemoteImage", s.downloadImage)
}

// searchBody vereint die neun Suchanfragen des Originals (RemoteSearchQuery<MovieInfo>, <AlbumInfo> …). Path fehlt mit Absicht: Pfade gehen nie an Anbieter.
type searchBody struct {
	IncludeDisabledProviders bool   `json:"IncludeDisabledProviders"`
	ItemId                   dto.ID `json:"ItemId"`
	SearchProviderName       string `json:"SearchProviderName"`
	SearchInfo               *struct {
		Name                string            `json:"Name"`
		Year                *int              `json:"Year"`
		ProviderIds         map[string]string `json:"ProviderIds"`
		ArtistProviderIds   map[string]string `json:"ArtistProviderIds"`
		AlbumArtists        []string          `json:"AlbumArtists"`
		MetadataLanguage    string            `json:"MetadataLanguage"`
		MetadataCountryCode string            `json:"MetadataCountryCode"`
		IndexNumber         *int              `json:"IndexNumber"`
		ParentIndexNumber   *int              `json:"ParentIndexNumber"`
		PremiereDate        *dto.Time         `json:"PremiereDate"`
		SeriesName          string            `json:"SeriesName"`
	} `json:"SearchInfo"`
}

func (s *Server) remoteSearch(c *Ctx, k store.Kind) error {
	var b searchBody
	if err := c.Body(&b); err != nil {
		return err
	}
	if b.SearchInfo == nil {
		return badField("SearchInfo", "The SearchInfo field is required.")
	}
	ctx, x := c.R.Context(), b.SearchInfo
	q := library.SearchQuery{Provider: b.SearchProviderName, Disabled: b.IncludeDisabledProviders, Lookup: metadata.Lookup{Kind: k, Name: strings.TrimSpace(x.Name),
		Year: x.Year, ProviderIDs: map[string]string{}, Language: x.MetadataLanguage, Country: x.MetadataCountryCode, IndexNumber: x.IndexNumber,
		ParentIndexNumber: x.ParentIndexNumber, AlbumArtists: x.AlbumArtists, SeriesName: x.SeriesName}}
	maps.Copy(q.ProviderIDs, x.ProviderIds)
	if id := x.ArtistProviderIds["MusicBrainzArtist"]; id != "" && q.ProviderIDs["MusicBrainzAlbumArtist"] == "" {
		q.ProviderIDs["MusicBrainzAlbumArtist"] = id
	}
	if x.PremiereDate != nil {
		q.PremiereDate = *x.PremiereDate
	}
	if !b.ItemId.IsEmpty() {
		i, err := s.Item(ctx, b.ItemId, c.User())
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		q.Item = i
	}
	l, err := s.Library.Search(ctx, q)
	if err != nil {
		return err
	}
	return c.JSON(l)
}

func (s *Server) applySearch(c *Ctx) error {
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	var r dto.RemoteSearchResult
	if err := c.Body(&r); err != nil {
		return err
	}
	s.Log.Info("Eintrag wird neu zugeordnet", "eintrag", i.Name, "id", i.ID.String(), "kennungen", r.ProviderIds)
	if err := s.Library.Identify(context.WithoutCancel(c.R.Context()), i.ID, r, c.BoolOr("replaceAllImages", true)); err != nil {
		return err
	}
	return c.NoContent()
}

func (s *Server) remoteImages(c *Ctx) error {
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	ctx := c.R.Context()
	typ, _ := EnumOf[dto.ImageType](c, "type")
	l, err := s.Library.RemoteImages(ctx, i, library.ImageQuery{Provider: c.Str("providerName"), Type: typ, AllLanguages: c.BoolOr("includeAllLanguages", false)})
	if err != nil {
		return err
	}
	r := dto.RemoteImageResult{TotalRecordCount: len(l), Images: []dto.RemoteImageInfo{}, Providers: []string{}}
	for _, p := range s.Library.ImageProviders(ctx, i) {
		if (typ == "" || slices.Contains(p.SupportedImages, typ)) && !slices.Contains(r.Providers, p.Name) {
			r.Providers = append(r.Providers, p.Name)
		}
	}
	if n := c.Int("startIndex"); n != nil {
		l = l[min(max(*n, 0), len(l)):]
	}
	if n := c.Int("limit"); n != nil {
		l = l[:min(max(*n, 0), len(l))]
	}
	size := func(n int) *int {
		if n <= 0 {
			return nil
		}
		return &n
	}
	for _, b := range l {
		x := dto.RemoteImageInfo{ProviderName: b.Provider, Url: b.URL, ThumbnailUrl: b.ThumbURL, Type: b.Type, Width: size(b.Width), Height: size(b.Height), Language: b.Language,
			CommunityRating: b.Rating, VoteCount: b.VoteCount, RatingType: b.RatingType}
		if x.RatingType == "" {
			x.RatingType = dto.RatingTypeScore
		}
		r.Images = append(r.Images, x)
	}
	return c.JSON(r)
}

func (s *Server) downloadImage(c *Ctx) error {
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	typ, url := NeedEnum[dto.ImageType](c, "type"), c.Need("imageUrl")
	ctx := context.WithoutCancel(c.R.Context())
	i, err = s.Library.Edit(ctx, i.ID, event.ReasonImages, func(i *store.Item) error { return s.Library.DownloadImage(ctx, i, typ, url) })
	var status *online.StatusError
	switch {
	case errors.Is(err, online.ErrBlocked):
		return Bad("Diese Adresse ist nicht erlaubt")
	case errors.Is(err, images.ErrNoImage), errors.As(err, &status) && status.Status == http.StatusNotFound:
		return ErrNotFound
	case err != nil:
		return err
	case i == nil:
		return ErrNotFound
	}
	return c.NoContent()
}
