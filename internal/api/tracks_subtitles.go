package api

import (
	"cmp"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/probe/subtitle"
)

const playlistType = "application/vnd.apple.mpegurl"

var subtitleTypes = map[string]string{
	"vtt": "text/vtt", "srt": "application/x-subrip", "ass": "text/x-ssa", "ssa": "text/x-ssa", "json": "application/json",
	"ttml": "application/ttml+xml", "mks": "video/x-matroska",
}

func subtitleType(format string) string {
	return cmp.Or(subtitleTypes[strings.ToLower(format)], "application/octet-stream")
}

// firstID und firstStr: Angaben in der Abfrage gehen denen im Pfad vor (alte Clients).
func (c *Ctx) firstID(names ...string) dto.ID {
	for _, n := range names {
		if id := c.ID(n); !id.IsEmpty() {
			return id
		}
	}
	return dto.EmptyID
}

func (c *Ctx) firstStr(names ...string) string {
	for _, n := range names {
		if v := c.Str(n); v != "" {
			return v
		}
	}
	return ""
}

func (s *Server) subtitle(c *Ctx) error {
	ctx := c.R.Context()
	index := c.Int("index")
	if index == nil {
		index = c.Int("routeIndex")
	}
	start := c.Int64("startPositionTicks")
	if start == nil {
		start = c.Int64("routeStartPositionTicks")
	}
	format := strings.ToLower(c.firstStr("format", "routeFormat"))
	if format == "js" {
		format = "json"
	}
	w := subtitle.Window{StartTicks: max(0, dto.V(start)), EndTicks: max(0, dto.V(c.Int64("endPositionTicks"))), KeepTimestamps: c.BoolOr("copyTimestamps", false)}
	timeMap := c.BoolOr("addVttTimeMap", false)
	src, err := c.trackSource(c.firstID("itemId", "routeItemId"), c.firstStr("mediaSourceId", "routeMediaSourceId"))
	if err != nil {
		return err
	}
	// Bilduntertitel kann der Server nicht umschreiben. Sie gehen als Datei hinaus, damit Clients sie stückweise laden können.
	if probe.IsPgsFormat(format) || probe.IsVobSubFormat(format) {
		n := slices.IndexFunc(src.MediaStreams, func(st dto.MediaStream) bool {
			return st.Type == dto.MediaStreamTypeSubtitle && st.Index == dto.V(index) && (probe.IsPgsStream(&st) || probe.IsVobSubStream(&st))
		})
		if n >= 0 {
			f, err := s.Probe.SubtitleFile(ctx, src, &src.MediaStreams[n])
			if err != nil {
				return trackError(err)
			}
			ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(f.Path)), ".")
			if f.Protocol == dto.MediaProtocolFile && (probe.IsPgsFormat(ext) || ext == "mks") {
				return c.sendFile(f.Path, subtitleType(ext))
			}
		}
	}
	r, err := s.Probe.Subtitles(ctx, src, dto.V(index), format, w)
	if err != nil {
		return trackError(err)
	}
	if timeMap && format == "vtt" {
		if r.Path != "" {
			if r.Data, err = os.ReadFile(r.Path); err != nil {
				return err
			}
			r.Path = ""
		}
		r.Data = subtitle.AddTimestampMap(r.Data)
	}
	if r.Path != "" {
		return c.sendFile(r.Path, subtitleType(format))
	}
	c.W.Header().Set("X-Content-Type-Options", "nosniff")
	return c.Bytes(200, subtitleType(format), r.Data)
}

func (s *Server) subtitlePlaylist(c *Ctx) error {
	length := c.Int("segmentLength")
	i, err := c.videoParam("itemId")
	if err != nil {
		return err
	}
	if i, err = s.version(c.R.Context(), i, c.Need("mediaSourceId"), c.User()); err != nil {
		return err
	}
	t, err := probe.SubtitlePlaylist(dto.V(i.RunTimeTicks), dto.V(length), c.Auth.Token)
	if err != nil {
		return Bad("")
	}
	return c.Bytes(200, playlistType, []byte(t))
}

