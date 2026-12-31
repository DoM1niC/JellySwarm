package api

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/auth"
	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/online"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

// Einstellungsseiten und Bilder der eingebauten Plugins aus dem Quelltext von Jellyfin 12.4 (GPL-2.0), die LDAP-Seite aus
// jellyfin-plugin-ldapauth (MIT, siehe ldap.LICENSE); die SSO-Seite ist eigen.
//
//go:embed system_assets
var assets embed.FS

// Abweichungen der Wege von der OpenAPI-Beschreibung: Die Oberfläche lädt die Bilder der Plugins ohne Anmeldung ([AllowAnonymous] im
// Original, in der Beschreibung vergessen), und die Einstellungsseite von TMDb fragt einen Weg ab, der dort ganz fehlt.
func init() {
	i := slices.IndexFunc(contract, func(r ContractRoute) bool { return r.Operation == "GetPluginImage" })
	contract[i].Rules = nil
	legacy = append(legacy, ContractRoute{"GET", "/Tmdb/ClientConfiguration", "TmdbClientConfiguration", angemeldet})
}

const bundled = Version + ".0" // Versionsnummer der mitgelieferten Plugins

// plugin ist ein fest eingebauter Bestandteil, der sich nach außen wie das Plugin des Originals verhält.
type plugin struct {
	id                  dto.ID
	name, version       string
	file, text, image   string
	pages               [][2]string // Name, Datei
	fresh               func() any
	category, publisher string
	menu                string // Symbol, wenn die Seite im Menü des Dashboards steht
}

type tmdbPlugin struct {
	TmdbApiKey                        string
	IncludeAdult                      bool
	ExcludeTagsSeries                 bool
	ExcludeTagsMovies                 bool
	ImportSeasonName                  bool
	ImportUnairedEpisodes             bool
	ImportMissingEpisodes             bool
	ImportSpecials                    bool
	EnabledMissingEpisodeLibraries    []string
	MissingEpisodeRefreshIntervalDays int
	UpcomingEpisodeGracePeriodDays    int
	MaxCastMembers                    int
	MaxCrewMembers                    int
	HideMissingCastMembers            bool
	HideMissingCrewMembers            bool
	PosterSize                        string `json:"PosterSize,omitzero"`
	BackdropSize                      string `json:"BackdropSize,omitzero"`
	LogoSize                          string `json:"LogoSize,omitzero"`
	ProfileSize                       string `json:"ProfileSize,omitzero"`
	StillSize                         string `json:"StillSize,omitzero"`
	SimilarItemsCacheDays             int
}

type omdbPlugin struct{ CastAndCrew bool }

type audioDbPlugin struct{ ReplaceAlbumName bool }

type musicBrainzPlugin struct {
	Server            string
	RateLimit         float64
	ReplaceArtistName bool
}

type listenBrainzPlugin struct {
	LabsServer            string
	Algorithm             similarity
	RateLimit             float64
	SimilarItemsCacheDays int
}

type studioPlugin struct{ RepositoryUrl string }

// similarity ist SimilarityAlgorithm; im selben Rang steht darunter der Name bei ListenBrainz.
type similarity string

var similarityNames = []string{"SessionBased1825Days", "SessionBased1800Days", "SessionBased7500Days", "SessionBased7500DaysHighContribution", "SessionBased9000Days", "SessionBased75Days"}

func (similarity) Values() []string { return similarityNames }

var similarityAPI = []string{
	"session_based_days_1825_session_300_contribution_3_threshold_10_limit_100_filter_True_skip_30",
	"session_based_days_1800_session_300_contribution_3_threshold_10_limit_100_filter_True_skip_30",
	"session_based_days_7500_session_300_contribution_3_threshold_10_limit_100_filter_True_skip_30",
	"session_based_days_7500_session_300_contribution_5_threshold_10_limit_100_filter_True_skip_30",
	"session_based_days_9000_session_300_contribution_5_threshold_15_limit_50_skip_30",
	"session_based_days_75_session_300_contribution_5_threshold_10_limit_100_filter_True_skip_30",
}

