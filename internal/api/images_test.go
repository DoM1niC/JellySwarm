package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	_ "golang.org/x/image/webp"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func testPicture(w, h int, c color.Color) image.Image {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range w * h {
		m.Set(i%w, i/w, c)
	}
	return m
}

func jpegBytes(w, h int) []byte {
	var b bytes.Buffer
	_ = jpeg.Encode(&b, testPicture(w, h, color.RGBA{200, 90, 30, 255}), nil)
	return b.Bytes()
}

func pngBytes(w, h int) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, testPicture(w, h, color.RGBA{20, 60, 30, 100}))
	return b.Bytes()
}

// imageServer ist ein Testserver mit Bildverarbeitung.
func imageServer(t testing.TB) (*Server, *httptest.Server) {
	return testServer(t, func(d *Deps) {
		ffmpeg, _ := exec.LookPath("ffmpeg")
		d.Images = images.New(images.Config{CacheDir: filepath.Join(d.Config.Cache(), "images"), FFmpeg: ffmpeg, Logger: d.Log})
		d.Library = library.New(library.Deps{Config: d.Config, Store: d.Store, Bus: d.Bus, Images: d.Images, Log: d.Log})
		t.Cleanup(d.Library.Close)
	})
}

// give legt Bilddateien im Metadaten-Ordner ab und trägt sie bei einem Eintrag ein.
func give(t testing.TB, s *Server, i *store.Item, pictures ...any) {
	t.Helper()
	i.Images = nil
	for n := 0; n < len(pictures); n += 2 {
		kind, b := pictures[n].(dto.ImageType), pictures[n+1].([]byte)
		_, ext := images.Sniff(b)
		path := filepath.Join(s.Config.Metadata(), "library", i.ID.String()[:2], i.ID.String(), fmt.Sprintf("%s%d%s", strings.ToLower(string(kind)), n, ext))
		if err := config.WriteFile(path, b); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		i.Images = append(i.Images, store.Image{Type: kind, Path: path, DateModified: dto.At(st.ModTime())})
	}
	if err := s.Store.SaveImages(t.Context(), i); err != nil {
		t.Fatal(err)
	}
}

const inception = "2a64279848912db4d6b2331bbd816ec5"

func itemOf(t testing.TB, s *Server, id string) *store.Item {
	t.Helper()
	x, err := dto.ParseID(id)
	if err != nil {
		t.Fatal(err)
	}
	i, err := s.Store.Item(t.Context(), x)
	if err != nil || i == nil {
		t.Fatal(id, err)
	}
	return i
}

func namedItem(t testing.TB, s *Server, kind store.Kind, name string) *store.Item {
	t.Helper()
	m, err := s.Store.ItemsByNames(t.Context(), kind, []string{name}, store.LoadAll)
	if err != nil || m[name] == nil {
		t.Fatal(name, err)
	}
	return m[name]
}

func dimensions(b []byte) string {
	c, art, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return "kein Bild"
	}
	return fmt.Sprintf("%s %d×%d", art, c.Width, c.Height)
}

