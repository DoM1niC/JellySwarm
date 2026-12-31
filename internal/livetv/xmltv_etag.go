package livetv

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const etagPrefix = "xmltv-sha256-v1:"

// sameEtag meldet, ob sich an einer Sendung nichts geändert hat (MatchesStored). Prüfwerte anderer Art zählen nicht.
func sameEtag(incoming, stored string) bool {
	return strings.HasPrefix(incoming, etagPrefix) && strings.EqualFold(incoming, stored)
}

// etag ist XmlTvProgramEtag.TryCreate, leer bei unvollständigen Sendungen. Felder und Reihenfolge müssen genau stimmen, sonst schriebe das
// Original nach einem Wechsel alle Sendungen neu.
func etag(p *Program) string {
	if blank(p.ID) || blank(p.ChannelID) || p.Start.IsZero() || p.End.IsZero() || !p.End.After(p.Start) {
		return ""
	}
	var b strings.Builder
	text := func(name string, v *string) {
		if v == nil {
			b.WriteString(name + "|N|0|\n")
			return
		}
		fmt.Fprintf(&b, "%s|S|%d|%s\n", name, len(utf16.Encode([]rune(*v))), *v)
	}
	set := func(name, v string) { text(name, &v) }
	opt := func(name, v string) { text(name, dto.NonZero(v)) }
	flag := func(name string, v bool) { set(name, strconv.FormatBool(v)) }
	num := func(name string, v *int) {
		if v == nil {
			text(name, nil)
		} else {
			set(name, strconv.Itoa(*v))
		}
	}
	at := func(name string, t time.Time) { set(name, t.UTC().Format("2006-01-02T15:04:05.0000000Z")) }
	ids := func(name string, m map[string]string) {
		set(name+".Count", strconv.Itoa(len(m)))
		keys := slices.SortedFunc(maps.Keys(m), func(a, b string) int {
			return cmp.Or(strings.Compare(strings.ToUpper(a), strings.ToUpper(b)), strings.Compare(a, b))
		})
		for i, k := range keys {
			set(fmt.Sprintf("%s[%d].Key", name, i), k)
			set(fmt.Sprintf("%s[%d].Value", name, i), m[k])
		}
	}
	set("schema", "xmltv-programinfo-v1")
	set("Id", p.ID)
	set("ChannelId", p.ChannelID)
	text("Name", p.Name)
	opt("OfficialRating", p.OfficialRating)
	text("Overview", p.Overview)
	at("StartDate", p.Start)
	at("EndDate", p.End)
	set("Genres.Count", strconv.Itoa(len(p.Genres)))
	for i, g := range p.Genres {
		set(fmt.Sprintf("Genres[%d]", i), g)
	}
	for _, n := range []string{"OriginalAirDate", "IsHD", "Audio", "CommunityRating"} { // nennt der Leser nie
		text(n, nil)
	}
	flag("IsRepeat", p.IsRepeat)
	text("EpisodeTitle", p.EpisodeTitle)
	text("ImagePath", nil)
	opt("ImageUrl", p.ImageURL)
	opt("ThumbImageUrl", p.ThumbURL)
	text("LogoImageUrl", nil)
	opt("BackdropImageUrl", p.BackdropURL)
	flag("IsMovie", p.IsMovie)
	flag("IsSports", p.IsSports)
	flag("IsSeries", p.IsSeries)
	flag("IsLive", p.IsLive)
	flag("IsNews", p.IsNews)
	flag("IsKids", p.IsKids)
	flag("IsPremiere", p.IsPremiere)
	num("ProductionYear", p.ProductionYear)
	opt("SeriesId", p.SeriesID)
	opt("ShowId", p.ShowID)
	num("SeasonNumber", p.Season)
	num("EpisodeNumber", p.Episode)
	ids("ProviderIds", p.ProviderIDs)
	ids("SeriesProviderIds", p.SeriesProviderIDs)
	return fmt.Sprintf("%s%X", etagPrefix, sha256.Sum256([]byte(b.String())))
}