const (
	musicBrainzServer  = "https://musicbrainz.org"
	listenBrainzServer = "https://labs.api.listenbrainz.org"
	studioRepository   = "https://raw.githubusercontent.com/jellyfin/emby-artwork/master/studios"
)

func freshTmdb() any {
	return &tmdbPlugin{EnabledMissingEpisodeLibraries: []string{}, MissingEpisodeRefreshIntervalDays: 7, UpcomingEpisodeGracePeriodDays: 7, MaxCastMembers: 15, MaxCrewMembers: 15,
		SimilarItemsCacheDays: 90}
}
func freshMusicBrainz() any { return &musicBrainzPlugin{Server: musicBrainzServer, RateLimit: 1} }
func freshListenBrainz() any {
	return &listenBrainzPlugin{LabsServer: listenBrainzServer, Algorithm: similarity(similarityNames[0]), RateLimit: 1, SimilarItemsCacheDays: 14}
}

// plugins in der Reihenfolge ihrer Namen.
var plugins = []plugin{
	{id: dto.MustID("a629c0dafac54c7e931a7174223f14c8"), name: "AudioDB", version: bundled, file: "Jellyfin.Plugin.AudioDb.xml", image: "audiodb.svg",
		text: "Get artist and album metadata or images from AudioDB.", pages: [][2]string{{"AudioDB", "audiodb.html"}}, fresh: func() any { return &audioDbPlugin{} }},
	{id: auth.LDAPPluginID, name: "LDAP-Auth", version: "24.0.0.0", file: "LDAP-Auth.xml", text: "Authenticate users against an LDAP database.",
		pages: [][2]string{{"LDAP-Auth", "ldap.html"}}, category: "Administration", publisher: "jellyfin"},
	{id: dto.MustID("a5b2e8c19d4f4a3b8c7e6f1a2b3c4d5e"), name: "ListenBrainz Similarity Provider", version: bundled, file: "Jellyfin.Plugin.ListenBrainz.xml", image: "listenbrainz.svg",
		text:  "Get similar artist recommendations from ListenBrainz Labs.",
		pages: [][2]string{{"ListenBrainz Similarity Provider", "listenbrainz.html"}, {"ListenBrainz Similarity ProviderNotice", "listenbrainz-notice.md"}}, fresh: freshListenBrainz},
	{id: dto.MustID("8c95c4d2e50c4fb0a4f36c06ff0f9a1a"), name: "MusicBrainz", version: bundled, file: "Jellyfin.Plugin.MusicBrainz.xml", image: "musicbrainz.svg",
		text: "Get artist and album metadata from any MusicBrainz server.", pages: [][2]string{{"MusicBrainz", "musicbrainz.html"}}, fresh: freshMusicBrainz},
	{id: dto.MustID("a628c0dafac54c7e9d1a7134223f14c8"), name: "OMDb", version: bundled, file: "Jellyfin.Plugin.Omdb.xml", image: "omdb.png",
		text: "Get metadata for movies and other video content from OMDb.", pages: [][2]string{{"OMDb", "omdb.html"}}, fresh: func() any { return &omdbPlugin{} }},
	{id: auth.SSOPluginID, name: "SSO-Auth", version: "4.0.0.4", file: "SSO-Auth.xml", text: "Authenticate users against an SSO provider.",
		pages: [][2]string{{"SSO-Auth", "sso.html"}}, category: "Authentication", publisher: "9p4"},
	{id: dto.MustID("872a78491171458da6fb3de3d442ad30"), name: "Studio Images", version: bundled, file: "Jellyfin.Plugin.StudioImages.xml", image: "studioimages.svg",
		text: "Get artwork for studios from any Jellyfin-compatible repository.", pages: [][2]string{{"Studio Images", "studioimages.html"}},
		fresh: func() any { return &studioPlugin{studioRepository} }},
	{id: dto.MustID("b8715ed16c4745289ad3f72deb539cd4"), name: "TMDb", version: bundled, file: "Jellyfin.Plugin.Tmdb.xml", image: "tmdb.svg",
		text: "Get metadata for movies and other video content from TheMovieDb.", pages: [][2]string{{"TMDb", "tmdb.html"}}, fresh: freshTmdb},
	{id: dto.MustID("1d5e8a4c7b3f4e0a9c62f0b7a3d94e21"), name: "Verbundene Server", version: bundled, text: "Zeigt die Bibliotheken anderer Jellyfin-Server.",
		pages: [][2]string{{"Verbundene Server", "remote.html"}}, category: "Administration", publisher: "3DNS", menu: "dns"},
	{id: dto.MustID("7c0b2f5e9a134d68b1e74f6d2a85c390"), name: "Verwaltung und Statistik", version: bundled, text: "Wiedergabestatistik und alle Einstellungen des Servers in einer eigenen Oberfläche unter /admin.",
		pages: [][2]string{{"Verwaltung und Statistik", "admin.html"}}, category: "Administration", publisher: "3DNS", menu: "insights"},
}

