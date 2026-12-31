package present

import (
	"slices"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// LiveTV sagt, was zu einer Sendung oder Datei aufgenommen wird.
type LiveTV interface {
	// Planned liefert eine Auskunft über den jetzigen Stand der Planung: Kennung und Stand der Aufnahme einer Sendung und die Kennung der
	// Serienaufnahme, jeweils leer, wenn es keine gibt.
	Planned() func(program, series string) (timer, status, seriesTimer string)
	// Recording ist die Aufnahme, die gerade in diese Datei schreibt; nil, wenn dort keine läuft.
	Recording(path string) *Recording
}

// Recording ist eine laufende Aufnahme.
type Recording struct {
	TimerID, SeriesTimerID, Status, EpisodeTitle                              string
	Channel                                                                   dto.ID
	Start, End                                                                time.Time
	IsRepeat, IsMovie, IsSeries, IsSports, IsLive, IsNews, IsKids, IsPremiere bool
}

// only lässt ein Merkmal weg, das nicht zutrifft; das Original macht das bei Sendungen auch so.
func only(v bool) *bool {
	if !v {
		return nil
	}
	return &v
}

func tagged(i *store.Item, tag string) *bool { return only(slices.Contains(i.Tags, tag)) }

// loadPrograms sucht zu jedem Sender, was gerade läuft.
func (b *batch) loadPrograms() error {
	if b.o.NoCurrentProgram {
		return nil
	}
	var ids []dto.ID
	for _, i := range b.items {
		if i.Kind == dto.BaseItemKindLiveTvChannel {
			ids = append(ids, i.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	now := dto.Now()
	q := store.NewQuery(b.u)
	q.GroupByKey, q.IncludeTypes, q.ChannelIDs, q.MaxStartDate, q.MinEndDate = false, []store.Kind{dto.BaseItemKindLiveTvProgram}, ids, now, now
	q.OrderBy = []store.Order{{By: dto.ItemSortByStartDate}}
	l, _, err := b.p.Store.Find(b.ctx, q, store.LoadAll)
	if err != nil {
		return err
	}
	seen := map[dto.ID]bool{}
	l = slices.DeleteFunc(l, func(i *store.Item) bool {
		d := seen[i.ChannelID]
		seen[i.ChannelID] = true
		return d
	})
	o := *b.o
	o.Without = []dto.ItemFields{dto.ItemFieldsCanDelete, dto.ItemFieldsCanDownload, dto.ItemFieldsDisplayPreferencesId, dto.ItemFieldsEtag}
	d, err := b.p.Items(b.ctx, l, b.u, o)
	b.current = make(map[dto.ID]*dto.BaseItemDto, len(d))
	for n := range d {
		b.current[l[n].ChannelID] = &d[n]
	}
	return err
}

// channel ist AddChannelInfo.
func (b *batch) channel(d *dto.BaseItemDto, i *store.Item) {
	d.Type = dto.BaseItemKindTvChannel
	d.Number, d.ChannelNumber = i.Data.Number, i.Data.Number
	d.ChannelType = dto.P(i.Data.ChannelType)
	if i.Data.ChannelType == "" {
		d.ChannelType = dto.P(dto.ChannelTypeTV)
	}
	d.CurrentProgram = b.current[i.ID]
}

// program ist AddInfoToProgramDto.
func (b *batch) program(d *dto.BaseItemDto, i *store.Item) error {
	d.Type = dto.BaseItemKindProgram
	d.StartDate, d.EpisodeTitle = i.StartDate.Ptr(), i.EpisodeTitle
	d.IsRepeat, d.IsMovie, d.IsSeries = only(i.IsRepeat), only(i.IsMovie), only(i.IsSeries)
	d.IsSports, d.IsLive, d.IsNews, d.IsKids, d.IsPremiere = tagged(i, "Sports"), tagged(i, "Live"), tagged(i, "News"), tagged(i, "Kids"), tagged(i, "Premiere")
	if picture := b.o.has(dto.ItemFieldsChannelImage); picture || b.o.has(dto.ItemFieldsChannelInfo) {
		c, err := b.get(i.ChannelID)
		if err != nil {
			return err
		}
		if c != nil {
			d.ChannelName, d.MediaType, d.ChannelNumber = c.Name, c.MediaType, c.Data.Number
			if picture {
				d.ChannelPrimaryImageTag = hashes{}.tag(c, c.Image(dto.ImageTypePrimary, 0))
			}
		}
	}
	if b.p.LiveTV != nil {
		if b.planned == nil {
			b.planned = b.p.LiveTV.Planned()
		}
		d.TimerId, d.Status, d.SeriesTimerId = b.planned(i.ExternalID, i.ExternalSeriesID)
	}
	return nil
}

// recording ergänzt eine Datei, in die gerade aufgenommen wird (AddInfoToRecordingDto).
func (b *batch) recording(d *dto.BaseItemDto, i *store.Item) error {
	if b.p.LiveTV == nil || i.Path == "" || !i.IsVideo() && !i.IsAudio() {
		return nil
	}
	r := b.p.LiveTV.Recording(i.Path)
	if r == nil {
		return nil
	}
	d.Type, d.RunTimeTicks = dto.BaseItemKindRecording, nil
	if b.o.has(dto.ItemFieldsCanDownload) {
		d.CanDownload = dto.P(false)
	}
	if b.o.has(dto.ItemFieldsCanDelete) {
		d.CanDelete = dto.P(false)
	}
	if d.SeriesName != "" {
		d.Name = d.SeriesName
	}
	d.TimerId, d.SeriesTimerId, d.Status, d.EpisodeTitle = r.TimerID, r.SeriesTimerID, r.Status, r.EpisodeTitle
	d.StartDate, d.EndDate = dto.P(dto.At(r.Start)), dto.P(dto.At(r.End))
	d.IsRepeat, d.IsMovie, d.IsSeries, d.IsSports, d.IsLive, d.IsNews, d.IsKids, d.IsPremiere = &r.IsRepeat, &r.IsMovie, &r.IsSeries, &r.IsSports, &r.IsLive, &r.IsNews, &r.IsKids, &r.IsPremiere
	// Das Original rechnet hier ganzzahlig und kommt immer auf 0; hier ist es der wirkliche Anteil.
	if all := r.End.Sub(r.Start); all > 0 {
		d.CompletionPercentage = dto.P(min(max(100*float64(time.Since(r.Start))/float64(all), 0), 100))
	}
	c, err := b.get(r.Channel)
	if err == nil && c != nil {
		d.ChannelName, d.ChannelPrimaryImageTag = c.Name, hashes{}.tag(c, c.Image(dto.ImageTypePrimary, 0))
	}
	return err
}