// TestItemImage prüft die Antworten, die ein echter Jellyfin 12.4 auf dieselben Anfragen gibt.
func TestItemImage(t *testing.T) {
	t.Parallel()
	s, h := imageServer(t)
	i := itemOf(t, s, inception)
	give(t, s, i, dto.ImageTypePrimary, jpegBytes(140, 210), dto.ImageTypeBackdrop, jpegBytes(384, 216), dto.ImageTypeLogo, pngBytes(200, 29))
	drama := namedItem(t, s, dto.BaseItemKindGenre, "Drama")
	give(t, s, drama, dto.ImageTypePrimary, pngBytes(60, 60))
	rock := namedItem(t, s, dto.BaseItemKindMusicGenre, "Rock")
	give(t, s, rock, dto.ImageTypePrimary, pngBytes(60, 60))
	give(t, s, namedItem(t, s, dto.BaseItemKindPerson, "Al Pacino"), dto.ImageTypePrimary, jpegBytes(60, 90))
	give(t, s, namedItem(t, s, dto.BaseItemKindStudio, "AMC"), dto.ImageTypeThumb, jpegBytes(160, 90))
	give(t, s, namedItem(t, s, dto.BaseItemKindMusicArtist, "Testkünstler"), dto.ImageTypePrimary, jpegBytes(80, 80))

	item := "/Items/" + inception + "/Images/"
	missing := func(name, kind string) string { return `"` + name + " does not have an image of type " + kind + `"` }
	for _, x := range []struct {
		path   string
		status int
		want   string // Art und Maße oder Anfang der Antwort
	}{
		{item + "Primary", 200, "jpeg 140×210"},
		{item + "primary?maxWidth=30", 200, "jpeg 30×45"},
		{item + "0?maxWidth=30&format=Webp", 200, "webp 30×45"},
		{item + "Primary?fillWidth=20&fillHeight=20&quality=96", 200, "jpeg 20×30"},
		{item + "Primary/0?width=10", 200, "jpeg 10×15"},
		{item + "Primary/1?width=10", 404, missing("Inception", "Primary")},
		{item + "Primary/-1", 404, missing("Inception", "Primary")},
		{item + "Primary?imageIndex=1", 404, missing("Inception", "Primary")},
		{item + "Banner", 404, missing("Inception", "Banner")},
		{item + "Quatsch", 400, `{"type":`},
		{item + "Primary?width=abc", 400, `{"type":`},
		{item + "Primary?format=quatsch&width=50", 200, "jpeg 50×75"},
		{item + "Chapter/0", 404, missing("Inception", "Chapter")},
		{item + "Chapter/99", 404, missing("Inception", "Chapter")},
		{item + "Backdrop/0/abcdef/Jpg/320/200/40/7", 200, "jpeg 320×180"},
		{item + "Backdrop/0/abcdef/quatsch/320/200/0/0", 400, `{"type":`},
		{item + "Logo?width=100", 200, "png 100×14"},
		{"/Items/00000000000000000000000000000001/Images/Primary", 404, `{"type":`},
		{"/Items/keine-id/Images/Primary", 400, `{"type":`},
		{"/Genres/Drama/Images/Primary", 200, "png 60×60"},
		{"/genres/Drama/images/primary/0?width=10", 200, "png 10×10"},
		{"/Genres/Drama/Images/Thumb", 404, missing("Drama", "Thumb")},
		{"/MusicGenres/Rock/Images/Primary", 200, "png 60×60"},
		{"/Persons/Al%20Pacino/Images/Primary?maxWidth=10", 200, "jpeg 10×15"},
		{"/Persons/GibtEsNicht/Images/Primary", 404, `{"type":`},
		{"/Studios/AMC/Images/Thumb?width=100", 200, "jpeg 100×56"},
		{"/Artists/Testk%C3%BCnstler/Images/Primary/0", 200, "jpeg 80×80"},
		{"/Artists/TESTKUNSTLER/Images/Primary/0", 200, "jpeg 80×80"},
		{"/Artists/Testk%C3%BCnstler/Images/Thumb/0", 404, missing("Testkünstler", "Thumb")},
	} {
		if strings.Contains(x.want, "webp") {
			if _, err := exec.LookPath("ffmpeg"); err != nil {
				continue
			}
		}
		st, k, b := call(t, h, "GET", x.path, "", "")
		got := dimensions(b)
		if st != 200 {
			got = string(b)
		}
		if st != x.status || !strings.HasPrefix(got, x.want) {
			t.Errorf("%s: %d %.200s, erwartet %d %s", x.path, st, got, x.status, x.want)
		}
		st2, k2, b2 := call(t, h, "HEAD", x.path, "", "")
		if st2 != st || len(b2) > 0 || st == 200 && k2.Get("Content-Length") != fmt.Sprint(len(b)) || k2.Get("Content-Type") != k.Get("Content-Type") {
			t.Errorf("HEAD %s: %d %v", x.path, st2, k2)
		}
	}

	_, k, _ := call(t, h, "GET", item+"Primary?maxWidth=30", "", "")
	for name, want := range map[string]string{"Cache-Control": "public", "Content-Type": "image/jpeg", "Content-Disposition": "attachment", "Vary": "Accept",
		"transferMode.dlna.org": "Interactive", "realTimeInfo.dlna.org": "DLNA.ORG_TLAG=*", "ETag": ""} {
		if got := k.Get(name); got != want {
			t.Errorf("%s: %q, erwartet %q", name, got, want)
		}
	}
	if k.Get("Age") == "" || k.Get("Last-Modified") == "" {
		t.Error("Alter und Änderungszeit fehlen:", k)
	}
	_, k, _ = call(t, h, "GET", item+"Backdrop/0/abcdef/Jpg/320/200/40/7", "", "")
	if k.Get("ETag") != `"abcdef"` || k.Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Error("mit Kennzeichen:", k)
	}

	// Bild eingetragen, Datei fehlt
	if err := os.Remove(i.Images[0].Path); err != nil {
		t.Fatal(err)
	}
	if st, k, _ := call(t, h, "GET", item+"Primary", "", ""); st != 404 || strings.Contains(k.Get("Cache-Control"), "public") {
		t.Error("fehlende Datei:", st, k)
	}
	// Kein Bild, obwohl eingetragen: Dateien anderer Art gehen nie hinaus
	i.Images[0].Path = filepath.Join(s.Config.Data(), "jellyfin.db")
	if err := s.Store.SaveImages(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := call(t, h, "GET", item+"Primary", "", ""); st != 404 {
		t.Error("Datenbank als Bild:", st)
	}
}