func pluginByFile(name string) *plugin {
	return &plugins[slices.IndexFunc(plugins, func(p plugin) bool { return p.file == name })]
}

// read liest die Einstellungen aus der XML-Datei; fehlt sie, gelten die Vorgaben.
func (p *plugin) read(paths *config.Paths) (any, error) {
	v := p.fresh()
	b, err := os.ReadFile(pluginFile(paths, p.file))
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err == nil {
		err = config.Unmarshal(b, v)
	}
	normalize(v)
	return v, err
}

// write schreibt die Einstellungen so, dass das Original sie wieder liest. Unbekannte Elemente bleiben erhalten.
func (p *plugin) write(paths *config.Paths, v any) error {
	datei := pluginFile(paths, p.file)
	alt, err := os.ReadFile(datei)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	b := config.Marshal(v, p.fresh(), alt)
	// Die Wurzel heißt bei allen Plugins gleich, unabhängig vom Namen des Structs.
	i := bytes.Index(b, []byte("\n<"))
	j := i + bytes.IndexByte(b[i:], ' ')
	k := bytes.LastIndex(b, []byte("</"))
	return config.WriteSecret(datei, slices.Concat(b[:i], []byte("\n<PluginConfiguration"), b[j:k], []byte("</PluginConfiguration>")))
}

// normalize wendet die Regeln an, die im Original in den Settern stehen.
func normalize(v any) {
	switch v := v.(type) {
	case *tmdbPlugin:
		if v.EnabledMissingEpisodeLibraries == nil {
			v.EnabledMissingEpisodeLibraries = []string{}
		}
	case *musicBrainzPlugin:
		v.Server = strings.TrimRight(v.Server, "/")
		if v.RateLimit < 1 && v.Server == musicBrainzServer {
			v.RateLimit = 1
		}
	case *listenBrainzPlugin:
		if v.LabsServer = strings.TrimRight(strings.TrimSpace(v.LabsServer), "/"); v.LabsServer == "" {
			v.LabsServer = listenBrainzServer
		}
		if v.RateLimit < 1 && v.LabsServer == listenBrainzServer {
			v.RateLimit = 1
		}
	case *studioPlugin:
		if v.RepositoryUrl = strings.TrimRight(v.RepositoryUrl, "/"); v.RepositoryUrl == "" {
			v.RepositoryUrl = studioRepository
		}
	}
}

func tmdbConfig(paths *config.Paths) *tmdbPlugin {
	v, err := pluginByFile("Jellyfin.Plugin.Tmdb.xml").read(paths)
	if err != nil {
		v = freshTmdb()
	}
	return v.(*tmdbPlugin)
}

