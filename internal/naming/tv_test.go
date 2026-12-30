package naming

import (
	"strings"
	"testing"
)

func num(v any) *int {
	if n, ok := v.(int); ok {
		return &n
	}
	return nil
}

func str(v any) string { s, _ := v.(string); return s }

func eqInt(t *testing.T, what, input string, got *int, want any) {
	t.Helper()
	if w := num(want); comparePtr(got, w) != 0 {
		t.Errorf("%s von %q: %v, erwartet %v", what, input, show(got), show(w))
	}
}

func show(p *int) any {
	if p == nil {
		return "nichts"
	}
	return *p
}

func eqStr(t *testing.T, what, input, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s von %q: %q, erwartet %q", what, input, got, want)
	}
}

// resolved liefert nie nil, damit fehlende Folgen als leere Werte auffallen.
func resolved(path string, f EpisodeFilter) *Episode {
	if e := Default().ResolveEpisode(path, false, f); e != nil {
		return e
	}
	return &Episode{}
}

func TestAbsoluteEpisodeNumber(t *testing.T) {
	t.Parallel()
	yes := true
	for _, r := range [][]any{
		{"The Simpsons/12.avi", 12},
		{"The Simpsons/The Simpsons 12.avi", 12},
		{"The Simpsons/The Simpsons 82.avi", 82},
		{"The Simpsons/The Simpsons 112.avi", 112},
		{"The Simpsons/Foo_ep_02.avi", 2},
		{"The Simpsons/The Simpsons 889.avi", 889},
		{"The Simpsons/The Simpsons 101.avi", 101},
	} {
		eqInt(t, "Folge", str(r[0]), resolved(str(r[0]), EpisodeFilter{Absolute: &yes}).Episode, r[1])
	}
}

func TestDailyEpisode(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"/server/anything_1996.11.14.mp4", "anything", 1996, 11, 14},
		{"/server/anything_1996-11-14.mp4", "anything", 1996, 11, 14},
		{"/server/james.corden.2017.04.20.anne.hathaway.720p.hdtv.x264-crooks.mkv", "james.corden", 2017, 04, 20},
		{"/server/ABC News 2018_03_24_19_00_00.mkv", "ABC News", 2018, 03, 24},
		{"/server/Jeopardy 2023 07 14 HDTV x264 AC3.mkv", "Jeopardy", 2023, 07, 14},
	} {
		path := str(r[0])
		e := resolved(path, EpisodeFilter{})
		eqInt(t, "Staffel", path, e.Season, nil)
		eqInt(t, "Folge", path, e.Episode, nil)
		eqInt(t, "Jahr", path, e.Year, r[2])
		eqInt(t, "Monat", path, e.Month, r[3])
		eqInt(t, "Tag", path, e.Day, r[4])
		eqStr(t, "Serie", path, strings.ToLower(e.Series), strings.ToLower(str(r[1])))
	}
}

