package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func lies(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func neu(t *testing.T) *Manager {
	t.Helper()
	d := t.TempDir()
	p, err := NewPaths(d, d+"/config", d+"/cache", d+"/log", d+"/web", "")
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func gleich(t *testing.T, name string, a, b any) {
	t.Helper()
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	var u, v any
	json.Unmarshal(x, &u)
	json.Unmarshal(y, &v)
	if !reflect.DeepEqual(u, v) {
		t.Errorf("%s:\n ist  %s\n soll %s", name, x, y)
	}
}

// Die XML-Dateien und JSON-Antworten stammen von einem echten Jellyfin 12.4.
func TestReferenz(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"system", "network", "encoding", "database"} {
		v, _ := Fresh(k)
		roh := lies(t, k+".xml")
		if err := Unmarshal(roh, v); err != nil {
			t.Fatal(err)
		}
		soll, _ := Fresh(k)
		if err := dto.Decode(bytes.NewReader(lies(t, "cfg_"+k+".json")), soll); err != nil {
			t.Fatal(err)
		}
		gleich(t, k, v, soll)
		// Unverändert geschrieben bleibt die Datei Zeile für Zeile gleich; nur neue Elemente dürfen dazukommen.
		d, _ := Fresh(k)
		zeilen := strings.Split(string(Marshal(v, d, roh)), "\n")
		alt := strings.Split(string(bytes.TrimPrefix(roh, []byte("\ufeff"))), "\n")
		for i, z := range alt[:len(alt)-1] {
			if i >= len(zeilen) || strings.TrimRight(z, "\r") != zeilen[i] {
				t.Errorf("%s Zeile %d: %q statt %q", k, i+1, zeilen[min(i, len(zeilen)-1)], z)
				break
			}
		}
	}
	for _, k := range []string{"livetv", "xbmcmetadata", "metadata", "branding"} {
		v, _ := Fresh(k)
		soll, _ := Fresh(k)
		if err := dto.Decode(bytes.NewReader(lies(t, "cfg_"+k+".json")), soll); err != nil {
			t.Fatal(err)
		}
		gleich(t, k, v, soll)
	}
}

func TestUnbekanntesBleibt(t *testing.T) {
	t.Parallel()
	alt := []byte(`<?xml version="1.0"?><NetworkConfiguration><Fremd a="1"><X>&lt;</X></Fremd><InternalHttpPort>1234</InternalHttpPort><BaseUrl /></NetworkConfiguration>`)
	n := defaultNetwork()
	if err := Unmarshal(alt, n); err != nil {
		t.Fatal(err)
	}
	n.BaseUrl = "/a&b"
	neu := Marshal(n, defaultNetwork(), alt)
	if !bytes.Contains(neu, []byte(`<Fremd a="1"><X>&lt;</X></Fremd>`)) {
		t.Errorf("unbekanntes Element verloren:\n%s", neu)
	}
	w := defaultNetwork()
	if err := Unmarshal(neu, w); err != nil || w.BaseUrl != "/a&b" || w.InternalHttpPort != 1234 {
		t.Errorf("%v %+v", err, w)
	}
	s := defaultServer()
	s.ActivityLogRetentionDays = nil
	if err := Unmarshal(Marshal(s, defaultServer(), nil), s); err != nil || s.ActivityLogRetentionDays != nil {
		t.Errorf("null ging verloren: %v %v", err, s.ActivityLogRetentionDays)
	}
	e := defaultEncoding()
	e.VaapiDevice = ""
	x := defaultEncoding()
	if err := Unmarshal(Marshal(e, defaultEncoding(), nil), x); err != nil || x.VaapiDevice != "" {
		t.Errorf("geleerter Text wurde wieder zur Vorgabe: %q", x.VaapiDevice)
	}
}

func TestManager(t *testing.T) {
	t.Parallel()
	m := neu(t)
	n := Clone(m.Server())
	n.ServerName, n.MetadataPath = "Test", filepath.Join(m.Program, "fehlt")
	if m.Save("system", n) == nil {
		t.Error("nicht vorhandener Metadaten-Ordner wurde angenommen")
	}
	n.MetadataPath = t.TempDir()
	gemeldet := ""
	m.OnChange(func(k string) { gemeldet = k })
	if err := m.Save("System", n); err != nil || gemeldet != "system" || m.Metadata() != n.MetadataPath {
		t.Error(err, gemeldet, m.Metadata())
	}
	m2, err := New(m.Paths)
	if err != nil || m2.Server().ServerName != "Test" || len(m2.Server().CastReceiverApplications) != 2 {
		t.Error(err, m2.Server())
	}
	// Dateien mit Zugangsdaten liest nur der Dienst, auch wenn sich ihr Inhalt nicht ändert.
	secret := filepath.Join(m.Config, "network.xml")
	for range 2 {
		if err := m.Save("network", Clone(m.Network())); err != nil {
			t.Fatal(err)
		}
		if st, err := os.Stat(secret); err != nil || st.Mode().Perm() != 0o600 {
			t.Error(err, st.Mode())
		}
		if err := os.Chmod(secret, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Wer Cache oder Umwandlungen auf die Daten des Servers zeigen lässt, verlöre sie beim Aufräumen.
	wrong, before := Clone(m.Server()), m.Cache()
	wrong.CachePath = m.Config
	enc := Clone(m.Encoding())
	enc.TranscodingTempPath = m.Program
	if m.Save("system", wrong) == nil || m.Save("encoding", enc) == nil || m.Cache() != before {
		t.Error("Ordner mit anderen Daten angenommen", m.Cache())
	}
	if err := os.WriteFile(filepath.Join(m.Config, "network.xml"), []byte("<kaputt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(m.Paths); err == nil {
		t.Error("kaputte Datei wurde still durch Vorgaben ersetzt")
	}
	if _, err := NewPaths(m.Config, m.Config, m.Cache(), m.Log, m.Web, ""); err == nil {
		t.Error("falsch gekennzeichneter Ordner wurde angenommen")
	}
}

func TestLibraries(t *testing.T) {
	t.Parallel()
	m := neu(t)
	filme, mehr := t.TempDir(), t.TempDir()
	o := DefaultLibraryOptions()
	o.PathInfos = dto.List[dto.MediaPathInfo]{{Path: filme}}
	dir, err := m.AddLibrary(" Fil/me ", dto.CollectionTypeOptionsMovies, o)
	if err != nil || filepath.Base(dir) != "Fil me" {
		t.Fatal(dir, err)
	}
	if err := m.AddPath("Fil me", mehr); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"..", "../x", "a/b", "", "."} {
		if _, err := m.LibraryDir(n); err == nil {
			t.Errorf("Name %q wurde angenommen", n)
		}
	}
	m.forget()
	l, err := m.Libraries()
	if err != nil || len(l) != 1 || l[0].Type != dto.CollectionTypeOptionsMovies || len(l[0].Locations) != 2 || len(l[0].Options.PathInfos) != 2 {
		t.Fatalf("%v %+v", err, l)
	}
	if err := m.RemovePath("Fil me", filme); err != nil {
		t.Fatal(err)
	}
	if err := m.RenameLibrary("Fil me", "Filme"); err != nil {
		t.Fatal(err)
	}
	l, _ = m.Libraries()
	if len(l) != 1 || l[0].Name != "Filme" || len(l[0].Locations) != 1 || l[0].Locations[0] != mehr || l[0].Options.PathInfos[0].Path != mehr {
		t.Fatalf("%+v", l)
	}
	if err := m.RemoveLibrary("Filme"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mehr); err != nil {
		t.Error("Medienordner wurde mit gelöscht")
	}
	op := DefaultLibraryOptions()
	if err := Unmarshal(lies(t, "options.xml"), op); err != nil || len(op.PathInfos) != 1 || !op.EnableAutomaticSeriesGrouping {
		t.Errorf("%v %+v", err, op)
	}
}
