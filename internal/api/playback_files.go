package api

import (
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/media"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/transcode"
)

// file liefert die Datei eines Eintrags unverändert.
func (s *Server) file(c *Ctx) error {
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	if r := s.remote(i.ID); r != nil {
		return r.Stream(c, i)
	}
	return c.itemFile(i)
}

// download ist file zum Speichern: mit Dateiname, eigenem Recht und Eintrag im Aktivitätsprotokoll.
func (s *Server) download(c *Ctx) error {
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	u, r := c.User(), s.remote(i.ID)
	if u != nil && !u.Policy.EnableContentDownloading || r == nil && !present.CanDownload(i) {
		return Bad("")
	}
	if u != nil {
		s.logDownload(c, i, u)
	}
	c.W.Header().Set("Content-Disposition", attachmentName(filepath.Base(i.Path)))
	serve := c.itemFile
	if r != nil {
		serve = func(i *store.Item) error { return r.Stream(c, i) }
	}
	if err := serve(i); err != nil {
		c.W.Header().Del("Content-Disposition")
		return err
	}
	return nil
}

func (c *Ctx) itemFile(i *store.Item) error {
	if i.Path == "" || !media.IsFile(i.Path) {
		return ErrNotFound
	}
	p := media.RealPath(i.Path)
	c.W.Header().Set("X-Content-Type-Options", "nosniff")
	return transcode.ServeFile(c.W, c.R, p, transcode.MimeType(p))
}

func (s *Server) logDownload(c *Ctx, i *store.Item, u *store.User) {
	k := s.Config.Server().UICulture
	err := s.Store.Log(c.R.Context(), dto.ActivityLogEntry{
		Name: localize.Format("UserDownloadingItemWithValues", k, u.Name, i.Name), Type: "UserDownloadingContent", UserId: u.ID, ItemId: i.ID.String(),
		ShortOverview: localize.Format("AppDeviceValues", k, c.Auth.Client, c.Auth.Device), Severity: dto.LogLevelInformation,
	})
	if err != nil {
		s.Log.Warn("Download nicht protokolliert", "fehler", err)
	}
}

// attachmentName ist Content-Disposition zum Speichern unter name, geschrieben wie von ASP.NET: einmal als ASCII, einmal nach RFC 5987.
func attachmentName(name string) string {
	name = strings.ReplaceAll(name, `"`, "")
	const hex = "0123456789ABCDEF"
	token := func(b byte) bool {
		return b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || strings.IndexByte("!#$&+-.^_`|~", b) >= 0
	}
	var plain, star strings.Builder
	quote := name == ""
	for _, r := range name {
		if r < 0x20 || r >= 0x7f {
			plain.WriteString(strings.Repeat("_", max(1, utf16.RuneLen(r))))
			continue
		}
		b := byte(r)
		quote = quote || !token(b) && !strings.ContainsRune("%'*", r)
		if b == '\\' {
			plain.WriteByte('\\')
		}
		plain.WriteByte(b)
	}
	for i := range len(name) {
		if b := name[i]; token(b) {
			star.WriteByte(b)
		} else {
			star.Write([]byte{'%', hex[b>>4], hex[b&15]})
		}
	}
	p := plain.String()
	if quote {
		p = `"` + p + `"`
	}
	return "attachment; filename=" + p + "; filename*=UTF-8''" + star.String()
}

// additionalParts nennt die weiteren Teile eines Films aus mehreren Dateien. Für sie gelten die Rechte am ersten Teil.
func (s *Server) additionalParts(c *Ctx) error {
	u, err := c.playbackUser(c.ID("userId"))
	if err != nil {
		return err
	}
	r := dto.BaseItemDtoQueryResult{Items: dto.List[dto.BaseItemDto]{}}
	id := c.ID("itemId")
	if id.IsEmpty() {
		return c.JSON(r)
	}
	ctx := c.R.Context()
	i, err := s.Item(ctx, id, u)
	if err != nil {
		return err
	}
	if !i.IsVideo() || len(i.Data.AdditionalParts) == 0 {
		return c.JSON(r)
	}
	var ids []dto.ID
	for _, p := range i.Data.AdditionalParts {
		ids = append(ids, library.ItemID(s.Config, dto.BaseItemKindVideo, p))
	}
	l, err := s.Store.Items(ctx, ids, loadAll)
	if err != nil {
		return err
	}
	l = slices.DeleteFunc(l, func(i *store.Item) bool { return !i.IsVideo() })
	slices.SortStableFunc(l, func(a, b *store.Item) int { return strings.Compare(a.SortName, b.SortName) })
	d, err := s.Present.Items(ctx, l, u, present.Full)
	if err != nil {
		return err
	}
	r.Items, r.TotalRecordCount = append(r.Items, d...), len(d)
	return c.JSON(r)
}
