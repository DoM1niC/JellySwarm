package resolve

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Entry ist eine Datei oder ein Ordner. Verknüpfungen erscheinen als das, worauf sie zeigen.
type Entry struct {
	Path, Name string
	IsDir      bool
	Size       int64
	Created    time.Time // nur Dateien
	Modified   time.Time // bei Ordnern: zuletzt etwas angelegt, gelöscht oder umbenannt
	ID         FileID    // nur Ordner; leer = unbekannt
	Link       bool      // ist eine Verknüpfung
	Err        error     // Eintrag ist da, aber nicht lesbar, z. B. weil das Ziel einer Verknüpfung fehlt
}

// FileID ist Gerät und Inode; daran werden Schleifen aus Verknüpfungen erkannt.
type FileID struct{ Dev, Ino uint64 }

// FS ist die Sicht auf die Platten. Alle Pfade sind absolut und stehen so in der Datenbank.
type FS interface {
	// ReadDir liefert die Einträge nach Namen sortiert. Ein Fehler heißt, dass der Inhalt unbekannt ist.
	ReadDir(path string) ([]Entry, error)
	Stat(path string) (Entry, error)
	// ReadFile liefert höchstens limit Bytes; für alles außer gewöhnlichen Dateien nichts.
	ReadFile(path string, limit int64) ([]byte, error)
}

// Disk liest vom Betriebssystem. Root wird jedem Pfad vorangestellt; leer heißt, die Pfade gelten wie sie sind.
type Disk struct{ Root string }

func (d Disk) ReadDir(path string) ([]Entry, error) {
	list, err := os.ReadDir(d.Root + path)
	if err != nil {
		return nil, err // auch bei halb gelesenem Ordner: lieber gar kein Ergebnis als ein unvollständiges
	}
	out := make([]Entry, 0, len(list))
	for _, l := range list {
		p := join(path, l.Name())
		e, err := d.Stat(p)
		if err != nil {
			if _, gone := os.Lstat(d.Root + p); errors.Is(gone, fs.ErrNotExist) {
				continue // zwischen Lesen und Nachsehen gelöscht
			}
			e = Entry{Path: p, Name: l.Name(), IsDir: l.IsDir(), Err: err}
		}
		e.Link = l.Type()&fs.ModeSymlink != 0
		out = append(out, e)
	}
	return out, nil
}

func (d Disk) Stat(path string) (Entry, error) {
	info, err := os.Stat(d.Root + path)
	if err != nil {
		return Entry{}, err
	}
	e := Entry{Path: path, Name: filepath.Base(path), IsDir: info.IsDir()}
	id, changed := sysInfo(info)
	e.Modified = info.ModTime()
	if e.IsDir {
		e.ID = id
		return e, nil
	}
	e.Size, e.Created = info.Size(), info.ModTime()
	if !changed.IsZero() && changed.Before(e.Created) {
		e.Created = changed // wie .NET unter Linux: die ältere von Inhalts- und Inode-Änderung
	}
	return e, nil
}

func (d Disk) ReadFile(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(d.Root + path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fs.ErrNotExist
	}
	if !info.Mode().IsRegular() {
		return nil, nil // z. B. .ignore → /dev/null
	}
	f, err := os.Open(d.Root + path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

func join(dir, name string) string {
	if dir == "/" {
		return dir + name
	}
	return dir + "/" + name
}
