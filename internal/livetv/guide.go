package livetv

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const (
	serviceTag = "ExternalServiceId"
	etagTag    = "ProgramEtag"
	idVersion  = "4" // InternalVersionNumber: geht in die Kennungen ein
)

func internalKey(external string) string { return strings.ToLower(ServiceName + external + idVersion) }

// ChannelID ist die Kennung eines Senders in der Datenbank (GetInternalChannelId).
func (s *Service) ChannelID(external string) dto.ID {
	return library.ItemID(s.Config, dto.BaseItemKindLiveTvChannel, internalKey(external))
}

// ProgramID ist die Kennung einer Sendung in der Datenbank (GetInternalProgramId).
func (s *Service) ProgramID(external string) dto.ID {
	return library.ItemID(s.Config, dto.BaseItemKindLiveTvProgram, internalKey(external))
}

// TimerID ist die Kennung einer Aufnahme oder Serienaufnahme nach außen (GetInternalTimerId).
func TimerID(external string) string { return dto.MD5ID(internalKey(external)).String() }

func (s *Service) guideDays() int {
	if d := s.Config.LiveTv().GuideDays; d != nil {
		return min(max(*d, 1), 14)
	}
	return 7
}

// GuideInfo ist der Zeitraum, für den es ein Programm gibt.
func (s *Service) GuideInfo() dto.GuideInfo {
	n := time.Now()
	return dto.GuideInfo{StartDate: dto.At(n), EndDate: dto.At(n.AddDate(0, 0, s.guideDays()))}
}

// RefreshGuide liest Sender und Programm neu ein. Was wegfällt, wird nur gelöscht, wenn alle Quellen lesbar waren.
func (s *Service) RefreshGuide(ctx context.Context, progress func(float64)) error {
	if progress == nil {
		progress = func(float64) {}
	}
	if s.Library != nil {
		s.recordingFolders(ctx)
	}
	s.followDevices(ctx)
	view, err := s.View(ctx)
	if err != nil {
		return err
	}
	progress(5)
	infos, broken := s.Channels(ctx, false)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	complete := broken == nil
	channels := make([]*store.Item, 0, len(infos))
	keepChannels, keepPrograms := make(map[dto.ID]bool, len(infos)), map[dto.ID]bool{}
	for i := range infos {
		c, err := s.saveChannel(ctx, &infos[i], view)
		if err != nil {
			return err
		}
		channels = append(channels, c)
		keepChannels[c.ID] = true
	}
	progress(15)

	days := s.guideDays()
	start := time.Now().Add(-time.Hour)
	programs, failed, err := s.Programs(ctx, infos, start, start.AddDate(0, 0, days))
	if err != nil {
		return err
	}
	progress(40)
	complete = complete && len(failed) == 0
	added, changed := 0, 0
	for n, c := range channels {
		a, u, err := s.savePrograms(ctx, c, programs[c.ExternalID], keepPrograms)
		if err != nil {
			return err
		}
		delete(programs, c.ExternalID)
		added, changed = added+a, changed+u
		progress(40 + 55*float64(n+1)/float64(len(channels)))
	}
	removed := 0
	if complete {
		for _, x := range []struct {
			kind store.Kind
			keep map[dto.ID]bool
		}{{dto.BaseItemKindLiveTvChannel, keepChannels}, {dto.BaseItemKindLiveTvProgram, keepPrograms}} {
			n, err := s.removeOthers(ctx, x.kind, x.keep)
			if err != nil {
				return err
			}
			removed += n
		}
	}
	if err := s.refreshTimers(ctx); err != nil {
		return err
	}
	s.log.Info("Programm aktualisiert", "sender", len(channels), "tage", days, "neu", added, "geändert", changed, "entfernt", removed, "vollständig", complete)
	progress(100)
	return nil
}

func setImage(i *store.Item, t dto.ImageType, address string) {
	i.Images = slices.DeleteFunc(i.Images, func(b store.Image) bool { return b.Type == t })
	if !blank(address) {
		i.Images = append(i.Images, store.Image{Type: t, Path: address, DateModified: dto.Now()}) // die Kennung des Bildes hängt am Datum
	}
}

// saveChannel legt einen Sender an oder gleicht ihn ab (GetChannel).
func (s *Service) saveChannel(ctx context.Context, c *Channel, view *store.Item) (*store.Item, error) {
	id := s.ChannelID(c.ID)
	i, err := s.Store.Item(ctx, id)
	if err != nil {
		return nil, err
	}
	isNew := i == nil
	if isNew {
		i = &store.Item{ID: id, Kind: dto.BaseItemKindLiveTvChannel, DateCreated: dto.Now(), ProviderIDs: map[string]string{}}
	}
	if i.ProviderIDs == nil {
		i.ProviderIDs = map[string]string{}
	}
	b := i.Image(dto.ImageTypePrimary, 0)
	logo := !blank(c.ImageURL) && (b == nil || b.Path != c.ImageURL)
	if !isNew && !logo && i.ParentID == view.ID && i.ExternalServiceID == ServiceName && i.ProviderIDs[serviceTag] == ServiceName && i.ExternalID == c.ID && i.Data.Number == c.Number &&
		i.Name == c.Name && i.Data.ChannelType == channelType(c) {
		return i, nil
	}
	i.Name, i.ParentID, i.ExternalServiceID, i.ExternalID, i.ProviderIDs[serviceTag] = c.Name, view.ID, ServiceName, c.ID, ServiceName
	i.Data.Number, i.Data.ChannelType, i.MediaType = c.Number, channelType(c), dto.MediaTypeVideo
	if i.Data.ChannelType == dto.ChannelTypeRadio {
		i.MediaType = dto.MediaTypeAudio
	}
	if logo {
		setImage(i, dto.ImageTypePrimary, c.ImageURL)
	}
	i.SortName, i.DateLastSaved = "", dto.Now()
	if err := s.Store.Save(ctx, i); err != nil {
		return nil, err
	}
	if isNew { // Favoriten kehren zurück
		err = s.Store.Reattach(ctx, i)
	}
	return i, err
}

