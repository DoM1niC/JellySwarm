package stream

import (
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const (
	video    = dto.MediaStreamTypeVideo
	audio    = dto.MediaStreamTypeAudio
	subtitle = dto.MediaStreamTypeSubtitle
)

func TestDefaultAudioIndex(t *testing.T) {
	t.Parallel()
	for _, prefer := range []bool{true, false} {
		eqPtr(t, "ohne Spuren", DefaultAudioIndex(nil, nil, prefer), nil)
	}
	streams := []dto.MediaStream{
		{Index: 0, Type: video, IsDefault: true},
		{Index: 1, Type: audio, Language: "fre", IsDefault: true},
		{Index: 2, Type: audio, Language: "eng"},
	}
	for _, c := range []struct {
		languages []string
		prefer    bool
		want      int
	}{
		{nil, false, 1},
		{nil, true, 1},
		{[]string{"eng"}, false, 2},
		{[]string{"eng"}, true, 1},
		{[]string{"eng", "fre"}, false, 2},
		{[]string{"fre", "eng"}, false, 1},
		{[]string{"eng", "fre"}, true, 1},
	} {
		eqPtr(t, "Tonspur", DefaultAudioIndex(streams, c.languages, c.prefer), &c.want)
	}
}

func TestStreamScore(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		s    dto.MediaStream
		want int
	}{
		{dto.MediaStream{}, 111111},
		{dto.MediaStream{Language: "eng"}, 10111111},
		{dto.MediaStream{Language: "fre"}, 10011111},
		{dto.MediaStream{IsForced: true}, 121111},
		{dto.MediaStream{IsDefault: true}, 112111},
		{dto.MediaStream{SupportsExternalStream: true}, 111211},
		{dto.MediaStream{IsExternal: true}, 111112},
		{dto.MediaStream{Language: "eng", IsForced: true, IsDefault: true, SupportsExternalStream: true, IsExternal: true}, 10122212},
	} {
		eq(t, "Bewertung", streamScore(&c.s, []string{"eng", "fre"}), c.want)
	}
}

// Die folgenden Fälle stammen aus MediaSourceManagerTests.cs.

func TestSetDefaultStreamsAudio(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		want                    int
		language, original      string
		playDefault, hasOrigina bool
	}{
		{5, "eng", "eng", false, true},
		{5, "eng", "eng", true, true},
		{2, "ger", "eng", false, true},
		{2, "ger", "eng", true, true},
		{1, "fre", "eng", false, true},
		{2, "fre", "eng", true, true},
		{5, "OriginalLanguage", "eng", false, false},
		{4, "OriginalLanguage", "eng", false, true},
		{5, "OriginalLanguage", "eng", true, false},
		{5, "OriginalLanguage", "eng", true, true},
		{2, "OriginalLanguage", "jpn", true, true},
		{2, "OriginalLanguage", "jpn", false, true},
		{2, "OriginalLanguage", "jpn,eng", false, true},
		{4, "OriginalLanguage", "", false, true}, // null
		{2, "OriginalLanguage", "", true, true},  // null
		{4, "OriginalLanguage", "", false, true},
		{2, "OriginalLanguage", "", false, false},
		{2, "OriginalLanguage", "ger", false, true},
		{2, "OriginalLanguage", "ger", false, false},
		{1, "OriginalLanguage", "fre", false, false},
		{2, "OriginalLanguage", "fre", true, true},
		{2, "OriginalLanguage", "fre", true, false},
	} {
		src := dto.MediaSourceInfo{MediaStreams: []dto.MediaStream{
			{Index: 0, Type: video, IsDefault: true},
			{Index: 1, Type: audio, Language: "fre"},
			{Index: 2, Type: audio, Language: "jpn", IsDefault: true},
			{Index: 3, Type: audio, Language: "eng"},
			{Index: 4, Type: audio, Language: "eng", IsOriginal: c.hasOrigina},
			{Index: 5, Type: audio, Language: "eng", IsDefault: true},
		}}
		SetDefaultStreams(&src, dto.MediaTypeVideo, TrackPrefs{AudioLanguage: c.language, OriginalLanguage: c.original, PlayDefaultAudio: c.playDefault})
		eqPtr(t, c.language+"/"+c.original, src.DefaultAudioStreamIndex, &c.want)
	}
}

