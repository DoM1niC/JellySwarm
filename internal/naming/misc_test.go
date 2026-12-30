package naming

import (
	"slices"
	"strings"
	"testing"
)

func TestMultiPartAlbum(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"", false},
		{"C:/", false},
		{"/home/", false},
		{"blah blah", false},
		{"D:/music/weezer/03 Pinkerton", false},
		{"D:/music/michael jackson/Bad (2012 Remaster)", false},
		{"cd1", true},
		{"disc18", true},
		{"disk10", true},
		{"vol7", true},
		{"volume1", true},
		{"cd 1", true},
		{"disc 1", true},
		{"disk 1", true},
		{"disk", false},
		{"disk ·", false},
		{"disk a", false},
		{"disk volume", false},
		{"disc disc", false},
		{"disk disc 6", false},
		{"cd  - 1", true},
		{"disc- 1", true},
		{"disk - 1", true},
		{"Disc 01 (Hugo Wolf · 24 Lieder)", true},
		{"Disc 04 (Encores and Folk Songs)", true},
		{"Disc04 (Encores and Folk Songs)", true},
		{"Disc 04(Encores and Folk Songs)", true},
		{"Disc04(Encores and Folk Songs)", true},
		{"D:/Video/MBTestLibrary/VideoTest/music/.38 special/anth/Disc 2", true},
		{"[1985] Opportunities (Let's make lots of money) (1985)", false},
		{"Blah 04(Encores and Folk Songs)", false},
	} {
		if got := Default().IsMultiPartAlbum(str(r[0])); got != r[1] {
			t.Errorf("%q: %v", r[0], got)
		}
	}
}

func TestParseBook(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{ // Eingabe, Name, Serie, Nummer, Jahr
		{"Sherlock Holmes (1887) #1 (of 4) (1887)", nil, "Sherlock Holmes", 1, 1887},
		{"Sherlock Holmes #2", nil, "Sherlock Holmes", 2, nil},
		{"Sherlock Holmes (1887) #1", nil, "Sherlock Holmes", 1, nil},
		{"Sherlock Holmes #2 (1890)", nil, "Sherlock Holmes", 2, 1890},
		{"A Study in Scarlet (Sherlock Holmes, #1) (1887)", "A Study in Scarlet", "Sherlock Holmes", 1, 1887},
		{"The Adventures of Sherlock Holmes (Sherlock Holmes, #5)", "The Adventures of Sherlock Holmes", "Sherlock Holmes", 5, nil},
		{"The Sign of the Four (1890)", "The Sign of the Four", nil, nil, 1890},
		{"The Valley of Fear (1915)", "The Valley of Fear", nil, nil, 1915},
		{"2 - The Sign of the Four (1890)", "The Sign of the Four", nil, 2, 1890},
		{"4 - The Valley of Fear", "The Valley of Fear", nil, 4, nil},
		{"A Study in Scarlet", "A Study in Scarlet", nil, nil, nil},
		{"The Adventures of Sherlock Holmes", "The Adventures of Sherlock Holmes", nil, nil, nil},
		{"00 - Dracula's Guest (1914)", "Dracula's Guest", nil, 0, 1914},
		{"01 - Dracula (1897)", "Dracula", nil, 1, 1897},
		{"2.0 - Twenty Thousand Leagues Under the Sea", "Twenty Thousand Leagues Under the Sea", nil, 2, nil},
		{"2.1 - The Blockade Runners", "2.1 - The Blockade Runners", nil, nil, nil},
	} {
		in, b := str(r[0]), ParseBook(str(r[0]))
		eqStr(t, "Name", in, b.Name, str(r[1]))
		eqStr(t, "Serie", in, b.Series, str(r[2]))
		eqInt(t, "Nummer", in, b.Index, r[3])
		eqInt(t, "Jahr", in, b.Year, r[4])
	}
	for _, r := range [][]any{ // Eingabe, Name, Serie, Kapitel, Band, Jahr
		{"Captain Marvel Adventures v01 (1941)", "Captain Marvel Adventures v01", nil, nil, 1, 1941},
		{"Captain Marvel Adventures c120", "Captain Marvel Adventures c120", nil, 120, nil, nil},
		{"Captain Marvel Adventures v01 c120", "Captain Marvel Adventures v01 c120", nil, 120, 1, nil},
	} {
		in, b := str(r[0]), ParseBook(str(r[0]))
		eqStr(t, "Name", in, b.Name, str(r[1]))
		eqStr(t, "Serie", in, b.Series, str(r[2]))
		eqInt(t, "Kapitel", in, b.Index, r[3])
		eqInt(t, "Band", in, b.Volume, r[4])
		eqInt(t, "Jahr", in, b.Year, r[5])
	}
}

