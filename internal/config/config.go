package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Paths sind die Ordner des Servers, wie das Original sie anlegt.
type Paths struct {
	Program, Config, Log, Web, FFmpeg string // Program ist JELLYFIN_DATA_DIR
	App                               string // eigene Oberfläche unter /app, leer = keine

	cache, metadata atomic.Pointer[string]
}

func (p *Paths) Data() string      { return filepath.Join(p.Program, "data") }
func (p *Paths) Root() string      { return filepath.Join(p.Program, "root") }
func (p *Paths) Libraries() string { return filepath.Join(p.Program, "root", "default") }
func (p *Paths) Plugins() string   { return filepath.Join(p.Program, "plugins", "configurations") }
func (p *Paths) Trickplay() string { return filepath.Join(p.Data(), "trickplay") }
func (p *Paths) Backups() string   { return filepath.Join(p.Data(), "backups") }
func (p *Paths) Users() string     { return filepath.Join(p.Config, "users") }

// Cache und Metadata lassen sich in der Oberfläche ändern.
func (p *Paths) Cache() string    { return *p.cache.Load() }
func (p *Paths) Metadata() string { return *p.metadata.Load() }

// Expand setzt die Platzhalter %AppDataPath% und %MetadataPath% ein, Virtual ist die Umkehrung.
func (p *Paths) Expand(t string) string {
	return strings.ReplaceAll(strings.ReplaceAll(t, "%AppDataPath%", p.Data()), "%MetadataPath%", p.Metadata())
}

func (p *Paths) Virtual(t string) string {
	for _, x := range [][2]string{{p.Data(), "%AppDataPath%"}, {p.Metadata(), "%MetadataPath%"}} {
		if t == x[0] || strings.HasPrefix(t, x[0]+"/") {
			return x[1] + t[len(x[0]):]
		}
	}
	return t
}

// PathsFromEnv liest die Ordner aus denselben Umgebungsvariablen wie das Original.
func PathsFromEnv() (*Paths, error) {
	xdg := func(name, sonst string) string {
		if v := os.Getenv(name); v != "" {
			return v
		}
		home, _ := os.UserHomeDir()
		return filepath.Join(home, sonst)
	}
	data := os.Getenv("JELLYFIN_DATA_DIR")
	if data == "" {
		data = filepath.Join(xdg("XDG_DATA_HOME", ".local/share"), "jellyfin")
	}
	cfg := os.Getenv("JELLYFIN_CONFIG_DIR")
	if cfg == "" {
		cfg = filepath.Join(data, "config")
		if _, err := os.Stat(cfg); err != nil {
			cfg = filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), "jellyfin")
		}
	}
	cache := os.Getenv("JELLYFIN_CACHE_DIR")
	if cache == "" {
		cache = filepath.Join(xdg("XDG_CACHE_HOME", ".cache"), "jellyfin")
	}
	log := os.Getenv("JELLYFIN_LOG_DIR")
	if log == "" {
		log = filepath.Join(data, "log")
	}
	web := os.Getenv("JELLYFIN_WEB_DIR")
	if web == "" {
		exe, _ := os.Executable()
		web = filepath.Join(filepath.Dir(exe), "jellyfin-web")
	}
	ff := os.Getenv("JELLYFIN_FFMPEG")
	if ff == "" {
		ff = os.Getenv("JELLYFIN_FFMPEG__PATH")
	}
	return NewPaths(data, cfg, cache, log, web, ff)
}

