package api

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

// Die Verwaltung ist eine eigene kleine Oberfläche ohne Bauschritt: Module für den Browser, wie sie hier liegen.
//
//go:embed admin
var adminFiles embed.FS

// adminPolicy: Nur eigene Skripte, Bilder auch von Anbietern (Vorschau beim Bearbeiten).
const adminPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data: blob: https:; font-src 'self'; connect-src 'self'; manifest-src 'self'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

type adminFile struct {
	art, tag  string
	b, packed []byte
}

var loadAdmin = sync.OnceValue(func() map[string]adminFile {
	m := map[string]adminFile{}
	_ = fs.WalkDir(adminFiles, "admin", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := adminFiles.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		f := adminFile{art: webTypes[path.Ext(p)], tag: `"` + hex.EncodeToString(sum[:8]) + `"`, b: b}
		if strings.HasPrefix(f.art, "text/") || path.Ext(p) == ".svg" {
			f.art, f.packed = strings.TrimSuffix(f.art, "; charset=utf-8")+"; charset=utf-8", pack(b)
		}
		m[strings.TrimPrefix(p, "admin/")] = f
		return nil
	})
	return m
})

const adminBase = `<base href="./">`

func adminPage(depth int) adminFile {
	f := loadAdmin()["index.html"]
	if depth > 0 {
		f.b = bytes.Replace(f.b, []byte(adminBase), []byte(`<base href="`+strings.Repeat("../", min(depth, 16))+`">`), 1)
		f.packed = nil
		f.tag = strings.TrimSuffix(f.tag, `"`) + "-" + strconv.Itoa(depth) + `"`
	}
	return f
}

// admin liefert die Verwaltung aus; name ist der Pfad hinter /admin/.
func (s *Server) admin(w http.ResponseWriter, r *http.Request, name string) {
	f, ok := loadAdmin()[name]
	if !ok || name == "index.html" {
		if strings.HasPrefix(name, "js/") || !strings.Contains(name, "/") && path.Ext(name) != "" && !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Jede Seite hat eine eigene Adresse. Die Dateien liegen eine oder mehrere Ebenen darüber, das steht in <base>.
		_, below, _ := strings.Cut(strings.ToLower(r.URL.EscapedPath()), "/admin/")
		f = adminPage(strings.Count(below, "/"))
	}
	h := w.Header()
	h.Set("Content-Type", f.art)
	h.Set("ETag", f.tag)
	h.Set("Cache-Control", "no-cache") // immer nachfragen: Nach einem Update passen alte Module nicht zu neuen
	h.Set("Content-Security-Policy", adminPolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Vary", "Accept-Encoding")
	b := f.b
	if f.packed != nil && gzipAllowed(r) {
		b = f.packed
		h.Set("Content-Encoding", "gzip")
	}
	serveWhole(w, r, b)
}
