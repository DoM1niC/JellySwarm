package resolve

import (
	"slices"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/naming"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Übertragen aus tests/Jellyfin.Server.Implementations.Tests/Library und Jellyfin.Providers.Tests/MediaInfo.

func TestAttributeValue(t *testing.T) {
	t.Parallel()
	for _, r := range [][3]string{
		{"Superman: Red Son [imdbid=tt10985510]", "imdbid", "tt10985510"},
		{"Superman: Red Son [imdb=tt10985510]", "imdbid", "tt10985510"},
		{"Superman: Red Son [imdbid-tt10985510]", "imdbid", "tt10985510"},
		{"Superman: Red Son [imdb-tt10985510]", "imdbid", "tt10985510"},
		{"Superman: Red Son - tt10985510", "imdbid", "tt10985510"},
		{"Superman: Red Son {imdbid=tt10985510}", "imdbid", "tt10985510"},
		{"Superman: Red Son {imdb=tt10985510}", "imdbid", "tt10985510"},
		{"Superman: Red Son {imdbid-tt10985510}", "imdbid", "tt10985510"},
		{"Superman: Red Son {imdb-tt10985510}", "imdbid", "tt10985510"},
		{"Superman: Red Son (imdbid=tt10985510)", "imdbid", "tt10985510"},
		{"Superman: Red Son (imdb=tt10985510)", "imdbid", "tt10985510"},
		{"Superman: Red Son (imdbid-tt10985510)", "imdbid", "tt10985510"},
		{"Superman: Red Son (imdb-tt10985510)", "imdbid", "tt10985510"},
		{"Superman: Red Son", "imdbid", ""},
		{"Superman: Red Son [imdbid1=tt11111111][imdbid=tt10985510]", "imdbid", "tt10985510"},
		{"Superman: Red Son [imdbid1=tt11111111][imdb=tt10985510]", "imdbid", "tt10985510"},
		{"Superman: Red Son {imdbid1=tt11111111}(imdbid=tt10985510)", "imdbid", "tt10985510"},
		{"Superman: Red Son {imdbid1=tt11111111}(imdb=tt10985510)", "imdbid", "tt10985510"},
		{"Superman: Red Son (imdbid1-tt11111111)[imdbid=tt10985510]", "imdbid", "tt10985510"},
		{"Superman: Red Son (imdbid1-tt11111111)[imdb=tt10985510]", "imdbid", "tt10985510"},
		{"Superman: Red Son [tmdbid=618355][imdbid=tt10985510]", "imdbid", "tt10985510"},
		{"Superman: Red Son [tmdbid=618355][imdb=tt10985510]", "imdbid", "tt10985510"},
		{"Superman: Red Son [tmdbid-618355]{imdbid-tt10985510}", "imdbid", "tt10985510"},
		{"Superman: Red Son [tmdbid-618355]{imdb-tt10985510}", "imdbid", "tt10985510"},
		{"Superman: Red Son (tmdbid-618355)[imdbid-tt10985510]", "tmdbid", "618355"},
		{"Superman: Red Son (tmdbid-618355)[imdb-tt10985510]", "tmdbid", "618355"},
		{"Superman: Red Son [providera-id=1]", "providera-id", "1"},
		{"Superman: Red Son [providerb-id=2]", "providerb-id", "2"},
		{"Superman: Red Son [providera id=4]", "providera id", "4"},
		{"Superman: Red Son [providerb id=5]", "providerb id", "5"},
		{"Superman: Red Son [provider=99][providerid=5]", "providerid", "5"},
		{"Superman: Red Son [tmdbid=3]", "tmdbid", "3"},
		{"Superman: Red Son [tmdb=3]", "tmdbid", "3"},
		{"Superman: Red Son [tmdbid-3]", "tmdbid", "3"},
		{"Superman: Red Son [tmdb-3]", "tmdbid", "3"},
		{"Superman: Red Son {tmdbid=3}", "tmdbid", "3"},
		{"Superman: Red Son {tmdb=3}", "tmdbid", "3"},
		{"Superman: Red Son {tmdbid-3}", "tmdbid", "3"},
		{"Superman: Red Son {tmdb-3}", "tmdbid", "3"},
		{"Superman: Red Son (tmdbid=6)", "tmdbid", "6"},
		{"Superman: Red Son (tmdb=6)", "tmdbid", "6"},
		{"Superman: Red Son (tmdbid-6)", "tmdbid", "6"},
		{"Superman: Red Son (tmdb-6)", "tmdbid", "6"},
		{"Superman: Red Son [tvdbid=6]", "tvdbid", "6"},
		{"Superman: Red Son [tvdb=6]", "tvdbid", "6"},
		{"Superman: Red Son [tvdbid-6]", "tvdbid", "6"},
		{"Superman: Red Son [tvdb-6]", "tvdbid", "6"},
		{"Superman: Red Son {tvdbid=3}", "tvdbid", "3"},
		{"Superman: Red Son {tvdb=3}", "tvdbid", "3"},
		{"Superman: Red Son {tvdbid-3}", "tvdbid", "3"},
		{"Superman: Red Son {tvdb-3}", "tvdbid", "3"},
		{"Superman: Red Son (tvdbid=6)", "tvdbid", "6"},
		{"Superman: Red Son (tvdb=6)", "tvdbid", "6"},
		{"Superman: Red Son (tvdbid-6)", "tvdbid", "6"},
		{"Superman: Red Son (tvdb-6)", "tvdbid", "6"},
		{"[tmdbid=618355]", "tmdbid", "618355"},
		{"[tmdb=618355]", "tmdbid", "618355"},
		{"{tmdbid=618355}", "tmdbid", "618355"},
		{"{tmdb=618355}", "tmdbid", "618355"},
		{"(tmdbid=618355)", "tmdbid", "618355"},
		{"(tmdb=618355)", "tmdbid", "618355"},
		{"[tmdbid-618355]", "tmdbid", "618355"},
		{"[tmdb-618355]", "tmdbid", "618355"},
		{"{tmdbid-618355)", "tmdbid", ""},
		{"{tmdb-618355)", "tmdbid", ""},
		{"[tmdbid-618355}", "tmdbid", ""},
		{"[tmdb-618355}", "tmdbid", ""},
		{"tmdbid=111111][tmdbid=618355]", "tmdbid", "618355"},
		{"tmdbid=111111][tmdb=618355]", "tmdbid", "618355"},
		{"[tmdbid=618355]tmdbid=111111]", "tmdbid", "618355"},
		{"[tmdb=618355]tmdbid=111111]", "tmdbid", "618355"},
		{"tmdbid=618355]", "tmdbid", ""},
		{"tmdb=618355]", "tmdbid", ""},
		{"[tmdbid=618355", "tmdbid", ""},
		{"[tmdb=618355", "tmdbid", ""},
		{"tmdbid=618355", "tmdbid", ""},
		{"tmdb=618355", "tmdbid", ""},
		{"tmdbid=", "tmdbid", ""},
		{"tmdb=", "tmdbid", ""},
		{"tmdbid", "tmdbid", ""},
		{"tmdb", "tmdbid", ""},
		{"[tmdbid= ][tmdbid=223344]", "tmdbid", "223344"},
		{"[tmdb= ][tmdb=223344]", "tmdbid", "223344"},
		{"[tmdbid=  ][tmdb=223344]", "tmdbid", "223344"},
		{"[tmdb=   ][tmdbid=223344]", "tmdbid", "223344"},
		{"[tmdbid=][imdbid=tt10985510]", "tmdbid", ""},
		{"[tmdb=][imdbid=tt10985510]", "tmdbid", ""},
		{"[tmdbid-][imdbid-tt10985510]", "tmdbid", ""},
		{"[tmdb-][imdbid-tt10985510]", "tmdbid", ""},
		{"Superman: Red Son [tmdbid-618355][tmdbid=1234567]", "tmdbid", "618355"},
		{"Superman: Red Son [tmdb-618355][tmdbid=1234567]", "tmdbid", "618355"},
		{"{tmdbid=}{imdbid=tt10985510}", "tmdbid", ""},
		{"{tmdb=}{imdbid=tt10985510}", "tmdbid", ""},
		{"(tmdbid-)(imdbid-tt10985510)", "tmdbid", ""},
		{"(tmdb-)(imdbid-tt10985510)", "tmdbid", ""},
		{"Superman: Red Son {tmdbid-618355}{tmdbid=1234567}", "tmdbid", "618355"},
		{"Superman: Red Son {tmdb-618355}{tmdbid=1234567}", "tmdbid", "618355"},
		{"Superman: Red Son - tt10985510 [imdbid1=tt11]", "imdbid", "tt10985510"},
		{"Superman: Red Son [tmdb=618355][tmdbid1=1]", "tmdbid", "618355"},
		{"Superman: Red Son [tmdb=618355][tmdbid=12345]", "tmdbid", "618355"},
	} {
		if got := AttributeValue(r[0], r[1]); got != r[2] {
			t.Errorf("%s %s: %q, erwartet %q", r[0], r[1], got, r[2])
		}
	}
}

func TestIgnoredByName(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]bool{
		"/media/small.jpg":                              true,
		"/media/albumart.jpg":                           true,
		"/media/movie.sample.mp4":                       true,
		"/media/movie/sample.mp4":                       true,
		"/media/movie/sample/movie.mp4":                 true,
		"/foo/sample/bar/baz.mkv":                       false,
		"/media/movies/the sample/the sample.mkv":       false,
		"/media/movies/sampler.mkv":                     false,
		"/media/movies/#Recycle/test.txt":               true,
		"/media/movies/#recycle/":                       true,
		"/media/movies/#recycle":                        true,
		"thumbs.db":                                     true,
		`C:\media\movies\movie.avi`:                     false,
		"/media/.hiddendir/file.mp4":                    false,
		"/media/dir/.hiddenfile.mp4":                    true,
		"/media/dir/._macjunk.mp4":                      true,
		"/volume1/video/Series/@eaDir":                  true,
		"/volume1/video/Series/@eaDir/file.txt":         true,
		"/directory/@Recycle":                           true,
		"/directory/@Recycle/file.mp3":                  true,
		"/media/movies/.@__thumb":                       true,
		"/media/movies/.@__thumb/foo-bar-thumbnail.png": true,
		"/media/music/Foo B.A.R./epic.flac":             false,
		"/media/music/Foo B.A.R":                        false,
		"/media/music/Foo B.A.R.":                       false,
		"/movies/.zfs/snapshot/AutoM-2023-09":           true,
	} {
		if IgnoredByName(path) != want {
			t.Errorf("%s: %v", path, !want)
		}
	}
}

