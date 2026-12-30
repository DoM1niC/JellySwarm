package probe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// testParser ist ein vereinfachter ExternalPathParser für die Tests; der richtige liegt in internal/naming.
func testParser(kind dto.MediaStreamType, path, extra string) *ExternalFile {
	ext := map[dto.MediaStreamType][]string{
		dto.MediaStreamTypeSubtitle: {".ass", ".mks", ".srt", ".ssa", ".sub", ".sup", ".vtt", ".idx"},
		dto.MediaStreamTypeAudio:    {".mp3", ".aac", ".ac3", ".flac", ".mka"},
		dto.MediaStreamTypeLyric:    {".lrc", ".elrc", ".txt"},
	}[kind]
	if !slices.Contains(ext, strings.ToLower(filepath.Ext(path))) {
		return nil
	}
	f := &ExternalFile{Path: path}
	var title []string
	for _, p := range strings.Split(strings.TrimPrefix(extra, "."), ".") {
		switch strings.ToLower(p) {
		case "":
		case "default":
			f.IsDefault = true
		case "forced":
			f.IsForced = true
		case "sdh":
			f.IsHearingImpaired = true
		case "en", "english":
			f.Language = "eng"
		default:
			title = append(title, p)
		}
	}
	f.Title = strings.Join(title, ".")
	return f
}

func fakeDirs(dirs map[string][]string) func(string) ([]string, error) {
	return func(dir string) ([]string, error) {
		names, ok := dirs[dir]
		if !ok {
			return nil, os.ErrNotExist
		}
		out := []string{}
		for _, n := range names {
			out = append(out, dir+"/"+n)
		}
		return out, nil
	}
}

// MediaInfoResolverTests.GetExternalFiles_*
func TestExternalFiles(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		movie       string
		video, meta []string
		want        []string // Pfad|Sprache|Titel
	}{
		{"My.Video.mkv", []string{"My.Video.srt"}, nil, []string{"/v/My.Video.srt||"}},
		{"My.Video.mkv", []string{"My.Video.en.srt"}, nil, []string{"/v/My.Video.en.srt|eng|"}},
		{"My.Video.mkv", nil, []string{"My.Video.en.srt"}, []string{"/m/My.Video.en.srt|eng|"}},
		{"Example Movie (2021).mp4", []string{"Example Movie (2021).English.Srt"}, nil, []string{"/v/Example Movie (2021).English.Srt|eng|"}},
		{"[LTDB] Who Framed Roger Rabbit (1998) - [Bluray-1080p].mkv", []string{"[LTDB] Who Framed Roger Rabbit (1998) - [Bluray-1080p].en.srt"}, nil,
			[]string{"/v/[LTDB] Who Framed Roger Rabbit (1998) - [Bluray-1080p].en.srt|eng|"}},
		{"My.Video.mkv", []string{"cover.jpg", "My.Video.mp3", "My.Video.png", "My.Video.txt", "My.Video Sequel.srt", "Some.Other.Video.srt", "My.Video.mkv"}, nil, nil},
		{"My.Video.mkv", []string{"My.Video.idx", "My.Video.sub"}, nil, []string{"/v/My.Video.idx||"}},
		{"My.Video.mkv", []string{"My.Video.idx"}, nil, nil},
		{"My.Video.mkv", []string{"My.Video.sub"}, nil, []string{"/v/My.Video.sub||"}},
		{"My.Video.mkv", []string{"My.Video.sub"}, []string{"My.Video.idx"}, []string{"/v/My.Video.sub||"}},
		{"My.Video.mkv", []string{"My.Video.en.idx", "My.Video.en.sub"}, nil, []string{"/v/My.Video.en.idx|eng|"}},
		{"My.Video.mkv", []string{"My.Video.idx", "My.Video.en.sub"}, nil, []string{"/v/My.Video.en.sub|eng|"}},
	} {
		e := External{Path: "/v/" + c.movie, MetadataPath: "/m", Parse: testParser, List: fakeDirs(map[string][]string{"/v": c.video, "/m": c.meta})}
		var got []string
		for _, f := range e.Files(dto.MediaStreamTypeSubtitle) {
			got = append(got, f.Path+"|"+f.Language+"|"+f.Title)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%v %v: %q", c.video, c.meta, got)
		}
	}
	list := func(string) ([]string, error) { t.Error("Ordner darf nicht gelesen werden"); return nil, nil }
	if f := (External{Path: "https://url.com/My.Video.mkv", Protocol: dto.MediaProtocolHttp, Parse: testParser, List: list}).Files(dto.MediaStreamTypeSubtitle); f != nil {
		t.Errorf("%v", f)
	}
}

