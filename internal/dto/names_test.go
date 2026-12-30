package dto

import (
	"strings"
	"testing"
)

func TestPersonName(t *testing.T) {
	t.Parallel()
	for _, x := range [][3]string{
		{"Max M.", "max", "Max M."}, {"max", "max", ""}, {"Max", "max", "Max"}, {" ", "max", ""}, {"M!x M!x", "max", "M!x"}, {"max max", "max", ""}, {"MAX max", "max", "MAX"},
		{"Max von Max Von", "x", "Max von"}, {"Max Max Muster", "x", "Max Muster"}, {"Alex Beispiel alex93", "alex93", "Alex Beispiel"}, {"Alex alex93", "alex93", "Alex"},
		{"Max Mustermann", "mustermann", "Max Mustermann"}, {"a\x00b\u202e c", "x", "a b c"}, {strings.Repeat("ä", 300), "x", strings.Repeat("ä", 100)},
	} {
		if got := PersonName(x[0], x[1]); got != x[2] {
			t.Errorf("%q: %q", x, got)
		}
	}
}
