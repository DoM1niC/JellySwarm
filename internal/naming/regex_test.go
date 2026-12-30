package naming

import (
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
)

// TestRegexAgainstStandard vergleicht den eigenen Automaten mit regexp, soweit regexp die Ausdrücke des Originals
// versteht (keine Lookarounds). Gemischt werden Bruchstücke, wie sie in Dateinamen vorkommen.
func TestRegexAgainstStandard(t *testing.T) {
	t.Parallel()
	parts := strings.Split(`S|s|E|e|x|X|ep|Episode |Season |season|01|1|2|12|108|1999|2008|-| - |.| |_|/|\|[|]|(|)|#|720p|1080i|cd1|part 2|`+
		`disc|a|b|Film|The|x264|BluRay|German|.mkv|.avi|.mp4|chapter |Folge|of|a.b|[VCB]|v2|,|&`, "|")
	var list []string
	for _, e := range episodeExpressions {
		list = append(list, e.expr)
	}
	for _, l := range [][]string{multiEpisodeExpressions, stackExpressions, cleanDateTimes, cleanStrings, audioBookParts, audioBookNames} {
		list = append(list, l...)
	}
	r := rand.New(rand.NewPCG(1, 2))
	compared, matched := 0, 0
	for _, src := range list {
		want, err := regexp.Compile("(?i)" + src)
		if err != nil {
			continue
		}
		compared++
		got := mustRegex(src, true)
		for range 3000 {
			var b strings.Builder
			for range 1 + r.IntN(9) {
				b.WriteString(parts[r.IntN(len(parts))])
			}
			s := b.String()
			w := want.FindStringSubmatchIndex(s)
			m, ok := got.match(s)
			if ok != (w != nil) {
				t.Fatalf("%s\n%q: Treffer %v, erwartet %v", src, s, ok, w != nil)
			}
			if !ok {
				continue
			}
			matched++
			if m.caps[0] != w[0] || m.caps[1] != w[1] {
				t.Fatalf("%s\n%q: %v, erwartet %v", src, s, m.caps[:2], w[:2])
			}
			for i, name := range want.SubexpNames() {
				if name == "" {
					continue
				}
				text := ""
				if w[2*i] >= 0 {
					text = s[w[2*i]:w[2*i+1]]
				}
				if m.text(name) != text {
					t.Fatalf("%s\n%q: %s = %q, erwartet %q", src, s, name, m.text(name), text)
				}
			}
		}
	}
	if compared < 20 || matched < 1000 {
		t.Errorf("nur %d Ausdrücke mit %d Treffern verglichen", compared, matched)
	}
	t.Logf("%d von %d Ausdrücken, %d Treffer", compared, len(list), matched)
}

func TestRegexFeatures(t *testing.T) {
	t.Parallel()
	for _, r := range []struct {
		expr, text, want string
		ok               bool
	}{
		{`(?<=a)b`, "cb ab", "b", true},
		{`(?<=[^\s\._]{2})[\._]+`, "a.bc.d", ".", true},
		{`a(?!b)`, "ab ac", "a", true},
		{`(?>\d+)1`, "111", "", false},
		{`(?>a|ab)c`, "abc", "", false},
		{`\bfilm\b`, "ein-film.x", "film", true},
		{`\bfilm\b`, "filme", "", false},
		{`^(a|aa)+$`, strings.Repeat("a", 5000) + "b", "", false}, // sonst exponentiell
		{`end$`, "end\n", "end", true},
		{`(\w+)`, "äöü", "äöü", true},
	} {
		m, ok := mustRegex(r.expr, false).match(r.text)
		if ok != r.ok || ok && m.value(0) != r.want {
			t.Errorf("%s: %v %q", r.expr, ok, m.s)
		}
	}
}