func TestIgnoreRules(t *testing.T) {
	t.Parallel()
	rule1 := "SPs"
	rule2 := "SPs\n!thebestshot.mkv"
	rule3 := "*.txt\n" + `{\colortbl;\red255\green255\blue255;}` + "\nvideos/\n" + `\invalid\escape\sequence` + "\n*.mkv"
	rule4 := `{\colortbl;\red255\green255\blue255;}` + "\n" + `\invalid\escape\sequence`
	for _, r := range []struct {
		rules, path string
		want        bool
	}{
		{rule1, "f:/cd/sps/ffffff.mkv", true}, {rule1, "cd/sps/ffffff.mkv", true}, {rule1, "/cd/sps/ffffff.mkv", true},
		{rule2, "f:/cd/sps/ffffff.mkv", true}, {rule2, "cd/sps/ffffff.mkv", true}, {rule2, "/cd/sps/ffffff.mkv", true},
		{rule2, "f:/cd/sps/thebestshot.mkv", false}, {rule2, "cd/sps/thebestshot.mkv", false}, {rule2, "/cd/sps/thebestshot.mkv", false},
		{rule3, "test.txt", true}, {rule3, "videos/movie.mp4", true}, {rule3, "movie.mkv", true}, {rule3, "test.mp3", false},
		{rule4, "any-file.txt", true}, {rule4, "any/path/to/file.mkv", true},
		{rule1, `C:\cd\sps\ffffff.mkv`, false}, {rule1, `D:\media\sps\movie.mkv`, false},
		{"", "/a", true}, {"   \n\t\n   ", "/a", true}, {"# nur Kommentar", "/a", false},
		// Umformung der Bibliothek „Ignore“
		{"a/**/b", "/a/b", false}, {"/a/**/b", "a/x/y/b", true}, {"**/b.mkv", "/a/x/b.mkv", true}, {"b?.mkv", "/a/b1.mkv", true},
		{"a/", "/x/a/", true}, {"a/", "/x/a", false}, {`\!a`, "/!a", true}, {"[ab].mkv", "/x/b.mkv", true}, {"*.mkv", "/x/b.mkv.txt", false},
	} {
		if got := parseIgnore([]byte(r.rules)).ignores(r.path, false); got != r.want {
			t.Errorf("%q %s: %v", r.rules, r.path, got)
		}
	}
}

