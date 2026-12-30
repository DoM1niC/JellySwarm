package stats

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	doneShare   = 85             // ab so viel Prozent der Laufzeit gilt eine übernommene Wiedergabe als zu Ende gesehen, denn die Stelle selbst ist nicht bekannt
	longestPlay = 12 * time.Hour // so lange darf im Protokoll zwischen Beginn und Ende höchstens liegen
	importBatch = 500
)

// importOnce übernimmt einmalig, was vor dieser Statistik aufgezeichnet wurde.
func (s *Service) importOnce(ctx context.Context) error {
	done, err := s.Store.Setting(ctx, settingImport)
	if err != nil || done != "" {
		return err
	}
	// Seit wann der Server selbst aufzeichnet: Davon darf nichts doppelt erscheinen.
	until := time.Now()
	first, err := s.Store.Playbacks(ctx, store.PlaybackFilter{Limit: 1})
	if err != nil {
		return err
	}
	if len(first) > 0 {
		until = first[0].Started.Time
	}
	l, err := reportingRows(ctx, filepath.Join(s.Config.Data(), "playback_reporting.db"))
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil { // Die alte Datei ist eine Zugabe, an ihr soll nichts scheitern
		s.Log.Warn("Datenbank von Playback Reporting nicht lesbar", "fehler", err)
		l = nil
	}
	var after time.Time
	for _, p := range l {
		if p.Ended.After(after) {
			after = p.Ended.Time
		}
	}
	reported := len(l)
	logged, err := s.Store.LoggedPlaybacks(ctx, after)
	if err != nil {
		return err
	}
	l = append(l, pair(logged)...)
	l = slices.DeleteFunc(l, func(p *store.Playback) bool { return !p.Started.Before(until) })
	if err := s.enrich(ctx, l); err != nil {
		return err
	}
	l = slices.DeleteFunc(l, func(p *store.Playback) bool { return p.Seconds < minSeconds || !slices.Contains(Kinds, p.Kind) })
	for part := range slices.Chunk(l, importBatch) {
		if err := s.Store.SavePlaybacks(ctx, part...); err != nil {
			return err
		}
	}
	if len(l) > 0 {
		s.Log.Info("Frühere Wiedergaben in die Statistik übernommen", "anzahl", len(l), "aus_playback_reporting", reported, "seit", l[0].Started.Format("2006-01-02"))
	}
	return s.Store.SetSetting(ctx, settingImport, time.Now().UTC().Format(time.RFC3339))
}

// episodeName ist die Schreibweise des Plugins: „Serie - s01e02 - Titel“.
var episodeName = regexp.MustCompile(`^(.*) - s(\d+)e(\d+) - (.*)$`)

// reportingRows liest die Datenbank des Plugins „Playback Reporting“. Ihre Zeiten sind Ortszeit.
func reportingRows(ctx context.Context, file string) ([]*store.Playback, error) {
	if _, err := os.Stat(file); err != nil {
		return nil, err
	}
	// immutable: Das Plugin schreibt nicht mehr, und neben der Datei soll nichts entstehen.
	d, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: file}).EscapedPath(), RawQuery: "mode=ro&immutable=1"}).String())
	if err != nil {
		return nil, err
	}
	defer d.Close()
	r, err := d.QueryContext(ctx, `SELECT CAST(DateCreated AS TEXT), COALESCE(UserId, ''), COALESCE(ItemId, ''), COALESCE(ItemType, ''), COALESCE(ItemName, ''), COALESCE(PlaybackMethod, ''),
		COALESCE(ClientName, ''), COALESCE(DeviceName, ''), COALESCE(PlayDuration, 0) FROM PlaybackActivity ORDER BY DateCreated, rowid`)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var l []*store.Playback
	for r.Next() {
		p := &store.Playback{ID: dto.NewID(), Source: "report"}
		var date, user, item, kind, method string
		if err := r.Scan(&date, &user, &item, &kind, &p.Name, &method, &p.Client, &p.Device, &p.Seconds); err != nil {
			return nil, err
		}
		at, err := time.ParseInLocation("2006-01-02 15:04:05.9999999", strings.Replace(strings.TrimSuffix(date, "Z"), "T", " ", 1), time.Local)
		if err != nil {
			continue
		}
		if p.UserID, err = dto.ParseID(user); err != nil {
			continue
		}
		if p.ItemID, err = dto.ParseID(item); err != nil {
			continue
		}
		p.Kind, p.Started, p.Ended = store.Kind(kind), dto.At(at), dto.At(at.Add(time.Duration(p.Seconds)*time.Second))
		p.Method, p.Detail, _ = strings.Cut(method, " ")
		p.Detail = strings.Trim(p.Detail, "()")
		if m := episodeName.FindStringSubmatch(p.Name); m != nil && p.Kind == dto.BaseItemKindEpisode {
			season, _ := strconv.Atoi(m[2])
			episode, _ := strconv.Atoi(m[3])
			p.SeriesName, p.Season, p.Episode, p.Name = m[1], &season, &episode, m[4]
		}
		l = append(l, p)
	}
	return l, r.Err()
}

