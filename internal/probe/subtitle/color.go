package subtitle

import (
	"fmt"
	"strconv"
	"strings"
)

type rgba struct{ r, g, b, a uint8 }

var white = rgba{255, 255, 255, 255}

// vttColors sind die in WebVTT vordefinierten Farbklassen.
var vttColors = []struct {
	name string
	rgba
}{
	{"white", white}, {"lime", rgba{0, 255, 0, 255}}, {"cyan", rgba{0, 255, 255, 255}}, {"red", rgba{255, 0, 0, 255}},
	{"yellow", rgba{255, 255, 0, 255}}, {"magenta", rgba{255, 0, 255, 255}}, {"blue", rgba{0, 0, 255, 255}}, {"black", rgba{0, 0, 0, 255}},
}

// htmlColors sind die 16 HTML-Grundfarben und die in Untertiteln üblichen weiteren Namen.
var htmlColors = map[string]rgba{
	"white": white, "black": {0, 0, 0, 255}, "red": {255, 0, 0, 255}, "lime": {0, 255, 0, 255}, "blue": {0, 0, 255, 255},
	"yellow": {255, 255, 0, 255}, "cyan": {0, 255, 255, 255}, "aqua": {0, 255, 255, 255}, "magenta": {255, 0, 255, 255},
	"fuchsia": {255, 0, 255, 255}, "silver": {192, 192, 192, 255}, "gray": {128, 128, 128, 255}, "grey": {128, 128, 128, 255},
	"maroon": {128, 0, 0, 255}, "olive": {128, 128, 0, 255}, "green": {0, 128, 0, 255}, "purple": {128, 0, 128, 255},
	"teal": {0, 128, 128, 255}, "navy": {0, 0, 128, 255}, "orange": {255, 165, 0, 255}, "pink": {255, 192, 203, 255},
	"brown": {165, 42, 42, 255}, "gold": {255, 215, 0, 255}, "violet": {238, 130, 238, 255}, "transparent": {255, 255, 255, 0},
}

func hexColor(s string) (rgba, bool) {
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 && len(s) != 8 {
		return rgba{}, false
	}
	n, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return rgba{}, false
	}
	if len(s) == 6 {
		n = n<<8 | 0xFF
	}
	return rgba{uint8(n >> 24), uint8(n >> 16), uint8(n >> 8), uint8(n)}, true
}

// parseColor liest Farbangaben aus HTML und TTML; Unlesbares wird weiß.
func parseColor(s string) rgba {
	s = strings.ToLower(strings.TrimSpace(s))
	if hex, ok := strings.CutPrefix(s, "#"); ok {
		if c, ok := hexColor(hex); ok {
			return c
		}
		return white
	}
	for _, fn := range []string{"rgba(", "rgb("} {
		rest, ok := strings.CutPrefix(s, fn)
		if !ok {
			continue
		}
		parts := strings.Split(strings.TrimRight(strings.ReplaceAll(rest, " ", ""), ")"), ",")
		if len(parts) < 3 {
			return white
		}
		c := rgba{a: 255}
		for i, p := range []*uint8{&c.r, &c.g, &c.b} {
			n, err := strconv.ParseUint(parts[i], 10, 8)
			if err != nil {
				return white
			}
			*p = uint8(n)
		}
		if len(parts) == 4 {
			if f, err := strconv.ParseFloat(parts[3], 32); err == nil && f >= 0 && f < 1 {
				c.a = uint8(f * 255)
			}
		}
		return c
	}
	if c, ok := htmlColors[s]; ok {
		return c
	}
	return white
}

// closeColor nennt die vordefinierte WebVTT-Farbe, die der angegebenen (fast) entspricht.
func closeColor(c rgba) string {
	near := func(a, b uint8) bool { return max(a, b)-min(a, b) <= 25 }
	for _, k := range vttColors {
		if near(k.r, c.r) && near(k.g, c.g) && near(k.b, c.b) {
			return k.name
		}
	}
	return ""
}

func (c rgba) hex() string { return fmt.Sprintf("#%02x%02x%02x", c.r, c.g, c.b) }

// ass schreibt &HAABBGGRR mit umgekehrter Deckkraft.
func (c rgba) ass() string { return fmt.Sprintf("&H%02X%02X%02X%02X", 255-c.a, c.b, c.g, c.r) }

// ssa ist der Zahlenwert, den ssa v4 für Farben benutzt.
func (c rgba) ssa() int { return int(c.b)<<16 | int(c.g)<<8 | int(c.r) }

// parseAssColor liest &HBBGGRR, &HAABBGGRR oder die Dezimalform von ssa.
func parseAssColor(f string, def rgba) rgba {
	s := strings.ToLower(strings.Trim(strings.TrimSpace(f), "&"))
	if hex, ok := strings.CutPrefix(s, "h"); ok {
		if len(hex) < 6 {
			hex = strings.Repeat("0", 6-len(hex)) + hex
		}
		n, err := strconv.ParseUint(hex, 16, 32)
		if err != nil || len(hex) != 6 && len(hex) != 8 {
			return def
		}
		return rgba{uint8(n), uint8(n >> 8), uint8(n >> 16), 255 - uint8(n>>24)}
	}
	if n, ok := parseInt(f); ok {
		return rgba{uint8(n), uint8(n >> 8), uint8(n >> 16), 255}
	}
	return def
}
