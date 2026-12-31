package livetv

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// testService ist ein Dienst auf einer Kopie der Referenzdatenbank.
func testService(t testing.TB) *Service {
	t.Helper()
	d := t.TempDir()
	p, err := config.NewPaths(d, filepath.Join(d, "config"), filepath.Join(d, "cache"), filepath.Join(d, "log"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../store/testdata/referenz.db")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(p.Data(), "jellyfin.db")
	if err := os.WriteFile(file, b, 0o644); err != nil {
		t.Fatal(err)
	}
	k, err := config.New(p)
	if err != nil {
		t.Fatal(err)
	}
	x, err := db.Open(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	st := store.New(x, store.Paths{Data: p.Data(), Metadata: p.Metadata()})
	view := &store.Item{ID: library.ItemID(k, dto.BaseItemKindUserView, "livetv"), Kind: dto.BaseItemKindUserView, Name: "Live TV", IsFolder: true, DateCreated: dto.Now()}
	view.Data.ViewType = "livetv"
	if err := st.Save(t.Context(), view); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Config: k, Store: st, Bus: &event.Bus{}, Log: slog.New(slog.NewTextHandler(t.Output(), nil)), Version: "12.4.0",
		View: func(context.Context) (*store.Item, error) { return view, nil }})
	t.Cleanup(s.Close)
	return s
}

func use(t testing.TB, s *Service, f func(c *dto.LiveTvOptions)) {
	t.Helper()
	if err := s.edit(func(c *dto.LiveTvOptions) error { f(c); return nil }); err != nil {
		t.Fatal(err)
	}
}

func tuner(typ, address string) dto.TunerHostInfo {
	var t dto.TunerHostInfo
	t.SetDefaults()
	t.Type, t.Url = typ, address
	return t
}

func xmltvSource(path string) dto.ListingsProviderInfo {
	var p dto.ListingsProviderInfo
	p.SetDefaults()
	p.Type, p.Path, p.Id = xmltvType, path, dto.NewID().String()
	return p
}

func TestM3U(t *testing.T) {
	t.Parallel()
	l, err := parseM3U(strings.NewReader("\ufeff#EXTM3U\r\n"+
		`#EXTINF:-1 tvg-id="eins.de" tvg-chno="1" tvg-logo="http://x/1.png" group-title="Nachrichten",Das Erste`+"\r\n#EXTVLCOPT:x\r\nhttp://user:geheim@x/1.ts\r\n"+
		"#EXTINF:0,2 - Zweites\nhttps://x/2\n"+
		"#EXTINF:0,Böse\nfile:///etc/passwd\n#EXTINF:0,Pfad\n/etc/passwd\n"+
		"#EXTINF:0,Doppelt\nhttps://x/2\n"+
		"#EXTINF:0,Ohne Nummer\nrtsp://x/live.sdp\n"), "m3u_p", "t", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range l {
		got = append(got, fmt.Sprintf("%s|%s|%s|%s|%s", c.Number, c.Name, c.Group, c.ImageURL, c.TunerChannelID))
	}
	want := []string{"1|Das Erste|Nachrichten|http://x/1.png|eins.de", "2|Zweites|||", "|Ohne Nummer|||"}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Errorf("Sender %d: %q statt %q", i, got, want[i])
		}
	}
	if len(l) != 3 || l[0].ID != "m3u_p"+md5("http://user:geheim@x/1.ts") {
		t.Errorf("Kennungen: %+v", l)
	}
}

func TestM3USource(t *testing.T) {
	t.Parallel()
	s := testService(t)
	for _, x := range []struct {
		path   string
		direct bool
	}{{"1234.m3u8", false}, {"1234.m3u8?token=abc", false}, {"1234.mpd", false}, {"1234.ts", true}, {"1234", true}} {
		h := tuner("m3u", "http://example.com/list")
		q := m3uTuner{s}.source(&h, &Channel{Path: "http://example.com/live/" + x.path})
		if q.SupportsDirectPlay != x.direct {
			t.Errorf("%s: direkt = %v", x.path, q.SupportsDirectPlay)
		}
	}
}