// NewPaths legt die Ordner an und prüft ihre Kennzeichen (.jellyfin-data usw.), damit kein falscher Ordner benutzt wird.
func NewPaths(data, cfg, cache, log, web, ffmpeg string) (*Paths, error) {
	for _, d := range []*string{&data, &cfg, &cache, &log, &web} {
		a, err := filepath.Abs(*d)
		if err != nil {
			return nil, err
		}
		*d = a
	}
	p := &Paths{Program: data, Config: cfg, Log: log, Web: web, FFmpeg: ffmpeg}
	p.cache.Store(&cache)
	p.metadata.Store(dto.P(filepath.Join(data, "metadata")))
	for _, m := range [][2]string{{cfg, "config"}, {log, "log"}, {filepath.Join(data, "plugins"), "plugin"}, {data, "data"}, {cache, "cache"}, {p.Data(), "data"}, {p.Root(), "root"}} {
		if err := Marker(m[0], m[1]); err != nil {
			return nil, err
		}
	}
	return p, os.MkdirAll(p.Libraries(), 0o755)
}

// Marker legt einen Ordner samt Kennzeichen an. Trägt er schon ein anderes, ist es der falsche Ordner.
func Marker(dir, name string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := Foreign(dir, false, name); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".jellyfin-"+name), os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	return f.Close()
}

// Foreign meldet einen Fehler, wenn dir ein Kennzeichen trägt, das nicht erwartet wird: Dann liegen dort andere Daten des Servers, und
// Aufräumen wäre ihr Ende. Mit deep zählen auch alle Unterordner.
func Foreign(dir string, deep bool, names ...string) error {
	return filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil { // Unlesbares überspringt auch das Original
			if e != nil && e.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if e.IsDir() {
			if p != dir && !deep {
				return fs.SkipDir
			}
			return nil
		}
		n := strings.ToLower(e.Name())
		if x, ok := strings.CutPrefix(n, ".jellyfin-"); ok && !slices.Contains(names, x) {
			return fmt.Errorf("%s ist als %s gekennzeichnet, erwartet war .jellyfin-%s", filepath.Dir(p), e.Name(), strings.Join(names, " oder .jellyfin-"))
		}
		return nil
	})
}

// Branding ist branding.xml; den Ort des Startbilds kennt die API nicht.
type BrandingOptions struct {
	LoginDisclaimer      string `json:"LoginDisclaimer,omitzero"`
	CustomCss            string `json:"CustomCss,omitzero"`
	SplashscreenEnabled  bool   `json:"SplashscreenEnabled"`
	SplashscreenLocation string `json:"SplashscreenLocation,omitzero"`
}

var stores = map[string]func() any{
	"system":       func() any { return defaultServer() },
	"network":      func() any { return defaultNetwork() },
	"encoding":     func() any { return defaultEncoding() },
	"livetv":       func() any { return defaultLiveTv() },
	"xbmcmetadata": func() any { return defaultNfo() },
	"metadata":     func() any { return &dto.MetadataConfiguration{UseFileCreationTimeForDateAdded: true} },
	"branding":     func() any { return &BrandingOptions{} },
	"database": func() any {
		return &dto.DatabaseConfigurationOptions{DatabaseType: "Jellyfin-SQLite", LockingBehavior: dto.DatabaseLockingBehaviorTypesNoLock}
	},
}

// ErrUnknown: es gibt keine Einstellungen mit diesem Namen.
var ErrUnknown = errors.New("unbekannte Einstellungen")

// Manager hält die Einstellungen. Gelesene Werte sind gemeinsam genutzt und dürfen nicht verändert werden; zum Ändern Clone nehmen.
type Manager struct {
	*Paths
	mu       sync.Mutex
	werte    sync.Map // Name → Zeiger auf den Struct
	onChange []func(key string)

	libMu sync.Mutex
	libs  map[string]*dto.LibraryOptions
}

// New liest alle Einstellungen ein.
func New(p *Paths) (*Manager, error) {
	m := &Manager{Paths: p, libs: map[string]*dto.LibraryOptions{}}
	for k := range stores {
		if err := m.load(k); err != nil {
			return nil, err
		}
	}
	m.paths()
	if _, err := os.Stat(m.file("system")); errors.Is(err, fs.ErrNotExist) {
		neu := Clone(m.Server())
		neu.PluginRepositories = dto.List[dto.RepositoryInfo]{{Name: "Jellyfin Stable", Url: "https://repo.jellyfin.org/files/plugin/manifest.json", Enabled: true}}
		neu.CastReceiverApplications = dto.List[dto.CastReceiverApplication]{{Id: "F007D354", Name: "Stable"}, {Id: "6F511C87", Name: "Unstable"}}
		return m, m.Save("system", neu)
	}
	return m, nil
}