func TestEpisodeNumber(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"Season 21/One Piece 1001", 1001},
		{"Watchmen (2019)/Watchmen 1x03 [WEBDL-720p][EAC3 5.1][h264][-TBS] - She Was Killed by Space Junk.mkv", 3},
		{"The Daily Show/The Daily Show 25x22 - [WEBDL-720p][AAC 2.0][x264] Noah Baumbach-TBS.mkv", 22},
		{"Castle Rock 2x01 Que el rio siga su curso [WEB-DL HULU 1080p h264 Dual DD5.1 Subs].mkv", 1},
		{"After Life 1x06 Episodio 6 [WEB-DL NF 1080p h264 Dual DD 5.1 Sub].mkv", 6},
		{"Season 02/S02E03 blah.avi", 3},
		{"Season 2/02x03 - 02x04 - 02x15 - Ep Name.mp4", 3},
		{"Season 02/02x03 - x04 - x15 - Ep Name.mp4", 3},
		{"Season 1/01x02 blah.avi", 2},
		{"Season 1/S01x02 blah.avi", 2},
		{"Season 1/S01E02 blah.avi", 2},
		{"Season 2/Elementary - 02x03-04-15 - Ep Name.mp4", 3},
		{"Season 1/S01xE02 blah.avi", 2},
		{"Season 1/seriesname S01E02 blah.avi", 2},
		{"Season 2/Episode - 16.avi", 16},
		{"Season 2/Episode 16.avi", 16},
		{"Season 2/Episode 16 - Some Title.avi", 16},
		{"Season 2/16 Some Title.avi", 16},
		{"Season 2/16 - 12 Some Title.avi", 16},
		{"Season 2/7 - 12 Angry Men.avi", 7},
		{"Season 1/seriesname 01x02 blah.avi", 2},
		{"Season 25/The Simpsons.S25E09.Steal this episode.mp4", 9},
		{"Season 1/seriesname S01x02 blah.avi", 2},
		{"Season 2/Elementary - 02x03 - 02x04 - 02x15 - Ep Name.mp4", 3},
		{"Season 1/seriesname S01xE02 blah.avi", 2},
		{"Season 02/Elementary - 02x03 - x04 - x15 - Ep Name.mp4", 3},
		{"Season 02/Elementary - 02x03x04x15 - Ep Name.mp4", 3},
		{"Season 2/02x03-04-15 - Ep Name.mp4", 3},
		{"Season 02/02x03-E15 - Ep Name.mp4", 3},
		{"Season 02/Elementary - 02x03-E15 - Ep Name.mp4", 3},
		{"Season 1/Elementary - S01E23-E24-E26 - The Woman.mp4", 23},
		{"Season 2009/S2009E23-E24-E26 - The Woman.mp4", 23},
		{"Season 2009/2009x02 blah.avi", 2},
		{"Season 2009/S2009x02 blah.avi", 2},
		{"Season 2009/S2009E02 blah.avi", 2},
		{"Season 2009/seriesname 2009x02 blah.avi", 2},
		{"Season 2009/Elementary - 2009x03x04x15 - Ep Name.mp4", 3},
		{"Season 2009/2009x03x04x15 - Ep Name.mp4", 3},
		{"Season 2009/Elementary - 2009x03-E15 - Ep Name.mp4", 3},
		{"Season 2009/S2009xE02 blah.avi", 2},
		{"Season 2009/Elementary - S2009E23-E24-E26 - The Woman.mp4", 23},
		{"Season 2009/seriesname S2009xE02 blah.avi", 2},
		{"Season 2009/2009x03-E15 - Ep Name.mp4", 3},
		{"Season 2009/seriesname S2009E02 blah.avi", 2},
		{"Season 2009/2009x03 - 2009x04 - 2009x15 - Ep Name.mp4", 3},
		{"Season 2009/2009x03 - x04 - x15 - Ep Name.mp4", 3},
		{"Season 2009/seriesname S2009x02 blah.avi", 2},
		{"Season 2009/Elementary - 2009x03 - 2009x04 - 2009x15 - Ep Name.mp4", 3},
		{"Season 2009/Elementary - 2009x03-04-15 - Ep Name.mp4", 3},
		{"Season 2009/2009x03-04-15 - Ep Name.mp4", 3},
		{"Season 2009/Elementary - 2009x03 - x04 - x15 - Ep Name.mp4", 3},
		{"Season 1/02 - blah-02 a.avi", 2},
		{"Season 1/02 - blah.avi", 2},
		{"Season 2/02 - blah 14 blah.avi", 2},
		{"Season 2/02.avi", 2},
		{"Season 2/2. Infestation.avi", 2},
		{"The Wonder Years/The.Wonder.Years.S04.PDTV.x264-JCH/The Wonder Years s04e07 Christmas Party NTSC PDTV.avi", 7},
		{"Running Man/Running Man S2017E368.mkv", 368},
		{"Season 2/[HorribleSubs] Hunter X Hunter - 136 [720p].mkv", 136},
		{"Log Horizon 2/[HorribleSubs] Log Horizon 2 - 03 [720p].mkv", 3},
		{"Season 1/seriesname 05.mkv", 5},
		{"[BBT-RMX] Ranma ½ - 154 [50AC421A].mkv", 154},
		{"Season 2/Episode 21 - 94 Meetings.mp4", 21},
		{"/The.Legend.of.Condor.Heroes.2017.V2.web-dl.1080p.h264.aac-hdctv/The.Legend.of.Condor.Heroes.2017.E07.V2.web-dl.1080p.h264.aac-hdctv.mkv", 7},
		{"Season 3/The Series Season 3 Episode 9 - The title.avi", 9},
		{"Season 3/The Series S3 E9 - The title.avi", 9},
		{"Season 3/S003 E009.avi", 9},
		{"Season 3/Season 3 Episode 9.avi", 9},
		{"[VCB-Studio] Re Zero kara Hajimeru Isekai Seikatsu [21][Ma10p_1080p][x265_flac].mkv", 21},
		{"[CASO&Sumisora][Oda_Nobuna_no_Yabou][04][BDRIP][1920x1080][x264_AAC][7620E503].mp4", 4},
		{"Case Closed (1996-2007)/Case Closed - 317.mkv", 317},
		{"Season 2/Hunter X Hunter - 101.mkv", 101},
		{"Season 1/Show Name - 1234 [720p].mkv", 1234},
	} {
		eqInt(t, "Folge", str(r[0]), Default().ParseEpisode(str(r[0]), false, EpisodeFilter{}).Episode, r[1])
	}
}

