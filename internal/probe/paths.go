package probe

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// SafeLeafName kürzt einen Namen aus fremder Quelle auf den reinen Dateinamen; „“ = unbrauchbar.
func SafeLeafName(name string) string {
	name = name[strings.LastIndexAny(name, string(filepath.Separator)+"/")+1:]
	if name == "." || name == ".." || strings.ContainsRune(name, 0) {
		return ""
	}
	return name
}

// Contained sagt, ob candidate in root liegt (oder root selbst ist). Verknüpfungen werden nicht aufgelöst.
func Contained(root, candidate string) bool {
	r, err1 := filepath.Abs(root)
	c, err2 := filepath.Abs(candidate)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(r, c)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (s *Service) cacheFolder(kind, sourceID string) (string, bool) {
	id, err := dto.ParseID(sourceID)
	if err != nil || s.cfg.DataPath == "" {
		return "", false
	}
	d := id.Dashed()
	return filepath.Join(s.cfg.DataPath, kind, d[:2], d), true
}

// SubtitleFolder ist die Ablage herausgelöster Untertitel; false, wenn die Kennung keine GUID ist.
func (s *Service) SubtitleFolder(sourceID string) (string, bool) {
	return s.cacheFolder("subtitles", sourceID)
}

// SubtitlePath liefert <data>/subtitles/<xx>/<id>/<index><endung>; extension mit Punkt.
func (s *Service) SubtitlePath(sourceID string, index int, extension string) (string, bool) {
	dir, ok := s.SubtitleFolder(sourceID)
	return filepath.Join(dir, strconv.Itoa(index)+extension), ok
}

// AttachmentFolder ist die Ablage herausgelöster Anhänge (auch als Schriftordner für ffmpeg).
func (s *Service) AttachmentFolder(sourceID string) (string, bool) {
	return s.cacheFolder("attachments", sourceID)
}

// TrickplayFolder liefert <trickplay>/<xx>/<id>.
func (s *Service) TrickplayFolder(itemID dto.ID) string {
	d := itemID.Dashed()
	return filepath.Join(s.cfg.TrickplayPath, d[:2], d)
}

// TrickplayFolderBeside liefert den Ordner neben dem Medium: <name>.trickplay.
func TrickplayFolderBeside(mediaPath string) string {
	return strings.TrimSuffix(mediaPath, filepath.Ext(mediaPath)) + ".trickplay"
}

// ItemMetadataFolder entspricht BaseItem.GetInternalMetadataPath.
func (s *Service) ItemMetadataFolder(itemID dto.ID) string {
	n := itemID.String()
	return filepath.Join(s.cfg.InternalMetadataPath, "library", n[:2], n)
}

// ChapterImageFolder ist die Ablage der Kapitelbilder.
func (s *Service) ChapterImageFolder(itemID dto.ID) string {
	return filepath.Join(s.ItemMetadataFolder(itemID), "chapters")
}

// ChapterImagePath benennt ein Kapitelbild nach Änderungszeit des Mediums und Position.
func (s *Service) ChapterImagePath(itemID dto.ID, modified time.Time, positionTicks int64) string {
	return filepath.Join(s.ChapterImageFolder(itemID), strconv.FormatInt(NetTicks(modified), 10)+"_"+strconv.FormatInt(positionTicks, 10)+".jpg")
}

// ExtractedPaths nennt alle Ordner mit abgeleiteten Daten eines Mediums, etwa zum Löschen.
func (s *Service) ExtractedPaths(itemID dto.ID, mediaPath string) []string {
	var out []string
	if p, ok := s.AttachmentFolder(itemID.String()); ok {
		out = append(out, p)
	}
	if p, ok := s.SubtitleFolder(itemID.String()); ok {
		out = append(out, p)
	}
	out = append(out, s.TrickplayFolder(itemID))
	if mediaPath != "" {
		out = append(out, TrickplayFolderBeside(mediaPath))
	}
	return append(out, s.ChapterImageFolder(itemID))
}

// NetTicks ist DateTime.Ticks in UTC (100 ns seit 0001-01-01).
func NetTicks(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()*dto.TicksPerSecond + int64(t.Nanosecond()/100) + 621355968000000000
}

func (s *Service) tempDir(pattern string) (string, error) {
	dir := s.cfg.TempPath
	if dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
	}
	return os.MkdirTemp(dir, pattern)
}

// writeFile schreibt über eine Hilfsdatei, damit nie eine halbe Datei sichtbar wird.
func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Chmod(0o644), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// fileSize ist 0, wenn es keine normale Datei mit Inhalt ist.
func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return 0
	}
	return st.Size()
}

// PathProtocol erkennt an der Schreibweise, ob ein Pfad eine Datei oder eine Netzadresse ist.
func PathProtocol(path string) dto.MediaProtocol {
	scheme, _, ok := strings.Cut(path, "://")
	if !ok {
		return dto.MediaProtocolFile
	}
	switch strings.ToLower(scheme) {
	case "http", "https":
		return dto.MediaProtocolHttp
	case "rtsp":
		return dto.MediaProtocolRtsp
	case "rtmp":
		return dto.MediaProtocolRtmp
	case "rtp":
		return dto.MediaProtocolRtp
	case "udp":
		return dto.MediaProtocolUdp
	case "ftp":
		return dto.MediaProtocolFtp
	}
	return dto.MediaProtocolFile
}
