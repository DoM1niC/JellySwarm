package api

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Sicherungen haben das Format des Originals (FullSystemBackup, Version 0.2.0): eine Zip-Datei mit den Tabellen als JSON, den Einstellungen
// und auf Wunsch Untertiteln, Vorschaubildern und Metadaten. Beide Server lesen die Sicherungen des anderen.
const (
	backupEngine   = "0.2.0"
	manifestName   = "manifest.json"
	minBackupSpace = 5_368_709_115
	pendingRestore = "instant-restore.json" // Auftrag zum Wiederherstellen im Datenordner, wird beim nächsten Start ausgeführt
)

type backupManifest struct {
	ServerVersion       string
	BackupEngineVersion string
	DateCreated         string // mit Zeitzone, wie .NET einen DateTimeOffset schreibt
	DatabaseTables      []string
	Options             dto.BackupOptionsDto
}

type backupInfo struct {
	ServerVersion       string
	BackupEngineVersion string
	DateCreated         string
	Path                string
	Options             dto.BackupOptionsDto
}

func (m *backupManifest) info(datei string) backupInfo {
	return backupInfo{m.ServerVersion, m.BackupEngineVersion, m.DateCreated, datei, m.Options}
}

func (y *system) registerBackup() {
	y.on("ListBackups", y.backups)
	y.on("GetBackup", y.backupManifest)
	y.on("CreateBackup", y.createBackup)
	y.on("StartRestoreBackup", y.restoreBackup)
}

func readManifest(datei string) (*backupManifest, error) {
	z, err := zip.OpenReader(datei)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	return manifestOf(&z.Reader)
}

func manifestOf(z *zip.Reader) (*backupManifest, error) {
	f, err := z.Open(manifestName)
	if err != nil {
		return nil, errors.New("keine Sicherung von Jellyfin, manifest.json fehlt")
	}
	defer f.Close()
	var m backupManifest
	if err := dto.Decode(io.LimitReader(f, 1<<20), &m); err != nil {
		return nil, fmt.Errorf("%s: %w", manifestName, err)
	}
	return &m, nil
}

func (y *system) backups(c *Ctx) error {
	l, err := filepath.Glob(filepath.Join(globEscape(y.Config.Backups()), "*.zip"))
	if err != nil {
		return err
	}
	r := []backupInfo{}
	for _, p := range l {
		m, err := readManifest(p)
		if err != nil {
			y.Log.Warn("Sicherung nicht lesbar", "datei", filepath.Base(p), "fehler", err)
			continue
		}
		r = append(r, m.info(p))
	}
	slices.SortStableFunc(r, func(a, b backupInfo) int {
		x, _ := dto.ParseTime(a.DateCreated)
		y, _ := dto.ParseTime(b.DateCreated)
		return y.Compare(x.Time)
	})
	return c.JSON(r)
}

func globEscape(t string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(t)
}

// backupFile sucht eine Sicherung. Vom angegebenen Pfad zählt nur der Dateiname, gelesen wird immer aus dem Ordner der Sicherungen.
func (y *system) backupFile(p string) (string, error) {
	datei := filepath.Join(y.Config.Backups(), filepath.Base(filepath.Clean("/"+p)))
	if st, err := os.Stat(datei); err != nil || !st.Mode().IsRegular() {
		return "", ErrNotFound
	}
	return datei, nil
}

func (y *system) backupManifest(c *Ctx) error {
	datei, err := y.backupFile(c.Need("path"))
	if err != nil {
		return err
	}
	m, err := readManifest(datei)
	if err != nil {
		y.Log.Warn("Sicherung nicht lesbar", "datei", filepath.Base(datei), "fehler", err)
		return c.NoContent()
	}
	return c.JSON(m.info(datei))
}