func hdServer(t *testing.T, dir string) string {
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := os.ReadFile(filepath.Join("testdata", dir, filepath.Base(r.URL.Path)))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(bytes.ReplaceAll(b, []byte("http://"+dir+":80"), []byte("http://"+r.Host)))
	}))
	t.Cleanup(h.Close)
	return h.URL
}

func TestHDHomeRun(t *testing.T) {
	t.Parallel()
	s := testService(t)
	h := hdHomeRun{s}
	prime := tuner("hdhomerun", hdServer(t, "192.168.1.182"))
	d, err := h.device(t.Context(), &prime, true)
	if err != nil || d.FriendlyName != "HDHomeRun PRIME" || d.ModelNumber != "HDHR3-CC" || d.FirmwareName != "hdhomerun3_cablecard" || d.FirmwareVersion != "20160630atest2" || d.DeviceID != "FFFFFFFF" || d.TunerCount != 3 {
		t.Fatalf("Gerät: %+v, %v", d, err)
	}
	l, err := h.load(t.Context(), &prime)
	if err != nil || len(l) != 6 || l[0].Number != "4.1" || l[0].Name != "WCMH-DT" || !*l[0].IsHD || !*l[0].IsFavorite || *l[1].IsHD || l[0].Path != "http://192.168.1.111:5004/auto/v4.1" || l[0].ID != "hdhr_4.1" {
		t.Fatalf("Sender: %+v, %v", l, err)
	}
	prime.ImportFavoritesOnly = true
	if l, err = h.load(t.Context(), &prime); err != nil || len(l) != 1 {
		t.Errorf("Favoriten: %+v, %v", l, err)
	}
	q, err := h.sources(t.Context(), &prime, &l[0])
	if err != nil || len(q) != 1 || q[0].Id != "native_"+md5("4.1")+"_"+md5(prime.Url) || *q[0].Bitrate != 15_448_000 {
		t.Errorf("Quellen: %+v, %v", q, err)
	}
	if q, shared, err := h.stream(t.Context(), &prime, &l[0], q[0].Id); err != nil || !shared || q.Path != l[0].Path {
		t.Errorf("Strom: %+v, %v", q, err)
	}

	dual := tuner("hdhomerun", hdServer(t, "10.10.10.100"))
	if d, err = h.device(t.Context(), &dual, true); err != nil || d.FriendlyName != "HDHomeRun DUAL" || d.ModelNumber != "HDHR3-US" || d.DeviceID != "10xxxxx5" || d.TunerCount != 2 || d.LineupURL != "" {
		t.Errorf("Gerät: %+v, %v", d, err)
	}
	if _, err = h.load(t.Context(), &dual); err == nil {
		t.Error("ungültige Senderliste angenommen")
	}
	if _, err = h.device(t.Context(), &dto.TunerHostInfo{}, true); err == nil {
		t.Error("leere Adresse angenommen")
	}
	if i, err := h.info(t.Context(), dual.Url); err != nil || i.Type != "hdhomerun" || i.FriendlyName != "HDHomeRun DUAL" || i.TunerCount != 2 || i.DeviceId != "10xxxxx5" {
		t.Errorf("Angaben: %+v, %v", i, err)
	}
}

var day = time.Date(2022, 11, 4, 0, 0, 0, 0, time.UTC)

func read(t *testing.T, text string) []*Program {
	t.Helper()
	var l []*Program
	p := xmltvSource("x")
	if err := readPrograms(strings.NewReader(text), &p, "en", map[string]bool{"3297": true}, day, day.AddDate(0, 0, 1), func(_ string, x *Program) { l = append(l, x) }); err != nil {
		t.Fatal(err)
	}
	return l
}

func readFile(t *testing.T, name string) *Program {
	t.Helper()
	b, err := os.ReadFile("testdata/xmltv/" + name + ".xml")
	if err != nil {
		t.Fatal(err)
	}
	l := read(t, string(b))
	if len(l) != 1 {
		t.Fatalf("%s: %d Sendungen", name, len(l))
	}
	if !strings.HasPrefix(l[0].Etag, etagPrefix) || l[0].ChannelID != "3297" {
		t.Errorf("%s: %+v", name, l[0])
	}
	return l[0]
}

