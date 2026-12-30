package charset

// model zählt, wie gut die Buchstabenfolgen zu einer Sprache in einem Zeichensatz passen.
type model struct {
	charset            string
	orders, matrix     []byte
	frequent           int
	ratio              float32
	reversed           bool
	hebrew             *hebrew
	last               byte
	state              state
	seqs, total        int
	control, freqChars int
	counters           [4]int
}

func newSingleByte() *group {
	t := loadTables()
	var probers []prober
	heb := &hebrew{prev: ' ', before: ' '}
	for _, s := range t.SingleByte {
		if s.Charset == "" {
			probers = append(probers, heb)
			continue
		}
		lang := t.Languages[s.Language]
		m := &model{charset: s.Charset, orders: s.Orders, matrix: lang.Matrix, frequent: lang.Frequent, ratio: lang.Ratio, reversed: s.Reversed, last: 255}
		if s.Hebrew {
			m.hebrew = heb
			if s.Reversed {
				heb.visual = m
			} else {
				heb.logical = m
			}
		}
		probers = append(probers, m)
	}
	return newGroup(foreignWords, probers)
}

func (m *model) feed(b []byte) state {
	const illegal, control, symbol, enough = 255, 254, 250, 1024
	for _, c := range b {
		order := m.orders[c]
		if order < symbol {
			m.total++
		} else if order == illegal {
			m.state = notMe
			break
		} else if order == control {
			m.control++
		}
		if int(order) < m.frequent {
			m.freqChars++
			if int(m.last) < m.frequent {
				m.seqs++
				if m.reversed {
					m.counters[m.matrix[int(order)*m.frequent+int(m.last)]&3]++
				} else {
					m.counters[m.matrix[int(m.last)*m.frequent+int(order)]&3]++
				}
			}
		}
		m.last = order
	}
	if m.state == detecting && m.seqs > enough {
		if c := m.confidence(); c > 0.95 {
			m.state = found
		} else if c < 0.05 {
			m.state = notMe
		}
	}
	return m.state
}

func (m *model) confidence() float32 {
	if m.seqs == 0 {
		return 0.01
	}
	positive, probable, total := float32(m.counters[3]), float32(m.counters[2]), float32(m.total)
	r := positive / float32(m.seqs) / m.ratio
	r = r * (positive + probable/4) / total
	r = r * float32(m.total-m.control) / total
	r = r * float32(m.freqChars) / total
	return min(r, 0.99)
}

func (m *model) name() string {
	if m.hebrew != nil {
		return m.hebrew.name()
	}
	return m.charset
}

// hebrew entscheidet anhand der Endbuchstaben, ob der Text in Lese- oder in Anzeigerichtung gespeichert ist.
type hebrew struct {
	logical, visual           *model
	logicalScore, visualScore int
	prev, before              byte
}

func (h *hebrew) feed(b []byte) state {
	if h.logical.state == notMe && h.visual.state == notMe {
		return notMe
	}
	final := func(c byte) bool { return c == 0xEA || c == 0xED || c == 0xEF || c == 0xF3 || c == 0xF5 }
	nonFinal := func(c byte) bool { return c == 0xEB || c == 0xEE || c == 0xF0 || c == 0xF4 }
	for _, c := range b {
		if c == ' ' {
			if h.before != ' ' {
				if final(h.prev) {
					h.logicalScore++
				} else if nonFinal(h.prev) {
					h.visualScore++
				}
			}
		} else if h.before == ' ' && final(h.prev) {
			h.visualScore++
		}
		h.before, h.prev = h.prev, c
	}
	return detecting
}

func (h *hebrew) confidence() float32 { return 0 }

func (h *hebrew) name() string {
	const logical, visual = "windows-1255", "iso-8859-8"
	score, diff := h.logicalScore-h.visualScore, h.logical.confidence()-h.visual.confidence()
	switch {
	case score >= 5:
		return logical
	case score <= -5:
		return visual
	case diff > 0.01:
		return logical
	case diff < -0.01, score < 0:
		return visual
	}
	return logical
}

// latin1 ist der Rückfall auf windows-1252 anhand üblicher Buchstabenfolgen.
type latin1 struct {
	last  byte
	state state
	freq  [4]int
}

const latinOther = 1

func newLatin1() *latin1 { return &latin1{last: latinOther} }

// latinClass: 0 unbelegt, 1 sonstiges, 2/3 ASCII groß/klein, 4/5 Akzent groß (Vokal/übrige), 6/7 Akzent klein.
func latinClass(c byte) byte {
	switch {
	case c >= 'A' && c <= 'Z':
		return 2
	case c >= 'a' && c <= 'z':
		return 3
	case c == 0x81 || c == 0x8D || c == 0x8F || c == 0x90 || c == 0x9D:
		return 0
	case c == 0x8A || c == 0x8C || c == 0x8E || c == 0x9F:
		return 5
	case c == 0x83 || c == 0x9A || c == 0x9C || c == 0x9E:
		return 7
	case c < 0xC0 || c == 0xD7 || c == 0xF7:
		return latinOther
	}
	small := (c - 0xC0) / 0x20 * 2
	switch c & 0x1F {
	case 0x06, 0x07, 0x10, 0x11, 0x1D, 0x1E, 0x1F:
		return 5 + small
	}
	return 4 + small
}

var latinModel = [64]byte{
	0, 0, 0, 0, 0, 0, 0, 0,
	0, 3, 3, 3, 3, 3, 3, 3,
	0, 3, 3, 3, 3, 3, 3, 3,
	0, 3, 3, 3, 1, 1, 3, 3,
	0, 3, 3, 3, 1, 2, 1, 2,
	0, 3, 3, 3, 3, 3, 3, 3,
	0, 3, 1, 3, 1, 1, 1, 3,
	0, 3, 1, 3, 1, 1, 3, 3,
}

func (l *latin1) feed(b []byte) state {
	for _, c := range words(b) {
		class := latinClass(c)
		freq := latinModel[l.last*8+class]
		if freq == 0 {
			l.state = notMe
			break
		}
		l.freq[freq]++
		l.last = class
	}
	return l.state
}

func (l *latin1) confidence() float32 {
	total := float32(l.freq[1] + l.freq[2] + l.freq[3])
	if l.state == notMe {
		return 0.01
	}
	if total == 0 {
		return 0
	}
	return max(0, float32(l.freq[3])/total-float32(l.freq[1])*20/total) * 0.5
}

func (l *latin1) name() string { return "windows-1252" }
