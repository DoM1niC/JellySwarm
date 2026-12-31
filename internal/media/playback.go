package media

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/stream"
)

// PlaybackSource ist eine Quelle zum Abspielen und was ihre Tonspur bestimmt hat (DefaultAudioIndexSource des Originals).
type PlaybackSource struct {
	dto.MediaSourceInfo
	AudioIndexSource stream.AudioIndexSource
}

// PlaybackSources ist GetPlaybackMediaSources für die Antwort an einen Client: Pfade mit Ersetzungen, Rechte und Spurwahl von u, ohne Platzhalter.
func (m *Service) PlaybackSources(ctx context.Context, i *store.Item, u *store.User) ([]PlaybackSource, error) {
	l, err := m.Sources(ctx, i, u)
	if err != nil {
		return nil, err
	}
	return m.Prepare(ctx, i, u, sortPlayback(l))
}

// Prepare wählt für u die Spuren und trägt ein, was er darf; auch für Quellen, die nicht aus der Bibliothek stammen.
func (m *Service) Prepare(ctx context.Context, i *store.Item, u *store.User, l []dto.MediaSourceInfo) ([]PlaybackSource, error) {
	r := make([]PlaybackSource, len(l))
	for n := range l {
		r[n].MediaSourceInfo = l[n]
	}
	if u == nil || len(r) == 0 {
		return r, nil
	}
	p, err := m.trackPrefs(ctx, i, u)
	if err != nil {
		return nil, err
	}
	may := stream.UserPolicy{AllowAudioTranscoding: u.Policy.EnableAudioPlaybackTranscoding, AllowVideoTranscoding: u.Policy.EnableVideoPlaybackTranscoding, AllowRemuxing: u.Policy.EnablePlaybackRemuxing}
	for n := range r { // Sources hat schon gewählt, gibt aber nicht weiter, weshalb
		r[n].AudioIndexSource = stream.SetDefaultStreams(&r[n].MediaSourceInfo, i.MediaType, p)
		may.Apply(&r[n].MediaSourceInfo, i.MediaType)
	}
	return r, nil
}

// LocalSources ist GetPlaybackMediaSources für den Server selbst: echte Pfade, Verknüpfungen aufgelöst, keine Vorauswahl der Spuren.
// Fassungen, die u nicht sehen darf, fehlen; u nil prüft nichts.
func (m *Service) LocalSources(ctx context.Context, i *store.Item, u *store.User) ([]dto.MediaSourceInfo, error) {
	l, err := m.Sources(ctx, i, nil)
	if err != nil {
		return nil, err
	}
	all, err := m.Store.Versions(ctx, []*store.Item{i})
	if err != nil {
		return nil, err
	}
	visible, err := m.Store.VisibleVersions(ctx, u, all[i.ID])
	if err != nil {
		return nil, err
	}
	paths := map[string]string{}
	for _, v := range visible {
		paths[v.Item.ID.String()] = v.Item.Path
	}
	l = slices.DeleteFunc(sortPlayback(l), func(s dto.MediaSourceInfo) bool { _, ok := paths[s.Id]; return !ok })
	for n := range l {
		if s := &l[n]; s.Protocol == dto.MediaProtocolFile && !s.IsRemote {
			s.Path = RealPath(paths[s.Id])
		}
	}
	return l, nil
}

// RealPath löst Verknüpfungen auf (ResolveLinkTarget); fehlt das Ziel, bleibt der Pfad.
func RealPath(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	return path
}

// sortPlayback: die vorderste Quelle bleibt vorn, dahinter Dateien vor Discs, ohne 3D und die breiteren zuerst. Platzhalter fallen weg.
func sortPlayback(l []dto.MediaSourceInfo) []dto.MediaSourceInfo {
	width := func(s *dto.MediaSourceInfo) int {
		for i := range s.MediaStreams {
			if s.MediaStreams[i].Type == dto.MediaStreamTypeVideo {
				return dto.V(s.MediaStreams[i].Width)
			}
		}
		return 0
	}
	rank := func(s *dto.MediaSourceInfo) (n int) {
		if s.VideoType == nil || *s.VideoType != dto.VideoTypeVideoFile {
			n = 2
		}
		if s.Video3DFormat != nil {
			n++
		}
		return n
	}
	if len(l) > 1 {
		slices.SortStableFunc(l[1:], func(a, b dto.MediaSourceInfo) int {
			return cmp.Or(rank(&a)-rank(&b), width(&b)-width(&a))
		})
	}
	return slices.DeleteFunc(l, func(s dto.MediaSourceInfo) bool { return s.Type == dto.MediaSourceTypePlaceholder })
}

// trackPrefs sind die Angaben, nach denen SetDefaultStreams für u wählt.
func (m *Service) trackPrefs(ctx context.Context, i *store.Item, u *store.User) (stream.TrackPrefs, error) {
	p := stream.TrackPrefs{
		AudioLanguage: u.Config.AudioLanguagePreference, SubtitleLanguage: u.Config.SubtitleLanguagePreference, SubtitleMode: u.Config.SubtitleMode,
		PlayDefaultAudio: u.Config.PlayDefaultAudioTrack, Languages: languages,
		RememberAudio: u.Config.RememberAudioSelections, RememberSubtitles: u.Config.RememberSubtitleSelections,
	}
	if strings.EqualFold(p.AudioLanguage, "OriginalLanguage") {
		l, err := m.originalLanguages(ctx, []*store.Item{i})
		if err != nil {
			return p, err
		}
		p.OriginalLanguage = l[i.ID]
	}
	d, err := m.Store.UserDataFor(ctx, u.ID, []*store.Item{i})
	if err != nil {
		return p, err
	}
	if d := d[i.ID]; d != nil {
		p.SavedAudioIndex, p.SavedSubtitleIndex = d.AudioStreamIndex, d.SubtitleStreamIndex
	}
	return p, nil
}
