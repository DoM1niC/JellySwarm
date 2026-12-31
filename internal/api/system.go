package api

import (
	"context"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/localize"
)

// system ist die Verwaltungsseite der API: Einstellungen, Protokolle, Aufgaben, Plugins, Sicherungen, Live-TV.
type system struct {
	*Server
	pending atomic.Bool // Änderungen wirken erst nach einem Neustart
	closing atomic.Bool
	started dto.NetworkConfiguration // Netzwerkeinstellungen beim Start
	catalog catalog
	plugins sync.Mutex // schützt die XML-Dateien der eingebauten Plugins
	backup  sync.Mutex // höchstens eine Sicherung zur gleichen Zeit
	uploads uploads
}

func (s *Server) registerSystem() {
	y := &system{Server: s, started: *s.Config.Network()}
	for op, h := range map[string]Handler{
		"GetSystemInfo": y.info, "GetPublicSystemInfo": y.publicInfo, "GetSystemStorage": y.storage, "GetEndpointInfo": y.endpoint,
		"GetPingSystem": y.ping, "PostPingSystem": y.ping, "GetUtcTime": y.utcTime,
		"RestartApplication": y.restart, "ShutdownApplication": y.shutdown,
		"GetServerLogs": y.logs, "GetLogFile": y.logFile, "LogFile": y.clientLog, "GetLogEntries": y.activity,

		"GetConfiguration": y.configuration, "UpdateConfiguration": y.setConfiguration,
		"GetNamedConfiguration": y.namedConfiguration, "UpdateNamedConfiguration": y.setNamedConfiguration,
		"GetDefaultMetadataOptions": y.metadataOptions,
		"GetBrandingOptions":        y.branding, "UpdateBrandingConfiguration": y.setBranding, "GetBrandingCss": y.css, "GetBrandingCss_2": y.css,

		"GetDrives": y.drives, "GetDirectoryContents": y.directory, "GetParentPath": y.parentPath, "ValidatePath": y.validatePath,
		"GetDefaultDirectoryBrowser": func(c *Ctx) error { return c.JSON(dto.DefaultDirectoryBrowserInfoDto{}) },

		"GetCultures":            func(c *Ctx) error { return c.JSON(localize.CulturesByName()) },
		"GetCountries":           func(c *Ctx) error { return c.JSON(localize.Countries()) },
		"GetLocalizationOptions": func(c *Ctx) error { return c.JSON(localize.Options()) },
		"GetParentalRatings": func(c *Ctx) error {
			return c.JSON(localize.ParentalRatings(y.Config.Server().MetadataCountryCode))
		},

		"GetTasks": y.taskList, "GetTask": y.task, "StartTask": y.startTask, "StopTask": y.stopTask, "UpdateTask": y.setTriggers,
	} {
		s.on(op, h)
	}
	y.registerPlugins()
	s.registerLiveTV()
	y.registerBackup()
}

// unsupported meldet eine Funktion, die dieser Server bewusst nicht hat. Anders als bei Fehlern erfährt der Client den Grund.
func unsupported(text string) Handler {
	return func(c *Ctx) error { return c.JSONStatus(http.StatusNotImplemented, text) }
}

// productName prüfen viele Clients.
const productName = "Jellyfin Server"

// publicInfo und systemInfo schreiben im Gegensatz zu den erzeugten Typen auch leere Texte aus; manche Clients erwarten die Felder.
type publicInfo struct {
	LocalAddress           string
	ServerName             string
	Version                string
	ProductName            string
	OperatingSystem        string
	Id                     string
	StartupWizardCompleted bool
}

type systemInfo struct {
	OperatingSystemDisplayName string
	HasPendingRestart          bool
	IsShuttingDown             bool
	SupportsLibraryMonitor     bool
	WebSocketPortNumber        int
	CompletedInstallations     dto.List[dto.InstallationInfo]
	CanSelfRestart             bool
	CanLaunchWebBrowser        bool
	ProgramDataPath            string
	WebPath                    string
	ItemsByNamePath            string
	CachePath                  string
	LogPath                    string
	InternalMetadataPath       string
	TranscodingTempPath        string
	CastReceiverApplications   dto.List[dto.CastReceiverApplication]
	HasUpdateAvailable         bool
	EncoderLocation            string
	SystemArchitecture         string
	LocalAddress               string
	ServerName                 string
	Version                    string
	ProductName                string
	OperatingSystem            string
	Id                         string
	StartupWizardCompleted     bool
}

func (y *system) publicInfo(c *Ctx) error {
	return c.JSON(publicInfo{LocalAddress: y.Net.APIURL(c.Client), ServerName: y.Name(), Version: Version, ProductName: productName, Id: y.ID,
		StartupWizardCompleted: y.Config.Server().IsStartupWizardCompleted})
}

