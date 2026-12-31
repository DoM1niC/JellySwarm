package subtitle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func load(t *testing.T, name, format string) *Subtitle {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse(b, format)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func checkCue(t *testing.T, c Cue, number int, start, end, text string) {
	t.Helper()
	from, _ := time.ParseDuration(start)
	to, _ := time.ParseDuration(end)
	if c.Number != number || c.Start != from || c.End != to || c.Text != text {
		t.Errorf("%d %v–%v %q, erwartet %d %v–%v %q", c.Number, c.Start, c.End, c.Text, number, from, to, text)
	}
}

// AssParserTests, SrtParserTests, SsaParserTests
func TestParseExamples(t *testing.T) {
	t.Parallel()
	ass := load(t, "example.ass", "ass")
	if len(ass.Cues) != 1 {
		t.Fatalf("%d Einträge", len(ass.Cues))
	}
	checkCue(t, ass.Cues[0], 1, "1.18s", "6.85s", "{\\pos(400,570)}Like an Angel with pity on nobody\nThe second line in subtitle")

	srt := load(t, "example.srt", "srt")
	if len(srt.Cues) != 2 {
		t.Fatalf("%d Einträge", len(srt.Cues))
	}
	checkCue(t, srt.Cues[0], 1, "2m17.44s", "2m20.375s", "Senator, we're making\nour final approach into Coruscant.")
	checkCue(t, srt.Cues[1], 2, "2m20.476s", "2m22.501s", "Very good, Lieutenant.")

	srt = load(t, "example2.srt", "subrip")
	if len(srt.Cues) != 2 {
		t.Fatalf("%d Einträge", len(srt.Cues))
	}
	checkCue(t, srt.Cues[0], 311, "16m46.465s", "16m49.009s", "Una vez que la gente se entere\n\nde que ustedes están aquí,")
	checkCue(t, srt.Cues[1], 312, "16m49.092s", "16m51.47s", "este lugar se convertirá\n\nen un maldito zoológico.")

	ssa := load(t, "example.ssa", "ssa")
	if len(ssa.Cues) != 1 {
		t.Fatalf("%d Einträge", len(ssa.Cues))
	}
	checkCue(t, ssa.Cues[0], 1, "1.18s", "6.85s", "{\\pos(400,570)}Like an angel with pity on nobody")
}

func TestParseMultipleDialogues(t *testing.T) {
	t.Parallel()
	s, err := Parse([]byte(`[Events]
                Format: Layer, Start, End, Text
                Dialogue: ,0:00:01.18,0:00:01.85,dialogue1
                Dialogue: ,0:00:02.18,0:00:02.85,dialogue2
                Dialogue: ,0:00:03.18,0:00:03.85,dialogue3
                `), "ssa")
	if err != nil || len(s.Cues) != 3 {
		t.Fatal(s, err)
	}
	for i := range 3 {
		checkCue(t, s.Cues[i], i+1, fmt.Sprintf("%d.18s", i+1), fmt.Sprintf("%d.85s", i+1), fmt.Sprintf("dialogue%d", i+1))
	}
}

func TestParseSloppySRT(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		in   string
		want []string
	}{
		"ohne Nummern":        {"00:00:01,000 --> 00:00:02,000\nA\n\n00:00:03,000 --> 00:00:04,000\nB\n", []string{"1|1s|2s|A", "2|3s|4s|B"}},
		"ohne Leerzeile":      {"1\n00:00:01,000 --> 00:00:02,000\nA\n2\n00:00:03,000 --> 00:00:04,000\nB", []string{"1|1s|2s|A", "2|3s|4s|B"}},
		"Punkt und kurz":      {"1\n00:01.500 -> 00:02.500\nA\n", nil},
		"fehlende Stunden":    {"1\n04:48,460 --> 04:52,364\nA\n", []string{"1|4m48.46s|4m52.364s|A"}},
		"Punkte statt Komma":  {"1\r\n00:00:01.250 --> 00:00:02.500 X1:100 X2:100\r\nA\r\nB\r\n", []string{"1|1.25s|2.5s|A\nB"}},
		"leerer Eintrag":      {"1\n00:00:01,000 --> 00:00:02,000\n\n2\n00:00:03,000 --> 00:00:04,000\nB\n", []string{"1|1s|2s|", "2|3s|4s|B"}},
		"Bildnummern":         {"1\n00:00:01,06 --> 00:00:02,00\nA\n", []string{"1|1.25s|2s|A"}},
		"UTF-8-Marke":         {"\uFEFF1\n00:00:01,000 --> 00:00:02,000\nÄ\n", []string{"1|1s|2s|Ä"}},
		"Leerzeichen am Ende": {"1 \n00:00:01,000 --> 00:00:02,000 \nA  \n \nB\n", []string{"1|1s|2s|A\n\nB"}},
	} {
		s, err := Parse([]byte(c.in), "srt")
		var got []string
		if err == nil {
			for _, c := range s.Cues {
				got = append(got, fmt.Sprintf("%d|%v|%v|%s", c.Number, c.Start, c.End, c.Text))
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: %q, erwartet %q (%v)", name, got, c.want, err)
		}
	}
}

func TestParseVTT(t *testing.T) {
	t.Parallel()
	s, err := Parse([]byte("WEBVTT Kind: captions\nX-TIMESTAMP-MAP=LOCAL:00:00:00.000,MPEGTS:900000\n\nSTYLE\n::cue(.a) { color: red; }\n\n"+
		"NOTE Notiz\nmehr\n\nid1\n00:01.000 --> 00:02.500 line:10% align:start position:10%\nHallo &amp; <i>Welt</i>\n\n2\n01:00:03.000 --> 01:00:04.000\nB  C\nD\n"), "webvtt")
	if err != nil || len(s.Cues) != 2 {
		t.Fatal(s, err)
	}
	checkCue(t, s.Cues[0], 1, "11s", "12.5s", "{\\an7}Hallo & <i>Welt</i>")
	checkCue(t, s.Cues[1], 2, "1h0m13s", "1h0m14s", "B C\nD")
	if !strings.Contains(s.Header, "::cue(.a)") {
		t.Errorf("Kopf: %q", s.Header)
	}
	out, _ := s.Write("vtt")
	if !strings.HasPrefix(string(out), "WEBVTT Kind: captions\n") || !strings.Contains(string(out), "00:00:11.000 --> 00:00:12.500 position:20% line:20%\nHallo &amp; <i>Welt</i>\n\n") {
		t.Errorf("Ausgabe: %s", out)
	}
}

func TestConvert(t *testing.T) {
	t.Parallel()
	const srt = "1\n00:00:01,000 --> 00:00:02,500\n<font color=\"#ff0000\">Rot</font> & <i>schräg</i>\nzweite <3\n\n2\n01:00:03,000 --> 01:00:04,000\nEnde\n"
	const ass = "[Script Info]\nScriptType: v4.00+\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n" +
		"Style: Oben,Verdana,30,&H0000FFFF,&H000000FF,&H00000000,&H00000000,-1,0,0,0,100,100,0,0,1,2,2,8,10,10,10,1\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n" +
		"Dialogue: 0,0:00:01.00,0:00:02.50,Oben,Max,0,0,0,,{\\an8}Eins, zwei\\N{\\i1}drei{\\i0}\n"
	for name, c := range map[string]struct {
		in, from, to string
		window       Window
		want         []string
	}{
		"srt nach vtt": {srt, "srt", "vtt", Window{}, []string{"WEBVTT\n\n00:00:01.000 --> 00:00:02.500\n<c.red>Rot</c> &amp; <i>schräg</i>\nzweite &lt;3\n\n01:00:03.000 --> 01:00:04.000\nEnde"}},
		"srt nach ass": {srt, "srt", "ass", Window{}, []string{"[V4+ Styles]", "Style: Default,Arial,20,", "Dialogue: 0,0:00:01.00,0:00:02.50,Default,,0,0,0,,{\\c&H0000ff&}Rot{\\c} & {\\i1}schräg{\\i0}\\Nzweite <3\n"}},
		"srt nach ssa": {srt, "srt", "ssa", Window{}, []string{"[V4 Styles]", "Dialogue: Marked=0,1:00:03.00,1:00:04.00,*Default,NTP,0000,0000,0000,,Ende\n"}},
		"srt nach ttml": {srt, "srt", "ttml", Window{}, []string{
			`<p begin="1.0s" xml:id="p0" end="2.5s"><span tts:color="#ff0000">Rot</span> &amp; <span tts:fontStyle="italic">schräg</span><br />zweite &lt;3</p>`, `<p begin="3603.0s" xml:id="p1" end="3604.0s">Ende</p>`}},
		"ass nach srt":  {ass, "ass", "srt", Window{}, []string{"1\n00:00:01,000 --> 00:00:02,500\n{\\an8}Eins, zwei\n{\\i1}drei{\\i0}\n\n"}},
		"ass nach vtt":  {ass, "ass", "vtt", Window{}, []string{"00:00:01.000 --> 00:00:02.500 line:20%\nEins, zwei\ndrei"}},
		"ass nach ssa":  {ass, "ass", "ssa", Window{}, []string{"Style: Oben,Verdana,30,65535,255,0,0,-1,0,1,2,2,6,10,10,10,0,1", "Marked=0,0:00:01.00,0:00:02.50,Oben,Max,"}},
		"ass nach ttml": {ass, "ass", "ttml", Window{}, []string{`<style xml:id="Oben" tts:fontFamily="Verdana" tts:fontWeight="bold" tts:fontStyle="normal" tts:color="#ffff00" tts:fontSize="30" />`, `region="topCenter" style="Oben">Eins, zwei<br />drei</p>`}},
		"Ausschnitt":    {srt, "srt", "srt2", Window{}, nil},
		"verschoben":    {srt, "srt", "json", Window{StartTicks: 3600 * 1e7}, []string{`{"TrackEvents":[{"Id":"2","Text":"Ende","StartPositionTicks":30000000,"EndPositionTicks":40000000}]}`}},
		"behalten":      {srt, "srt", "json", Window{StartTicks: 3600 * 1e7, KeepTimestamps: true}, []string{`"StartPositionTicks":36030000000`}},
		"laufend":       {srt, "srt", "json", Window{StartTicks: 2 * 1e7, EndTicks: 5 * 1e7}, []string{`"StartPositionTicks":0,"EndPositionTicks":5000000}]}`}},
		"ssa nach ass":  {"unverändert", "ssa", "ass", Window{}, []string{"unverändert"}},
	} {
		out, err := Convert(t.Context(), []byte(c.in), c.from, c.to, c.window)
		if (err != nil) != (c.want == nil) {
			t.Errorf("%s: %v", name, err)
		}
		for _, w := range c.want {
			if !strings.Contains(string(out), w) {
				t.Errorf("%s: %q fehlt in\n%s", name, w, out)
			}
		}
	}
}

func TestTTML(t *testing.T) {
	t.Parallel()
	in := `<?xml version="1.0" encoding="utf-8"?><tt xmlns="http://www.w3.org/ns/ttml" xmlns:tts="http://www.w3.org/ns/ttml#styling" xmlns:ttp="http://www.w3.org/ns/ttml#parameter" ttp:frameRate="25">
<head><styling><style xml:id="kursiv" tts:fontStyle="italic" tts:color="yellow"/></styling><layout><region xml:id="oben" tts:displayAlign="before"/></layout></head>
<body><div><p begin="00:00:01.500" end="00:00:02:05" region="oben">Eins &amp; <span style="kursiv">zwei</span><br/>drei</p>
<p begin="3s" dur="1500ms">vier</p><p begin="50000000t" end="150f">fünf</p></div></body></tt>`
	s, err := Parse([]byte(in), "ttml")
	if err != nil || len(s.Cues) != 3 {
		t.Fatal(s, err)
	}
	checkCue(t, s.Cues[0], 1, "1.5s", "2.2s", "{\\an8}Eins & <i><font color=\"yellow\">zwei</font></i>\ndrei")
	checkCue(t, s.Cues[1], 2, "3s", "4.5s", "vier")
	checkCue(t, s.Cues[2], 3, "5s", "6s", "fünf")
	out, _ := s.Write("ass")
	if !strings.Contains(string(out), "Style: kursiv,Arial,20,&H0000FFFF,") || !strings.Contains(string(out), `{\an8}Eins & {\i1\c&H00ffff&}zwei{\c}{\i0}\Ndrei`) &&
		!strings.Contains(string(out), `{\an8}Eins & {\i1}{\c&H00ffff&}zwei{\c}{\i0}\Ndrei`) {
		t.Errorf("ass:\n%s", out)
	}
	srt, _ := Convert(t.Context(), []byte("1\n00:00:01,000 --> 00:00:02,000\n{\\an7}<i>a <b>b</b></i>\n"), "srt", "ttml", Window{})
	back, err := Parse(srt, "ttml")
	if err != nil {
		t.Fatal(err)
	}
	checkCue(t, back.Cues[0], 1, "1s", "2s", "{\\an7}<i>a <b>b</b></i>")
	for _, bad := range []string{"", "<tt><body>", "<html/>", strings.Repeat("<a>", 1000)} {
		if _, err := Parse([]byte(bad), "ttml"); err == nil {
			t.Errorf("%.20q wurde angenommen", bad)
		}
	}
}

func TestAddTimestampMap(t *testing.T) {
	t.Parallel()
	if got := string(AddTimestampMap([]byte("WEBVTT\n\n"))); got != "WEBVTT\nX-TIMESTAMP-MAP=MPEGTS:900000,LOCAL:00:00:00.000\n\n" {
		t.Error(got)
	}
}

func TestUTF16(t *testing.T) {
	t.Parallel()
	in := []byte{0xFF, 0xFE}
	for _, r := range "1\n00:00:01,000 --> 00:00:02,000\nΚαλημέρα\n" {
		in = append(in, byte(r), byte(r>>8))
	}
	s, err := Parse(in, "srt")
	if err != nil {
		t.Fatal(err)
	}
	checkCue(t, s.Cues[0], 1, "1s", "2s", "Καλημέρα")
}

// SubtitleEncoderTests.ConvertSubtitles_ConcurrentCalls_MatchSequentialBaseline
func TestConvertConcurrent(t *testing.T) {
	t.Parallel()
	source := func(stream int) []byte {
		var b strings.Builder
		for i := range 500 {
			d := i * 4
			fmt.Fprintf(&b, "%d\n%02d:%02d:%02d,000 --> %02d:%02d:%02d,000\nS%dC%d\n\n", i+1, d/3600, d/60%60, d%60, (d+2)/3600, (d+2)/60%60, (d+2)%60, stream, i)
		}
		return []byte(b.String())
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			first, err := Convert(t.Context(), source(i), "srt", "vtt", Window{})
			second, _ := Convert(t.Context(), source(i), "srt", "vtt", Window{})
			if err != nil || string(first) != string(second) || !strings.Contains(string(first), fmt.Sprintf("S%dC499", i)) {
				t.Errorf("Spur %d: %v", i, err)
			}
		})
	}
	wg.Wait()
}