func TestDotIgnoreFile(t *testing.T) {
	t.Parallel()
	m := newFS("/t/sub1/sub2/test.tmp")
	m.files["/t/.ignore"] = "*.tmp\nordner/"
	ignored := func(path string, isDir bool) bool {
		r := (&Resolver{FS: m}).start(t.Context(), "", nil)
		return r.dotIgnored(Entry{Path: path, Name: naming.Base(path), IsDir: isDir})
	}
	if !ignored("/t/sub1/sub2/test.tmp", false) || ignored("/t/sub1/sub2/test.txt", false) || !ignored("/t/ordner", true) || ignored("/t/ordner", false) {
		t.Error("Regeln aus dem Ordner darüber")
	}
	m.files["/t/sub1/.ignore"] = "*.txt" // die nächste Datei gilt allein
	if ignored("/t/sub1/sub2/test.tmp", false) || !ignored("/t/sub1/sub2/test.txt", false) {
		t.Error("nächste .ignore")
	}
	m.files["/t/sub1/.ignore"] = ""
	if !ignored("/t/sub1/a.mkv", false) || !ignored("/t/sub1", true) {
		t.Error("leere Datei übergeht alles")
	}
}

func library(path string) *folder {
	it := newItem(dto.BaseItemKindFolder, path)
	it.ID = dto.MD5ID(path)
	return &folder{item: it}
}