// OnlineConfig liest die Einstellungen der Metadaten-Anbieter aus den Dateien der eingebauten Plugins. Unlesbare Dateien meldet der Fehler;
// für sie gelten dann die Vorgaben.
func OnlineConfig(paths *config.Paths) (o online.Config, err error) {
	for i := range plugins {
		p := &plugins[i]
		if p.fresh == nil {
			continue
		}
		v, e := p.read(paths)
		if e != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", p.file, e))
			v = p.fresh()
		}
		switch k := v.(type) {
		case *tmdbPlugin:
			o.TMDb = online.TMDbConfig{APIKey: k.TmdbApiKey, IncludeAdult: k.IncludeAdult, ExcludeTagsMovies: k.ExcludeTagsMovies, ExcludeTagsSeries: k.ExcludeTagsSeries,
				ImportSeasonName: k.ImportSeasonName, MaxCast: k.MaxCastMembers, MaxCrew: k.MaxCrewMembers, HideMissingCast: k.HideMissingCastMembers, HideMissingCrew: k.HideMissingCrewMembers,
				PosterSize: k.PosterSize, BackdropSize: k.BackdropSize, LogoSize: k.LogoSize, ProfileSize: k.ProfileSize, StillSize: k.StillSize}
		case *omdbPlugin:
			o.OMDb.CastAndCrew = k.CastAndCrew
		case *audioDbPlugin:
			o.AudioDB.ReplaceAlbumName = k.ReplaceAlbumName
		case *musicBrainzPlugin:
			o.MusicBrainz = online.MusicBrainzConfig{Server: k.Server, RateLimit: k.RateLimit, ReplaceArtistName: k.ReplaceArtistName}
		case *studioPlugin:
			o.StudioURL = k.RepositoryUrl
		}
	}
	return o, err
}

const noPlugins = "Dieser Server lädt keine .NET-Plugins; LDAP, SSO und die Metadaten-Anbieter sind fest eingebaut."

func (y *system) registerPlugins() {
	y.on("GetPlugins", y.pluginList)
	y.on("GetPluginConfiguration", y.pluginConfig)
	y.on("UpdatePluginConfiguration", y.setPluginConfig)
	y.on("GetPluginManifest", y.pluginManifest)
	y.on("GetPluginImage", y.pluginImage)
	y.on("GetConfigurationPages", y.pluginPages)
	y.on("GetDashboardConfigurationPage", y.pluginPage)
	y.on("TmdbClientConfiguration", tmdbSizes)
	// Wie beim Original bleiben mitgelieferte Plugins, was sie sind: Entfernen ändert nichts, An- und Abschalten geht nicht.
	y.on("UninstallPlugin", func(c *Ctx) error {
		if pluginOf(c) == nil {
			return ErrNotFound
		}
		return c.NoContent()
	})
	y.on("UninstallPluginByVersion", func(c *Ctx) error {
		if pluginVersion(c) == nil {
			return ErrNotFound
		}
		return c.NoContent()
	})
	umschalten := func(c *Ctx) error { pluginVersion(c); return ErrNotFound }
	y.on("EnablePlugin", umschalten)
	y.on("DisablePlugin", umschalten)

	y.on("GetPackages", func(c *Ctx) error { return c.JSON(y.packages(c.R.Context())) })
	y.on("GetPackageInfo", y.packageInfo)
	y.on("InstallPackage", func(c *Ctx) error {
		if isBundled(c.Need("name"), c.ID("assemblyGuid")) {
			return ErrNotFound
		}
		return unsupported(noPlugins)(c)
	})
	y.on("CancelPackageInstallation", func(c *Ctx) error { c.ID("packageId"); return c.NoContent() })
	y.on("GetRepositories", func(c *Ctx) error { return c.JSON(y.Config.Server().PluginRepositories) })
	y.on("SetRepositories", y.setRepositories)
}

func pluginOf(c *Ctx) *plugin {
	id := c.ID("pluginId")
	i := slices.IndexFunc(plugins, func(p plugin) bool { return p.id == id })
	if i < 0 {
		return nil
	}
	return &plugins[i]
}

func pluginVersion(c *Ctx) *plugin {
	v := c.Str("version")
	if _, ok := versionOf(v); !ok {
		c.invalid("version", v)
	}
	if p := pluginOf(c); p != nil && p.version == v {
		return p
	}
	return nil
}

