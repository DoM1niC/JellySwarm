package library

import (
	"context"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// scansMedia meldet, ob über das Nötigste hinaus gelesen werden soll. Ohne Angabe gilt Default.
func (o *RefreshOptions) scansMedia() bool {
	return o.Metadata == "" || o.Metadata == dto.MetadataRefreshModeDefault || o.Metadata == dto.MetadataRefreshModeFullRefresh
}

func (x *analyzer) video(ctx context.Context, i *store.Item, o RefreshOptions, opt *dto.LibraryOptions, remote bool) error {
	s := x.s
	var info *probe.Info
	if !isShortcut(i) || remote && i.Data.ShortcutPath != "" {
		var err error
		if info, err = s.Probe.Probe(ctx, probe.Request{Source: x.probeSource(i), Chapters: true}); err != nil {
			return err
		}
	}
	subtitles, err := s.Probe.ExternalStreams(ctx, x.external(i, dto.MediaStreamTypeSubtitle), dto.MediaStreamTypeSubtitle, 0)
	if err != nil {
		return err
	}
	audio, err := s.Probe.ExternalStreams(ctx, x.external(i, dto.MediaStreamTypeAudio), dto.MediaStreamTypeAudio, 0)
	if err != nil {
		return err
	}
	// Alle gefundenen Dateien, auch unlesbare: Sonst gälte das Video bei jedem Durchsuchen als geändert.
	i.Data.SubtitleFiles, i.Data.AudioFiles = x.sidePaths(i, dto.MediaStreamTypeSubtitle), x.sidePaths(i, dto.MediaStreamTypeAudio)

	var own []dto.MediaStream
	var attachments []dto.MediaAttachment
	var chapters []store.Chapter
	if info != nil {
		own, attachments, chapters = info.Streams, info.Attachments, info.Chapters
		i.TotalBitrate, i.RunTimeTicks, i.Data.Container = info.Bitrate, info.RunTimeTicks, info.Container
		if t := i.Data.VideoType; t == dto.VideoTypeBluRay || t == dto.VideoTypeDvd {
			i.Size = info.Size
		}
		embeddedInfo(i, info, o.ReplaceAllMetadata, opt)
		if err := x.embeddedPeople(ctx, i, info, o.ReplaceAllMetadata); err != nil {
			return err
		}
		i.Data.Timestamp = string(dto.V(info.Timestamp))
		if i.Data.Video3DFormat == "" {
			i.Data.Video3DFormat = dto.V(info.Video3DFormat)
		}
	} else {
		old, err := s.Store.Streams(ctx, i.ID)
		if err != nil {
			return err
		}
		own = slices.DeleteFunc(old[i.ID], func(st dto.MediaStream) bool { return st.IsExternal })
	}
	streams := allowedSubtitles(probe.MergeStreams(subtitles, audio, own), opt.AllowEmbeddedSubtitles)

	main := videoStream(&dto.MediaSourceInfo{MediaStreams: streams}, nil)
	i.Width, i.Height, i.Data.DefaultVideoStreamIndex = 0, 0, nil
	if main != nil {
		i.Width, i.Height, i.Data.DefaultVideoStreamIndex = dto.V(main.Width), dto.V(main.Height), dto.P(main.Index)
	}
	i.Data.HasSubtitles = slices.ContainsFunc(streams, func(st dto.MediaStream) bool { return st.Type == dto.MediaStreamTypeSubtitle })
	if err := s.Store.SaveStreams(ctx, i.ID, streams); err != nil {
		return err
	}
	if err := s.Store.SaveAttachments(ctx, i.ID, attachments); err != nil {
		return err
	}
	if !o.scansMedia() {
		return nil
	}

	if every := s.Config.Server().DummyChapterDuration; every > 0 && len(chapters) <= 1 && main != nil {
		dummies, err := probe.DummyChapters(dto.V(i.RunTimeTicks), time.Duration(every)*time.Second)
		if err != nil { // das Original bricht hier ab und behält die alten Kapitel
			s.Log.Warn("Keine Kapitel erfunden", "datei", i.Path, "fehler", err)
		} else {
			chapters = dummies
		}
	}
	chapterText := s.Probe.Texts().ChapterNameValue
	if chapterText == "" {
		chapterText = "Chapter {0}"
	}
	probe.NameChapters(chapters, chapterText)
	if _, err := x.chapterImages(ctx, i, streams, chapters, opt, opt.ExtractChapterImagesDuringLibraryScan); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.Log.Warn("Kapitelbilder nicht erstellt", "datei", i.Path, "fehler", err)
	}
	return s.Store.SaveChapters(ctx, i.ID, probe.TrimChapters(chapters, dto.V(i.RunTimeTicks)))
}

