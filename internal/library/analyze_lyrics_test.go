package library

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Übernommen aus LrcLyricParserTests; der Text der Vorlage ist durch Platzhalter gleicher Länge ersetzt.
func TestParseELRC(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/analyze/worte.elrc")
	if err != nil {
		t.Fatal(err)
	}
	l := ParseLyrics(".elrc", b)
	if l == nil || len(l.Lyrics) != 31 {
		t.Fatalf("%+v", l)
	}
	first := l.Lyrics[0]
	if first.Text != "xxxxx xxxxx xxxx xxxx xxxxxxx" || len(first.Cues) != 5 {
		t.Fatalf("erste Zeile: %+v", first)
	}
	if c := first.Cues[0]; c.Start != 68400000 || dto.V(c.End) != 72000000 || c.Position != 0 || c.EndPosition != 5 {
		t.Errorf("erstes Wort: %+v", c)
	}
	if c := first.Cues[1]; c.Position != 6 || c.EndPosition != 11 || first.Cues[2].Position != 12 {
		t.Errorf("zweites Wort: %+v", c)
	}
	if fifth := l.Lyrics[4]; len(fifth.Cues) != 6 || fifth.Cues[2].Start != 375200000 || dto.V(fifth.Cues[2].End) != 377300000 {
		t.Errorf("fünfte Zeile: %+v", fifth)
	}
	last := l.Lyrics[30]
	if len(last.Cues) != 6 || last.Cues[5].Start != 2358000000 || last.Cues[5].EndPosition != 26 || last.Cues[5].End != nil {
		t.Errorf("letzte Zeile: %+v", last)
	}
}

// Fälle aus den Tests von LrcParser (LrcLyricParserTest, LrcTimedTextUtilsTest).
func TestTimedWords(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"帰り道は": "帰り道は",
		"<00:17.97>帰<00:18.37>り<00:18.55>道<00:18.94>は<00:19.22>":                  "帰り道は 0+17970 1+18370 2+18550 3+18940 4-19220",
		"<00:51.00> <01:29.99><01:48.29>  <02:31.00> <02:41.99>You gotta fight !": "You gotta fight ! 0+161990",
		"<00:01.00>a <00:02.00>b": "a b 0+1000 2+2000",
	} {
		text, words, ok := timedWords(in, 0)
		for _, w := range words {
			sign := "+"
			if w.end {
				sign = "-"
			}
			text += fmt.Sprintf(" %d%s%d", w.pos, sign, w.tick/dto.TicksPerMillisecond)
		}
		if !ok || text != want {
			t.Errorf("%q: %q, erwartet %q", in, text, want)
		}
	}
}

func TestParseLyrics(t *testing.T) {
	t.Parallel()
	show := func(l *dto.LyricDto) string {
		if l == nil {
			return "nil"
		}
		var out []string
		for _, x := range l.Lyrics {
			start := "-"
			if x.Start != nil {
				start = fmt.Sprint(*x.Start / dto.TicksPerMillisecond)
			}
			out = append(out, start+" "+x.Text)
		}
		return strings.Join(out, "|")
	}
	for _, c := range []struct{ ext, in, want string }{
		{".lrc", "[ar:Wer]\r\n[00:02.50]zwei\r\n\r\n[00:01.00][00:03.000]eins\r\n", "0 |1000 eins|2500 zwei|3000 eins"},
		{".lrc", "nur Text\nohne Zeiten", "- nur Text|- ohne Zeiten"},
		{".TXT", "\ufeff [00:01.00] bleibt \n\nEnde", "- [00:01.00] bleibt|- |- Ende"},
		{".txt", "Gr\xfc\xdfe aus K\xf6ln, sch\xf6ne M\xe4dchen", "- Grüße aus Köln, schöne Mädchen"},
		{".srt", "x", "nil"},
		{".lrc", "[99999999999999999999:00.00]x", "- [99999999999999999999:00.00]x"},
	} {
		got := show(ParseLyrics(c.ext, []byte(c.in)))
		if got != c.want && got != strings.TrimPrefix(c.want, "0 |") {
			t.Errorf("%s %q: %q, erwartet %q", c.ext, c.in, got, c.want)
		}
	}
}

// Eine Zeile darf sich wiederholen, aber nicht beliebig oft: Dann gilt der Text als einer ohne Zeiten.
func TestLyricLimits(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, in string
		lines    int
	}{
		{"üblich", strings.Repeat("[00:01.00]", 40) + "Refrain", 40},
		{"viele Marken", strings.Repeat("[00:01.00]", maxLineTags+1) + "x", 1},
		{"viel Text", strings.Repeat("[00:01.00]", maxLineTags) + strings.Repeat("a", 100_000), 1},
		{"viele Zeilen", strings.Repeat("\n", maxLyricLines+10), maxLyricLines},
	} {
		if l := ParseLyrics(".lrc", []byte(c.in)); len(l.Lyrics) != c.lines {
			t.Errorf("%s: %d Zeilen statt %d", c.name, len(l.Lyrics), c.lines)
		}
	}
}

func FuzzParseLyrics(f *testing.F) {
	f.Add("[00:01.00]<00:01.00>a <00:02.00>b\n[00:02.00]c")
	f.Fuzz(func(t *testing.T, s string) {
		defer time.AfterFunc(5*time.Second, func() { panic("hängt") }).Stop() // einen Hänger meldet der Fuzzer sonst nicht
		l := ParseLyrics(".lrc", []byte(s))
		for _, x := range l.Lyrics {
			for _, c := range x.Cues {
				if c.Position < 0 || c.EndPosition <= c.Position {
					t.Fatalf("%q: %+v", s, c)
				}
			}
		}
	})
}
