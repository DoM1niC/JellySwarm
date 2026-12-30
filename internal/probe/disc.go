package probe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const (
	bigVob       = 900 << 20
	maxDiscFiles = 10000
)

type vob struct {
	path, name, title string
	size              int64
}

// DVDFiles nennt die .vob-Dateien des Hauptfilms in Abspielreihenfolge; title > 0 wählt einen bestimmten Titel.
func DVDFiles(dir string, title int) ([]string, error) {
	var vobs []vob
	seen := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if seen++; seen > maxDiscFiles {
			return errors.New("zu viele Dateien in der DVD-Struktur")
		}
		name := strings.ToUpper(d.Name())
		// Menüs und Vorspann liegen in VIDEO_TS.VOB und VTS_xx_0.VOB.
		if d.IsDir() || !strings.HasSuffix(name, ".VOB") || name == "VIDEO_TS.VOB" || strings.HasSuffix(name, "_0.VOB") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		set := strings.TrimSuffix(name, ".VOB")
		if i := strings.LastIndexByte(set, '_'); i >= 0 {
			set = set[:i]
		}
		vobs = append(vobs, vob{path: p, name: name, title: set, size: info.Size()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(vobs, func(a, b vob) int { return strings.Compare(strings.ToUpper(a.path), strings.ToUpper(b.path)) })
	pick := func(ok func(vob) bool) (out []string) {
		for _, v := range vobs {
			if ok(v) {
				out = append(out, v.path)
			}
		}
		return out
	}
	if title > 0 {
		prefix := fmt.Sprintf("VTS_%02d_", title)
		if out := pick(func(v vob) bool { return strings.HasPrefix(v.name, prefix) }); len(out) > 0 {
			return out, nil
		}
	}
	if len(vobs) == 0 {
		return nil, fmt.Errorf("%w: keine abspielbaren .vob-Dateien", ErrNotFound)
	}
	big := map[string]bool{}
	for _, v := range vobs {
		if v.size >= bigVob {
			big[v.title] = true
		}
	}
	if len(big) == 0 {
		big[vobs[0].title] = true
	}
	return pick(func(v vob) bool { return big[v.title] }), nil
}

// InputPath liefert den Wert für -i zur ganzen Medienquelle, auch für DVD- und Blu-ray-Ordner.
func InputPath(source *dto.MediaSourceInfo) (string, error) {
	switch dto.V(source.VideoType) {
	case dto.VideoTypeDvd:
		files, err := DVDFiles(source.Path, 0)
		if err != nil {
			return "", err
		}
		return inputArgument("file", files, source.Protocol), nil
	case dto.VideoTypeBluRay:
		// libbluray sucht die Hauptspielliste selbst; das Original liest sie mit BDInfo.
		return "bluray:" + source.Path, nil
	}
	return InputArgument(source.Path, source), nil
}

// probeDVD liest die erste Datei und zählt die Laufzeit der übrigen dazu.
func (s *Service) probeDVD(ctx context.Context, r Request) (*Info, error) {
	files, err := DVDFiles(r.Source.Path, 0)
	if err != nil {
		return nil, err
	}
	var first *Info
	for _, f := range files {
		info, err := s.Probe(ctx, Request{Source: &dto.MediaSourceInfo{Path: f, Protocol: dto.MediaProtocolFile}, Chapters: r.Chapters && first == nil})
		if err != nil {
			return nil, err
		}
		if first == nil {
			first = info
		} else if first.RunTimeTicks != nil {
			first.RunTimeTicks = dto.P(*first.RunTimeTicks + dto.V(info.RunTimeTicks))
		}
	}
	first.VideoType = dto.P(dto.VideoTypeDvd)
	return first, nil
}

// WriteConcat schreibt die Liste für den concat-Demuxer zu einem DVD-Ordner.
func (s *Service) WriteConcat(ctx context.Context, source *dto.MediaSourceInfo, w io.Writer) error {
	if dto.V(source.VideoType) != dto.VideoTypeDvd {
		return fmt.Errorf("%w: concat nur für DVD-Ordner", ErrUnsupported)
	}
	files, err := DVDFiles(source.Path, 0)
	if err != nil {
		return err
	}
	for _, f := range files {
		if strings.ContainsAny(f, "\r\n") {
			return fmt.Errorf("%w: Zeilenumbruch im Pfad", ErrUnsupported)
		}
		info, err := s.Probe(ctx, Request{Source: &dto.MediaSourceInfo{Path: f, Protocol: dto.MediaProtocolFile}})
		if err != nil {
			return err
		}
		seconds := strconv.FormatFloat(float64(dto.V(info.RunTimeTicks))/float64(dto.TicksPerSecond), 'f', -1, 64)
		if _, err := fmt.Fprintf(w, "file '%s'\nduration %s\n", strings.ReplaceAll(f, "'", `'\''`), seconds); err != nil {
			return err
		}
	}
	return nil
}

// StreamIndex liefert die Nummer der Spur innerhalb ihrer Datei, wie ffmpeg sie zählt; -1 = nicht vorhanden.
func StreamIndex(source *dto.MediaSourceInfo, index int) int {
	n := 0
	i := slices.IndexFunc(source.MediaStreams, func(st dto.MediaStream) bool { return st.Index == index })
	if i < 0 {
		return -1
	}
	for _, st := range source.MediaStreams[:i] {
		if st.Path == source.MediaStreams[i].Path {
			n++
		}
	}
	return n
}
