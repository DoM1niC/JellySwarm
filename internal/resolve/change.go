package resolve

import (
	"context"
	"fmt"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/naming"
)

// Change ist das Ergebnis für einen einzelnen Pfad.
type Change struct {
	// Parents sind die Ordner vom Bibliotheksordner bis zu dem, dessen Inhalt sich geändert hat, ohne Children. Beim
	// letzten sind die Extras neu ermittelt. Fehlt einer davon im Bestand oder hat dort eine andere Art, ist er selbst
	// neu aufzulösen (ResolvePath mit seinem Pfad).
	Parents []*Node
	// Nodes ist, was jetzt an den betroffenen Pfaden liegt. Kinder des letzten Ordners, für die Covers gilt und die hier
	// fehlen, gibt es nicht mehr.
	Nodes      []*Node
	Unreadable []string // wie Node.Unreadable

	path  string          // betroffener Ordner oder verschwundener Pfad
	files string          // Ordner, dessen Dateien neu gruppiert wurden
	dirs  map[string]bool // dessen Unterordner, nicht betroffen
}

// Covers meldet, ob ein Eintrag mit diesem Pfad von der Änderung betroffen und sein Zustand sicher bekannt ist.
func (c *Change) Covers(path string) bool {
	if Within(path, c.Unreadable) {
		return false
	}
	return c.path != "" && Within(path, []string{c.path}) || c.files != "" && naming.Dir(path) == c.files && !c.dirs[path]
}

// ResolvePath löst nur auf, was sich durch eine Änderung an path unterhalb von root geändert haben kann: bei einer
// Datei alle Dateien ihres Ordners, bei einem Ordner ihn selbst, bei Dateien eines Films in eigenem Ordner den Film.
func (r *Resolver) ResolvePath(ctx context.Context, root, path, collectionType string, opts *dto.LibraryOptions) (*Change, error) {
	run := r.start(ctx, collectionType, opts)
	cur, list, err := run.top(root)
	if err != nil {
		return nil, err
	}
	c := &Change{Parents: []*Node{{Item: cur.item}}}
	base := strings.TrimRight(cur.item.Path, "/")
	rest, below := strings.CutPrefix(path, base+"/")
	if !below {
		if strings.TrimRight(path, "/") != base {
			return nil, fmt.Errorf("%s liegt nicht in der Bibliothek %s", path, cur.item.Path)
		}
		c.path, c.Nodes = cur.item.Path, run.children(cur, list)
		return run.finishChange(c)
	}
	for at := base; ; {
		name, more, deeper := strings.Cut(rest, "/")
		at, rest = at+"/"+name, more
		e, ok := run.entry(at)
		if !ok || !e.IsDir {
			// Eine Datei kam hinzu, änderte sich oder verschwand; die übrigen können sich dadurch anders gruppieren.
			c.files, c.dirs = cur.item.Path, map[string]bool{}
			if !ok {
				c.path = at
			}
			var files []Entry
			for _, f := range run.read(cur.item.Path).entries {
				if f.IsDir {
					c.dirs[f.Path] = true
				} else {
					files = append(files, f)
				}
			}
			c.Nodes = run.children(cur, files)
			break
		}
		it := run.resolve(args{Entry: e, parent: cur, ctype: run.contentType(cur.item.Path)})
		if it != nil && it.IsFolder && deeper && more != "" {
			cur = run.enter(it, cur)
			run.enrich(it, cur.parent)
			c.Parents = append(c.Parents, &Node{Item: it})
			continue
		}
		c.path = at
		if it != nil {
			c.Nodes = []*Node{run.node(it, cur)}
		}
		break
	}
	last := c.Parents[len(c.Parents)-1]
	last.Touched = run.touched(cur.item.Path)
	run.addExtras(last, cur.parent)
	return run.finishChange(c)
}

func (r *run) finishChange(c *Change) (*Change, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	c.Unreadable = r.unreadablePaths()
	return c, nil
}