// GetExternalStreams_MergeMetadata_HandlesOverridesCorrectly
func TestExternalStreamsMerge(t *testing.T) {
	t.Parallel()
	mk := func(language, title string, index int, flags ...bool) dto.MediaStream {
		flags = append(flags, false, false, false)
		return dto.MediaStream{Type: dto.MediaStreamTypeSubtitle, Language: language, Title: title, Index: index, IsForced: flags[0], IsDefault: flags[1], IsHearingImpaired: flags[2]}
	}
	for _, c := range []struct {
		file     string
		in, want []dto.MediaStream
	}{
		{"My.Video.srt", []dto.MediaStream{mk("", "", 0)}, []dto.MediaStream{mk("", "", 0)}},
		{"My.Video.Title1.default.forced.sdh.en.srt", []dto.MediaStream{mk("", "", 0)}, []dto.MediaStream{mk("eng", "Title1", 0, true, true, true)}},
		{"My.Video.mks", []dto.MediaStream{mk("eng", "Title", 0, true, true, true)}, []dto.MediaStream{mk("eng", "Title", 0, true, false, true)}},
		{"My.Video.Title2.default.forced.sdh.en.srt", []dto.MediaStream{mk("fra", "Metadata", 0)}, []dto.MediaStream{mk("fra", "Metadata", 0, true, true, true)}},
		{"My.Video.Title3.default.forced.en.srt", []dto.MediaStream{mk("", "", 0, true, true), mk("fra", "Metadata", 1)},
			[]dto.MediaStream{mk("eng", "Title3", 0, true, true), mk("fra", "Metadata", 1)}},
	} {
		e := External{Path: "/v/My.Video.mkv", Parse: testParser, List: fakeDirs(map[string][]string{"/v": {c.file}})}
		got, err := externalStreams(t.Context(), e, dto.MediaStreamTypeSubtitle, 0, Texts{}, func(context.Context, string) ([]dto.MediaStream, error) { return c.in, nil })
		if err != nil || len(got) != len(c.want) {
			t.Fatalf("%s: %v %v", c.file, got, err)
		}
		for i, w := range c.want {
			g := got[i]
			if !g.IsExternal || !g.SupportsExternalStream || g.Path != "/v/"+c.file || g.Index != w.Index || g.IsDefault != w.IsDefault || g.IsForced != w.IsForced ||
				g.IsHearingImpaired != w.IsHearingImpaired || g.Language != w.Language || g.Title != w.Title {
				t.Errorf("%s: %+v", c.file, g)
			}
		}
	}
}

// GetExternalStreams_StreamIndex_HandlesFilesAndContainers
func TestExternalStreamsIndex(t *testing.T) {
	t.Parallel()
	for files := 1; files <= 2; files++ {
		for streams := 1; streams <= 2; streams++ {
			names := []string{"My.Video.strm", "My.Video.kaputt.srt"}
			for i := range files {
				names = append(names, fmt.Sprintf("My.Video.%d.srt", i))
			}
			e := External{Path: "/v/My.Video.mkv", Parse: testParser, List: fakeDirs(map[string][]string{"/v": names})}
			got, err := externalStreams(t.Context(), e, dto.MediaStreamTypeSubtitle, 1, Texts{}, func(_ context.Context, p string) ([]dto.MediaStream, error) {
				if strings.Contains(p, "kaputt") {
					return nil, errors.New("kaputt")
				}
				return slices.Repeat([]dto.MediaStream{{Type: dto.MediaStreamTypeSubtitle}, {Type: dto.MediaStreamTypeVideo}}[:1], streams), nil
			})
			if err != nil || len(got) != files*streams {
				t.Fatalf("%d/%d: %v %v", files, streams, got, err)
			}
			for i, s := range got {
				if s.Index != 1+i || s.Path != fmt.Sprintf("/v/My.Video.%d.srt", i/streams) {
					t.Errorf("%d: %+v", i, s)
				}
			}
		}
	}
}

func TestLyricsAndMerge(t *testing.T) {
	t.Parallel()
	e := External{Path: "/a/Lied.flac", Parse: testParser, List: fakeDirs(map[string][]string{"/a": {"Lied.flac", "Lied.lrc", "Lied.en.txt", "Anderes.lrc"}})}
	l := LyricStreams(e, 1)
	if len(l) != 2 || l[0].Type != dto.MediaStreamTypeLyric || l[0].Index != 1 || l[1].Language != "eng" || l[1].Index != 2 {
		t.Errorf("%+v", l)
	}
	m := MergeStreams([]dto.MediaStream{{Codec: "s"}}, []dto.MediaStream{{Codec: "a"}}, []dto.MediaStream{{Codec: "v"}, {Codec: "i"}})
	if len(m) != 4 || m[0].Codec != "s" || m[1].Codec != "a" || m[3].Codec != "i" || m[3].Index != 3 {
		t.Errorf("%+v", m)
	}
}