func TestEpisodeNumberWithoutSeason(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{8, "The Simpsons/The Simpsons.S25E08.Steal this episode.mp4"},
		{2, "The Simpsons/The Simpsons - 02 - Ep Name.avi"},
		{2, "The Simpsons/02.avi"},
		{2, "The Simpsons/02 - Ep Name.avi"},
		{2, "The Simpsons/02-Ep Name.avi"},
		{2, "The Simpsons/02.EpName.avi"},
		{2, "The Simpsons/The Simpsons - 02.avi"},
		{2, "The Simpsons/The Simpsons - 02 Ep Name.avi"},
		{7, "GJ Club (2013)/GJ Club - 07.mkv"},
		{317, "Case Closed (1996-2007)/Case Closed - 317.mkv"},
	} {
		eqInt(t, "Folge", str(r[1]), resolved(str(r[1]), EpisodeFilter{}).Episode, r[0])
	}
}

func TestParseEpisode(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"/media/Foo/Foo-S01E01", true, "Foo", 1, 1},
		{"/media/Foo - S04E011", true, "Foo", 4, 11},
		{"/media/Foo/Foo s01x01", true, "Foo", 1, 1},
		{"/media/Foo (2019)/Season 4/Foo (2019).S04E03", true, "Foo (2019)", 4, 3},
		{"D:\\media\\Foo\\Foo-S01E01", true, "Foo", 1, 1},
		{"D:\\media\\Foo - S04E011", true, "Foo", 4, 11},
		{"D:\\media\\Foo\\Foo s01x01", true, "Foo", 1, 1},
		{"D:\\media\\Foo (2019)\\Season 4\\Foo (2019).S04E03", true, "Foo (2019)", 4, 3},
		{"/Season 2/Elementary - 02x03-04-15 - Ep Name.mp4", false, "Elementary", 2, 3},
		{"/Season 1/seriesname S01E02 blah.avi", false, "seriesname", 1, 2},
		{"/Running Man/Running Man S2017E368.mkv", false, "Running Man", 2017, 368},
		{"/Season 1/seriesname 01x02 blah.avi", false, "seriesname", 1, 2},
		{"/Season 25/The Simpsons.S25E09.Steal this episode.mp4", false, "The Simpsons", 25, 9},
		{"/Season 1/seriesname S01x02 blah.avi", false, "seriesname", 1, 2},
		{"/Season 2/Elementary - 02x03 - 02x04 - 02x15 - Ep Name.mp4", false, "Elementary", 2, 3},
		{"/Season 1/seriesname S01xE02 blah.avi", false, "seriesname", 1, 2},
		{"/Season 02/Elementary - 02x03 - x04 - x15 - Ep Name.mp4", false, "Elementary", 2, 3},
		{"/Season 02/Elementary - 02x03x04x15 - Ep Name.mp4", false, "Elementary", 2, 3},
		{"/Season 02/Elementary - 02x03-E15 - Ep Name.mp4", false, "Elementary", 2, 3},
		{"/Season 1/Elementary - S01E23-E24-E26 - The Woman.mp4", false, "Elementary", 1, 23},
		{"/The Wonder Years/The.Wonder.Years.S04.PDTV.x264-JCH/The Wonder Years s04e07 Christmas Party NTSC PDTV.avi", false, "The Wonder Years", 4, 7},
		{"/The.Sopranos/Season 3/The Sopranos Season 3 Episode 09 - The Telltale Moozadell.avi", false, "The Sopranos", 3, 9},
	} {
		path := str(r[0])
		e := Default().ParseEpisode(path, r[1].(bool), EpisodeFilter{})
		if !e.Success {
			t.Errorf("%q nicht erkannt", path)
		}
		eqStr(t, "Serie", path, e.Series, str(r[2]))
		eqInt(t, "Staffel", path, e.Season, r[3])
		eqInt(t, "Folge", path, e.Episode, r[4])
	}
}

func TestParseEpisodeFilter(t *testing.T) {
	t.Parallel()
	flag := func(v any) *bool {
		if b, ok := v.(bool); ok {
			return &b
		}
		return nil
	}
	for _, r := range [][]any{
		{"/test/01-03.avi", true, true},
	} {
		if !Default().ParseEpisode(str(r[0]), false, EpisodeFilter{Named: flag(r[1]), Optimistic: flag(r[2])}).Success {
			t.Errorf("%v nicht erkannt", r)
		}
	}
}

