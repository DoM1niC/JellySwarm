package naming

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func TestCleanDateTime(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"The Wolf of Wall Street (2013).mkv", "The Wolf of Wall Street", 2013},
		{"The Wolf of Wall Street 2 (2013).mkv", "The Wolf of Wall Street 2", 2013},
		{"The Wolf of Wall Street - 2 (2013).mkv", "The Wolf of Wall Street - 2", 2013},
		{"The Wolf of Wall Street 2001 (2013).mkv", "The Wolf of Wall Street 2001", 2013},
		{"300 (2006).mkv", "300", 2006},
		{"d:/movies/300 (2006).mkv", "300", 2006},
		{"300 2 (2006).mkv", "300 2", 2006},
		{"300 - 2 (2006).mkv", "300 - 2", 2006},
		{"300 2001 (2006).mkv", "300 2001", 2006},
		{"curse.of.chucky.2013.stv.unrated.multi.1080p.bluray.x264-rough", "curse.of.chucky", 2013},
		{"curse.of.chucky.2013.stv.unrated.multi.2160p.bluray.x264-rough", "curse.of.chucky", 2013},
		{"/server/Movies/300 (2007)/300 (2006).bluray.disc", "300", 2006},
		{"Arrival.2016.2160p.Blu-Ray.HEVC.mkv", "Arrival", 2016},
		{"The Wolf of Wall Street (2013)", "The Wolf of Wall Street", 2013},
		{"The Wolf of Wall Street 2 (2013)", "The Wolf of Wall Street 2", 2013},
		{"The Wolf of Wall Street - 2 (2013)", "The Wolf of Wall Street - 2", 2013},
		{"The Wolf of Wall Street 2001 (2013)", "The Wolf of Wall Street 2001", 2013},
		{"300 (2006)", "300", 2006},
		{"d:/movies/300 (2006)", "300", 2006},
		{"300 2 (2006)", "300 2", 2006},
		{"300 - 2 (2006)", "300 - 2", 2006},
		{"300 2001 (2006)", "300 2001", 2006},
		{"/server/Movies/300 (2007)/300 (2006)", "300", 2006},
		{"/server/Movies/300 (2007)/300 (2006).mkv", "300", 2006},
		{"American.Psycho.mkv", "American.Psycho.mkv", nil},
		{"American Psycho.mkv", "American Psycho.mkv", nil},
		{"[rec].mkv", "[rec].mkv", nil},
		{"St. Vincent (2014)", "St. Vincent", 2014},
		{"Super movie(2009).mp4", "Super movie", 2009},
		{"Drug War 2013.mp4", "Drug War", 2013},
		{"My Movie (1997) - GreatestReleaseGroup 2019.mp4", "My Movie", 1997},
		{"First Man 2018 1080p.mkv", "First Man", 2018},
		{"First Man (2018) 1080p.mkv", "First Man", 2018},
		{"Maximum Ride - 2016 - WEBDL-1080p - x264 AC3.mkv", "Maximum Ride", 2016},
		{"3.Days.to.Kill.2014.720p.BluRay.x264.YIFY.mkv", "3.Days.to.Kill", 2014},
		{"3 days to kill (2005).mkv", "3 days to kill", 2005},
		{"Rain Man 1988 REMASTERED 1080p BluRay x264 AAC - Ozlem.mp4", "Rain Man", 1988},
		{"My Movie 2013.12.09", "My Movie 2013.12.09", nil},
		{"My Movie 2013-12-09", "My Movie 2013-12-09", nil},
		{"My Movie 20131209", "My Movie 20131209", nil},
		{"My Movie 2013-12-09 2013", "My Movie 2013-12-09", 2013},
		{"", "", nil},
	} {
		name, year := Default().CleanDateTime(Base(str(r[0])))
		eqStr(t, "Name", str(r[0]), strings.ToLower(name), strings.ToLower(str(r[1])))
		eqInt(t, "Jahr", str(r[0]), year, r[2])
	}
}

func TestCleanString(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"Super movie 480p.mp4", "Super movie"},
		{"Super movie Multi.mp4", "Super movie"},
		{"Super movie 480p 2001.mp4", "Super movie"},
		{"Super movie [480p].mp4", "Super movie"},
		{"480 Super movie [tmdbid=12345].mp4", "480 Super movie"},
		{"Crouching.Tiger.Hidden.Dragon.4k.mkv", "Crouching.Tiger.Hidden.Dragon"},
		{"Crouching.Tiger.Hidden.Dragon.UltraHD.mkv", "Crouching.Tiger.Hidden.Dragon"},
		{"Crouching.Tiger.Hidden.Dragon.UHD.mkv", "Crouching.Tiger.Hidden.Dragon"},
		{"Crouching.Tiger.Hidden.Dragon.HDR.mkv", "Crouching.Tiger.Hidden.Dragon"},
		{"Crouching.Tiger.Hidden.Dragon.HDC.mkv", "Crouching.Tiger.Hidden.Dragon"},
		{"Crouching.Tiger.Hidden.Dragon-HDC.mkv", "Crouching.Tiger.Hidden.Dragon"},
		{"Crouching.Tiger.Hidden.Dragon.BDrip.mkv", "Crouching.Tiger.Hidden.Dragon"},
		{"Crouching.Tiger.Hidden.Dragon.BDrip-HDC.mkv", "Crouching.Tiger.Hidden.Dragon"},
		{"Crouching.Tiger.Hidden.Dragon.4K.UltraHD.HDR.BDrip-HDC.mkv", "Crouching.Tiger.Hidden.Dragon"},
		{"Last.Call.for.Nowhere.WEB-DL.1080p", "Last.Call.for.Nowhere"},
		{"[HorribleSubs] Made in Abyss - 13 [720p].mkv", "Made in Abyss"},
		{"[Tsundere] Kore wa Zombie Desu ka of the Dead [BDRip h264 1920x1080 FLAC]", "Kore wa Zombie Desu ka of the Dead"},
		{"[Erai-raws] Jujutsu Kaisen - 03 [720p][Multiple Subtitle].mkv", "Jujutsu Kaisen"},
		{"[OCN] 애타는 로맨스 720p-NEXT", "애타는 로맨스"},
		{"[tvN] 혼술남녀.E01-E16.720p-NEXT", "혼술남녀"},
		{"[tvN] 연애말고 결혼 E01~E16 END HDTV.H264.720p-WITH", "연애말고 결혼"},
		{"2026年01月10日23時00分00秒-[新]TRIGUN　STARGAZE[字].mp4", "2026年01月10日23時00分00秒-[新]TRIGUN　STARGAZE"},
	} {
		name, ok := Default().CleanString(str(r[0]))
		if eqStr(t, "Name", str(r[0]), name, str(r[1])); !ok {
			t.Errorf("%q nicht bereinigt", r[0])
		}
	}
	for _, r := range [][]any{
		{nil},
		{""},
		{"Super movie(2009).mp4"},
		{"[rec].mkv"},
		{"American.Psycho.mkv"},
		{"American Psycho.mkv"},
		{"Run lola run (lola rennt) (2009).mp4"},
		{"2026年01月05日00時55分00秒-[新]違国日記【ＡＮｉＭｉＤＮｉＧＨＴ！！！】＃１.mp4"},
	} {
		if name, ok := Default().CleanString(str(r[0])); ok || name != "" {
			t.Errorf("%q zu %q bereinigt", r[0], name)
		}
	}
}