func below(f *folder, kind store.Kind, path string) *folder {
	it := newItem(kind, path)
	it.ID, it.ParentID = dto.MD5ID(path), f.item.ID
	return &folder{item: it, parent: f}
}

func TestCoreIgnoreRule(t *testing.T) {
	t.Parallel()
	r := (&Resolver{FS: newFS()}).start(t.Context(), "", nil)
	top := library("/Movies")
	inner := below(top, dto.BaseItemKindFolder, "/Movies/Up")
	for _, c := range []struct {
		path   string
		isDir  bool
		parent *folder
		want   bool
	}{
		{"/Series/Extras", true, top, false}, {"/Media/big.jpg", false, inner, false}, {"/Media/small.jpg", false, inner, true},
		{"/Movies/Up/extras", true, nil, false}, {"/Movies/Up/extras", true, inner, true},
		{"/Movies/Up/intro.mp3", false, inner, false}, {"/Movies/Up/theme.mp3", false, inner, true}, {"/Movies/Up/theme.mp3", false, nil, false},
	} {
		if got := r.ignored(Entry{Path: c.path, Name: naming.Base(c.path), IsDir: c.isDir}, c.parent); got != c.want {
			t.Errorf("%s: %v", c.path, got)
		}
	}
}

func TestProviderIDsFromPath(t *testing.T) {
	t.Parallel()
	ids := func(kind store.Kind, path string) map[string]string {
		r := (&Resolver{}).start(t.Context(), "tvshows", nil)
		it := newItem(kind, path)
		r.describe(it, Entry{Name: "x"}, Entry{}, nil)
		return it.ProviderIDs
	}
	const season, series, episode = dto.BaseItemKindSeason, dto.BaseItemKindSeries, dto.BaseItemKindEpisode
	for _, c := range []struct {
		kind       store.Kind
		path, want string
	}{
		{season, "/media/Show/Season 01 [tvdbid=12345]", "Tvdb=12345"}, {season, "/media/Show/Season 01 [tvdbid-12345]", "Tvdb=12345"},
		{season, "/media/Show/Season 01 (tvdbid=12345)", "Tvdb=12345"}, {season, "/media/Show/Season 02 [tvmazeid=67890]", "TvMaze=67890"},
		{season, "/media/Show/Season 02 [tvmazeid-67890]", "TvMaze=67890"}, {season, "/media/Show/Season 03 [tmdbid=99999]", "Tmdb=99999"},
		{season, "/media/Show/Season 03 [tmdbid-99999]", "Tmdb=99999"}, {season, "/media/Show/Season 01 [anidbid=11111]", "AniDB=11111"},
		{season, "/media/Show/Season 01 [anidbid-11111]", "AniDB=11111"}, {season, "/media/Show/Season 02 [anilistid=22222]", "AniList=22222"},
		{season, "/media/Show/Season 02 (anilistid=22222)", "AniList=22222"}, {season, "/media/Show/Season 03 [anisearchid=33333]", "AniSearch=33333"},
		{series, "/media/Show [tvdbid=12345]", "Tvdb=12345"}, {series, "/media/Show [tvdbid-12345]", "Tvdb=12345"},
		{series, "/media/Show (tvdbid=12345)", "Tvdb=12345"}, {series, "/media/Show [tvmazeid=67890]", "TvMaze=67890"},
		{series, "/media/Show [tvmazeid-67890]", "TvMaze=67890"}, {series, "/media/Show [tmdbid=99999]", "Tmdb=99999"},
		{series, "/media/Show [tmdbid-99999]", "Tmdb=99999"}, {series, "/media/Show [imdbid=tt1234567]", "Imdb=tt1234567"},
		{series, "/media/Show [imdbid-tt1234567]", "Imdb=tt1234567"}, {series, "/media/Show [anidbid=11111]", "AniDB=11111"},
		{series, "/media/Show [anilistid=22222]", "AniList=22222"}, {series, "/media/Show [anisearchid=33333]", "AniSearch=33333"},
		{episode, "/media/Show/Season 01/Show S01E01 [tvdbid=12345].mkv", "Tvdb=12345"}, {episode, "/media/Show/Season 01/Show S01E01 [tvdbid-12345].mkv", "Tvdb=12345"},
		{episode, "/media/Show/Season 01/Show S01E01 (tvdbid=12345).mkv", "Tvdb=12345"}, {episode, "/media/Show/Season 02/Show S02E03 [tvmazeid=67890].mkv", "TvMaze=67890"},
		{episode, "/media/Show/Season 02/Show S02E03 [tvmazeid-67890].mkv", "TvMaze=67890"}, {episode, "/media/Show/Season 03/Show S03E04 [tmdbid=99999].mkv", "Tmdb=99999"},
		{episode, "/media/Show/Season 03/Show S03E04 [tmdbid-99999].mkv", "Tmdb=99999"}, {episode, "/media/Show/Season 04/Show S04E05 [imdbid=tt1234567].mkv", "Imdb=tt1234567"},
		{episode, "/media/Show/Season 04/Show S04E05 [imdbid-tt1234567].mkv", "Imdb=tt1234567"},
		{season, "/media/Show/Season 01 [tvdbid=12345][tmdbid=99999]", "Tmdb=99999 Tvdb=12345"},
		{season, "/media/Show [tvdbid=11111]/Season 01 [tvdbid=22222]", "Tvdb=22222"}, {season, "/media/Show [tvdbid=11111]/Season 01", ""},
		{series, "/media/Show [tmdbid=unsinn]", ""}, {series, "/media/Show", ""}, {series, "/media/Show [tvdbid=12345][imdbid=tt1234567]", "Imdb=tt1234567 Tvdb=12345"},
		{episode, "/media/Show [tvdbid=11111]/Season 01 [tvdbid=22222]/Show S01E01 [tvdbid=33333].mkv", "Tvdb=33333"},
		{episode, "/media/Show/Season 01/Show S01E01 [tvdbid=12345][tmdbid=99999].mkv", "Tmdb=99999 Tvdb=12345"},
	} {
		var got []string
		for k, v := range ids(c.kind, c.path) {
			got = append(got, k+"="+v)
		}
		slices.Sort(got)
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s: %q, erwartet %q", c.path, s, c.want)
		}
	}
}

