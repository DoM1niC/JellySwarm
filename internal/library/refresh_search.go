package library

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// SearchQuery ist eine Suche bei den Anbietern („Identifizieren“).
type SearchQuery struct {
	Item     *store.Item // nil = ohne Bezug zu einem Eintrag
	Provider string      // leer = alle
	Disabled bool        // auch abgeschaltete Anbieter
	metadata.Lookup
}

// stand ist ein Platzhalter für Fragen, die nur von der Art abhängen.
func (s *Service) stand(k store.Kind) *store.Item {
	return &store.Item{Kind: k, Path: filepath.Join(s.Config.Metadata(), "dummy")}
}

// Search fragt Anbieter nach passenden Titeln (GetRemoteSearchResults). Treffer mit gleicher Kennung werden zusammengefasst; Anbieter, die
// nicht antworten, fehlen. Pfade gehen nie nach außen.
func (s *Service) Search(ctx context.Context, q SearchQuery) ([]dto.RemoteSearchResult, error) {
	i, lib := s.stand(q.Kind), config.DefaultLibraryOptions()
	if q.Item != nil {
		i, lib = q.Item, s.libraryOptions(ctx, q.Item)
	}
	l := q.Lookup
	l.Path, l.IsAutomated = "", false
	if strings.TrimSpace(l.Language) == "" {
		l.Language = s.Config.Server().PreferredMetadataLanguage
	}
	if strings.TrimSpace(l.Country) == "" {
		l.Country = s.Config.Server().MetadataCountryCode
	}
	r := []dto.RemoteSearchResult{}
	c := s.choiceFor(lib, i.Kind)
	for _, p := range s.metadataProviders(i, c, true) {
		if q.Provider != "" && !strings.EqualFold(p.Name(), q.Provider) || !p.Supports(q.Kind) {
			continue
		}
		if !q.Disabled && !(i.Kind == dto.BaseItemKindMusicArtist && c.typ == nil) && !c.metadataEnabled(p.Name()) {
			continue
		}
		found, err := s.metadata.search(ctx, p, l)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			s.Log.Warn("Suche fehlgeschlagen", "anbieter", p.Name(), "fehler", err)
			continue
		}
		for _, f := range found {
			f.SearchProviderName = p.Name()
			n := slices.IndexFunc(r, func(o dto.RemoteSearchResult) bool { return sameTitle(o.ProviderIds, f.ProviderIds) })
			if n < 0 {
				r = append(r, f)
				continue
			}
			for k, v := range f.ProviderIds {
				if _, ok := r[n].ProviderIds[k]; !ok {
					r[n].ProviderIds[k] = v
				}
			}
			if strings.TrimSpace(r[n].ImageUrl) == "" {
				r[n].ImageUrl = f.ImageUrl
			}
		}
	}
	return r, nil
}

func sameTitle(a, b map[string]string) bool {
	for k, v := range a {
		if w := b[k]; v != "" && strings.EqualFold(v, w) {
			return true
		}
	}
	return false
}

func (x *refresher) search(ctx context.Context, p metadata.Provider, l metadata.Lookup) ([]dto.RemoteSearchResult, error) {
	release, err := x.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return p.Search(ctx, l)
}

// Identify übernimmt die Auswahl aus „Identifizieren“ (ApplySearchCriteria): Der Eintrag wird sofort neu geholt, sein Inhalt danach im Hintergrund.
func (s *Service) Identify(ctx context.Context, id dto.ID, r dto.RemoteSearchResult, replaceImages bool) error {
	i, err := s.Edit(ctx, id, event.ReasonEdit, func(i *store.Item) error {
		i.ProviderIDs = map[string]string{}
		addIDs(i.ProviderIDs, r.ProviderIds)
		return nil
	})
	if err != nil || i == nil {
		return err
	}
	o := RefreshOptions{Metadata: dto.MetadataRefreshModeFullRefresh, Images: dto.MetadataRefreshModeFullRefresh, ReplaceAllMetadata: true, ReplaceAllImages: replaceImages,
		RemoveOldMetadata: true, Identify: &r}
	reason, err := s.Refresh(ctx, i, o)
	if err != nil {
		return err
	}
	s.updated(ctx, reason, i)
	if i.IsFolder && !i.Is(dto.BaseItemKindBoxSet, dto.BaseItemKindPlaylist) {
		o.Identify, o.Recursive, o.inside = nil, true, true
		s.QueueRefresh(id, o)
	}
	return nil
}

// Sources nennt, was es für eine Art gibt: Anbieter für Metadaten, Anbieter für Bilder und die Arten von Bildern, die sie liefern.
func (s *Service) Sources(k store.Kind) (fetchers, images []string, types []dto.ImageType) {
	i, c := s.stand(k), choice{kind: k, library: config.DefaultLibraryOptions()}
	for _, p := range s.metadataProviders(i, c, true) {
		fetchers = append(fetchers, p.Name())
	}
	for _, p := range s.imageSources(i, c, true, true) {
		images = append(images, p.name)
		for _, t := range p.types {
			if !slices.Contains(types, t) {
				types = append(types, t)
			}
		}
	}
	return fetchers, images, types
}
