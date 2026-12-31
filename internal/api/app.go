package api

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/library"
	"git.3dns.eu/3DNS/instant-server/internal/livetv"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
	"git.3dns.eu/3DNS/instant-server/internal/media"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/online"
	"git.3dns.eu/3DNS/instant-server/internal/network"
	"git.3dns.eu/3DNS/instant-server/internal/present"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/remote"
	"git.3dns.eu/3DNS/instant-server/internal/session"
	"git.3dns.eu/3DNS/instant-server/internal/stats"
	"git.3dns.eu/3DNS/instant-server/internal/store"
	"git.3dns.eu/3DNS/instant-server/internal/tasks"
)

// Options sagen, womit Build den Server zusammensetzt.
type Options struct {
	Paths        *config.Paths
	Database     string // postgres://… oder Pfad; leer = jellyfin.db im Datenordner
	PublishedURL string // JELLYFIN_PublishedServerUrl
	Log          *slog.Logger

	Restart, Shutdown func()
}

// App ist der fertig verdrahtete Server.
type App struct {
	*Server
	close []func()
}

// ffmpeg im Abbild und in den Paketen von Jellyfin.
const jellyfinFFmpeg = "/usr/lib/jellyfin-ffmpeg/ffmpeg"

// Build öffnet die Datenbank und verbindet alle Dienste. Aufgaben, Ordnerüberwachung und dergleichen beginnen erst mit Start.
func Build(ctx context.Context, o Options) (a *App, err error) {
	a = &App{}
	defer func() {
		if err != nil {
			a.Close()
			a = nil
		}
	}()
	log := o.Log
	if log == nil {
		log = slog.Default()
	}
	k, err := config.New(o.Paths)
	if err != nil {
		return a, err
	}
	if o.Database == "" {
		o.Database = filepath.Join(k.Data(), "jellyfin.db")
	}
	x, err := db.Open(ctx, o.Database)
	if err != nil {
		return a, err
	}
	a.later(func() { x.Close() })

	bus := &event.Bus{}
	st := store.New(x, store.Paths{Data: k.Data(), Metadata: k.Metadata()})
	netz := network.New(k.Network(), o.PublishedURL, log)
	event.On(bus, func(e event.ConfigChanged) {
		if e.Key == "network" {
			netz.Update(k.Network())
		}
	})
	id, err := serverID(filepath.Join(k.Data(), "device.txt"))
	if err != nil {
		return a, err
	}

	ffmpeg := FFmpegPath(k)
	if _, e := exec.LookPath(ffmpeg); e != nil {
		if _, e := exec.LookPath(jellyfinFFmpeg); e == nil {
			ffmpeg = jellyfinFFmpeg
		}
	}
	server, enc := k.Server(), k.Encoding()
	caps, e := probe.Validate(ctx, log, ffmpeg, "", "")
	if e != nil {
		log.Error("ffmpeg ist nicht benutzbar: Medien werden nicht ausgewertet und nicht umgewandelt", "ffmpeg", ffmpeg, "fehler", e)
		ffmpeg = ""
	}
	texte := func(key string) string { return localize.Text(key, server.UICulture) }
	pr := probe.New(probe.Config{
		FFmpegPath: ffmpeg, FFprobePath: probe.FFprobePath(ffmpeg), DataPath: k.Data(), TrickplayPath: k.Trickplay(), InternalMetadataPath: k.Metadata(),
		TempPath: filepath.Join(k.Cache(), "temp"), Threads: enc.EncodingThreadCount, SubtitleTimeout: time.Duration(enc.SubtitleExtractionTimeoutMinutes) * time.Minute,
		ChapterImageResolution: server.ChapterImageResolution, ParallelImages: server.ParallelImageEncodingLimit, Log: log,
		Texts: probe.Texts{Default: texte("Default"), External: texte("External"), Forced: texte("Forced"), HearingImpaired: texte("HearingImpaired"), Original: texte("Original"),
			Undefined: texte("Undefined"), ChapterNameValue: texte("ChapterNameValue"), Language: localize.LanguageName},
	}, caps)
	a.later(pr.Close)

	anbieter, e := OnlineConfig(k.Paths)
	if e != nil {
		log.Warn("Einstellungen der Metadaten-Anbieter nicht lesbar, es gelten die Vorgaben", "fehler", e)
	}
	anbieter.CacheDir, anbieter.Logger = k.Cache(), log
	rsvg, _ := exec.LookPath("rsvg-convert") // fehlt es, zeichnet ffmpeg oder das Original wird ausgeliefert
	d := Deps{
		Config: k, Store: st, Net: netz, Bus: bus, Log: log, Probe: pr, Online: online.New(anbieter), Tasks: tasks.New(k.Paths, bus, log), Media: media.New(k, st),
		Images:  images.New(images.Config{CacheDir: filepath.Join(k.Cache(), "images"), FFmpeg: ffmpeg, RSVG: rsvg, Parallel: server.ParallelImageEncodingLimit, Logger: log}),
		Restart: o.Restart, Shutdown: o.Shutdown,
	}
	d.Library = library.New(library.Deps{Config: k, Store: st, Bus: bus, Probe: pr, Online: d.Online, Images: d.Images, Log: log})
	a.later(d.Library.Close)
	if d.Remote, err = remote.New(ctx, remote.Deps{Config: k, Store: st, Library: d.Library, Bus: bus, Log: log, ServerID: id, Version: Version, Name: func() string { return a.Name() }}); err != nil {
		return a, err
	}
	a.later(d.Remote.Close)
	a.later(d.Tasks.Close)
	if d.Stats, err = stats.New(ctx, k, st, bus, log); err != nil {
		return a, err
	}
	a.later(d.Stats.Close)
	port := k.Network().InternalHttpPort // ein geänderter Port gilt erst nach einem Neustart
	d.LiveTV = livetv.New(livetv.Deps{
		Config: k, Store: st, Bus: bus, Library: d.Library, Log: log, Version: Version, FFmpeg: ffmpeg, IsLocal: netz.IsLocal,
		Save: func(c *dto.LiveTvOptions) error {
			if err := k.Save("livetv", c); err != nil {
				return err
			}
			log.Info("Einstellungen gespeichert", "bereich", "livetv")
			bus.Publish(event.ConfigChanged{Key: "livetv"})
			return nil
		},
		Refresh: func() {
			if err := d.Tasks.Run("RefreshGuide"); err != nil {
				log.Warn("Das Programm wird nicht aktualisiert", "fehler", err)
			}
		},
		View: func(ctx context.Context) (*store.Item, error) { return a.liveView(ctx) },
		Probe: func(ctx context.Context, q *dto.MediaSourceInfo) (*probe.Info, error) {
			return pr.Probe(ctx, probe.Request{Source: q})
		},
		LocalURL:    func() string { return localURL(netz, port, k.Network()) },
		FFmpegSince: func(v ...int) bool { return caps != nil && caps.Version.AtLeast(v...) },
		InUse:       func(id string) bool { return d.Sessions.UsesLive(id) },
	})
	a.later(d.LiveTV.Close)
	d.Library.FetchWhen(d.LiveTV.Pictures())
	trakt, _ := filepath.Glob(filepath.Join(k.Program, "plugins", "Trakt_*"))
	d.Present = &present.Service{Config: k, Store: st, Media: d.Media, Library: d.Library, ServerID: id, Log: log, LiveTV: d.LiveTV, Trakt: len(trakt) > 0}
	d.Sessions = session.New(session.Deps{
		Config: k, Store: st, Bus: bus, ServerID: id, Log: log, Tasks: d.Tasks.List, UserDataDto: d.Present.UserData, MediaSource: d.playingSource,
		ItemDto: func(ctx context.Context, i *store.Item) (*dto.BaseItemDto, error) {
			return d.Present.Item(ctx, i, nil, present.Options{Fields: playingFields})
		},
		UserDto: func(u *store.User) *dto.UserDto { v := a.userDto(u, ""); return &v },
		InstantMix: func(ctx context.Context, i *store.Item, u *store.User) ([]*store.Item, error) {
			return a.mix(ctx, i, u)
		},
		CloseLiveStream: d.LiveTV.CloseStream, LiveStreamOpen: d.LiveTV.StreamOpen,
	})
	a.later(d.Sessions.Close)
	d.SyncPlay = d.Sessions.NewSyncPlay()
	if err = BuildAuth(&d); err != nil {
		return a, err
	}
	a.later(d.LDAP.Close)
	if ffmpeg != "" {
		if err = BuildTranscode(ctx, &d, ffmpeg); err != nil {
			return a, fmt.Errorf("Umwandlung: %w", err)
		}
		a.later(d.Transcode.Close)
	}
	if a.Server, err = New(d); err != nil {
		return a, err
	}
	d.Tasks.Add(slices.Concat(a.SystemTasks(), []tasks.Task{d.Library.PeopleTask()}, d.Library.MediaTasks(), a.authTasks(), d.Remote.Tasks())...)
	return a, nil
}

