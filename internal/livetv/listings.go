package livetv

import (
	"bufio"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const (
	xmltvAge     = time.Hour // so lange gilt eine geladene Datei, und so lange ruht eine Quelle nach einem Fehler
	xmltvTimeout = 15 * time.Minute
	maxListings  = 2 << 30 // Bytes, entpackt
)

const xmltvType = "xmltv"

// supported meldet, ob es für die Art einer Programmquelle einen Leser gibt. Schedules Direct (ein Bezahldienst) gehört nicht dazu.
func supported(typ string) bool { return strings.EqualFold(typ, xmltvType) }

func (s *Service) listingsFile(id string) string {
	v, err := dto.ParseID(id)
	if err != nil {
		v = dto.MD5ID(id)
	}
	return filepath.Join(s.Config.Cache(), "xmltv", v.String()+".xml")
}

func (s *Service) listingsLanguage(p *dto.ListingsProviderInfo) string {
	if !blank(p.PreferredLanguage) {
		return p.PreferredLanguage
	}
	return s.Config.Server().PreferredMetadataLanguage
}

// xmltv liefert die Datei einer Programmquelle, höchstens eine Stunde alt. Misslingt das Laden, gilt die vorige weiter (GetXml).
func (s *Service) xmltv(ctx context.Context, p *dto.ListingsProviderInfo) (string, error) {
	file := s.listingsFile(p.Id)
	defer s.listingLocks.lock(file)()
	st, err := os.Stat(file)
	have := err == nil
	if have && time.Since(st.ModTime()) <= xmltvAge {
		return file, nil
	}
	web := isWeb(p.Path)
	if t, ok := s.failures.Load(p.Path); web && ok && time.Since(t.(time.Time)) < xmltvAge {
		if have {
			return file, nil
		}
		return "", fmt.Errorf("%s: nach einem Fehler wird das Programm erst nach einer Stunde wieder geladen", Host(p.Path))
	}
	if err := s.fetchListings(ctx, p, file); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		s.failures.Store(p.Path, time.Now())
		s.log.Error("Programm nicht geladen", "quelle", Host(p.Path), "fehler", err)
		if have {
			s.log.Warn("Es gilt das zuletzt geladene Programm", "quelle", Host(p.Path), "stand", st.ModTime())
			return file, nil
		}
		return "", err
	}
	s.failures.Delete(p.Path)
	return file, nil
}