func TestXMLTVFiles(t *testing.T) {
	t.Parallel()
	if p := readFile(t, "notitle"); p.Name != nil || p.SeriesID != "" || p.EpisodeTitle != nil || !p.IsSports || p.ImageURL != "https://domain.tld/image.png" {
		t.Errorf("ohne Titel: %+v", p)
	}
	if p := readFile(t, "emptycategory"); slices.Contains(p.Genres, "") {
		t.Errorf("leere Kategorie: %q", p.Genres)
	}
	if p := readFile(t, "no-optional-elements"); *p.Name != "Programme Without Icon Or Rating" || p.ImageURL+p.ThumbURL+p.BackdropURL+p.OfficialRating != "" {
		t.Errorf("ohne Bild: %+v", p)
	}
	b, _ := os.ReadFile("testdata/xmltv/no-optional-elements.xml")
	if l, err := readChannels(bytes.NewReader(b), "en"); err != nil || len(l) != 1 || l[0].ID != "3297" || l[0].Name != "Channel Without Icon" || l[0].Number != "3297" || l[0].ImageURL != "" {
		t.Errorf("Sender: %+v, %v", l, err)
	}
	base := readFile(t, "etag-base").Etag
	for _, n := range []string{"title-change", "description-change", "icon-change", "category-change", "progid-change"} {
		if readFile(t, "etag-"+n).Etag == base {
			t.Errorf("%s ändert den Prüfwert nicht", n)
		}
	}
	for _, n := range []string{"reordered", "unknown-field"} {
		if readFile(t, "etag-"+n).Etag != base {
			t.Errorf("%s ändert den Prüfwert", n)
		}
	}
	if !sameEtag(base, base) || sameEtag(base, base+"0") || sameEtag("sd-1", "sd-1") {
		t.Error("Vergleich der Prüfwerte")
	}
}

func TestXMLTVFields(t *testing.T) {
	t.Parallel()
	l := read(t, `<?xml version="1.0" encoding="ISO-8859-1"?><!DOCTYPE tv SYSTEM "xmltv.dtd" [<!ENTITY a "aaaa"><!ENTITY b SYSTEM "file:///etc/passwd">]><tv>
<programme channel="3297" start="20221104130000 +0100" stop="20221104140000 +0100"><title lang="de">Titel</title><title lang="en">Title &amp; &b;</title>
<sub-title>Folge</sub-title><category lang="de">Nachrichten</category><category lang="en">News</category><new/><live/><previously-shown start="2020"/>
<episode-num system="xmltv_ns">1 . 4/10 . 0/2</episode-num><episode-num system="thetvdb.com">series/81189</episode-num><episode-num system="imdb.com">episode/tt1</episode-num>
<image type="still">http://x/s</image><image type="backdrop">http://x/b</image><date>2019</date></programme>
<programme channel="3297" start="20221104150000" stop="20221104160000"><title>Film</title><category>Movie</category><episode-num system="SxxExx">S01E02</episode-num><previously-shown/></programme>
<programme channel="3297" start="20221106150000" stop="20221106160000"><title>Zu spät</title></programme>
<programme channel="fremd" start="20221104150000" stop="20221104160000"><title>Anderer Sender</title></programme></tv>`)
	if len(l) != 2 {
		t.Fatalf("%d Sendungen", len(l))
	}
	p := l[0]
	if *p.Name != "Title & &b;" || *p.EpisodeTitle != "Folge" || !slices.Equal(p.Genres, []string{"News"}) || !p.IsNews || !p.IsLive || p.IsRepeat || !p.IsSeries || *p.Season != 2 || *p.Episode != 5 ||
		p.SeriesProviderIDs["tvdb"] != "81189" || p.ProviderIDs["imdb"] != "tt1" || p.ThumbURL != "http://x/s" || p.BackdropURL != "http://x/b" || *p.ProductionYear != 2019 {
		t.Errorf("Serie: %+v", p)
	}
	if p.ID != "3297_2022-11-04T13:00:00.0000000+01:00" || !p.Start.Equal(day.Add(12*time.Hour)) || p.SeriesID != md5("Title & &b;") || p.ShowID != md5("-5") {
		t.Errorf("Kennungen: %+v", p)
	}
	if p = l[1]; !p.IsMovie || p.IsSeries || p.Episode != nil || !p.IsRepeat || p.ID != "3297_2022-11-04T15:00:00.0000000+00:00" {
		t.Errorf("Film: %+v", p)
	}
	for _, bad := range []string{"", "<html></html>", "<tv><programme channel='3297' start='20221104130000' stop='20221104140000'><title>"} {
		x := xmltvSource("x")
		if err := readPrograms(strings.NewReader(bad), &x, "", map[string]bool{"3297": true}, day, day.AddDate(0, 0, 1), func(string, *Program) {}); err == nil && bad != "" {
			t.Errorf("%q angenommen", bad)
		}
	}
}