func TestEpisodeResolver(t *testing.T) {
	t.Parallel()
	r := (&Resolver{FS: newFS("/tv/x")}).start(t.Context(), "tvshows", nil)
	top := library("/tv")
	path := "/tv/All My Children/Season 01/Extras/All My Children S01E01 - Behind The Scenes.mkv"
	if r.episode(&args{Entry: Entry{Path: path}, ctype: "tvshows", parent: below(top, dto.BaseItemKindFolder, "/tv/All My Children/Season 01/Extras")}) != nil {
		t.Error("Extra als Folge")
	}
	// Die Serie heißt „Extras“. Das Original prüft das nur mit einer Attrappe für ResolveVideo, hier zählt der ganze Weg.
	wantTree(t, newFS("/tv/Extras/Extras S01E01.mkv", "/tv/Extras/Season 2/Extras S02E01.mkv"), "/tv", "tvshows", `Series /tv/Extras
		  Episode /tv/Extras/Extras S01E01.mkv
		  Season /tv/Extras/Season 2
		    Episode /tv/Extras/Season 2/Extras S02E01.mkv`)
}

func TestAudioBookFolder(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		files string // mit | getrennt, Ordner enden auf /
		ok    bool
	}{
		{"words.mp3", true}, {"chapter 01.mp3", true}, {"part 1.mp3", true}, {"chapter 01.mp3|non-media.txt", true}, {"01.mp3|subdirectory/", true},
		{"title.mp3|title.epub", true}, {"", false},
		{"subdirectory/", false}, {"non-media.txt", false}, {"Name.mp3|Another Name.mp3", false}, {"01.mp3|02.mp3", false},
		{"chapter 01.mp3|chapter 02.mp3", false}, {"part 1.mp3|part 2.mp3", false}, {"chapter 01 part 01.mp3|chapter 01 part 02.mp3", false},
		{"chapter 01.mp3|part 2.mp3", false}, {"book title.mp3|chapter name.mp3", false}, {"01 Content.mp3|01 Credits.mp3", false},
		{"Chapter Name.mp3|Part 1.mp3", false},
	} {
		dir := "/parent/title/"
		if !c.ok {
			dir = "/parent/book title/"
		}
		var children []Entry
		for f := range strings.SplitSeq(c.files, "|") {
			if f == "" {
				continue
			}
			name, isDir := strings.CutSuffix(f, "/")
			children = append(children, Entry{Path: dir + name, Name: name, IsDir: isDir})
		}
		r := (&Resolver{FS: newFS()}).start(t.Context(), "books", nil)
		if got := r.audio(&args{Entry: Entry{Path: strings.TrimSuffix(dir, "/"), IsDir: true}, ctype: "books", children: children}); (got != nil) != c.ok {
			t.Errorf("%s: %v", c.files, got)
		}
	}
}

