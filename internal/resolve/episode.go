package resolve

import (
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/naming"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// FillEpisodeNumbers ergänzt fehlende Angaben zu Staffel, Folge und Sendedatum aus dem Pfad; force überschreibt auch
// vorhandene Nummern (LibraryManager.FillMissingEpisodeNumbersFromPath). parent, season und series dürfen fehlen. Resolve
// ruft das schon auf; nötig ist es noch einmal, wenn erst die Metadaten series.Data.DisplayOrder „absolute“ ergeben.
func FillEpisodeNumbers(ep, parent, season, series *store.Item, force bool) {
	filter := naming.EpisodeFilter{}
	if series != nil && strings.EqualFold(series.Data.DisplayOrder, "absolute") {
		filter.Absolute = dto.P(true)
	}
	o := naming.Default()
	e := o.ResolveEpisode(ep.Path, isDisc(ep), filter)
	if e == nil && parent != nil && parent.Kind == dto.BaseItemKindFolder {
		e = o.ResolveEpisode(parent.Path, true, filter)
	}
	if e == nil {
		return
	}
	if e.IsByDate {
		ep.IndexNumber, ep.Data.IndexNumberEnd = nil, nil
		if ep.PremiereDate.IsZero() && e.Year != nil && e.Month != nil && e.Day != nil {
			ep.PremiereDate = dto.At(time.Date(*e.Year, time.Month(*e.Month), *e.Day, 0, 0, 0, 0, time.Local))
		}
		if ep.ProductionYear == nil {
			ep.ProductionYear = e.Year
		}
	} else {
		fill := func(to **int, v *int) {
			if *to == nil || force {
				*to = v
			}
		}
		fill(&ep.IndexNumber, e.Episode)
		fill(&ep.Data.IndexNumberEnd, e.EpisodeEnd)
		fill(&ep.ParentIndexNumber, e.Season)
	}
	if ep.ParentIndexNumber == nil && season != nil {
		ep.ParentIndexNumber = season.IndexNumber
	}
}

// VirtualSeason ist die Staffel für Folgen, die ohne Staffelordner in der Serie liegen (SeriesMetadataService.
// CreateSeasonsAsync). number nil oder negativ steht für „unbekannt“. Welche fehlen, entscheidet der Scanner erst nach
// den Metadaten der Folgen, weil auch sie die Staffel nennen können.
func (r *Resolver) VirtualSeason(series *store.Item, number *int, opts *dto.LibraryOptions) *store.Item {
	if opts == nil {
		opts = &dto.LibraryOptions{}
		opts.SetDefaults()
	}
	if number != nil && *number < 0 {
		number = nil
	}
	it := newItem(dto.BaseItemKindSeason, "")
	it.Name, it.IndexNumber = r.seasonName(number, opts), number
	key := series.ID.Dashed() + "-1" + it.Name
	if number != nil {
		key = series.ID.Dashed() + strconv.Itoa(*number) + it.Name
	}
	it.ID = r.newID(key, it.Kind)
	it.ParentID, it.TopParentID = series.ID, series.TopParentID
	it.SeriesID, it.SeriesName = series.ID, series.Name
	it.IsLocked = series.IsLocked
	it.DateCreated = dto.Now()
	return it
}

func (r *Resolver) seasonName(number *int, opts *dto.LibraryOptions) string {
	switch {
	case number == nil:
		return r.text("NameSeasonUnknown")
	case *number == 0:
		return opts.SeasonZeroDisplayName
	}
	return format(r.text("NameSeasonNumber"), strconv.Itoa(*number))
}

// format setzt {0}, {1} … ein.
func format(s string, values ...string) string {
	for i, v := range values {
		s = strings.ReplaceAll(s, "{"+strconv.Itoa(i)+"}", v)
	}
	return s
}

var english = map[string]string{
	"NameExtraBehindTheScenes": "Behind The Scenes", "NameExtraClip": "Clip", "NameExtraDeletedScene": "Deleted Scene",
	"NameExtraFeaturette": "Featurette", "NameExtraInterview": "Interview", "NameExtraNumbered": "{0} {1}",
	"NameExtraSample": "Sample", "NameExtraScene": "Scene", "NameExtraShort": "Short", "NameExtraThemeSong": "Theme Song",
	"NameExtraThemeVideo": "Theme Video", "NameExtraTrailer": "Trailer", "NameExtraUnknown": "Extra",
	"NameSeasonNumber": "Season {0}", "NameSeasonUnknown": "Season Unknown",
}

func (r *Resolver) text(key string) string {
	if r.Text != nil {
		if s := r.Text(key); s != "" {
			return s
		}
	}
	return english[key]
}