func TestParseEpisodeSpecialCases(t *testing.T) {
	t.Parallel()
	o := Default()
	if o.ParseEpisode("Series Special (1920x1080).mkv", false, EpisodeFilter{}).Success {
		t.Error("Auflösung als Folge gelesen")
	}
	if o.ResolveEpisode("test.mp3", false, EpisodeFilter{}) != nil {
		t.Error("mp3 ist keine Folge")
	}
	if e := o.ResolveEpisode("dvd.disc", false, EpisodeFilter{}); e == nil || !e.IsStub {
		t.Error("Platzhalter nicht erkannt")
	}
	// Ausdruck nach Datum ohne Formatangabe gilt auch dann als Treffer, wenn kein Datum herauskommt.
	x := episodeExpr{re: mustRegex(`(([0-9]{4})-([0-9]{2})-([0-9]{2}) [0-9]{2}:[0-9]{2}:[0-9]{2})`, true), byDate: true}
	if !x.parse("ABC_2019_10_21 11:00:00").Success {
		t.Error("Datum mit Uhrzeit nicht erkannt")
	}
}

func TestEndingEpisodeNumber(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"Season 1/4x01 – 20 Hours in America (1).mkv", nil},
		{"Season 1/01x02 blah.avi", nil},
		{"Season 1/S01x02 blah.avi", nil},
		{"Season 1/S01E02 blah.avi", nil},
		{"Season 1/S01xE02 blah.avi", nil},
		{"Season 1/seriesname 01x02 blah.avi", nil},
		{"Season 1/seriesname S01x02 blah.avi", nil},
		{"Season 1/seriesname S01E02 blah.avi", nil},
		{"Season 1/seriesname S01xE02 blah.avi", nil},
		{"Season 2/02x03 - 04 Ep Name.mp4", nil},
		{"Season 2/My show name 02x03 - 04 Ep Name.mp4", nil},
		{"Season 2/Elementary - 02x03 - 02x04 - 02x15 - Ep Name.mp4", 15},
		{"Season 2/02x03 - 02x04 - 02x15 - Ep Name.mp4", 15},
		{"Season 2/02x03-04-15 - Ep Name.mp4", 15},
		{"Season 2/Elementary - 02x03-04-15 - Ep Name.mp4", 15},
		{"Season 02/02x03-E15 - Ep Name.mp4", 15},
		{"Season 02/Elementary - 02x03-E15 - Ep Name.mp4", 15},
		{"Season 02/02x03 - x04 - x15 - Ep Name.mp4", 15},
		{"Season 02/Elementary - 02x03 - x04 - x15 - Ep Name.mp4", 15},
		{"Season 02/02x03x04x15 - Ep Name.mp4", 15},
		{"Season 02/Elementary - 02x03x04x15 - Ep Name.mp4", 15},
		{"Season 1/Elementary - S01E23-E24-E26 - The Woman.mp4", 26},
		{"Season 1/S01E23-E24-E26 - The Woman.mp4", 26},
		{"Season 2009/2009x02 blah.avi", nil},
		{"Season 2009/S2009x02 blah.avi", nil},
		{"Season 2009/S2009E02 blah.avi", nil},
		{"Season 2009/S2009xE02 blah.avi", nil},
		{"Season 2009/seriesname 2009x02 blah.avi", nil},
		{"Season 2009/seriesname S2009x02 blah.avi", nil},
		{"Season 2009/seriesname S2009E02 blah.avi", nil},
		{"Season 2009/seriesname S2009xE02 blah.avi", nil},
		{"Season 2009/Elementary - 2009x03 - 2009x04 - 2009x15 - Ep Name.mp4", 15},
		{"Season 2009/2009x03 - 2009x04 - 2009x15 - Ep Name.mp4", 15},
		{"Season 2009/2009x03-04-15 - Ep Name.mp4", 15},
		{"Season 2009/Elementary - 2009x03-04-15 - Ep Name.mp4", 15},
		{"Season 2009/2009x03-E15 - Ep Name.mp4", 15},
		{"Season 2009/Elementary - 2009x03-E15 - Ep Name.mp4", 15},
		{"Season 2009/2009x03 - x04 - x15 - Ep Name.mp4", 15},
		{"Season 2009/Elementary - 2009x03 - x04 - x15 - Ep Name.mp4", 15},
		{"Season 2009/2009x03x04x15 - Ep Name.mp4", 15},
		{"Season 2009/Elementary - 2009x03x04x15 - Ep Name.mp4", 15},
		{"Season 2009/Elementary - S2009E23-E24-E26 - The Woman.mp4", 26},
		{"Season 2009/S2009E23-E24-E26 - The Woman.mp4", 26},
		{"Season 1/02 - blah.avi", nil},
		{"Season 2/02 - blah 14 blah.avi", nil},
		{"Season 1/02 - blah-02 a.avi", nil},
		{"Season 2/02.avi", nil},
		{"Season 1/02-03 - blah.avi", 3},
		{"Season 2/02-04 - blah 14 blah.avi", 4},
		{"Season 1/02-05 - blah-02 a.avi", 5},
		{"Season 2/02-04.avi", 4},
		{"Season 2 /[HorribleSubs] Hunter X Hunter - 136[720p].mkv", nil},
		{"Season 1/series-s09e14-1080p.mkv", nil},
		{"Season 1/series-s09e14-720p.mkv", nil},
		{"Season 1/series-s09e14-720i.mkv", nil},
		{"Season 1/MOONLIGHTING_s01e01-e04.mkv", 4},
		{"Season 1/MOONLIGHTING_s01e01-e04", 4},
		{"Season 1/S01E01 The 6-10 to Lubbock [WEBRip-1080p][AV1 Opus].mkv", nil},
		{"Season 5/S05E23 11-59 [HDTV-1080p][x265 AC3].mkv", nil},
		{"Season 5/S05E23 11-59 [HDTV-1080p][HEVC AC3].mkv", nil},
		{"Season 1/S01E01 1-23-45 [Bluray-1080p][AV1 Opus].mkv", nil},
		{"Season 03/Star Trek Enterprise (2001) - S03E21 - E2 (1080p BluRay x265).mkv", nil},
		{"Season 02/Series Name (2001) - S02E10 - E5 [WEBRip-1080p].mkv", nil},
	} {
		eqInt(t, "letzte Folge", str(r[0]), Default().ParseEpisode(str(r[0]), false, EpisodeFilter{}).EpisodeEnd, r[1])
	}
}