func channelType(c *Channel) dto.ChannelType {
	if c.ChannelType == 1 {
		return dto.ChannelTypeRadio
	}
	return dto.ChannelTypeTV
}

func (s *Service) savePrograms(ctx context.Context, c *store.Item, l []*Program, keep map[dto.ID]bool) (added, changed int, err error) {
	have, _, err := s.Store.Find(ctx, &store.Query{IncludeTypes: []store.Kind{dto.BaseItemKindLiveTvProgram}, ChannelIDs: []dto.ID{c.ID}}, store.LoadAll)
	if err != nil {
		return 0, 0, err
	}
	known := make(map[dto.ID]*store.Item, len(have))
	for _, i := range have {
		known[i.ID] = i
	}
	var save []*store.Item
	var movie, news, sports, series, kids bool
	for _, p := range l {
		id := s.ProgramID(p.ID)
		movie, news, sports, series, kids = movie || p.IsMovie, news || p.IsNews, sports || p.IsSports, series || p.IsSeries, kids || p.IsKids
		if keep[id] {
			continue // doppelt in der Quelle
		}
		keep[id] = true
		i := known[id]
		if i != nil && sameEtag(p.Etag, i.ProviderIDs[etagTag]) {
			continue
		}
		if i == nil {
			added++
			i = &store.Item{ID: id, Kind: dto.BaseItemKindLiveTvProgram, IsVirtualItem: true, DateCreated: dto.Now(), DateModified: dto.Now(), MediaType: dto.MediaTypeUnknown}
		} else {
			changed++
		}
		s.fillProgram(i, p, c.ID)
		save = append(save, i)
	}
	if err := s.Store.Save(ctx, save...); err != nil {
		return 0, 0, err
	}
	// Wird das Programm eines Senders nicht gelesen, bleibt auch seine Einordnung.
	if len(l) == 0 || c.IsMovie == movie && c.IsSeries == series && (!kids || slices.Contains(c.Tags, "Kids")) {
		return added, changed, nil
	}
	c.IsMovie, c.IsSeries = movie, series
	if kids && !slices.Contains(c.Tags, "Kids") {
		c.Tags = append(c.Tags, "Kids")
	}
	c.DateLastSaved = dto.Now()
	return added, changed, s.Store.Save(ctx, c)
}

// fillProgram überträgt eine Sendung in ihren Eintrag (GetProgram).
func (s *Service) fillProgram(i *store.Item, p *Program, channel dto.ID) {
	i.Name, i.Overview, i.EpisodeTitle = dto.V(p.Name), dto.V(p.Overview), dto.V(p.EpisodeTitle)
	i.ShowID, i.ParentID, i.ChannelID, i.ExternalID = p.ShowID, channel, channel, p.ID
	if !blank(p.SeriesID) {
		i.ExternalSeriesID = p.SeriesID
	}
	series := p.IsSeries || i.EpisodeTitle != ""
	i.Tags = []string{}
	for _, t := range []struct {
		name string
		on   bool
	}{{"Live", p.IsLive}, {"Premiere", p.IsPremiere}, {"News", p.IsNews}, {"Sports", p.IsSports}, {"Kids", p.IsKids}, {"Repeat", p.IsRepeat}, {"Movie", p.IsMovie}, {"Series", series}} {
		if t.on {
			i.Tags = append(i.Tags, t.name)
		}
	}
	i.Genres, i.IsMovie, i.IsRepeat, i.IsSeries = p.Genres, p.IsMovie, p.IsRepeat, series
	i.OfficialRating, i.StartDate, i.EndDate, i.RunTimeTicks = p.OfficialRating, dto.At(p.Start), dto.At(p.End), dto.P(dto.Ticks(p.End.Sub(p.Start)))
	i.ProductionYear, i.IndexNumber, i.ParentIndexNumber = p.ProductionYear, p.Episode, p.Season
	i.ProviderIDs = map[string]string{etagTag: p.Etag}
	for k, v := range p.ProviderIDs {
		i.ProviderIDs[k] = v
	}
	for k, v := range p.SeriesProviderIDs {
		i.ProviderIDs["Series"+k] = v
	}
	setImage(i, dto.ImageTypePrimary, p.ImageURL)
	setImage(i, dto.ImageTypeThumb, p.ThumbURL)
	setImage(i, dto.ImageTypeBackdrop, p.BackdropURL)
	if s.Library != nil {
		s.Library.Score(i)
	}
	i.SortName, i.DateLastSaved = "", dto.Now()
}

// removeOthers löscht alle Einträge einer Art, die nicht mehr vorkommen.
func (s *Service) removeOthers(ctx context.Context, kind store.Kind, keep map[dto.ID]bool) (int, error) {
	l, _, err := s.Store.QueryIDs(ctx, &store.Query{IncludeTypes: []store.Kind{kind}})
	if err != nil {
		return 0, err
	}
	l = slices.DeleteFunc(l, func(id dto.ID) bool { return keep[id] })
	for part := range slices.Chunk(l, 200) {
		gone, err := s.Store.Delete(ctx, part...)
		if err != nil {
			return 0, err
		}
		for _, id := range gone {
			_ = os.RemoveAll(filepath.Join(s.Config.Metadata(), "livetv", id.String()))
		}
	}
	return len(l), nil
}