// chapterImages gleicht die Kapitelbilder ab (ChapterManager.RefreshChapterImages).
func (x *analyzer) chapterImages(ctx context.Context, i *store.Item, streams []dto.MediaStream, chapters []store.Chapter, opt *dto.LibraryOptions, extract bool) (bool, error) {
	src := x.probeSource(i)
	src.MediaStreams = streams
	r := probe.ChapterImages{
		ItemID: i.ID, Modified: i.DateModified.Time, RuntimeTicks: dto.V(i.RunTimeTicks), Source: src, Extract: extract,
		Enabled: opt.EnableChapterImageExtraction && !i.Data.IsPlaceHolder && !isShortcut(i) && x.complete(i) && src.Protocol == dto.MediaProtocolFile,
	}
	if i.Data.DefaultVideoStreamIndex != nil {
		r.Stream = videoStream(src, i.Data.DefaultVideoStreamIndex)
	}
	return x.s.Probe.RefreshChapterImages(ctx, r, chapters)
}

// allowedSubtitles lässt eingebettete Untertitel weg, die die Bibliothek nicht will. Die Nummern der übrigen Spuren bleiben.
func allowedSubtitles(l []dto.MediaStream, allow dto.EmbeddedSubtitleOptions) []dto.MediaStream {
	return slices.DeleteFunc(l, func(st dto.MediaStream) bool {
		if st.Type != dto.MediaStreamTypeSubtitle || st.IsExternal {
			return false
		}
		switch allow {
		case dto.EmbeddedSubtitleOptionsAllowNone:
			return true
		case dto.EmbeddedSubtitleOptionsAllowText:
			return !probe.IsTextStream(&st)
		case dto.EmbeddedSubtitleOptionsAllowImage:
			return probe.IsTextStream(&st)
		}
		return false
	})
}

func trimmedDistinct(l []string) []string {
	var out []string
	for _, v := range l {
		if v = strings.TrimSpace(v); v != "" && !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, v) }) {
			out = append(out, v)
		}
	}
	return out
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

// embeddedInfo übernimmt Angaben aus dem Container (FFProbeVideoInfo.FetchEmbeddedInfo). Gesperrtes und schon Vorhandenes bleibt.
func embeddedInfo(i *store.Item, d *probe.Info, replace bool, opt *dto.LibraryOptions) {
	open := func(f dto.MetadataField) bool { return !i.IsLocked && !i.IsLockedField(f) }
	if open(dto.MetadataFieldOfficialRating) && (blank(i.OfficialRating) || replace) {
		i.OfficialRating = d.OfficialRating
	}
	if open(dto.MetadataFieldGenres) && (len(i.Genres) == 0 || replace) {
		i.Genres = trimmedDistinct(d.Genres)
	}
	if open(dto.MetadataFieldStudios) && (len(i.Studios) == 0 || replace) {
		i.Studios = trimmedDistinct(d.Studios)
	}
	if !i.IsLocked && i.Kind == dto.BaseItemKindMusicVideo {
		if i.Album == "" || replace {
			i.Album = d.Album
		}
		if len(i.Artists) == 0 || replace {
			i.Artists = d.Artists
		}
	}
	// Extras haben kein eigenes Datum, sie erben es von ihrem Film.
	dates := i.ExtraType == nil
	if dates && d.ProductionYear != nil && (i.ProductionYear == nil || replace) {
		i.ProductionYear = d.ProductionYear
	}
	if dates && d.PremiereDate != nil && (i.PremiereDate.IsZero() || replace) {
		i.PremiereDate = *d.PremiereDate
	}
	if d.IndexNumber != nil && (i.IndexNumber == nil || replace) {
		i.IndexNumber = d.IndexNumber
	}
	if d.ParentIndexNumber != nil && (i.ParentIndexNumber == nil || replace) {
		i.ParentIndexNumber = d.ParentIndexNumber
	}
	if open(dto.MetadataFieldName) {
		if !blank(d.Name) && opt.EnableEmbeddedTitles && (i.ExtraType == nil || opt.EnableEmbeddedExtrasTitles) {
			i.Name = d.Name
		}
		if !blank(d.SortName) {
			i.ForcedSortName = d.SortName
		}
	}
	if dates && !i.PremiereDate.IsZero() && i.ProductionYear == nil {
		i.ProductionYear = dto.P(i.PremiereDate.Local().Year())
	}
	if open(dto.MetadataFieldOverview) && (blank(i.Overview) || replace) {
		i.Overview = d.Overview
	}
}

func (x *analyzer) embeddedPeople(ctx context.Context, i *store.Item, d *probe.Info, replace bool) error {
	if i.IsLocked || i.IsLockedField(dto.MetadataFieldCast) || len(d.People) == 0 {
		return nil
	}
	if !replace {
		old, err := x.s.Store.People(ctx, i.ID)
		if err != nil || len(old[i.ID]) > 0 {
			return err
		}
	}
	var people []store.Person
	for _, p := range d.People {
		people = local.AddPerson(people, store.Person{Name: p.Name, Type: p.Type, Role: strings.TrimSpace(p.Role)})
	}
	return x.s.Store.SavePeople(ctx, i.ID, people)
}
