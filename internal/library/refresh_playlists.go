package library

import (
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/probe/charset"
	"git.3dns.eu/3DNS/instant-server/internal/resolve"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	maxPlaylist        = 16 << 20
	maxPlaylistEntries = 100_000
)

// playlistFile ist die Endung einer Wiedergabeliste, die als Datei vorliegt; leer bei einer im Server angelegten (Ordner).
func playlistFile(i *store.Item) string {
	if i.Kind != dto.BaseItemKindPlaylist {
		return ""
	}
	switch e := strings.ToLower(filepath.Ext(i.Path)); e {
	case ".m3u", ".m3u8", ".pls", ".wpl", ".zpl":
		if st, err := os.Stat(i.Path); err == nil && st.Mode().IsRegular() {
			return e
		}
	}
	return ""
}

var plsEntry = regexp.MustCompile(`(?i)^\s*File(\d+)\s*=\s*(.+?)\s*$`)

// playlistEntries liest die Pfade aus dem Inhalt einer Wiedergabeliste.
func playlistEntries(ext string, b []byte) (l []string) {
	switch ext {
	case ".wpl", ".zpl":
		d := xml.NewDecoder(bytes.NewReader(b))
		d.Strict, d.Entity = false, xml.HTMLEntity
		d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil } // schon umgewandelt
		for len(l) < maxPlaylistEntries {
			t, err := d.RawToken()
			if err != nil {
				return l
			}
			if e, ok := t.(xml.StartElement); ok && strings.EqualFold(e.Name.Local, "media") {
				for _, a := range e.Attr {
					if strings.EqualFold(a.Name.Local, "src") {
						l = append(l, a.Value)
					}
				}
			}
		}
	case ".pls":
		type entry struct {
			n    int
			path string
		}
		var m []entry
		for line := range strings.Lines(string(b)) {
			if f := plsEntry.FindStringSubmatch(line); f != nil && len(m) < maxPlaylistEntries {
				n, _ := strconv.Atoi(f[1])
				m = append(m, entry{n, f[2]})
			}
		}
		slices.SortStableFunc(m, func(a, b entry) int { return cmp.Compare(a.n, b.n) })
		for _, e := range m {
			l = append(l, e.path)
		}
	default:
		for line := range strings.Lines(string(b)) {
			if line = strings.TrimSpace(line); line != "" && line[0] != '#' && len(l) < maxPlaylistEntries {
				l = append(l, line)
			}
		}
	}
	return l
}

// readPlaylist sucht die Titel einer Wiedergabelisten-Datei in den Bibliotheken (PlaylistItemsProvider).
func (s *Service) readPlaylist(ctx context.Context, i *store.Item) ([]store.Link, error) {
	f, err := os.Open(i.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxPlaylist+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxPlaylist {
		return nil, fmt.Errorf("Wiedergabeliste größer als %d MiB", maxPlaylist>>20)
	}
	libs, err := s.Config.Libraries()
	if err != nil {
		return nil, err
	}
	var roots []string
	for _, l := range libs {
		switch l.Type {
		case "", dto.CollectionTypeOptionsBoxsets, dto.CollectionTypeOptionsMixed:
		default:
			roots = append(roots, l.Locations...)
		}
	}
	text, _, _ := charset.ToUTF8(b)
	var links []store.Link
	for _, p := range playlistEntries(playlistFile(i), text) {
		p = strings.ReplaceAll(strings.TrimPrefix(p, "file://"), `\`, "/")
		if !fromFile(p) {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(i.Path), p)
		}
		p = filepath.Clean(p)
		if !resolve.Within(p, roots) {
			continue
		}
		for _, name := range slices.Compact([]string{p, norm.NFC.String(p), norm.NFD.String(p)}) {
			l, err := s.Store.ByPath(ctx, name, store.Load{})
			if err != nil {
				return nil, err
			}
			if len(l) > 0 {
				links = append(links, store.Link{ItemID: l[0].ID})
				break
			}
		}
	}
	return links, nil
}

// writePlaylist schreibt eine Wiedergabeliste in ihre Datei zurück (SavePlaylistFile); bei anderen tut es nichts.
func (s *Service) writePlaylist(ctx context.Context, i *store.Item) error {
	ext := playlistFile(i)
	if ext == "" {
		return nil
	}
	l, err := s.Store.Items(ctx, linkedIDs(i), store.Load{})
	if err != nil {
		return err
	}
	l = slices.DeleteFunc(l, func(c *store.Item) bool { return c.Path == "" || strings.ContainsAny(c.Path, "\r\n") })
	defer s.PauseWatch(i.Path)()
	if err := config.WriteFile(i.Path, renderPlaylist(ext, filepath.Dir(i.Path), l)); err != nil {
		return err
	}
	i.DateModified = modified(i.Path) // sonst gälte die Datei beim nächsten Einlesen als geändert
	return nil
}

func renderPlaylist(ext, dir string, l []*store.Item) []byte {
	var b bytes.Buffer
	line := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	path := func(i *store.Item) string {
		if r, err := filepath.Rel(dir, i.Path); err == nil && fromFile(i.Path) {
			return r
		}
		return i.Path
	}
	length := func(i *store.Item) time.Duration { return time.Duration(dto.V(i.RunTimeTicks)) * 100 }
	firstOf := func(l []string) string {
		if len(l) == 0 {
			return ""
		}
		return l[0]
	}
	switch ext {
	case ".pls":
		b.WriteString("[playlist]\n\n")
		for n, i := range l {
			fmt.Fprintf(&b, "File%d=%s\nTitle%d=%s\nLength%d=%d\n\n", n+1, path(i), n+1, line(i.Name), n+1, int(length(i).Seconds()))
		}
		fmt.Fprintf(&b, "NumberOfEntries=%d\nVersion=2\n", len(l))
	case ".wpl", ".zpl":
		head := `<?wpl version="1.0"?>`
		if ext == ".zpl" {
			head = `<?zpl version="2.0"?>`
		}
		b.WriteString(head + "\n<smil>\n  <head>\n    <title></title>\n  </head>\n  <body>\n    <seq>\n")
		for _, i := range l {
			b.WriteString("      <media")
			for _, a := range [][2]string{{"src", path(i)}, {"albumTitle", i.Album}, {"albumArtist", firstOf(i.AlbumArtists)}, {"trackTitle", i.Name},
				{"trackArtist", firstOf(i.Artists)}, {"duration", strconv.FormatInt(length(i).Milliseconds(), 10)}} {
				if a[1] != "" {
					fmt.Fprintf(&b, ` %s="%s"`, a[0], html.EscapeString(a[1]))
				}
			}
			b.WriteString(" />\n")
		}
		b.WriteString("    </seq>\n  </body>\n</smil>\n")
	default:
		b.WriteString("#EXTM3U\n")
		for _, i := range l {
			fmt.Fprintf(&b, "#EXTINF:%d,%s\n", int(length(i).Seconds()), line(i.Name))
			if i.Album != "" {
				fmt.Fprintf(&b, "#EXTALB:%s\n", line(i.Album))
			}
			if a := firstOf(i.AlbumArtists); a != "" {
				fmt.Fprintf(&b, "#EXTART:%s\n", line(a))
			}
			p := path(i)
			if strings.HasPrefix(p, "#") { // sonst wäre es ein Kommentar
				p = "./" + p
			}
			b.WriteString(p + "\n")
		}
	}
	return b.Bytes()
}