func TestSeasonNumberOfEpisode(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"The Daily Show/The Daily Show 25x22 - [WEBDL-720p][AAC 2.0][x264] Noah Baumbach-TBS.mkv", 25},
		{"/Show/Season 02/S02E03 blah.avi", 2},
		{"Season 1/seriesname S01x02 blah.avi", 1},
		{"Season 1/S01x02 blah.avi", 1},
		{"Season 1/seriesname S01xE02 blah.avi", 1},
		{"Season 1/01x02 blah.avi", 1},
		{"Season 1/S01E02 blah.avi", 1},
		{"Season 1/S01xE02 blah.avi", 1},
		{"Season 1/seriesname 01x02 blah.avi", 1},
		{"Season 1/seriesname S01E02 blah.avi", 1},
		{"Season 2/Elementary - 02x03 - 02x04 - 02x15 - Ep Name.mp4", 2},
		{"Season 2/02x03 - 02x04 - 02x15 - Ep Name.mp4", 2},
		{"Season 2/02x03-04-15 - Ep Name.mp4", 2},
		{"Season 2/Elementary - 02x03-04-15 - Ep Name.mp4", 2},
		{"Season 02/02x03-E15 - Ep Name.mp4", 2},
		{"Season 02/Elementary - 02x03-E15 - Ep Name.mp4", 2},
		{"Season 02/02x03 - x04 - x15 - Ep Name.mp4", 2},
		{"Season 02/Elementary - 02x03 - x04 - x15 - Ep Name.mp4", 2},
		{"Season 02/02x03x04x15 - Ep Name.mp4", 2},
		{"Season 02/Elementary - 02x03x04x15 - Ep Name.mp4", 2},
		{"Season 1/Elementary - S01E23-E24-E26 - The Woman.mp4", 1},
		{"Season 1/S01E23-E24-E26 - The Woman.mp4", 1},
		{"Season 25/The Simpsons.S25E09.Steal this episode.mp4", 25},
		{"The Simpsons/The Simpsons.S25E09.Steal this episode.mp4", 25},
		{"2016/Season s2016e1.mp4", 2016},
		{"2016/Season 2016x1.mp4", 2016},
		{"Season 2009/2009x02 blah.avi", 2009},
		{"Season 2009/S2009x02 blah.avi", 2009},
		{"Season 2009/S2009E02 blah.avi", 2009},
		{"Season 2009/S2009xE02 blah.avi", 2009},
		{"Season 2009/seriesname 2009x02 blah.avi", 2009},
		{"Season 2009/seriesname S2009x02 blah.avi", 2009},
		{"Season 2009/seriesname S2009E02 blah.avi", 2009},
		{"Season 2009/Elementary - 2009x03 - 2009x04 - 2009x15 - Ep Name.mp4", 2009},
		{"Season 2009/2009x03 - 2009x04 - 2009x15 - Ep Name.mp4", 2009},
		{"Season 2009/2009x03-04-15 - Ep Name.mp4", 2009},
		{"Season 2009/Elementary - 2009x03 - x04 - x15 - Ep Name.mp4", 2009},
		{"Season 2009/2009x03x04x15 - Ep Name.mp4", 2009},
		{"Season 2009/Elementary - 2009x03x04x15 - Ep Name.mp4", 2009},
		{"Season 2009/Elementary - S2009E23-E24-E26 - The Woman.mp4", 2009},
		{"Season 2009/S2009E23-E24-E26 - The Woman.mp4", 2009},
		{"Series/1-12 - The Woman.mp4", 1},
		{"Running Man/Running Man S2017E368.mkv", 2017},
		{"Case Closed (1996-2007)/Case Closed - 317.mkv", nil},
	} {
		eqInt(t, "Staffel", str(r[0]), resolved(str(r[0]), EpisodeFilter{}).Season, r[1])
	}
}

