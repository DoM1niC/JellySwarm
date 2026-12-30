package stream

import (
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Fälle aus MediaInfoHelperTests.cs.

func TestSortSources(t *testing.T) {
	t.Parallel()
	preferred, sibling := dto.NewID(), dto.NewID()
	source := func(id dto.ID, bitrate int, direct, stream bool) dto.MediaSourceInfo {
		return dto.MediaSourceInfo{Id: id.String(), Protocol: dto.MediaProtocolFile, Bitrate: &bitrate, SupportsDirectPlay: direct, SupportsDirectStream: stream, SupportsTranscoding: true}
	}
	for _, c := range []struct {
		name          string
		first, second dto.MediaSourceInfo
		preferred     dto.ID
	}{
		{"gefragter Titel bleibt trotz Bitrate vorn", source(sibling, 8_000_000, true, true), source(preferred, 80_000_000, false, true), preferred},
		{"ohne gefragten Titel nach Aufwand", source(preferred, 8_000_000, false, false), source(sibling, 8_000_000, true, true), dto.EmptyID},
		{"gefragter Titel ist nicht dabei", source(preferred, 8_000_000, false, false), source(sibling, 8_000_000, true, true), dto.NewID()},
	} {
		l := []dto.MediaSourceInfo{c.first, c.second}
		SortSources(l, dto.P(20_000_000), c.preferred)
		eq(t, c.name, l[0].Id, c.second.Id)
	}
}

func TestPublishedPath(t *testing.T) {
	t.Parallel()
	const files, http = "/LiveTv/LiveStreamFiles/abc/stream.ts", dto.MediaProtocolHttp
	for _, c := range []struct {
		server, local string
		protocol      dto.MediaProtocol
		base, want    string
	}{
		{"https://media.example.com", "http://172.19.0.3:8096" + files, http, "", "https://media.example.com" + files},
		{"https://media.example.com/", "http://172.19.0.3:8096" + files + "?token=1", http, "", "https://media.example.com" + files + "?token=1"},
		{"https://media.example.com", "http://172.19.0.3:8096" + files + "#fragment", http, "", "https://media.example.com" + files},
		{"https://media.example.com", "https://172.19.0.3:8920" + files, http, "", "https://media.example.com" + files},
		{"https://media.example.com", "http://192.168.1.10:8096" + files, http, "", "https://media.example.com" + files},
		{"https://media.example.com:8920", "http://172.19.0.3:8096" + files, http, "", "https://media.example.com:8920" + files},
		{"https://media.example.com", "http://172.19.0.3:8096/jellyfin" + files, http, "/jellyfin", "https://media.example.com/jellyfin" + files},
		{"https://jellyfin", "http://172.19.0.3:8096/jellyfin" + files, http, "/jellyfin", "https://jellyfin/jellyfin" + files},
		{"https://media.example.com/jellyfin", "http://172.19.0.3:8096/jellyfin" + files, http, "/jellyfin", "https://media.example.com/jellyfin" + files},
		{"https://media.example.com/jellyfin/", "http://172.19.0.3:8096/jellyfin" + files, http, "/jellyfin", "https://media.example.com/jellyfin" + files},
		{"https://media.example.com", "http://172.19.0.3:8096/jellyfin2" + files, http, "/jellyfin", ""},
		{"https://media.example.com", "/media/livetv/buffer/abc/stream.ts", dto.MediaProtocolFile, "", ""},
		{"https://media.example.com", "not a uri", http, "", ""},
	} {
		if got, ok := publishedPath(c.server, c.local, c.protocol, c.base); got != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q, erwartet %q", c.local, got, c.want)
		}
	}

	for _, c := range []struct {
		protocol               dto.MediaProtocol
		path, id, server, base string
		want                   string
	}{
		{http, "http://127.0.0.1:8096" + files, "livestream-1", "https://public.example.com", "", "https://public.example.com" + files},
		{http, "http://172.19.0.3:8096/jellyfin" + files, "livestream-1", "https://media.example.com/jellyfin", "/jellyfin", "https://media.example.com/jellyfin" + files},
		{http, "http://172.19.0.3:8096/jellyfin" + files, "livestream-1", "http://myhost:8097/jellyfin", "/jellyfin", "http://myhost:8097/jellyfin" + files},
		// Fremde Quellen und andere Pfade bleiben, wie sie sind.
		{http, "https://other-server:8096" + files, "", "https://media.example.com", "", ""},
		{http, "http://172.19.0.3:8096/jellyfin2" + files, "", "https://media.example.com/jellyfin", "/jellyfin", ""},
		{http, "http://192.168.1.50:5004/live/channel1.ts", "livestream-1", "https://media.example.com", "", ""},
		{dto.MediaProtocolFile, "/media/livetv/buffer/abc/stream.ts", "livestream-1", "https://media.example.com", "", ""},
		{http, "http://172.19.0.3:8096/Videos/abc/stream.ts", "livestream-1", "https://media.example.com", "", ""},
		{http, "http://172.19.0.3:8096/library/movie.strm", "livestream-1", "https://media.example.com", "", ""},
	} {
		src := dto.MediaSourceInfo{Id: "abc", Protocol: c.protocol, Path: c.path, LiveStreamId: c.id}
		PublishLiveStream(&src, c.server, c.base)
		if c.want == "" {
			c.want = c.path
		}
		eq(t, c.path, src.Path, c.want)
	}
}

