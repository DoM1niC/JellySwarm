package library

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func (x *analyzer) audio(ctx context.Context, i *store.Item, o RefreshOptions, opt *dto.LibraryOptions, remote bool) error {
	s, shortcut := x.s, isShortcut(i)
	if shortcut && (!remote || i.Data.ShortcutPath == "") {
		return nil
	}
	book := i.Kind == dto.BaseItemKindAudioBook
	info, err := s.Probe.Probe(ctx, probe.Request{Source: x.probeSource(i), IsAudio: true, Chapters: book})
	if err != nil {
		return err
	}
	i.Data.Container, i.TotalBitrate, i.RunTimeTicks = info.Container, info.Bitrate, info.RunTimeTicks

	next := 0
	for _, st := range info.Streams {
		next = max(next, st.Index+1)
	}
	// Zuerst die Datei daneben: Sie darf nicht durch den Text aus der Musikdatei ersetzt werden.
	lyrics := probe.LyricStreams(x.external(i, dto.MediaStreamTypeLyric), next)
	embedded := len(lyrics) == 0
	if !i.IsLocked {
		var multi map[string][]string
		if !shortcut {
			if multi, err = probe.MultiTags(i.Path); err != nil {
				s.Log.Warn("Mehrfachangaben nicht gelesen", "datei", i.Path, "fehler", err)
			}
		}
		text, err := x.audioTags(ctx, i, info, multi, o.ReplaceAllMetadata, opt)
		if err != nil {
			return err
		}
		if text != "" && (embedded || o.ReplaceAllMetadata) {
			if _, err := x.saveLyrics(i, "lrc", []byte(text), opt); err != nil {
				s.Log.Warn("Liedtext aus der Musikdatei nicht gespeichert", "datei", i.Path, "fehler", err)
			}
		}
		if embedded {
			lyrics = probe.LyricStreams(x.external(i, dto.MediaStreamTypeLyric), next)
		}
	}
	i.Data.LyricFiles = []string{}
	for _, st := range lyrics {
		i.Data.LyricFiles = append(i.Data.LyricFiles, st.Path)
	}
	i.Data.HasLyrics = len(lyrics) > 0
	if err := s.Store.SaveStreams(ctx, i.ID, append(info.Streams, lyrics[:min(1, len(lyrics))]...)); err != nil {
		return err
	}
	if book && len(info.Chapters) > 0 {
		return s.Store.SaveChapters(ctx, i.ID, info.Chapters)
	}
	return nil
}

// tagReader liest Angaben einer Musikdatei; mehrfache stehen in multi, alles andere kennt ffprobe.
type tagReader struct {
	tags  probe.Tags
	multi map[string][]string
	opt   *dto.LibraryOptions
}

// all liefert alle Werte des ersten vorhandenen Schlüssels ohne eigene Trennzeichen.
func (r tagReader) all(keys ...string) []string {
	for _, k := range keys {
		if l := r.multi[strings.ToLower(k)]; len(l) > 0 {
			return l
		}
		if v := cutNull(r.tags.Get(k)); v != "" {
			return []string{v}
		}
	}
	return nil
}

func (r tagReader) one(keys ...string) string {
	if l := r.all(keys...); len(l) > 0 {
		return l[0]
	}
	return ""
}

// split wendet zusätzlich die Trennzeichen der Bibliothek an, wenn sie eingeschaltet sind.
func (r tagReader) split(l []string) []string {
	if !r.opt.UseCustomTagDelimiters {
		return l
	}
	var out []string
	for _, v := range l {
		out = append(out, splitTag(v, r.opt.CustomTagDelimiters, r.opt.DelimiterWhitelist)...)
	}
	return out
}

func (r tagReader) names(preferred string, keys ...string) []string {
	if r.opt.PreferNonstandardArtistsTag {
		if l := r.all(preferred); len(l) > 0 {
			return r.split(l)
		}
	}
	return r.split(r.all(keys...))
}

func cutNull(v string) string {
	v, _, _ = strings.Cut(v, "\x00")
	return v
}

