package online

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata"
)

// recorder spielt aufgezeichnete Antworten von TMDb ab. Mit RECORD=1 fragt er TMDb und schreibt testdata/tmdb_search.json
// neu, gekürzt auf die Felder, die die Suche braucht.
type recorder struct {
	mu   sync.Mutex
	live bool
	data map[string]json.RawMessage
	used map[string]json.RawMessage
}

func recordKey(r *http.Request) string {
	q := r.URL.Query()
	q.Del("api_key")
	q.Del("append_to_response")
	q.Del("include_video_language")
	q.Del("include_adult")
	return strings.TrimPrefix(r.URL.Path, "/3") + "?" + q.Encode()
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	key := recordKey(req)
	reply := func(status int, b []byte) *http.Response {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b)), Request: req}
	}
	r.mu.Lock()
	b, ok := r.data[key]
	r.mu.Unlock()
	if !ok && r.live {
		res, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		full, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 {
			return reply(res.StatusCode, full), err
		}
		b, ok = shrink(full), true
	}
	if !ok {
		return reply(404, []byte(`{}`)), nil
	}
	r.mu.Lock()
	r.data[key], r.used[key] = b, b
	r.mu.Unlock()
	return reply(200, b), nil
}

// shrink behält von Suchtreffern die Namen, das Jahr und die Bekanntheit, von einem Eintrag alle Titel ohne Dopplungen.
func shrink(b []byte) json.RawMessage {
	var v struct {
		tmdbEntry
		Results []tmdbEntry `json:"results"`
	}
	if json.Unmarshal(b, &v) != nil {
		return b
	}
	short := func(e *tmdbEntry) map[string]any {
		return map[string]any{"id": e.ID, "title": e.title(), "original_title": e.original(), "release_date": e.date(),
			"vote_count": e.VoteCount, "origin_country": e.OriginCountry}
	}
	var out any
	if v.ID > 0 {
		m, alt := short(&v.tmdbEntry), []tmdbAlt{}
		for _, t := range v.allTitles()[min(2, len(v.allTitles())):] {
			if latin(t) {
				alt = append(alt, tmdbAlt{t})
			}
		}
		m["alternative_titles"] = map[string]any{"titles": alt}
		out = m
	} else {
		l := []any{}
		for i := range v.Results[:min(len(v.Results), 8)] {
			l = append(l, short(&v.Results[i]))
		}
		out = map[string]any{"results": l}
	}
	b, _ = json.Marshal(out)
	return b
}

