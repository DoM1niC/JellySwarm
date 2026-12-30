package localize

import (
	"cmp"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// ParentalRatings sind die in einem Land wählbaren Altersfreigaben, ergänzt um die Stufen, die überall vorkommen.
func ParentalRatings(country string) []dto.ParentalRating {
	var l []dto.ParentalRating
	neu := func(name string, s *dto.ParentalRatingScore) {
		p := dto.ParentalRating{Name: name, RatingScore: s}
		if s != nil {
			p.Value = dto.P(s.Score)
		}
		l = append(l, p)
	}
	if s := loadRatings().land(country); s != nil {
		for _, r := range s.l {
			neu(r.name, r.score)
		}
	}
	hat := func(f func(int) bool) bool {
		return slices.ContainsFunc(l, func(p dto.ParentalRating) bool { return p.RatingScore != nil && f(p.RatingScore.Score) })
	}
	neu("Unrated", nil)
	for _, x := range []struct {
		name  string
		stufe int
	}{{"Approved", 0}, {"10", 10}, {"13", 13}, {"14", 14}, {"21", 21}, {"XXX", 1000}, {"Banned", 1001}} {
		if !hat(func(n int) bool { return n == x.stufe || x.stufe == 21 && n >= 21 }) {
			neu(x.name, &dto.ParentalRatingScore{Score: x.stufe})
		}
	}
	slices.SortStableFunc(l, func(a, b dto.ParentalRating) int { // ohne Freigabe zuerst
		x, y := a.RatingScore, b.RatingScore
		if x == nil || y == nil {
			return cmp.Compare(btoi(x != nil), btoi(y != nil))
		}
		return cmp.Or(cmp.Compare(x.Score, y.Score), cmp.Compare(btoi(x.SubScore != nil), btoi(y.SubScore != nil)), cmp.Compare(dto.V(x.SubScore), dto.V(y.SubScore)))
	})
	return l
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

var unrated = []string{"n/a", "unrated", "not rated", "nr"}

func isUnrated(r string) bool {
	r = strings.TrimSpace(r)
	return slices.ContainsFunc(unrated, func(u string) bool { return strings.EqualFold(u, r) })
}

// parseScore liest „16“, „18+“ und das französische „-12“ (nicht unter 12 Jahren), nie als negative Zahl.
func parseScore(r string) (int, bool) {
	r = strings.TrimSpace(strings.TrimRight(strings.TrimLeft(strings.TrimSpace(r), "-"), "+"))
	n, err := strconv.ParseInt(r, 10, 32)
	return int(n), err == nil
}

var rated = regexp.MustCompile(`(?i)Rated :|Rated:|Rated `)

// RatingScore ist GetRatingScore: die Stufe einer Altersfreigabe („FSK-16“, „US:PG-13“, „DE:18 / DE:ab 18“); nil heißt ohne Freigabe.
// country ist das Land des Eintrags, ersatzweise das des Servers (MetadataCountryCode).
func RatingScore(rating, country string) *dto.ParentalRatingScore {
	if rating == "" || isUnrated(rating) { // vor dem Zerlegen, denn „n/a“ enthält selbst einen Schrägstrich
		return nil
	}
	// Einige Länder haben Schrägstriche in ihren Angaben („M/12“); deshalb gilt der Wert zuerst als Ganzes.
	if s := single(rating, country, true); s != nil {
		return s
	}
	var teile []string
	for t := range strings.SplitSeq(rating, "/") {
		if t = strings.TrimSpace(t); t != "" {
			teile = append(teile, t)
		}
	}
	if len(teile) == 1 {
		return nil
	}
	unbekannt := false
	for _, t := range teile {
		if isUnrated(t) {
			continue
		}
		if s := single(t, country, false); s != nil {
			return s
		}
		unbekannt = true
	}
	if unbekannt {
		slog.Warn("Keine der Altersfreigaben ist bekannt, gilt als ohne Freigabe", "angabe", rating)
	}
	return nil
}

func single(rating, country string, melden bool) *dto.ParentalRatingScore {
	if n, ok := parseScore(rating); ok {
		return &dto.ParentalRatingScore{Score: n}
	}
	rating = strings.TrimSpace(rated.ReplaceAllLiteralString(rating, ""))
	alle := loadRatings()
	land := alle.land(country)
	if r := land.find(rating); r != nil {
		return clone(r.score)
	}
	if n := len(country); land != nil && len(rating) > n && strings.EqualFold(rating[:n], country) && (rating[n] == '-' || rating[n] == ':') {
		if r := land.find(strings.TrimSpace(rating[n+1:])); r != nil {
			return clone(r.score)
		}
	}
	if r := alle.land("us").find(rating); r != nil {
		return clone(r.score)
	}
	for _, s := range alle.l {
		if r := s.find(rating); r != nil {
			return clone(r.score)
		}
	}
	// Ein Schrägstrich steht für eine Liste; die zerlegt RatingScore.
	if !strings.Contains(rating, "/") {
		for _, t := range []string{":", "-"} {
			if s, ok := prefixed(rating, t, country, melden); ok {
				return s
			}
		}
	}
	return nil
}

func clone(s *dto.ParentalRatingScore) *dto.ParentalRatingScore {
	if s == nil {
		return nil
	}
	k := *s
	return &k
}

// prefixed wertet „US:PG-13“, „Germany: FSK-18“ und „DE-FSK-18“ aus; ok ist wahr, wenn das Ergebnis feststeht.
func prefixed(rating, trenner, country string, melden bool) (s *dto.ParentalRatingScore, ok bool) {
	i, j := strings.Index(rating, trenner), strings.LastIndex(rating, trenner)
	if i < 0 {
		return nil, false
	}
	land, wert := strings.TrimSpace(rating[:i]), strings.TrimSpace(rating[j+1:])
	if wert == "" {
		return nil, false
	}
	sys := loadRatings().land(land)
	if sys == nil {
		c := Culture(land)
		if c != nil {
			country = c.TwoLetterISOLanguageName
			sys = loadRatings().land(country)
		}
	}
	if sys == nil {
		return RatingScore(wert, country), true
	}
	if r := sys.find(wert); r != nil {
		return clone(r.score), true
	}
	if n, ok := parseScore(wert); ok {
		return &dto.ParentalRatingScore{Score: n}, true
	}
	if melden && !isUnrated(wert) {
		slog.Warn("Altersfreigabe ist im Land nicht bekannt, gilt als ohne Freigabe", "angabe", rating, "land", sys.land)
	}
	return nil, true
}