// extra liefert die Art als any, nil = kein Extra.
func extra(path, root string) any {
	if r := Default().Extra(path, root); r != nil {
		return string(r.Type)
	}
	return nil
}

func TestExtra(t *testing.T) {
	t.Parallel()
	check := func(path, root string, want any) {
		t.Helper()
		if got := extra(path, root); got != want {
			t.Errorf("%q: %v, erwartet %v", path, got, want)
		}
	}
	for _, r := range [][]any{
		{"trailer.mp4", "Trailer"}, {"300-trailer.mp4", "Trailer"}, {"300.trailer.mp4", "Trailer"},
		{"300_trailer.mp4", "Trailer"}, {"300 - trailer.mp4", "Trailer"}, {"theme.mp3", "ThemeSong"},
		{"trailer2.mp4", "Trailer"}, {"trailer.mp3", nil}, {"stuff trailerthings.mkv", nil}, {"theme.mkv", nil},
		{"300-scene.mp4", "Scene"}, {"300-scene2.mp4", "Scene"}, {"300-clip.mp4", "Clip"},
		{"300-deleted.mp4", "DeletedScene"}, {"300-deletedscene.mp4", "DeletedScene"},
		{"300-interview.mp4", "Interview"}, {"300-behindthescenes.mp4", "BehindTheScenes"},
		{"300-featurette.mp4", "Featurette"}, {"300-short.mp4", "Short"}, {"300-extra.mp4", "Unknown"},
		{"300-other.mp4", "Unknown"}, {"sample.mp4", "Sample"}, {"300-sample.mp4", "Sample"},
		{"300.sample.mp4", "Sample"}, {"300_sample.mp4", "Sample"}, {"300 - sample.mp4", "Sample"},
		{"sample1.mp4", "Sample"}, {"Sample2.mkv", "Sample"}, {"I Live In A Trailer.mp4", nil}, {"The DNA Sample.mp4", nil},
	} {
		check(str(r[0]), "", r[1])
	}
	for _, r := range [][]any{
		{"ThemeSong", "theme-music"},
	} {
		dir := str(r[1])
		check(dir+"/300.mp3", "", r[0])
		check("300/"+dir+"/something.mp3", "", r[0])
		check("/data/something/Movies/300/"+dir+"/whoknows.mp3", "", r[0])
	}
	for _, r := range [][]any{
		{"BehindTheScenes", "behind the scenes"},
		{"DeletedScene", "deleted scenes"},
		{"Interview", "interviews"},
		{"Scene", "scenes"},
		{"Sample", "samples"},
		{"Short", "shorts"},
		{"Trailer", "trailers"},
		{"Featurette", "featurettes"},
		{"Clip", "clips"},
		{"ThemeVideo", "backdrops"},
		{"Unknown", "extra"},
		{"Unknown", "extras"},
		{"Unknown", "other"},
	} {
		dir := str(r[1])
		check(dir+"/300.mp4", "", r[0])
		check("300/"+dir+"/something.mkv", "", r[0])
		check("/data/something/Movies/300/"+dir+"/whoknows.mp4", "", r[0])
	}
	for _, r := range [][]any{
		{"gibberish"},
		{"not a scene"},
		{"The Big Short"},
	} {
		dir := str(r[0])
		check(dir+"/300.mp4", "", nil)
		check("300/"+dir+"/something.mkv", "", nil)
		check("/data/something/Movies/300/"+dir+"/whoknows.mp4", "", nil)
		check("/data/something/Movies/"+dir+"/"+dir+".mp4", "", nil)
	}
	for _, r := range [][]any{ // Der Ordner der Bibliothek selbst zählt nicht.
		{"ThemeSong", "theme-music"},
	} {
		root := "/data/something/" + str(r[1])
		check(root+"/300.mp3", root, nil)
		check(root+"/300/"+str(r[1])+"/something.mp3", root, r[0])
	}
	for _, r := range [][]any{
		{"Trailer", "trailers"},
		{"ThemeVideo", "backdrops"},
		{"BehindTheScenes", "behind the scenes"},
		{"DeletedScene", "deleted scenes"},
		{"Interview", "interviews"},
		{"Scene", "scenes"},
		{"Sample", "samples"},
		{"Short", "shorts"},
		{"Featurette", "featurettes"},
		{"Unknown", "extras"},
		{"Unknown", "extra"},
		{"Unknown", "other"},
		{"Clip", "clips"},
	} {
		root := "/data/something/" + str(r[1])
		check(root+"/300.mp4", root, nil)
		check(root+"/300/"+str(r[1])+"/something.mkv", root, r[0])
	}
}

func TestFormat3D(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		"Super movie.3d.mp4": "", "Super movie.3d.hsbs.mp4": "hsbs", "Super movie.3d.sbs.mp4": "sbs",
		"Super movie.3d.htab.mp4": "htab", "Super movie.3d.tab.mp4": "tab", "Super movie 3d hsbs.mp4": "hsbs",
		"Super movie (2009) 3d hsbs": "hsbs", "Super movie (2009).3d.sbs": "sbs", "Super movie (2009) 3d htab": "htab",
		"Super movie (2009).hsbs": "hsbs", "Super movie (2009) 3d": "", "Super movie.hsbs.mp4": "hsbs",
		"Super movie.sbs.mp4": "sbs", "Super movie.htab.mp4": "htab", "Super movie.tab.mp4": "tab",
		"Super movie.sbs3d.mp4": "sbs3d", "Super movie.3d.mvc.mp4": "mvc", "Super movie [3d].mp4": "",
		"Super movie [hsbs].mp4": "hsbs", "Super movie [fsbs].mp4": "fsbs", "Super movie [ftab].mp4": "ftab",
		"Super movie [htab].mp4": "htab", "Super movie [sbs3d].mp4": "sbs3d",
	} {
		eqStr(t, "3D", path, Default().Format3D(path), want)
	}
	eqStr(t, "3D", "Ordner", Default().ResolveVideo("/movies/Oblivion (2013) 3d hsbs", true, true, "").Format3D, "hsbs")
	f := Default().ResolveVideo("C:/Users/media/Desktop/Video Test/Movies/Oblivion/Oblivion.3d.hsbs.mkv", false, true, "")
	eqStr(t, "3D", f.Path, f.Format3D, "hsbs")
	eqStr(t, "Name", f.Path, f.Name, "Oblivion")
}

