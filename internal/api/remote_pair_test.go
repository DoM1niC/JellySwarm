package api

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/remote"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const fedAdmin = "x9"

func (s *fedServer) newKey(more map[string]any) (text, id string) {
	s.Helper()
	in := map[string]any{"Url": s.h.URL}
	maps.Copy(in, more)
	var k struct{ Key, Id string }
	s.ask("POST", "/Instant/Keys", fedAdmin, in, &k)
	if k.Key == "" || k.Id == "" {
		s.Fatal("kein Schlüssel")
	}
	return k.Key, k.Id
}

func (s *fedServer) join(key string, more map[string]any) (l []remote.Joined) {
	s.Helper()
	in := map[string]any{"Key": key, "Url": s.h.URL}
	maps.Copy(in, more)
	s.ask("POST", "/Instant/Join", fedAdmin, in, &l)
	return l
}

// links wartet, bis alle Verbindungen einmal abgeglichen sind.
func (s *fedServer) links(want int) (l []remoteServerDto) {
	s.Helper()
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		s.ask("GET", "/Instant/Servers", fedAdmin, nil, &l)
		if len(l) == want && !slices.ContainsFunc(l, func(x remoteServerDto) bool { return x.DateLastSync == nil }) {
			return l
		}
	}
	s.Fatalf("%d statt %d fertige Verbindungen: %+v", len(l), want, l)
	return nil
}

func (s *fedServer) link(to *fedServer) *remoteServerDto {
	s.Helper()
	var l []remoteServerDto
	s.ask("GET", "/Instant/Servers", fedAdmin, nil, &l)
	for n := range l {
		if l[n].ServerId == to.ID {
			return &l[n]
		}
	}
	return nil
}

// refused löst einen Schlüssel ein und erwartet eine Ablehnung mit diesem Text.
func (s *fedServer) refused(key, text string) {
	s.Helper()
	b, _ := json.Marshal(map[string]any{"Key": key, "Url": s.h.URL})
	if st, _, a := call(s, s.h, "POST", "/Instant/Join", fedAdmin, string(b)); st != 400 || !strings.Contains(string(a), text) {
		s.Errorf("Einlösen: %d %.300s, erwartet wird „%s“", st, a, text)
	}
}