func TestMovieResolver(t *testing.T) {
	t.Parallel()
	r := (&Resolver{FS: newFS()}).start(t.Context(), "", nil)
	if r.movie(&args{Entry: Entry{Path: "/movies/Black Panther (2018)/Black Panther (2018) - 1080p 3D.mk3d"}}) == nil {
		t.Error("Fassung ohne Elternordner")
	}
	for name, extras := range map[string]string{"Sample": "", "sample": "", "SAMPLE": "", "samples": "\n+ Video /media/Outer Colony (2026)/samples/x.mkv"} {
		wantTree(t, newFS("/media/Outer Colony (2026)/Outer Colony (2026).mkv", "/media/Outer Colony (2026)/"+name+"/x.mkv"), "/media", "movies",
			"Movie /media/Outer Colony (2026)/Outer Colony (2026).mkv"+extras)
	}
	wantTree(t, newFS("/media/Outer Colony (2026)/Outer Colony (2026).mkv", "/media/Outer Colony (2026)/Feature/"), "/media", "movies",
		`Folder /media/Outer Colony (2026)
		  Movie /media/Outer Colony (2026)/Outer Colony (2026).mkv
		  Folder /media/Outer Colony (2026)/Feature`)
	wantTree(t, newFS("/movies/La Chimera (2023)/La Chimera (2023).mkv", "/movies/La Chimera (2023)/Sample1.mkv", "/movies/La Chimera (2023)/Sample2.mkv"),
		"/movies", "movies", `Movie /movies/La Chimera (2023)/La Chimera (2023).mkv
		+ Video /movies/La Chimera (2023)/Sample1.mkv
		+ Video /movies/La Chimera (2023)/Sample2.mkv`)
}

func TestSeriesNeedsHint(t *testing.T) {
	t.Parallel()
	wantTree(t, newFS("/media/Show [tvdbid=12345]/"), "/media", "", "Folder /media/Show [tvdbid=12345]")
}

