package api

import (
	"archive/zip"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const originalBackup = "testdata/system/sicherung-original.zip"

// zipFiles liest eine Zip-Datei ganz ein.
func zipFiles(t testing.TB, datei string) map[string]string {
	t.Helper()
	z, err := zip.OpenReader(datei)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	m := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		m[f.Name] = string(b)
	}
	return m
}

func writeZip(t testing.TB, datei string, m map[string]string) {
	t.Helper()
	f, err := os.Create(datei)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z := zip.NewWriter(f)
	for n, b := range m {
		w, err := z.Create(n)
		if err == nil {
			_, err = io.WriteString(w, b)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
}

// zeilen liest eine Tabelle der Sicherung als sortierte Liste, denn die Reihenfolge der Zeilen steht nicht fest.
func zeilen(t testing.TB, b string) []string {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(b))
	d.UseNumber()
	var l []map[string]any
	if err := d.Decode(&l); err != nil {
		t.Fatal(err)
	}
	var r []string
	for _, x := range l {
		b, _ := json.Marshal(x)
		r = append(r, string(b))
	}
	slices.Sort(r)
	return r
}

// sekunden kürzt Zeiten: PostgreSQL speichert nur Mikrosekunden, die Zeiten des Originals sind zehnmal so fein.
func sekunden(b string) string {
	return regexp.MustCompile(`"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)\.\d+Z"`).ReplaceAllString(b, `"${1}Z"`)
}

func felder(b string) []string {
	d := json.NewDecoder(strings.NewReader(b))
	_, _ = d.Token() // [
	_, _ = d.Token() // {
	var l []string
	for d.More() {
		n, err := d.Token()
		if err != nil {
			break
		}
		l = append(l, n.(string))
		var x json.RawMessage
		if d.Decode(&x) != nil {
			break
		}
	}
	return l
}

func emptyServer(t testing.TB) (*config.Paths, string) {
	t.Helper()
	d := t.TempDir()
	p, err := config.NewPaths(d, d+"/config", d+"/cache", d+"/log", d+"/web", "")
	if err != nil {
		t.Fatal(err)
	}
	return p, filepath.Join(p.Data(), "jellyfin.db")
}

// freshPostgres legt ein eigenes Schema an, denn andere Pakete nutzen dieselbe Datenbank vielleicht gerade.
func freshPostgres(t testing.TB, dsn string) string {
	t.Helper()
	c, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.ExecContext(t.Context(), `DROP SCHEMA IF EXISTS instant_api_test CASCADE; CREATE SCHEMA instant_api_test`); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", "instant_api_test")
	u.RawQuery = q.Encode()
	return u.String()
}

// Eine Sicherung des Originals wird eingespielt und neu geschrieben: Es muss dasselbe herauskommen, Feld für Feld in derselben Reihenfolge.
func TestBackupFromOriginal(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.DiscardHandler)
	for _, pg := range []string{"", os.Getenv("TEST_POSTGRES")}[:1+min(1, len(os.Getenv("TEST_POSTGRES")))] {
		p, dsn := emptyServer(t)
		if pg != "" {
			dsn = freshPostgres(t, pg)
		}
		// Zweimal: Die Sicherungen des Originals enthalten keine Abschnitte der Startseite, vorhandene bleiben stehen.
		for i := range 2 {
			if err := RestoreBackup(t.Context(), p, dsn, originalBackup, log); err != nil {
				t.Fatal(err)
			}
			d, err := db.Open(t.Context(), dsn)
			if err != nil {
				t.Fatal(err)
			}
			var n int
			if i == 0 {
				_, err = d.Exec(t.Context(), `INSERT INTO "HomeSection" ("DisplayPreferencesId", "Order", "Type") SELECT "Id", 1, 2 FROM "DisplayPreferences"`)
			} else if err = d.QueryRow(t.Context(), `SELECT COUNT(*) FROM "HomeSection"`).Scan(&n); err == nil && n == 0 {
				t.Error("Abschnitte der Startseite verloren")
			}
			d.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
		k, err := config.New(p)
		if err != nil {
			t.Fatal(err)
		}
		if k.Server().ServerName != "Referenz" {
			t.Error("Einstellungen nicht eingespielt:", k.Server().ServerName)
		}
		d, err := db.Open(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { d.Close() })
		if u, err := store.New(d, store.Paths{Data: p.Program, Metadata: p.Metadata()}).Users(t.Context()); err != nil || len(u) == 0 || u[0].Name != "admin" {
			t.Error(u, err)
		}
		i, err := createArchive(t.Context(), k, d, dto.BackupOptionsDto{Metadata: true, Trickplay: true, Subtitles: true, Database: true}, log)
		if err != nil {
			t.Fatal(err)
		}
		soll, ist := zipFiles(t, originalBackup), zipFiles(t, i.Path)
		for n, b := range soll {
			x, da := ist[n]
			switch {
			case !da:
				t.Error("fehlt:", n)
			case n == manifestName:
				var a, b backupManifest
				if json.Unmarshal([]byte(soll[n]), &a) != nil || json.Unmarshal([]byte(x), &b) != nil {
					t.Error("Manifest nicht lesbar", x)
				}
				if a.DateCreated, b.DateCreated = "", ""; !reflect.DeepEqual(a, b) {
					t.Errorf("Manifest\n ist  %+v\n soll %+v", b, a)
				}
			case strings.HasPrefix(n, "Database/"):
				if pg != "" {
					b, x = sekunden(b), sekunden(x)
				}
				if a, b := zeilen(t, b), zeilen(t, x); !slices.Equal(a, b) {
					for i := range min(len(a), len(b)) {
						if a[i] != b[i] {
							t.Errorf("%s, Zeile %d:\n ist  %.600s\n soll %.600s", n, i, b[i], a[i])
							break
						}
					}
					t.Errorf("%s: %d Zeilen statt %d", n, len(b), len(a))
				}
				if a, b := felder(b), felder(x); !slices.Equal(a, b) {
					t.Errorf("%s: Felder\n ist  %v\n soll %v", n, b, a)
				}
			case x != b:
				t.Errorf("%s ist anders", n)
			}
		}
		for n := range ist {
			if _, da := soll[n]; !da && n != "Database/HomeSection.json" && !strings.HasPrefix(n, "Database/Instant") {
				t.Error("zusätzlich:", n)
			}
		}
	}
}

func TestBackupApi(t *testing.T) {
	t.Parallel()
	e := systemServer(t)
	if b := e.do(200, "GET", "/Backup", e.tok, ""); b != "[]" {
		t.Error(b)
	}
	if n, err := freeSpace(e.Config.Data()); err != nil || n < minBackupSpace {
		t.Skip("zu wenig Platz für eine Sicherung", n, err)
	}
	// Eigene Tabellen und die Startseiten-Abschnitte überstehen das Wiederherstellen.
	if _, err := e.Store.DB.Exec(t.Context(), `INSERT INTO "InstantSettings" ("Key", "Value") VALUES ('probe', 'vorher')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store.DB.Exec(t.Context(), `INSERT INTO "DisplayPreferences" ("UserId", "ItemId", "Client", "ShowSidebar", "ShowBackdrop", "ScrollDirection", "SkipForwardLength",
		"SkipBackwardLength", "ChromecastVersion", "EnableNextVideoInfoOverlay") SELECT "Id", ?, 'emby', FALSE, TRUE, 0, 30000, 10000, 0, TRUE FROM "Users"`, dto.NewID()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store.DB.Exec(t.Context(), `INSERT INTO "HomeSection" ("DisplayPreferencesId", "Order", "Type") SELECT "Id", 1, 2 FROM "DisplayPreferences"`); err != nil {
		t.Fatal(err)
	}
	var i, j backupInfo
	e.do(200, "POST", "/Backup/Create", e.tok, `{"Metadata":true}`, &i)
	if i.ServerVersion != "12.4.0.0" || i.BackupEngineVersion != "0.2.0" || filepath.Dir(i.Path) != e.Config.Backups() || !i.Options.Metadata || i.Options.Trickplay || !strings.HasSuffix(i.DateCreated, "+00:00") {
		t.Errorf("%+v", i)
	}
	if st, err := os.Stat(i.Path); err != nil || st.Mode().Perm() != 0o600 {
		t.Error("Sicherung ist für andere lesbar", err)
	}
	if err := os.WriteFile(filepath.Join(e.Config.Backups(), "kaputt.zip"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var l []backupInfo
	if e.do(200, "GET", "/Backup", e.tok, "", &l); len(l) != 1 || l[0] != i {
		t.Error(l)
	}
	if e.do(200, "GET", "/Backup/Manifest?path="+filepath.Base(i.Path), e.tok, "", &j); j != i {
		t.Error(j)
	}
	e.do(204, "GET", "/Backup/Manifest?path=kaputt.zip", e.tok, "")
	e.do(400, "GET", "/Backup/Manifest", e.tok, "")
	for _, p := range []string{"fehlt.zip", "../device.txt", "..", "/", "."} {
		e.do(404, "GET", "/Backup/Manifest?path="+p, e.tok, "")
	}
	e.do(400, "POST", "/Backup/Restore", e.tok, "{}")
	e.do(404, "POST", "/Backup/Restore", e.tok, `{"ArchiveFileName":"fehlt.zip"}`)

	// Vormerken ändert noch nichts, erst der Start spielt die Sicherung ein.
	if _, err := e.Store.DB.Exec(t.Context(), `UPDATE "InstantSettings" SET "Value" = 'nachher' WHERE "Key" = 'probe'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store.DB.Exec(t.Context(), `DELETE FROM "HomeSection"`); err != nil {
		t.Fatal(err)
	}
	k := config.Clone(e.Config.Server())
	k.ServerName = "nachher"
	if err := e.Config.Save("system", k); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]string{"ArchiveFileName": i.Path})
	e.do(204, "POST", "/Backup/Restore", e.tok, string(b))
	if x := <-e.restart; x != "Neustart" {
		t.Error(x)
	}
	if x, err := e.Store.Setting(t.Context(), "probe"); err != nil || x != "nachher" {
		t.Error("zu früh eingespielt", x, err)
	}
	dsn := filepath.Join(e.Config.Data(), "jellyfin.db")
	e.Store.DB.Close()
	if ok, err := RestorePending(t.Context(), e.Config.Paths, dsn, e.Log); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := RestorePending(t.Context(), e.Config.Paths, dsn, e.Log); err != nil || ok {
		t.Error("der Auftrag gilt nur einmal", ok, err)
	}
	d, err := db.Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := store.New(d, store.Paths{Data: e.Config.Program, Metadata: e.Config.Metadata()})
	if x, err := s.Setting(t.Context(), "probe"); err != nil || x != "vorher" {
		t.Error("eigene Tabellen nicht eingespielt", x, err)
	}
	var n int
	if err := d.QueryRow(t.Context(), `SELECT COUNT(*) FROM "HomeSection"`).Scan(&n); err != nil || n == 0 {
		t.Error("Abschnitte der Startseite fehlen", n, err)
	}
	neu, err := config.New(e.Config.Paths)
	if err != nil || neu.Server().ServerName == "nachher" {
		t.Error("Einstellungen nicht eingespielt", err)
	}
}

