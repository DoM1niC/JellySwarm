package api

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func (y *system) configuration(c *Ctx) error { return c.JSON(y.Config.Server()) }

func (y *system) setConfiguration(c *Ctx) error { return y.saveBody(c, "system") }

func (y *system) namedConfiguration(c *Ctx) error {
	v, err := y.Config.Get(c.Str("key"))
	if err == nil && !c.IsAdmin() {
		switch t := v.(type) {
		case *dto.LiveTvOptions:
			v = withoutSecrets(t)
		case *dto.NetworkConfiguration:
			n := config.Clone(t)
			n.CertificatePassword = ""
			v = n
		case *dto.DatabaseConfigurationOptions:
			n := *t
			n.CustomProviderOptions = nil // mit den Zugangsdaten
			v = &n
		}
	}
	if errors.Is(err, config.ErrUnknown) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return c.JSON(v)
}

func (y *system) setNamedConfiguration(c *Ctx) error { return y.saveBody(c, c.Str("key")) }

// saveBody ersetzt einen Einstellungsbereich. Was in der Anfrage fehlt, bekommt wie im Original den Vorgabewert.
func (y *system) saveBody(c *Ctx, key string) error {
	v, err := config.Fresh(key)
	if errors.Is(err, config.ErrUnknown) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := c.bodyObject(v); err != nil {
		return err
	}
	if err := y.save(key, v); err != nil {
		return err
	}
	return c.NoContent()
}

// bodyObject liest ein JSON-Objekt aus der Anfrage; null würde sonst alle Einstellungen auf Vorgaben setzen.
func (c *Ctx) bodyObject(ziel any) error {
	b, err := c.bodyBytes(maxBody)
	if err != nil {
		return err
	}
	if t := strings.TrimSpace(string(b)); t == "" || t == "null" {
		return badField("", "A non-empty request body is required.")
	}
	if err := dto.Decode(strings.NewReader(string(b)), ziel); err != nil {
		return badField("$", "The JSON value could not be converted.")
	}
	return nil
}

func (y *system) metadataOptions(c *Ctx) error {
	return c.JSON(dto.MetadataOptions{DisabledImageFetchers: []string{}, DisabledMetadataFetchers: []string{}, DisabledMetadataSavers: []string{},
		ImageFetcherOrder: []string{}, LocalMetadataReaderOrder: []string{}, MetadataFetcherOrder: []string{}})
}

func (y *system) branding(c *Ctx) error {
	b := y.Config.Branding()
	return c.JSON(dto.BrandingOptionsDto{CustomCss: b.CustomCss, LoginDisclaimer: b.LoginDisclaimer, SplashscreenEnabled: b.SplashscreenEnabled})
}

// setBranding lässt den Ort des Startbilds unverändert, die API kennt ihn nicht.
func (y *system) setBranding(c *Ctx) error {
	var d dto.BrandingOptionsDto
	if err := c.bodyObject(&d); err != nil {
		return err
	}
	b := *y.Config.Branding()
	b.CustomCss, b.LoginDisclaimer, b.SplashscreenEnabled = d.CustomCss, d.LoginDisclaimer, d.SplashscreenEnabled
	if err := y.save("branding", &b); err != nil {
		return err
	}
	return c.NoContent()
}

func (y *system) css(c *Ctx) error {
	return c.Bytes(200, "text/css; charset=utf-8", []byte(y.Config.Branding().CustomCss))
}

// acceptLanguage liefert die Sprachen aus Accept-Language nach Güte, höchstens drei wie die RequestLocalization des Originals.
func acceptLanguage(h string) []string {
	type wunsch struct {
		sprache string
		q       float64
	}
	var l []wunsch
	for t := range strings.SplitSeq(h[:min(len(h), 1000)], ",") {
		name, rest, _ := strings.Cut(strings.TrimSpace(t), ";")
		w := wunsch{strings.TrimSpace(name), 1}
		if v, ok := strings.CutPrefix(strings.TrimSpace(rest), "q="); ok {
			w.q, _ = strconv.ParseFloat(v, 64)
		}
		if w.sprache != "" && w.sprache != "*" && w.q > 0 {
			l = append(l, w)
		}
	}
	slices.SortStableFunc(l, func(a, b wunsch) int {
		switch {
		case a.q > b.q:
			return -1
		case a.q < b.q:
			return 1
		}
		return 0
	})
	var r []string
	for _, w := range l[:min(len(l), 3)] {
		r = append(r, w.sprache)
	}
	return r
}