// splitTag trennt an den eigenen Trennzeichen; Namen aus der Ausnahmeliste bleiben ganz.
func splitTag(v string, delimiters, whitelist []string) []string {
	var out []string
	for _, w := range whitelist {
		if blank(w) {
			continue
		}
		if rest := removeFold(v, w); rest != v {
			v, out = rest, append(out, w)
		}
	}
	var chars string
	for _, d := range delimiters {
		if len([]rune(d)) == 1 { // wie GetCustomTagDelimiters: nur einzelne Zeichen
			chars += d
		}
	}
	return append(out, trimmedDistinct(strings.FieldsFunc(v, func(c rune) bool { return strings.ContainsRune(chars, c) }))...)
}

func removeFold(s, part string) string {
	r, p := []rune(s), []rune(part)
	var out []rune
	for len(r) > 0 {
		if len(r) >= len(p) && strings.EqualFold(string(r[:len(p)]), part) {
			r = r[len(p):]
			continue
		}
		out, r = append(out, r[0]), r[1:]
	}
	return string(out)
}

// audioTags übernimmt die Angaben einer Musikdatei (AudioFileProber.FetchDataFromTags) und liefert einen eingebetteten Liedtext.
func (x *analyzer) audioTags(ctx context.Context, i *store.Item, d *probe.Info, multi map[string][]string, replace bool, opt *dto.LibraryOptions) (lyrics string, err error) {
	r := tagReader{d.Tags, multi, opt}
	if !i.IsLockedField(dto.MetadataFieldCast) {
		artists := r.names("artists", "artist")
		albumArtists := r.names("albumartists", "album_artist", "albumartist", "album artist")
		if err := x.s.Store.SavePeople(ctx, i.ID, audioPeople(i.Kind, albumArtists, artists, r.all("composer"))); err != nil {
			return "", err
		}
		if len(i.Artists) == 0 || replace && len(artists) > 0 {
			i.Artists = artists
		}
		if len(albumArtists) == 0 {
			albumArtists = artists
		}
		if len(i.AlbumArtists) == 0 || replace && len(albumArtists) > 0 {
			i.AlbumArtists = albumArtists
		}
	}
	if title := strings.TrimSpace(cutNull(d.Name)); title != "" && !i.IsLockedField(dto.MetadataFieldName) {
		i.Name = title
	}
	album := strings.TrimSpace(cutNull(d.Album))
	if replace {
		i.Album, i.IndexNumber, i.ParentIndexNumber = album, d.IndexNumber, d.ParentIndexNumber
	} else {
		if i.Album == "" {
			i.Album = album
		}
		if i.IndexNumber == nil {
			i.IndexNumber = d.IndexNumber
		}
		if i.ParentIndexNumber == nil {
			i.ParentIndexNumber = d.ParentIndexNumber
		}
	}
	if d.PremiereDate != nil {
		i.PremiereDate = *d.PremiereDate
	}
	if y := d.ProductionYear; y != nil {
		i.ProductionYear = y
		if i.PremiereDate.IsZero() && *y >= 1 && *y <= 9999 {
			i.PremiereDate = dto.At(time.Date(*y, 1, 1, 0, 0, 0, 0, time.UTC))
		}
	}
	if !i.IsLockedField(dto.MetadataFieldGenres) && (replace || len(trimmedDistinct(i.Genres)) == 0) {
		i.Genres = trimmedDistinct(r.split(r.all("genre")))
	}
	if i.Kind == dto.BaseItemKindAudioBook {
		if v := r.one("description", "comment"); !blank(v) && !i.IsLockedField(dto.MetadataFieldOverview) && (replace || i.Overview == "") {
			i.Overview = v
		}
		if v := r.one("publisher"); !blank(v) && (replace || len(i.Studios) == 0) {
			i.Studios = []string{v}
		}
	}
	if g, ok := parseGain(r.one("replaygain_track_gain")); ok {
		i.NormalizationGain = &g
	}
	if g, ok := parseGain(r.one("replaygain_album_gain")); ok {
		if err := x.albumGain(ctx, i, g); err != nil {
			return "", err
		}
	}
	for _, m := range [][3]string{
		{"MusicBrainzArtist", "musicbrainz_artistid", "musicbrainz artist id"},
		{"MusicBrainzAlbumArtist", "musicbrainz_albumartistid", "musicbrainz album artist id"},
		{"MusicBrainzAlbum", "musicbrainz_albumid", "musicbrainz album id"},
		{"MusicBrainzReleaseGroup", "musicbrainz_releasegroupid", "musicbrainz release group id"},
		{"MusicBrainzTrack", "musicbrainz_releasetrackid", "musicbrainz release track id"},
		{"MusicBrainzRecording", "musicbrainz_trackid", "musicbrainz track id"},
	} {
		if !replace && i.Provider(m[0]) != "" {
			continue
		}
		l := r.split(r.all(m[1], m[2]))
		if m[0] == "MusicBrainzRecording" && len(l) == 0 {
			for owner, ids := range multi { // so legt Picard sie in MP3-Dateien ab
				if strings.HasPrefix(owner, "ufid:") && strings.Contains(owner, "musicbrainz.org") {
					l = ids
				}
			}
		}
		if len(l) > 0 && !blank(l[0]) {
			i.SetProvider(m[0], l[0])
		}
	}
	return embeddedLyrics(d.Tags), nil
}

