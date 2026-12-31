package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/tasks"
)

// taskTexts nennt zu den Schlüsseln der Aufgaben den Namen ihres Textes und ihrer Gruppe, damit jeder Client sie in seiner Sprache sieht.
var taskTexts = map[string][2]string{
	"DeleteCacheFiles":         {"TaskCleanCache", "TasksMaintenanceCategory"},
	"CleanLogFiles":            {"TaskCleanLogs", "TasksMaintenanceCategory"},
	"DeleteTranscodeFiles":     {"TaskCleanTranscode", "TasksMaintenanceCategory"},
	"CleanActivityLog":         {"TaskCleanActivityLog", "TasksMaintenanceCategory"},
	"OptimizeDatabaseTask":     {"TaskOptimizeDatabase", "TasksMaintenanceCategory"},
	"CleanupUserDataTask":      {"CleanupUserDataTask", "TasksMaintenanceCategory"},
	"MoveTrickplayImages":      {"TaskMoveTrickplayImages", "TasksMaintenanceCategory"},
	"RefreshLibrary":           {"TaskRefreshLibrary", "TasksLibraryCategory"},
	"RefreshPeople":            {"TaskRefreshPeople", "TasksLibraryCategory"},
	"RefreshChapterImages":     {"TaskRefreshChapterImages", "TasksLibraryCategory"},
	"RefreshTrickplayImages":   {"TaskRefreshTrickplayImages", "TasksLibraryCategory"},
	"AudioNormalization":       {"TaskAudioNormalization", "TasksLibraryCategory"},
	"DownloadLyrics":           {"TaskDownloadMissingLyrics", "TasksLibraryCategory"},
	"DownloadSubtitles":        {"TaskDownloadMissingSubtitles", "TasksLibraryCategory"},
	"KeyframeExtraction":       {"TaskKeyframeExtractor", "TasksLibraryCategory"},
	"TaskExtractMediaSegments": {"TaskExtractMediaSegments", "TasksLibraryCategory"},
	"PluginUpdates":            {"TaskUpdatePlugins", "TasksApplicationCategory"},
	"RefreshInternetChannels":  {"TaskRefreshChannels", "TasksChannelsCategory"},
}

// taskText liefert Name, Beschreibung und Gruppe einer Aufgabe in der Sprache culture.
func (s *Server) taskText(key, culture string) (name, text, gruppe string, ok bool) {
	k, ok := taskTexts[key]
	if !ok {
		return "", "", "", false
	}
	return localize.Text(k[0], culture), localize.Format(k[0]+"Description", culture, s.Config.Server().LogFileRetentionDays), localize.Text(k[1], culture), true
}

func (y *system) translated(t dto.TaskInfo, sprache string) dto.TaskInfo {
	if name, text, gruppe, ok := y.taskText(t.Key, sprache); ok {
		t.Name, t.Description, t.Category = name, text, gruppe
	}
	return t
}