func TestStub(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		"video.disc": "", "video.dvd.disc": "dvd", "video.hddvd.disc": "hddvd", "video.bluray.disc": "bluray",
		"video.brrip.disc": "bluray", "video.bd25.disc": "bluray", "video.bd50.disc": "bluray", "video.vhs.disc": "vhs",
		"video.hdtv.disc": "tv", "video.pdtv.disc": "tv", "video.dsr.disc": "tv",
	} {
		if eqStr(t, "Platzhalter", path, Default().StubType(path), want); !Default().IsStubFile(path) {
			t.Errorf("%q kein Platzhalter", path)
		}
	}
	if Default().IsStubFile("video.mkv") || Default().IsStubFile("") {
		t.Error("kein Platzhalter erwartet")
	}
	f := Default().ResolveVideo("C:/Users/media/Desktop/Video Test/Movies/Oblivion/Oblivion.dvd.disc", false, true, "")
	eqStr(t, "Name", f.Path, f.Name, "Oblivion")
}

func TestResolveVideo(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{ // Pfad, Endung, Name, Jahr, 3D, Platzhalter, Extra
		{"/server/Movies/7 Psychos.mkv/7 Psychos.mkv", "mkv", "7 Psychos", nil, "", "", nil},
		{"/server/Movies/3 days to kill (2005)/3 days to kill (2005).mkv", "mkv", "3 days to kill", 2005, "", "", nil},
		{"/server/Movies/American Psycho/American.Psycho.mkv", "mkv", "American.Psycho", nil, "", "", nil},
		{"/server/Movies/brave (2007)/brave (2006).3d.sbs.mkv", "mkv", "brave", 2006, "sbs", "", nil},
		{"/server/Movies/300 (2007)/300 (2006).3d1.sbas.mkv", "mkv", "300", 2006, "", "", nil},
		{"/server/Movies/300 (2007)/300 (2006).3d.sbs.mkv", "mkv", "300", 2006, "sbs", "", nil},
		{"/server/Movies/brave (2007)/brave (2006)-trailer.bluray.disc", "disc", "brave", 2006, "", "bluray", nil},
		{"/server/Movies/300 (2007)/300 (2006)-trailer.bluray.disc", "disc", "300", 2006, "", "bluray", nil},
		{"/server/Movies/Brave (2007)/Brave (2006).bluray.disc", "disc", "Brave", 2006, "", "bluray", nil},
		{"/server/Movies/300 (2007)/300 (2006).bluray.disc", "disc", "300", 2006, "", "bluray", nil},
		{"/server/Movies/300 (2007)/300 (2006)-trailer.mkv", "mkv", "300", 2006, "", "", "Trailer"},
		{"/server/Movies/Brave (2007)/Brave (2006)-trailer.mkv", "mkv", "Brave", 2006, "", "", "Trailer"},
		{"/server/Movies/300 (2007)/300 (2006).mkv", "mkv", "300", 2006, "", "", nil},
		{"/server/Movies/Bad Boys (1995)/Bad Boys (1995).mkv", "mkv", "Bad Boys", 1995, "", "", nil},
		{"/server/Movies/Brave (2007)/Brave (2006).mkv", "mkv", "Brave", 2006, "", "", nil},
		{"/server/Movies/Rain Man 1988 REMASTERED 1080p BluRay x264 AAC - JEFF/Rain Man 1988 REMASTERED 1080p BluRay x264 AAC - JEFF.mp4", "mp4", "Rain Man", 1988, "", "", nil},
	} {
		path := str(r[0])
		f := Default().ResolveVideo(path, false, true, "")
		if f == nil {
			t.Fatalf("%q nicht erkannt", path)
		}
		eqStr(t, "Pfad", path, f.Path, path)
		eqStr(t, "Endung", path, f.Container, str(r[1]))
		eqStr(t, "Name", path, f.Name, str(r[2]))
		eqInt(t, "Jahr", path, f.Year, r[3])
		eqStr(t, "3D", path, f.Format3D, str(r[4]))
		eqStr(t, "Platzhalter", path, f.StubType, str(r[5]))
		if f.IsStub != (r[5] != "") || f.IsDirectory || extra(path, "") != r[6] || (f.Extra != nil) != (r[6] != nil) {
			t.Errorf("%q: %+v", path, f)
		}
	}
	o := Default()
	if o.ResolveVideo("", false, true, "") != nil || o.ResolveVideo("", true, true, "") != nil {
		t.Error("leerer Pfad ist kein Video")
	}
	for _, path := range []string{"/Server/Iron Man", "Batman"} {
		if f := o.ResolveVideo(path, true, true, ""); f == nil || f.Container != "" {
			t.Errorf("%q: %+v", path, f)
		}
	}
}