func isBundled(name string, id dto.ID) bool {
	return slices.ContainsFunc(plugins, func(p plugin) bool {
		return p.id == id || id.IsEmpty() && strings.EqualFold(p.name, name)
	})
}

func (y *system) pluginList(c *Ctx) error {
	l := make([]dto.PluginInfo, len(plugins))
	for i, p := range plugins {
		l[i] = dto.PluginInfo{Id: p.id, Name: p.name, Version: p.version, ConfigurationFileName: p.file, Description: p.text, HasImage: p.image != "", Status: dto.PluginStatusActive}
	}
	return c.JSON(l)
}

func (y *system) pluginConfig(c *Ctx) error {
	p := pluginOf(c)
	switch {
	case p == nil:
	case p.id == auth.LDAPPluginID && y.LDAP != nil:
		return c.JSON(y.LDAP.Config())
	case p.id == auth.SSOPluginID && y.SSO != nil:
		return c.JSON(y.SSO.Config())
	case p.menu != "": // verwaltet sich über eigene Wege
		return c.JSON(struct{}{})
	case p.fresh != nil:
		v, err := p.read(y.Config.Paths)
		if err != nil {
			return err
		}
		if l, ok := v.(*listenBrainzPlugin); ok {
			return c.JSON(struct {
				LabsServer            string
				Algorithm             similarity
				RateLimit             float64
				SimilarItemsCacheDays int
				AlgorithmString       string
			}{l.LabsServer, l.Algorithm, l.RateLimit, l.SimilarItemsCacheDays, similarityAPI[max(0, slices.Index(similarityNames, string(l.Algorithm)))]})
		}
		return c.JSON(v)
	}
	return ErrNotFound
}

func (y *system) setPluginConfig(c *Ctx) error {
	p := pluginOf(c)
	if p == nil {
		return ErrNotFound
	}
	b, err := c.bodyBytes(maxBody)
	if err != nil {
		return err
	}
	if t := bytes.TrimSpace(b); len(t) == 0 {
		return badField("", "A non-empty request body is required.")
	} else if string(t) == "null" {
		return c.NoContent()
	}
	y.plugins.Lock()
	defer y.plugins.Unlock()
	switch {
	case p.id == auth.LDAPPluginID && y.LDAP != nil:
		err = y.LDAP.SetConfigJSON(b)
	case p.id == auth.SSOPluginID && y.SSO != nil:
		err = y.SSO.SetConfigJSON(b)
	case p.fresh != nil:
		v := p.fresh()
		if err := dto.Decode(bytes.NewReader(b), v); err != nil {
			return badField("$", "The JSON value could not be converted.")
		}
		normalize(v)
		if err = p.write(y.Config.Paths, v); err == nil {
			y.needRestart() // die Anbieter lesen ihre Einstellungen beim Start
		}
	default:
		return ErrNotFound
	}
	if errors.Is(err, auth.ErrBadRequest) {
		return badField("$", "The JSON value could not be converted.")
	}
	if err != nil {
		return err
	}
	y.Log.Info("Einstellungen gespeichert", "bereich", p.name)
	return c.NoContent()
}

func (y *system) pluginManifest(c *Ctx) error {
	p := pluginOf(c)
	if p == nil {
		return ErrNotFound
	}
	return c.JSON(struct {
		Category    string           `json:"category"`
		Changelog   string           `json:"changelog"`
		Description string           `json:"description"`
		Guid        dto.ID           `json:"guid"`
		Name        string           `json:"name"`
		Overview    string           `json:"overview"`
		Owner       string           `json:"owner"`
		TargetAbi   string           `json:"targetAbi"`
		Timestamp   dto.Time         `json:"timestamp"`
		Version     string           `json:"version"`
		Status      dto.PluginStatus `json:"status"`
		AutoUpdate  bool             `json:"autoUpdate"`
		Assemblies  []string         `json:"assemblies"`
	}{Category: p.category, Guid: p.id, Name: p.name, Owner: p.publisher, Version: p.version, Status: dto.PluginStatusActive, AutoUpdate: true, Assemblies: []string{}})
}

