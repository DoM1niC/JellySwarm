package api

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// ContractRoute ist ein Eintrag der API: Methode, Pfadmuster, Name des Handlers und Zugriffsregeln (alle müssen erfüllt sein).
type ContractRoute struct {
	Method, Path, Operation string
	Rules                   []string
}

// legacy sind Wege, die Jellyfin 12.4 weiter anbietet, aber nicht in seiner OpenAPI-Beschreibung nennt (HLS und die alten /Users/{userId}/…-Pfade).
var legacy = []ContractRoute{
	{"GET", "/Videos/{itemId}/live.m3u8", "GetLiveHlsStream", angemeldet},
	{"GET", "/Videos/{itemId}/master.m3u8", "GetMasterHlsVideoPlaylist", angemeldet},
	{"HEAD", "/Videos/{itemId}/master.m3u8", "GetMasterHlsVideoPlaylist", angemeldet},
	{"GET", "/Audio/{itemId}/master.m3u8", "GetMasterHlsAudioPlaylist", angemeldet},
	{"HEAD", "/Audio/{itemId}/master.m3u8", "GetMasterHlsAudioPlaylist", angemeldet},
	{"GET", "/Videos/{itemId}/main.m3u8", "GetVariantHlsVideoPlaylist", angemeldet},
	{"GET", "/Audio/{itemId}/main.m3u8", "GetVariantHlsAudioPlaylist", angemeldet},
	{"GET", "/Videos/{itemId}/hls1/{playlistId}/{segmentId}.{container}", "GetHlsVideoSegment", angemeldet},
	{"GET", "/Audio/{itemId}/hls1/{playlistId}/{segmentId}.{container}", "GetHlsAudioSegment", angemeldet},
	{"GET", "/Audio/{itemId}/hls/{segmentId}/stream.mp3", "GetHlsAudioSegmentLegacy", nil},
	{"GET", "/Audio/{itemId}/hls/{segmentId}/stream.aac", "GetHlsAudioSegmentLegacy", nil},
	{"GET", "/Videos/{itemId}/hls/{playlistId}/stream.m3u8", "GetHlsPlaylistLegacy", angemeldet},
	{"DELETE", "/Videos/ActiveEncodings", "StopEncodingProcess", angemeldet},
	{"GET", "/Videos/{itemId}/hls/{playlistId}/{segmentId}.{segmentContainer}", "GetHlsVideoSegmentLegacy", nil},
	{"POST", "/Users/{userId}/Images/{imageType}", "PostUserImage", angemeldet},
	{"POST", "/Users/{userId}/Images/{imageType}/{index}", "PostUserImage", angemeldet},
	{"DELETE", "/Users/{userId}/Images/{imageType}", "DeleteUserImage", angemeldet},
	{"DELETE", "/Users/{userId}/Images/{imageType}/{index}", "DeleteUserImage", angemeldet},
	{"GET", "/Users/{userId}/Images/{imageType}", "GetUserImage", nil},
	{"HEAD", "/Users/{userId}/Images/{imageType}", "GetUserImage", nil},
	{"GET", "/Users/{userId}/Images/{imageType}/{imageIndex}", "GetUserImage", nil},
	{"HEAD", "/Users/{userId}/Images/{imageType}/{imageIndex}", "GetUserImage", nil},
	{"GET", "/Artists/InstantMix", "GetInstantMixFromArtists2", angemeldet},
	{"GET", "/Users/{userId}/Items", "GetItems", angemeldet},
	{"GET", "/Users/{userId}/Items/Resume", "GetResumeItems", angemeldet},
	{"GET", "/Users/{userId}/Items/{itemId}/UserData", "GetItemUserData", angemeldet},
	{"POST", "/Users/{userId}/Items/{itemId}/UserData", "UpdateItemUserData", angemeldet},
	{"GET", "/LiveTv/Recordings/Series", "GetRecordingsSeries", []string{"LiveTvAccess"}},
	{"GET", "/LiveTv/Recordings/Groups", "GetRecordingGroups", []string{"LiveTvAccess"}},
	{"GET", "/MusicGenres", "GetMusicGenres", angemeldet},
	{"POST", "/Users/{userId}/PlayedItems/{itemId}", "MarkPlayedItem", angemeldet},
	{"DELETE", "/Users/{userId}/PlayedItems/{itemId}", "MarkUnplayedItem", angemeldet},
	{"POST", "/PlayingItems/{itemId}", "OnPlaybackStart", angemeldet},
	{"POST", "/Users/{userId}/PlayingItems/{itemId}", "OnPlaybackStart", angemeldet},
	{"POST", "/PlayingItems/{itemId}/Progress", "OnPlaybackProgress", angemeldet},
	{"POST", "/Users/{userId}/PlayingItems/{itemId}/Progress", "OnPlaybackProgress", angemeldet},
	{"DELETE", "/PlayingItems/{itemId}", "OnPlaybackStopped", angemeldet},
	{"DELETE", "/Users/{userId}/PlayingItems/{itemId}", "OnPlaybackStopped", angemeldet},
	{"GET", "/Users/{userId}/Suggestions", "GetSuggestions", angemeldet},
	{"POST", "/Users/{userId}/Authenticate", "AuthenticateUser", nil},
	{"POST", "/Users/{userId}/Password", "UpdateUserPassword", angemeldet},
	{"POST", "/Users/{userId}", "UpdateUser", angemeldet},
	{"POST", "/Users/{userId}/Configuration", "UpdateUserConfiguration", angemeldet},
	{"GET", "/Users/{userId}/Items/{itemId}", "GetItem", angemeldet},
	{"GET", "/Users/{userId}/Items/Root", "GetRootFolder", angemeldet},
	{"GET", "/Users/{userId}/Items/{itemId}/Intros", "GetIntros", angemeldet},
	{"POST", "/Users/{userId}/FavoriteItems/{itemId}", "MarkFavoriteItem", angemeldet},
	{"DELETE", "/Users/{userId}/FavoriteItems/{itemId}", "UnmarkFavoriteItem", angemeldet},
	{"DELETE", "/Users/{userId}/Items/{itemId}/Rating", "DeleteUserItemRating", angemeldet},
	{"POST", "/Users/{userId}/Items/{itemId}/Rating", "UpdateUserItemRating", angemeldet},
	{"GET", "/Users/{userId}/Items/{itemId}/LocalTrailers", "GetLocalTrailers", angemeldet},
	{"GET", "/Users/{userId}/Items/{itemId}/SpecialFeatures", "GetSpecialFeatures", angemeldet},
	{"GET", "/Users/{userId}/Items/Latest", "GetLatestMedia", angemeldet},
	{"GET", "/Users/{userId}/Views", "GetUserViews", angemeldet},
	{"GET", "/Users/{userId}/GroupingOptions", "GetGroupingOptions", angemeldet},
}

