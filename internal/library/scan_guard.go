package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/resolve"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Schutz vor Massenlöschung: Medien liegen oft auf mehreren Platten. Fehlt eine, sieht das aus, als wären ihre Dateien gelöscht.
// Verschwindet viel auf einmal, wird es gemerkt und erst entfernt, wenn es bei einem späteren Scan immer noch fehlt.
const (
	massCount   = 50        // ab so vielen Einträgen …
	massPart    = 5         // … und mehr als einem Fünftel des Bestands
	emptiedDir  = 10        // ein Ordner, der so viele Einträge hatte und jetzt ganz leer ist, war wohl eingehängt
	holdMissing = time.Hour // so lange müssen sie fehlen
)

func isMass(gone, total int) bool { return gone >= massCount && gone*massPart > total }

func heldKey(top dto.ID) string { return "scan.missing:" + top.String() }

// loadHeld liest die Merkliste: Zeitpunkt → Einträge, die seitdem fehlen.
func (x *scanner) loadHeld(ctx context.Context, top dto.ID) (map[dto.ID]time.Time, error) {
	v, err := x.s.Store.Setting(ctx, heldKey(top))
	if err != nil {
		return nil, err
	}
	m := map[dto.ID]time.Time{}
	var l map[string][]dto.ID
	if v != "" {
		if err := json.Unmarshal([]byte(v), &l); err != nil {
			x.s.Log.Warn("Merkliste fehlender Einträge unlesbar, sie beginnt neu", "fehler", err)
		}
	}
	for t, ids := range l {
		if n, err := strconv.ParseInt(t, 10, 64); err == nil {
			for _, id := range ids {
				m[id] = time.Unix(n, 0)
			}
		}
	}
	return m, nil
}

func (x *scanner) saveHeld(ctx context.Context, top dto.ID, m map[dto.ID]time.Time) error {
	v := ""
	if len(m) > 0 {
		l := map[string][]dto.ID{}
		for id, t := range m {
			k := strconv.FormatInt(t.Unix(), 10)
			l[k] = append(l[k], id)
		}
		b, err := json.Marshal(l)
		if err != nil {
			return err
		}
		v = string(b)
	}
	if old, err := x.s.Store.Setting(ctx, heldKey(top)); err != nil || old == v {
		return err
	}
	return x.s.Store.SetSetting(ctx, heldKey(top), v)
}

// prune entfernt, was von der Platte verschwunden ist, und hält verdächtig große Mengen zurück.
func (x *scanner) prune(ctx context.Context, plans []*plan) error {
	due, fresh := make([][]*store.ScanRow, len(plans)), make([][]*store.ScanRow, len(plans))
	type sum struct{ gone, total int }
	libs := map[string]sum{}
	for n, p := range plans {
		for _, r := range p.missing {
			if since, ok := p.held[r.ID]; !ok {
				fresh[n] = append(fresh[n], r)
			} else if p.start.Sub(since) >= holdMissing {
				due[n] = append(due[n], r)
			}
		}
		for _, b := range p.libs {
			s := libs[b.Path]
			libs[b.Path] = sum{s.gone + len(fresh[n]), s.total + p.total}
		}
	}
	for n, p := range plans {
		hold := isMass(len(fresh[n]), p.total)
		for _, b := range p.libs {
			hold = hold || isMass(libs[b.Path].gone, libs[b.Path].total)
		}
		held := fresh[n]
		if !hold {
			held = x.emptied(p, fresh[n])
		}
		gone := slices.Concat(due[n], slices.DeleteFunc(slices.Clone(fresh[n]), func(r *store.ScanRow) bool { return slices.Contains(held, r) }))
		for _, r := range held {
			p.held[r.ID] = p.start
		}
		if len(held) > 0 {
			x.reportHeld(ctx, p, held)
		}
		if err := x.removeRows(ctx, p, gone); err != nil {
			return err
		}
		for _, r := range gone {
			delete(p.held, r.ID)
		}
		if err := x.saveHeld(ctx, p.id, p.held); err != nil {
			return err
		}
	}
	return nil
}

