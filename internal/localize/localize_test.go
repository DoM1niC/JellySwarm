package localize

import (
	"bytes"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Übernommen aus LocalizationManagerTests, dazu der Vergleich mit den Antworten eines echten Jellyfin 12.4.

func golden(t *testing.T, name string, v any) {
	t.Helper()
	want, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	got, err := dto.Encode(v, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := dto.Decode(bytes.NewReader(want), &a); err != nil {
		t.Fatal(err)
	}
	if err := dto.Decode(bytes.NewReader(got), &b); err != nil {
		t.Fatal(err)
	}
	x, _ := dto.Encode(a, false)
	y, _ := dto.Encode(b, false)
	if !bytes.Equal(x, y) {
		n := 0
		for n < len(x) && n < len(y) && x[n] == y[n] {
			n++
		}
		t.Errorf("%s weicht ab bei …%s… statt …%s…", name, y[max(0, n-80):min(len(y), n+80)], x[max(0, n-80):min(len(x), n+80)])
	}
}

func TestGolden(t *testing.T) {
	t.Parallel()
	golden(t, "loc_options.json", Options())
	golden(t, "countries.json", Countries())
	golden(t, "cultures.json", CulturesByName())
	golden(t, "ratings.json", ParentalRatings("DE"))
}

func TestListen(t *testing.T) {
	t.Parallel()
	if n := len(Countries()); n != 140 {
		t.Error("Länder:", n)
	}
	if n := len(Cultures()); n != 496 {
		t.Error("Sprachen:", n)
	}
	i := slices.IndexFunc(Countries(), func(c dto.CountryInfo) bool { return c.Name == "DE" })
	if c := Countries()[i]; c.DisplayName != "Germany" || c.ThreeLetterISORegionName != "DEU" || c.TwoLetterISORegionName != "DE" {
		t.Errorf("%+v", c)
	}
	if l := ParentalRatings("US"); len(l) != 56 || *l[slices.IndexFunc(l, func(p dto.ParentalRating) bool { return p.Name == "TV-MA" })].Value != 17 {
		t.Error("Freigaben US:", len(l))
	}
	if l := ParentalRatings("DE"); len(l) != 34 || *l[slices.IndexFunc(l, func(p dto.ParentalRating) bool { return p.Name == "FSK-12" })].Value != 12 {
		t.Error("Freigaben DE:", len(l))
	}
	if l := ParentalRatings("xx"); len(l) != 8 || l[0].Name != "Unrated" {
		t.Errorf("unbekanntes Land: %+v", l)
	}
}

func TestSprachen(t *testing.T) {
	t.Parallel()
	for b, want := range map[string]string{"ger": "deu", "chi": "zho", "eng": ""} {
		if got, ok := ISO6392T(b); got != want || ok != (want != "") {
			t.Errorf("%s: %q", b, got)
		}
	}
	for _, n := range []string{"de", "deu", "ger", "german"} {
		c := Culture(n)
		if c == nil || c.ThreeLetterISOLanguageName != "deu" || c.DisplayName != "German" || c.Name != "German" || !slices.Equal(c.ThreeLetterISOLanguageNames, []string{"deu", "ger"}) {
			t.Errorf("%s: %+v", n, c)
		}
	}
	for n, want := range map[string]string{"mul": "Multiple languages", "und": "Undetermined", "mis": "Uncoded languages", "zxx": "No linguistic content; Not applicable"} {
		if c := Culture(n); c == nil || c.DisplayName != want || c.ThreeLetterISOLanguageName != n {
			t.Errorf("%s: %+v", n, c)
		}
	}
	for n, want := range map[string]string{"ell": "Greek", "nld": "Dutch", "ron": "Romanian", "eng": "English", "zh-CN": "Chinese (Simplified)", "": "", "xyz": ""} {
		if got := LanguageName(n); got != want {
			t.Errorf("%s: %q", n, got)
		}
	}
}

func TestRatingScore(t *testing.T) {
	t.Parallel()
	const ohne = -1
	for _, x := range []struct {
		wert, land  string
		score, teil int
	}{
		{"CA-R", "CA", 18, 1}, {"FSK-16", "DE", 16, ohne}, {"FSK-18", "DE", 18, ohne}, {"FSK-18", "US", 18, ohne}, {"TV-MA", "US", 17, 1}, {"XXX", "asdf", 1000, ohne},
		{"Germany: FSK-18", "DE", 18, ohne}, {"Rated : R", "US", 17, 0}, {"Rated: R", "US", 17, 0}, {"Rated R", "US", 17, 0}, {" PG-13 ", "US", 13, 0},
		{"T", "IT", 0, ohne}, {"VM6", "IT", 6, ohne}, {"VM12", "IT", 12, ohne}, {"VM14", "IT", 14, ohne}, {"VM18", "IT", 18, ohne}, {"IT-VM14", "IT", 14, ohne}, {"IT-VM18", "IT", 18, ohne},
		{"it-vm18", "IT", 18, ohne}, {"VM 18", "IT", 18, ohne}, {"Vietato ai minori di 18 anni", "IT", 18, ohne},
		{"ATP", "AR", 0, ohne}, {"SAM 13", "AR", 13, ohne}, {"SAM 16", "AR", 16, ohne}, {"SAM 18", "AR", 18, ohne}, {"SAM13", "AR", 13, ohne}, {"AR-SAM 16", "AR", 16, ohne},
		{"AR-SAM 13", "US", 13, ohne}, {"AR-SAM 18", "US", 18, ohne}, {"AR-SAM13", "US", 13, ohne}, {"SAM 18 C", "AR", 1001, ohne},
		{"Interdit aux moins de 12 ans", "FR", 12, ohne}, {"Interdit aux moins de 18 ans", "FR", 18, ohne}, {"X 18+", "AU", 1000, 0}, {"X18+", "AU", 1000, 0},
		{"FSK18", "DE", 18, ohne}, {"ab 18", "DE", 18, ohne}, {"DE:ab 6", "DE", 6, ohne}, {"–12", "FR", 12, ohne}, {"–16", "FR", 16, ohne}, {"–18", "FR", 18, ohne},
		{"SU", "ID", 0, ohne}, {"P", "ID", 2, ohne}, {"A", "ID", 7, ohne}, {"R", "ID", 13, ohne}, {"D", "ID", 18, ohne}, {"D18+", "ID", 18, ohne}, {"R-BO", "ID", 13, ohne},
		{"Dewasa", "ID", 18, ohne}, {"ID-D", "ID", 18, ohne}, {"ID-D", "US", 18, ohne}, {"P", "US", 1000, ohne},
		// Groß-/Kleinschreibung
		{"btl", "se", 0, ohne}, {"BARNTILLÅTEN", "se", 0, ohne}, {"SE-BTL", "se", 0, ohne}, {"SE-BTL", "us", 0, ohne}, {"Från 7 År", "se", 7, ohne}, {"SE-Från 7 År", "us", 7, ohne}, {"fsk-16", "de", 16, ohne},
		// Zahlen
		{"0", "nl", 0, ohne}, {"1", "nl", 1, ohne}, {"6", "nl", 6, ohne}, {"12", "nl", 12, ohne}, {"42", "nl", 42, ohne}, {"9999", "nl", 9999, ohne},
		{"-10", "nl", 10, ohne}, {"-12", "nl", 12, ohne}, {"-16", "nl", 16, ohne}, {"-18", "nl", 18, ohne}, {" -12", "nl", 12, ohne}, {"18+", "nl", 18, ohne},
		// Listen, auch mit Einträgen ohne Freigabe
		{"NR / R", "us", 17, 0}, {"unrated / R", "us", 17, 0}, {"R / NR", "us", 17, 0},
		{"M/3", "pt", 3, ohne}, {"M/12", "pt", 12, ohne}, {"M/18", "pt", 18, ohne}, {"PT-M/12", "pt", 12, ohne}, {"M/12", "us", 12, ohne}, {"U/A 13+", "in", 13, ohne},
		{"7/i", "es", 11, ohne}, {"7/i/fig", "es", 11, ohne}, {"18/fig", "es", 18, ohne},
		{"DE:FSK 18 / DE:FSK-18 / DE:FSK18 / DE:18 / DE:ab 18", "de", 18, ohne}, {"SE:15 / SE:15+ / SE:Från 15 år", "de", 15, ohne}, {"FR:16 / US:12", "de", 16, ohne},
		// Vorrang der USA und Ländervorsätze
		{"TV-MA", "DE", 17, 1}, {"PG-13", "FR", 13, 0}, {"R", "JP", 17, 0}, {"us:R", "DE", 17, 0}, {"US:PG-13", "DE", 13, 0}, {"ca:R", "US", 18, 1},
	} {
		s := RatingScore(x.wert, x.land)
		if s == nil {
			t.Errorf("%q (%s): ohne Freigabe", x.wert, x.land)
			continue
		}
		teil := ohne
		if s.SubScore != nil {
			teil = *s.SubScore
		}
		if s.Score != x.score || teil != x.teil {
			t.Errorf("%q (%s): %d/%d statt %d/%d", x.wert, x.land, s.Score, teil, x.score, x.teil)
		}
	}
	for _, x := range [][2]string{{"NR", ""}, {"unrated", ""}, {"Not Rated", ""}, {"n/a", ""}, {"N/A", ""}, {" n/a ", ""}, {"", ""}, {"-NO RATING SHOWN-", "US"}, {":NO RATING SHOWN:", "US"},
		{"US:INVALID", "US"}, {"us:INVALID", "US"}, {"DE-INVALID", "US"}, {"ca:INVALID", "US"}, {"DE:Unbekannt / DE:Unsinn", "de"}, {"/", "de"}, {"///", "de"}} {
		if s := RatingScore(x[0], x[1]); s != nil {
			t.Errorf("%q (%s): %+v", x[0], x[1], *s)
		}
	}
	// Das Ergebnis gehört dem Aufrufer.
	RatingScore("FSK-16", "DE").Score = 99
	if RatingScore("FSK-16", "DE").Score != 16 {
		t.Error("gemeinsam genutzter Wert verändert")
	}
}

func TestRatingWarnung(t *testing.T) { // nicht parallel: tauscht das Protokoll
	alt := slog.Default()
	defer slog.SetDefault(alt)
	for wert, want := range map[string]int{"DE:FSK 18 / DE:FSK-18 / DE:18": 0, "DE:Unbekannt / DE:Unsinn": 1, "IT-NR": 0} {
		var b bytes.Buffer
		slog.SetDefault(slog.New(slog.NewTextHandler(&b, nil)))
		RatingScore(wert, "de")
		if n := strings.Count(b.String(), "level=WARN"); n != want {
			t.Errorf("%q: %d Warnungen", wert, n)
		}
	}
}

func TestText(t *testing.T) {
	t.Parallel()
	for _, x := range [][3]string{{"Default", "en-US", "Default"}, {"HeaderLiveTV", "en-US", "Live TV"}, {"headerlivetv", "", "Live TV"}, {"GibtEsNicht", "en-US", "GibtEsNicht"}, {"GibtEsNicht", "de", "GibtEsNicht"},
		{"Artists", "de", "Künstler"}, {"Artists", "DE", "Künstler"}, {"Artists", "zz", "Artists"}, {"Artists", "../x", "Artists"}, {"Books", "he-IL", "ספרים"}, {"Books", "he_IL", "ספרים"}} {
		if got := Text(x[0], x[1]); got != x[2] {
			t.Errorf("%s (%s): %q", x[0], x[1], got)
		}
	}
	if Text("Default", "es-419") == "Default" {
		t.Error("es-419 nicht gefunden")
	}
	if got := Format("AppDeviceValues", "de", "Web", "{0}"); got != "App: Web, Gerät: {0}" {
		t.Error(got)
	}
	for _, o := range Options() {
		if texts(o.Value) == nil || o.Name == "" {
			t.Error(o)
		}
	}
	for _, x := range [][2]string{{"de-AT", "de"}, {"DE", "de"}, {"en-US", "en-US"}, {"es-419", "es_419"}, {"en", ""}, {"sl", ""}, {"xx,", ""}, {"pt-BR", "pt-BR"}, {"", ""}, {"-", ""}} {
		if got := Negotiate(x[0]); got != x[1] {
			t.Errorf("%s: %q", x[0], got)
		}
	}
	if Negotiate("en", "xx", "de-CH") != "de" {
		t.Error("zweiter Wunsch nicht beachtet")
	}
}
