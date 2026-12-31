package livetv

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/local"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// saveMetadata legt Beschreibung und Bilder aus dem Programm neben die Aufnahme (RecordingsMetadataManager).
func (s *Service) saveMetadata(ctx context.Context, t *Timer, path, series string) {
	c := s.Config.LiveTv()
	if !c.SaveRecordingNFO && !c.SaveRecordingImages {
		return
	}
	p, err := s.program(ctx, t.ProgramID)
	if err != nil {
		s.log.Error("Angaben zur Aufnahme nicht lesbar", "fehler", err)
		return
	}
	if p == nil {
		p = &store.Item{Name: t.Name, Overview: t.Overview, Genres: t.Genres, CommunityRating: t.CommunityRating, OfficialRating: t.OfficialRating, ProductionYear: t.ProductionYear,
			IndexNumber: t.EpisodeNumber, ParentIndexNumber: t.SeasonNumber, IsSeries: t.IsProgramSeries, ProviderIDs: t.ProviderIDs}
		if t.OriginalAirDate != nil {
			p.PremiereDate = *t.OriginalAirDate
		}
	}
	if c.SaveRecordingNFO {
		var errs []error
		if t.IsProgramSeries {
			errs = append(errs, writeNew(filepath.Join(series, "tvshow.nfo"), seriesNfo(t)))
		}
		layout := local.DateLayout(s.Config.Nfo().ReleaseDateFormat)
		errs = append(errs, writeNew(strings.TrimSuffix(path, filepath.Ext(path))+".nfo", videoNfo(t, p, time.Now(), layout)))
		if err := errors.Join(errs...); err != nil {
			s.log.Error("NFO zur Aufnahme nicht geschrieben", "fehler", err)
		}
	}
	if c.SaveRecordingImages && !p.ID.IsEmpty() {
		s.saveImages(ctx, p, path)
	}
}

// writeNew schreibt eine Datei, die es noch nicht gibt; eine vorhandene bleibt.
func writeNew(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}

type nfo []local.Field

func (n *nfo) add(name, value string) { *n = append(*n, local.Field{Name: name, Value: value}) }

func (n *nfo) opt(name, value string) {
	if !blank(value) {
		n.add(name, value)
	}
}

func seriesNfo(t *Timer) []byte {
	var n nfo
	for _, x := range [][2]string{{"id", "Tvdb"}, {"imdb_id", "Imdb"}, {"tmdbid", "Tmdb"}, {"zap2itid", "Zap2It"}} {
		n.opt(x[0], t.SeriesProviderIDs[x[1]])
	}
	n.opt("title", t.Name)
	n.opt("mpaa", t.OfficialRating)
	for _, g := range t.Genres {
		n.opt("genre", g)
	}
	return local.SimpleNfo("tvshow", n)
}

func videoNfo(t *Timer, p *store.Item, now time.Time, layout string) []byte {
	var n nfo
	number := func(name string, v *int) {
		if v != nil {
			n.add(name, strconv.Itoa(*v))
		}
	}
	decimal := func(name string, v *float64) {
		if v != nil {
			n.add(name, strconv.FormatFloat(*v, 'f', -1, 32))
		}
	}
	root := "movie"
	if t.IsProgramSeries {
		root = "episodedetails"
		n.opt("title", t.EpisodeTitle)
		if d := p.PremiereDate.Time; !d.IsZero() || !t.IsRepeat {
			if d.IsZero() {
				d = now
			}
			n.add("aired", d.Local().Format(layout))
		}
		number("episode", p.IndexNumber)
		number("season", p.ParentIndexNumber)
	} else {
		n.opt("title", p.Name)
		n.opt("originaltitle", p.OriginalTitle)
		if !p.PremiereDate.IsZero() {
			d := p.PremiereDate.Local().Format(layout)
			n.add("premiered", d)
			n.add("releasedate", d)
		}
	}
	n.add("dateadded", now.UTC().Format(time.DateTime))
	number("year", p.ProductionYear)
	n.opt("mpaa", p.OfficialRating)
	n.add("plot", local.PlainText(p.Overview))
	decimal("rating", p.CommunityRating)
	genres := slices.Clone(p.Genres)
	for _, x := range []struct {
		tag    string
		genres []string
	}{{"Sports", []string{"Sports"}}, {"Kids", []string{"Kids", "Children"}}, {"News", []string{"News"}}} {
		for _, g := range x.genres {
			if t.tagged(x.tag) && !slices.ContainsFunc(genres, func(h string) bool { return strings.EqualFold(g, h) }) {
				genres = append(genres, g)
			}
		}
	}
	for _, g := range genres {
		n.opt("genre", g)
	}
	n.opt("collectionnumber", p.ProviderIDs["TmdbCollection"])
	if !t.IsProgramSeries {
		n.opt("id", p.ProviderIDs["Imdb"])
	}
	n.opt("imdbid", p.ProviderIDs["Imdb"])
	n.opt("tvdbid", p.ProviderIDs["Tvdb"])
	n.opt("tmdbid", p.ProviderIDs["Tmdb"])
	// Ohne Kennung fänden die Anbieter zu Nachrichten oder Sport nur Falsches.
	if !t.IsProgramSeries && (!t.IsMovie || t.tagged("Sports") || t.tagged("News")) && p.ProviderIDs["Imdb"] == "" && p.ProviderIDs["Tvdb"] == "" && p.ProviderIDs["Tmdb"] == "" {
		n.add("lockdata", "true")
	}
	decimal("criticrating", p.CriticRating)
	n.opt("tagline", p.Tagline)
	for _, x := range p.Studios {
		n.opt("studio", x)
	}
	return local.SimpleNfo(root, n)
}

func (s *Service) saveImages(ctx context.Context, p *store.Item, path string) {
	dir, base := filepath.Dir(path), strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	first := func(l ...dto.ImageType) dto.ImageType {
		for _, t := range l {
			if p.Image(t, 0) != nil {
				return t
			}
		}
		return ""
	}
	save := func(t dto.ImageType, name string) {
		if t == "" || p.Image(t, 0) == nil {
			return
		}
		b, err := s.Library.LocalImage(ctx, p, t, 0)
		if err == nil {
			err = copyFile(b.Path, filepath.Join(dir, name+cmp.Or(filepath.Ext(b.Path), ".jpg")))
		}
		if err != nil && ctx.Err() == nil {
			s.log.Warn("Bild zur Aufnahme nicht gespeichert", "art", t, "fehler", err)
		}
	}
	if p.IsSeries {
		save(first(dto.ImageTypeThumb, dto.ImageTypePrimary), base+"-thumb")
		return
	}
	if t := first(dto.ImageTypePrimary, dto.ImageTypeThumb); t == dto.ImageTypePrimary {
		save(t, "poster")
	}
	save(dto.ImageTypeBackdrop, "fanart")
	save(dto.ImageTypeThumb, "landscape")
	save(dto.ImageTypeLogo, "logo")
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
