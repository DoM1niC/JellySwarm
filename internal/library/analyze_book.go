package library

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// book: Bei Büchern zählt eine Seite als 10000 Schritte „Laufzeit“, damit der Lesestand passt (ProbeProvider.FetchBookInfo).
func (x *analyzer) book(ctx context.Context, i *store.Item) error {
	switch ext := strings.ToLower(filepath.Ext(i.Path)); {
	case ext == ".epub":
		i.RunTimeTicks = dto.P(int64(dto.TicksPerSecond)) // der Lesestand ist ein Anteil
	case slices.Contains([]string{".cb7", ".cbr", ".cbt", ".cbz", ".pdf"}, ext):
		n, err := probe.Pages(ctx, i.Path)
		if err != nil {
			return err
		}
		i.RunTimeTicks = dto.P(int64(n) * 10_000)
	}
	return nil
}