func TestSetDefaultStreamsRememberedSubtitle(t *testing.T) {
	t.Parallel()
	full := dto.MediaStream{Index: 2, Type: subtitle, Language: "eng", IsDefault: true}
	forced := dto.MediaStream{Index: 3, Type: subtitle, Language: "eng", IsForced: true}
	for _, c := range []struct {
		mode  dto.SubtitlePlaybackMode
		saved int
		want  *int
		subs  []dto.MediaStream
	}{
		{dto.SubtitlePlaybackModeOnlyForced, 2, dto.P(3), []dto.MediaStream{full, forced}},
		{dto.SubtitlePlaybackModeOnlyForced, 3, dto.P(3), []dto.MediaStream{full, forced}},
		{dto.SubtitlePlaybackModeOnlyForced, -1, dto.P(-1), []dto.MediaStream{full, forced}},
		{dto.SubtitlePlaybackModeDefault, 2, dto.P(2), []dto.MediaStream{full, forced}},
		{dto.SubtitlePlaybackModeAlways, 2, dto.P(2), []dto.MediaStream{full, forced}},
		{dto.SubtitlePlaybackModeSmart, 2, dto.P(2), []dto.MediaStream{full, forced}},
		{dto.SubtitlePlaybackModeNone, 2, nil, []dto.MediaStream{full, forced}},
		{dto.SubtitlePlaybackModeOnlyForced, 2, nil, []dto.MediaStream{full}},
	} {
		src := dto.MediaSourceInfo{MediaStreams: append([]dto.MediaStream{
			{Index: 0, Type: video, IsDefault: true},
			{Index: 1, Type: audio, Language: "eng", IsDefault: true},
		}, c.subs...)}
		SetDefaultStreams(&src, dto.MediaTypeVideo, TrackPrefs{SubtitleMode: c.mode, RememberSubtitles: true, SavedSubtitleIndex: &c.saved})
		eqPtr(t, string(c.mode), src.DefaultSubtitleStreamIndex, c.want)
	}
}

func TestAudioIndexSource(t *testing.T) {
	t.Parallel()
	streams := []dto.MediaStream{{Index: 1, Type: audio, Language: "ger"}, {Index: 2, Type: audio, Language: "eng", IsDefault: true}}
	languages := func(string) []string { return []string{"deu", "ger"} }
	for _, c := range []struct {
		p     TrackPrefs
		kind  dto.MediaType
		from  AudioIndexSource
		index int
	}{
		{TrackPrefs{}, dto.MediaTypeVideo, AudioIndexNone, 2},
		{TrackPrefs{AudioLanguage: "de", Languages: languages}, dto.MediaTypeVideo, AudioIndexLanguage, 1},
		{TrackPrefs{AudioLanguage: "de", Languages: languages, PlayDefaultAudio: true}, dto.MediaTypeVideo, AudioIndexDefault | AudioIndexLanguage, 2},
		{TrackPrefs{SavedAudioIndex: dto.P(1), RememberAudio: true}, dto.MediaTypeVideo, AudioIndexUser, 1},
		{TrackPrefs{SavedAudioIndex: dto.P(7), RememberAudio: true}, dto.MediaTypeVideo, AudioIndexNone, 2},
		{TrackPrefs{}, dto.MediaTypeAudio, AudioIndexNone, 1},
	} {
		src := dto.MediaSourceInfo{MediaStreams: streams}
		eq(t, "Herkunft", SetDefaultStreams(&src, c.kind, c.p), c.from)
		eqPtr(t, "Tonspur", src.DefaultAudioStreamIndex, &c.index)
	}
}