// Sehr große und ungewöhnlich gebaute Dateien dürfen weder lange rechnen noch viel mehr ausgeben, als sie enthalten.
func TestLimits(t *testing.T) {
	t.Parallel()
	const head = "1\n00:00:01,000 --> 00:00:09,000\n"
	fill := func(part string) string { return strings.Repeat(part, 4<<20/len(part)) }
	event := "[Events]\nDialogue: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,"
	for _, c := range []struct{ name, from, to, in string }{
		{"Zeilen", "srt", "vtt", head + fill("abcdefghij\n")},
		{"Anweisungen", "srt", "vtt", head + fill(`{\a}bcdef`)},
		{"Schriften", "srt", "ass", head + fill("<font size=1>")},
		{"Schriften in ssa", "ssa", "srt", event + fill(`{\i1\fnA}x`)},
		{"Kommas", "ass", "srt", event + fill(",")},
		{"Zeilen in vtt", "vtt", "srt", "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\n" + fill("abc\n")},
		{"Stil", "ttml", "vtt", `<tt><head><style id="s" fontFamily="` + strings.Repeat("A", 1<<20) + `"/></head><body><p begin="1s">` + fill(`<span style="s">x</span>`) + `</p></body></tt>`},
	} {
		at := time.Now()
		out, err := Convert(t.Context(), []byte(c.in), c.from, c.to, Window{})
		if d := time.Since(at); err != nil || len(out) == 0 || len(out) > 4*maxText || d > 10*time.Second {
			t.Errorf("%s: %d Bytes nach %v, %v", c.name, len(out), d, err)
		}
	}
	if _, err := Convert(t.Context(), bytes.Repeat([]byte("\n"), maxLines+1), "srt", "vtt", Window{}); !errors.Is(err, ErrSize) {
		t.Errorf("zu viele Zeilen: %v", err)
	}
	if got := clip("aü", 2); got != "a" {
		t.Errorf("gekürzt: %q", got)
	}
	// Bricht der Client ab, endet auch die Umwandlung.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Convert(ctx, []byte(head+strings.Repeat("a\n", 1000)), "srt", "vtt", Window{}); !errors.Is(err, context.Canceled) {
		t.Errorf("abgebrochen: %v", err)
	}
}

func TestJSONShape(t *testing.T) {
	t.Parallel()
	s := &Subtitle{Cues: []Cue{{Number: 1, Start: time.Second, End: 2 * time.Second, Text: "a\nb"}}}
	out, _ := s.Write("json")
	var v map[string][]map[string]any
	if err := json.Unmarshal(out, &v); err != nil || v["TrackEvents"][0]["Id"] != "1" || v["TrackEvents"][0]["StartPositionTicks"] != 1e7 {
		t.Errorf("%s %v", out, err)
	}
}

func FuzzConvert(f *testing.F) {
	for _, name := range []string{"example.ass", "example.ssa", "example.srt", "example2.srt"} {
		b, _ := os.ReadFile("testdata/" + name)
		f.Add(b, uint8(0), uint8(1))
	}
	formats := []string{"srt", "vtt", "ass", "ssa", "ttml", "json"}
	f.Fuzz(func(t *testing.T, b []byte, from, to uint8) {
		_, _ = Convert(t.Context(), b, formats[int(from)%5], formats[int(to)%6], Window{StartTicks: 1e7})
	})
}