// TestItemImageAccess: Ohne Anmeldung ist jedes Bild zu haben, ein angemeldeter Benutzer bekommt nur die seiner Bibliotheken.
func TestItemImageAccess(t *testing.T) {
	t.Parallel()
	s, h := imageServer(t)
	give(t, s, itemOf(t, s, inception), dto.ImageTypePrimary, jpegBytes(20, 30))
	tok, u := token(t, s)
	u.Policy.IsAdministrator, u.Policy.EnableAllFolders = false, false
	if err := s.Store.SaveUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	path := "/Items/" + inception + "/Images/Primary"
	if st, _, _ := call(t, h, "GET", path, "", ""); st != 200 {
		t.Error("ohne Anmeldung:", st)
	}
	if st, _, _ := call(t, h, "GET", path, tok, ""); st != 404 {
		t.Error("gesperrte Bibliothek:", st)
	}
	if st, _, b := call(t, h, "GET", "/Items/"+inception+"/Images", "", ""); st != 401 || len(b) > 0 {
		t.Errorf("Liste ohne Anmeldung: %d %s", st, b)
	}
	for _, x := range [][2]string{{"POST", path}, {"DELETE", path}, {"POST", path + "/0/Index?newIndex=1"}, {"POST", "/Branding/Splashscreen"}, {"DELETE", "/Branding/Splashscreen"}} {
		if st, _, _ := call(t, h, x[0], x[1], "", ""); st != 401 {
			t.Errorf("%s %s ohne Anmeldung: %d", x[0], x[1], st)
		}
		if st, _, _ := call(t, h, x[0], x[1], tok, ""); st != 403 {
			t.Errorf("%s %s als Benutzer: %d", x[0], x[1], st)
		}
	}
}

// upload schickt ein Bild so, wie es die Weboberfläche tut.
func upload(t testing.TB, h *httptest.Server, path, token, contentType, body string) (int, string) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, h.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", `MediaBrowser Client="Test", Device="Test", DeviceId="test", Version="1", Token="`+token+`"`)
	r.Header.Set("Content-Type", contentType)
	a, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(a.Body)
	return a.StatusCode, b.String()
}

func infos(t testing.TB, h *httptest.Server, id, token string) []dto.ImageInfo {
	t.Helper()
	st, _, b := call(t, h, "GET", "/Items/"+id+"/Images", token, "")
	var l []dto.ImageInfo
	if err := json.Unmarshal(b, &l); err != nil || st != 200 {
		t.Fatalf("Liste der Bilder: %d %s %v", st, b, err)
	}
	return l
}

