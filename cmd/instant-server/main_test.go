package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := func(m map[string]string) func(string) (string, bool) {
		m["HOME"] = home
		return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
	}
	nas := map[string]string{"JELLYFIN_CONFIG_DIR": "/c", "JELLYFIN_DATA_DIR": "/d", "JELLYFIN_CACHE_DIR": "/k", "JELLYFIN_LOG_DIR": "/l", "JELLYFIN_WEB_DIR": "/w", "JELLYFIN_FFMPEG": "/f"}
	o, err := parse(nil, env(nas))
	if want := (options{data: "/d", config: "/c", cache: "/k", log: "/l", web: "/w", ffmpeg: "/f"}); err != nil || o != want {
		t.Errorf("%+v %v", o, err)
	}
	o, err = parse([]string{"--datadir", "/x", "-c", "/y", "--ffmpeg=/z", "--nowebclient", "--service", "--published-server-url", "https://a"}, env(nas))
	if want := (options{data: "/x", config: "/y", cache: "/k", log: "/l", web: "/w", ffmpeg: "/z", published: "https://a", noWeb: true}); err != nil || o != want {
		t.Errorf("%+v %v", o, err)
	}
	o, err = parse(nil, env(map[string]string{"JELLYFIN_WEB_DIR": "/w"}))
	if want := (options{data: home + "/.local/share/jellyfin", config: home + "/.config/jellyfin", cache: home + "/.cache/jellyfin", log: home + "/.local/share/jellyfin/log", web: "/w"}); err != nil || o != want {
		t.Errorf("%+v %v", o, err)
	}
	if o, _ = parse([]string{"-d", "/x"}, env(map[string]string{})); o.config != "/x/config" {
		t.Error(o.config)
	}
	if _, err := parse([]string{"los"}, env(nas)); err == nil {
		t.Error("unbekannte Angabe angenommen")
	}
	if l := withoutRestore([]string{"s", "--restore-archive", "a.zip", "-d", "/x", "--restore-archive=b"}); !slices.Equal(l, []string{"s", "-d", "/x"}) {
		t.Error(l)
	}
}

func TestOwnNames(t *testing.T) {
	t.Parallel()
	got := ownNames([]string{"JELLYFIN_DATA_DIR=/a", "JELLYSWARM_DATA_DIR=/b=c", "JELLYSWARM_DATABASE_URL=postgres://x", "JELLYSWARM_kestrel__socket=true", "PATH=/bin"})
	if want := map[string]string{"JELLYFIN_DATA_DIR": "/b=c", "INSTANT_DATABASE_URL": "postgres://x", "JELLYFIN_kestrel__socket": "true"}; !maps.Equal(got, want) {
		t.Error(got)
	}
}

func TestLog(t *testing.T) {
	t.Parallel()
	var console bytes.Buffer
	l := newLog(t.TempDir())
	l.out = &console
	defer l.Close()
	for _, d := range []string{"20260101", "20260102", "20260103"} {
		if err := os.WriteFile(filepath.Join(l.dir, "log_"+d+".log"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	log := slog.New(&handler{out: l}).With("teil", "a b")
	log.Warn("Hallo\nWelt", slog.Group("g", "x", 1), "fehler", fmt.Errorf("weg\r\n[INF] unecht"))
	log.Debug("nichts")
	got := console.String()
	if !strings.Contains(got, `] [WRN] [0] Instant: Hallo Welt teil="a b" g.x=1 fehler="weg\r\n[INF] unecht"`) || strings.Count(got, "\n") != 1 {
		t.Errorf("%q", got)
	}
	files, _ := filepath.Glob(filepath.Join(l.dir, "*"))
	if len(files) != logFiles || !strings.Contains(files[2], time.Now().Format("20060102")) {
		t.Error(files)
	}
	b, _ := os.ReadFile(files[2])
	if !strings.HasPrefix(string(b), time.Now().Format("[2006-01-02 ")) || !strings.Contains(string(b), "Hallo Welt") {
		t.Errorf("%q", b)
	}
	l.size = logSize
	log.Warn("weiter")
	if files, _ = filepath.Glob(filepath.Join(l.dir, "*_001.log")); len(files) != 1 {
		t.Error("keine neue Datei")
	}
}

func TestLimitBody(t *testing.T) {
	t.Parallel()
	const wait = 300 * time.Millisecond
	ended := make(chan error, 8)
	s := httptest.NewServer(limitBody(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/film": // liest den Inhalt nicht und antwortet viel länger, als die Frist dauert
			for range 10 {
				_, _ = w.Write(make([]byte, 8<<10))
				_ = http.NewResponseController(w).Flush()
				select {
				case <-time.After(wait / 3):
				case <-r.Context().Done():
				}
			}
			ended <- r.Context().Err()
		default:
			b, err := io.ReadAll(r.Body)
			ended <- err
			_, _ = fmt.Fprint(w, len(b))
		}
	}), wait, 256<<10))
	t.Cleanup(s.Close)

	for _, r := range []io.Reader{nil, strings.NewReader("{}"), io.MultiReader(strings.NewReader("{}"))} { // ohne, mit Länge, in Stücken
		res, err := http.Post(s.URL+"/film", "", r)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(res.Body)
		if res.Body.Close(); err != nil || len(b) != 80<<10 {
			t.Errorf("Film nach %d Bytes abgebrochen: %v", len(b), err)
		}
		if err := <-ended; err != nil {
			t.Error(err)
		}
	}

	// Große Dateien dürfen länger brauchen, solange etwas ankommt.
	pr, pw := io.Pipe()
	go func() {
		for range 16 {
			_, _ = pw.Write(make([]byte, 16<<10))
			time.Sleep(wait / 8)
		}
		pw.Close()
	}()
	res, err := http.Post(s.URL+"/bild", "", pr)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	if res.Body.Close(); string(b) != fmt.Sprint(256<<10) || <-ended != nil {
		t.Errorf("Hochladen: %d %s", res.StatusCode, b)
	}

	// Wer nichts oder zu wenig schickt, verliert die Verbindung.
	for _, have := range []int{0, 1, bodyHead + 1} {
		c, err := net.Dial("tcp", s.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		fmt.Fprintf(c, "POST /bild HTTP/1.1\r\nHost: x\r\nContent-Length: %d\r\n\r\n%s", 1<<20, strings.Repeat("x", have))
		b, err := io.ReadAll(c)
		if c.Close(); err != nil || have < bodyHead && !strings.HasPrefix(string(b), "HTTP/1.1 408 ") {
			t.Errorf("%d Bytes: %v %q", have, err, b)
		}
		if have > bodyHead {
			if err := <-ended; !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Error(err)
			}
		}
	}
}

func TestCertificate(t *testing.T) {
	t.Parallel()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}, &x509.Certificate{SerialNumber: big.NewInt(1)}, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := x509.MarshalPKCS8PrivateKey(k)
	p := filepath.Join(t.TempDir(), "x.pem")
	b := append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c})...)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if x, err := certificate(p, ""); err != nil || x.Leaf == nil {
		t.Error(err)
	}
	if err := os.WriteFile(p, []byte("kaputt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := certificate(p, ""); err == nil {
		t.Error("kaputte Datei angenommen")
	}
}
