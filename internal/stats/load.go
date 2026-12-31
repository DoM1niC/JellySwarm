package stats

import (
	"bytes"
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

const (
	loadEvery = 10 * time.Second
	loadKeep  = 6 * 60 * 3 // drei Stunden
	pageSize  = 4096
	tickRate  = 100 // USER_HZ, unter Linux fest
)

// Sample ist ein Messwert. Was das System nicht verrät, ist 0.
type Sample struct {
	Date                       dto.Time
	Cpu, OwnCpu                float64 // Prozent aller Kerne: der ganze Rechner und dieser Server ohne ffmpeg
	Memory, MemoryTotal, Own   int64
	NetIn, NetOut              int64 // Bytes je Sekunde
	Streams, Transcodes        int
	total, idle, own, inn, out uint64
}

// Load misst die Auslastung des Rechners.
type Load struct {
	mu sync.Mutex
	l  []Sample
}

// Samples liefert die Messwerte der letzten Stunden, ältester zuerst.
func (l *Load) Samples() dto.List[Sample] {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append(dto.List[Sample]{}, l.l...)
}

func (l *Load) run(ctx context.Context, streams func() (all, transcoding int)) {
	var last Sample
	for t := time.NewTicker(loadEvery); ; {
		rescue.Do(nil, "Messen der Auslastung", func() {
			x := measure()
			if streams != nil {
				x.Streams, x.Transcodes = streams()
			}
			if !last.Date.IsZero() {
				x.since(&last)
				l.mu.Lock()
				if l.l = append(l.l, x); len(l.l) > loadKeep {
					l.l = append([]Sample{}, l.l[len(l.l)-loadKeep:]...)
				}
				l.mu.Unlock()
			}
			last = x
		})
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

func (x *Sample) since(last *Sample) {
	if x.total > last.total && x.idle >= last.idle {
		all := float64(x.total - last.total)
		x.Cpu = 100 * (all - float64(x.idle-last.idle)) / all
	}
	seconds := x.Date.Sub(last.Date.Time).Seconds()
	if seconds <= 0 {
		return
	}
	if x.own >= last.own {
		x.OwnCpu = min(100, 100*float64(x.own-last.own)/tickRate/seconds/float64(runtime.NumCPU()))
	}
	if x.inn >= last.inn && x.out >= last.out {
		x.NetIn, x.NetOut = int64(float64(x.inn-last.inn)/seconds), int64(float64(x.out-last.out)/seconds)
	}
}

func measure() Sample {
	x := Sample{Date: dto.Now()}
	read := func(f string) []byte { b, _ := os.ReadFile(f); return b }
	x.total, x.idle = cpuTimes(read("/proc/stat"))
	x.MemoryTotal, x.Memory = memory(read("/proc/meminfo"))
	x.inn, x.out = traffic(read("/proc/net/dev"))
	// Der Name des Programms steht in Klammern und darf Leerzeichen enthalten.
	if b := read("/proc/self/stat"); len(b) > 0 {
		if f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:])); len(f) > 21 {
			x.own = number(f[11]) + number(f[12])
			x.Own = int64(number(f[21])) * pageSize
		}
	}
	return x
}

func number(t string) uint64 { n, _ := strconv.ParseUint(t, 10, 64); return n }

func cpuTimes(b []byte) (total, idle uint64) {
	line, _, _ := strings.Cut(string(b), "\n")
	for n, t := range strings.Fields(line) {
		if n == 0 || n > 8 { // Gastzeiten stecken schon in user und nice
			continue
		}
		v := number(t)
		if total += v; n == 4 || n == 5 {
			idle += v
		}
	}
	return total, idle
}

func memory(b []byte) (total, used int64) {
	var free int64
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			total = int64(number(f[1])) * 1024
		case "MemAvailable:":
			free = int64(number(f[1])) * 1024
		}
	}
	return total, max(0, total-free)
}

// traffic zählt echte Anschlüsse; Brücken und virtuelle Gegenstücke von Containern zählten denselben Verkehr noch einmal.
func traffic(b []byte) (in, out uint64) {
	for line := range strings.Lines(string(b)) {
		name, rest, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if f := strings.Fields(rest); ok && len(f) >= 9 && !virtual(name) {
			in += number(f[0])
			out += number(f[8])
		}
	}
	return in, out
}

func virtual(name string) bool {
	for _, p := range []string{"lo", "veth", "br-", "docker", "virbr", "vnet", "tap", "tun", "wg", "bond", "ifb"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return strings.Contains(name, ".") // VLAN über einem Anschluss, der schon zählt
}
