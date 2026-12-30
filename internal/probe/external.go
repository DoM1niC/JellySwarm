package probe

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// ExternalFile ist eine Datei neben dem Medium samt den Angaben aus ihrem Namen (ExternalPathParserResult im Original).
type ExternalFile struct {
	Path              string
	Language          string
	Title             string
	IsDefault         bool
	IsForced          bool
	IsHearingImpaired bool
}

// PathParser zerlegt den Dateinamen (ExternalPathParser.ParseFile). kind ist Subtitle, Audio oder Lyric, extra der Teil des
// Namens ohne Endung nach dem Namen des Mediums, etwa „.de.forced“. nil heißt: Endung passt nicht.
type PathParser func(kind dto.MediaStreamType, path, extra string) *ExternalFile

// External sucht zu einem Medium passende Dateien.
type External struct {
	Path         string // Medium
	Folder       string // Ordner des Mediums, leer = Ordner von Path
	MetadataPath string // interner Metadaten-Ordner des Eintrags (dorthin laden Untertitel-Anbieter), darf leer sein
	Protocol     dto.MediaProtocol
	Parse        PathParser
	// List liefert die Dateien eines Ordners mit vollem Pfad, damit Aufrufer ihren Zwischenspeicher nutzen können; nil liest selbst.
	List func(dir string) ([]string, error)
}

const maxFolderFiles = 20000

func listFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries[:min(len(entries), maxFolderFiles)] {
		if !e.IsDir() {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	slices.SortStableFunc(out, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return out, nil
}

func baseName(path string) string {
	name := filepath.Base(path)
	return strings.TrimSuffix(name, filepath.Ext(name))
}

// Files entspricht MediaInfoResolver.GetExternalFiles: gleicher Name wie das Medium, danach Ende oder „.“.
func (e External) Files(kind dto.MediaStreamType) []ExternalFile {
	if defaultProtocol(e.Protocol) != dto.MediaProtocolFile || e.Path == "" || e.Parse == nil {
		return nil
	}
	list := e.List
	if list == nil {
		list = listFiles
	}
	folder := e.Folder
	if folder == "" {
		folder = filepath.Dir(e.Path)
	}
	files, err := list(folder)
	if err != nil {
		return nil // Ordner fehlt
	}
	files = slices.DeleteFunc(slices.Clone(files), func(f string) bool { return f == e.Path })
	if e.MetadataPath != "" {
		if more, err := list(e.MetadataPath); err == nil {
			files = append(files, more...)
		}
	}
	paired := map[string]bool{}
	if kind == dto.MediaStreamTypeSubtitle {
		paired = vobSubPairs(files)
	}
	prefix := []rune(baseName(e.Path))
	var out []ExternalFile
	for _, f := range files {
		if kind == dto.MediaStreamTypeSubtitle && suppressedVobSub(f, paired) {
			continue
		}
		name := []rune(baseName(f))
		if len(name) < len(prefix) || !strings.EqualFold(string(name[:len(prefix)]), string(prefix)) || (len(name) > len(prefix) && name[len(prefix)] != '.') {
			continue
		}
		if r := e.Parse(kind, f, string(name[len(prefix):])); r != nil {
			out = append(out, *r)
		}
	}
	return out
}

// Die Sprachen von VobSub stehen nur in der .idx: Liegt sie daneben, wird sie statt der .sub gelesen. Paare müssen im selben
// Ordner liegen und genau gleich heißen, sonst findet ffprobe sie nicht; eine .idx ohne .sub ist nicht lesbar.
func vobSubPairs(files []string) map[string]bool {
	idx, sub := map[string]bool{}, map[string]bool{}
	for _, f := range files {
		switch key := strings.TrimSuffix(f, filepath.Ext(f)); strings.ToLower(filepath.Ext(f)) {
		case ".idx":
			idx[key] = true
		case ".sub":
			sub[key] = true
		}
	}
	for k := range idx {
		if !sub[k] {
			delete(idx, k)
		}
	}
	return idx
}

func suppressedVobSub(file string, paired map[string]bool) bool {
	key := strings.TrimSuffix(file, filepath.Ext(file))
	switch strings.ToLower(filepath.Ext(file)) {
	case ".sub":
		return paired[key]
	case ".idx":
		return !paired[key]
	}
	return false
}

// ExternalStreams prüft die externen Dateien einer Art (Subtitle oder Audio) mit ffprobe und liefert ihre Spuren, nummeriert ab startIndex.
// Nicht lesbare Dateien werden übergangen.
func (s *Service) ExternalStreams(ctx context.Context, e External, kind dto.MediaStreamType, startIndex int) ([]dto.MediaStream, error) {
	return externalStreams(ctx, e, kind, startIndex, s.cfg.Texts, func(ctx context.Context, path string) ([]dto.MediaStream, error) {
		info, err := s.Probe(ctx, Request{
			Source:  &dto.MediaSourceInfo{Path: path, Protocol: dto.MediaProtocolFile},
			IsAudio: kind == dto.MediaStreamTypeAudio,
		})
		if err != nil {
			s.log.Error("externe Datei nicht lesbar", "pfad", path, "fehler", err)
			return nil, err
		}
		return info.Streams, nil
	})
}

func externalStreams(ctx context.Context, e External, kind dto.MediaStreamType, index int, texts Texts,
	probe func(context.Context, string) ([]dto.MediaStream, error)) ([]dto.MediaStream, error) {
	var out []dto.MediaStream
	for _, f := range e.Files(kind) {
		if hasSuffixFold(f.Path, ".strm") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		streams, err := probe(ctx, f.Path)
		if err != nil {
			continue
		}
		for _, st := range streams {
			if st.Type != kind {
				continue
			}
			st.Index = index
			index++
			if len(streams) == 1 { // bei mehreren Spuren gelten deren eigene Kennzeichen
				st.IsDefault = f.IsDefault
				st.IsForced = f.IsForced || st.IsForced
				st.IsHearingImpaired = f.IsHearingImpaired || st.IsHearingImpaired
			}
			st.Path, st.IsExternal = f.Path, true
			if st.Title == "" {
				st.Title = f.Title
			}
			if st.Language == "" {
				st.Language = f.Language
			}
			Finish(&st, texts)
			out = append(out, st)
		}
	}
	return out, nil
}

// LyricStreams liefert Liedtexte neben einer Musikdatei als Spuren.
func LyricStreams(e External, startIndex int) []dto.MediaStream {
	var out []dto.MediaStream
	for i, f := range e.Files(dto.MediaStreamTypeLyric) {
		st := dto.MediaStream{Type: dto.MediaStreamTypeLyric, Path: f.Path, Language: f.Language, Index: startIndex + i}
		Finish(&st, Texts{})
		out = append(out, st)
	}
	return out
}

// MergeStreams setzt die Spuren in die Reihenfolge des Originals (externe Untertitel, externer Ton, eigene Spuren) und
// nummeriert sie neu: So bleiben die Nummern bei entfernten Videos stabil.
func MergeStreams(subtitles, audio, internal []dto.MediaStream) []dto.MediaStream {
	out := slices.Concat(subtitles, audio, internal)
	for i := range out {
		out[i].Index = i
	}
	return out
}