func TestParseSeason(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{ // Pfad, Ordner der Serie, Nummer, ist Staffelordner
		{"/Drive/Season 1", "/Drive", 1, true},
		{"/Drive/SEASON 1", "/Drive", 1, true},
		{"/Drive/Staffel 1", "/Drive", 1, true},
		{"/Drive/STAFFEL 1", "/Drive", 1, true},
		{"/Drive/Stagione 1", "/Drive", 1, true},
		{"/Drive/STAGIONE 1", "/Drive", 1, true},
		{"/Drive/sæson 1", "/Drive", 1, true},
		{"/Drive/SÆSON 1", "/Drive", 1, true},
		{"/Drive/Temporada 1", "/Drive", 1, true},
		{"/Drive/TEMPORADA 1", "/Drive", 1, true},
		{"/Drive/series 1", "/Drive", 1, true},
		{"/Drive/SERIES 1", "/Drive", 1, true},
		{"/Drive/Kausi 1", "/Drive", 1, true},
		{"/Drive/KAUSI 1", "/Drive", 1, true},
		{"/Drive/Säsong 1", "/Drive", 1, true},
		{"/Drive/SÄSONG 1", "/Drive", 1, true},
		{"/Drive/Seizoen 1", "/Drive", 1, true},
		{"/Drive/SEIZOEN 1", "/Drive", 1, true},
		{"/Drive/Seasong 1", "/Drive", 1, true},
		{"/Drive/SEASONG 1", "/Drive", 1, true},
		{"/Drive/Sezon 1", "/Drive", 1, true},
		{"/Drive/SEZON 1", "/Drive", 1, true},
		{"/Drive/sezona 1", "/Drive", 1, true},
		{"/Drive/SEZONA 1", "/Drive", 1, true},
		{"/Drive/sezóna 1", "/Drive", 1, true},
		{"/Drive/SEZÓNA 1", "/Drive", 1, true},
		{"/Drive/Sezonul 1", "/Drive", 1, true},
		{"/Drive/SEZONUL 1", "/Drive", 1, true},
		{"/Drive/시즌 1", "/Drive", 1, true},
		{"/Drive/シーズン 1", "/Drive", 1, true},
		{"/Drive/сезон 1", "/Drive", 1, true},
		{"/Drive/Сезон 1", "/Drive", 1, true},
		{"/Drive/СЕЗОН 1", "/Drive", 1, true},
		{"/Drive/Season 10", "/Drive", 10, true},
		{"/Drive/Season 100", "/Drive", 100, true},
		{"/Drive/s1", "/Drive", 1, true},
		{"/Drive/S1", "/Drive", 1, true},
		{"/Drive/Season 2", "/Drive", 2, true},
		{"/Drive/Season 02", "/Drive", 2, true},
		{"/Drive/Seinfeld/S02", "/Seinfeld", 2, true},
		{"/Drive/Seinfeld/2", "/Seinfeld", 2, true},
		{"/Drive/Seinfeld Season 2", "/Drive", nil, false},
		{"/Drive/Season 2009", "/Drive", 2009, true},
		{"/Drive/Season1", "/Drive", 1, true},
		{"The Wonder Years/The.Wonder.Years.S04.PDTV.x264-JCH", "/The Wonder Years", 4, true},
		{"/Drive/Season 7 (2016)", "/Drive", 7, true},
		{"/Drive/Staffel 7 (2016)", "/Drive", 7, true},
		{"/Drive/Stagione 7 (2016)", "/Drive", 7, true},
		{"/Drive/Stargate SG-1/Season 1", "/Drive/Stargate SG-1", 1, true},
		{"/Drive/Stargate SG-1/Stargate SG-1 Season 1", "/Drive/Stargate SG-1", 1, true},
		{"/Drive/Season (8)", "/Drive", nil, false},
		{"/Drive/3.Staffel", "/Drive", 3, true},
		{"/Drive/s06e05", "/Drive", nil, false},
		{"/Drive/The.Legend.of.Condor.Heroes.2017.V2.web-dl.1080p.h264.aac-hdctv", "/Drive", nil, false},
		{"/Drive/extras", "/Drive", 0, true},
		{"/Drive/EXTRAS", "/Drive", 0, true},
		{"/Drive/specials", "/Drive", 0, true},
		{"/Drive/SPECIALS", "/Drive", 0, true},
		{"/Drive/Episode 1 Season 2", "/Drive", nil, false},
		{"/Drive/Episode 1 SEASON 2", "/Drive", nil, false},
		{"/media/YouTube/Devyn Johnston/2024-01-24 4070 Ti SUPER in under 7 minutes", "/media/YouTube/Devyn Johnston", nil, false},
		{"/media/YouTube/Devyn Johnston/2025-01-28 5090 vs 2 SFF Cases", "/media/YouTube/Devyn Johnston", nil, false},
		{"/Drive/202401244070", "/Drive", nil, false},
		{"/Drive/Drive.S01.2160p.WEB-DL.DDP5.1.H.265-XXXX", "/Drive", 1, true},
		{"The Wonder Years/The.Wonder.Years.S04.1080p.PDTV.x264-JCH", "/The Wonder Years", 4, true},
		{"The Wonder Years/[The.Wonder.Years.S04.1080p.PDTV.x264-JCH]", "/The Wonder Years", 4, true},
		{"The Wonder Years/The.Wonder.Years [S04][1080p.PDTV.x264-JCH]", "/The Wonder Years", 4, true},
		{"The Wonder Years/The Wonder Years Season 01 1080p", "/The Wonder Years", 1, true},
	} {
		n := ParseSeason(str(r[0]), str(r[1]), true, true)
		eqInt(t, "Staffel", str(r[0]), n, r[2])
		if (n != nil) != r[3].(bool) {
			t.Errorf("%q: Staffelordner %v", r[0], n != nil)
		}
	}
}