func (c *Ctx) asset(name string) error {
	b, err := assets.ReadFile("system_assets/" + name)
	if err != nil {
		return err
	}
	art := mime.TypeByExtension(path.Ext(name))
	if art == "" {
		art = "text/plain; charset=utf-8"
	}
	return c.Bytes(http.StatusOK, art, b)
}

func (y *system) pluginImage(c *Ctx) error {
	p := pluginVersion(c)
	if p == nil || p.image == "" {
		return ErrNotFound
	}
	c.W.Header().Set("Content-Disposition", "attachment")
	return c.asset(p.image)
}

func (y *system) pluginPages(c *Ctx) error {
	l := []dto.ConfigurationPageInfo{}
	menu := c.Bool("enableInMainMenu")
	for _, p := range plugins {
		if menu != nil && *menu != (p.menu != "") {
			continue
		}
		for _, s := range p.pages {
			l = append(l, dto.ConfigurationPageInfo{Name: s[0], DisplayName: p.name, PluginId: p.id.Ptr(), EnableInMainMenu: p.menu != "", MenuIcon: p.menu})
		}
	}
	return c.JSON(l)
}

func (y *system) pluginPage(c *Ctx) error {
	for _, p := range plugins {
		for _, s := range p.pages {
			if strings.EqualFold(s[0], c.Str("name")) {
				return c.asset(s[1])
			}
		}
	}
	return ErrNotFound
}

// tmdbSizes sind die Bildgrößen, die TheMovieDb anbietet; das Original fragt sie dort bei jedem Aufruf der Einstellungsseite ab.
func tmdbSizes(c *Ctx) error {
	const basis = "image.tmdb.org/t/p/"
	return c.JSON(struct {
		BaseUrl, SecureBaseUrl                                          string
		BackdropSizes, LogoSizes, PosterSizes, ProfileSizes, StillSizes []string
	}{"http://" + basis, "https://" + basis, []string{"w300", "w780", "w1280", "original"}, []string{"w45", "w92", "w154", "w185", "w300", "w500", "original"},
		[]string{"w92", "w154", "w185", "w342", "w500", "w780", "original"}, []string{"w45", "w185", "h632", "original"}, []string{"w92", "w185", "w300", "original"}})
}

// ── Kataloge ──

const (
	maxCatalog  = 16 << 20
	catalogLife = 5 * time.Minute
)

// catalog hält die Kataloge der eingestellten Quellen kurz im Speicher, denn die Oberfläche fragt sie für jede Seite neu an.
type catalog struct {
	mu sync.Mutex
	m  map[string]catalogEntry
}

type catalogEntry struct {
	l     []dto.PackageInfo
	stand time.Time
}

var catalogClient = &http.Client{Timeout: 20 * time.Second}

func (y *system) packages(ctx context.Context) []dto.PackageInfo {
	k := &y.catalog
	k.mu.Lock()
	defer k.mu.Unlock()
	var quellen []dto.RepositoryInfo
	for _, q := range y.Config.Server().PluginRepositories {
		if q.Enabled && q.Url != "" {
			quellen = append(quellen, q)
		}
	}
	neu := make([]catalogEntry, len(quellen))
	var wg sync.WaitGroup
	for i, q := range quellen {
		if e, ok := k.m[q.Url]; ok && time.Since(e.stand) < catalogLife {
			neu[i] = e
			continue
		}
		wg.Go(func() {
			defer rescue.Log(y.Log, "Lesen eines Plugin-Katalogs")
			l, err := fetchCatalog(ctx, q.Url)
			if err != nil {
				y.Log.Error("Plugin-Katalog nicht lesbar", "quelle", hostOf(q.Url), "fehler", err)
				return
			}
			neu[i] = catalogEntry{l, time.Now()}
		})
	}
	wg.Wait()
	k.m = map[string]catalogEntry{}
	r := []dto.PackageInfo{}
	for i, q := range quellen {
		if neu[i].stand.IsZero() {
			continue
		}
		k.m[q.Url] = neu[i]
		name := q.Name
		if name == "" {
			name = "Unnamed Repo"
		}
		r = mergePackages(r, neu[i].l, name, q.Url)
	}
	return r
}