// Echte Namen, wie sie in Sammlungen vorkommen; 0 = es darf keinen Treffer geben.
var realNames = []struct {
	name string
	year int
	path string
	want string
	tv   bool
}{
	{name: "The Matrix", year: 1999, want: "603"},
	{name: "Matrix", want: "603"},
	{name: "Matrix, The", year: 1999, want: "603"},
	{name: "Fight.Club.1999.German.DL.1080p.BluRay.x264-GROUP", want: "550"},
	{name: "Spirited Away", want: "129"},
	{name: "Chihiros Reise ins Zauberland", want: "129"},
	{name: "Sen to Chihiro no Kamikakushi", year: 2001, want: "129"},
	{name: "Die fabelhafte Welt der Amelie", year: 2001, want: "194"},
	{name: "Le Fabuleux Destin d'Amélie Poulain", want: "194"},
	{name: "Fack ju Göhte Teil 2", year: 2015, want: "329263"},
	{name: "Fack ju Goehte 2", want: "329263"},
	{name: "Fack.Ju.Goehte.2013.German.1080p.BluRay.x264", want: "233063"},
	{name: "Zurück in die Zukunft Teil II", year: 1989, want: "165"},
	{name: "Zurueck in die Zukunft 2", want: "165"},
	{name: "Zurück in die Zukunft", want: "105"},
	{name: "Die unendliche Geschichte Teil 2", want: "34636"},
	{name: "Der Herr der Ringe - Die Gefährten", year: 2001, want: "120"},
	{name: "Der Herr der Ringe Die zwei Tuerme Extended Edition", year: 2002, want: "121"},
	{name: "Star Wars Episode IV", want: "11"},
	{name: "Star Wars Episode V - The Empire Strikes Back", year: 1980, want: "1891"},
	{name: "Krieg der Sterne", year: 1977, want: "11"},
	{name: "Rocky 2", want: "1367"},
	{name: "Rocky II", year: 1979, want: "1367"},
	{name: "Rocky (2)", want: "1367"},
	{name: "Alien (Director's Cut)", want: "348"},
	{name: "Terminator II", want: "280"},
	{name: "Terminator 2 - Tag der Abrechnung", year: 1991, want: "280"},
	{name: "Kill Bill Vol 1", want: "24"},
	{name: "Kill Bill 2", want: "393"},
	{name: "A Christmas No. 1", year: 2021, want: "878111"},
	{name: "Mulan", year: 2020, want: "337401"},
	{name: "Mulan", year: 1998, want: "10674"},
	{name: "Der König der Löwen", year: 2019, want: "420818"},
	{name: "WALL-E", year: 2008, want: "10681"},
	{name: "WALL-E - Der Letzte raeumt die Erde auf", want: "10681"},
	{name: "8½", year: 1963, want: "422"},
	{name: "Split", year: 2016, want: "381288"},
	{name: "Blade Runner 2049", want: "335984"},
	{name: "1917", year: 2019, want: "530915"},
	{name: "2012", year: 2009, want: "14161"},
	{name: "2001 A Space Odyssey", year: 1968, want: "62"},
	{name: "Se7en", year: 1995, want: "807"},
	{name: "Sieben", year: 1995, want: "807"},
	{name: "Ocean's Eleven", year: 2001, want: "161"},
	{name: "Oceans 11", year: 2001, want: "161"},
	{name: "Léon - Der Profi", want: "101"},
	{name: "Leon The Professional", year: 1994, want: "101"},
	{name: "Maedchen in Uniform", year: 1931, want: "9653"},
	{name: "Das Leben der Anderen", year: 2006, want: "582"},
	{name: "Fast and Furious", year: 2009, want: "13804"},
	{name: "The Fast & the Furious", year: 2001, want: "9799"},
	{name: "Mission Impossible 3", year: 2006, want: "956"},
	{name: "Oppenheimer.2023.2160p.UHD.BluRay.x265.10bit.HDR.DTS-HD.MA.TrueHD.7.1.Atmos", want: "872585"},
	{name: "The Good German", year: 2006, want: "182"},
	{name: "Die Verurteilten aka The Shawshank Redemption", want: "278"},
	{name: "Die Verurteilten (The Shawshank Redemption)", want: "278"},
	{name: "Es", year: 2017, want: "346364"},
	{name: "Es Kapitel 2", want: "474350"},
	{name: "Stirb langsam 4.0", year: 2007, want: "1571"},
	{name: "Stirb langsam - Jetzt erst recht", want: "1572"},
	{name: "Avengers Infinity War", year: 2018, want: "299536"},
	{name: "Ziemlich beste Freunde", want: "77338"},
	{name: "Guardians of the Galaxy Vol 2", want: "283995"},
	{name: "Drachenzaehmen leicht gemacht 3", want: "166428"},
	{name: "Alles steht Kopf 2", year: 2024, want: "1022789"},
	{name: "Der Grinch", year: 2018, want: "360920"},
	{name: "Taken 3", year: 2015, want: "260346"},
	{name: "Dune Teil 2", year: 2024, want: "693134"},
	{name: "Dune", year: 1984, want: "841"},
	{name: "Dune", year: 2021, want: "438631"},
	{name: "Harry Potter und der Stein der Weisen", want: "671"},
	{name: "movie", path: "/filme/Der Pate (1972)/movie.mkv", want: "238"},

	// Lieber nichts als etwas Falsches
	{name: "Urlaub an der Ostsee Sommer 2014"},
	{name: "Harry Potter 11"},
	{name: "Mulan", year: 1975},
	{name: "Hochzeit Anna und Peter", year: 2019},
	{name: "Vaiana 7"},
	{name: "VTS_01_1"},
	{name: "Kindergeburtstag (Director's Cut)"},

	{tv: true, name: "Breaking Bad", want: "1396"},
	{tv: true, name: "Dark", year: 2017, want: "70523"},
	{tv: true, name: "BoJack Horseman", want: "61222"},
	{tv: true, name: "Doctor Who (2005)", want: "57243"},
	{tv: true, name: "Doctor Who", year: 1963, want: "121"},
	{tv: true, name: "The Office (US)", want: "2316"},
	{tv: true, name: "The Office UK", want: "2996"},
	{tv: true, name: "Haus des Geldes", want: "71446"},
	{tv: true, name: "La Casa de Papel", want: "71446"},
	{tv: true, name: "Shingeki no Kyojin", want: "1429"},
	{tv: true, name: "Attack on Titan", want: "1429"},
	{tv: true, name: "Raumschiff Enterprise - Das nächste Jahrhundert", want: "655"},
	{tv: true, name: "Star Trek Discovery Staffel 2", want: "67198"},
	{tv: true, name: "Shameless (US)", want: "34307"},
	{tv: true, name: "Marvel's Daredevil", want: "61889"},
	{tv: true, name: "Tatort", want: "3034"},
	{tv: true, name: "Die Simpsons", want: "456"},
	{tv: true, name: "How to Sell Drugs Online Fast", want: "88236"},
	{tv: true, name: "Battlestar Galactica", year: 2004, want: "1972"},
	{tv: true, name: "Doc", year: 2025, want: "255055"},
	{tv: true, name: "House of Cards (2013)", want: "1425"},
	{tv: true, name: "Sherlock", want: "19885"},
	{tv: true, name: "Babylon Berlin", want: "66980"},
	{tv: true, name: "One Piece", year: 1999, want: "37854"},
	{tv: true, name: "One Piece", year: 2023, want: "111110"},
	{tv: true, name: "Fullmetal Alchemist Brotherhood", want: "31911"},
	{tv: true, name: "Hunter x Hunter (2011)", want: "46298"},
	{tv: true, name: "The.Walking.Dead.S03.German.DL.720p.BluRay.x264", want: "1402"},
	{tv: true, name: "Familienvideos 2011"},
}

