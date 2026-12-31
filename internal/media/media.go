// Package media beschreibt abspielbare Quellen eines Eintrags (MediaSourceManager.GetStaticMediaSources und BaseItem.GetVersionInfo des Originals).
package media

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/stream"
)

// Service liefert Quellen.
type Service struct {
	Config *config.Manager
	Store  *store.Store
}

// New legt den Dienst an.
func New(c *config.Manager, s *store.Store) *Service { return &Service{Config: c, Store: s} }

// Playable meldet, ob ein Eintrag Quellen hat (IHasMediaSources).
func Playable(i *store.Item) bool {
	return i.IsVideo() || i.IsAudio() || i.Is(dto.BaseItemKindTvChannel, dto.BaseItemKindLiveTvChannel)
}

// Sources liefert die Quellen eines Eintrags: die Datei selbst und alle weiteren Versionen, die beste zuerst. Mit u gelten dessen Rechte und Spurwahl.
func (m *Service) Sources(ctx context.Context, i *store.Item, u *store.User) ([]dto.MediaSourceInfo, error) {
	l, err := m.SourcesOf(ctx, []*store.Item{i}, u)
	return l[i.ID], err
}

// SourcesOf ist Sources für viele Einträge auf einmal.
func (m *Service) SourcesOf(ctx context.Context, items []*store.Item, u *store.User) (map[dto.ID][]dto.MediaSourceInfo, error) {
	erg := make(map[dto.ID][]dto.MediaSourceInfo, len(items))
	items = slices.DeleteFunc(slices.Clone(items), func(i *store.Item) bool {
		if i.Kind == dto.BaseItemKindLiveTvChannel {
			erg[i.ID] = []dto.MediaSourceInfo{m.channel(i, u)}
		}
		return i.Kind == dto.BaseItemKindLiveTvChannel || !Playable(i)
	})
	if len(items) == 0 {
		return erg, nil
	}
	versionen, err := m.Store.Versions(ctx, items)
	if err != nil {
		return nil, err
	}
	var ids []dto.ID
	var alle []*store.Item
	gesehen := map[dto.ID]bool{}
	for _, i := range items {
		for _, v := range versionen[i.ID] {
			if !gesehen[v.Item.ID] {
				gesehen[v.Item.ID] = true
				ids, alle = append(ids, v.Item.ID), append(alle, v.Item)
			}
		}
	}
	spuren, err := m.Streams(ctx, ids...)
	if err != nil {
		return nil, err
	}
	anhaenge, err := m.Store.AttachmentsOf(ctx, ids...)
	if err != nil {
		return nil, err
	}
	abschnitte, err := m.Store.WithSegments(ctx, ids...)
	if err != nil {
		return nil, err
	}
	var stand map[dto.ID]*store.UserData
	sprache := map[dto.ID]string{}
	if u != nil {
		if stand, err = m.Store.UserDataFor(ctx, u.ID, alle); err != nil {
			return nil, err
		}
		if strings.EqualFold(u.Config.AudioLanguagePreference, "OriginalLanguage") {
			if sprache, err = m.originalLanguages(ctx, items); err != nil {
				return nil, err
			}
		}
	}
	for _, i := range items {
		alleV := versionen[i.ID]
		praefix := commonPrefix(alleV)
		var l []dto.MediaSourceInfo
		sichtbar, err := m.Store.VisibleVersions(ctx, u, alleV)
		if err != nil {
			return nil, err
		}
		for _, v := range sichtbar {
			src := m.source(i, v, praefix, slices.ContainsFunc(alleV[1:], func(x store.Version) bool { return !x.Grouped }))
			// Jede Quelle bekommt eigene Spuren, weil der Aufrufer sie verändert.
			src.MediaStreams, src.MediaAttachments = slices.Clone(spuren[v.Item.ID]), slices.Clone(anhaenge[v.Item.ID])
			if src.MediaStreams == nil {
				src.MediaStreams = []dto.MediaStream{}
			}
			if src.MediaAttachments == nil {
				src.MediaAttachments = []dto.MediaAttachment{}
			}
			src.HasSegments = src.Protocol == dto.MediaProtocolFile && abschnitte[v.Item.ID]
			inferBitrate(&src)
			if u != nil {
				m.forUser(&src, i, u, stand[i.ID], sprache[i.ID])
			}
			l = append(l, src)
		}
		sortSources(l, i.ID)
		if u != nil && i.IsVideo() && i.PrimaryVersionID.IsEmpty() && len(l) > 1 {
			// Eine angefangene andere Version kommt nach vorn, damit sie fortgesetzt wird.
			sortiert := make([]store.Version, 0, len(l))
			for _, src := range l {
				k := slices.IndexFunc(sichtbar, func(v store.Version) bool { return v.Item.ID.String() == src.Id })
				sortiert = append(sortiert, sichtbar[k])
			}
			if n := store.MostRecentlyPlayed(sortiert, stand, func(d *store.UserData) bool { return d.PlaybackPositionTicks > 0 }); n > 0 {
				src := l[n]
				l = append([]dto.MediaSourceInfo{src}, slices.Delete(l, n, n+1)...)
			}
		}
		erg[i.ID] = l
	}
	return erg, nil
}