func TestEditItemImages(t *testing.T) {
	t.Parallel()
	s, h := imageServer(t)
	tok, _ := token(t, s)
	give(t, s, itemOf(t, s, inception))
	var events []event.ItemsChanged
	event.On(s.Bus, func(e event.ItemsChanged) { events = append(events, e) })
	b64 := base64.StdEncoding.EncodeToString
	path := "/Items/" + inception + "/Images/"

	if _, _, b := call(t, h, "GET", "/Items/"+inception+"/Images", tok, ""); string(b) != "[]" {
		t.Errorf("ohne Bilder: %s", b)
	}
	const evil = `<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><image href="http://192.168.1.1/x"/></svg>`
	for _, x := range []struct{ path, art, body, want string }{
		{path + "Primary", "text/plain", b64(jpegBytes(10, 10)), `400 "Incorrect ContentType."`},
		{path + "Primary", "image/jpeg", "das ist kein base64!", `400 "Image is not valid base64."`},
		{path + "Primary", "image/jpeg", "", `400 "Unsupported image."`},
		{path + "Primary", "image/jpeg", b64([]byte("<html>kein Bild</html>")), `400 "Unsupported image."`},
		{path + "Logo", "image/svg+xml", b64([]byte(evil)), `400 "Unsupported image."`},
		{path + "Chapter", "image/jpeg", b64(jpegBytes(10, 10)), `400 {`},
		{path + "Quatsch", "image/jpeg", b64(jpegBytes(10, 10)), `400 {`},
		{"/Items/00000000000000000000000000000001/Images/Primary", "image/jpeg", b64(jpegBytes(10, 10)), `404 {`},
	} {
		if st, b := upload(t, h, x.path, tok, x.art, x.body); !strings.HasPrefix(fmt.Sprint(st, " ", b), x.want) {
			t.Errorf("%s %s: %d %s, erwartet %s", x.path, x.art, st, b, x.want)
		}
	}
	if len(events) > 0 || len(itemOf(t, s, inception).Images) > 0 {
		t.Fatal("abgelehnte Bilder dürfen nichts ändern")
	}

	// Die Endung folgt dem Inhalt, nicht der Angabe; Umbrüche und Leerzeichen stören nicht.
	body := b64(pngBytes(40, 60))
	if st, b := upload(t, h, path+"Primary", tok, "image/jpeg", body[:20]+"\r\n \t"+body[20:]); st != 204 {
		t.Fatal("Poster:", st, b)
	}
	for _, w := range []int{100, 200, 300} {
		if st, b := upload(t, h, path+"Backdrop/7", tok, "image/jpeg; charset=utf-8", b64(jpegBytes(w, 50))); st != 204 {
			t.Fatal("Hintergrund:", st, b)
		}
	}
	if len(events) != 4 || events[0].Reason != event.ReasonImages || events[0].Updated[0].ID.String() != inception {
		t.Errorf("Ereignisse: %+v", events)
	}
	show := func() string {
		var l []string
		for _, x := range infos(t, h, inception, tok) {
			if x.ImageTag == "" || x.Size == 0 || x.BlurHash == "" {
				t.Errorf("unvollständig: %+v", x)
			}
			l = append(l, fmt.Sprintf("%s %v %d×%d", x.ImageType, dto.V(x.ImageIndex), dto.V(x.Width), dto.V(x.Height)))
		}
		return strings.Join(l, ", ")
	}
	if got := show(); got != "Primary 0 40×60, Backdrop 0 100×50, Backdrop 1 200×50, Backdrop 2 300×50" {
		t.Error("nach dem Hochladen:", got)
	}
	l := infos(t, h, inception, tok)
	if l[0].ImageIndex != nil || filepath.Ext(l[0].Path) != ".png" || !strings.HasPrefix(l[0].Path, s.Config.Metadata()) {
		t.Errorf("Poster: %+v", l[0])
	}

	// Umsortieren tauscht die Inhalte, die Dateinamen bleiben.
	if st, _, b := call(t, h, "POST", path+"Backdrop/0/Index?newIndex=2", tok, ""); st != 204 {
		t.Error("Umsortieren:", st, string(b))
	}
	if got := show(); got != "Primary 0 40×60, Backdrop 0 300×50, Backdrop 1 200×50, Backdrop 2 100×50" {
		t.Error("nach dem Umsortieren:", got)
	}
	if n := infos(t, h, inception, tok); n[1].Path != l[1].Path || n[1].ImageTag == l[1].ImageTag {
		t.Error("Pfad muss bleiben, Kennzeichen sich ändern:", l[1], n[1])
	}
	for p, want := range map[string]int{"Backdrop/0/Index?newIndex=9": 204, "Backdrop/0/Index?newIndex=-1": 204, "Backdrop/0/Index": 400, "Primary/0/Index?newIndex=1": 400} {
		if st, _, _ := call(t, h, "POST", path+p, tok, ""); st != want {
			t.Errorf("%s: %d, erwartet %d", p, st, want)
		}
	}

	for _, p := range []string{"Backdrop/1", "Primary", "Banner", "Backdrop/9", "Backdrop/-1", "Chapter/0"} {
		if st, _, b := call(t, h, "DELETE", path+p, tok, ""); st != 204 {
			t.Errorf("Löschen %s: %d %s", p, st, b)
		}
	}
	if got := show(); got != "Backdrop 0 300×50, Backdrop 1 100×50" {
		t.Error("nach dem Löschen:", got)
	}
	for n, gone := range []bool{true, false, true, false} {
		if _, err := os.Stat(l[n].Path); (err != nil) != gone {
			t.Error("Datei", l[n].Path, err)
		}
	}
}