func (y *system) info(c *Ctx) error {
	k := y.Config
	arch, ok := map[string]string{"amd64": "X64", "arm64": "Arm64", "arm": "Arm", "386": "X86"}[runtime.GOARCH]
	if !ok {
		arch = runtime.GOARCH
	}
	return c.JSON(systemInfo{
		HasPendingRestart: y.pending.Load(), IsShuttingDown: y.closing.Load(), SupportsLibraryMonitor: true, WebSocketPortNumber: k.Network().InternalHttpPort,
		CanSelfRestart: true, ProgramDataPath: k.Program, WebPath: k.Web, ItemsByNamePath: k.Metadata(), CachePath: k.Cache(), LogPath: k.Log,
		InternalMetadataPath: k.Metadata(), TranscodingTempPath: k.Transcodes(), CastReceiverApplications: k.Server().CastReceiverApplications,
		EncoderLocation: "System", SystemArchitecture: arch, LocalAddress: y.Net.APIURL(c.Client), ServerName: y.Name(), Version: Version,
		ProductName: productName, Id: y.ID, StartupWizardCompleted: k.Server().IsStartupWizardCompleted,
	})
}

func (y *system) ping(c *Ctx) error { return c.JSON(productName) }

func (y *system) endpoint(c *Ctx) error {
	a, ok := c.R.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr) // HttpContext.IsLocal: Der Client ist derselbe Rechner.
	lokal := ok && a.AddrPort().Addr().Unmap() == c.Client.IP.Unmap()
	return c.JSON(dto.EndPointInfo{IsLocal: lokal, IsInNetwork: y.Net.IsLocal(c.Client.IP)})
}

func (y *system) utcTime(c *Ctx) error {
	return c.JSON(dto.UtcTimeResponse{RequestReceptionTime: dto.At(c.start), ResponseTransmissionTime: dto.Now()})
}

// needRestart merkt vor, dass eine Änderung erst nach einem Neustart wirkt, und sagt es den Clients (NotifyPendingRestart).
func (y *system) needRestart() {
	if y.pending.Swap(true) {
		return
	}
	y.Log.Info("Der Server muss neu gestartet werden, damit eine Änderung wirkt")
	y.broadcast(dto.SessionMessageTypeRestartRequired)
}

func (y *system) broadcast(t dto.SessionMessageType) {
	if y.Sessions == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	y.Sessions.Broadcast(ctx, t, "")
}

func (y *system) restart(c *Ctx) error {
	return y.stop(c, y.Restart, dto.SessionMessageTypeServerRestarting)
}
func (y *system) shutdown(c *Ctx) error {
	return y.stop(c, y.Shutdown, dto.SessionMessageTypeServerShuttingDown)
}

func (y *system) stop(c *Ctx, f func(), t dto.SessionMessageType) error {
	if f == nil {
		return unsupported("Neustart und Beenden sind hier nicht möglich")(c)
	}
	y.stopLater(f, t, 100*time.Millisecond)
	return c.NoContent()
}

// stopLater beendet erst nach einer kurzen Wartezeit, damit die Antwort noch ankommt.
func (y *system) stopLater(f func(), t dto.SessionMessageType, d time.Duration) {
	if y.closing.Swap(true) {
		return
	}
	time.AfterFunc(d, func() {
		y.broadcast(t)
		f()
	})
}

// save speichert Einstellungen und meldet die Änderung.
func (y *system) save(key string, v any) error {
	if n, ok := v.(*dto.NetworkConfiguration); ok {
		if p := strings.TrimSpace(n.CertificatePath); p != "" && p != y.started.CertificatePath {
			if _, err := os.Stat(p); err != nil {
				return err
			}
		}
	}
	if err := y.Config.Save(key, v); err != nil {
		return err
	}
	key = strings.ToLower(key)
	y.Log.Info("Einstellungen gespeichert", "bereich", key)
	y.Bus.Publish(event.ConfigChanged{Key: key})
	if key == "network" {
		n, a := y.Config.Network(), &y.started
		if n.InternalHttpPort != a.InternalHttpPort || n.InternalHttpsPort != a.InternalHttpsPort || n.EnableHttps != a.EnableHttps || n.CertificatePath != a.CertificatePath ||
			n.CertificatePassword != a.CertificatePassword {
			y.needRestart()
		}
	}
	return nil
}

// language ist die Sprache der Antwort: Abfrage (culture, ui-culture), dann Accept-Language, sonst die des Servers.
func (y *system) language(c *Ctx) string {
	wunsch := []string{c.Str("ui-culture"), c.Str("culture")}
	if t := localize.Negotiate(append(wunsch, acceptLanguage(c.R.Header.Get("Accept-Language"))...)...); t != "" {
		return t
	}
	return y.Config.Server().UICulture
}
