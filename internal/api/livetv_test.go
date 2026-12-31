package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// testTuner ist ein Anbieter mit drei Sendern und einem Programm für die nächsten Stunden. Seine Adresse enthält Zugangsdaten.
func testTuner(t *testing.T) (address string) {
	t.Helper()
	at := func(h int) string {
		return time.Now().UTC().Truncate(time.Hour).Add(time.Duration(h) * time.Hour).Format("20060102150405 +0000")
	}
	var h *httptest.Server
	h = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := strings.TrimPrefix(r.URL.Path, "/geheim"); p {
		case "/liste.m3u":
			fmt.Fprint(w, "#EXTM3U\n")
			for n, name := range []string{"Eins", "Zwei", "Drei"} {
				fmt.Fprintf(w, "#EXTINF:-1 tvg-id=\"s%d\" tvg-chno=\"%d\" group-title=\"Test\",%s\n%s/geheim/%d.ts\n", n+1, n+1, name, h.URL, n+1)
			}
		case "/programm.xml":
			fmt.Fprint(w, `<?xml version="1.0"?><tv>`)
			for n := 1; n < 3; n++ {
				fmt.Fprintf(w, `<channel id="s%d"><display-name>S%d</display-name></channel>`, n, n)
			}
			for n := range 6 {
				fmt.Fprintf(w, `<programme start="%s" stop="%s" channel="s1"><title>Serie</title><sub-title>Teil %d</sub-title><category>series</category><episode-num system="xmltv_ns">0.%d.</episode-num></programme>`, at(n), at(n+1), n, n)
			}
			fmt.Fprintf(w, `<programme start="%s" stop="%s" channel="s2"><title>Film</title><category>movie</category></programme></tv>`, at(0), at(2))
		case "/1.ts", "/2.ts", "/3.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			b := make([]byte, 188*50)
			for n := 0; n < len(b); n += 188 {
				b[n] = 0x47
			}
			for r.Context().Err() == nil {
				if _, err := w.Write(b); err != nil {
					return
				}
				w.(http.Flusher).Flush()
				time.Sleep(10 * time.Millisecond)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(func() { h.CloseClientConnections(); h.Close() })
	return h.URL + "/geheim"
}

type liveEnv struct {
	*editEnv
	admin, guest string // Token; der Gast darf Live-TV sehen, aber nicht verwalten
	none         string // darf kein Live-TV
}

func liveServer(t *testing.T) *liveEnv {
	t.Helper()
	e := &liveEnv{editEnv: editServer(t)}
	e.admin, _ = token(t, e.Server)
	add := func(name string, access bool) string {
		u := store.NewUser(name)
		u.Policy.EnableLiveTvAccess = access
		if err := e.Store.AddUser(t.Context(), u); err != nil {
			t.Fatal(err)
		}
		d := &store.Device{UserID: u.ID, AccessToken: dto.NewID().String(), AppName: "Test", AppVersion: "1", DeviceName: "Test", DeviceID: name, DateCreated: dto.Now(), DateModified: dto.Now(), LastActivity: dto.Now()}
		if err := e.Store.SaveDevice(t.Context(), d); err != nil {
			t.Fatal(err)
		}
		return d.AccessToken
	}
	e.guest, e.none = add("fernsehgast", true), add("ohnefernsehen", false)
	return e
}

// setUp trägt den Testanbieter ein und wartet auf das Programm.
func (e *liveEnv) setUp(address string) dto.List[dto.BaseItemDto] {
	e.t.Helper()
	var tuner dto.TunerHostInfo
	e.do(200, "POST", "/LiveTv/TunerHosts", e.admin, fmt.Sprintf(`{"Type":"m3u","Url":%q,"TunerCount":1}`, address+"/liste.m3u"), &tuner)
	if tuner.Id == "" || !tuner.AllowStreamSharing {
		e.t.Fatal(tuner)
	}
	e.do(200, "POST", "/LiveTv/ListingProviders", e.admin, fmt.Sprintf(`{"Type":"xmltv","Path":%q}`, address+"/programm.xml"))
	var l dto.BaseItemDtoQueryResult
	for range 200 {
		if e.do(200, "GET", "/LiveTv/Channels", e.guest, "", &l); len(l.Items) == 3 && l.Items[0].CurrentProgram != nil && l.Items[1].CurrentProgram != nil {
			return l.Items
		}
		l = dto.BaseItemDtoQueryResult{}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatal("kein Programm", l)
	return nil
}

func TestLiveTvEmpty(t *testing.T) {
	t.Parallel()
	e := liveServer(t)
	file := filepath.Join(e.Config.Paths.Config, "livetv.xml")
	const old = `<?xml version="1.0" encoding="utf-8"?><LiveTvOptions><RecordingPath>/aufnahmen</RecordingPath></LiveTvOptions>`
	if err := os.WriteFile(file, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	var i dto.LiveTvInfo
	if e.do(200, "GET", "/LiveTv/Info", e.guest, "", &i); !i.IsEnabled || len(i.Services) != 1 || i.Services[0].Name != "Emby" || len(i.EnabledUsers) != 0 {
		t.Error(i)
	}
	for _, p := range []string{"/LiveTv/Channels", "/LiveTv/Programs", "/LiveTv/Programs/Recommended?isAiring=true", "/LiveTv/Recordings", "/LiveTv/Recordings/Folders", "/LiveTv/Timers", "/LiveTv/SeriesTimers", "/Channels",
		"/Channels/Items/Latest"} {
		if b := e.do(200, "GET", p, e.guest, nil); b != `{"Items":[],"StartIndex":0,"TotalRecordCount":0}` {
			t.Error(p, b)
		}
		if strings.HasPrefix(p, "/LiveTv") {
			e.do(403, "GET", p, e.none, nil)
		}
	}
	var g dto.GuideInfo
	if e.do(200, "GET", "/LiveTv/GuideInfo", e.guest, "", &g); g.EndDate.Sub(g.StartDate.Time) < 6*24*time.Hour {
		t.Error(g)
	}
	var d dto.SeriesTimerInfoDto
	if e.do(200, "GET", "/LiveTv/Timers/Defaults", e.guest, "", &d); d.Type != "SeriesTimer" || d.Id != "eb075d6a62e2edc6b764a304633d33c0" || len(d.Days) != 7 || dto.V(d.DayPattern) != dto.DayPatternDaily || !d.RecordAnyTime || d.ServiceName != "Emby" {
		t.Error(d)
	}
	id := dto.NewID().String()
	for _, x := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/LiveTv/Channels/" + id, "", 404}, {"GET", "/LiveTv/Programs/" + id, "", 404}, {"GET", "/LiveTv/Recordings/" + id, "", 404}, {"GET", "/LiveTv/Timers/" + id, "", 204},
		{"GET", "/LiveTv/SeriesTimers/" + id, "", 404}, {"GET", "/LiveTv/LiveRecordings/x/stream", "", 404}, {"GET", "/LiveTv/LiveStreamFiles/x/stream.ts", "", 404}, {"GET", "/Channels/" + id + "/Items", "", 400},
		{"POST", "/LiveTv/TunerHosts", `{"Type":"m3u","Url":"/gibt/es/nicht.m3u8"}`, 400}, {"POST", "/LiveTv/TunerHosts", `{"Type":"dvb"}`, 400},
		{"POST", "/LiveTv/ListingProviders", `{"Type":"SchedulesDirect"}`, 501}, {"POST", "/LiveTv/ListingProviders", `{"Type":"xmltv"}`, 400},
		{"POST", "/LiveTv/Timers", "{}", 400}, {"DELETE", "/LiveTv/Timers/x", "", 404}, {"POST", "/LiveTv/SeriesTimers", "{}", 400}, {"DELETE", "/LiveTv/SeriesTimers/x", "", 404}, {"DELETE", "/LiveTv/Recordings/" + id, "", 404},
		{"POST", "/LiveTv/Tuners/x/Reset", "", 400}, {"POST", "/LiveStreams/Open", `{"OpenToken":"x"}`, 404}, {"POST", "/LiveStreams/Close?liveStreamId=x", "", 204},
	} {
		e.do(x.status, x.method, x.path, e.admin, x.body)
	}
	for _, p := range []string{"/LiveTv/TunerHosts", "/LiveTv/Timers", "/LiveTv/SeriesTimers", "/LiveTv/ListingProviders", "/LiveTv/ChannelMappings"} { // LiveTvControllerTests.AddTunerHost_Unauthorized
		e.do(401, "POST", p, "", `{"Type":"m3u"}`)
		e.do(403, "POST", p, e.guest, `{"Type":"m3u"}`)
	}
	if b, _ := os.ReadFile(file); string(b) != old {
		t.Error("livetv.xml verändert")
	}
}

func TestLiveTvGuide(t *testing.T) {
	t.Parallel()
	e := liveServer(t)
	l := e.setUp(testTuner(t))
	one, two, three := l[0], l[1], l[2]
	if one.Name != "Eins" || one.Type != dto.BaseItemKindTvChannel || one.ChannelNumber != "1" || one.CurrentProgram.Name != "Serie" || two.CurrentProgram.Name != "Film" || three.CurrentProgram != nil {
		t.Errorf("%+v", l)
	}
	// Ohne das Recht auf Live-TV ist von alldem nichts zu sehen, auch nicht über die allgemeinen Wege.
	var views, items dto.BaseItemDtoQueryResult
	has := func(l dto.List[dto.BaseItemDto]) (id string) {
		for _, v := range l {
			if dto.V(v.CollectionType) == dto.CollectionTypeLivetv {
				return v.Id.String()
			}
		}
		return ""
	}
	e.do(200, "GET", "/UserViews", e.guest, "", &views)
	view := has(views.Items)
	if view == "" {
		t.Fatal("Ansicht fehlt")
	}
	views = dto.BaseItemDtoQueryResult{}
	if e.do(200, "GET", "/UserViews", e.none, "", &views); has(views.Items) != "" {
		t.Error("Ansicht ohne Recht")
	}
	for tok, n := range map[string]int{e.guest: 3, e.none: 0} {
		for _, p := range []string{"/Items?ids=" + one.Id.String() + "," + two.Id.String() + "," + three.Id.String(), "/Items?recursive=true&includeItemTypes=LiveTvChannel"} {
			items = dto.BaseItemDtoQueryResult{}
			if e.do(200, "GET", p, tok, "", &items); len(items.Items) != n {
				t.Errorf("%s: %d statt %d", p, len(items.Items), n)
			}
		}
	}
	items = dto.BaseItemDtoQueryResult{}
	if e.do(200, "GET", "/Items?parentId="+view, e.guest, "", &items); len(items.Items) != 3 {
		t.Error(items)
	}
	e.do(401, "GET", "/Items?parentId="+view, e.none, nil)
	e.do(404, "GET", "/Items/"+one.Id.String(), e.none, nil)
	e.do(404, "GET", "/Items/"+one.Id.String()+"/PlaybackInfo", e.none, nil)
	// Die Zugangsdaten des Anbieters bekommt nur der Administrator.
	if b := e.do(200, "GET", "/System/Configuration/livetv", e.admin, nil); !strings.Contains(b, "geheim") {
		t.Error(b)
	}
	if b := e.do(200, "GET", "/System/Configuration/livetv", e.guest, nil); strings.Contains(b, "geheim") {
		t.Error(b)
	}

	count := func(p string, n int) dto.List[dto.BaseItemDto] {
		t.Helper()
		var r dto.BaseItemDtoQueryResult
		if e.do(200, "GET", p, e.guest, "", &r); r.TotalRecordCount != n {
			t.Errorf("%s: %d statt %d", p, r.TotalRecordCount, n)
		}
		return r.Items
	}
	count("/LiveTv/Programs", 7)
	count("/LiveTv/Programs?isAiring=true", 2)
	count("/LiveTv/Programs?isMovie=true", 1)
	next := count("/LiveTv/Programs?hasAired=false&channelIds="+one.Id.String(), 6)
	if next[0].Name != "Serie" || next[0].EpisodeTitle != "Teil 0" || dto.V(next[5].IndexNumber) != 6 || !next[0].StartDate.Before(next[1].StartDate.Time) {
		t.Errorf("%+v", next)
	}
	count("/LiveTv/Programs/Recommended?isAiring=true&limit=1", 2)
	var r dto.BaseItemDtoQueryResult
	if e.do(200, "POST", "/LiveTv/Programs", e.guest, fmt.Sprintf(`{"ChannelIds":[%q],"Limit":2,"Fields":["ChannelInfo"]}`, one.Id), &r); len(r.Items) != 2 || r.TotalRecordCount != 6 || r.Items[0].ChannelName != "Eins" {
		t.Error(r)
	}
	var p dto.BaseItemDto
	if e.do(200, "GET", "/LiveTv/Programs/"+next[2].Id.String(), e.guest, "", &p); p.Type != dto.BaseItemKindProgram || p.EpisodeTitle != "Teil 2" {
		t.Error(p)
	}

	// Aufnahmen: Vorgaben holen, planen, ändern, absagen.
	var d dto.SeriesTimerInfoDto
	b := e.do(200, "GET", "/LiveTv/Timers/Defaults?programId="+next[2].Id.String(), e.admin, "", &d)
	if d.Name != "Serie" || d.ChannelName != "Eins" || d.ProgramId != next[2].Id.String() {
		t.Error(d)
	}
	e.do(403, "POST", "/LiveTv/Timers", e.guest, b)
	e.do(204, "POST", "/LiveTv/Timers", e.admin, b)
	e.do(400, "POST", "/LiveTv/Timers", e.admin, b)
	var x dto.TimerInfoDtoQueryResult
	if e.do(200, "GET", "/LiveTv/Timers?isScheduled=true", e.guest, "", &x); len(x.Items) != 1 || x.Items[0].ProgramInfo == nil || x.Items[0].ProgramInfo.TimerId != x.Items[0].Id || x.Items[0].ChannelName != "Eins" || x.Items[0].Status != dto.RecordingStatusNew {
		t.Fatal(x)
	}
	if e.do(200, "GET", "/LiveTv/Programs/"+next[2].Id.String(), e.guest, "", &p); p.TimerId != x.Items[0].Id || p.Status != "New" {
		t.Error(p.TimerId, p.Status)
	}
	x.Items[0].PostPaddingSeconds = 300
	e.do(204, "POST", "/LiveTv/Timers/"+x.Items[0].Id, e.admin, x.Items[0])
	var one1 dto.TimerInfoDto
	if e.do(200, "GET", "/LiveTv/Timers/"+x.Items[0].Id, e.guest, "", &one1); one1.PostPaddingSeconds != 300 {
		t.Error(one1)
	}
	e.do(204, "DELETE", "/LiveTv/Timers/"+one1.Id, e.admin, nil)
	e.do(204, "GET", "/LiveTv/Timers/"+one1.Id, e.guest, nil)

	e.do(204, "POST", "/LiveTv/SeriesTimers", e.admin, b)
	var y dto.SeriesTimerInfoDtoQueryResult
	if e.do(200, "GET", "/LiveTv/SeriesTimers", e.guest, "", &y); len(y.Items) != 1 || y.Items[0].Name != "Serie" {
		t.Fatal(y)
	}
	x = dto.TimerInfoDtoQueryResult{}
	if e.do(200, "GET", "/LiveTv/Timers?seriesTimerId="+y.Items[0].Id, e.guest, "", &x); len(x.Items) < 4 {
		t.Error(len(x.Items))
	}
	count("/LiveTv/Programs?seriesTimerId="+y.Items[0].Id, 6)
	e.do(204, "DELETE", "/LiveTv/SeriesTimers/"+y.Items[0].Id, e.admin, nil)
	x = dto.TimerInfoDtoQueryResult{}
	if e.do(200, "GET", "/LiveTv/Timers", e.guest, "", &x); len(x.Items) != 0 {
		t.Error(x)
	}

	// Wer Live-TV nie einschaltet oder alles entfernt, sieht die Ansicht nicht.
	e.do(204, "DELETE", "/LiveTv/TunerHosts?id="+e.Config.LiveTv().TunerHosts[0].Id, e.admin, nil)
	views = dto.BaseItemDtoQueryResult{}
	if e.do(200, "GET", "/UserViews", e.guest, "", &views); has(views.Items) != "" {
		t.Error("Ansicht ohne Tuner")
	}
}

func TestLiveTvPlayback(t *testing.T) {
	t.Parallel()
	e := liveServer(t)
	l := e.setUp(testTuner(t))
	info := "/Items/" + l[0].Id.String() + "/PlaybackInfo"
	clean := func(b string) {
		t.Helper()
		if strings.Contains(b, "geheim") {
			t.Error("Adresse des Tuners sichtbar:", b)
		}
	}
	var a dto.PlaybackInfoResponse
	clean(e.do(200, "GET", info, e.guest, "", &a))
	if len(a.MediaSources) != 1 || !a.MediaSources[0].RequiresOpening || a.MediaSources[0].OpenToken == "" || a.MediaSources[0].LiveStreamId != "" {
		t.Fatalf("%+v", a)
	}
	var o dto.LiveStreamResponse
	clean(e.do(200, "POST", "/LiveStreams/Open", e.guest, fmt.Sprintf(`{"OpenToken":%q}`, a.MediaSources[0].OpenToken), &o))
	e.do(404, "POST", "/LiveStreams/Open", e.none, fmt.Sprintf(`{"OpenToken":%q}`, a.MediaSources[0].OpenToken))
	q := o.MediaSource
	if q.LiveStreamId == "" || !strings.Contains(q.Path, "/LiveTv/LiveStreamFiles/") || !q.IsInfiniteStream {
		t.Fatalf("%+v", q)
	}
	read := func(path, tok string) {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), "GET", e.h.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("X-Emby-Token", tok)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b := make([]byte, 188*100)
		if _, err := io.ReadFull(res.Body, b); err != nil || res.StatusCode != 200 || b[0] != 0x47 || res.Header.Get("Content-Type") != "video/mp2t" {
			t.Errorf("%s: %d %v %x %s", path, res.StatusCode, err, b[:4], res.Header.Get("Content-Type"))
		}
	}
	read(q.Path[strings.Index(q.Path, "/LiveTv/"):], "")
	// Der zweite Zuschauer teilt den Strom, der einzige Tuner bleibt für andere Sender belegt.
	var b dto.PlaybackInfoResponse
	clean(e.do(200, "POST", info, e.admin, `{"AutoOpenLiveStream":true}`, &b))
	if len(b.MediaSources) != 1 || b.MediaSources[0].LiveStreamId != q.LiveStreamId || b.PlaySessionId == "" {
		t.Fatalf("%+v", b)
	}
	e.do(409, "POST", "/Items/"+l[1].Id.String()+"/PlaybackInfo", e.admin, `{"AutoOpenLiveStream":true}`)
	clean(e.do(200, "POST", info, e.guest, fmt.Sprintf(`{"LiveStreamId":%q}`, q.LiveStreamId), &b))
	if e.Transcode != nil {
		read("/Videos/"+l[0].Id.String()+"/stream.ts?static=true&mediaSourceId="+q.Id+"&liveStreamId="+q.LiveStreamId, e.guest)
		e.do(404, "GET", "/Videos/"+l[0].Id.String()+"/stream.ts?static=true&mediaSourceId="+q.Id+"&liveStreamId="+q.LiveStreamId, e.none, nil)
	}
	e.do(204, "POST", "/LiveStreams/Close?liveStreamId="+q.LiveStreamId, e.guest, nil)
	if e.LiveTV.Stream(q.LiveStreamId) == nil {
		t.Error("der Strom endet mit dem ersten Zuschauer")
	}
	e.do(204, "POST", "/LiveStreams/Close?liveStreamId="+q.LiveStreamId, e.admin, nil)
	e.do(200, "POST", "/Items/"+l[1].Id.String()+"/PlaybackInfo", e.admin, `{"AutoOpenLiveStream":true}`)
}

// Eine laufende Aufnahme lässt sich von Anfang an sehen; danach ist sie ein gewöhnlicher Titel.
func TestLiveTvRecording(t *testing.T) {
	t.Parallel()
	e := liveServer(t)
	l := e.setUp(testTuner(t))
	e.LiveTV.Start()
	var d dto.SeriesTimerInfoDto
	b := e.do(200, "GET", "/LiveTv/Timers/Defaults?programId="+l[0].CurrentProgram.Id.String(), e.admin, "", &d)
	e.do(204, "POST", "/LiveTv/Timers", e.admin, b)
	var path, id string
	for range 100 {
		if p := e.LiveTV.RecordingPaths(); len(p) == 1 {
			path = p[0]
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if path == "" {
		t.Fatal("nichts aufgenommen")
	}
	var x dto.TimerInfoDtoQueryResult
	if e.do(200, "GET", "/LiveTv/Timers?isActive=true", e.guest, "", &x); len(x.Items) != 1 || x.Items[0].Status != dto.RecordingStatusInProgress {
		t.Fatal(x)
	}
	var r dto.BaseItemDtoQueryResult
	for range 200 {
		if e.do(200, "GET", "/LiveTv/Recordings?isInProgress=true", e.guest, "", &r); len(r.Items) == 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(r.Items) != 1 || r.Items[0].Type != dto.BaseItemKindRecording || r.Items[0].TimerId != x.Items[0].Id || r.Items[0].ChannelName != "Eins" {
		t.Fatalf("%+v", r.Items)
	}
	id = r.Items[0].Id.String()
	e.do(409, "DELETE", "/LiveTv/Recordings/"+id, e.admin, nil)
	var a dto.PlaybackInfoResponse
	if s := e.do(200, "GET", "/Items/"+id+"/PlaybackInfo", e.guest, "", &a); len(a.MediaSources) != 1 || !a.MediaSources[0].IsInfiniteStream || a.MediaSources[0].Id != id || a.MediaSources[0].RequiresOpening || strings.Contains(s, path) {
		t.Errorf("%s", s)
	}
	e.do(204, "DELETE", "/LiveTv/Timers/"+x.Items[0].Id, e.admin, nil)
	for range 100 {
		if len(e.LiveTV.RecordingPaths()) == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if st, err := os.Stat(path); err != nil || st.Size() < 188*50 {
		t.Error(st, err)
	}
	if e.do(200, "GET", "/Items/"+id+"/PlaybackInfo", e.guest, "", &a); a.MediaSources[0].IsInfiniteStream {
		t.Error("läuft noch")
	}
	e.do(204, "DELETE", "/LiveTv/Recordings/"+id, e.admin, nil)
	e.do(404, "GET", "/LiveTv/Recordings/"+id, e.admin, nil)
	if _, err := os.Stat(path); err != nil { // wie im Original; die Datei löscht DELETE /Items/…
		t.Error(err)
	}
}
