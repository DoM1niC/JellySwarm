package library

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/tasks"
)

var videoKinds = []store.Kind{dto.BaseItemKindVideo, dto.BaseItemKindMovie, dto.BaseItemKindEpisode, dto.BaseItemKindTrailer, dto.BaseItemKindMusicVideo}

// MediaTasks sind die geplanten Aufgaben rund um Mediendateien.
func (s *Service) MediaTasks() []tasks.Task {
	x := &s.media
	return []tasks.Task{
		{
			Key: "RefreshChapterImages", Class: "Emby.Server.Implementations.ScheduledTasks.Tasks.ChapterImagesTask", Category: "Library",
			Name: "Extract Chapter Images", Description: "Creates thumbnails for videos that have chapters.",
			Triggers: []dto.TaskTriggerInfo{tasks.Daily(2*time.Hour, 4*time.Hour)}, Run: x.chapterTask,
		},
		{
			Key: "RefreshTrickplayImages", Class: "MediaBrowser.Providers.Trickplay.TrickplayImagesTask", Category: "Library",
			Name: "Generate Trickplay Images", Description: "Creates trickplay previews for videos in enabled libraries.",
			Triggers: []dto.TaskTriggerInfo{tasks.Daily(3*time.Hour, 0)},
			Run: func(ctx context.Context, progress func(float64)) error {
				return x.each(ctx, progress, store.MediaAll, videoKinds, func(i *store.Item) error { return s.RefreshTrickplay(ctx, i, false) })
			},
		},
		{
			Key: "MoveTrickplayImages", Class: "MediaBrowser.Providers.Trickplay.TrickplayMoveImagesTask", Category: "Maintenance",
			Name: "Migrate Trickplay Image Location", Description: "Moves existing trickplay files according to the library settings.",
			Run: func(ctx context.Context, progress func(float64)) error {
				return x.each(ctx, progress, store.MediaWithTrickplay, videoKinds, func(i *store.Item) error { return s.MoveTrickplay(ctx, i) })
			},
		},
		{
			Key: "KeyframeExtraction", Class: "Jellyfin.MediaEncoding.Hls.ScheduledTasks.KeyframeExtractionScheduledTask", Category: "Library",
			Name:        "Keyframe Extractor",
			Description: "Extracts keyframes from video files to create more precise HLS playlists. This task may run for a long time.",
			Run: func(ctx context.Context, progress func(float64)) error {
				return x.each(ctx, progress, store.MediaWithoutKeyframe, []store.Kind{dto.BaseItemKindEpisode, dto.BaseItemKindMovie}, func(i *store.Item) error { return x.keyframes(ctx, i) })
			},
		},
		{
			Key: "TaskExtractMediaSegments", Class: "Emby.Server.Implementations.ScheduledTasks.Tasks.MediaSegmentExtractionTask", Category: "Library",
			Name: "Media Segment Scan", Description: "Extracts or obtains media segments from MediaSegment enabled plugins.",
			Triggers: []dto.TaskTriggerInfo{tasks.Every(12 * time.Hour)}, Run: noProvider,
		},
		{
			Key: "AudioNormalization", Class: "Emby.Server.Implementations.ScheduledTasks.Tasks.AudioNormalizationTask", Category: "Library",
			Name: "Audio Normalization", Description: "Scans files for audio normalization data.",
			Triggers: []dto.TaskTriggerInfo{tasks.Every(24 * time.Hour)}, Run: x.loudnessTask,
		},
		{
			Key: "DownloadSubtitles", Class: "MediaBrowser.Providers.MediaInfo.SubtitleScheduledTask", Category: "Library",
			Name: "Download missing subtitles", Description: "Searches the internet for missing subtitles based on metadata configuration.",
			Triggers: []dto.TaskTriggerInfo{tasks.Every(24 * time.Hour)}, Run: noProvider,
		},
		{
			Key: "DownloadLyrics", Class: "MediaBrowser.Providers.Lyric.LyricScheduledTask", Category: "Library",
			Name: "Download missing lyrics", Description: "Downloads lyrics for songs",
			Triggers: []dto.TaskTriggerInfo{tasks.Every(24 * time.Hour)}, Run: noProvider,
		},
	}
}

// noProvider: Untertitel, Liedtexte und Abschnitte holen auch beim Original nur Plugins. Die Aufgaben gibt es trotzdem, damit Auslöser und
// Verlauf erhalten bleiben.
func noProvider(ctx context.Context, progress func(float64)) error {
	progress(100)
	return nil
}