func (y *system) createBackup(c *Ctx) error {
	o := dto.BackupOptionsDto{Database: true}
	if err := c.BodyOptional(&o); err != nil {
		return err
	}
	if !y.backup.TryLock() {
		return &Error{Status: http.StatusConflict, Text: "Es wird schon eine Sicherung angelegt."}
	}
	defer y.backup.Unlock()
	if y.scanning() {
		return &Error{Status: http.StatusConflict, Text: "Während die Bibliotheken eingelesen werden, lässt sich keine Sicherung anlegen."}
	}
	if err := os.MkdirAll(y.Config.Backups(), 0o755); err != nil {
		return err
	}
	if n, err := freeSpace(y.Config.Backups()); err != nil {
		return err
	} else if n < minBackupSpace {
		return c.JSONStatus(http.StatusInsufficientStorage, "Für eine Sicherung müssen mindestens 5 GB frei sein.")
	}
	// Eine Sicherung darf dauern; sie läuft auch weiter, wenn der Client nicht so lange wartet.
	i, err := createArchive(context.WithoutCancel(c.R.Context()), y.Config, y.Store.DB, o, y.Log)
	if err != nil {
		return err
	}
	return c.JSON(i)
}

func (y *system) restoreBackup(c *Ctx) error {
	var a dto.BackupRestoreRequestDto
	if err := c.bodyObject(&a); err != nil {
		return err
	}
	if a.ArchiveFileName == "" {
		return badField("ArchiveFileName", "The ArchiveFileName field is required.")
	}
	datei, err := y.backupFile(a.ArchiveFileName)
	if err != nil {
		return err
	}
	if y.Restart == nil {
		return unsupported("Zum Wiederherstellen muss der Server neu starten können")(c)
	}
	b, err := json.Marshal(filepath.Base(datei))
	if err != nil {
		return err
	}
	if err := config.WriteFile(filepath.Join(y.Config.Data(), pendingRestore), b); err != nil {
		return err
	}
	y.Log.Warn("Beim Neustart wird eine Sicherung eingespielt", "datei", filepath.Base(datei))
	y.needRestart()
	y.stopLater(y.Restart, dto.SessionMessageTypeServerRestarting, 500*time.Millisecond)
	return c.NoContent()
}

// ── Anlegen ──

// createArchive legt eine Sicherung im Ordner der Sicherungen an. Die Datenbank ist wie beim Original immer dabei.
func createArchive(ctx context.Context, k *config.Manager, d *db.DB, o dto.BackupOptionsDto, log *slog.Logger) (i backupInfo, err error) {
	start := time.Now()
	if err := d.Optimize(ctx); err != nil {
		log.Warn("Datenbank vor der Sicherung nicht aufgeräumt", "fehler", err)
	}
	m := &backupManifest{ServerVersion: bundled, BackupEngineVersion: backupEngine, DateCreated: start.UTC().Format("2006-01-02T15:04:05.9999999-07:00"), Options: o}
	if err := os.MkdirAll(k.Backups(), 0o755); err != nil {
		return i, err
	}
	ziel := filepath.Join(k.Backups(), "jellyfin-backup-"+start.Format("20060102150405")+".zip")
	f, err := os.CreateTemp(k.Backups(), ".sicherung-*")
	if err != nil {
		return i, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	w := &backupWriter{z: zip.NewWriter(f), start: start}
	if m.DatabaseTables, err = w.database(ctx, d, log); err != nil {
		return i, fmt.Errorf("Datenbank sichern: %w", err)
	}
	if err := w.files(ctx, k, o); err != nil {
		return i, err
	}
	b, err := json.Marshal(m)
	if err != nil {
		return i, err
	}
	if err := w.file(manifestName, b); err != nil {
		return i, err
	}
	if err := errors.Join(w.z.Close(), f.Chmod(0o600), f.Sync(), f.Close()); err != nil { // enthält Kennwörter und Token
		return i, err
	}
	if err := os.Rename(f.Name(), ziel); err != nil {
		return i, err
	}
	log.Info("Sicherung angelegt", "datei", filepath.Base(ziel), "dauer", time.Since(start).Round(time.Millisecond))
	return m.info(ziel), nil
}

type backupWriter struct {
	z     *zip.Writer
	start time.Time
}

func (w *backupWriter) entry(name string) (io.Writer, error) {
	return w.z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: w.start})
}