// channel ist der Platzhalter für einen Sender; woher er kommt, sagt erst die Wiedergabe.
func (m *Service) channel(i *store.Item, u *store.User) dto.MediaSourceInfo {
	var s dto.MediaSourceInfo
	s.SetDefaults()
	s.Id, s.Name, s.Protocol, s.Type, s.RunTimeTicks, s.IsInfiniteStream = i.ID.String(), i.Name, dto.MediaProtocolFile, dto.MediaSourceTypePlaceholder, i.RunTimeTicks, i.RunTimeTicks == nil
	s.MediaStreams, s.MediaAttachments = []dto.MediaStream{}, []dto.MediaAttachment{}
	if u != nil {
		m.forUser(&s, i, u, nil, "")
	}
	return s
}

// originalLanguages: Folgen und Staffeln ohne eigene Angabe erben die Originalsprache der Serie.
func (m *Service) originalLanguages(ctx context.Context, items []*store.Item) (map[dto.ID]string, error) {
	r := map[dto.ID]string{}
	var serien []dto.ID
	for _, i := range items {
		r[i.ID] = i.OriginalLanguage
		if i.OriginalLanguage == "" && i.Is(dto.BaseItemKindEpisode, dto.BaseItemKindSeason) && !i.SeriesID.IsEmpty() && !slices.Contains(serien, i.SeriesID) {
			serien = append(serien, i.SeriesID)
		}
	}
	l, err := m.Store.Items(ctx, serien, store.Load{})
	for _, s := range l {
		for _, i := range items {
			if i.SeriesID == s.ID && r[i.ID] == "" {
				r[i.ID] = s.OriginalLanguage
			}
		}
	}
	return r, err
}

// Streams liest die Spuren mehrerer Einträge mit allen abgeleiteten Angaben (Anzeigename, HDR-Art …).
func (m *Service) Streams(ctx context.Context, ids ...dto.ID) (map[dto.ID][]dto.MediaStream, error) {
	l, err := m.Store.Streams(ctx, ids...)
	if err != nil {
		return nil, err
	}
	t := Texts(m.Config.Server().UICulture)
	for _, s := range l {
		for i := range s {
			if k, ok := localize.ISO6392T(s[i].Language); ok {
				s[i].Language = k
			}
		}
		probe.FinishAll(s, t)
	}
	return l, nil
}

// Texts sind die Wörter für Spurnamen in einer Sprache.
func Texts(culture string) probe.Texts {
	t := func(k string) string { return localize.Text(k, culture) }
	return probe.Texts{
		Default: t("Default"), External: t("External"), Forced: t("Forced"), HearingImpaired: t("HearingImpaired"), Original: t("Original"),
		Undefined: t("Undefined"), ChapterNameValue: t("ChapterNameValue"), Language: localize.LanguageName,
	}
}

// languages ist NormalizeLanguage: alle dreibuchstabigen Kürzel einer Sprache.
func languages(s string) []string {
	if k := localize.Culture(s); k != nil {
		if strings.Contains(k.Name, "-") {
			return []string{k.Name}
		}
		return k.ThreeLetterISOLanguageNames
	}
	return []string{s}
}