func (y *system) taskList(c *Ctx) error {
	versteckt, an := c.Bool("isHidden"), c.Bool("isEnabled")
	r := []dto.TaskInfo{}
	if y.Tasks != nil && (an == nil || *an) { // abgeschaltete Aufgaben gibt es im Original nur bei Plugins
		sprache := y.language(c)
		for _, t := range y.Tasks.List() {
			if versteckt == nil || *versteckt == t.IsHidden {
				r = append(r, y.translated(t, sprache))
			}
		}
	}
	slices.SortStableFunc(r, func(a, b dto.TaskInfo) int {
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return c.JSON(r)
}

// taskOf sucht die Aufgabe einer Anfrage; anders als intern zählt nur die Kennung.
func (y *system) taskOf(c *Ctx) (dto.TaskInfo, error) {
	id := c.Str("taskId")
	if y.Tasks != nil {
		if t, ok := y.Tasks.Info(id); ok && strings.EqualFold(t.Id, id) {
			return t, nil
		}
	}
	return dto.TaskInfo{}, ErrNotFound
}

func (y *system) task(c *Ctx) error {
	t, err := y.taskOf(c)
	if err != nil {
		return err
	}
	return c.JSON(y.translated(t, y.language(c)))
}

func (y *system) startTask(c *Ctx) error {
	return y.withTask(c, func(id string) error { return y.Tasks.Run(id) })
}

func (y *system) stopTask(c *Ctx) error {
	return y.withTask(c, func(id string) error { return y.Tasks.Cancel(id) })
}

func (y *system) setTriggers(c *Ctx) error {
	return y.withTask(c, func(id string) error {
		var l []dto.TaskTriggerInfo
		if err := c.Body(&l); err != nil {
			return err
		}
		return y.Tasks.SetTriggers(id, l)
	})
}

func (y *system) withTask(c *Ctx, f func(id string) error) error {
	t, err := y.taskOf(c)
	if err != nil {
		return err
	}
	if err := f(t.Id); errors.Is(err, tasks.ErrTrigger) {
		return Bad("Ungültiger Auslöser")
	} else if err != nil {
		return err
	}
	return c.NoContent()
}

// scanning meldet, ob gerade die Bibliotheken eingelesen werden.
func (s *Server) scanning() bool {
	if s.Tasks == nil {
		return false
	}
	t, ok := s.Tasks.Info("RefreshLibrary")
	return ok && t.State != dto.TaskStateIdle
}

// SystemTasks sind die Aufgaben der Serververwaltung. Schlüssel, Klassen und Auslöser entsprechen dem Original, damit Einstellungen und Verlauf erhalten bleiben.
func (s *Server) SystemTasks() []tasks.Task {
	const ns, tag = "Emby.Server.Implementations.ScheduledTasks.Tasks.", 24 * time.Hour
	type trigger = []dto.TaskTriggerInfo
	leer := func(context.Context, func(float64)) error { return nil }
	folgen := tmdbConfig(s.Config.Paths).MissingEpisodeRefreshIntervalDays
	if folgen <= 0 {
		folgen = 7
	}
	l := []tasks.Task{
		{Key: "DeleteCacheFiles", Class: ns + "DeleteCacheFileTask", Triggers: trigger{tasks.Every(tag)}, Run: s.cleanCache},
		{Key: "CleanLogFiles", Class: ns + "DeleteLogFileTask", Triggers: trigger{tasks.Every(tag)}, Run: s.cleanLogs},
		{Key: "DeleteTranscodeFiles", Class: ns + "DeleteTranscodeFileTask", Triggers: trigger{tasks.Startup(), tasks.Every(tag)}, Run: func(ctx context.Context, p func(float64)) error {
			return s.removeOld(ctx, s.Config.Transcodes(), time.Now().Add(-tag), true, p, "transcode")
		}},
		{Key: "CleanActivityLog", Class: ns + "CleanActivityLogTask", Triggers: trigger{}, Run: s.cleanActivity},
		{Key: "OptimizeDatabaseTask", Class: ns + "OptimizeDatabaseTask", Triggers: trigger{tasks.Every(6 * time.Hour)}, Run: func(ctx context.Context, _ func(float64)) error {
			if s.scanning() {
				s.Log.Info("Die Datenbank wird später aufgeräumt, gerade werden die Bibliotheken eingelesen")
				return nil
			}
			return s.Store.DB.Optimize(ctx)
		}},
		{Key: "CleanupUserDataTask", Class: ns + "CleanupUserDataTask", Triggers: trigger{}, Run: func(ctx context.Context, _ func(float64)) error {
			r, err := s.Store.DB.Exec(ctx, `DELETE FROM "UserData" WHERE "ItemId" = ? AND "RetentionDate" < ?`, store.PlaceholderID, dto.At(time.Now().AddDate(0, 0, -90)))
			if err == nil {
				n, _ := r.RowsAffected()
				s.Log.Info("Nutzerdaten längst entfernter Medien gelöscht", "anzahl", n)
			}
			return err
		}},
		{Key: "RefreshLibrary", Class: ns + "RefreshMediaLibraryTask", Triggers: trigger{tasks.Every(12 * time.Hour)}, Run: func(ctx context.Context, p func(float64)) error {
			p(0)
			return s.Library.Scan(ctx, p)
		}},
		// Plugins und Kanäle gibt es hier nicht; die Aufgaben bleiben sichtbar, damit gespeicherte Auslöser gültig bleiben.
		{Key: "PluginUpdates", Class: ns + "PluginUpdateTask", Triggers: trigger{tasks.Startup(), tasks.Every(tag)}, Run: leer},
		{Key: "RefreshInternetChannels", Class: "Jellyfin.LiveTv.Channels.RefreshChannelsScheduledTask", Hidden: true, Triggers: trigger{tasks.Every(tag)}, Run: leer},
		{Key: "RefreshGuide", Class: "Jellyfin.LiveTv.Guide.RefreshGuideScheduledTask", HiddenIf: func() bool { return !s.LiveTV.Enabled() }, Name: "Refresh Guide",
			Description: "Downloads channel information from live tv services.", Category: "Live TV", Triggers: trigger{tasks.Every(tag)}, Run: s.LiveTV.RefreshGuide},
		{Key: "TmdbRefreshUpcomingEpisodes", Class: "MediaBrowser.Providers.Plugins.Tmdb.TV.TmdbUpcomingEpisodesTask", Category: "Library",
			Name: "Refresh upcoming and missing episodes (TheMovieDb)",
			Description: "Checks TheMovieDb for newly announced episodes and creates virtual entries for unaired and missing episodes, according to the TMDb plugin settings. " +
				"When both options are disabled, removes any virtual entries previously created.",
			Triggers: trigger{tasks.Every(time.Duration(folgen) * tag)}, Run: s.upcomingEpisodes},
	}
	for i := range l {
		if name, text, gruppe, ok := s.taskText(l[i].Key, s.Config.Server().UICulture); ok {
			l[i].Name, l[i].Description, l[i].Category = name, text, gruppe
		}
	}
	return l
}

func (s *Server) cleanCache(ctx context.Context, p func(float64)) error {
	if err := s.removeOld(ctx, s.Config.Cache(), time.Now().AddDate(0, 0, -30), true, func(x float64) { p(x * 0.9) }, "cache", "transcode"); err != nil {
		return err
	}
	return s.removeOld(ctx, filepath.Join(os.TempDir(), "jellyfin"), time.Now().AddDate(0, 0, -1), true, func(x float64) { p(90 + x*0.1) })
}

// cleanLogs entfernt auch die eigenen Protokolle (log_…), um die sich beim Original dessen Protokolldienst kümmert.
func (s *Server) cleanLogs(ctx context.Context, p func(float64)) error {
	return s.removeOld(ctx, s.Config.Log, time.Now().AddDate(0, 0, -max(1, s.Config.Server().LogFileRetentionDays)), false, p, "log")
}

func (s *Server) cleanActivity(ctx context.Context, _ func(float64)) error {
	tage := s.Config.Server().ActivityLogRetentionDays
	if tage == nil || *tage < 0 {
		return fmt.Errorf("die Aufbewahrung des Aktivitätsprotokolls muss mindestens 0 Tage betragen")
	}
	return s.Store.TrimActivity(ctx, dto.At(time.Now().AddDate(0, 0, -*tage)))
}

// removeOld löscht Dateien, die vor einem Zeitpunkt zuletzt geändert wurden, auf Wunsch auch leere Ordner. Die Kennzeichen der Ordner bleiben.
// Ordner mit anderen Kennzeichen als den genannten gehören nicht hierher (falsch eingestellter Pfad) und bleiben samt Inhalt unberührt.
func (s *Server) removeOld(ctx context.Context, dir string, vor time.Time, ordner bool, p func(float64), marken ...string) error {
	if err := config.Foreign(dir, false, marken...); err != nil {
		return err
	}
	var weg, leer []string
	err := filepath.WalkDir(dir, func(pfad string, e fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				s.Log.Warn("Beim Aufräumen übergangen", "pfad", pfad, "fehler", err)
			}
			return nil
		}
		st, err := e.Info()
		switch {
		case err != nil || pfad == dir:
		case e.IsDir():
			if err := config.Foreign(pfad, false, marken...); err != nil {
				s.Log.Warn("Beim Aufräumen übergangen", "pfad", pfad, "fehler", err)
				return fs.SkipDir
			}
			if time.Since(st.ModTime()) > time.Hour { // frisch angelegte Ordner braucht gerade jemand
				leer = append(leer, pfad)
			}
		case st.ModTime().Before(vor) && !strings.HasPrefix(e.Name(), ".jellyfin-") && e.Name() != "CACHEDIR.TAG":
			weg = append(weg, pfad)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i, pfad := range weg {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p(100 * float64(i) / float64(len(weg)))
		if err := os.Remove(pfad); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.Log.Warn("Datei nicht gelöscht", "pfad", pfad, "fehler", err)
		}
	}
	if ordner {
		for _, pfad := range slices.Backward(leer) {
			_ = os.Remove(pfad) // gelingt nur, wenn der Ordner leer ist
		}
	}
	p(100)
	return nil
}

// upcomingEpisodes hält fehlende und angekündigte Folgen aus TheMovieDb aktuell (TmdbUpcomingEpisodesTask). Sind beide Wünsche
// abgeschaltet, verschwinden die früher dafür angelegten Einträge.
func (s *Server) upcomingEpisodes(ctx context.Context, p func(float64)) error {
	k := tmdbConfig(s.Config.Paths)
	ja := true
	if !k.ImportUnairedEpisodes && !k.ImportMissingEpisodes || len(k.EnabledMissingEpisodeLibraries) == 0 {
		return s.removeVirtual(ctx, p)
	}
	l, _, err := s.Store.Find(ctx, &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindSeries}, HasTmdbID: &ja}, store.LoadAll)
	if err != nil {
		return err
	}
	for i, x := range l {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if x.Data.Status == dto.SeriesStatusEnded {
			continue
		}
		o := library.RefreshOptions{Metadata: dto.MetadataRefreshModeDefault, Images: dto.MetadataRefreshModeValidationOnly, Automated: true, Recursive: true}
		if _, err := s.Library.Refresh(ctx, x, o); err != nil {
			s.Log.Error("Angekündigte Folgen nicht aktualisiert", "serie", x.Name, "fehler", err)
		}
		p(100 * float64(i+1) / float64(len(l)))
	}
	return nil
}

