// Der Server: liest Aufruf und Umgebung wie Jellyfin, öffnet Einstellungen und Datenbank und nimmt Verbindungen an.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/api"
	"git.3dns.eu/3DNS/instant-server/internal/config"
)

type options struct {
	data, config, cache, log, web, app, ffmpeg, published, restore string
	noWeb                                                          bool
}

func main() {
	for name, v := range ownNames(os.Environ()) {
		os.Setenv(name, v)
	}
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	o, err := parse(os.Args[1:], os.LookupEnv)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	again, err := run(o)
	if err != nil {
		slog.Error("Der Server wurde beendet", "fehler", err)
		os.Exit(1)
	}
	if again { // gleicher Prozess, frisches Programm: So gelten alle Einstellungen neu, auch unter Docker und systemd
		exe, err := os.Executable()
		if err == nil {
			err = syscall.Exec(exe, withoutRestore(os.Args), os.Environ())
		}
		slog.Error("Neustart gescheitert", "fehler", err)
		os.Exit(1)
	}
}

// ownNames übersetzt JELLYSWARM_…: Jede Variable des Originals (JELLYFIN_…) und jede eigene (INSTANT_…) gilt auch unter diesem Namen, und der geht vor.
func ownNames(environ []string) map[string]string {
	m := map[string]string{}
	for _, e := range environ {
		name, v, _ := strings.Cut(e, "=")
		switch rest, ok := strings.CutPrefix(name, "JELLYSWARM_"); {
		case !ok:
		case slices.Contains([]string{"APP_DIR", "DATABASE_URL", "LOG_LEVEL", "SLOW_QUERY"}, rest):
			m["INSTANT_"+rest] = v
		default:
			m["JELLYFIN_"+rest] = v
		}
	}
	return m
}

// parse liest die Angaben wie StartupOptions und CreateApplicationPaths: Aufruf vor Umgebung vor Vorgabe.
func parse(args []string, env func(string) (string, bool)) (o options, err error) {
	f := flag.NewFlagSet("jellyswarm", flag.ContinueOnError)
	str := func(p *string, usage string, names ...string) {
		for _, n := range names {
			f.StringVar(p, n, "", usage)
		}
	}
	str(&o.data, "Ordner für Datenbank und Metadaten (JELLYFIN_DATA_DIR)", "datadir", "d")
	str(&o.config, "Ordner für Einstellungen (JELLYFIN_CONFIG_DIR)", "configdir", "c")
	str(&o.cache, "Ordner für Zwischenspeicher (JELLYFIN_CACHE_DIR)", "cachedir", "C")
	str(&o.log, "Ordner für Protokolle (JELLYFIN_LOG_DIR)", "logdir", "l")
	str(&o.web, "Ordner der Web-Oberfläche (JELLYFIN_WEB_DIR)", "webdir", "w")
	str(&o.app, "Ordner der eigenen Oberfläche unter /app (INSTANT_APP_DIR)", "appdir")
	str(&o.ffmpeg, "ffmpeg (JELLYFIN_FFMPEG)", "ffmpeg")
	str(&o.published, "Adresse, die Clients genannt wird (JELLYFIN_PublishedServerUrl)", "published-server-url")
	str(&o.restore, "Sicherung vor dem Start einspielen", "restore-archive")
	f.BoolVar(&o.noWeb, "nowebclient", false, "ohne Web-Oberfläche")
	// ohne Bedeutung, aber in vielen Startskripten
	f.Bool("service", false, "")
	f.Bool("nonetchange", false, "")
	f.String("package-name", "", "")
	if err := f.Parse(args); err != nil {
		return o, err
	}
	if f.NArg() > 0 {
		return o, fmt.Errorf("unbekannte Angabe %q", f.Arg(0))
	}
	given := map[string]bool{}
	f.Visit(func(f *flag.Flag) { given[f.Name] = true })

	get := func(name string) string { v, _ := env(name); return v }
	home := get("HOME")
	explicit := given["datadir"] || given["d"]
	o.data = cmp.Or(o.data, get("JELLYFIN_DATA_DIR"), filepath.Join(cmp.Or(get("XDG_DATA_HOME"), filepath.Join(home, ".local", "share")), "jellyfin"))
	if o.config = cmp.Or(o.config, get("JELLYFIN_CONFIG_DIR")); o.config == "" {
		o.config = filepath.Join(o.data, "config")
		if _, err := os.Stat(o.config); err != nil && !explicit {
			o.config = filepath.Join(cmp.Or(get("XDG_CONFIG_HOME"), filepath.Join(home, ".config")), "jellyfin")
		}
	}
	cache := get("XDG_CACHE_HOME")
	if !filepath.IsAbs(cache) {
		cache = filepath.Join(home, ".cache")
	}
	o.cache = cmp.Or(o.cache, get("JELLYFIN_CACHE_DIR"), filepath.Join(cache, "jellyfin"))
	o.log = cmp.Or(o.log, get("JELLYFIN_LOG_DIR"), filepath.Join(o.data, "log"))
	if o.web = cmp.Or(o.web, get("JELLYFIN_WEB_DIR")); o.web == "" {
		exe, err := os.Executable()
		if err != nil {
			return o, err
		}
		o.web = filepath.Join(filepath.Dir(exe), "jellyfin-web")
	}
	o.app = cmp.Or(o.app, get("INSTANT_APP_DIR"))
	o.ffmpeg = cmp.Or(o.ffmpeg, get("JELLYFIN_FFMPEG"))
	o.published = cmp.Or(o.published, get("JELLYFIN_PublishedServerUrl"))
	if v, ok := env("JELLYFIN_hostwebclient"); ok && strings.EqualFold(v, "false") {
		o.noWeb = true
	}
	return o, nil
}