// emptied findet Einträge aus Ordnern, die es noch gibt, die aber völlig leer sind: vermutlich fehlt dort eine Platte.
func (x *scanner) emptied(p *plan, gone []*store.ScanRow) (held []*store.ScanRow) {
	type state struct{ exists, empty bool }
	seen := map[string]state{}
	dirs := map[string][]*store.ScanRow{}
	for _, r := range gone {
		dir := path.Dir(r.Path)
		for ; resolve.Within(dir, []string{p.path}); dir = path.Dir(dir) { // der nächste Ordner, den es noch gibt
			s, ok := seen[dir]
			if !ok {
				l, err := x.disk().ReadDir(dir)
				s = state{!errors.Is(err, fs.ErrNotExist), err == nil && len(l) == 0}
				seen[dir] = s
			}
			if s.exists {
				break
			}
		}
		dirs[dir] = append(dirs[dir], r)
	}
	for dir, l := range dirs {
		if seen[dir].empty && len(l) >= emptiedDir {
			held = append(held, l...)
		}
	}
	return held
}

func (x *scanner) reportHeld(ctx context.Context, p *plan, held []*store.ScanRow) {
	x.s.Log.Error("Sehr viele Einträge sind auf einmal verschwunden. Sie bleiben erhalten; fehlen sie in einer Stunde noch, entfernt sie der nächste Scan. Ist eine Platte nicht eingehängt?",
		"ordner", p.path, "verschwunden", len(held), "bestand", p.total, "beispiel", held[0].Path)
	e := dto.ActivityLogEntry{
		Name: fmt.Sprintf("%d Einträge in %s nicht mehr gefunden", len(held), p.path), Type: "LibraryScanDeletionHeld", Severity: dto.LogLevelWarning,
		ShortOverview: "Sie bleiben vorerst erhalten. Ist eine Platte nicht eingehängt?",
		Overview:      fmt.Sprintf("Bestand vorher: %d, zum Beispiel fehlt %s. Fehlen die Einträge in einer Stunde noch, entfernt sie der nächste Scan.", p.total, held[0].Path),
	}
	if len(p.libs) > 0 {
		e.ItemId = ItemID(x.s.Config, dto.BaseItemKindCollectionFolder, p.libs[0].Path).String()
	}
	if err := x.s.Store.Log(ctx, e); err != nil {
		x.s.Log.Error("Aktivitätsprotokoll nicht geschrieben", "fehler", err)
	}
}

// removeRows entfernt verschwundene Einträge. Was auf sie zeigte, zeigt danach auf ihre Nachfolger.
func (x *scanner) removeRows(ctx context.Context, p *plan, gone []*store.ScanRow) error {
	if len(gone) == 0 {
		return nil
	}
	missing := map[dto.ID]bool{}
	ids := make([]dto.ID, len(gone))
	for n, r := range gone {
		ids[n], missing[r.ID] = r.ID, true
	}
	for _, r := range gone {
		if p.successor[r.ID].IsEmpty() && !(&store.Item{Kind: r.Kind}).IsVideo() {
			continue
		}
		to := p.successor[r.ID]
		if to.IsEmpty() || missing[to] {
			linked, err := x.s.Store.LinkedVersions(ctx, r.ID)
			if err != nil {
				return err
			}
			linked = slices.DeleteFunc(linked, func(id dto.ID) bool { return missing[id] })
			if len(linked) == 0 {
				continue
			}
			to = linked[0]
		}
		if err := x.handOver(ctx, r.ID, to); err != nil {
			return err
		}
	}
	for part := range slices.Chunk(ids, 500) {
		if err := ctx.Err(); err != nil {
			return err
		}
		items, err := x.s.Store.Items(ctx, part, store.LoadAll)
		if err != nil {
			return err
		}
		if err := x.remove(ctx, items); err != nil {
			return err
		}
	}
	return nil
}

// emptyLibraries schützt davor, dass der Ordner der Einstellungen fehlt: Sind alle Bibliotheken zugleich weg, wartet das Entfernen.
func (x *scanner) emptyLibraries(ctx context.Context, lost int, none bool) (hold bool, err error) {
	const key = "scan.nolibraries"
	v, err := x.s.Store.Setting(ctx, key)
	if err != nil {
		return true, err
	}
	if !none || lost < 2 {
		if v != "" {
			err = x.s.Store.SetSetting(ctx, key, "")
		}
		return false, err
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil && x.now().Sub(t) >= holdMissing {
		return false, x.s.Store.SetSetting(ctx, key, "")
	} else if err != nil {
		if err := x.s.Store.SetSetting(ctx, key, x.now().UTC().Format(time.RFC3339)); err != nil {
			return true, err
		}
	}
	x.s.Log.Error("Alle Bibliotheken sind auf einmal verschwunden; der Bestand bleibt vorerst unverändert", "ordner", x.s.Config.Paths.Libraries(), "bibliotheken", lost)
	return true, nil
}
