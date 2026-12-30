package store

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func TestPairStore(t *testing.T) {
	target := os.Getenv("TEST_POSTGRES")
	if target == "" {
		t.Parallel()
		target = filepath.Join(t.TempDir(), "jellyfin.db")
	}
	d, err := db.Open(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s, ctx := New(d, Paths{}), t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{`DELETE FROM "InstantKeys"`, `DELETE FROM "InstantPeers"`} {
		_, err := d.Exec(ctx, q)
		must(err)
	}
	lib := []dto.ID{dto.NewID(), dto.NewID()}
	in := func(d time.Duration) dto.Time { return dto.At(time.Now().Add(d)) }
	must(s.AddPairKey(ctx, &PairKey{ID: "alt", Created: in(-time.Hour), Expires: in(-time.Minute)}))
	must(s.AddPairKey(ctx, &PairKey{ID: "einmal", Secret: []byte{1, 2}, URL: "u", ForServer: "x", MaxUses: 1, Group: true, Shared: Shared{Folders: lib}, Created: in(-time.Minute), Expires: in(time.Hour)}))
	must(s.AddPairKey(ctx, &PairKey{ID: "oft", Shared: Shared{All: true}, Created: in(0), Expires: in(time.Hour)}))
	l, err := s.PairKeys(ctx)
	must(err)
	if len(l) != 2 || l[0].ID != "oft" || !l[0].All || l[0].Group || l[1].ForServer != "x" || !l[1].Group || string(l[1].Secret) != "\x01\x02" || !slices.Equal(l[1].Folders, lib) {
		t.Fatalf("Schlüssel: %+v", l)
	}
	for _, x := range []struct {
		id   string
		want bool
	}{{"einmal", true}, {"einmal", false}, {"oft", true}, {"oft", true}, {"fehlt", false}} {
		if ok, err := s.UsePairKey(ctx, x.id); err != nil || ok != x.want {
			t.Errorf("%s benutzen: %v %v", x.id, ok, err)
		}
	}
	must(s.DeletePairKey(ctx, "oft"))
	if l, err = s.PairKeys(ctx); err != nil || len(l) != 0 {
		t.Errorf("übrige Schlüssel: %+v %v", l, err)
	}

	u := NewUser("Server " + dto.NewID().String())
	must(s.AddUser(ctx, u))
	for _, x := range []struct {
		name   string
		manual bool
		want   string
	}{{"Aus LDAP", false, "Aus LDAP"}, {"Neu aus LDAP", false, "Neu aus LDAP"}, {"Von Hand", true, "Von Hand"}, {"Aus LDAP", false, "Von Hand"}, {"", true, u.Name}, {"Aus LDAP", false, "Aus LDAP"}} {
		must(s.SetDisplayName(ctx, u.ID, x.name, x.manual))
		if got, err := s.User(ctx, u.ID); err != nil || got.Label() != x.want {
			t.Errorf("Anzeigename %+v: %q %v", x, got.Label(), err)
		}
	}
	f := NewQuery(nil)
	if _, err := s.Added(ctx, f); err != nil {
		t.Error(err)
	}
	must(s.SavePeer(ctx, &Peer{ServerID: "a", UserID: u.ID, Name: "A", Group: true, Created: dto.Now()}))
	must(s.SavePeer(ctx, &Peer{ServerID: "ohne", UserID: dto.NewID(), Created: dto.Now()})) // Konto gelöscht
	must(s.SavePeer(ctx, &Peer{ServerID: "a", UserID: u.ID, Name: "A2", Shared: Shared{All: true, Folders: lib}, Created: dto.Now()}))
	p, err := s.Peers(ctx)
	must(err)
	if len(p) != 1 || p[0].Name != "A2" || p[0].Group || !p[0].All || !slices.Equal(p[0].Folders, lib) || p[0].UserID != u.ID {
		t.Errorf("Zugänge: %+v", p)
	}
	must(s.DeletePeer(ctx, "a"))
	if p, err = s.Peers(ctx); err != nil || len(p) != 0 {
		t.Errorf("übrige Zugänge: %+v %v", p, err)
	}
	_, err = s.RemoveUser(ctx, u.ID, func(*User, []*User) error { return nil })
	must(err)

	x := &RemoteServer{ID: dto.NewID(), Name: "A", URL: "http://a", UserID: u.ID, Mode: "auto", Enabled: true, Created: dto.Now(), Libraries: []RemoteLibrary{{ID: lib[0], Name: "Filme"}}}
	must(s.SaveRemoteServer(ctx, x))
	x.Enabled, x.Instant = false, true
	must(s.SaveRemoteServer(ctx, x))
	r, err := s.RemoteServers(ctx)
	must(err)
	if n := slices.IndexFunc(r, func(r *RemoteServer) bool { return r.ID == x.ID }); n < 0 || r[n].Enabled || !r[n].Instant || len(r[n].Libraries) != 1 {
		t.Errorf("Server: %+v", r)
	}
	must(s.DeleteRemoteServer(ctx, x.ID))
}