func TestParseSeasonMixedLibrary(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"/Drive/300 Collection/300 (2006)", "/Drive/300 Collection", nil, false},
		{"/Drive/300 Collection/300 Rise of an Empire", "/Drive/300 Collection", nil, false},
		{"/Drive/300 Collection/1", "/Drive/300 Collection", nil, false},
		{"/Drive/300 Collection/300 Disc 1", "/Drive/300 Collection", nil, false},
		{"/Drive/28 Years Later Collection/28 Days Later", "/Drive/28 Years Later Collection", nil, false},
		{"/Drive/28 Years Later Collection/28 Weeks Later (2007)", "/Drive/28 Years Later Collection", nil, false},
		{"/Drive/28 Years Later Collection/28 Years Later 2025", "/Drive/28 Years Later Collection", nil, false},
		{"/Drive/300 Collection/Season 1", "/Drive/300 Collection", 1, true},
		{"/Drive/28 Years Later Collection/Season 01", "/Drive/28 Years Later Collection", 1, true},
		{"/Drive/300 Collection/S01", "/Drive/300 Collection", 1, true},
		{"/Drive/300 Collection/S1", "/Drive/300 Collection", 1, true},
	} {
		n := ParseSeason(str(r[0]), str(r[1]), false, false)
		eqInt(t, "Staffel", str(r[0]), n, r[2])
		if (n != nil) != r[3].(bool) {
			t.Errorf("%q: Staffelordner %v", r[0], n != nil)
		}
	}
}

func TestParseSeries(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"The.Show.S01", "The.Show"},
		{"/The.Show.S01", "The.Show"},
		{"/some/place/The.Show.S01", "The.Show"},
		{"/something/The.Show.S01", "The.Show"},
		{"The Show Season 10", "The Show"},
		{"The Show S01E01", "The Show"},
		{"The Show S01E01 Episode", "The Show"},
		{"/something/The Show/Season 1", "The Show"},
		{"/something/The Show/S01", "The Show"},
	} {
		name, ok := Default().ParseSeries(str(r[0]))
		if eqStr(t, "Serie", str(r[0]), name, str(r[1])); !ok {
			t.Errorf("%q nicht erkannt", r[0])
		}
	}
	for _, r := range [][]any{
		{"/media/Jujutsu Kaisen (BD_1280x720)"},
		{"/media/Show.1920x1080.BluRay"},
	} {
		if name, ok := Default().ParseSeries(str(r[0])); ok {
			t.Errorf("%q als Serie %q gelesen", r[0], name)
		}
	}
}

