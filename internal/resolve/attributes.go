package resolve

import (
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// AttributeValue liest eine Angabe wie [tmdbid=603] oder {imdb-tt0133093} aus einem Namen. Für imdbid genügt auch die
// bloße Nummer (tt0133093) irgendwo im Text.
func AttributeValue(s, attribute string) string {
	find, short := strings.ToLower(attribute), false
	switch find {
	case "tmdbid", "tvdbid", "imdbid": // auch ohne „id“
		find, short = find[:4], true
	}
	for rest := s; ; {
		i := indexASCII(rest, find)
		if i < 0 {
			break
		}
		text, end := rest, i+len(find)
		rest = rest[end:]
		if i == 0 {
			continue
		}
		var closer byte
		switch text[i-1] {
		case '[':
			closer = ']'
		case '(':
			closer = ')'
		case '{':
			closer = '}'
		default:
			continue
		}
		if short && end+1 < len(text) && text[end]|0x20 == 'i' && text[end+1]|0x20 == 'd' {
			end += 2
		}
		if end+2 >= len(text) || text[end] != '=' && text[end] != '-' {
			continue
		}
		if n := strings.IndexByte(text[end:], closer); n > 1 {
			if v := strings.TrimSpace(text[end+1 : end+n]); v != "" {
				return v
			}
		}
	}
	if find == "imdb" {
		return findIMDb(s)
	}
	return ""
}

// indexASCII sucht das klein geschriebene sub ohne Rücksicht auf Groß- und Kleinschreibung.
func indexASCII(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(sub)], sub) {
			return i
		}
	}
	return -1
}

func findIMDb(s string) string { // tt und 7 bis 8 Ziffern
	for {
		i := strings.Index(s, "tt")
		if i < 0 {
			return ""
		}
		s = s[i:]
		n := 2
		for n < len(s) && n < 10 && s[n] >= '0' && s[n] <= '9' {
			n++
		}
		if n >= 9 {
			return s[:n]
		}
		s = s[n:]
	}
}

var (
	movieIDs   = [][2]string{{"Tmdb", "tmdbid"}, {"Tvdb", "tvdbid"}}
	episodeIDs = [][2]string{{"Imdb", "imdbid"}, {"Tvdb", "tvdbid"}, {"TvMaze", "tvmazeid"}, {"Tmdb", "tmdbid"}}
	seasonIDs  = [][2]string{{"Tvdb", "tvdbid"}, {"TvMaze", "tvmazeid"}, {"Tmdb", "tmdbid"}, {"AniDB", "anidbid"}, {"AniList", "anilistid"}, {"AniSearch", "anisearchid"}}
	seriesIDs  = append([][2]string{{"Imdb", "imdbid"}}, seasonIDs...)
	boxSetIDs  = [][2]string{{"Tmdb", "tmdbid"}}
)

// setProviders übernimmt die Angaben aus dem ersten Namen, der sie nennt.
func setProviders(it *store.Item, ids [][2]string, names ...string) {
	for _, id := range ids {
		for _, name := range names {
			if v := AttributeValue(name, id[1]); v != "" {
				if local.ValidProviderID(id[0], v) {
					it.SetProvider(id[0], v)
				}
				break
			}
		}
	}
}