func (m *Manager) file(key string) string { return filepath.Join(m.Config, key+".xml") }

func (m *Manager) load(key string) error {
	v := stores[key]()
	b, err := os.ReadFile(m.file(key))
	if err == nil {
		err = Unmarshal(b, v)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		// Eine kaputte Datei darf nicht still durch Vorgaben ersetzt und beim nächsten Speichern überschrieben werden.
		return fmt.Errorf("%s: %w", m.file(key), err)
	}
	m.werte.Store(key, v)
	return nil
}

func (m *Manager) paths() {
	s := m.Server()
	meta := filepath.Join(m.Program, "metadata")
	if strings.TrimSpace(s.MetadataPath) != "" {
		meta = s.MetadataPath
	}
	m.metadata.Store(&meta)
	if err := os.MkdirAll(meta, 0o755); err != nil {
		slog.Error("Metadaten-Ordner nicht nutzbar", "ordner", meta, "fehler", err)
	}
	if strings.TrimSpace(s.CachePath) != "" {
		if err := Marker(s.CachePath, "cache"); err != nil {
			slog.Error("Cache-Ordner nicht nutzbar, es bleibt beim bisherigen", "ordner", s.CachePath, "bisher", m.Cache(), "fehler", err)
		} else {
			m.cache.Store(dto.P(s.CachePath))
		}
	}
}

// Get liefert Einstellungen nach Namen (Groß-/Kleinschreibung egal).
func (m *Manager) Get(key string) (any, error) {
	v, ok := m.werte.Load(strings.ToLower(key))
	if !ok {
		return nil, ErrUnknown
	}
	return v, nil
}

func get[T any](m *Manager, key string) *T { v, _ := m.werte.Load(key); return v.(*T) }

func (m *Manager) Server() *dto.ServerConfiguration { return get[dto.ServerConfiguration](m, "system") }
func (m *Manager) Network() *dto.NetworkConfiguration {
	return get[dto.NetworkConfiguration](m, "network")
}
func (m *Manager) Encoding() *dto.EncodingOptions { return get[dto.EncodingOptions](m, "encoding") }
func (m *Manager) LiveTv() *dto.LiveTvOptions     { return get[dto.LiveTvOptions](m, "livetv") }
func (m *Manager) Nfo() *dto.XbmcMetadataOptions {
	return get[dto.XbmcMetadataOptions](m, "xbmcmetadata")
}
func (m *Manager) Dates() *dto.MetadataConfiguration {
	return get[dto.MetadataConfiguration](m, "metadata")
}
func (m *Manager) Branding() *BrandingOptions { return get[BrandingOptions](m, "branding") }

// Transcodes ist der Ordner für umgewandelte Dateien.
func (m *Manager) Transcodes() string {
	if t := m.Encoding().TranscodingTempPath; t != "" {
		return t
	}
	return filepath.Join(m.Cache(), "transcodes")
}

// Fresh liefert einen leeren Struct mit Vorgaben, in den sich eine Anfrage einlesen lässt.
func Fresh(key string) (any, error) {
	f, ok := stores[strings.ToLower(key)]
	if !ok {
		return nil, ErrUnknown
	}
	return f(), nil
}

// OnChange meldet jede gespeicherte Änderung.
func (m *Manager) OnChange(f func(key string)) { m.onChange = append(m.onChange, f) }