func TestListingsCache(t *testing.T) {
	t.Parallel()
	s := testService(t)
	var broken atomic.Bool
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		b, _ := os.ReadFile("testdata/xmltv/etag-base.xml")
		z := gzip.NewWriter(w)
		_, _ = z.Write(b)
		_ = z.Close()
	}))
	defer h.Close()
	p := xmltvSource(h.URL + "/etag-base.xml")
	file, err := s.xmltv(t.Context(), &p)
	if err != nil {
		t.Fatal(err)
	}
	// Die Sender werden erst neu gelesen, wenn sich die Datei ändert
	first, err := s.guideChannels(t.Context(), &p, false)
	if err != nil {
		t.Fatal(err)
	}
	if g, err := s.guideChannels(t.Context(), &p, false); err != nil || g != first {
		t.Errorf("unveränderte Datei neu gelesen: %v", err)
	}
	now := time.Now().Add(-time.Minute)
	_ = os.Chtimes(file, now, now)
	if g, err := s.guideChannels(t.Context(), &p, false); err != nil || g == first {
		t.Errorf("geänderte Datei nicht gelesen: %v", err)
	}
	if b, _ := os.ReadFile(file); !bytes.HasPrefix(b, []byte("<tv")) {
		t.Errorf("nicht entpackt: %q", b)
	}
	broken.Store(true)
	old := time.Now().AddDate(0, 0, -1)
	_ = os.Chtimes(file, old, old)
	if again, err := s.xmltv(t.Context(), &p); err != nil || again != file {
		t.Errorf("nach einem Fehler gilt nicht die vorige Datei: %v", err)
	}
	q := xmltvSource(h.URL + "/neu.xml")
	if _, err := s.xmltv(t.Context(), &q); err == nil || strings.Contains(err.Error(), "neu.xml") {
		t.Errorf("Fehler: %v", err)
	}
	broken.Store(false)
	if _, err := s.xmltv(t.Context(), &q); err == nil {
		t.Error("keine Pause nach dem Fehler")
	}
	if _, err := s.SaveListings(q); err != nil {
		t.Fatal(err)
	}
	if _, err := s.xmltv(t.Context(), &q); err != nil {
		t.Errorf("nach dem Speichern: %v", err)
	}
}