func (a *App) later(f func()) { a.close = append(a.close, f) }

// Start beginnt mit Aufgaben, Ordnerüberwachung und der Suche im Heimnetz.
func (a *App) Start(ctx context.Context) {
	a.Tasks.Start()
	a.Library.Watch()
	a.Stats.Start(a.streams)
	a.LiveTV.Start()
	go a.discovery(ctx)
}

// Close beendet alles in umgekehrter Reihenfolge.
func (a *App) Close() {
	for _, f := range slices.Backward(a.close) {
		f()
	}
	a.close = nil
}

// localURL ist die Adresse, unter der ffmpeg diesen Server erreicht (GetApiUrlForLocalAccess).
func localURL(n *network.Manager, port int, c *dto.NetworkConfiguration) string {
	host := "127.0.0.1"
	if l := n.Listen(); len(l) > 0 && !slices.ContainsFunc(l, func(a netip.Addr) bool { return a.IsUnspecified() || a.IsLoopback() }) {
		host = l[0].String()
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + network.BasePath(c)
}

// playingFields sind die Felder des laufenden Titels einer Sitzung (SessionManager.GetItemInfo).
var playingFields = func() (l []dto.ItemFields) {
	for _, n := range dto.ItemFields("").Values() {
		switch f := dto.ItemFields(n); f {
		case dto.ItemFieldsCanDelete, dto.ItemFieldsCanDownload, dto.ItemFieldsChildCount, dto.ItemFieldsCustomRating, dto.ItemFieldsDateLastMediaAdded, dto.ItemFieldsDateLastRefreshed,
			dto.ItemFieldsDateLastSaved, dto.ItemFieldsDisplayPreferencesId, dto.ItemFieldsEtag, dto.ItemFieldsItemCounts, dto.ItemFieldsMediaSourceCount, dto.ItemFieldsMediaStreams,
			dto.ItemFieldsMediaSources, dto.ItemFieldsPeople, dto.ItemFieldsPlayAccess, dto.ItemFieldsProductionLocations, dto.ItemFieldsRecursiveItemCount, dto.ItemFieldsRemoteTrailers,
			dto.ItemFieldsSeasonUserData, dto.ItemFieldsSettings, dto.ItemFieldsSortName, dto.ItemFieldsTags, dto.ItemFieldsRefreshState:
		default:
			l = append(l, f)
		}
	}
	return l
}()

// playingSource sucht die Fassung oder den Live-Stream, den eine Sitzung gerade abspielt.
func (d *Deps) playingSource(ctx context.Context, i *store.Item, mediaSourceID, liveStreamID string) (*dto.MediaSourceInfo, error) {
	if liveStreamID != "" {
		l := d.LiveTV.Stream(liveStreamID)
		if l == nil {
			return nil, nil
		}
		return dto.P(l.Source()), nil
	}
	l, err := d.Media.LocalSources(ctx, i, nil)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	n := 0
	if want, err := dto.ParseID(mediaSourceID); err == nil {
		n = max(0, slices.IndexFunc(l, func(q dto.MediaSourceInfo) bool { return q.Id == want.String() }))
	}
	return &l[n], nil
}