// Protocol ist GetPathProtocol.
func Protocol(path string) dto.MediaProtocol {
	for _, p := range []struct {
		praefix string
		wert    dto.MediaProtocol
	}{{"rtsp", dto.MediaProtocolRtsp}, {"rtmp", dto.MediaProtocolRtmp}, {"http", dto.MediaProtocolHttp}, {"rtp", dto.MediaProtocolRtp}, {"ftp", dto.MediaProtocolFtp}, {"udp", dto.MediaProtocolUdp}} {
		if len(path) >= len(p.praefix) && strings.EqualFold(path[:len(p.praefix)], p.praefix) {
			return p.wert
		}
	}
	if !IsFile(path) {
		return dto.MediaProtocolHttp
	}
	return dto.MediaProtocolFile
}

// IsFile ist IsPathFile: alles, was keine Netzadresse ist.
func IsFile(path string) bool {
	return !strings.Contains(path, "://") || len(path) >= 7 && strings.EqualFold(path[:7], "file://")
}

// MapPath wendet die Pfadersetzungen aus den Einstellungen an (GetPathAfterNetworkSubstitution).
func (m *Service) MapPath(path string) string {
	for _, r := range m.Config.Server().PathSubstitutions {
		if neu, ok := replaceSubPath(path, r.From, r.To); ok {
			return neu
		}
	}
	return path
}