// BackupServiceTests.CreateBackupAsync_WithCorruptKeyframeDataRow_SkipsRowAndCompletesBackup
func TestBackupSkipsCorruptRow(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	rows, err := s.Store.DB.Query(t.Context(), `SELECT "Id" FROM "BaseItems" ORDER BY "Id" LIMIT 2`)
	if err != nil {
		t.Fatal(err)
	}
	var ids []dto.ID
	for rows.Next() {
		var id dto.ID
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	for i, x := range []string{"[0,1000,2000]", "[1,2,3"} {
		if _, err := s.Store.DB.Exec(t.Context(), `INSERT INTO "KeyframeData" ("ItemId", "TotalDuration", "KeyframeTicks") VALUES (?, ?, ?)`, ids[i], 60000, x); err != nil {
			t.Fatal(err)
		}
	}
	i, err := createArchive(t.Context(), s.Config, s.Store.DB, dto.BackupOptionsDto{}, s.Log)
	if err != nil {
		t.Fatal(err)
	}
	if b := zipFiles(t, i.Path)["Database/KeyframeData.json"]; b != `[{"ItemId":"`+ids[0].Dashed()+`","TotalDuration":60000,"KeyframeTicks":[0,1000,2000],"Item":null}]` {
		t.Error(b)
	}
}

// Was nicht passt oder unvollständig ist, wird abgelehnt, bevor etwas verändert ist.
func TestRestoreRejects(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.DiscardHandler)
	voll := zipFiles(t, originalBackup)
	p, dsn := emptyServer(t)
	zaehle := func() (n int) {
		d, err := db.Open(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		if err := d.QueryRow(t.Context(), `SELECT COUNT(*) FROM "BaseItems"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	vorher := zaehle()
	datei := filepath.Join(t.TempDir(), "sicherung.zip")
	for name, f := range map[string]func(m map[string]string){
		"ohne Manifest": func(m map[string]string) { delete(m, manifestName) },
		"neuerer Server": func(m map[string]string) {
			m[manifestName] = strings.Replace(m[manifestName], "12.4.0.0", "12.5.0.0", 1)
		},
		"anderes Format": func(m map[string]string) { m[manifestName] = strings.Replace(m[manifestName], "0.2.0", "0.3.0", 1) },
		"ohne Stand":     func(m map[string]string) { delete(m, "Database/HistoryRow.json") },
		"älterer Stand": func(m map[string]string) {
			m["Database/HistoryRow.json"] = `[{"MigrationId":"20250101000000_Alt","ProductVersion":"9"}]`
		},
		"abgeschnitten":     func(m map[string]string) { m["Database/BaseItems.json"] = m["Database/BaseItems.json"][:100000] },
		"fehlende Eltern":   func(m map[string]string) { m["Database/BaseItems.json"] = "[]" },
		"Ausbruch":          func(m map[string]string) { m["Config/../../fremd.xml"] = "x" },
		"Ausbruch absolut":  func(m map[string]string) { m["Data//etc/fremd"] = "x" },
		"Ausbruch Windows":  func(m map[string]string) { m[`Data\..\..\fremd`] = "x" },
		"falsche Datentyp.": func(m map[string]string) { m["Database/Peoples.json"] = `[{"Id":5,"Name":"x"}]` },
	} {
		m := map[string]string{}
		for k, v := range voll {
			m[k] = v
		}
		f(m)
		writeZip(t, datei, m)
		if err := RestoreBackup(t.Context(), p, dsn, datei, log); err == nil {
			t.Errorf("%s: angenommen", name)
		}
		if b, err := os.ReadFile(filepath.Join(p.Config, "system.xml")); err == nil && strings.Contains(string(b), "Referenz") {
			t.Fatalf("%s: Einstellungen trotz Ablehnung ersetzt", name)
		}
		if n := zaehle(); n != vorher {
			t.Errorf("%s: Datenbank verändert, %d statt %d", name, n, vorher)
		}
	}
	if l, _ := filepath.Glob(filepath.Join(p.Program, "..", "fremd*")); len(l) > 0 {
		t.Error("Datei außerhalb geschrieben", l)
	}
}