func TestStacks(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		entries string // je Zeile ein Eintrag, Ordner mit / am Ende
		want    string // „Name: Anzahl“, durch ; getrennt
	}{
		"einfach": {`Bad Boys (2006) part1.mkv
Bad Boys (2006) part2.mkv
Bad Boys (2006) part3.mkv
Bad Boys (2006) part4.mkv
Bad Boys (2006)-trailer.mkv`, "Bad Boys (2006): 4"},
		"Jahre in Klammern":   {"Bad Boys (2006).mkv\nBad Boys (2007).mkv", ""},
		"Jahre":               {"Bad Boys 2006.mkv\nBad Boys 2007.mkv", ""},
		"Zahl und Jahr":       {"300 (2006).mkv\n300 (2007).mkv", ""},
		"Zahl und Jahr ohne ": {"300 2006.mkv\n300 2007.mkv", ""},
		"Fortsetzungen":       {"Star Trek 1 - The motion picture.mkv\nStar Trek 2- The wrath of khan.mkv", ""},
		"Jahr im Titel": {`Red Riding in the Year of Our Lord 1983 (2009).mkv
Red Riding in the Year of Our Lord 1980 (2009).mkv
Red Riding in the Year of Our Lord 1974 (2009).mkv`, ""},
		"Name mit Pfad": {"d:/movies/300 2006 part1.mkv\nd:/movies/300 2006 part2.mkv", "300 2006: 2"},
		"Teil mitten im Namen": {`Bad Boys (2006).part1.stv.unrated.multi.1080p.bluray.x264-rough.mkv
Bad Boys (2006).part2.stv.unrated.multi.1080p.bluray.x264-rough.mkv
Bad Boys (2006).part3.stv.unrated.multi.1080p.bluray.x264-rough.mkv
Bad Boys (2006).part4.stv.unrated.multi.1080p.bluray.x264-rough.mkv
Bad Boys (2006)-trailer.mkv`, ""},
		"nur Zahlen": {`Bad Boys (2006).mkv
Bad Boys (2006) 1.mkv
Bad Boys (2006) 2.mkv
Bad Boys (2006) 3.mkv
Bad Boys (2006)-trailer.mkv`, ""},
		"Zahl als Titel": {`300 (2006) part1.mkv
300 (2006) part2.mkv
300 (2006) part3.mkv
300 (2006) part4.mkv
300 (2006)-trailer.mkv`, "300 (2006): 4"},
		"Zahlen und Buchstaben gemischt": {`Bad Boys (2006) part1.mkv
Bad Boys (2006) part2.mkv
Bad Boys (2006) part3.mkv
Bad Boys (2006) parta.mkv
Bad Boys (2006)-trailer.mkv`, "Bad Boys (2006): 3"},
		"zwei Filme": {`Bad Boys (2006) part1.mkv
Bad Boys (2006) part2.mkv
Bad Boys (2006) part3.mkv
Bad Boys (2006) part4.mkv
Bad Boys (2006)-trailer.mkv
300 (2006) part1.mkv
300 (2006) part2.mkv
300 (2006) part3.mkv
300 (2006)-trailer.mkv`, "300 (2006): 3; Bad Boys (2006): 4"},
		"Ordner":           {"blah blah - cd 1/\nblah blah - cd 2/", "blah blah: 2"},
		"ohne Bezeichnung": {"300a.mkv\n300b.mkv\n300c.mkv\n300-trailer.mkv", ""},
		"Datei ohne Endung dazwischen": {`300 part1.mkv
300 part2.mkv
Avatar
Avengers part1.mkv
Avengers part2.mkv
Avengers part3.mkv`, "300: 2; Avengers: 3"},
		"Zahlen und Buchstaben": {`Bad Boys (2006) part1.mkv
Bad Boys (2006) part2.mkv
Bad Boys (2006) part3.mkv
Bad Boys (2006) part4.mkv
Bad Boys (2006)-trailer.mkv
300 (2006) parta.mkv
300 (2006) partb.mkv
300 (2006) partc.mkv
300 (2006) partd.mkv
300 (2006)-trailer.mkv
300a.mkv
300b.mkv
300c.mkv
300-trailer.mkv`, "300 (2006): 4; Bad Boys (2006): 4"},
		"Buchstaben nur bis d": {`300 (2006) parta.mkv
300 (2006) partb.mkv
300 (2006) partc.mkv
300 (2006) partd.mkv
300 (2006) parte.mkv
300 (2006) partf.mkv
300 (2006) partg.mkv
300 (2006)-trailer.mkv`, "300 (2006): 4"},
		"Dateien und Ordner": {`Bad Boys (2006) part1.mkv
Bad Boys (2006) part2.mkv
300 (2006) part2/
300 (2006) part3/
300 (2006) part1/`, "300 (2006): 3; Bad Boys (2006): 2"},
		"Zahlen ohne Bezeichnung": {`Harry Potter and the Deathly Hallows.mkv
Harry Potter and the Deathly Hallows 1.mkv
Harry Potter and the Deathly Hallows 2.mkv
Harry Potter and the Deathly Hallows 3.mkv
Harry Potter and the Deathly Hallows 4.mkv`, ""},
		"Zahlen vor dem Teil": {`Neverland (2011)[720p][PG][Voted 6.5][Family-Fantasy]part1.mkv
Neverland (2011)[720p][PG][Voted 6.5][Family-Fantasy]part2.mkv`, "Neverland (2011)[720p][PG][Voted 6.5][Family-Fantasy]: 2"},
		"mehrere Discs": {`M:/Movies (DVD)/Movies (Musical)/The Sound of Music/The Sound of Music (1965) (Disc 01)/
M:/Movies (DVD)/Movies (Musical)/The Sound of Music/The Sound of Music (1965) (Disc 02)/`, "The Sound of Music (1965): 2"},
	} {
		var entries []Entry
		for line := range strings.Lines(c.entries) {
			path, isDir := strings.CutSuffix(strings.TrimSpace(line), "/")
			entries = append(entries, Entry{path, isDir})
		}
		var got []string
		for _, s := range Default().Stacks(entries) {
			got = append(got, fmt.Sprintf("%s: %d", s.Name, len(s.Files)))
		}
		eqStr(t, "Teile", name, strings.Join(got, "; "), c.want)
	}
}