func replaceSubPath(path, von, nach string) (string, bool) {
	if path == "" || von == "" || nach == "" || len(von) > len(path) {
		return "", false
	}
	trenner := byte('/')
	if !strings.Contains(von, "/") && strings.Contains(von, `\`) {
		trenner = '\\'
	}
	norm := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r == '/' || r == '\\' {
				return rune(trenner)
			}
			return r
		}, s)
	}
	von, path = norm(von), norm(path)
	if !strings.EqualFold(path[:len(von)], von) {
		return "", false
	}
	amEnde := von[len(von)-1] == trenner
	if len(path) > len(von) && !amEnde && path[len(von)] != trenner {
		return "", false
	}
	ab := len(von)
	if amEnde {
		ab--
	}
	// Der Trenner des Ziels richtet sich nach dem Ziel selbst.
	if strings.Contains(nach, "/") {
		trenner = '/'
	} else if strings.Contains(nach, `\`) {
		trenner = '\\'
	}
	return strings.TrimRight(nach, string(trenner)) + norm(path[ab:]), true
}

func (m *Service) source(self *store.Item, v store.Version, praefix string, lokale bool) dto.MediaSourceInfo {
	i := v.Item
	var s dto.MediaSourceInfo
	s.SetDefaults()
	s.Id, s.Name = i.ID.String(), sourceName(self, i, praefix, lokale)
	s.Protocol, s.Path = dto.MediaProtocolFile, i.Path
	if i.Path != "" {
		s.Protocol = Protocol(i.Path)
	}
	elsewhere := Elsewhere(i)
	datei := !elsewhere && i.Path != "" && s.Protocol == dto.MediaProtocolFile
	if datei {
		s.Path = m.MapPath(i.Path)
	} else if elsewhere {
		s.Protocol = dto.MediaProtocolFile
	}
	s.RunTimeTicks, s.Container, s.Size, s.Type = i.RunTimeTicks, i.Data.Container, i.Size, dto.MediaSourceTypeDefault
	if v.Grouped {
		s.Type = dto.MediaSourceTypeGrouping
	}
	if i.Path == "" {
		s.Type = dto.MediaSourceTypePlaceholder
	}
	if s.Protocol == dto.MediaProtocolFile {
		s.ETag = dto.MD5ID(strconv.FormatInt(NetTicks(i.DateModified), 10)).String()
	}
	if i.IsVideo() {
		typ := i.Data.VideoType
		if typ == "" {
			typ = dto.VideoTypeVideoFile
		}
		s.VideoType, s.IsoType, s.Video3DFormat = &typ, dto.NonZero(i.Data.IsoType), dto.NonZero(i.Data.Video3DFormat)
		if t, err := dto.ParseEnum[dto.TransportStreamTimestamp](i.Data.Timestamp); err == nil && i.Data.Timestamp != "" {
			s.Timestamp = &t
		}
		// Nur Netzadressen aus .strm-Dateien gelten; lokale Pfade könnten sonst beliebige Dateien des Servers öffnen.
		if p := i.Data.ShortcutPath; i.Data.IsShortcut && p != "" {
			if k := Protocol(p); k != dto.MediaProtocolFile {
				s.IsRemote, s.Path, s.Protocol = true, p, k
			}
		}
		if typ != dto.VideoTypeVideoFile {
			s.SupportsDirectStream = false
		}
		if s.Container == "" && datei && typ != dto.VideoTypeVideoFile && typ != dto.VideoTypeIso {
			datei = strings.Contains(filepath.Base(i.Path), ".")
		}
	}
	if s.Container == "" && datei {
		s.Container = strings.TrimPrefix(filepath.Ext(i.Path), ".")
	}
	if s.Path != "" && s.SupportsDirectStream {
		s.SupportsDirectStream = SupportsDirectStream(s.Path, s.Protocol)
	}
	s.Bitrate = i.TotalBitrate
	return s
}

// Elsewhere meldet, ob die Datei eines Eintrags bei einem verbundenen Server liegt. Für Clients ist sie eine Datei wie jede andere.
func Elsewhere(i *store.Item) bool {
	_, _, ok := i.Remote()
	return ok && i.Path != ""
}

// NetTicks sind 100-ns-Schritte seit dem Jahr 1.
func NetTicks(t dto.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return (t.Unix()+62135596800)*dto.TicksPerSecond + int64(t.Nanosecond()/100)
}

// SupportsDirectStream meldet, ob sich eine Quelle ohne Umwandlung durchreichen lässt.
func SupportsDirectStream(path string, p dto.MediaProtocol) bool {
	return p == dto.MediaProtocolFile || p == dto.MediaProtocolHttp && !strings.Contains(strings.ToLower(path), ".m3u")
}

func inferBitrate(s *dto.MediaSourceInfo) {
	if s.Bitrate != nil {
		return
	}
	n := 0
	for _, x := range s.MediaStreams {
		if !x.IsExternal {
			n += dto.V(x.BitRate)
		}
	}
	s.Bitrate = dto.NonZero(n)
}

func (m *Service) forUser(s *dto.MediaSourceInfo, i *store.Item, u *store.User, d *store.UserData, original string) {
	p := stream.TrackPrefs{
		AudioLanguage: u.Config.AudioLanguagePreference, SubtitleLanguage: u.Config.SubtitleLanguagePreference, SubtitleMode: u.Config.SubtitleMode,
		PlayDefaultAudio: u.Config.PlayDefaultAudioTrack, OriginalLanguage: original, Languages: languages,
		RememberAudio: u.Config.RememberAudioSelections, RememberSubtitles: u.Config.RememberSubtitleSelections,
	}
	if d != nil {
		p.SavedAudioIndex, p.SavedSubtitleIndex = d.AudioStreamIndex, d.SubtitleStreamIndex
	}
	stream.SetDefaultStreams(s, i.MediaType, p)
	switch i.MediaType {
	case dto.MediaTypeAudio:
		s.SupportsTranscoding = u.Policy.EnableAudioPlaybackTranscoding
	case dto.MediaTypeVideo:
		s.SupportsTranscoding, s.SupportsDirectStream = u.Policy.EnableVideoPlaybackTranscoding, u.Policy.EnablePlaybackRemuxing
	}
}

// sortSources: die angefragte zuerst, dann Dateien vor Discs, dann ohne 3D; bei gleichem Pfad die breitere.
func sortSources(l []dto.MediaSourceInfo, self dto.ID) {
	rang := func(s *dto.MediaSourceInfo) (n int) {
		if s.Id != self.String() {
			n = 4
		}
		if s.VideoType == nil || *s.VideoType != dto.VideoTypeVideoFile {
			n += 2
		}
		if s.Video3DFormat != nil {
			n++
		}
		return n
	}
	slices.SortStableFunc(l, func(a, b dto.MediaSourceInfo) int { return rang(&a) - rang(&b) })
}

const delimiters = "-_."

// commonPrefix ist der gemeinsame Anfang der Dateinamen aller Versionen (GetCommonNamePrefix).
func commonPrefix(l []store.Version) string {
	var namen [][]rune
	for _, v := range l {
		if named(v.Item) {
			namen = append(namen, []rune(baseName(v.Item.Path)))
		}
	}
	if len(namen) < 2 {
		return ""
	}
	p := namen[0]
	for _, n := range namen[1:] {
		k := 0
		for k < len(p) && k < len(n) && unicode.ToUpper(p[k]) == unicode.ToUpper(n[k]) {
			k++
		}
		p = p[:k]
	}
	// Ist der Anfang selbst ein ganzer Name, trägt eine Version keinen Zusatz; dann endet er schon an der richtigen Stelle.
	if slices.ContainsFunc(namen, func(n []rune) bool { return len(n) == len(p) }) {
		return string(p)
	}
	ende := len(p)
	for ende > 0 && (!strings.ContainsRune(delimiters, p[ende-1]) || decimalPoint(p, ende-1, namen)) {
		ende--
	}
	if ende == 0 {
		for ende = len(p); ende > 0 && p[ende-1] != ' '; ende-- {
		}
	}
	return string(p[:ende])
}

// decimalPoint: der Punkt gehört zu einer Zahl („2.0“) und trennt nichts.
func decimalPoint(p []rune, i int, namen [][]rune) bool {
	if i == 0 || p[i] != '.' || !unicode.IsDigit(p[i-1]) {
		return false
	}
	if i+1 < len(p) {
		return unicode.IsDigit(p[i+1])
	}
	return !slices.ContainsFunc(namen, func(n []rune) bool { return len(n) <= i+1 || !unicode.IsDigit(n[i+1]) })
}

// named meldet, ob der Pfad eines Eintrags mit einem Dateinamen endet.
func named(i *store.Item) bool {
	return i.Path != "" && Protocol(i.Path) == dto.MediaProtocolFile || Elsewhere(i)
}

func baseName(p string) string {
	n := filepath.Base(p)
	return strings.TrimSuffix(n, filepath.Ext(n))
}

// containingFolder ist ContainingFolderPath eines Videos.
func containingFolder(i *store.Item) string {
	if len(i.Data.AdditionalParts) == 0 && !i.Data.IsPlaceHolder && (i.Data.VideoType == dto.VideoTypeBluRay || i.Data.VideoType == dto.VideoTypeDvd) {
		return i.Path
	}
	return filepath.Dir(i.Path)
}

// sourceName ist GetMediaSourceName: der Teil des Dateinamens, der die Version kennzeichnet.
func sourceName(self, i *store.Item, praefix string, lokale bool) string {
	var teile []string
	if named(i) {
		name := baseName(i.Path)
		zusatz := func(anfang string) {
			if anfang == "" || len(name) <= len(anfang) || !strings.EqualFold(name[:len(anfang)], anfang) {
				return
			}
			if r := strings.TrimLeft(name[len(anfang):], " "+delimiters); strings.TrimSpace(r) != "" {
				teile = append(teile, r)
			}
		}
		zusatz(praefix)
		if len(teile) == 0 && lokale {
			zusatz(filepath.Base(containingFolder(self)))
		}
		if len(teile) == 0 {
			teile = append(teile, name)
		}
	}
	if len(teile) == 0 {
		teile = append(teile, i.Name)
	}
	if i.IsVideo() {
		if i.Data.Video3DFormat != "" {
			teile = append(teile, "3D")
		}
		disc := map[string]string{string(dto.VideoTypeBluRay): "Bluray", string(dto.VideoTypeDvd): "DVD"}
		if i.Data.VideoType == dto.VideoTypeIso {
			if i.Data.IsoType == "" {
				teile = append(teile, "ISO")
			} else {
				teile = append(teile, disc[string(i.Data.IsoType)])
			}
		} else if t := disc[string(i.Data.VideoType)]; t != "" {
			teile = append(teile, t)
		}
	}
	return strings.Join(teile, "/")
}
