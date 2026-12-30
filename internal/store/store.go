package store

import (
	"context"
	"regexp"
	"strings"
	"unicode/utf8"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// PlaceholderID ist der Eintrag, an dem Wiedergabestände gelöschter Titel hängen, bis sie wieder auftauchen.
var PlaceholderID = dto.MustID("00000000000000000000000000000001")

// Paths sind die Ordner, deren Lage in der Datenbank durch Platzhalter ersetzt wird.
type Paths struct {
	Data     string // %AppDataPath%
	Metadata string // %MetadataPath%
}

// Store liest und schreibt den Bestand.
type Store struct {
	DB    *db.DB
	Paths Paths
}

// New verbindet Datenbank und Pfade.
func New(d *db.DB, p Paths) *Store { return &Store{DB: d, Paths: p} }

func (s *Store) expandPath(p string) string {
	if !strings.HasPrefix(p, "%") {
		return p
	}
	if r, ok := strings.CutPrefix(p, "%AppDataPath%"); ok {
		return s.Paths.Data + r
	}
	if r, ok := strings.CutPrefix(p, "%MetadataPath%"); ok {
		return s.Paths.Metadata + r
	}
	return p
}

// storedPath ist ReverseVirtualPath des Originals.
func (s *Store) storedPath(p string) string {
	if s.Paths.Data != "" {
		if r, ok := cutDir(p, s.Paths.Data); ok {
			p = "%AppDataPath%" + r
		}
	}
	if s.Paths.Metadata != "" {
		if r, ok := cutDir(p, s.Paths.Metadata); ok {
			p = "%MetadataPath%" + r
		}
	}
	return p
}

func cutDir(p, dir string) (string, bool) {
	r, ok := strings.CutPrefix(p, dir)
	return r, ok && (r == "" || r[0] == '/')
}

var (
	reNonWord = regexp.MustCompile(`[^\p{L}\p{N}\s]`)
	reSpaces  = regexp.MustCompile(`\s+`)
)

// RemoveDiacritics entfernt Akzente genau wie das Original (ß bleibt, æ wird ae).
func RemoveDiacritics(s string) string {
	anders := func(r rune) bool { _, ok := accents[r]; return ok || r == utf8.RuneError }
	if strings.IndexFunc(s, anders) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if t, ok := accents[r]; ok {
			b.WriteString(t)
		} else if r != utf8.RuneError {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// CleanValue ist GetCleanValue des Originals: ohne Akzente, klein, Satzzeichen als Leerzeichen.
func CleanValue(s string) string {
	if strings.TrimSpace(s) == "" {
		return s
	}
	s = strings.ToLower(RemoveDiacritics(s))
	s = reNonWord.ReplaceAllString(s, " ")
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}

func splitList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return strings.Split(s, "|")
}

func joinList(l []string) string {
	gesehen := make(map[string]bool, len(l))
	var b strings.Builder
	for _, x := range l {
		k := strings.ToLower(x)
		if gesehen[k] || strings.TrimSpace(x) == "" {
			continue
		}
		gesehen[k] = true
		if b.Len() > 0 {
			b.WriteByte('|')
		}
		b.WriteString(x)
	}
	return b.String()
}

// Exists meldet, ob ein Eintrag existiert.
func (s *Store) Exists(ctx context.Context, id dto.ID) bool {
	var n int
	return s.DB.QueryRow(ctx, `SELECT 1 FROM "BaseItems" WHERE "Id" = ?`, id).Scan(&n) == nil
}