func TestResolveAudioBookFile(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{ // Pfad, Endung, Kapitel, Teil
		{"/server/AudioBooks/Larry Potter/Larry Potter.mp3", "mp3", nil, nil},
		{"/server/AudioBooks/Berry Potter/Chapter 1 .ogg", "ogg", 1, nil},
		{"/server/AudioBooks/Nerry Potter/Part 3 - Chapter 2.mp3", "mp3", 2, 3},
	} {
		path := str(r[0])
		f := Default().ResolveAudioBookFile(path)
		if f == nil || f.Path != path || f.Container != r[1] {
			t.Fatalf("%q: %+v", path, f)
		}
		eqInt(t, "Kapitel", path, f.Chapter, r[2])
		eqInt(t, "Teil", path, f.Part, r[3])
	}
	for _, path := range []string{"/server/AudioBooks/Larry Potter/Larry Potter.mp9", ""} {
		if f := Default().ResolveAudioBookFile(path); f != nil {
			t.Errorf("%q: %+v", path, f)
		}
	}
	a, b := &AudioBookFile{}, &AudioBookFile{}
	if a.compare(a) != 0 || a.compare(b) != 0 {
		t.Error("gleiche Dateien nicht gleich")
	}
}

func TestGroupAudioBooks(t *testing.T) {
	t.Parallel()
	const hp = "Harry Potter and the Deathly Hallows"
	for name, c := range map[string]struct {
		files []string
		want  [][]any // Name, Dateien, Beigaben, andere Fassungen; nil = egal
	}{
		"Teile und Beigaben": {[]string{
			hp + "/Part 1.mp3", hp + "/Part 2.mp3", hp + "/Extra.mp3",
			"Batman/Chapter 1.mp3", "Batman/Chapter 2.mp3", "Batman/Chapter 3.mp3",
			"Badman/audiobook.mp3", "Badman/extra.mp3", "Superman (2020)/Part 1.mp3", "Superman (2020)/extra.mp3",
			"Ready Player One (2020)/audiobook.mp3", "Ready Player One (2020)/extra.mp3", ".mp3",
		}, [][]any{{hp, 2, 1, nil}, {"Batman", 3, 0, nil}, {"Badman", 1, 1, nil}, {"Superman", 1, 1, nil}, {"Ready Player One", 1, 1, nil}}},
		"andere Fassungen": {[]string{
			hp + "/Chapter 1.ogg", hp + "/Chapter 1.mp3", "Deadpool.mp3", "Deadpool [HQ].mp3",
			"Superman/audiobook.mp3", "Superman/Superman.mp3", "Superman/Superman [HQ].mp3", "Superman/extra.mp3",
			"Batman/ Chapter 1 .mp3", "Batman/Chapter 1[loss-less].mp3",
		}, [][]any{{hp, nil, nil, 1}, {nil, nil, nil, 0}, {nil, nil, nil, 0}, {"Superman", nil, nil, 2}, {"Batman", nil, nil, 1}}},
		"mit Metadaten": {[]string{hp + "/Chapter 1.ogg", hp + "/" + hp + ".nfo"}, [][]any{{nil, nil, nil, nil}}},
		"mit Beigabe":   {[]string{hp + "/Chapter 1.mp3", hp + "/" + hp + " trailer.mp3"}, [][]any{{nil, nil, nil, nil}}},
		"ohne Ordner":   {[]string{hp + " trailer.mp3"}, [][]any{{nil, nil, nil, nil}}},
		"keine Dateien": {nil, nil},
	} {
		got := Default().GroupAudioBooks(c.files)
		if len(got) != len(c.want) {
			t.Errorf("%s: %d Bücher, erwartet %d", name, len(got), len(c.want))
			continue
		}
		for i, w := range c.want {
			b := got[i]
			for j, v := range []any{b.Name, len(b.Files), len(b.Extras), len(b.Alternate)} {
				if w[j] != nil && w[j] != v {
					t.Errorf("%s, Buch %d (%s), Angabe %d: %v, erwartet %v", name, i, b.Name, j, v, w[j])
				}
			}
			if name == "andere Fassungen" && b.Name == "Superman" {
				for _, want := range []string{"Superman/audiobook.mp3", "Superman/Superman [HQ].mp3"} {
					if !slices.ContainsFunc(b.Alternate, func(f *AudioBookFile) bool { return f.Path == want }) {
						t.Errorf("%s: %s fehlt", name, want)
					}
				}
			}
		}
	}
}