func TestFindExtras(t *testing.T) {
	t.Parallel()
	const movie, series = dto.BaseItemKindMovie, dto.BaseItemKindSeries
	for _, c := range []struct {
		name  string
		kind  store.Kind
		owner string
		files []string
		want  []string // Pfad im Ordner | Art | ExtraType | Name (? = im Original nicht geprüft), nach Pfad geordnet
	}{
		{"SeparateMovieFolder", movie, "/movies/Up/Up.mkv", []string{"Up - trailer.mkv", "Up - sample.mkv", "Up something else.mkv", "Up-extra.mkv"},
			[]string{"Up - sample.mkv|Video|Sample|?", "Up - trailer.mkv|Trailer|Trailer|?", "Up-extra.mkv|Video|Unknown|?"}},
		{"CleanExtraNames", movie, "/movies/Up/Up.mkv", []string{"Recording the audio[Bluray]-behindthescenes.mkv", "Interview with the dog-interview.mkv", "shorts/Balloons[1080p].mkv"},
			[]string{"Interview with the dog-interview.mkv|Video|Interview|Interview with the dog", "Recording the audio[Bluray]-behindthescenes.mkv|Video|BehindTheScenes|Recording the audio",
				"shorts/Balloons[1080p].mkv|Video|Short|Balloons"}},
		{"MixedExtras", movie, "/movies/Up/Up.mkv", []string{"Up - trailer.mkv", "theme.mp3", "not a theme.mp3", "behind the scenes.mkv", "Up - sample.mkv", "Up something else.mkv",
			"trailers/some trailer.mkv", "behind the scenes/the making of Up.mkv", "theme-music/theme2.mp3", "extras/Honest Trailer.mkv"},
			[]string{"Up - sample.mkv|Video|Sample|?", "Up - trailer.mkv|Trailer|Trailer|?", "behind the scenes/the making of Up.mkv|Video|BehindTheScenes|?", "extras/Honest Trailer.mkv|Video|Unknown|?",
				"theme-music/theme2.mp3|Audio|ThemeSong|?", "theme.mp3|Audio|ThemeSong|?", "trailers/some trailer.mkv|Trailer|Trailer|?"}},
		{"OnlyInMovieFolder", movie, "/movies/Up/Up.mkv", []string{"trailer.mkv", "../Another Movie/trailer.mkv"}, []string{"trailer.mkv|Trailer|Trailer|?"}},
		{"WithParts", movie, "/movies/Up/Up - part1.mkv", []string{"Up - part2.mkv", "trailer.mkv"}, []string{"trailer.mkv|Trailer|Trailer|?"}},
		{"WrongExtensions", movie, "/movies/Up/Up.mkv", []string{"trailer.noext", "theme.png", "trailers/trailer.jpg"}, nil},
		{"SeriesWithTrailers", series, "/series/Dexter", []string{"Season 1/S01E01.mkv", "trailer.mkv", "trailers/trailer2.mkv"},
			[]string{"trailer.mkv|Trailer|Trailer|?", "trailers/trailer2.mkv|Trailer|Trailer|?"}},
		{"SeveralContainers", movie, "/movies/Skyscraper (2018)/Skyscraper (2018) - [1080p HEVC].mkv", []string{"Skyscraper (2018) - [1080p HEVC]-trailer.mkv",
			"Skyscraper (2018) - [1080p HEVC]-trailer.mp4", "Skyscraper (2018) - [1080p HEVC]-behindthescenes.mkv", "Skyscraper (2018) - [1080p HEVC]-behindthescenes.mp4"},
			[]string{"Skyscraper (2018) - [1080p HEVC]-behindthescenes.mkv|Video|BehindTheScenes|Behind The Scenes",
				"Skyscraper (2018) - [1080p HEVC]-behindthescenes.mp4|Video|BehindTheScenes|Behind The Scenes 2",
				"Skyscraper (2018) - [1080p HEVC]-trailer.mkv|Trailer|Trailer|Trailer", "Skyscraper (2018) - [1080p HEVC]-trailer.mp4|Trailer|Trailer|Trailer 2"}},
		{"SeveralResolutions", movie, "/movies/Dragon 2 (2014)/Dragon 2 (2014) - [2160p].mkv", []string{"Dragon 2 (2014) - [1080p]-trailer.mkv", "Dragon 2 (2014) - [2160p]-trailer.mkv"},
			[]string{"Dragon 2 (2014) - [1080p]-trailer.mkv|Trailer|Trailer|Trailer", "Dragon 2 (2014) - [2160p]-trailer.mkv|Trailer|Trailer|Trailer 2"}},
		{"Numbered", movie, "/movies/Up (2009)/Up (2009).mkv", []string{"Up (2009)-trailer.mkv", "Up (2009)-trailer2.mkv", "Up (2009)-trailer2.mp4", "Up (2009)-trailer3.mkv"},
			[]string{"Up (2009)-trailer.mkv|Trailer|Trailer|Trailer", "Up (2009)-trailer2.mkv|Trailer|Trailer|Trailer 2", "Up (2009)-trailer2.mp4|Trailer|Trailer|Trailer 3",
				"Up (2009)-trailer3.mkv|Trailer|Trailer|Trailer 4"}},
		{"OwnTitleBesideOwner", movie, "/movies/Up (2009)/Up (2009).mkv", []string{"Up (2009)-trailer.mkv", "Recording the audio-behindthescenes.mkv", "Up (2009)-behindthescenes.mkv"},
			[]string{"Recording the audio-behindthescenes.mkv|Video|BehindTheScenes|Recording the audio", "Up (2009)-behindthescenes.mkv|Video|BehindTheScenes|Behind The Scenes",
				"Up (2009)-trailer.mkv|Trailer|Trailer|Trailer"}},
		{"OwnFolder", movie, "/movies/Up/Up.mkv", []string{"trailers/Teaser.mkv", "trailers/Comic-Con Reel.mkv", "trailers/Official.mkv", "trailers/Official.mp4"},
			[]string{"trailers/Comic-Con Reel.mkv|Trailer|Trailer|Comic-Con Reel", "trailers/Official.mkv|Trailer|Trailer|Official", "trailers/Official.mp4|Trailer|Trailer|Official",
				"trailers/Teaser.mkv|Trailer|Trailer|Teaser"}},
	} {
		dir := c.owner
		m := newFS()
		if c.kind == movie {
			dir = naming.Dir(c.owner)
			m.files[c.owner] = "x"
		}
		for _, f := range c.files {
			if rest, ok := strings.CutPrefix(f, "../"); ok {
				m.files[naming.Dir(dir)+"/"+rest] = "x"
			} else {
				m.files[dir+"/"+f] = "x"
			}
		}
		r := (&Resolver{FS: m}).start(t.Context(), "", nil)
		n := &Node{Item: newItem(c.kind, c.owner)}
		r.addExtras(n, library(naming.Dir(dir)))
		if len(n.Extras) != len(c.want) {
			t.Errorf("%s: %d Extras, erwartet %d", c.name, len(n.Extras), len(c.want))
			continue
		}
		for i, x := range n.Extras {
			w := strings.Split(c.want[i], "|")
			got := []string{strings.TrimPrefix(x.Item.Path, dir+"/"), string(x.Item.Kind), string(*x.Item.ExtraType), x.Item.Name}
			if w[3] == "?" {
				w[3] = got[3]
			}
			if !slices.Equal(got, w) || x.Item.OwnerID != n.Item.ID || !x.Item.ParentID.IsEmpty() {
				t.Errorf("%s: %v, erwartet %v", c.name, got, w)
			}
		}
	}
	// Jahr aus dem Namen des Trailers
	m := newFS("/movies/Up/Up.mkv", "/movies/Up/trailers/Trailer 1 (2013).mkv")
	x := resolveTree(t, m, "/movies", "movies").Children[0].Extras
	if len(x) != 1 || dto.V(x[0].Item.ProductionYear) != 2013 {
		t.Error("Jahr des Trailers fehlt")
	}
}