// Die Erwartung nennt je Video „Dateien+Fassungen“ und die Art des Extras; ? = im Original nicht geprüft.
// order sind Teile der Pfade des ersten Videos und seiner Fassungen.
func TestGroupVideos(t *testing.T) {
	t.Parallel()
	const xmen = "/movies/X-Men Apocalypse (2016)/X-Men Apocalypse (2016)"
	const s1 = "/TV/Show/Season 1/"
	for name, c := range map[string]struct {
		files string // „*“ am Anfang jeder Zeile steht für prefix
		tv    bool
		dirs  bool
		want  string
		order []string
	}{
		// VideoListResolverTests
		"Teile und Extras": {files: `Harry Potter and the Deathly Hallows-trailer.mkv
Harry Potter and the Deathly Hallows.trailer.mkv
Harry Potter and the Deathly Hallows part1.mkv
Harry Potter and the Deathly Hallows part2.mkv
Harry Potter and the Deathly Hallows part3.mkv
Harry Potter and the Deathly Hallows part4.mkv
Batman-deleted.mkv
Batman-sample.mkv
Batman-trailer.mkv
Batman part1.mkv
Batman part2.mkv
Batman part3.mkv
Avengers.mkv
Avengers-trailer.mkv
trailer.mkv
WillyWonka-trailer.mkv`, want: "3+0, 4+0, 1+0, Trailer, Trailer, DeletedScene, Sample, Trailer, Trailer, Trailer, Trailer"},
		"mit Metadaten":       {files: "300.mkv\n300.nfo", want: "1+0"},
		"mit Trailer":         {files: "300.mkv\n300 - trailer.mkv", want: "1+0, Trailer"},
		"Fassung ohne Ordner": {files: "X-Men Days of Future Past - 1080p.mkv\nX-Men Days of Future Past-trailer.mp4", want: "1+0, Trailer"},
		"zwei Trailer":        {files: "X-Men Days of Future Past - 1080p.mkv\nX-Men Days of Future Past-trailer.mp4\nX-Men Days of Future Past-trailer2.mp4", want: "1+0, Trailer, Trailer"},
		"gleicher Name":       {files: "Looper (2012)-trailer.mkv\nLooper 2012-trailer.mkv\nLooper.2012.bluray.720p.x264.mkv", want: "1+0, Trailer, Trailer"},
		"Trailer wie Ordner":  {files: "/movies/Looper (2012)/Looper (2012)-trailer.mkv\n/movies/Looper (2012)/Looper.bluray.720p.x264.mkv", want: "1+0, Trailer"},
		"einzelne Videos":     {files: "My video 1.mkv\nMy video 2.mkv\nMy video 3.mkv\nMy video 4.mkv\nMy video 5.mkv", want: "1+0, 1+0, 1+0, 1+0, 1+0"},
		"mehrere Discs":       {files: "M:/Movies (DVD)/Movies (Musical)/Sound of Music (1965)/Sound of Music Disc 1\nM:/Movies (DVD)/Movies (Musical)/Sound of Music (1965)/Sound of Music Disc 2", dirs: true, want: "2+0"},
		"Rautezeichen":        {files: "My movie #1.mp4\nMy movie #2.mp4", dirs: true, want: "1+0, 1+0"},
		"Teile mit Trailer":   {files: "No (2012) part1.mp4\nNo (2012) part2.mp4\nNo (2012) part1-trailer.mp4\nNo (2012)-trailer.mp4", want: "2+0, Trailer, Trailer"},
		"Extras nach Ordner":  {files: "/Movies/Top Gun (1984)/movie.mp4\n/Movies/Top Gun (1984)/Top Gun (1984)-trailer.mp4\n/Movies/Top Gun (1984)/Top Gun (1984)-trailer2.mp4\n/Movies/trailer.mp4", want: "1+0, Trailer, Trailer, Trailer"},
		"Disc und cd": {files: `/x/Counterfeit Racks 2 (2011)/Counterfeit Racks 2 (2011) Disc 1 cd1.avi
/x/Counterfeit Racks 2 (2011)/Counterfeit Racks 2 (2011) Disc 1 cd2.avi
/x/Counterfeit Racks 2 (2011)/Counterfeit Racks 2 Disc 2 cd1.avi
/x/Counterfeit Racks 2 (2011)/Counterfeit Racks 2 Disc 2 cd2.avi`, want: "2+0, 2+0"},
		"movie.mkv":             {files: "/nas-markrobbo78/Videos/INDEX HTPC/Movies/Watched/3 - ACTION/Argo (2012)/movie.mkv", want: "1+0"},
		"einzelner Film":        {files: "The Colony.mkv", want: "1+0"},
		"Fassungen ohne Ordner": {files: "Four Sisters and a Wedding - A.avi\nFour Sisters and a Wedding - B.avi", want: "1+0, 1+0"},
		"gleicher Stamm":        {files: "Four Rooms - A.avi\nFour Rooms - A.mp4", want: "1+0, 1+0"},
		"trailer.mkv":           {files: "/Server/Despicable Me/Despicable Me (2010).mkv\n/Server/Despicable Me/trailer.mkv", want: "1+0, Trailer"},
		"Ordner trailers":       {files: "/Server/Despicable Me/Despicable Me (2010).mkv\n/Server/Despicable Me/trailers/some title.mkv", want: "1+0, Trailer"},
		"Unterordner":           {files: "/Movies/Despicable Me/Despicable Me.mkv\n/Movies/Despicable Me/trailers/trailer.mkv", want: "1+0, Trailer"},

		// MultiVersionTests
		"Ausgabe 1": {files: `/movies/X-Men Days of Future Past/X-Men Days of Future Past - 1080p.mkv
/movies/X-Men Days of Future Past/X-Men Days of Future Past-trailer.mp4
/movies/X-Men Days of Future Past/X-Men Days of Future Past - [hsbs].mkv
/movies/X-Men Days of Future Past/X-Men Days of Future Past [hsbs].mkv`, want: "?, Trailer"},
		"Ausgabe 2": {files: `/movies/X-Men Days of Future Past/X-Men Days of Future Past - apple.mkv
/movies/X-Men Days of Future Past/X-Men Days of Future Past-trailer.mp4
/movies/X-Men Days of Future Past/X-Men Days of Future Past - banana.mkv
/movies/X-Men Days of Future Past/X-Men Days of Future Past [banana].mp4`, want: "1+2, Trailer"},
		"Ausgabe 3": {files: `/movies/The Phantom of the Opera (1925)/The Phantom of the Opera (1925) - 1925 version.mkv
/movies/The Phantom of the Opera (1925)/The Phantom of the Opera (1925) - 1929 version.mkv`, want: "1+1"},
		"Ordner mit einem Buchstaben": {files: numbered("/movies/M/Movie ", 1, 7), want: "1+0, 1+0, 1+0, 1+0, 1+0, 1+0, 1+0"},
		"acht Fassungen":              {files: "/movies/Movie/Movie.mkv\n" + numbered("/movies/Movie/Movie-", 2, 8), want: "1+7"},
		"neun Filme":                  {files: numbered("/movies/Mo/Movie ", 1, 9), want: "1+0, 1+0, 1+0, 1+0, 1+0, 1+0, 1+0, 1+0, 1+0"},
		"nur Zahlen":                  {files: numbered("/movies/Movie/Movie ", 1, 5), want: "1+0, 1+0, 1+0, 1+0, 1+0"},
		"verschiedene Jahre, einer ohne": {files: "/movies/Iron Man/Iron Man.mkv\n/movies/Iron Man/Iron Man (2008).mkv\n/movies/Iron Man/Iron Man (2009).mkv\n/movies/Iron Man/Iron Man (2010).mkv\n/movies/Iron Man/Iron Man (2011).mkv",
			want: "1+0, 1+0, 1+0, 1+0, 1+0"},
		"Bindestrich": {files: `/movies/Iron Man/Iron Man.mkv
/movies/Iron Man/Iron Man-720p.mkv
/movies/Iron Man/Iron Man-test.mkv
/movies/Iron Man/Iron Man-bluray.mkv
/movies/Iron Man/Iron Man-3d.mkv
/movies/Iron Man/Iron Man-3d-hsbs.mkv
/movies/Iron Man/Iron Man[test].mkv`, want: "1+6",
			order: []string{"Iron Man.mkv", "Man-720p.mkv", "Man-3d.mkv", "Man-3d-hsbs.mkv", "Man-bluray.mkv", "Man-test.mkv", "Man[test].mkv"}},
		"Bindestrich mit Leerzeichen": {files: `/movies/Iron Man/Iron Man.mkv
/movies/Iron Man/Iron Man - 720p.mkv
/movies/Iron Man/Iron Man - test.mkv
/movies/Iron Man/Iron Man - bluray.mkv
/movies/Iron Man/Iron Man - 3d.mkv
/movies/Iron Man/Iron Man - 3d-hsbs.mkv
/movies/Iron Man/Iron Man [test].mkv`, want: "1+6",
			order: []string{"Iron Man.mkv", "- 720p.mkv", "- 3d.mkv", "- 3d-hsbs.mkv", "- bluray.mkv", "- test.mkv", "Man [test].mkv"}},
		"verschiedene Jahre": {files: "/movies/Iron Man/Iron Man - B (2006).mkv\n/movies/Iron Man/Iron Man - C (2007).mkv", want: "1+0, 1+0"},
		"Unterstrich": {files: `/movies/Iron Man/Iron Man.mkv
/movies/Iron Man/Iron Man_720p.mkv
/movies/Iron Man/Iron Man_test.mkv
/movies/Iron Man/Iron Man_bluray.mkv
/movies/Iron Man/Iron Man_3d.mkv
/movies/Iron Man/Iron Man_3d-hsbs.mkv
/movies/Iron Man/Iron Man_3d.hsbs.mkv`, want: "1+6"},
		"nur Jahre": {files: "/movies/Iron Man/Iron Man (2007).mkv\n/movies/Iron Man/Iron Man (2008).mkv\n/movies/Iron Man/Iron Man (2009).mkv\n/movies/Iron Man/Iron Man (2010).mkv\n/movies/Iron Man/Iron Man (2011).mkv",
			want: "1+0, 1+0, 1+0, 1+0, 1+0"},
		"eckige Klammern": {files: `/movies/Blade Runner (1982)/Blade Runner (1982) [Final Cut] [1080p HEVC AAC].mkv
/movies/Blade Runner (1982)/Blade Runner (1982) [EE by ADM] [480p HEVC AAC,AAC,AAC].mkv`, want: "1+1"},
		"Auflösung in Klammern": {files: xmen + " [1080p] Blu-ray.x264.DTS.mkv\n" + xmen + " [2160p] Blu-ray.x265.AAC.mkv", want: "1+1"},
		"Auflösungen sortiert": {files: strings.Join([]string{
			xmen + " - Theatrical Release.mkv", xmen + " - Directors Cut.mkv", xmen + " - 1080p.mkv", xmen + " - 2160p.mkv",
			xmen + " - 720p.mkv", xmen + ".mkv",
		}, "\n"), want: "1+5", order: []string{xmen + ".mkv", "- 2160p.mkv", "- 1080p.mkv", "- 720p.mkv", "- Directors Cut.mkv", "- Theatrical Release.mkv"}},
		"Auflösungen mit Zusatz sortiert": {files: strings.Join([]string{
			xmen + " - Theatrical Release.mkv", xmen + " - Directors Cut.mkv", xmen + " - 1080p.mkv", xmen + " - 2160p.mkv",
			xmen + " - 1080p Directors Cut.mkv", xmen + " - 2160p Remux.mkv", xmen + " - 1080p Theatrical Release.mkv",
			xmen + " - 720p.mkv", xmen + " - 1080p Remux.mkv", xmen + " - 720p Directors Cut.mkv",
			xmen + " - 1080p High Bitrate.mkv", xmen + ".mkv",
		}, "\n"), want: "1+11", order: []string{xmen + ".mkv", "- 2160p.mkv", "- 2160p Remux.mkv", "- 1080p.mkv",
			"- 1080p Directors Cut.mkv", "- 1080p High Bitrate.mkv", "- 1080p Remux.mkv", "- 1080p Theatrical Release.mkv",
			"- 720p.mkv", "- 720p Directors Cut.mkv", "- Directors Cut.mkv", "- Theatrical Release.mkv"}},
		"Ordner mit Kennung": {files: `/movies/John Wick - Kapitel 3 (2019) [imdbid=tt6146586]/John Wick - Kapitel 3 (2019) [imdbid=tt6146586] - Version 1.mkv
/movies/John Wick - Kapitel 3 (2019) [imdbid=tt6146586]/John Wick - Kapitel 3 (2019) [imdbid=tt6146586] - Version 2.mkv`, want: "1+1"},
		"Klammer nicht geschlossen": {files: `/movies/John Wick - Chapter 3 (2019)/John Wick - Chapter 3 (2019) [Version 1].mkv
/movies/John Wick - Chapter 3 (2019)/John Wick - Chapter 3 (2019) [Version 2.mkv`, want: "1+0, 1+0"},
		"nichts":              {},
		"4K nach Unterstrich": {files: "/movies/Movie (2020)/Movie (2020)_4K.mkv\n/movies/Movie (2020)/Movie (2020)_1080p.mkv", want: "1+1"},
		"UHD nach Punkt":      {files: "/movies/Movie (2020)/Movie (2020).UHD.mkv\n/movies/Movie (2020)/Movie (2020).1080p.mkv", want: "1+1"},
		"Folge im eigenen Ordner": {tv: true, files: "/TV/Dexter/Dexter - S01E01/Dexter - S01E01 - 1080p.mkv\n/TV/Dexter/Dexter - S01E01/Dexter - S01E01 - 720p.mkv",
			want: "1+1", order: []string{"1080p", "720p"}},
		"Staffelordner": {tv: true, files: `/TV/Dexter/Season 1/Dexter - S01E01 - 1080p.mkv
/TV/Dexter/Season 1/Dexter - S01E01 - 720p.mkv
/TV/Dexter/Season 1/Dexter - S01E02.mkv
/TV/Dexter/Season 1/Dexter - S01E03 - 1080p.mkv
/TV/Dexter/Season 1/Dexter - S01E03 - 720p.mkv`, want: "1+1, 1+0, 1+1", order: []string{"S01E01 - 1080p", "720p"}},
		"verschiedene Folgen": {tv: true, files: "/TV/Dexter/Season 1/Dexter - S01E01.mkv\n/TV/Dexter/Season 1/Dexter - S01E02.mkv\n/TV/Dexter/Season 1/Dexter - S01E03.mkv\n/TV/Dexter/Season 1/Dexter - S01E04.mkv\n/TV/Dexter/Season 1/Dexter - S01E05.mkv",
			want: "1+0, 1+0, 1+0, 1+0, 1+0"},
		"benannte Fassungen": {tv: true, files: s1 + "Show - S01E01 - Aired.mkv\n" + s1 + "Show - S01E01 - Uncensored.mkv\n" + s1 + "Show - S01E02 - Aired.mkv\n" + s1 + "Show - S01E02 - Uncensored.mkv",
			want: "1+1, 1+1"},
		"vier Fassungen einer Folge": {tv: true, files: s1 + "Show - S01E01 - VersionA.mkv\n" + s1 + "Show - S01E01 - VersionB.mkv\n" + s1 + "Show - S01E01 - VersionC.mkv\n" + s1 + "Show - S01E01 - VersionD.mkv",
			want: "1+3"},
		"Auflösungen einer Folge": {tv: true, files: s1 + "Show - S01E01 - 720p.mkv\n" + s1 + "Show - S01E01 - 2160p.mkv\n" + s1 + "Show - S01E01 - 1080p.mkv",
			want: "1+2", order: []string{"2160p", "1080p", "720p"}},
		"verschiedene Staffeln": {tv: true, files: "/TV/Show/Show - S01E01.mkv\n/TV/Show/Show - S02E01.mkv", want: "1+0, 1+0"},
		"keine Serien":          {files: s1 + "Show - S01E01 - 1080p.mkv\n" + s1 + "Show - S01E01 - 720p.mkv", want: "1+0, 1+0"},
		"gleiche Nummer, anderer Titel": {tv: true, files: s1 + "Show - S01E01 - Pilot.mkv\n" + s1 + "Show - S01E01 - Completely Different Title.mkv",
			want: "1+1"},
		"mit Titel": {tv: true, files: "/TV/Show/Show - S01E01/Show - S01E01 - Episode Title - 1080p.mkv\n/TV/Show/Show - S01E01/Show - S01E01 - Episode Title - 720p.mkv",
			want: "1+1", order: []string{"1080p", "720p"}},
		"mehrere mit Titel": {tv: true, files: s1 + "Show - S01E01 - Pilot - 1080p.mkv\n" + s1 + "Show - S01E01 - Pilot - 720p.mkv\n" + s1 + "Show - S01E02 - Second Episode - 1080p.mkv\n" + s1 + "Show - S01E02 - Second Episode - 720p.mkv\n" + s1 + "Show - S01E03 - Third Episode.mkv",
			want: "1+1, 1+1, 1+0"},
		"Ordner in der Staffel": {tv: true, files: s1 + "Show - S01E01/Show - S01E01 - 1080p.mkv\n" + s1 + "Show - S01E01/Show - S01E01 - 720p.mkv",
			want: "1+1", order: []string{"1080p", "720p"}},
		"Titel und Fassung": {tv: true, files: s1 + "Show - S01E01 - Pilot - Aired.mkv\n" + s1 + "Show - S01E01 - Pilot - Uncensored.mkv\n" + s1 + "Show - S01E02 - The Getaway - Aired.mkv\n" + s1 + "Show - S01E02 - The Getaway - Uncensored.mkv",
			want: "1+1, 1+1"},
		"cd1 und cd2": {tv: true, files: s1 + "Show - S01E01 - 1080p cd1.mkv\n" + s1 + "Show - S01E01 - 1080p cd2.mkv\n" + s1 + "Show - S01E01 - 720p.mkv",
			want: "2+1", order: []string{"", "720p"}},
		"- part1": {tv: true, files: s1 + "Show - S01E01 - 1080p - part1.mkv\n" + s1 + "Show - S01E01 - 1080p - part2.mkv\n" + s1 + "Show - S01E01 - 720p.mkv",
			want: "2+1", order: []string{"", "720p"}},
		"pt1": {tv: true, files: s1 + "Show - S01E01 - 1080p.pt1.mkv\n" + s1 + "Show - S01E01 - 1080p.pt2.mkv\n" + s1 + "Show - S01E01 - 720p.mkv",
			want: "2+1", order: []string{"", "720p"}},
		"Teile und Titel": {tv: true, files: s1 + "Show - S01E01 - Pilot - 1080p part1.mkv\n" + s1 + "Show - S01E01 - Pilot - 1080p part2.mkv\n" + s1 + "Show - S01E01 - Pilot - 720p.mkv",
			want: "2+1", order: []string{"", "720p"}},
		"- part1 und Titel": {tv: true, files: s1 + "Show - S01E01 - Pilot - 1080p - part1.mkv\n" + s1 + "Show - S01E01 - Pilot - 1080p - part2.mkv\n" + s1 + "Show - S01E01 - Pilot - 720p.mkv",
			want: "2+1", order: []string{"", "720p"}},
		"Teile und weitere Folge": {tv: true, files: s1 + "Show - S01E01 - 1080p cd1.mkv\n" + s1 + "Show - S01E01 - 1080p cd2.mkv\n" + s1 + "Show - S01E01 - 720p.mkv\n" + s1 + "Show - S01E02 - Other.mkv",
			want: "2+1, 1+0"},
		"Teile gehen vor": {tv: true, files: s1 + "S01E01 - 720p.mkv\n" + s1 + "S01E01 - 1080p.mkv\n" + s1 + "S01E01 - Part 1.mkv\n" + s1 + "S01E01 - Part 2.mkv\n" + s1 + "S01E01 - Part 3.mkv",
			want: "3+2", order: []string{"Part", "1080p", "720p"}},
		"zweimal Teile": {tv: true, files: s1 + "Show - S01E01 - 1080p - part1.mkv\n" + s1 + "Show - S01E01 - 1080p - part2.mkv\n" + s1 + "Show - S01E01 - 720p - part1.mkv\n" + s1 + "Show - S01E01 - 720p - part2.mkv",
			want: "2+1", order: []string{"1080p", "720p"}},
		"Teile, Fassung und Trailer": {tv: true, files: s1 + "Show - S01E01 - 1080p part1.mkv\n" + s1 + "Show - S01E01 - 1080p part2.mkv\n" + s1 + "Show - S01E01 - 720p.mkv\n" + s1 + "Show - S01E01-trailer.mp4",
			want: "2+1, Trailer", order: []string{"", "720p"}},
		"Film part1":          {files: "/movies/Movie/Movie part1.mkv\n/movies/Movie/Movie part2.mkv", want: "2+0"},
		"Film - part1":        {files: "/movies/Movie/Movie - part1.mkv\n/movies/Movie/Movie - part2.mkv", want: "2+0"},
		"Film pt1":            {files: "/movies/Movie/Movie.pt1.mkv\n/movies/Movie/Movie.pt2.mkv", want: "2+0"},
		"Film -part1":         {files: "/movies/Movie/Movie-part1.mkv\n/movies/Movie/Movie-part2.mkv", want: "2+0"},
		"Film -part1, 720p":   {files: "/movies/Movie/Movie-1080p-part1.mkv\n/movies/Movie/Movie-1080p-part2.mkv\n/movies/Movie/Movie-720p.mkv", want: "2+1"},
		"Fassung aus Teilen":  {files: "/movies/Inception (2010)/Inception (2010).mkv\n/movies/Inception (2010)/Inception (2010) - 4k part1.mkv\n/movies/Inception (2010)/Inception (2010) - 4k part2.mkv", want: "1+1", order: []string{"(2010).mkv", "4k part"}},
		"Folge -cd1":          {tv: true, files: s1 + "Show - S01E01-1080p-cd1.mkv\n" + s1 + "Show - S01E01-1080p-cd2.mkv\n" + s1 + "Show - S01E01-720p.mkv", want: "2+1"},
		"Folge -part1, Titel": {tv: true, files: s1 + "Show - S01E01 - Pilot-1080p-part1.mkv\n" + s1 + "Show - S01E01 - Pilot-1080p-part2.mkv\n" + s1 + "Show - S01E01 - Pilot-720p.mkv", want: "2+1"},
		"Zahl im Serientitel": {tv: true, files: `/anime/IS Infinite Stratos 2/IS Infinite Stratos 2 - 01 - The Memory of a Summer (b6f40849).mkv
/anime/IS Infinite Stratos 2/IS Infinite Stratos 2 - 02 - Heart Pain Killer (d8c0896c).mkv
/anime/IS Infinite Stratos 2/IS Infinite Stratos 2 - 03 - Translucent Chord (4ecce3dd).mkv
/anime/IS Infinite Stratos 2/IS Infinite Stratos 2 - 04 - The Mysterious Lady (837a1909).mkv`, want: "1+0, 1+0, 1+0, 1+0"},
		"durchgehend nummeriert": {tv: true, files: `/anime/Bleach/Bleach - 001 - The Day I Became a Shinigami.mkv
/anime/Bleach/Bleach - 002 - The Shinigami's Work.mkv
/anime/Bleach/Bleach - 003 - The Older Brother's Wish.mkv`, want: "1+0, 1+0, 1+0"},
	} {
		var files []*VideoFile
		for line := range strings.Lines(c.files) {
			if f := Default().ResolveVideo(strings.TrimSpace(line), c.dirs, true, ""); f != nil {
				files = append(files, f)
			}
		}
		collectionType := "movies"
		if c.tv {
			collectionType = "tvshows"
		}
		videos := Default().GroupVideos(files, true, true, "", collectionType, nil)
		var got []string
		for _, v := range videos {
			if v.ExtraType != "" {
				got = append(got, string(v.ExtraType))
			} else {
				got = append(got, fmt.Sprintf("%d+%d", len(v.Files), len(v.Alternate)))
			}
		}
		if want, open := strings.CutPrefix(c.want, "?"); open {
			got[0], c.want = "", want
		}
		eqStr(t, "Gruppen", name, strings.Join(got, ", "), c.want)
		if len(videos) == 0 {
			continue
		}
		all := append([]*Video{videos[0]}, videos[0].Alternate...)
		for i, want := range c.order {
			if i >= len(all) || slices.ContainsFunc(all[i].Files, func(f *VideoFile) bool { return !strings.Contains(f.Path, want) }) {
				t.Errorf("%s, Fassung %d ist nicht %q", name, i, want)
			}
		}
		if name == "Unterstrich" {
			i := slices.IndexFunc(all, func(v *Video) bool { return strings.Contains(v.Files[0].Path, "3d-hsbs") })
			eqStr(t, "3D", name, all[i].Files[0].Format3D, "hsbs")
		}
	}
}