func (s *Service) fetchListings(ctx context.Context, p *dto.ListingsProviderInfo, file string) error {
	ctx, cancel := context.WithTimeout(ctx, xmltvTimeout)
	defer cancel()
	var src io.ReadCloser
	if isWeb(p.Path) {
		res, err := s.request(ctx, http.MethodGet, p.Path, p.UserAgent)
		if err != nil {
			return err
		}
		src = res.Body
	} else {
		f, err := openLocal(p.Path)
		if err != nil {
			return err
		}
		src = f
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	n, err := unpack(tmp, src)
	switch {
	case err != nil:
		return err
	case n == 0:
		return errors.New("die Programmdatei ist leer")
	case n > maxListings:
		return errors.New("die Programmdatei ist zu groß")
	}
	if err := cmp.Or(tmp.Chmod(0o644), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// unpack kopiert und entpackt dabei gzip, erkannt am Inhalt statt wie im Original an der Dateiendung.
func unpack(w io.Writer, r io.Reader) (int64, error) {
	b := bufio.NewReaderSize(r, 64<<10)
	r = b
	if h, _ := b.Peek(2); len(h) == 2 && h[0] == 0x1f && h[1] == 0x8b {
		z, err := gzip.NewReader(b)
		if err != nil {
			return 0, err
		}
		r = z
	}
	return io.Copy(w, io.LimitReader(r, maxListings+1))
}

func (s *Service) withListings(ctx context.Context, p *dto.ListingsProviderInfo, f func(r io.Reader, language string) error) error {
	file, err := s.xmltv(ctx, p)
	if err != nil {
		return err
	}
	r, err := os.Open(file)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := f(bufio.NewReaderSize(ctxReader{ctx, r}, 256<<10), s.listingsLanguage(p)); err != nil {
		return cmp.Or(ctx.Err(), fmt.Errorf("%s: %w", Host(p.Path), err))
	}
	return nil
}

// ctxReader bricht das Lesen langer Dateien ab, sobald niemand mehr wartet.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

// guideChannels sind die Sender einer Programmquelle, auffindbar nach Kennung, Nummer und Name (EpgChannelData).
type guideChannels struct {
	stand                  time.Time // der Datei, aus der sie stammen
	language               string
	all                    []Channel
	byID, byNumber, byName map[string]*Channel
}

func newGuideChannels(l []Channel) *guideChannels {
	g := &guideChannels{all: l, byID: map[string]*Channel{}, byNumber: map[string]*Channel{}, byName: map[string]*Channel{}}
	for i := range l {
		c := &l[i]
		g.byID[strings.ToLower(c.ID)] = c
		if c.Number != "" {
			g.byNumber[strings.ToLower(c.Number)] = c
		}
		if n := normalName(c.Name); n != "" {
			g.byName[n] = c
		}
	}
	return g
}

func normalName(s string) string {
	return strings.TrimSpace(strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(s)))
}

func mapped(id string, l []dto.NameValuePair) string {
	for _, m := range l {
		if strings.EqualFold(m.Name, id) && !blank(m.Value) {
			return m.Value
		}
	}
	return id
}

// find ist GetEpgChannelFromTunerChannel: nach Zuordnung und Kennung, dann Nummer, dann Name.
func (g *guideChannels) find(l []dto.NameValuePair, c *Channel) *Channel {
	for _, id := range []string{c.ID, strings.ReplaceAll(c.TunerChannelID, ".json.schedulesdirect.org", "")} {
		if !blank(id) {
			if x := g.byID[strings.ToLower(mapped(id, l))]; x != nil {
				return x
			}
		}
	}
	if !blank(c.Number) {
		if x := g.byNumber[strings.ToLower(mapped(c.Number, l))]; x != nil {
			return x
		}
	}
	if !blank(c.Name) {
		return g.byName[normalName(c.Name)]
	}
	return nil
}

// guideChannels liefert die Sender einer Quelle. Ohne cached gilt der Stand der Programmdatei; ist sie unverändert, wird auch dann nicht neu gelesen.
func (s *Service) guideChannels(ctx context.Context, p *dto.ListingsProviderInfo, cached bool) (*guideChannels, error) {
	known := func() *guideChannels {
		v, _ := s.guides.Load(p.Id)
		g, _ := v.(*guideChannels)
		return g
	}
	if g := known(); g != nil && cached {
		return g, nil
	}
	file, err := s.xmltv(ctx, p)
	if err != nil {
		return nil, err
	}
	defer s.listingLocks.lock("sender|" + file)()
	st, err := os.Stat(file)
	if err != nil {
		return nil, err
	}
	language := s.listingsLanguage(p)
	if g := known(); g != nil && g.stand.Equal(st.ModTime()) && g.language == language {
		return g, nil
	}
	var l []Channel
	if err := s.withListings(ctx, p, func(r io.Reader, language string) (err error) {
		l, err = readChannels(r, language)
		return err
	}); err != nil {
		return nil, err
	}
	g := newGuideChannels(l)
	g.stand, g.language = st.ModTime(), language
	if p.Id != "" {
		s.guides.Store(p.Id, g)
	}
	return g, nil
}

func enabledFor(p *dto.ListingsProviderInfo, tuner string) bool {
	return p.EnableAllTuners || slices.ContainsFunc(p.EnabledTuners, func(t string) bool { return strings.EqualFold(t, tuner) })
}

// addLogos übernimmt die Logos der Programmquellen; sie gehen denen der Tuner vor (AddProviderMetadata).
func (s *Service) addLogos(ctx context.Context, channels []Channel, cached bool) {
	c := s.Config.LiveTv()
	for n := range c.ListingProviders {
		p := &c.ListingProviders[n]
		if !supported(p.Type) || !slices.ContainsFunc(channels, func(c Channel) bool { return enabledFor(p, c.TunerHostID) }) {
			continue
		}
		g, err := s.guideChannels(ctx, p, cached)
		if err != nil {
			s.log.Error("Sender der Programmquelle nicht gelesen", "fehler", err)
			continue
		}
		for i := range channels {
			if x := &channels[i]; enabledFor(p, x.TunerHostID) {
				if e := g.find(p.ChannelMappings, x); e != nil && !blank(e.ImageURL) {
					x.ImageURL = e.ImageURL
				}
			}
		}
	}
}

// Programs liest das Programm der Sender auf einmal, nach Kennung des Senders. Das Original liest für jeden Sender die ganze Datei. Je Sender
// gilt die erste Quelle, die etwas weiß. failed nennt Sender, deren Quelle nicht lesbar war und für die auch keine andere etwas hat.
func (s *Service) Programs(ctx context.Context, channels []Channel, from, to time.Time) (l map[string][]*Program, failed map[string]error, err error) {
	c := s.Config.LiveTv()
	l, failed = map[string][]*Program{}, map[string]error{}
	for n := range c.ListingProviders {
		p := &c.ListingProviders[n]
		if !supported(p.Type) {
			continue
		}
		var open []*Channel
		for i := range channels {
			if x := &channels[i]; len(l[x.ID]) == 0 && enabledFor(p, x.TunerHostID) {
				open = append(open, x)
			}
		}
		if len(open) == 0 {
			continue
		}
		e := s.programs(ctx, p, open, from, to, l)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if e != nil {
			s.log.Error("Programm nicht gelesen", "fehler", e)
		}
		for _, x := range open {
			if e != nil {
				delete(l, x.ID) // Halbes gälte sonst als vollständig
				failed[x.ID] = e
			}
		}
	}
	for id := range l {
		delete(failed, id)
	}
	return l, failed, nil
}

func (s *Service) programs(ctx context.Context, p *dto.ListingsProviderInfo, open []*Channel, from, to time.Time, l map[string][]*Program) error {
	g, err := s.guideChannels(ctx, p, true)
	if err != nil {
		return err
	}
	want, users := map[string]bool{}, map[string][]*Channel{}
	for _, x := range open {
		if e := g.find(p.ChannelMappings, x); e != nil {
			k := strings.ToLower(e.ID)
			want[k], users[k] = true, append(users[k], x)
		}
	}
	if len(want) == 0 {
		return nil
	}
	return s.withListings(ctx, p, func(r io.Reader, language string) error {
		return readPrograms(r, p, language, want, from, to, func(channel string, x *Program) {
			for _, c := range users[channel] {
				y := *x
				y.ChannelID = c.ID
				y.ID += "_" + c.ID
				l[c.ID] = append(l[c.ID], &y)
			}
		})
	})
}

// SaveListings prüft und speichert eine Programmquelle und liest danach das Programm neu ein.
func (s *Service) SaveListings(p dto.ListingsProviderInfo) (*dto.ListingsProviderInfo, error) {
	if !supported(p.Type) {
		return nil, ErrUnsupported
	}
	if blank(p.Path) {
		return nil, fmt.Errorf("%w: Adresse der Programmquelle fehlt", ErrInvalid)
	}
	s.failures.Delete(p.Path) // Speichern heißt: noch einmal versuchen
	if !isWeb(p.Path) {
		f, err := openLocal(p.Path)
		if err != nil {
			return nil, err
		}
		f.Close()
	}
	if err := s.edit(func(c *dto.LiveTvOptions) error {
		n := slices.IndexFunc(c.ListingProviders, func(x dto.ListingsProviderInfo) bool { return strings.EqualFold(x.Id, p.Id) })
		if n < 0 || blank(p.Id) {
			p.Id = dto.NewID().String()
			c.ListingProviders = append(c.ListingProviders, p)
		} else {
			c.ListingProviders[n] = p
		}
		return nil
	}); err != nil {
		return nil, err
	}
	s.forgetListings(p.Id)
	s.queueGuide()
	return &p, nil
}

func (s *Service) forgetListings(id string) {
	s.guides.Delete(id)
	if _, err := dto.ParseID(id); err == nil {
		_ = os.Remove(s.listingsFile(id))
	}
}

// DeleteListings entfernt eine Programmquelle.
func (s *Service) DeleteListings(id string) error {
	if err := s.edit(func(c *dto.LiveTvOptions) error {
		c.ListingProviders = slices.DeleteFunc(c.ListingProviders, func(p dto.ListingsProviderInfo) bool { return strings.EqualFold(p.Id, id) })
		return nil
	}); err != nil {
		return err
	}
	if id != "" {
		s.forgetListings(id)
	}
	s.queueGuide()
	return nil
}

func listings(c *dto.LiveTvOptions, id string) *dto.ListingsProviderInfo {
	n := slices.IndexFunc(c.ListingProviders, func(p dto.ListingsProviderInfo) bool { return strings.EqualFold(p.Id, id) })
	if n < 0 {
		return nil
	}
	return &c.ListingProviders[n]
}

// Lineups sind die Sender einer eingerichteten Programmquelle.
func (s *Service) Lineups(ctx context.Context, id string) ([]dto.NameIdPair, error) {
	p := listings(s.Config.LiveTv(), id)
	if p == nil {
		return nil, ErrNotFound
	}
	if !supported(p.Type) {
		return nil, ErrUnsupported
	}
	g, err := s.guideChannels(ctx, p, false)
	if err != nil {
		return nil, err
	}
	l := []dto.NameIdPair{}
	for _, c := range g.all {
		l = append(l, dto.NameIdPair{Id: c.ID, Name: c.Name})
	}
	return l, nil
}

// MappingOptions stellt die Sender der Tuner denen einer Programmquelle gegenüber.
func (s *Service) MappingOptions(ctx context.Context, id string) (*dto.ChannelMappingOptionsDto, error) {
	p := listings(s.Config.LiveTv(), id)
	if p == nil {
		return nil, ErrNotFound
	}
	if !supported(p.Type) {
		return nil, ErrUnsupported
	}
	r := &dto.ChannelMappingOptionsDto{ProviderName: "XmlTV", Mappings: p.ChannelMappings}
	g, err := s.guideChannels(ctx, p, false)
	if err != nil {
		return nil, err
	}
	for _, c := range g.all {
		r.ProviderChannels = append(r.ProviderChannels, dto.NameIdPair{Name: c.Name, Id: c.ID})
	}
	l, err := s.Channels(ctx, true)
	if err != nil {
		return nil, err
	}
	for i := range l {
		if enabledFor(p, l[i].TunerHostID) {
			r.TunerChannels = append(r.TunerChannels, tunerMapping(p, g, &l[i]))
		}
	}
	return r, nil
}

// tunerMapping ist GetTunerChannelMapping.
func tunerMapping(p *dto.ListingsProviderInfo, g *guideChannels, c *Channel) dto.TunerChannelMapping {
	m := dto.TunerChannelMapping{Id: c.ID, Name: c.Name}
	if !blank(c.Number) {
		m.Name = c.Number + " " + c.Name
	}
	if x := g.find(p.ChannelMappings, c); x != nil {
		m.ProviderChannelId, m.ProviderChannelName = x.ID, x.Name
	}
	return m
}

// SetMapping ordnet einem Sender des Tuners einen der Programmquelle zu. Dieselbe Zuordnung noch einmal hebt sie auf.
func (s *Service) SetMapping(ctx context.Context, provider, tunerChannel, providerChannel string) (*dto.TunerChannelMapping, error) {
	if blank(tunerChannel) || blank(providerChannel) {
		return nil, fmt.Errorf("%w: Sender fehlt", ErrInvalid)
	}
	if err := s.edit(func(c *dto.LiveTvOptions) error {
		p := listings(c, provider)
		if p == nil {
			return ErrNotFound
		}
		same := func(m dto.NameValuePair) bool { return strings.EqualFold(m.Name, tunerChannel) }
		exists := slices.ContainsFunc(p.ChannelMappings, func(m dto.NameValuePair) bool { return same(m) && strings.EqualFold(m.Value, providerChannel) })
		p.ChannelMappings = slices.DeleteFunc(p.ChannelMappings, same)
		if !exists && !strings.EqualFold(tunerChannel, providerChannel) {
			p.ChannelMappings = append(p.ChannelMappings, dto.NameValuePair{Name: tunerChannel, Value: providerChannel})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	s.queueGuide()
	o, err := s.MappingOptions(ctx, provider)
	if err != nil {
		return nil, err
	}
	for _, m := range o.TunerChannels {
		if strings.EqualFold(m.Id, tunerChannel) {
			return &m, nil
		}
	}
	return nil, ErrNotFound
}

// SaveConfig speichert die Einstellungen für Live-TV und meldet die Änderung.
func (s *Service) SaveConfig(c *dto.LiveTvOptions) error {
	if s.Save != nil {
		return s.Save(c)
	}
	return s.Config.Save("livetv", c)
}
