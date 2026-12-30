package charset

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"sync"
)

type state int

const (
	detecting state = iota
	found
	notMe
)

type prober interface {
	feed([]byte) state
	confidence() float32
	name() string
}

//go:embed tables.json.gz
var tablesFile []byte

type tables struct {
	Languages map[string]*struct {
		Matrix   []byte
		Frequent int
		Ratio    float32
	}
	SingleByte []struct {
		Charset, Language string
		Orders            []byte
		Hebrew, Reversed  bool
	}
	Machines map[string]*struct {
		Classes, States, Lengths []byte
		Factor                   int
	}
	Distributions map[string]*struct {
		Ratio    float32
		Frequent []byte // 1 = gehört zu den 512 häufigsten Zeichen
	}
	Kana []byte // 83×83
}

var loadTables = sync.OnceValue(func() *tables {
	t := &tables{}
	r, err := gzip.NewReader(bytes.NewReader(tablesFile))
	if err == nil {
		err = json.NewDecoder(r).Decode(t)
	}
	if err != nil {
		panic("charset: eingebettete Tabellen sind defekt: " + err.Error())
	}
	return t
})

// group fragt mehrere Erkenner und nimmt den sichersten.
type group struct {
	filter  func([]byte) []byte
	probers []prober
	active  []bool
	left    int
	best    int
	state   state
}

func newGroup(filter func([]byte) []byte, probers []prober) *group {
	g := &group{filter: filter, probers: probers, active: make([]bool, len(probers)), left: len(probers), best: -1}
	for i := range g.active {
		g.active[i] = true
	}
	return g
}

func (g *group) feed(b []byte) state {
	if b = g.filter(b); len(b) == 0 {
		return g.state
	}
	for i, p := range g.probers {
		if !g.active[i] {
			continue
		}
		switch p.feed(b) {
		case found:
			g.best, g.state = i, found
			return g.state
		case notMe:
			g.active[i] = false
			if g.left--; g.left <= 0 {
				g.state = notMe
				return g.state
			}
		}
	}
	return g.state
}

func (g *group) confidence() float32 {
	switch g.state {
	case found:
		return 0.99
	case notMe:
		return 0.01
	}
	var best float32
	for i, p := range g.probers {
		if g.active[i] {
			if c := p.confidence(); best < c {
				best, g.best = c, i
			}
		}
	}
	return best
}

func (g *group) name() string {
	if g.best < 0 {
		g.confidence()
	}
	return g.probers[max(g.best, 0)].name()
}

// highBytes lässt nur Bytes über 127 und jeweils das folgende Zeichen übrig.
func highBytes(b []byte) []byte {
	out := make([]byte, 0, len(b))
	keep := true
	for _, c := range b {
		if high := c&0x80 != 0; high || keep {
			out = append(out, c)
			keep = high
		}
	}
	return out
}

func isLetter(c byte) bool { return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }

// foreignWords lässt nur Wörter übrig, in denen Zeichen über 127 vorkommen.
func foreignWords(b []byte) []byte {
	out := make([]byte, 0, len(b))
	high, start := false, 0
	for i, c := range b {
		if c&0x80 != 0 {
			high = true
		} else if !isLetter(c) {
			if high && i > start {
				out = append(append(out, b[start:i]...), ' ')
				high = false
			}
			start = i + 1
		}
	}
	if high && len(b) > start {
		out = append(out, b[start:]...)
	}
	return out
}

// words lässt alle Wörter außerhalb von Auszeichnungen übrig.
func words(b []byte) []byte {
	out := make([]byte, 0, len(b))
	tag, start := false, 0
	for i, c := range b {
		switch c {
		case '>':
			tag = false
		case '<':
			tag = true
		}
		if c&0x80 == 0 && !isLetter(c) {
			if i > start && !tag {
				out = append(append(out, b[start:i]...), ' ')
			}
			start = i + 1
		}
	}
	if !tag && len(b) > start {
		out = append(out, b[start:]...)
	}
	return out
}