func TestResolveSeries(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"The.Show.S01", "The Show"},
		{"The.Show.S01.COMPLETE", "The Show"},
		{"S.H.O.W.S01", "S.H.O.W"},
		{"The.Show.P.I.S01", "The Show P.I"},
		{"The_Show_Season_1", "The Show"},
		{"/something/The_Show/Season 10", "The Show"},
		{"The Show", "The Show"},
		{"/some/path/The Show", "The Show"},
		{"/some/path/The Show s02e10 720p hdtv", "The Show"},
		{"/some/path/The Show s02e10 the episode 720p hdtv", "The Show"},
		{"/some/path/1923 (2022)", "1923"},
		{"/some/path/Marvel's Agents of S.H.I.E.L.D.", "Marvel's Agents of S.H.I.E.L.D."},
		{"Marvel's.Agents.of.S.H.I.E.L.D.", "Marvel's Agents of S.H.I.E.L.D."},
		{"The.Show.S.H.O.W", "The Show S.H.O.W"},
		{"/some/path/Dawson's Creek", "Dawson's Creek"},
		{"/media/Bunker.S03.1080p.PULSAR.WEB-DL.DDP5.1.Atmos.H.264-showWEB", "Bunker"},
		{"/media/Outer.Colony.S01.1080p.NOVA.WEB-DL.DDP5.1.H.264.HUN.ENG-QUASAR", "Outer Colony"},
	} {
		eqStr(t, "Serie", str(r[0]), Default().ResolveSeries(str(r[0])).Name, str(r[1]))
	}
}

func TestSimpleEpisode(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{ // Pfad, Serie, Staffel, Folge, letzte Folge
		{"/server/anything_s01e02.mp4", "anything", 1, 2},
		{"/server/anything_s1e2.mp4", "anything", 1, 2},
		{"/server/anything_s01.e02.mp4", "anything", 1, 2},
		{"/server/anything_102.mp4", "anything", 1, 2},
		{"/server/anything_1x02.mp4", "anything", 1, 2},
		{"/server/The Walking Dead 4x01.mp4", "The Walking Dead", 4, 1},
		{"/server/the_simpsons-s02e01_18536.mp4", "the_simpsons", 2, 1},
		{"/server/Temp/S01E02 foo.mp4", "", 1, 2},
		{"Series/4x12 - The Woman.mp4", "", 4, 12},
		{"Series/LA X, Pt. 1_s06e32.mp4", "LA X, Pt. 1", 6, 32},
		{"[Baz-Bar]Foo - [1080p][Multiple Subtitle]/[Baz-Bar] Foo - 05 [1080p][Multiple Subtitle].mkv", "Foo", nil, 5},
		{"/Foo/The.Series.Name.S01E04.WEBRip.x264-Baz[Bar]/the.series.name.s01e04.webrip.x264-Baz[Bar].mkv", "The.Series.Name", 1, 4},
		{"Love.Death.and.Robots.S01.1080p.NF.WEB-DL.DDP5.1.x264-NTG/Love.Death.and.Robots.S01E01.Sonnies.Edge.1080p.NF.WEB-DL.DDP5.1.x264-NTG.mkv", "Love.Death.and.Robots", 1, 1},
		{"[YuiSubs] Tensura Nikki - Tensei Shitara Slime Datta Ken/[YuiSubs] Tensura Nikki - Tensei Shitara Slime Datta Ken - 12 (NVENC H.265 1080p).mkv", "Tensura Nikki - Tensei Shitara Slime Datta Ken", nil, 12},
		{"[Baz-Bar]Foo - 01 - 12[1080p][Multiple Subtitle]/[Baz-Bar] Foo - 05 [1080p][Multiple Subtitle].mkv", "Foo", nil, 5},
		{"Series/4-12 - The Woman.mp4", "", 4, 12, 12},
	} {
		path := str(r[0])
		e := Default().ResolveEpisode(path, false, EpisodeFilter{})
		if e == nil {
			t.Errorf("%q nicht erkannt", path)
			continue
		}
		var end any
		if len(r) > 4 {
			end = r[4]
		}
		eqInt(t, "Staffel", path, e.Season, r[2])
		eqInt(t, "Folge", path, e.Episode, r[3])
		eqInt(t, "letzte Folge", path, e.EpisodeEnd, end)
		eqStr(t, "Serie", path, strings.ToLower(e.Series), strings.ToLower(str(r[1])))
		eqStr(t, "Endung", path, e.Container, Ext(path)[1:])
		if e.Path != path || e.Format3D != "" || e.IsStub || e.StubType != "" || e.IsByDate {
			t.Errorf("%q: %+v", path, e)
		}
	}
}

func TestParseSeriesStatus(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"Ended", "Ended"},
		{"Cancelled", "Ended"},
		{"Continuing", "Continuing"},
		{"Returning", "Continuing"},
		{"Returning Series", "Continuing"},
		{"Unreleased", "Unreleased"},
	} {
		if s, ok := ParseSeriesStatus(str(r[0])); !ok || string(s) != r[1] {
			t.Errorf("%v: %v %v", r, s, ok)
		}
	}
	for _, r := range [][]any{
		{"XXX"},
	} {
		if s, ok := ParseSeriesStatus(str(r[0])); ok {
			t.Errorf("%v: %v", r, s)
		}
	}
}
