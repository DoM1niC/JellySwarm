package library

import (
	"context"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// FetchVia lässt Bilder, deren Adresse mit prefix beginnt, von fetch holen statt aus dem Netz. Nur vor dem Start aufrufen.
func (s *Service) FetchVia(prefix string, fetch func(ctx context.Context, address string) ([]byte, error)) {
	s.FetchWhen(func(address string) bool { return strings.HasPrefix(address, prefix) }, fetch)
}

// FetchWhen ist FetchVia mit einer freien Bedingung.
func (s *Service) FetchWhen(match func(address string) bool, fetch func(ctx context.Context, address string) ([]byte, error)) {
	next := s.metadata.fetch
	s.metadata.fetch = func(ctx context.Context, address string) ([]byte, error) {
		if match(address) {
			return fetch(ctx, address)
		}
		return next(ctx, address)
	}
}

// Score trägt die Stufe der Altersfreigabe ein, nach der sich die Rechte richten.
func (s *Service) Score(i *store.Item) {
	rating := i.CustomRating
	if rating == "" {
		rating = i.OfficialRating
	}
	i.InheritedParentalRating, i.InheritedParentalSubRating = nil, nil
	if r := localize.RatingScore(rating, s.Config.Server().MetadataCountryCode); r != nil {
		i.InheritedParentalRating, i.InheritedParentalSubRating = dto.P(r.Score), r.SubScore
	}
}

// ForgetFiles löscht, was dieser Server zu entfernten Einträgen selbst abgelegt hat, etwa Bilder.
func (s *Service) ForgetFiles(items []*store.Item) {
	for _, i := range items {
		s.scanner.removeData(i)
	}
}