// pair setzt Beginn und Ende aus dem Aktivitätsprotokoll zu Wiedergaben zusammen. Ohne Ende ist nicht bekannt, wie lange es lief.
func pair(l []store.LoggedPlayback) (r []*store.Playback) {
	type key struct{ user, item dto.ID }
	open := map[key]time.Time{}
	last := map[key]*store.Playback{}
	for _, e := range l {
		k := key{e.User, e.Item}
		if !e.Stop {
			if _, there := open[k]; !there {
				open[k] = e.Date.Time
			}
			continue
		}
		start, there := open[k]
		if delete(open, k); !there || e.Date.Sub(start) > longestPlay {
			continue
		}
		seconds := int64(e.Date.Sub(start) / time.Second)
		if p := last[k]; p != nil && start.Sub(p.Ended.Time) < resumeWindow { // unterbrochen, zum Beispiel für eine andere Qualität
			p.Ended = e.Date
			p.Seconds += seconds
			continue
		}
		p := &store.Playback{ID: dto.NewID(), UserID: e.User, ItemID: e.Item, Started: dto.At(start), Ended: e.Date, Seconds: seconds, Source: "log"}
		last[k] = p
		r = append(r, p)
	}
	slices.SortStableFunc(r, func(a, b *store.Playback) int { return a.Started.Compare(b.Started.Time) })
	return r
}

// enrich ergänzt übernommene Wiedergaben um Angaben zum Titel und schätzt, wie weit gesehen wurde: Wer einen Film auf mehrere Abende verteilt, macht dort weiter, wo er war.
func (s *Service) enrich(ctx context.Context, l []*store.Playback) error {
	var ids []dto.ID
	items := map[dto.ID]*store.Item{}
	for _, p := range l {
		if _, there := items[p.ItemID]; !there {
			items[p.ItemID] = nil
			ids = append(ids, p.ItemID)
		}
	}
	for part := range slices.Chunk(ids, importBatch) {
		found, err := s.Store.Items(ctx, part, store.Load{})
		if err != nil {
			return err
		}
		for _, i := range found {
			items[i.ID] = i
		}
	}
	states := map[[2]dto.ID]store.PlayState{}
	if len(l) > 0 {
		known, err := s.Store.PlayStates(ctx, dto.EmptyID, l[0].Started.Time)
		if err != nil {
			return err
		}
		for _, x := range known {
			states[[2]dto.ID{x.User, x.Item}] = x
		}
	}
	seen := map[[2]dto.ID]int64{} // bisher gesehene Sekunden
	last := map[[2]dto.ID]*store.Playback{}
	for _, p := range l {
		if i := items[p.ItemID]; i != nil {
			p.Kind, p.Name, p.SeriesID = i.Kind, i.Name, i.SeriesID
			p.SeriesName = cmp.Or(i.SeriesName, i.Album)
			p.Season, p.Episode, p.RunTimeTicks = i.ParentIndexNumber, i.IndexNumber, dto.V(i.RunTimeTicks)
		}
		k := [2]dto.ID{p.UserID, p.ItemID}
		last[k] = p
		run := p.RunTimeTicks / dto.TicksPerSecond
		if run <= 0 {
			p.Seconds = min(p.Seconds, int64(4*time.Hour/time.Second))
			p.StartTicks, p.PositionTicks = 0, p.Seconds*dto.TicksPerSecond
			continue
		}
		p.Seconds = min(p.Seconds, run) // im Protokoll zählen Pausen mit
		before := seen[k]
		now := min(run, before+p.Seconds)
		p.StartTicks, p.PositionTicks, p.Completed = before*dto.TicksPerSecond, now*dto.TicksPerSecond, now*100 >= run*doneShare
		if seen[k] = now; p.Completed {
			seen[k] = 0
		}
	}
	// Bei der jeweils letzten Wiedergabe weiß Jellyfin es genau.
	for k, p := range last {
		x, there := states[k]
		if !there || x.Last.Sub(p.Ended.Time).Abs() > 10*time.Minute {
			continue
		}
		if p.Completed = x.Played && x.Position == 0; !p.Completed && x.Position > 0 {
			p.PositionTicks = x.Position
			p.StartTicks = max(0, min(p.StartTicks, x.Position))
		} else if p.Completed && p.RunTimeTicks > 0 {
			p.PositionTicks = p.RunTimeTicks
		}
	}
	return nil
}