func TestMaxBitrate(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		client       *int
		user, server int
		local        bool
		want         *int
	}{
		{nil, 0, 0, false, nil},
		{dto.P(9), 0, 0, false, dto.P(9)},
		{dto.P(9), 5, 7, false, dto.P(5)},
		{dto.P(9), 0, 7, false, dto.P(7)},
		{dto.P(4), 5, 7, false, dto.P(4)},
		{nil, 5, 7, false, dto.P(5)},
		{dto.P(9), 5, 7, true, dto.P(9)},
	} {
		r := Request{MaxBitrate: c.client, Policy: UserPolicy{RemoteBitrateLimit: c.user}, ServerBitrateLimit: c.server, IsLocalNetwork: c.local}
		eqPtr(t, "Grenze", r.maxBitrate(), c.want)
	}
}

func TestFillSourcePolicy(t *testing.T) {
	t.Parallel()
	request := func(source string) (*dto.MediaSourceInfo, Request) {
		src := loadSource(t, source)
		r := NewRequest(&dto.PlaybackInfoDto{DeviceProfile: loadProfile(t, "Chrome"), MediaSourceId: src.Id})
		r.ItemID, r.AccessToken, r.PlaySessionID = dto.MustID("11D229B7-2D48-4B95-9F9B-49F6AB75E613"), "TOKEN", "SITZUNG"
		return src, r
	}

	src, r := request("mkv-vp9-ac3-srt-2600k")
	if _, err := FillSource(src, r); err != nil {
		t.Fatal(err)
	}
	if src.SupportsTranscoding || src.SupportsDirectPlay || src.TranscodingUrl != "" {
		t.Errorf("ohne Rechte: %v %v %q", src.SupportsTranscoding, src.SupportsDirectPlay, src.TranscodingUrl)
	}

	src, r = request("mkv-vp9-ac3-srt-2600k")
	r.Policy.AllowRemuxing, r.AllowAudioStreamCopy, r.AlwaysBurnInSubtitleWhenTranscoding = true, false, true
	if _, err := FillSource(src, r); err != nil {
		t.Fatal(err)
	}
	if !src.SupportsTranscoding || !strings.HasSuffix(src.TranscodingUrl, "&allowAudioStreamCopy=false&alwaysBurnInSubtitleWhenTranscoding=true") {
		t.Errorf("mit Rechten: %v %q", src.SupportsTranscoding, src.TranscodingUrl)
	}

	src, r = request("mp4-h264-aac-vtt-2600k")
	src.IsRemote, r.Policy.ForceRemoteTranscoding = true, true
	src.MediaAttachments = []dto.MediaAttachment{{Index: 7}}
	info, err := FillSource(src, r)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "Weg", info.PlayMethod, dto.PlayMethodDirectPlay)
	if src.SupportsDirectPlay || !strings.HasSuffix(src.TranscodingUrl, "&allowVideoStreamCopy=false&allowAudioStreamCopy=false") {
		t.Errorf("fremde Quelle: %v %q", src.SupportsDirectPlay, src.TranscodingUrl)
	}
	eq(t, "Anhang", src.MediaAttachments[0].DeliveryUrl, "/Videos/11d229b7-2d48-4b95-9f9b-49f6ab75e613/"+src.Id+"/Attachments/7")
}

func TestUserPolicyApply(t *testing.T) {
	t.Parallel()
	src := dto.MediaSourceInfo{SupportsTranscoding: true, SupportsDirectStream: true}
	UserPolicy{AllowAudioTranscoding: true}.Apply(&src, dto.MediaTypeAudio)
	eq(t, "Musik", src.SupportsTranscoding && src.SupportsDirectStream, true)
	UserPolicy{AllowRemuxing: true}.Apply(&src, dto.MediaTypeVideo)
	eq(t, "Video umwandeln", src.SupportsTranscoding, false)
	eq(t, "Video umpacken", src.SupportsDirectStream, true)
}