func numbered(prefix string, from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "%s%d.mkv\n", prefix, i)
	}
	return b.String()
}

func TestExtraFolderType(t *testing.T) {
	t.Parallel()
	if typ, ok := Default().ExtraFolderType("Behind The Scenes"); !ok || typ != dto.ExtraTypeBehindTheScenes {
		t.Errorf("%v %v", typ, ok)
	}
	if _, ok := Default().ExtraFolderType("Filme"); ok {
		t.Error("„Filme“ enthält keine Extras")
	}
}

// Gleichnamige Fassungen tauschen nicht die Rollen, wenn schon feststeht, welche die Hauptfassung ist.
func TestGroupVideosSecondary(t *testing.T) {
	t.Parallel()
	for typ, name := range map[string]string{"tvshows": "/tv/Show/S01E01", "movies": "/filme/Film (2000)/Film (2000)", "movies ohne Ordnername": "/filme/Film/Film - Fassung"} {
		for _, second := range []string{".mkv", ".mp4"} {
			var files []*VideoFile
			for _, e := range []string{".mkv", ".mp4"} {
				files = append(files, Default().ResolveVideo(name+e, false, true, ""))
			}
			l := Default().GroupVideos(files, true, true, "", strings.Fields(typ)[0], func(p string) bool { return p == name+second })
			if len(l) != 1 || len(l[0].Alternate) != 1 || l[0].Alternate[0].Files[0].Path != name+second {
				t.Errorf("%s: %s ist nicht mehr nachrangig", typ, second)
			}
		}
	}
}