// Save prüft, schreibt und übernimmt neue Einstellungen. Danach gehört v dem Manager.
func (m *Manager) Save(key string, v any) error {
	key = strings.ToLower(key)
	alt, err := m.Get(key)
	if err != nil {
		return err
	}
	if reflect.TypeOf(alt) != reflect.TypeOf(v) {
		return fmt.Errorf("%s: falsche Art %T", key, v)
	}
	if err := m.check(alt, v); err != nil {
		return err
	}
	m.mu.Lock()
	b, err := os.ReadFile(m.file(key))
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		write := WriteFile
		if key == "network" || key == "livetv" || key == "database" { // Kennwörter von Zertifikat, Tunern und Datenbank
			write = WriteSecret
		}
		err = write(m.file(key), Marshal(v, stores[key](), b))
	}
	if err == nil {
		m.werte.Store(key, v)
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if key == "system" {
		m.paths()
	}
	for _, f := range m.onChange {
		f(key)
	}
	return nil
}

func (m *Manager) check(alt, neu any) error {
	ordner := func(vorher, p string, schreiben bool) error {
		if strings.TrimSpace(p) == "" || p == vorher {
			return nil
		}
		if st, err := os.Stat(p); err != nil || !st.IsDir() {
			return fmt.Errorf("%s: %w", p, fs.ErrNotExist)
		}
		if !schreiben {
			return nil
		}
		f, err := os.CreateTemp(p, ".schreibtest-*")
		if err != nil {
			return err
		}
		f.Close()
		return os.Remove(f.Name())
	}
	switch n := neu.(type) {
	case *dto.ServerConfiguration:
		a := alt.(*dto.ServerConfiguration)
		if err := errors.Join(ordner(a.MetadataPath, n.MetadataPath, true), ordner(a.CachePath, n.CachePath, true)); err != nil || n.CachePath == a.CachePath || strings.TrimSpace(n.CachePath) == "" {
			return err
		}
		return Foreign(n.CachePath, false, "cache")
	case *dto.EncodingOptions:
		a := alt.(*dto.EncodingOptions)
		if strings.TrimSpace(n.EncoderAppPath) != "" && n.EncoderAppPath != a.EncoderAppPath {
			return errors.New("der Pfad zu ffmpeg lässt sich nicht über die API ändern")
		}
		if err := ordner(a.TranscodingTempPath, n.TranscodingTempPath, false); err != nil || n.TranscodingTempPath == a.TranscodingTempPath || strings.TrimSpace(n.TranscodingTempPath) == "" {
			return err
		}
		return Foreign(n.TranscodingTempPath, true, "transcode")
	}
	return nil
}

// Clone kopiert einen Einstellungs-Struct über seine XML-Form.
func Clone[T any](v *T) *T {
	n := new(T)
	leer := new(T)
	if err := Unmarshal(Marshal(v, leer, nil), n); err != nil {
		panic(err) // selbst erzeugtes XML
	}
	return n
}

// WriteFile ersetzt eine Datei in einem Schritt; gleicher Inhalt wird nicht neu geschrieben.
func WriteFile(name string, b []byte) error {
	mode := fs.FileMode(0o644)
	if st, err := os.Stat(name); err == nil {
		mode = st.Mode().Perm()
	}
	return writeFile(name, b, mode)
}

// WriteSecret ist WriteFile für Dateien mit Zugangsdaten: Nur der Dienst darf sie lesen, auch wenn es sie schon mit weiteren Rechten gibt.
func WriteSecret(name string, b []byte) error {
	_ = os.Chmod(name, 0o600) // für den Fall, dass der Inhalt gleich bleibt
	return writeFile(name, b, 0o600)
}

func writeFile(name string, b []byte, mode fs.FileMode) error {
	if alt, err := os.ReadFile(name); err == nil && bytes.Equal(alt, b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(name), "."+filepath.Base(name)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

// ReadNetwork liest nur network.xml aus dem Ordner dir; fehlt sie oder ist sie kaputt, gelten die Vorgaben.
func ReadNetwork(dir string) *dto.NetworkConfiguration {
	v := defaultNetwork()
	if b, err := os.ReadFile(filepath.Join(dir, "network.xml")); err != nil || Unmarshal(b, v) != nil {
		return defaultNetwork()
	}
	return v
}