func TestGuide(t *testing.T) {
	t.Parallel()
	s := testService(t)
	now := time.Now().UTC().Truncate(time.Second)
	at := func(d time.Duration) string { return now.Add(d).Format("20060102150405 -0700") }
	var list, guide atomic.Value
	list.Store("#EXTM3U\n#EXTINF:-1 tvg-chno=\"5\",Fünf\nhttp://x/5.ts\n#EXTINF:-1 tvg-chno=\"10\",Zehn\nhttp://x/10.ts\n")
	guide.Store(`<tv><channel id="a"><display-name>Fünf</display-name><icon src="http://x/logo.png"/></channel><channel id="b"><display-name>Anders</display-name></channel>
<programme channel="a" start="` + at(-10*time.Minute) + `" stop="` + at(20*time.Minute) + `"><title>Jetzt</title><category>Kids</category><rating><value>TV-14</value></rating></programme>
<programme channel="a" start="` + at(20*time.Minute) + `" stop="` + at(50*time.Minute) + `"><title>Danach</title><sub-title>Teil</sub-title></programme>
<programme channel="b" start="` + at(0) + `" stop="` + at(time.Hour) + `"><title>Zugeordnet</title></programme></tv>`)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := &list
		if r.URL.Path == "/guide" {
			v = &guide
		}
		if v.Load() == "" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(v.Load().(string)))
	}))
	defer h.Close()
	k, err := s.SaveTuner(t.Context(), tuner("m3u", h.URL+"/list"))
	if err != nil {
		t.Fatal(err)
	}
	g := xmltvSource(h.URL + "/guide")
	g.Id = ""
	p, err := s.SaveListings(g)
	if err != nil {
		t.Fatal(err)
	}
	infos, err := s.Channels(t.Context(), true)
	if err != nil || len(infos) != 2 || infos[0].ImageURL != "http://x/logo.png" {
		t.Fatalf("Sender: %+v, %v", infos, err)
	}
	if m, err := s.SetMapping(t.Context(), p.Id, infos[1].ID, "b"); err != nil || m.ProviderChannelName != "Anders" || m.Name != "10 Zehn" {
		t.Fatalf("Zuordnung: %+v, %v", m, err)
	}
	if err := s.RefreshGuide(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	find := func(kind store.Kind) (l []*store.Item) {
		l, _, err := s.Store.Find(t.Context(), &store.Query{IncludeTypes: []store.Kind{kind}, OrderBy: []store.Order{{By: dto.ItemSortBySortName}}}, store.LoadAll)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	c := find(dto.BaseItemKindLiveTvChannel)
	view, _ := s.View(t.Context())
	if len(c) != 2 || c[0].Name != "Fünf" || c[0].SortName != "0000000005.00000-Fünf" || c[0].TopParentID != view.ID || c[0].Data.Number != "5" || c[0].ProviderIDs[serviceTag] != ServiceName ||
		c[0].Image(dto.ImageTypePrimary, 0) == nil || !slices.Contains(c[0].Tags, "Kids") {
		t.Fatalf("Sender: %+v", c)
	}
	l := find(dto.BaseItemKindLiveTvProgram)
	if len(l) != 3 || l[1].Name != "Jetzt" || l[1].ChannelID != c[0].ID || l[1].TopParentID != view.ID || !l[1].IsVirtualItem || l[2].ChannelID != c[1].ID || !l[0].IsSeries || l[0].EpisodeTitle != "Teil" {
		t.Fatalf("Sendungen: %+v", l)
	}
	saved := l[1].DateLastSaved
	if err := s.RefreshGuide(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if l = find(dto.BaseItemKindLiveTvProgram); len(l) != 3 || l[1].DateLastSaved != saved {
		t.Error("eine unveränderte Sendung wurde neu geschrieben")
	}

	// Ein Ausfall löscht nichts, eine kürzere Liste schon.
	list.Store("")
	if err := s.RefreshGuide(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if c = find(dto.BaseItemKindLiveTvChannel); len(c) != 2 {
		t.Errorf("nach einem Ausfall: %d Sender", len(c))
	}
	list.Store("#EXTM3U\n#EXTINF:-1 tvg-chno=\"5\",Fünf\nhttp://x/5.ts\n")
	if err := s.RefreshGuide(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if c, l = find(dto.BaseItemKindLiveTvChannel), find(dto.BaseItemKindLiveTvProgram); len(c) != 1 || len(l) != 2 {
		t.Errorf("nach dem Kürzen: %d Sender, %d Sendungen", len(c), len(l))
	}
	if err := s.DeleteListings(p.Id); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTuner(k.Id); err != nil || s.Enabled() {
		t.Errorf("Tuner nicht gelöscht: %v", err)
	}
}