func TestRealNames(t *testing.T) {
	const file = "testdata/tmdb_search.json"
	rec := &recorder{live: os.Getenv("RECORD") == "1", data: map[string]json.RawMessage{}, used: map[string]json.RawMessage{}}
	if b, err := os.ReadFile(file); err == nil && !rec.live {
		if err := json.Unmarshal(b, &rec.data); err != nil {
			t.Fatal(err)
		}
	}
	set := New(Config{Client: &http.Client{Transport: rec}, backoff: 1})
	for _, c := range realNames {
		l := metadata.Lookup{Kind: dto.BaseItemKindMovie, Name: c.name, Path: c.path, Language: "de", Country: "DE", IsAutomated: true}
		if c.tv {
			l.Kind = dto.BaseItemKindSeries
		}
		if c.year > 0 {
			l.Year = &c.year
		}
		e, err := set.tmdb.identify(t.Context(), l, c.tv, true)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		got, title := "", ""
		if e != nil {
			got, title = itoa(e.ID), e.title()+" / "+e.original()+" / "+e.date()
		}
		if got != c.want {
			t.Errorf("%s (%d): %s (%s), erwartet %s", c.name, c.year, got, title, c.want)
		}
	}
	if rec.live {
		var b bytes.Buffer
		b.WriteString("{\n")
		keys := slices.Sorted(maps.Keys(rec.used))
		for i, k := range keys {
			kb, _ := json.Marshal(k)
			b.Write(kb)
			b.WriteString(": ")
			b.Write(rec.used[k])
			if i < len(keys)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		b.WriteString("}\n")
		if err := os.WriteFile(file, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Fälle aus TmdbUtilsTests.FindBestMatch, in der Reihenfolge der echten API-Antworten.
func TestBestMatch(t *testing.T) {
	t.Parallel()
	m := func(id, title, original string, year int) candidate {
		return candidate{id: id, titles: []string{title, original}, year: year}
	}
	for _, c := range []struct {
		name string
		year int
		in   []candidate
		want string
	}{
		{"Mulan", 2020, []candidate{m("10674", "Mulan", "Mulan", 1998), m("337401", "Mulan", "Mulan", 2020), m("752662", "Hua Mulan", "花木兰", 2020)}, "337401"},
		{"Mulan", 1998, []candidate{m("10674", "Mulan", "Mulan", 1998), m("337401", "Mulan", "Mulan", 2020), m("752662", "Hua Mulan", "花木兰", 2020)}, "10674"},
		{"Aladdin", 2019, []candidate{m("812", "Aladdin", "Aladdin", 1992), m("420817", "Aladdin", "Aladdin", 2019), m("602411", "Adventures of Aladdin", "Adventures of Aladdin", 2019)}, "420817"},
		{"The Amityville Horror", 1979, []candidate{m("10065", "The Amityville Horror", "The Amityville Horror", 2005), m("11449", "The Amityville Horror", "The Amityville Horror", 1979)}, "11449"},
		{"WALL-E", 2008, []candidate{m("877268", "WALL·E's Treasures & Trinkets", "WALL·E's Treasures & Trinkets", 2008), m("10681", "WALL·E", "WALL·E", 2008), m("10673", "Wall Street", "Wall Street", 1987)}, "10681"},
		{"8½", 1963, []candidate{m("422801", "Interpol Code 8", "国際秘密警察　指令第８号", 1963), m("520251", "Um 8 Uhr kommt Sadowski", "Um 8 Uhr kommt Sadowski", 1963), m("422", "8½", "8½", 1963)}, "422"},
		{"Ściany mają uszy", 1966, []candidate{m("1", "Something Else", "Something Else", 1966), m("2", "Walls Have Ears", "Ściany mają uszy", 1966)}, "2"},
		{"Some Movie", 2011, []candidate{m("1", "Some Movie", "Some Movie", 2015), m("2", "Some Movie", "Some Movie", 2010)}, "2"},
		{"Split", 2016, []candidate{m("381288", "Split", "Split", 2017), m("358364", "Split", "Split", 2016)}, "381288"},
		{"Some Movie", 2016, []candidate{m("1", "Some Movie", "Some Movie", 2018), m("2", "Some Movie", "Some Movie", 2016)}, "2"},
		{"A Christmas No. 1", 2021, []candidate{m("878111", "A Christmas Number One", "A Christmas Number One", 2021), m("2", "Ten Hours for Christmas", "10 Horas para o Natal", 2021)}, "878111"},
		{"Mulan", 0, []candidate{m("10674", "Mulan", "Mulan", 1998), m("337401", "Mulan", "Mulan", 2020)}, "10674"},
		{"Doc", 2025, []candidate{m("10042", "Doc", "Doc", 2001), m("101048", "Doc", "Doc", 2020), m("255055", "Doc", "Doc", 2025), m("2430", "Doc Martin", "Doc Martin", 2004)}, "255055"},
		// Strenger als das Original: ohne passenden Titel oder mit fremdem Jahr gibt es keinen Treffer.
		{"Some Movie", 2020, []candidate{m("1", "A Different Movie", "A Different Movie", 2020), m("2", "Some Movie", "Some Movie", 1994)}, ""},
		{"  ", 2020, []candidate{m("1", "Some Movie", "Some Movie", 1994)}, ""},
		{"Mulan", 2020, nil, ""},
	} {
		got := ""
		if i := best(guess{name: c.name, year: c.year}, c.in); i >= 0 {
			got = c.in[i].id
		}
		if got != c.want {
			t.Errorf("%s (%d): %q, erwartet %q", c.name, c.year, got, c.want)
		}
	}
}

func TestTitleScore(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, title string
		year        bool
		want        int
	}{
		{"Amelie", "Amélie", false, scoreFold},
		{"Strassen von London", "Straßen von London", false, scoreFold},
		{"Tom und Jerry", "Tom & Jerry", false, scoreFold},
		{"Doctor Who", "Doctor Who (2005)", false, scoreFold},
		{"Maedchen in Uniform", "Mädchen in Uniform", false, scoreSquash},
		{"Rocky 2", "Rocky II", false, scorePart},
		{"Der Pate Teil 3", "Der Pate III", false, scorePart},
		{"Kill Bill 1", "Kill Bill: Vol. 1", false, scorePart},
		{"Matrix", "The Matrix", false, scoreArticle},
		{"Matrix, The", "The Matrix", false, scoreArticle},
		{"Iron Man 1", "Iron Man", false, scoreLead},
		{"Rocky 2", "Rocky III", true, 0},
		{"Rocky", "Rocky II", true, 0},
		{"Saw 10", "Saw", true, 0},
		{"Harry Potter 1", "Harry Potter und die Heiligtümer des Todes - Teil 1", false, 0},
		{"Wall", "Wall Street", true, 0},
		{"Alien", "Aliens", true, 0},
		{"I Robot", "I, Robot", false, scoreExact},
		{"X", "X-Men", true, 0},
		{"Es", "Es Kapitel 2", true, 0},
	} {
		if got := titleScore(c.name, c.title, c.year); got != c.want {
			t.Errorf("%q / %q: %d, erwartet %d", c.name, c.title, got, c.want)
		}
	}
}

func TestGuesses(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in     string
		series bool
		name   string
		year   int
	}{
		{"Fight.Club.1999.German.DL.1080p.BluRay.x264-GROUP", false, "Fight.Club", 1999},
		{"Der Herr der Ringe (2001) [tmdbid-120]", false, "Der Herr der Ringe", 2001},
		{"Oppenheimer.2023.2160p.UHD.BluRay.x265", false, "Oppenheimer", 2023},
		{"2001 A Space Odyssey (1968)", false, "2001 A Space Odyssey", 1968},
		{"1917 (2019)", false, "1917", 2019},
		{"Dark.S01E01.German.1080p.WEB.x264", true, "Dark", 0},
		{"Star Trek Discovery Staffel 2", true, "Star Trek Discovery", 0},
		{"Doctor Who (2005)", true, "Doctor Who", 2005},
		{"Die Verurteilten (The Shawshank Redemption)", false, "Die Verurteilten", 0},
		{"Naruto (2002-10-03)", false, "Naruto", 0},
		{"Rocky (2)", false, "Rocky (2)", 0},
	} {
		g := guesses(c.in, "", 0, c.series)
		if len(g) == 0 || g[0].name != c.name || g[0].year != c.year {
			t.Errorf("%s: %+v", c.in, g)
		}
	}
}
