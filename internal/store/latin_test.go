package store

import "testing"

// Die erwarteten Namen stammen aus ICU mit der Regel des Originals (StringExtensions.Transliterated).
func TestSortNameTransliterated(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"Die Straße":           "die strasse",
		"Teil 2 – Große Reise": "teil 0000000002  grosse reise",
		"Was? Größe: XL!":      "was grosse xl",
		"Was? Alles: gut!":     "was? alles: gut!", // reines ASCII behält seine Satzzeichen
		"Müller: Der Film":     "muller: der film", // ohne Akzente schon ASCII
		"Ёлки: Щука":           "elki suka",
		"Ωμέγα":                "omega",
		"„Zitat“ … ½":          "zitat   12",
		"北京 2":                 "北京 0000000002",
	} {
		if got := DefaultSortRules.Clean(name); got != want {
			t.Errorf("%q: %q, erwartet %q", name, got, want)
		}
	}
}