// each ruft f für alle Einträge der Arten auf. Fehler einzelner Einträge landen im Protokoll und halten die Aufgabe nicht auf.
func (x *analyzer) each(ctx context.Context, progress func(float64), filter store.MediaFilter, kinds []store.Kind, f func(*store.Item) error) error {
	const batch = 100
	ids, err := x.s.Store.MediaIDs(ctx, filter, kinds...)
	if err != nil {
		return err
	}
	for start := 0; start < len(ids); start += batch {
		l, err := x.s.Store.Items(ctx, ids[start:min(len(ids), start+batch)], store.Load{})
		if err != nil {
			return err
		}
		for n, i := range l {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := f(i); err != nil && ctx.Err() == nil {
				x.s.Log.Error("Aufgabe an einer Datei gescheitert", "datei", i.Path, "fehler", err)
			}
			progress(100 * float64(start+n+1) / float64(len(ids)))
		}
	}
	progress(100)
	return ctx.Err()
}

func (x *analyzer) chapterTask(ctx context.Context, progress func(float64)) error {
	history := filepath.Join(x.s.Config.Cache(), "chapter-failures.txt")
	failures := readFailures(history)
	failed := make(map[string]bool, len(failures))
	for _, v := range failures {
		failed[strings.ToLower(v)] = true
	}
	return x.each(ctx, progress, store.MediaAll, videoKinds, func(i *store.Item) error {
		chapters, err := x.s.Store.Chapters(ctx, i.ID)
		if err != nil || len(chapters[i.ID]) == 0 {
			return err
		}
		src, err := x.s.MediaSource(ctx, i)
		if err != nil {
			return err
		}
		key := i.Path + strconv.FormatInt(probe.NetTicks(i.DateModified.Time), 10)
		l := chapters[i.ID]
		changed, err := x.chapterImages(ctx, i, src.MediaStreams, l, x.libOptions(ctx, i), !failed[strings.ToLower(key)])
		if err != nil && ctx.Err() == nil && !failed[strings.ToLower(key)] {
			failures, failed[strings.ToLower(key)] = append(failures, key), true
			if werr := writeFailures(history, failures); werr != nil {
				x.s.Log.Warn("Fehlgeschlagene Kapitelbilder nicht gemerkt", "fehler", werr)
			}
		}
		if changed {
			if serr := x.s.Store.SaveChapters(ctx, i.ID, l); serr != nil {
				return serr
			}
		}
		return err
	})
}

func (x *analyzer) keyframes(ctx context.Context, i *store.Item) error {
	t := i.Data.VideoType
	if probe.PathProtocol(i.Path) != dto.MediaProtocolFile || isShortcut(i) || i.Data.IsPlaceHolder || t != "" && t != dto.VideoTypeVideoFile {
		return nil
	}
	if st, err := os.Stat(i.Path); err != nil || !st.Mode().IsRegular() {
		return nil // Laufwerk gerade nicht da
	}
	k, err := x.s.Probe.Keyframes(ctx, i.Path)
	if err != nil {
		return err
	}
	return x.s.Store.SaveKeyframes(ctx, i.ID, k.DurationTicks, k.Ticks)
}

// loudnessTask misst die Lautheit von Alben und Titeln in Bibliotheken mit EnableLUFSScan.
func (x *analyzer) loudnessTask(ctx context.Context, progress func(float64)) error {
	measure := func(i *store.Item, paths []string) error {
		v, err := x.s.Probe.Loudness(ctx, paths...)
		if err != nil {
			return err
		}
		return x.s.Store.SetLoudness(ctx, i.ID, v)
	}
	usable := func(i *store.Item) bool {
		return i.Path != "" && probe.PathProtocol(i.Path) == dto.MediaProtocolFile && !isShortcut(i)
	}
	err := x.each(ctx, func(p float64) { progress(p / 2) }, store.MediaWithoutLoudness, []store.Kind{dto.BaseItemKindMusicAlbum}, func(i *store.Item) error {
		if !x.libOptions(ctx, i).EnableLUFSScan {
			return nil
		}
		q := store.NewQuery(nil)
		q.IncludeTypes, q.AncestorIDs, q.GroupByKey = []store.Kind{dto.BaseItemKindAudio}, []dto.ID{i.ID}, false
		tracks, _, err := x.s.Store.Find(ctx, q, store.Load{})
		if err != nil {
			return err
		}
		var paths []string
		for _, t := range tracks {
			if usable(t) {
				paths = append(paths, t.Path)
			}
		}
		if len(paths) < 2 { // bei einem Titel genügt dessen eigener Wert
			return nil
		}
		return measure(i, paths)
	})
	if err != nil {
		return err
	}
	return x.each(ctx, func(p float64) { progress(50 + p/2) }, store.MediaWithoutLoudness, []store.Kind{dto.BaseItemKindAudio}, func(i *store.Item) error {
		if !usable(i) || !x.libOptions(ctx, i).EnableLUFSScan {
			return nil
		}
		return measure(i, []string{i.Path})
	})
}