func (w *backupWriter) file(name string, b []byte) error {
	e, err := w.entry(name)
	if err == nil {
		_, err = e.Write(b)
	}
	return err
}

func (w *backupWriter) copy(name, quelle string) error {
	f, err := os.Open(quelle)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // inzwischen gelöscht
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return err
	}
	h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: st.ModTime()}
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif":
		h.Method = zip.Store // schon gepackt
	}
	e, err := w.z.CreateHeader(h)
	if err == nil {
		_, err = io.Copy(e, f)
	}
	return err
}

func (w *backupWriter) tree(ctx context.Context, name, dir string) error {
	return filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return err
		case e.IsDir():
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		return w.copy(name+"/"+filepath.ToSlash(rel), p)
	})
}

func (w *backupWriter) files(ctx context.Context, k *config.Manager, o dto.BackupOptionsDto) error {
	l, err := os.ReadDir(k.Config)
	if err != nil {
		return err
	}
	for _, e := range l {
		if x := filepath.Ext(e.Name()); !e.IsDir() && (x == ".xml" || x == ".json") {
			if err := w.copy("Config/"+e.Name(), filepath.Join(k.Config, e.Name())); err != nil {
				return err
			}
		}
	}
	dirs := [][2]string{{"Config/users", k.Users()}, {"Config/ScheduledTasks", filepath.Join(k.Config, "ScheduledTasks")}, {"Root", k.Root()},
		{"Data/collections", filepath.Join(k.Data(), "collections")}, {"Data/playlists", filepath.Join(k.Data(), "playlists")}, {"Data/ScheduledTasks", filepath.Join(k.Data(), "ScheduledTasks")}}
	if o.Subtitles {
		dirs = append(dirs, [2]string{"Data/subtitles", filepath.Join(k.Data(), "subtitles")})
	}
	if o.Trickplay {
		dirs = append(dirs, [2]string{"Data/trickplay", k.Trickplay()})
	}
	if o.Metadata {
		dirs = append(dirs, [2]string{"Data/metadata", k.Metadata()})
		if d := filepath.Join(k.Program, "metadata"); filepath.Clean(k.Metadata()) != d {
			dirs = append(dirs, [2]string{"Data/metadata-default", d})
		}
	}
	for _, d := range dirs {
		if err := w.tree(ctx, d[0], d[1]); err != nil {
			return err
		}
	}
	return nil
}

// ── Wiederherstellen ──

// RestorePending spielt die Sicherung ein, die ein Administrator dafür vorgemerkt hat. Aufrufen, bevor Einstellungen und Datenbank geöffnet werden;
// danach beides neu lesen. dsn ist die Adresse der Datenbank wie in Options.Database. ok meldet, ob etwas eingespielt wurde. Der Auftrag gilt nur
// einmal, auch bei einem Fehler: Der Server startet dann mit dem alten Stand.
func RestorePending(ctx context.Context, p *config.Paths, dsn string, log *slog.Logger) (ok bool, err error) {
	auftrag := filepath.Join(p.Data(), pendingRestore)
	b, err := os.ReadFile(auftrag)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := os.Remove(auftrag); err != nil {
		return false, err // sonst liefe das Wiederherstellen bei jedem Start
	}
	var name string
	if err := json.Unmarshal(b, &name); err != nil || name != filepath.Base(name) {
		return false, errors.New("Auftrag zum Wiederherstellen nicht lesbar")
	}
	log.Warn("Sicherung wird eingespielt", "datei", name)
	if err := RestoreBackup(ctx, p, dsn, filepath.Join(p.Backups(), name), log); err != nil {
		return false, fmt.Errorf("%s: %w", name, err)
	}
	log.Warn("Sicherung eingespielt", "datei", name)
	return true, nil
}