var angemeldet = []string{"DefaultAuthorization"}

type route struct {
	ContractRoute
	names  []string // Namen der Platzhalter in Reihenfolge, klein geschrieben
	handle Handler
}

type mixed struct {
	muster string
	re     *regexp.Regexp
	next   *node
}

// node ist ein Pfadabschnitt. Wie in ASP.NET gewinnt fester Text vor gemischten Abschnitten vor reinen Platzhaltern.
type node struct {
	fest    map[string]*node
	mixed   []*mixed
	param   *node
	methods map[string]*route
}

var platzhalter = regexp.MustCompile(`\{[^}]+\}`)

func (n *node) add(r *route) error {
	for _, teil := range strings.Split(strings.Trim(r.Path, "/"), "/") {
		namen := platzhalter.FindAllString(teil, -1)
		for _, p := range namen {
			r.names = append(r.names, strings.ToLower(strings.Trim(p, "{}")))
		}
		switch {
		case len(namen) == 0:
			k := strings.ToLower(teil)
			if n.fest == nil {
				n.fest = map[string]*node{}
			}
			if n.fest[k] == nil {
				n.fest[k] = &node{}
			}
			n = n.fest[k]
		case namen[0] == teil:
			if n.param == nil {
				n.param = &node{}
			}
			n = n.param
		default:
			muster := `(?is)^` + strings.ToLower(platzhalter.ReplaceAllLiteralString(regexp.QuoteMeta(platzhalter.ReplaceAllString(teil, "\x00")), "")) + `$`
			muster = strings.ReplaceAll(muster, "\x00", `(.+)`)
			i := slices.IndexFunc(n.mixed, func(m *mixed) bool { return m.muster == muster })
			if i < 0 {
				re, err := regexp.Compile(muster)
				if err != nil {
					return err
				}
				i = len(n.mixed)
				n.mixed = append(n.mixed, &mixed{muster, re, &node{}})
			}
			n = n.mixed[i].next
		}
	}
	if n.methods == nil {
		n.methods = map[string]*route{}
	}
	if n.methods[r.Method] != nil {
		return fmt.Errorf("Pfad doppelt: %s %s", r.Method, r.Path)
	}
	n.methods[r.Method] = r
	return nil
}

// find liefert den Knoten zum Pfad und die Werte der Platzhalter. Mit methode zählen wie in ASP.NET nur Wege, die sie anbieten:
// GET /System/Configuration/branding geht an {key}, obwohl es /Branding für POST gibt.
func (n *node) find(teile []string, werte []string, methode string) (*node, []string) {
	if len(teile) == 0 {
		if n.methods == nil || methode != "" && n.methods[methode] == nil {
			return nil, nil
		}
		return n, werte
	}
	t, rest := teile[0], teile[1:]
	if f := n.fest[strings.ToLower(t)]; f != nil {
		if g, w := f.find(rest, werte, methode); g != nil {
			return g, w
		}
	}
	for _, m := range n.mixed {
		if x := m.re.FindStringSubmatch(t); x != nil {
			if g, w := m.next.find(rest, append(werte[:len(werte):len(werte)], x[1:]...), methode); g != nil {
				return g, w
			}
		}
	}
	if n.param != nil && t != "" {
		return n.param.find(rest, append(werte[:len(werte):len(werte)], t), methode)
	}
	return nil, nil
}

// lookup sucht den Weg zu einer Anfrage. Ohne passenden Pfad ist der Status 404, bei falscher Methode 405.
func (n *node) lookup(methode, escaped string) (*route, map[string]string, int) {
	pfad := strings.TrimSuffix(strings.TrimPrefix(escaped, "/"), "/")
	teile := strings.Split(pfad, "/")
	if len(teile) > 32 {
		return nil, nil, http.StatusNotFound
	}
	for i, t := range teile {
		u, err := url.PathUnescape(t)
		if err != nil {
			return nil, nil, http.StatusNotFound
		}
		teile[i] = u
	}
	g, werte := n.find(teile, nil, methode)
	if g == nil {
		if g, _ = n.find(teile, nil, ""); g != nil {
			return nil, nil, http.StatusMethodNotAllowed
		}
		return nil, nil, http.StatusNotFound
	}
	r := g.methods[methode]
	m := make(map[string]string, len(werte))
	for i, w := range werte {
		m[r.names[i]] = w
	}
	return r, m, http.StatusOK
}
