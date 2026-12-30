package library

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/naming"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/probe/subtitle"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// SubtitleUpload ist eine hochgeladene Untertiteldatei.
type SubtitleUpload struct {
	Language, Format            string
	IsForced, IsHearingImpaired bool
	Data                        []byte
}

// UploadSubtitle legt eine Untertiteldatei neben dem Video oder im Metadatenordner ab (SubtitleManager.UploadSubtitle). Eine vorhandene bleibt,
// die neue bekommt dann eine Nummer. Danach ist das Video zu aktualisieren. probe.ErrUnsupported heißt: Angaben unbrauchbar.
func (s *Service) UploadSubtitle(ctx context.Context, i *store.Item, u SubtitleUpload) (string, error) {
	format, language := strings.ToLower(u.Format), strings.ToLower(u.Language)
	switch {
	case !sideNamePart(format, 10) || !naming.Default().IsSubtitleFile("x."+format):
		return "", fmt.Errorf("%w: Untertitel als %q", probe.ErrUnsupported, u.Format)
	case !sideNamePart(language, 64):
		return "", fmt.Errorf("%w: Sprache %q", probe.ErrUnsupported, u.Language)
	case len(u.Data) == 0 || len(u.Data) > subtitle.MaxSize:
		return "", fmt.Errorf("%w: leere oder zu große Datei", probe.ErrUnsupported)
	}
	name := strings.TrimSuffix(filepath.Base(i.Path), filepath.Ext(i.Path)) + "." + language
	if u.IsForced {
		name += ".forced"
	}
	if u.IsHearingImpaired {
		name += ".sdh"
	}
	x := &s.media
	folder := x.metadataFolder(i)
	if x.libOptions(ctx, i).SaveSubtitlesWithMedia {
		folder = local.ContainingFolder(i)
	}
	path := filepath.Join(folder, name+"."+format)
	if !x.owns(i, path) {
		return "", fmt.Errorf("%w: kein Platz für Untertitel", probe.ErrUnsupported)
	}
	return x.writeSide(path, u.Data, true)
}

// sideNamePart: Der Text wird Teil eines Dateinamens.
func sideNamePart(v string, limit int) bool {
	return v != "" && len(v) <= limit && !strings.ContainsFunc(v, func(r rune) bool {
		return r == '/' || r == '\\' || r == ':' || r == unicode.ReplacementChar || !unicode.IsPrint(r)
	})
}

// DeleteSubtitle löscht die Datei einer externen Untertitelspur und wertet das Video neu aus; probe.ErrNotFound, wenn es sie nicht gibt.
func (s *Service) DeleteSubtitle(ctx context.Context, i *store.Item, index int) error {
	streams, err := s.Store.Streams(ctx, i.ID)
	if err != nil {
		return err
	}
	l := streams[i.ID]
	n := slices.IndexFunc(l, func(st dto.MediaStream) bool {
		return st.Index == index && st.Type == dto.MediaStreamTypeSubtitle && st.IsExternal
	})
	if n < 0 {
		return fmt.Errorf("%w: externe Untertitelspur %d", probe.ErrNotFound, index)
	}
	path := l[n].Path
	if err := s.media.removeSide(i, path); err != nil {
		return err
	}
	if stem, ok := strings.CutSuffix(path, ".idx"); ok { // ohne die .idx ist auch die .sub unbrauchbar
		if err := s.media.removeSide(i, stem+".sub"); err != nil && !errors.Is(err, probe.ErrNotFound) {
			return err
		}
	}
	return s.media.refreshNow(ctx, i)
}