// appDir ist der Ordner der eigenen Oberfläche; ohne Angabe liegt sie neben dem Programm.
func appDir(dir string) string {
	if dir != "" {
		return dir
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), "jellyswarm-web")
}

// withoutRestore: Eine Sicherung wird nur einmal eingespielt, nicht bei jedem Neustart.
func withoutRestore(args []string) (l []string) {
	for n := 0; n < len(args); n++ {
		switch a := strings.TrimPrefix(args[n], "-"); {
		case a == "-restore-archive" || a == "restore-archive":
			n++
		case strings.HasPrefix(a, "-restore-archive=") || strings.HasPrefix(a, "restore-archive="):
		default:
			l = append(l, args[n])
		}
	}
	return l
}

// run läuft bis zum Ende des Servers; again verlangt einen Neustart.
func run(o options) (again bool, err error) {
	start := time.Now()
	paths, err := config.NewPaths(o.data, o.config, o.cache, o.log, o.web, o.ffmpeg)
	if err != nil {
		return false, err
	}
	paths.App = appDir(o.app)
	if o.noWeb {
		paths.Web, paths.App = "", ""
	}
	out := newLog(o.log)
	defer out.Close()
	level := slog.LevelInfo
	_ = level.UnmarshalText([]byte(os.Getenv("INSTANT_LOG_LEVEL")))
	log := slog.New(&handler{out: out, level: level})
	slog.SetDefault(log)
	log.Info("Instant Server startet", "version", api.Version, "daten", o.data, "einstellungen", o.config, "zwischenspeicher", o.cache, "protokolle", o.log, "oberfläche", paths.Web, "app", paths.App)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, quit := context.WithCancel(ctx)
	defer quit()

	database := os.Getenv("INSTANT_DATABASE_URL")
	dsn := cmp.Or(database, filepath.Join(paths.Data(), "jellyfin.db"))
	if o.restore != "" {
		if err := api.RestoreBackup(ctx, paths, dsn, o.restore, log); err != nil {
			return false, fmt.Errorf("Sicherung nicht eingespielt: %w", err)
		}
		log.Warn("Sicherung eingespielt", "datei", o.restore)
	} else if _, err := api.RestorePending(ctx, paths, dsn, log); err != nil {
		log.Error("Sicherung nicht eingespielt, es gilt der alte Stand", "fehler", err)
	}
	if paths, err = config.NewPaths(o.data, o.config, o.cache, o.log, o.web, o.ffmpeg); err != nil { // eine Sicherung bringt auch Einstellungen mit
		return false, err
	}
	paths.App = appDir(o.app)
	if o.noWeb {
		paths.Web, paths.App = "", ""
	}
	restart := make(chan struct{}, 1)
	app, err := api.Build(ctx, api.Options{Paths: paths, Database: database, PublishedURL: o.published, Log: log, Shutdown: quit, Restart: func() {
		select {
		case restart <- struct{}{}:
		default:
		}
		quit()
	}})
	if err != nil {
		return false, err
	}
	defer app.Close()

	servers, failed, err := listen(app, log)
	if err != nil {
		return false, err
	}
	app.Start(ctx)
	log.Info("Der Server ist bereit", "dauer", time.Since(start).Round(time.Millisecond))

	select {
	case <-ctx.Done():
	case err = <-failed:
	}
	stop() // ein zweites Strg+C bricht sofort ab
	log.Info("Der Server wird beendet")
	quiet, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, s := range servers {
		if s.Shutdown(quiet) != nil {
			s.Close() // laufende Streams enden hier
		}
	}
	select {
	case <-restart:
		again = true
	default:
	}
	return again, err
}

// healthcheck fragt den laufenden Server, für HEALTHCHECK im Abbild.
func healthcheck() int {
	url := cmp.Or(os.Getenv("HEALTHCHECK_URL"), "http://localhost:"+strconv.Itoa(port())+"/health")
	c := http.Client{Timeout: 20 * time.Second}
	r, err := c.Get(url)
	if err != nil {
		var e net.Error
		if errors.As(err, &e) && e.Timeout() {
			fmt.Println("keine Antwort")
		} else {
			fmt.Println(err)
		}
		return 1
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		fmt.Println(r.Status)
		return 1
	}
	return 0
}

func port() int {
	o, err := parse(nil, os.LookupEnv)
	if err == nil {
		if n := config.ReadNetwork(o.config).InternalHttpPort; n > 0 {
			return n
		}
	}
	return 8096
}