func TestExtraBelongsToVersion(t *testing.T) {
	t.Parallel()
	n := resolveTree(t, newFS("/f/Mo/Mo - 1080p.mkv", "/f/Mo/Mo - 720p.mkv", "/f/Mo/Mo - 720p-trailer.mkv", "/f/Mo/Mo - 720pish-trailer.mkv"), "/f", "movies").Children[0]
	if len(n.Versions) != 1 || len(n.Versions[0].Extras) != 1 || len(n.Extras) != 1 {
		t.Fatalf("Extras falsch verteilt: %+v", n)
	}
	if x := n.Versions[0].Extras[0].Item; x.OwnerID != n.Versions[0].Item.ID || x.Path != "/f/Mo/Mo - 720p-trailer.mkv" {
		t.Errorf("Besitzer: %+v", x)
	}
}

func TestSidecars(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ movie, files, want string }{
		{"My.Video.mkv", "My.Video.srt", "My.Video.srt"}, {"My.Video.mkv", "My.Video.en.srt", "My.Video.en.srt"},
		{"Example Movie (2021).mp4", "Example Movie (2021).English.Srt", "Example Movie (2021).English.Srt"},
		{"[LTDB] Who Framed Roger Rabbit (1998) - [Bluray-1080p].mkv", "[LTDB] Who Framed Roger Rabbit (1998) - [Bluray-1080p].en.srt",
			"[LTDB] Who Framed Roger Rabbit (1998) - [Bluray-1080p].en.srt"},
		{"My.Video.mkv", "cover.jpg|My.Video.mp3|My.Video.png|My.Video.txt|My.Video Sequel.srt|Some.Other.Video.srt", ""},
		{"My.Video.mkv", "My.Video.idx|My.Video.sub", "My.Video.idx"}, {"My.Video.mkv", "My.Video.idx", ""}, {"My.Video.mkv", "My.Video.sub", "My.Video.sub"},
		{"My.Video.mkv", "My.Video.en.idx|My.Video.en.sub", "My.Video.en.idx"}, {"My.Video.mkv", "My.Video.en.idx|My.Video.de.sub", "My.Video.de.sub"},
	} {
		m := newFS("/v/" + c.movie)
		for f := range strings.SplitSeq(c.files, "|") {
			m.files["/v/"+f] = "x"
		}
		r := (&Resolver{FS: m}).start(t.Context(), "", nil)
		got := r.sidecars(newItem(dto.BaseItemKindMovie, "/v/"+c.movie), naming.ExternalSubtitle)
		for i := range got {
			got[i] = naming.Base(got[i])
		}
		if s := strings.Join(got, "|"); s != c.want {
			t.Errorf("%s: %q, erwartet %q", c.files, s, c.want)
		}
	}
	if (&Resolver{FS: newFS()}).start(t.Context(), "", nil).sidecars(newItem(dto.BaseItemKindMovie, "/weg/a.mkv"), naming.ExternalSubtitle) == nil {
		t.Error("nie nil, sonst fehlt das Feld in der Datenbank")
	}
}

func TestAbsoluteEpisodeNumbers(t *testing.T) {
	t.Parallel()
	series := newItem(dto.BaseItemKindSeries, "/s/Anime")
	ep := newItem(dto.BaseItemKindEpisode, "/s/Anime/Anime - 102.mkv")
	FillEpisodeNumbers(ep, series, nil, series, false)
	before := dto.V(ep.ParentIndexNumber)*1000 + dto.V(ep.IndexNumber)
	series.Data.DisplayOrder = "absolute"
	FillEpisodeNumbers(ep, series, nil, series, true)
	if dto.V(ep.IndexNumber) != 102 || ep.ParentIndexNumber != nil {
		t.Errorf("durchgehend gezählt: %v/%v (vorher %d)", ep.ParentIndexNumber, dto.V(ep.IndexNumber), before)
	}
}