// RestoreBackup spielt eine Sicherung ein. Der Server darf dabei nicht laufen. Erst wenn die Datenbank vollständig und in sich stimmig
// eingelesen ist, werden Dateien ersetzt und beides gültig.
func RestoreBackup(ctx context.Context, p *config.Paths, dsn, datei string, log *slog.Logger) error {
	zr, err := zip.OpenReader(datei)
	if err != nil {
		return err
	}
	defer zr.Close()
	z := &zr.Reader
	m, err := manifestOf(z)
	if err != nil {
		return err
	}
	eigene, _ := versionOf(bundled)
	if v, ok := versionOf(m.ServerVersion); !ok || slices.Compare(v, eigene) > 0 || m.BackupEngineVersion != backupEngine {
		return fmt.Errorf("die Sicherung stammt von einem anderen Stand (Jellyfin %q, Format %q)", m.ServerVersion, m.BackupEngineVersion)
	}
	// Den Ort der Metadaten nennen die bisherigen Einstellungen, eigene Pfade der Sicherung gelten erst nach dem Neustart.
	alt, err := config.NewPaths(p.Program, p.Config, p.Cache(), p.Log, p.Web, p.FFmpeg)
	if err != nil {
		return err
	}
	metadaten := filepath.Join(p.Program, "metadata")
	if k, err := config.New(alt); err == nil {
		metadaten = k.Metadata()
	}
	ziele := [][2]string{{"Data/metadata-default/", filepath.Join(p.Program, "metadata")}, {"Data/metadata/", metadaten}, {"Config/", p.Config}, {"Data/", p.Data()}, {"Root/", p.Root()}}
	ziel := map[*zip.File]string{} // vorab für alle, damit eine unzulässige Sicherung nichts verändert
	for _, f := range z.File {
		if ziel[f], err = target(f.Name, ziele); err != nil {
			return err
		}
	}
	kopieren := func() error {
		for _, f := range z.File {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if p := ziel[f]; p != "" {
				if err := extract(f, p); err != nil {
					return fmt.Errorf("%s: %w", f.Name, err)
				}
			}
		}
		return nil
	}
	if !m.Options.Database {
		return kopieren()
	}
	if dsn == "" {
		dsn = filepath.Join(p.Data(), "jellyfin.db")
	}
	d, err := db.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer d.Close()
	return restoreDatabase(ctx, d, z, log, kopieren)
}

// target ist der Platz einer Datei der Sicherung; der erste passende Ordner zählt. Leer heißt: gehört nicht ins Dateisystem.
// Namen, die aus dem Zielordner hinausführen, werden abgelehnt.
func target(name string, ziele [][2]string) (string, error) {
	n := strings.ReplaceAll(name, `\`, "/")
	if strings.HasSuffix(n, "/") || strings.HasPrefix(n, "Data/jellyfin.db") { // die Datenbank kommt nur über ihre Tabellen zurück
		return "", nil
	}
	for _, z := range ziele {
		if rel, ok := strings.CutPrefix(n, z[0]); ok {
			if !filepath.IsLocal(rel) {
				return "", fmt.Errorf("unzulässiger Name %q in der Sicherung", name)
			}
			return filepath.Join(z[1], filepath.FromSlash(rel)), nil
		}
	}
	return "", nil
}

func extract(f *zip.File, ziel string) error {
	if err := os.MkdirAll(filepath.Dir(ziel), 0o755); err != nil {
		return err
	}
	mode := fs.FileMode(0o644)
	if st, err := os.Stat(ziel); err == nil {
		mode = st.Mode().Perm()
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	t, err := os.CreateTemp(filepath.Dir(ziel), ".sicherung-*")
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	_, err = io.Copy(t, r)
	if err := errors.Join(err, t.Chmod(mode), t.Close()); err != nil {
		return err
	}
	return os.Rename(t.Name(), ziel)
}