func (s *Server) uploadSubtitle(c *Ctx) error {
	i, err := c.videoParam("itemId")
	if err != nil {
		return err
	}
	var b dto.UploadSubtitleDto
	if err := c.Body(&b); err != nil {
		return err
	}
	data, err := base64.StdEncoding.DecodeString(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, b.Data))
	if err != nil {
		return badField("Data", "The Data field is not valid Base64.")
	}
	path, err := s.Library.UploadSubtitle(c.R.Context(), i, library.SubtitleUpload{
		Language: b.Language, Format: b.Format, IsForced: b.IsForced, IsHearingImpaired: b.IsHearingImpaired, Data: data,
	})
	if err != nil {
		return trackError(err)
	}
	s.Log.Info("Untertitel hochgeladen", "datei", path)
	s.refreshLater(i)
	return c.NoContent()
}

func (s *Server) deleteSubtitle(c *Ctx) error {
	n := c.Int("index")
	i, err := c.ItemParam("itemId")
	if err != nil {
		return err
	}
	if err := s.Library.DeleteSubtitle(c.R.Context(), i, dto.V(n)); err != nil {
		return trackError(err)
	}
	return c.NoContent()
}

func (s *Server) searchRemoteSubtitles(c *Ctx) error {
	if _, err := c.videoParam("itemId"); err != nil {
		return err
	}
	return c.JSON([]dto.RemoteSubtitleInfo{})
}

// downloadRemoteSubtitles: Das Original meldet auch bei einem Fehler Erfolg und schreibt ihn nur ins Protokoll.
func (s *Server) downloadRemoteSubtitles(c *Ctx) error {
	i, err := c.videoParam("itemId")
	if err != nil {
		return err
	}
	s.Log.Warn("Untertitel nicht geladen: kein Anbieter vorhanden", "eintrag", i.Name)
	return c.NoContent()
}

var fontTypes = map[string]string{".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf"}

// fontFiles listet die Ersatzschriften aus dem eingestellten Ordner.
func (s *Server) fontFiles() []dto.FontFile {
	dir := s.Config.Encoding().FallbackFontPath
	if dir == "" {
		s.Log.Warn("Der Ordner für Ersatzschriften ist nicht eingestellt")
		return nil
	}
	l, err := os.ReadDir(dir)
	if err != nil {
		s.Log.Warn("Ordner für Ersatzschriften nicht lesbar", "fehler", err)
		return nil
	}
	var out []dto.FontFile
	for _, e := range l {
		if fontTypes[strings.ToLower(filepath.Ext(e.Name()))] == "" {
			continue
		}
		if st, err := os.Stat(filepath.Join(dir, e.Name())); err == nil && st.Mode().IsRegular() {
			out = append(out, dto.FontFile{Name: e.Name(), Size: st.Size(), DateModified: dto.At(st.ModTime()), DateCreated: dto.At(created(st))})
		}
	}
	slices.SortStableFunc(out, func(a, b dto.FontFile) int {
		return cmp.Or(cmp.Compare(a.Size, b.Size), strings.Compare(a.Name, b.Name))
	})
	return out
}

const maxFonts = 20 << 20 // zusammen, mehr verkraften die Clients nicht

func (s *Server) fallbackFonts(c *Ctx) error {
	r, sum := []dto.FontFile{}, int64(0)
	for _, f := range s.fontFiles() {
		if sum += f.Size; sum >= maxFonts {
			s.Log.Warn("Einige Ersatzschriften sind zu groß und werden nicht angeboten")
			break
		}
		r = append(r, f)
	}
	return c.JSON(r)
}

func (s *Server) fallbackFont(c *Ctx) error {
	name := c.Need("name")
	for _, f := range s.fontFiles() {
		if strings.EqualFold(f.Name, name) && f.Size > 0 {
			return c.sendFile(filepath.Join(s.Config.Encoding().FallbackFontPath, f.Name), fontTypes[strings.ToLower(filepath.Ext(f.Name))])
		}
	}
	c.W.WriteHeader(200) // ein anderer Status bringt den Untertitel-Player der Web-Oberfläche durcheinander
	return nil
}
