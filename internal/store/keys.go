package store

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// SortRules sind die Einstellungen SortReplaceCharacters, SortRemoveCharacters und SortRemoveWords.
type SortRules struct {
	Replace, Remove, Words []string
}

// DefaultSortRules sind die Vorgaben des Originals.
var DefaultSortRules = SortRules{
	Replace: []string{".", "+", "%"},
	Remove:  []string{",", "&", "-", "{", "}", "'"},
	Words:   []string{"the", "a", "an"},
}

// Clean ist BaseItem.GetSortName.
func (r SortRules) Clean(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	for _, w := range r.Words {
		s = strings.TrimPrefix(s, w+" ")
		s = strings.ReplaceAll(s, " "+w+" ", " ")
		s = strings.TrimSuffix(s, " "+w)
	}
	for _, c := range r.Remove {
		if c != "" {
			s = strings.ReplaceAll(s, c, "")
		}
	}
	for _, c := range r.Replace {
		if c != "" {
			s = strings.ReplaceAll(s, c, " ")
		}
	}
	return padDigits(s)
}

// padDigits ist ModifySortChunks: Zahlen werden auf zehn Stellen aufgefüllt, damit 2 vor 10 steht.
func padDigits(s string) string {
	var b strings.Builder
	r := []rune(s)
	for i := 0; i < len(r); {
		j := i
		digit := unicode.IsDigit(r[i])
		for j < len(r) && unicode.IsDigit(r[j]) == digit {
			j++
		}
		if digit && j-i < 10 {
			b.WriteString(strings.Repeat("0", 10-(j-i)))
		}
		b.WriteString(string(r[i:j]))
		i = j
	}
	n := RemoveDiacritics(b.String())
	if strings.IndexFunc(n, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 {
		return transliterate(n)
	}
	return n
}

// SortNameOf berechnet den Sortiernamen eines Eintrags wie die Klassen des Originals.
func (r SortRules) SortNameOf(i *Item) string {
	clean := func(n string) string {
		if i.Kind == dto.BaseItemKindPerson {
			return strings.TrimLeftFunc(n, unicode.IsSpace)
		}
		return r.Clean(n)
	}
	if i.ForcedSortName != "" {
		return clean(i.ForcedSortName)
	}
	num := func(f string, n *int) string {
		if n == nil {
			return ""
		}
		return fmt.Sprintf(f, *n)
	}
	switch i.Kind {
	case dto.BaseItemKindSeason:
		if i.IndexNumber != nil {
			return num("%04d", i.IndexNumber)
		}
		return i.Name
	case dto.BaseItemKindEpisode:
		return num("%03d - ", i.ParentIndexNumber) + num("%04d - ", i.IndexNumber) + i.Name
	case dto.BaseItemKindAudio, dto.BaseItemKindAudioBook:
		return num("%04d - ", i.ParentIndexNumber) + num("%04d - ", i.IndexNumber) + i.Name
	case dto.BaseItemKindLiveTvChannel:
		if n, err := strconv.ParseFloat(strings.TrimSpace(i.Data.Number), 64); err == nil {
			return fmt.Sprintf("%016.5f-", n) + i.Name
		}
		return i.Data.Number + "-" + i.Name
	}
	return clean(i.Name)
}

// UserDataKeys sind die Schlüssel, unter denen Wiedergabestände gespeichert werden; der erste gilt.
// Bei Folgen und Staffeln wird die Serie gebraucht.
func UserDataKeys(i, series *Item) []string {
	id := i.ID.Dashed()
	byName := func(prefix string) []string { return []string{prefix + RemoveDiacritics(i.Name), id} }
	prepend := func(l []string, k string) []string {
		if k == "" {
			return l
		}
		return append([]string{k}, l...)
	}
	l := []string{id}
	switch i.Kind {
	case dto.BaseItemKindSeries:
		l = prepend(l, i.Provider("Imdb"))
		l = prepend(l, i.Provider("Tvdb"))
		return prepend(l, i.Provider("Custom"))
	case dto.BaseItemKindSeason:
		if series == nil {
			return l
		}
		var r []string
		for _, k := range UserDataKeys(series, nil) {
			r = append(r, fmt.Sprintf("%s%03d", k, dto.V(i.IndexNumber)))
		}
		return append(r, l...)
	case dto.BaseItemKindEpisode:
		if series == nil || i.ParentIndexNumber == nil || i.IndexNumber == nil {
			return l
		}
		sk := UserDataKeys(series, nil)
		if len(sk) > 1 {
			sk = sk[:len(sk)-1]
		}
		var r []string
		for _, k := range sk {
			r = append(r, fmt.Sprintf("%s%03d%03d", k, *i.ParentIndexNumber, *i.IndexNumber))
		}
		return append(r, l...)
	case dto.BaseItemKindMovie, dto.BaseItemKindVideo, dto.BaseItemKindTrailer, dto.BaseItemKindMusicVideo:
		if i.ExtraType == nil {
			l = prepend(l, i.Provider("Imdb"))
			return prepend(l, i.Provider("Tmdb"))
		}
		suffix := "-" + strings.ToLower(string(*i.ExtraType))
		if i.RunTimeTicks != nil {
			suffix += fmt.Sprintf("-%d", *i.RunTimeTicks)
		}
		for _, p := range []string{"Tmdb", "Imdb"} {
			if k := i.Provider(p); k != "" {
				l = prepend(l, k+suffix)
			}
		}
		return l
	case dto.BaseItemKindPerson, dto.BaseItemKindGenre, dto.BaseItemKindStudio, dto.BaseItemKindMusicGenre:
		return byName(string(i.Kind) + "-")
	case dto.BaseItemKindYear:
		return []string{"Year-" + i.Name, id}
	case dto.BaseItemKindMusicArtist:
		l = byName("Artist-")
		if k := i.Provider("MusicBrainzArtist"); k != "" {
			l = prepend(l, "Artist-Musicbrainz-"+k)
		}
		return l
	case dto.BaseItemKindMusicAlbum:
		if a := first(i.AlbumArtists, i.Artists); a != "" {
			l = prepend(l, a+"-"+i.Name)
		}
		if k := i.Provider("MusicBrainzAlbum"); k != "" {
			l = prepend(l, "MusicAlbum-Musicbrainz-"+k)
		}
		if k := i.Provider("MusicBrainzReleaseGroup"); k != "" {
			l = prepend(l, "MusicAlbum-MusicBrainzReleaseGroup-"+k)
		}
		return l
	case dto.BaseItemKindAudio, dto.BaseItemKindAudioBook:
		k := ""
		if i.IndexNumber != nil {
			k = fmt.Sprintf("%04d", *i.IndexNumber)
		}
		if i.ParentIndexNumber != nil {
			k = fmt.Sprintf("%04d-", *i.ParentIndexNumber) + k
		}
		k += i.Name
		if i.Album != "" {
			k = i.Album + "-" + k
		}
		if a := first(i.AlbumArtists); a != "" {
			k = a + "-" + k
		}
		return prepend(l, k)
	case dto.BaseItemKindLiveTvProgram:
		if !i.IsSeries {
			return prepend(prepend(l, i.Provider("Imdb")), i.Provider("Tmdb"))
		}
		if i.EpisodeTitle != "" {
			return prepend(l, "Program-"+i.Name+i.EpisodeTitle)
		}
	}
	return l
}

func first(lists ...[]string) string {
	for _, l := range lists {
		if len(l) > 0 {
			return l[0]
		}
	}
	return ""
}

// PresentationKey fasst Einträge zusammen, die als einer angezeigt werden. language und libraries gelten nur für
// Serien (Einstellung „Serien automatisch zusammenfassen“); libraries leer = nicht zusammenfassen.
func PresentationKey(i, series *Item, group bool, language string, libraries []string) string {
	switch i.Kind {
	case dto.BaseItemKindSeries:
		if group {
			k := ""
			if keys := UserDataKeys(i, nil); len(keys) > 1 {
				k = keys[0]
			} else if i.Name != "" {
				k = "series-" + strings.ToLower(i.Name)
			}
			if k != "" {
				if language != "" {
					k += "-" + language
				}
				return strings.Join(append([]string{k}, libraries...), "-")
			}
		}
	case dto.BaseItemKindSeason:
		if i.IndexNumber != nil && series != nil {
			return fmt.Sprintf("%s-%03d", series.PresentationUniqueKey, *i.IndexNumber)
		}
	case dto.BaseItemKindPerson, dto.BaseItemKindGenre, dto.BaseItemKindStudio, dto.BaseItemKindMusicGenre:
		return UserDataKeys(i, nil)[0]
	case dto.BaseItemKindMusicArtist:
		return "Artist-" + RemoveDiacritics(i.Name)
	}
	if i.IsVideo() && !i.PrimaryVersionID.IsEmpty() {
		return i.PrimaryVersionID.String()
	}
	return i.ID.String()
}

// UnratedTypeOf ist GetBlockUnratedType.
func UnratedTypeOf(i *Item) dto.UnratedItem {
	switch i.Kind {
	case dto.BaseItemKindMovie, dto.BaseItemKindBoxSet:
		return dto.UnratedItemMovie
	case dto.BaseItemKindSeries, dto.BaseItemKindSeason, dto.BaseItemKindEpisode:
		return dto.UnratedItemSeries
	case dto.BaseItemKindTrailer:
		return dto.UnratedItemTrailer
	case dto.BaseItemKindMusicVideo, dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicArtist, dto.BaseItemKindAudio:
		return dto.UnratedItemMusic
	case dto.BaseItemKindBook, dto.BaseItemKindAudioBook:
		return dto.UnratedItemBook
	case dto.BaseItemKindLiveTvChannel:
		return dto.UnratedItemLiveTvChannel
	case dto.BaseItemKindLiveTvProgram:
		return dto.UnratedItemLiveTvProgram
	}
	if !i.ChannelID.IsEmpty() {
		return dto.UnratedItemChannelContent
	}
	return dto.UnratedItemOther
}