func TestAudioBookNameAndYear(t *testing.T) {
	t.Parallel()
	for _, r := range [][]any{
		{"Harry Potter and the Deathly Hallows", "Harry Potter and the Deathly Hallows (2007)/Chapter 1.ogg", 2007},
		{"Batman", "Batman (2020).ogg", 2020},
		{"Batman", "Batman( 2021 ).mp3", 2021},
		{"Batman(*2021*)", "Batman(*2021*).mp3", nil},
		{"Batman", "Batman.mp3", nil},
		{"+ Batman .", " + Batman . .mp3", nil},
		{" ", " .mp3", nil},
	} {
		got := Default().GroupAudioBooks([]string{str(r[1])})
		if len(got) != 1 {
			t.Fatalf("%q: %d Bücher", r[1], len(got))
		}
		eqStr(t, "Name", str(r[1]), got[0].Name, str(r[0]))
		eqInt(t, "Jahr", str(r[1]), got[0].Year, r[2])
	}
}

func TestParseExternal(t *testing.T) {
	t.Parallel()
	language := func(code string) string { // wie der Platzhalter im Original: „enthält en“ genügt
		for _, l := range [][2]string{{"hi", "hin"}, {"fr", "fre"}, {"en", "eng"}} {
			if strings.Contains(strings.ToLower(code), l[0]) {
				return l[1]
			}
		}
		return ""
	}
	check := func(path string, kind ExternalKind, want bool) {
		got := Default().ParseExternal(path, "", kind, language)
		if (got != nil) != want || want && got.Path != path {
			t.Errorf("%q (Art %d): %+v", path, kind, got)
		}
	}
	for _, r := range [][]any{
		{""},
		{"MyVideo.ass"},
		{"MyVideo.mks"},
		{"MyVideo.sami"},
		{"MyVideo.srt"},
		{"MyVideo.m4v"},
	} {
		check(str(r[0]), ExternalAudio, false)
	}
	for _, r := range [][]any{
		{"MyVideo.aa"},
		{"MyVideo.aac"},
		{"MyVideo.flac"},
		{"MyVideo.m4a"},
		{"MyVideo.mka"},
		{"MyVideo.mp3"},
	} {
		check(str(r[0]), ExternalAudio, true)
	}
	for _, r := range [][]any{
		{""},
		{"MyVideo.aa"},
		{"MyVideo.aac"},
		{"MyVideo.flac"},
		{"MyVideo.mka"},
		{"MyVideo.m4v"},
	} {
		check(str(r[0]), ExternalSubtitle, false)
	}
	for _, r := range [][]any{
		{"MyVideo.ass"},
		{"MyVideo.mks"},
		{"MyVideo.sami"},
		{"MyVideo.srt"},
		{"MyVideo.vtt"},
	} {
		check(str(r[0]), ExternalSubtitle, true)
	}
	for _, r := range [][]any{ // Zusatz, Titel, Sprache, Standard, erzwungen, hörgeschädigt
		{"", nil, nil},
		{".default", nil, nil, true, false},
		{".forced", nil, nil, false, true},
		{".foreign", nil, nil, false, true},
		{".default.forced", nil, nil, true, true},
		{".forced.default", nil, nil, true, true},
		{".DEFAULT.FORCED", nil, nil, true, true},
		{".en", nil, "eng"},
		{".EN", nil, "eng"},
		{".hi", nil, "hin"},
		{".fr.en", "fr", "eng"},
		{".en.fr", "en", "fre"},
		{".title.en.fr", "title.en", "fre"},
		{".Title Goes Here", "Title Goes Here", nil},
		{".Title.with.Separator", "Title.with.Separator", nil},
		{".title.en.default.forced", "title", "eng", true, true},
		{".forced.default.en.title", "title", "eng", true, true},
		{".sdh.en.title", "title", "eng", false, false, true},
		{".en.cc.title", "title", "eng", false, false, true},
		{".hi.en.title", "title", "eng", false, false, true},
		{".en.hi.title", "title", "eng", false, false, true},
		{".Subs for Chinese Audio.eng", "Subs for Chinese Audio", "eng", false, false, false},
	} {
		tokens := str(r[0])
		e := Default().ParseExternal("My.Video"+tokens+".srt", tokens, ExternalSubtitle, language)
		flags := []bool{false, false, false}
		for i := range r[3:] {
			flags[i] = r[3+i].(bool)
		}
		if e == nil || e.Title != str(r[1]) || e.Language != str(r[2]) || !slices.Equal(flags, []bool{e.IsDefault, e.IsForced, e.IsHearingImpaired}) {
			t.Errorf("%v: %+v", r, e)
		}
	}
}
