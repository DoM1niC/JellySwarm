// Package present baut aus Einträgen die Antworten der API (DtoService des Originals).
package present

import (
	"context"
	"log/slog"
	"math"
	"slices"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/media"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Options entspricht DtoOptions: welche Felder eine Antwort enthält.
type Options struct {
	Fields           []dto.ItemFields // zusätzliche Felder
	All              bool             // alle Felder, wie bei einem einzelnen Eintrag
	Without          []dto.ItemFields // diese nie
	NoImages         bool
	ImageTypes       []dto.ImageType // leer = alle
	ImageTypeLimit   *int            // je Art, nil = unbegrenzt
	NoUserData       bool
	NoCurrentProgram bool         // bei Sendern: ohne die laufende Sendung
	Counted          *store.Query // bei Listen von Genres, Studios usw.: der Bereich, in dem ItemCounts zählt
}

// Full sind alle Felder (DtoOptions des Originals ohne Angaben).
var Full = Options{All: true}

func (o *Options) has(f dto.ItemFields) bool {
	if slices.Contains(o.Without, f) {
		return false
	}
	if o.All {
		return f != dto.ItemFieldsSeasonUserData && f != dto.ItemFieldsRefreshState
	}
	return slices.Contains(o.Fields, f)
}

// imageLimit ist GetImageLimit.
func (o *Options) imageLimit(t dto.ImageType) int {
	if o.NoImages || len(o.ImageTypes) > 0 && !slices.Contains(o.ImageTypes, t) {
		return 0
	}
	if o.ImageTypeLimit != nil {
		return *o.ImageTypeLimit
	}
	return math.MaxInt
}

// Service baut Antworten.
type Service struct {
	Config   *config.Manager
	Store    *store.Store
	Media    *media.Service
	Library  *library.Service
	ServerID string
	Log      *slog.Logger
	LiveTV   LiveTV // nil = ohne
	Trakt    bool   // Verweise auf trakt.tv, wie sie das Trakt-Plugin ergänzt
	// Scope liefert die obersten Ordner, die ein Benutzer sehen darf; api.New setzt es.
	Scope func(context.Context, *store.User) ([]dto.ID, error)
}

// Item baut die Antwort zu einem Eintrag; u ist nil bei API-Schlüsseln.
func (p *Service) Item(ctx context.Context, i *store.Item, u *store.User, o Options) (*dto.BaseItemDto, error) {
	l, err := p.Items(ctx, []*store.Item{i}, u, o)
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

// Items baut die Antworten zu vielen Einträgen in derselben Reihenfolge; Zugehöriges wird stapelweise geladen.
func (p *Service) Items(ctx context.Context, items []*store.Item, u *store.User, o Options) (dto.List[dto.BaseItemDto], error) {
	erg := make(dto.List[dto.BaseItemDto], len(items))
	if len(items) == 0 {
		return erg, nil
	}
	if i := slices.Index(items, nil); i >= 0 {
		return nil, ErrMissing
	}
	b := &batch{p: p, ctx: ctx, u: u, o: &o, items: items, known: map[dto.ID]*store.Item{}, tree: p.Store.NewTree(nil)}
	if err := b.load(); err != nil {
		return nil, err
	}
	for n, i := range items {
		if err := b.build(&erg[n], i); err != nil {
			return nil, err
		}
	}
	return erg, nil
}

// UserData ist die Antwort zu den Nutzerdaten eines Eintrags (GetUserDataDto) mit Fortschritt und Zahl der ungesehenen Titel.
func (p *Service) UserData(ctx context.Context, i *store.Item, u *store.User) (*dto.UserItemDataDto, error) {
	b := &batch{p: p, ctx: ctx, u: u, o: &Options{Fields: []dto.ItemFields{dto.ItemFieldsRecursiveItemCount}}, items: []*store.Item{i}}
	if err := b.loadUserData(); err != nil {
		return nil, err
	}
	d := &dto.BaseItemDto{}
	b.userData(d, i)
	return d.UserData, nil
}
