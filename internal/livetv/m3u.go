package livetv

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const (
	maxPlaylist = 128 << 20 // Bytes
	maxChannels = 100_000
	maxLine     = 256 << 10
)

var attribute = regexp.MustCompile(`(?i)([a-z0-9\-_]+)="([^"]+)"`)

// parseM3U liest die Sender einer Liste (M3uParser). prefix kommt vor die Prüfsumme der Adresse.
func parseM3U(r io.Reader, prefix, tuner string, log *slog.Logger) ([]Channel, error) {
	lr := &io.LimitedReader{R: r, N: maxPlaylist + 1}
	s := bufio.NewScanner(lr)
	s.Buffer(make([]byte, 0, 64<<10), maxLine)
	var l []Channel
	seen := map[string]bool{}
	info, skipped := "", 0
	for s.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(s.Text(), "\ufeff"))
		switch {
		case line == "" || hasPrefixFold(line, "#EXTM3U"):
		case hasPrefixFold(line, "#EXTINF:"):
			info = strings.TrimSpace(line[len("#EXTINF:"):])
		case info != "" && !strings.HasPrefix(line, "#"):
			if !playable(line) {
				skipped++
				info = ""
				continue
			}
			c := channelOf(info, line)
			c.ID, c.Path, c.TunerHostID, info = prefix+md5(line), line, tuner, ""
			if seen[c.ID] { // gleiche Adresse, gleicher Sender
				continue
			}
			if len(l) == maxChannels {
				return nil, fmt.Errorf("die Senderliste hat mehr als %d Einträge", maxChannels)
			}
			seen[c.ID] = true
			l = append(l, c)
		}
	}
	if err := s.Err(); err != nil {
		return nil, fmt.Errorf("Senderliste nicht lesbar: %w", err)
	}
	if lr.N <= 0 {
		return nil, errors.New("die Senderliste ist zu groß")
	}
	if skipped > 0 {
		log.Warn("Einträge der Senderliste ohne brauchbare Adresse übergangen", "anzahl", skipped)
	}
	return l, nil
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// playable lässt nur Adressen im Netz zu; eine Liste aus dem Netz darf nicht auf Dateien des Servers zeigen (IsValidChannelUrl).
func playable(address string) bool {
	u, err := url.Parse(address)
	return err == nil && slices.Contains([]string{"http", "https", "rtsp", "rtp", "udp"}, strings.ToLower(u.Scheme)) && (u.Host != "" || u.Opaque != "")
}

func channelOf(info, address string) Channel {
	attr := map[string]string{}
	for _, m := range attribute.FindAllStringSubmatch(info, 200) {
		attr[strings.ToLower(m[1])] = m[2]
	}
	rest := attribute.ReplaceAllString(info, "")
	c := Channel{Group: attr["group-title"], ImageURL: attr["tvg-logo"], TunerChannelID: attr["tvg-id"]}
	if _, ok := attr["tvg-logo"]; !ok {
		c.ImageURL = attr["logo"]
	}
	if blank(c.TunerChannelID) {
		c.TunerChannelID = attr["channel-id"]
	}
	// Nach dem letzten Komma steht der Name, bei SAT>IP mit der Nummer davor: „84. VOX Schweiz“, „84.0 - VOX Schweiz“
	name, prefix := "", ""
	if p := slices.DeleteFunc(strings.Split(rest, ","), func(t string) bool { return t == "" }); len(p) > 1 {
		name = strings.TrimSpace(p[len(p)-1])
		if n := strings.IndexByte(name, ' '); n > 0 {
			if prefix = strings.Trim(name[:n], " ."); isNumber(prefix) {
				name = strings.Trim(name[n+1:], " -")
			} else {
				prefix = ""
			}
		}
	}
	c.Number = channelNumber(attr, prefix, address)
	for _, v := range []string{name, attr["tvg-name"], attr["tvg-id"]} {
		if !blank(v) {
			c.Name = v
			break
		}
	}
	return c
}

func validNumber(s string) bool { return s != "-1" && s != "0" && isNumber(s) }

// channelNumber ist GetChannelNumber: tvg-chno, tvg-id, channel-id, die Zahl vor dem Namen, zuletzt der Dateiname der Adresse.
func channelNumber(attr map[string]string, beforeName, address string) string {
	n := ""
	if isNumber(attr["tvg-chno"]) {
		n = attr["tvg-chno"]
	}
	if !validNumber(n) {
		if id := attr["tvg-id"]; isNumber(id) {
			n = id
		} else if id != "" && isNumber(attr["channel-id"]) {
			n = attr["channel-id"]
		}
		if blank(n) {
			n = beforeName
		}
	}
	if validNumber(n) {
		return strings.TrimSpace(n)
	}
	n = address[strings.LastIndexByte(address, '/')+1:]
	if i := strings.LastIndexByte(n, '.'); i >= 0 {
		n = n[:i]
	}
	if validNumber(n) {
		return n
	}
	return ""
}