func (s *Server) removeVirtual(ctx context.Context, p func(float64)) error {
	ja := true
	virtuell := func(k store.Kind) ([]*store.Item, error) {
		l, _, err := s.Store.Find(ctx, &store.Query{IncludeTypes: []store.Kind{k}, IsVirtual: &ja, HasTmdbID: &ja}, store.LoadAll)
		return l, err
	}
	folgen, err := virtuell(dto.BaseItemKindEpisode)
	if err != nil {
		return err
	}
	if len(folgen) > 0 {
		s.Log.Info("Fehlende Folgen aus TheMovieDb werden entfernt, die Funktion ist abgeschaltet", "anzahl", len(folgen))
		if err := s.Library.Delete(ctx, library.DeleteOptions{}, folgen...); err != nil {
			return err
		}
	}
	p(95)
	staffeln, err := virtuell(dto.BaseItemKindSeason)
	if err != nil {
		return err
	}
	staffeln = slices.DeleteFunc(staffeln, func(x *store.Item) bool {
		// Auch Staffeln ohne eigenen Ordner sind virtuell; ihre Folgen liegen direkt unter der Serie und sind nur über SeasonId zugeordnet.
		var n int
		err := s.Store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM "BaseItems" WHERE "Type" = ? AND ("SeasonId" = ? OR "ParentId" = ? OR "SeriesId" = ? AND "ParentIndexNumber" = ?)`,
			store.TypeName(dto.BaseItemKindEpisode), x.ID, x.ID, x.SeriesID, dto.V(x.IndexNumber)).Scan(&n)
		return err != nil || n > 0
	})
	if len(staffeln) == 0 {
		return nil
	}
	return s.Library.Delete(ctx, library.DeleteOptions{}, staffeln...)
}

// pluginFile ist die XML-Datei eines Plugins.
func pluginFile(p *config.Paths, name string) string { return filepath.Join(p.Plugins(), name) }