func TestChapterImages(t *testing.T) {
	t.Parallel()
	s, h := imageServer(t)
	tok, _ := token(t, s)
	i := itemOf(t, s, inception)
	dir := filepath.Join(s.Config.Metadata(), "library", "2a", inception, "chapters")
	chapters := []store.Chapter{{Name: "Eins"}, {Name: "Zwei", StartPositionTicks: 10}, {Name: "Ohne Bild", StartPositionTicks: 20}}
	for n, w := range []int{40, 80} {
		chapters[n].ImagePath, chapters[n].ImageDateModified = filepath.Join(dir, fmt.Sprintf("%d.jpg", n)), dto.Now()
		if err := config.WriteFile(chapters[n].ImagePath, jpegBytes(w, 20)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Store.SaveChapters(t.Context(), i.ID, chapters); err != nil {
		t.Fatal(err)
	}
	get := func(n int) string {
		st, _, b := call(t, h, "GET", fmt.Sprintf("/Items/%s/Images/Chapter/%d", inception, n), "", "")
		if st != 200 {
			return fmt.Sprint(st)
		}
		return dimensions(b)
	}
	if got := []string{get(0), get(1), get(2)}; strings.Join(got, ", ") != "jpeg 40×20, jpeg 80×20, 404" {
		t.Error(got)
	}
	if st, _, b := call(t, h, "POST", "/Items/"+inception+"/Images/Chapter/1/Index?newIndex=0", tok, ""); st != 204 || get(0) != "jpeg 80×20" || get(1) != "jpeg 40×20" {
		t.Error("Umsortieren:", st, string(b), get(0), get(1))
	}
	if st, _, _ := call(t, h, "DELETE", "/Items/"+inception+"/Images/Chapter/0", tok, ""); st != 204 || get(0) != "404" || get(1) != "jpeg 40×20" {
		t.Error("Löschen:", st, get(0), get(1))
	}
	m, err := s.Store.Chapters(t.Context(), i.ID)
	if l := m[i.ID]; err != nil || len(l) != 3 || l[0].ImagePath != "" || l[0].Name != "Eins" {
		t.Errorf("Kapitel: %+v %v", l, err)
	}
}

func TestUserImage(t *testing.T) {
	t.Parallel()
	s, h := imageServer(t)
	tok, u := token(t, s)
	other := store.NewUser("andere")
	if err := s.Store.AddUser(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	me, body := "/UserImage?userId="+u.ID.String(), base64.StdEncoding.EncodeToString(jpegBytes(50, 50))

	for path, want := range map[string]string{
		"/UserImage": `400 "UserId is required if unauthenticated"`,
		"/UserImage?userId=00000000000000000000000000000001": "404 {",
		me: "404 {",
	} {
		if st, _, b := call(t, h, "GET", path, "", ""); !strings.HasPrefix(fmt.Sprint(st, " ", string(b)), want) {
			t.Errorf("%s: %d %s", path, st, b)
		}
	}
	if st, _, _ := call(t, h, "DELETE", "/UserImage", tok, ""); st != 204 {
		t.Error("Löschen ohne Bild:", st)
	}
	if st, b := upload(t, h, "/UserImage", tok, "text/html", body); st != 400 || b != `"Incorrect ContentType."` {
		t.Error(st, b)
	}
	if st, b := upload(t, h, "/UserImage", tok, "image/png", body); st != 204 {
		t.Fatal(st, b)
	}
	path := filepath.Join(s.Config.Users(), u.Name, "profile.jpg")
	if got, err := s.Store.User(t.Context(), u.ID); err != nil || got.ImagePath != path || got.ImageModified.IsZero() {
		t.Errorf("%+v %v", got, err)
	}
	for _, p := range []string{me, "/Users/" + u.ID.String() + "/Images/Primary", "/Users/" + u.ID.String() + "/Images/Primary/0?tag=abc"} {
		if st, k, b := call(t, h, "GET", p, "", ""); st != 200 || dimensions(b) != "jpeg 50×50" || k.Get("Content-Type") != "image/jpeg" {
			t.Errorf("%s: %d %s", p, st, dimensions(b))
		}
	}
	if st, _, b := call(t, h, "GET", "/UserImage", tok, ""); st != 200 || len(b) == 0 {
		t.Error("eigenes Bild:", st)
	}
	// Alter Weg
	if st, b := upload(t, h, "/Users/"+other.ID.String()+"/Images/Primary", tok, "image/jpeg", body); st != 204 {
		t.Error("Administrator für andere:", st, b)
	}

	u.Policy.IsAdministrator = false
	u.ImagePath, u.ImageModified = path, dto.Now()
	if err := s.Store.SaveUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	if st, _ := upload(t, h, "/UserImage?userId="+other.ID.String(), tok, "image/jpeg", body); st != 403 {
		t.Error("fremdes Bild ändern:", st)
	}
	if st, _, _ := call(t, h, "DELETE", "/UserImage?userId="+other.ID.String(), tok, ""); st != 403 {
		t.Error("fremdes Bild löschen:", st)
	}
	if st, _, _ := call(t, h, "DELETE", me, tok, ""); st != 204 {
		t.Error("eigenes Bild löschen:", st)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("Datei ist noch da")
	}
	u.Policy.EnableUserPreferenceAccess, u.ImagePath, u.ImageModified = false, "", dto.Time{}
	if err := s.Store.SaveUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	if st, b := upload(t, h, "/UserImage", tok, "image/jpeg", body); st != 403 || b != `"User is not allowed to update the image."` {
		t.Error("ohne Recht:", st, b)
	}
	if st, _, b := call(t, h, "DELETE", "/UserImage", tok, ""); st != 403 || string(b) != `"User is not allowed to delete the image."` {
		t.Error("ohne Recht:", st, string(b))
	}
}

func TestSplashscreen(t *testing.T) {
	t.Parallel()
	s, h := imageServer(t)
	tok, _ := token(t, s)
	get := func(token string) string {
		st, _, b := call(t, h, "GET", "/Branding/Splashscreen", token, "")
		if st != 200 {
			return fmt.Sprint(st)
		}
		return dimensions(b)
	}
	if a, b := get(""), get(tok); a != "404" || b != "404" {
		t.Error("ohne Startbild:", a, b)
	}
	if err := config.WriteFile(s.Library.SplashscreenPath(), pngBytes(64, 36)); err != nil {
		t.Fatal(err)
	}
	if a, b := get(""), get(tok); a != "404" || b != "png 64×36" {
		t.Error("abgeschaltet sieht es nur der Administrator:", a, b)
	}
	k := *s.Config.Branding()
	k.SplashscreenEnabled, k.CustomCss = true, "body{}"
	if err := s.Config.Save("branding", &k); err != nil {
		t.Fatal(err)
	}
	if a := get(""); a != "png 64×36" {
		t.Error("eingeschaltet:", a)
	}
	if st, b := upload(t, h, "/Branding/Splashscreen", tok, "image/png", base64.StdEncoding.EncodeToString(jpegBytes(80, 45))); st != 204 {
		t.Fatal(st, b)
	}
	own := filepath.Join(s.Config.Data(), "splashscreen-upload.jpg")
	if b := s.Config.Branding(); get("") != "jpeg 80×45" || b.SplashscreenLocation != own || b.CustomCss != "body{}" || !b.SplashscreenEnabled {
		t.Errorf("hochgeladen: %s %+v", get(""), b)
	}
	if st, b := upload(t, h, "/Branding/Splashscreen", tok, "image/png", base64.StdEncoding.EncodeToString(pngBytes(32, 18))); st != 204 || get("") != "png 32×18" {
		t.Error("ersetzt:", st, b, get(""))
	}
	if _, err := os.Stat(own); err == nil {
		t.Error("altes Startbild ist noch da")
	}
	for range 2 {
		if st, _, _ := call(t, h, "DELETE", "/Branding/Splashscreen", tok, ""); st != 204 || get("") != "png 64×36" {
			t.Error("gelöscht:", st, get(""))
		}
	}
	// Ein von Hand eingetragener Ort bleibt beim Löschen unangetastet.
	mine := filepath.Join(t.TempDir(), "eigenes.png")
	if err := config.WriteFile(mine, pngBytes(16, 9)); err != nil {
		t.Fatal(err)
	}
	k = *s.Config.Branding()
	k.SplashscreenLocation = mine
	if err := s.Config.Save("branding", &k); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := call(t, h, "DELETE", "/Branding/Splashscreen", tok, ""); st != 204 || get("") != "png 64×36" {
		t.Error(st, get(""))
	}
	if _, err := os.Stat(mine); err != nil {
		t.Error("fremde Datei gelöscht:", err)
	}
}
