package media

import (
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func film(p string) *store.Item {
	return &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindMovie, Path: p, MediaType: dto.MediaTypeVideo}
}

// Aus BaseItemTests.GetMediaSourceName_Valid.
func TestSourceNameFolder(t *testing.T) {
	t.Parallel()
	for _, x := range [][4]string{
		{"/Movies/Ted/Ted.mp4", "/Movies/Ted/Ted - Unrated Edition.mp4", "Ted", "Unrated Edition"},
		{"/Movies/Deadpool 2 (2018)/Deadpool 2 (2018).mkv", "/Movies/Deadpool 2 (2018)/Deadpool 2 (2018) - Super Duper Cut.mkv", "Deadpool 2 (2018)", "Super Duper Cut"},
	} {
		a, b := film(x[0]), film(x[1])
		if g := sourceName(a, a, "", true); g != x[2] {
			t.Errorf("%q statt %q", g, x[2])
		}
		if g := sourceName(a, b, "", true); g != x[3] {
			t.Errorf("%q statt %q", g, x[3])
		}
	}
}

// Aus BaseItemTests.GetMediaSourceName_CommonPrefix_Valid.
func TestSourceNamePrefix(t *testing.T) {
	t.Parallel()
	for _, x := range [][4]string{
		{"Spider-Noir - S01E02 - Wo ist Flint - Greyscale", "Spider-Noir - S01E02 - Wo ist Flint - Colorized", "Greyscale", "Colorized"},
		{"Spider-Noir - S01E02 - Wo ist Flint", "Spider-Noir - S01E02 - Wo ist Flint - Greyscale", "Spider-Noir - S01E02 - Wo ist Flint", "Greyscale"},
		{"Demo - S01E01 - Greyscale", "Demo - S01E01 - Greyish", "Greyscale", "Greyish"},
		{"Movie (2020)_4K", "Movie (2020)_1080p", "4K", "1080p"},
		{"Movie (2020).UHD", "Movie (2020).1080p", "UHD", "1080p"},
		{"Movie - 1080p", "Movie - 1080i", "1080p", "1080i"},
		{"movie (2020) - 2160p Extended", "movie (2020) - 2160p Original", "2160p Extended", "2160p Original"},
		{"Blade Runner (1982) [Final Cut] [1080p HEVC AAC]", "Blade Runner (1982) [EE by ADM] [480p HEVC AAC]", "[Final Cut] [1080p HEVC AAC]", "[EE by ADM] [480p HEVC AAC]"},
		{"Evangelion 1.0 You Are (Not) Alone (2007) - 1.0", "Evangelion 1.0 You Are (Not) Alone (2007) - 1.11", "1.0", "1.11"},
		{"Movie (2007) 1.0", "Movie (2007) 1.11", "1.0", "1.11"},
		{"Movie - Part 1.HDR", "Movie - Part 1.SDR", "HDR", "SDR"},
	} {
		a, b := film("/Shows/Demo/Season 01/"+x[0]+".mkv"), film("/Shows/Demo/Season 01/"+x[1]+".mkv")
		p := commonPrefix([]store.Version{{Item: a}, {Item: b}})
		if g := sourceName(a, a, p, true); g != x[2] {
			t.Errorf("%q statt %q", g, x[2])
		}
		if g := sourceName(a, b, p, true); g != x[3] {
			t.Errorf("%q statt %q", g, x[3])
		}
	}
	const e = "/x/Evangelion 1.0 You Are (Not) Alone (2007) - "
	if p := commonPrefix([]store.Version{{Item: film(e + "1.0.mkv")}, {Item: film(e + "1.01.mkv")}, {Item: film(e + "1.11.mkv")}}); p != "Evangelion 1.0 You Are (Not) Alone (2007) -" {
		t.Errorf("%q", p)
	}
}

func TestReplaceSubPath(t *testing.T) {
	t.Parallel()
	for _, x := range [][4]string{
		{"C:/Users/jeff/myfile.mkv", "C:/Users/jeff", "/home/jeff", "/home/jeff/myfile.mkv"},
		{"C:/Users/jeff/myfile.mkv", "C:/Users/jeff/", "/home/jeff", "/home/jeff/myfile.mkv"},
		{"/home/jeff/music/jeff's band/consistently inconsistent.mp3", "/home/jeff/music/jeff's band", "/home/not jeff", "/home/not jeff/consistently inconsistent.mp3"},
		{"/data/filmarchiv/a.mkv", "/data/film", "/x", ""},
		{"/data/film", "/data/film", "/x", "/x"},
		{"", "/a", "/b", ""},
	} {
		g, ok := replaceSubPath(x[0], x[1], x[2])
		if g != x[3] || ok != (x[3] != "") {
			t.Errorf("%q: %q statt %q", x[0], g, x[3])
		}
	}
}

func TestProtocol(t *testing.T) {
	t.Parallel()
	for p, want := range map[string]dto.MediaProtocol{
		"/a/b.mkv": dto.MediaProtocolFile, "https://x/y": dto.MediaProtocolHttp, "RTSP://x": dto.MediaProtocolRtsp, "smb://x/y": dto.MediaProtocolHttp,
		"file:///a": dto.MediaProtocolFile, "udp://@239.0.0.1": dto.MediaProtocolUdp,
	} {
		if g := Protocol(p); g != want {
			t.Errorf("%s: %s", p, g)
		}
	}
}