// mergePackages nimmt einen Katalog auf; gleiche Pakete aus mehreren Quellen werden eins, neueste Version zuerst. Zu neue Versionen entfallen.
func mergePackages(r, l []dto.PackageInfo, name, quelle string) []dto.PackageInfo {
	eigene, _ := versionOf(bundled)
	for _, p := range l {
		var v dto.List[dto.VersionInfo]
		for _, x := range p.Versions {
			if abi, ok := versionOf(x.TargetAbi); ok && slices.Compare(abi, eigene) > 0 {
				continue
			}
			x.VersionNumber, x.RepositoryName, x.RepositoryUrl = x.Version, name, quelle
			v = append(v, x)
		}
		if len(v) == 0 {
			continue
		}
		i := slices.IndexFunc(r, func(a dto.PackageInfo) bool {
			return !p.Guid.IsEmpty() && a.Guid == p.Guid || p.Guid.IsEmpty() && strings.EqualFold(a.Name, p.Name)
		})
		if i < 0 {
			p.Versions = v
			r = append(r, p)
			continue
		}
		alle := append(slices.Clone(r[i].Versions), v...)
		slices.SortStableFunc(alle, func(a, b dto.VersionInfo) int {
			x, _ := versionOf(a.Version)
			y, _ := versionOf(b.Version)
			return slices.Compare(y, x)
		})
		r[i].Versions = alle
	}
	return r
}

func hostOf(t string) string {
	u, err := url.Parse(t)
	if err != nil {
		return "ungültige Adresse"
	}
	return u.Host
}

func fetchCatalog(ctx context.Context, quelle string) ([]dto.PackageInfo, error) {
	u, err := url.Parse(quelle)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("ungültige Adresse")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, quelle, nil)
	if err != nil {
		return nil, errors.New("ungültige Adresse")
	}
	r.Header.Set("Accept", "application/json")
	r.Header.Set("User-Agent", "Jellyfin-Server/"+Version)
	a, err := catalogClient.Do(r)
	if err != nil {
		var e *url.Error
		if errors.As(err, &e) {
			err = e.Err // ohne die Adresse, sie kann ein Token enthalten
		}
		return nil, err
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Antwort %d", a.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(a.Body, maxCatalog+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxCatalog {
		return nil, errors.New("Katalog zu groß")
	}
	var l []dto.PackageInfo
	return l, dto.Decode(bytes.NewReader(b), &l)
}

// versionOf liest eine .NET-Versionsnummer mit zwei bis vier Stellen.
func versionOf(t string) ([]int, bool) {
	l := strings.Split(strings.TrimSpace(t), ".")
	if len(l) < 2 || len(l) > 4 {
		return nil, false
	}
	r := make([]int, len(l))
	for i, x := range l {
		n, err := strconv.ParseUint(x, 10, 31)
		if err != nil {
			return nil, false
		}
		r[i] = int(n)
	}
	return r, true
}

func (y *system) packageInfo(c *Ctx) error {
	name, id := c.Need("name"), c.ID("assemblyGuid")
	if isBundled(name, id) {
		return ErrNotFound
	}
	for _, p := range y.packages(c.R.Context()) {
		if p.Guid == id || id.IsEmpty() && strings.EqualFold(p.Name, name) {
			return c.JSON(p)
		}
	}
	return ErrNotFound
}

func (y *system) setRepositories(c *Ctx) error {
	b, err := c.bodyBytes(maxBody)
	if err != nil {
		return err
	}
	l := dto.List[dto.RepositoryInfo]{}
	if err := dto.Decode(bytes.NewReader(b), &l); err != nil || string(bytes.TrimSpace(b)) == "null" {
		return badField("$", "The JSON value could not be converted.")
	}
	k := config.Clone(y.Config.Server())
	k.PluginRepositories = l
	if err := y.save("system", k); err != nil {
		return err
	}
	return c.NoContent()
}
