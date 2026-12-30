package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/probe/subtitle"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// registerTracks meldet alles an, was zu einer Mediendatei gehört: Untertitel, Liedtexte, Vorschaukacheln, Abschnitte, Anhänge.
func (s *Server) registerTracks() {
	s.on("GetSubtitle", s.subtitle)
	s.on("GetSubtitleWithTicks", s.subtitle)
	s.on("GetSubtitlePlaylist", s.subtitlePlaylist)
	s.on("UploadSubtitle", s.uploadSubtitle)
	s.on("DeleteSubtitle", s.deleteSubtitle)
	s.on("SearchRemoteSubtitles", s.searchRemoteSubtitles)
	s.on("DownloadRemoteSubtitles", s.downloadRemoteSubtitles)
	s.on("GetRemoteSubtitles", noRemote)
	s.on("GetFallbackFontList", s.fallbackFonts)
	s.on("GetFallbackFont", s.fallbackFont)

	s.on("GetLyrics", s.lyrics)
	s.on("UploadLyrics", s.uploadLyrics)
	s.on("DeleteLyrics", s.deleteLyrics)
	s.on("SearchRemoteLyrics", s.searchRemoteLyrics)
	s.on("DownloadRemoteLyrics", noRemote)
	s.on("GetRemoteLyrics", noRemote)

	s.on("GetTrickplayHlsPlaylist", s.trickplayPlaylist)
	s.on("GetTrickplayTileImage", s.trickplayTile)
	s.on("GetItemSegments", s.segments)
	s.on("GetAttachment", s.attachment)
}

// noRemote: Untertitel und Liedtexte aus dem Netz liefern auch beim Original nur Plugins. Ohne sie gibt es zu keiner Kennung etwas.
func noRemote(c *Ctx) error { return ErrNotFound }

// trackError übersetzt Fehler aus der Medienauswertung in eine Antwort.
func trackError(err error) error {
	switch {
	case errors.Is(err, probe.ErrNotFound), errors.Is(err, probe.ErrNoCache):
		return ErrNotFound
	case errors.Is(err, probe.ErrUnsupported), errors.Is(err, subtitle.ErrFormat):
		return Bad("")
	}
	return err
}

func (c *Ctx) videoParam(name string) (*store.Item, error) {
	i, err := c.ItemParam(name)
	if err == nil && !i.IsVideo() {
		err = ErrNotFound
	}
	return i, err
}

func (c *Ctx) audioParam(name string) (*store.Item, error) {
	i, err := c.ItemParam(name)
	if err == nil && !i.IsAudio() {
		err = ErrNotFound
	}
	return i, err
}

// version liefert die Fassung eines Eintrags mit der Kennung mediaSourceID; leer = der Eintrag selbst. Andere Einträge gibt es darüber nicht.
func (s *Server) version(ctx context.Context, i *store.Item, mediaSourceID string, u *store.User) (*store.Item, error) {
	if mediaSourceID == "" {
		return i, nil
	}
	id, err := dto.ParseID(mediaSourceID)
	if err != nil {
		return nil, ErrNotFound
	}
	if id == i.ID {
		return i, nil
	}
	all, err := s.Store.Versions(ctx, []*store.Item{i})
	if err != nil {
		return nil, err
	}
	l, err := s.Store.VisibleVersions(ctx, u, all[i.ID])
	if err != nil {
		return nil, err
	}
	n := slices.IndexFunc(l, func(v store.Version) bool { return v.Item.ID == id })
	if n < 0 {
		return nil, ErrNotFound
	}
	return l[n].Item, nil
}

// trackSource lädt Eintrag und Mediendatei zu itemID und mediaSourceID.
func (c *Ctx) trackSource(itemID dto.ID, mediaSourceID string) (*dto.MediaSourceInfo, error) {
	ctx := c.R.Context()
	i, err := c.S.Item(ctx, itemID, c.User())
	if err != nil {
		return nil, err
	}
	if i, err = c.S.version(ctx, i, mediaSourceID, c.User()); err != nil {
		return nil, err
	}
	return c.S.Library.MediaSource(ctx, i)
}

// refreshLater wertet einen Eintrag nach einer Änderung an seinen Dateien neu aus.
func (s *Server) refreshLater(i *store.Item) {
	s.Library.QueueRefresh(i.ID, library.RefreshOptions{Metadata: dto.MetadataRefreshModeDefault, Images: dto.MetadataRefreshModeDefault})
}

// sendFile liefert eine Datei des Servers aus, auch in Teilen.
func (c *Ctx) sendFile(path, contentType string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return ErrNotFound
	}
	h := c.W.Header()
	h.Set("Content-Type", contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(c.W, c.R, "", st.ModTime(), f)
	return nil
}

// segments liefert Vorspann, Abspann usw. Sie kommen beim Original aus Plugins; hier gelten alle gespeicherten, deren Anbieter in der
// Bibliothek nicht abgeschaltet ist.
func (s *Server) segments(c *Ctx) error {
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	l, err := s.Store.Segments(c.R.Context(), i.ID)
	if err != nil {
		return err
	}
	disabled := map[string]bool{}
	if o := s.Library.LibraryOptions(c.R.Context(), i); o != nil {
		for _, name := range o.DisabledMediaSegmentProviders {
			disabled[dto.MD5ID(strings.ToLower(name)).String()] = true
		}
	}
	types, filter := Enums[dto.MediaSegmentType](c, "includeSegmentTypes"), c.Has("includeSegmentTypes")
	r := dto.MediaSegmentDtoQueryResult{Items: dto.List[dto.MediaSegmentDto]{}}
	for _, g := range l {
		if !disabled[strings.ToLower(g.Provider)] && (!filter || slices.Contains(types, g.Type)) {
			r.Items = append(r.Items, g.MediaSegmentDto)
		}
	}
	r.TotalRecordCount = len(r.Items)
	return c.JSON(r)
}

// attachment liefert einen Anhang (meist eine Schrift). Der Inhalt stammt aus der Mediendatei, deshalb darf ihn kein Browser als Seite
// anzeigen: Andere Typen als Schriften und Bilder gehen als bloße Daten hinaus.
func (s *Server) attachment(c *Ctx) error {
	n := c.Int("index")
	src, err := c.trackSource(c.ID("videoId"), c.Need("mediaSourceId"))
	if err != nil {
		return err
	}
	a, path, err := s.Probe.Attachment(c.R.Context(), src, dto.V(n))
	if err != nil {
		return trackError(err)
	}
	c.W.Header().Set("Content-Disposition", "attachment")
	return c.sendFile(path, attachmentType(a.MimeType))
}

func attachmentType(m string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	safe := strings.HasPrefix(m, "font/") || strings.HasPrefix(m, "image/") && !strings.Contains(m, "svg") || strings.HasPrefix(m, "application/") && strings.Contains(m, "font") ||
		slices.Contains([]string{"application/x-truetype-font", "application/vnd.ms-opentype", "application/x-font-ttf"}, m)
	if !safe || len(m) > 100 || strings.ContainsFunc(m, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "application/octet-stream"
	}
	return m
}
