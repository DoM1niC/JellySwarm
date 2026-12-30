package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Library ist eine Bibliothek: ein Ordner unter root/default mit Verknüpfungen (.mblink) auf die Medienordner,
// der Art als leerer Datei (movies.collection) und options.xml.
type Library struct {
	Name, Path string
	Type       dto.CollectionTypeOptions // leer = gemischt
	Locations  []string
	Options    *dto.LibraryOptions // gemeinsam genutzt, nicht verändern
}

// ErrInvalid kennzeichnet ungültige Angaben des Aufrufers.
var ErrInvalid = errors.New("ungültige Angabe")

// Libraries liest alle Bibliotheken.
func (m *Manager) Libraries() ([]Library, error) {
	l, err := os.ReadDir(m.Paths.Libraries())
	if err != nil {
		return nil, err
	}
	var r []Library
	for _, e := range l {
		dir := filepath.Join(m.Paths.Libraries(), e.Name())
		if st, err := os.Stat(dir); err != nil || !st.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		b, err := m.library(dir)
		if err != nil {
			return nil, err
		}
		r = append(r, b)
	}
	return r, nil
}

func (m *Manager) library(dir string) (Library, error) {
	b := Library{Name: filepath.Base(dir), Path: dir}
	l, err := os.ReadDir(dir)
	if err != nil {
		return b, err
	}
	for _, e := range l {
		switch ext := strings.ToLower(filepath.Ext(e.Name())); ext {
		case ".mblink":
			t, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				return b, err
			}
			if p := strings.TrimSpace(string(t)); p != "" {
				b.Locations = append(b.Locations, m.Expand(p))
			}
		case ".collection":
			if t, err := dto.ParseEnum[dto.CollectionTypeOptions](strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))); err == nil && b.Type == "" {
				b.Type = t
			}
		}
	}
	slices.Sort(b.Locations)
	b.Options, err = m.LibraryOptions(dir)
	return b, err
}

// LibraryOptions liest options.xml einer Bibliothek.
func (m *Manager) LibraryOptions(dir string) (*dto.LibraryOptions, error) {
	m.libMu.Lock()
	defer m.libMu.Unlock()
	if o := m.libs[dir]; o != nil {
		return o, nil
	}
	o := DefaultLibraryOptions()
	b, err := os.ReadFile(filepath.Join(dir, "options.xml"))
	if err == nil {
		err = Unmarshal(b, o)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, "options.xml"), err)
	}
	for i := range o.PathInfos {
		o.PathInfos[i].Path = m.Expand(o.PathInfos[i].Path)
	}
	m.libs[dir] = o
	return o, nil
}

// SaveLibraryOptions schreibt options.xml.
func (m *Manager) SaveLibraryOptions(dir string, o *dto.LibraryOptions) error {
	kopie := Clone(o)
	for i := range kopie.PathInfos {
		kopie.PathInfos[i].Path = m.Virtual(kopie.PathInfos[i].Path)
	}
	name := filepath.Join(dir, "options.xml")
	m.libMu.Lock()
	defer m.libMu.Unlock()
	alt, err := os.ReadFile(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := WriteFile(name, Marshal(kopie, DefaultLibraryOptions(), alt)); err != nil {
		return err
	}
	m.libs[dir] = o
	return nil
}

// LibraryDir ist der Ordner einer Bibliothek. Namen, die aus root/default herausführen, werden abgelehnt.
func (m *Manager) LibraryDir(name string) (string, error) {
	if name = strings.TrimSpace(name); name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return "", fmt.Errorf("%w: Name der Bibliothek", ErrInvalid)
	}
	dir := filepath.Join(m.Paths.Libraries(), name)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", fmt.Errorf("Bibliothek %q: %w", name, fs.ErrNotExist)
	}
	return dir, nil
}

func validName(t string) string {
	t = strings.Map(func(r rune) rune {
		if r == 0 || r == '/' {
			return ' '
		}
		return r
	}, strings.TrimSpace(t))
	return strings.TrimLeft(strings.TrimSpace(t), ".")
}