// Drei Server, ein Schlüssel: Danach kennt jeder jeden und sieht dessen Titel.
func TestPairGroup(t *testing.T) {
	t.Parallel()
	a, b, c := fedStart(t, false), fedStart(t, true), fedStart(t, true)
	key, _ := a.newKey(nil)
	if l := b.join(key, nil); len(l) != 1 || l[0].Error+l[0].Warning != "" {
		t.Fatalf("B tritt bei: %+v", l)
	}
	if l := c.join(key, nil); len(l) != 2 || l[0].Error+l[0].Warning+l[1].Error+l[1].Warning != "" {
		t.Fatalf("C tritt bei: %+v", l)
	}
	own := map[string]int{}
	for _, s := range []*fedServer{a, b, c} {
		for _, x := range s.links(2) {
			if x.LastError != "" || !x.IsInstant || len(x.Libraries) != 5 || x.Access == nil || !x.Access.IsGroup || !x.Access.AllLibraries || len(x.Access.Libraries) != 5 {
				t.Errorf("Verbindung %+v, Zugang %+v", x, x.Access)
			}
			token := s.Remote.Server(x.Id).Token
			// Der Zugang ist kein Verwalter und sieht auch ohne Kennzeichnung als Server nur eigene Bibliotheken des anderen
			there := map[string]*fedServer{a.ID: a, b.ID: b, c.ID: c}[x.ServerId]
			if st := there.ask("GET", "/Instant/Servers", token, nil, nil); st != 403 {
				t.Errorf("Zugang verwaltet Server: %d", st)
			}
			var v struct{ Items []fedItem }
			there.ask("GET", "/UserViews", token, nil, &v)
			n := 0
			for _, i := range v.Items {
				if n++; strings.Contains(i.Name, "(") {
					t.Errorf("fremde Bibliothek %s im Zugang", i.Name)
				}
			}
			var all struct{ TotalRecordCount int }
			there.ask("GET", "/Items?recursive=true&includeItemTypes=Movie", token, nil, &all)
			if own[there.ID] == 0 {
				own[there.ID] = all.TotalRecordCount
			}
			if n == 0 || all.TotalRecordCount == 0 || all.TotalRecordCount != own[there.ID] {
				t.Errorf("Zugang sieht %d Ansichten und %d Filme", n, all.TotalRecordCount)
			}
		}
	}
	var movies struct{ TotalRecordCount int }
	b.ask("GET", "/Items?recursive=true&includeItemTypes=Movie", fedAdmin, nil, &movies)
	if want := own[a.ID] + own[b.ID] + own[c.ID]; movies.TotalRecordCount != want {
		t.Errorf("B zeigt %d Filme, erwartet %d", movies.TotalRecordCount, want)
	}

	// Trennen wirkt auf beiden Seiten, und der Verbund bringt den Getrennten nicht wieder
	x := b.link(c)
	if st := b.ask("DELETE", "/Instant/Servers/"+x.Id.String(), fedAdmin, nil, nil); st != 204 {
		t.Fatalf("Trennen: %d", st)
	}
	for end := time.Now().Add(20 * time.Second); c.link(b) != nil; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("C hält die Verbindung zu B noch")
		}
	}
	for range 5 {
		for _, s := range []*fedServer{b, c, a} {
			if err := s.Remote.SyncAll(t.Context(), func(float64) {}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if b.link(c) != nil || c.link(b) != nil || len(a.links(2)) != 2 {
		t.Error("Trennen hält nicht")
	}
	for _, s := range []*fedServer{b, c} {
		if l, err := s.Store.Peers(t.Context()); err != nil || len(l) != 1 {
			t.Errorf("Zugänge nach dem Trennen: %+v %v", l, err)
		}
	}
	// C hat nicht selbst getrennt: Ein alter Schlüssel von B gilt für C nicht mehr, aber B darf mit einem von C wiederkommen
	key, _ = b.newKey(nil)
	if err := b.Remote.Remove(t.Context(), b.link(a).Id); err != nil {
		t.Fatal(err)
	}
	a.refused(key, "neuen Schlüssel")
	for end := time.Now().Add(20 * time.Second); a.link(b) != nil && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	key, _ = c.newKey(nil)
	if l := b.join(key, nil); len(l) != 1 || l[0].Error+l[0].Warning != "" { // A bleibt getrennt
		t.Errorf("Wiederverbinden: %+v", l)
	}
	b.links(1)
	c.links(2)
}

// Wer beim Beitritt nicht erreichbar war, kommt später von selbst dazu.
func TestPairLater(t *testing.T) {
	t.Parallel()
	a, b, c := fedStart(t, false), fedStart(t, true), fedStart(t, true)
	var down atomic.Bool
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(503)
			return
		}
		b.ServeHTTP(w, r)
	}))
	defer gate.Close()
	key, _ := a.newKey(nil)
	b.join(key, map[string]any{"Url": gate.URL})
	b.links(1)
	a.links(1)
	down.Store(true)
	if l := c.join(key, nil); len(l) != 2 || l[0].Error != "" || l[1].Error == "" {
		t.Fatalf("Beitritt: %+v", l)
	}
	down.Store(false)
	for range 4 {
		for _, s := range []*fedServer{b, c} {
			if err := s.Remote.SyncAll(t.Context(), func(float64) {}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if b.link(c) == nil || c.link(b) == nil {
		t.Error("B und C kennen sich noch nicht")
	}
}

func TestPairRules(t *testing.T) {
	t.Parallel()
	a, b := fedStart(t, false), fedStart(t, true)
	for _, w := range [][2]string{{"GET", "/Instant/Keys"}, {"POST", "/Instant/Keys"}, {"DELETE", "/Instant/Keys/x"}, {"POST", "/Instant/Join"}, {"GET", "/Instant/Peers"},
		{"POST", "/Instant/Peers/Leave"}, {"POST", "/Instant/Peers/" + b.ID + "/Introduce"}, {"POST", "/Instant/Peers/" + b.ID + "/Invite"}} {
		if st := a.ask(w[0], w[1], "x10", map[string]string{}, nil); st != 403 {
			t.Errorf("%s %s als Benutzer: %d", w[0], w[1], st)
		}
		if st := a.ask(w[0], w[1], "", map[string]string{}, nil); st != 401 {
			t.Errorf("%s %s ohne Anmeldung: %d", w[0], w[1], st)
		}
	}
	key, id := a.newKey(map[string]any{"Hours": 1})
	a.refused(key, "dieser Server selbst")
	b.refused(key[:40], "vollständig")

	// Ein verändertes Geheimnis fällt auf
	raw, _ := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(key, "instant-"))
	raw[20] ^= 1
	b.refused("instant-"+base64.RawURLEncoding.EncodeToString(raw), "ungültig")
	if l, _ := b.Store.Peers(t.Context()); len(l) != 0 {
		t.Errorf("nach einem Fehlschlag bleiben Zugänge: %+v", l)
	}
	users, err := b.Store.Users(t.Context())
	if err != nil || slices.ContainsFunc(users, func(u *store.User) bool { return strings.HasPrefix(u.Name, "Server ") }) {
		t.Error("nach einem Fehlschlag bleibt ein Konto", err)
	}

	// Zurückgezogen
	if st := a.ask("DELETE", "/Instant/Keys/"+id, fedAdmin, nil, nil); st != 204 {
		t.Fatal("Zurückziehen", st)
	}
	b.refused(key, "ungültig")
	// Abgelaufen
	key, id = a.newKey(nil)
	if _, err := a.Store.DB.Exec(t.Context(), `UPDATE "InstantKeys" SET "DateExpires" = ? WHERE "Id" = ?`, dto.At(time.Now().Add(-time.Minute)), id); err != nil {
		t.Fatal(err)
	}
	b.refused(key, "ungültig")

	// Nur eine Bibliothek freigeben, kein Verbund; der Mitschnitt der Anfrage taugt nicht für ein zweites Mal
	var sent []byte
	spy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Instant/Pair" {
			sent, _ = io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(sent)))
		}
		a.ServeHTTP(w, r)
	}))
	defer spy.Close()
	films := a.library(fedAdmin, "Filme")
	key, _ = a.newKey(map[string]any{"Url": spy.URL, "IsGroup": false, "Libraries": []string{films}})
	if l := b.join(key, map[string]any{"Libraries": []string{}}); len(l) != 1 || l[0].Error+l[0].Warning != "" {
		t.Fatalf("Beitritt: %+v", l)
	}
	x := b.links(1)[0]
	if len(x.Libraries) != 1 || x.Libraries[0].Name != "Filme" || x.Access == nil || x.Access.IsGroup || len(x.Access.Libraries) != 0 {
		t.Errorf("Freigabe: %+v %+v", x.Libraries, x.Access)
	}
	token := b.Remote.Server(x.Id).Token
	for _, secret := range []string{token, a.Remote.Server(a.link(b).Id).Token, base64.StdEncoding.EncodeToString(raw[16:48])} {
		if strings.Contains(string(sent), secret) {
			t.Error("ein Geheimnis geht lesbar über die Leitung")
		}
	}
	if st, _, got := call(a, a.h, "POST", "/Instant/Pair", "", string(sent)); st != 400 {
		t.Errorf("Wiederholung: %d %s", st, got)
	}
	if b.ask("GET", "/Instant/Servers", fedAdmin, nil, nil); a.Remote.Server(a.link(b).Id) == nil {
		t.Error("Wiederholung hat die Verbindung verändert")
	}
	b.sync(x.Id) // der Zugang gilt noch

	// Ein Dritter mit gültigem Schlüssel kann sich nicht als B ausgeben
	a.links(1)
	key, _ = a.newKey(nil)
	fake := fedStart(t, true)
	fake.App.ID, fake.Remote.ServerID = b.ID, b.ID
	fake.refused(key, "besteht schon eine Verbindung")
	b.sync(x.Id)

	// Erneuern durch den Echten geht, und der alte Zugang endet
	if l := b.join(func() string { k, _ := a.newKey(map[string]any{"Url": spy.URL}); return k }(), nil); l[0].Error+l[0].Warning != "" {
		t.Fatalf("Erneuern: %+v", l)
	}
	b.sync(x.Id)
	if b.Remote.Server(x.Id).Token == token {
		t.Error("Zugang nicht erneuert")
	}

	// Eigene Wahl am Konto bleibt, sonst kommen neue Bibliotheken von selbst dazu
	peer, err := a.Store.Peers(t.Context())
	if err != nil || len(peer) != 1 || !peer[0].All || len(peer[0].Folders) != 5 {
		t.Fatalf("Zugang: %+v %v", peer, err)
	}
	if err := (pairHost{a.Server}).Share(t.Context(), peer[0].UserID, []dto.ID{dto.MustID(films)}); err != nil {
		t.Fatal(err)
	}
	if err := a.Remote.SyncAll(t.Context(), func(float64) {}); err != nil {
		t.Fatal(err)
	}
	if u, _ := a.Store.User(t.Context(), peer[0].UserID); len(u.Policy.EnabledFolders) != 1 {
		t.Errorf("Wahl des Administrators überschrieben: %v", u.Policy.EnabledFolders)
	}
}

func TestPeerName(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"3DNS - Instant Streaming": "Server 3DNS - Instant Streaming", "Büro/Keller: <b>": "Server Büro Keller b", "": "Server", "🎬": "Server"} {
		if got := peerName(in, 1); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	if peerName("x", 2) != "Server x 2" {
		t.Error("Nummer fehlt")
	}
}