func audioPeople(kind store.Kind, albumArtists, artists, composers []string) (people []store.Person) {
	add := func(k dto.PersonKind, names []string) {
		for _, n := range names {
			people = local.AddPerson(people, store.Person{Name: n, Type: k})
		}
	}
	if kind != dto.BaseItemKindAudioBook {
		add(dto.PersonKindAlbumArtist, albumArtists)
		add(dto.PersonKindArtist, artists)
		add(dto.PersonKindComposer, composers)
		return people
	}
	authors := albumArtists
	if len(authors) == 0 {
		authors = artists
	}
	add(dto.PersonKindAuthor, authors)
	add(dto.PersonKindNarrator, composers)
	add(dto.PersonKindActor, slices.DeleteFunc(slices.Clone(artists), func(a string) bool {
		return slices.ContainsFunc(authors, func(b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) })
	}))
	return people
}

func parseGain(v string) (float64, bool) {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && strings.EqualFold(v[len(v)-2:], "db") {
		v = strings.TrimSpace(v[:len(v)-2])
	}
	g, err := strconv.ParseFloat(v, 32)
	return g, err == nil && !math.IsNaN(g) && !math.IsInf(g, 0)
}

// albumOf sucht das Album eines Titels, auch über Ordner wie „CD 1“ hinweg.
func (x *analyzer) albumOf(ctx context.Context, i *store.Item) (*store.Item, error) {
	id := i.ParentID
	for range 5 {
		if id.IsEmpty() {
			break
		}
		l, err := x.s.Store.Items(ctx, []dto.ID{id}, store.Load{})
		if err != nil || len(l) == 0 {
			return nil, err
		}
		if l[0].Kind == dto.BaseItemKindMusicAlbum {
			return l[0], nil
		}
		id = l[0].ParentID
	}
	return nil, nil
}

func (x *analyzer) albumGain(ctx context.Context, i *store.Item, gain float64) error {
	album, err := x.albumOf(ctx, i)
	if err != nil || album == nil || album.NormalizationGain != nil {
		return err
	}
	return x.s.Store.SetAlbumGain(ctx, album.ID, gain)
}

// embeddedLyrics sucht einen Liedtext in den Angaben; ffmpeg hängt bei MP3 die Sprache an („lyrics-eng“). SRT wird übergangen.
func embeddedLyrics(t probe.Tags) string {
	keys := []string{"lyrics", "syncedlyrics", "unsyncedlyrics"}
	var more []string
	for k := range t {
		if strings.HasPrefix(k, "lyrics-") {
			more = append(more, k)
		}
	}
	slices.Sort(more)
	v := t.First(append(keys, more...)...)
	if strings.Contains(v, "-->") {
		return ""
	}
	return v
}