func isDir(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

// AddLibrary legt eine Bibliothek an und liefert ihren Ordner.
func (m *Manager) AddLibrary(name string, typ dto.CollectionTypeOptions, o *dto.LibraryOptions) (string, error) {
	if name = validName(name); name == "" {
		return "", fmt.Errorf("%w: Name der Bibliothek", ErrInvalid)
	}
	for _, p := range o.PathInfos {
		if !isDir(p.Path) {
			return "", fmt.Errorf("%w: den Ordner %s gibt es nicht", ErrInvalid, p.Path)
		}
	}
	dir := filepath.Join(m.Paths.Libraries(), name)
	for n := 2; isDir(dir); n++ {
		dir = fmt.Sprintf("%s%d", filepath.Join(m.Paths.Libraries(), name), n)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if typ != "" {
		if err := os.WriteFile(filepath.Join(dir, strings.ToLower(string(typ))+".collection"), nil, 0o644); err != nil {
			return "", err
		}
	}
	for _, p := range o.PathInfos {
		if err := m.link(dir, p.Path); err != nil {
			return "", err
		}
	}
	return dir, m.SaveLibraryOptions(dir, o)
}

func (m *Manager) link(dir, ziel string) error {
	name := strings.TrimSuffix(filepath.Base(ziel), filepath.Ext(ziel))
	for {
		f, err := os.OpenFile(filepath.Join(dir, name+".mblink"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if errors.Is(err, fs.ErrExist) {
			name += "1"
			continue
		}
		if err != nil {
			return err
		}
		_, err = f.WriteString(m.Virtual(ziel))
		return errors.Join(err, f.Close())
	}
}

// RemoveLibrary entfernt den Bibliotheksordner (nur Verknüpfungen und Einstellungen, nie Medien).
func (m *Manager) RemoveLibrary(name string) error {
	dir, err := m.LibraryDir(name)
	if err != nil {
		return err
	}
	m.forget()
	return os.RemoveAll(dir)
}

func (m *Manager) forget() {
	m.libMu.Lock()
	clear(m.libs)
	m.libMu.Unlock()
}

// RenameLibrary benennt eine Bibliothek um.
func (m *Manager) RenameLibrary(name, neu string) error {
	dir, err := m.LibraryDir(name)
	if err != nil {
		return err
	}
	if neu = validName(neu); neu == "" {
		return fmt.Errorf("%w: Name der Bibliothek", ErrInvalid)
	}
	ziel := filepath.Join(m.Paths.Libraries(), neu)
	if isDir(ziel) && !strings.EqualFold(dir, ziel) {
		return fmt.Errorf("Bibliothek %q: %w", neu, fs.ErrExist)
	}
	m.forget()
	return os.Rename(dir, ziel)
}

// AddPath nimmt einen Medienordner auf.
func (m *Manager) AddPath(name, p string) error {
	dir, err := m.LibraryDir(name)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(p) || !isDir(p) {
		return fmt.Errorf("Ordner %q: %w", p, fs.ErrNotExist)
	}
	if err := m.link(dir, filepath.Clean(p)); err != nil {
		return err
	}
	return m.syncPaths(dir)
}

// RemovePath nimmt einen Medienordner heraus.
func (m *Manager) RemovePath(name, p string) error {
	dir, err := m.LibraryDir(name)
	if err != nil {
		return err
	}
	l, err := filepath.Glob(filepath.Join(escapeGlob(dir), "*.mblink"))
	if err != nil {
		return err
	}
	for _, f := range l {
		if b, err := os.ReadFile(f); err == nil && strings.EqualFold(m.Expand(strings.TrimSpace(string(b))), p) {
			if err := os.Remove(f); err != nil {
				return err
			}
			break
		}
	}
	return m.syncPaths(dir)
}

func escapeGlob(t string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(t)
}

// syncPaths gleicht PathInfos mit den Verknüpfungen ab.
func (m *Manager) syncPaths(dir string) error {
	b, err := m.library(dir)
	if err != nil {
		return err
	}
	o := Clone(b.Options)
	o.PathInfos = slices.DeleteFunc(o.PathInfos, func(p dto.MediaPathInfo) bool { return !slices.Contains(b.Locations, p.Path) })
	for _, p := range b.Locations {
		if !slices.ContainsFunc(o.PathInfos, func(x dto.MediaPathInfo) bool { return x.Path == p }) {
			o.PathInfos = append(o.PathInfos, dto.MediaPathInfo{Path: p})
		}
	}
	return m.SaveLibraryOptions(dir, o)
}
