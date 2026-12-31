package livetv

import (
	"cmp"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// ServiceName ist der Name des eingebauten Dienstes; er geht in alle Kennungen ein.
const ServiceName = "Emby"

// Channel ist ein Sender, wie ihn ein Tuner oder eine Programmquelle nennt (ChannelInfo). Die Namen gelten auch für die Datei
// „<Tuner>_channels“ im Zwischenspeicher, die das Original ebenfalls liest.
type Channel struct {
	Name           string `json:"Name,omitempty"`
	Number         string `json:"Number,omitempty"`
	ID             string `json:"Id,omitempty"`
	Path           string `json:"Path,omitempty"`
	TunerChannelID string `json:"TunerChannelId,omitempty"`
	TunerHostID    string `json:"TunerHostId,omitempty"`
	ChannelType    int    `json:"ChannelType"` // 0 = Fernsehen, 1 = Radio
	Group          string `json:"ChannelGroup,omitempty"`
	ImageURL       string `json:"ImageUrl,omitempty"`
	IsFavorite     *bool  `json:"IsFavorite,omitempty"`
	IsHD           *bool  `json:"IsHD,omitempty"`
	AudioCodec     string `json:"AudioCodec,omitempty"`
	VideoCodec     string `json:"VideoCodec,omitempty"`
}

// ohne führendes Hexadezimal, Unterstriche und „inf“, die ParseFloat nimmt, .NET aber nicht
var number = regexp.MustCompile(`^\s*[+-]?(?:\d[\d,]*\.?\d*|\.\d+)(?:[eE][+-]?\d+)?\s*$`)

func isNumber(s string) bool { return number.MatchString(s) }

func blank(s string) bool { return strings.TrimSpace(s) == "" }

func md5(s string) string { return dto.MD5ID(s).String() }

func isWeb(address string) bool {
	return len(address) >= 4 && strings.EqualFold(address[:4], "http")
}

// Host nennt von einer Adresse nur den Rechner, von einem Pfad nur den Dateinamen: Adressen von Tunern und Programmquellen enthalten oft
// Zugangsdaten und gehören deshalb weder ins Protokoll noch in Fehlermeldungen.
func Host(address string) string {
	if !strings.Contains(address, "://") {
		return filepath.Base(address)
	}
	u, err := url.Parse(address)
	if err != nil {
		return "?"
	}
	return cmp.Or(u.Host, "?")
}

func extension(address string) string {
	if u, err := url.Parse(address); err == nil && u.Scheme != "" {
		address = u.Path
	}
	return strings.ToLower(filepath.Ext(address))
}
