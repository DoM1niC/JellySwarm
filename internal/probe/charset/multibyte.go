package charset

// machine prüft, ob die Bytefolge in einem Mehrbyte-Zeichensatz gültig ist.
type machine struct {
	charset                  string
	classes, states, lengths []byte
	factor                   int
	state                    int
	length                   int // Länge des laufenden Zeichens
}

const (
	machineStart = 0
	machineError = 1
	machineFound = 2
)

func newMachine(name string) *machine {
	m := loadTables().Machines[name]
	return &machine{charset: name, classes: m.Classes, states: m.States, lengths: m.Lengths, factor: m.Factor}
}

func (m *machine) next(b byte) int {
	class := int(m.classes[b])
	if m.state == machineStart {
		m.length = int(m.lengths[class])
	}
	m.state = int(m.states[m.state*m.factor+class])
	return m.state
}

// multiByte erkennt einen Zeichensatz an gültigen Folgen und an der Häufigkeit der Zeichen.
type multiByte struct {
	*machine
	order    func(a, b byte) int // Platz des Zeichens in der Häufigkeitstabelle
	frequent []byte
	ratio    float32
	kana     *kana
	last     byte
	status   state
	freq     int
	total    int
}

func newMultiByte() *group {
	dist := func(charset, table string, order func(a, b byte) int) *multiByte {
		d := loadTables().Distributions[table]
		return &multiByte{machine: newMachine(charset), order: order, frequent: d.Frequent, ratio: d.Ratio}
	}
	rows := func(first byte, from byte) func(a, b byte) int {
		return func(a, b byte) int {
			if a < from {
				return -1
			}
			return 94*(int(a)-int(first)) + int(b) - 0xA1
		}
	}
	sjis := dist("shift-jis", "shift-jis", func(a, b byte) int {
		var order int
		switch {
		case a >= 0x81 && a <= 0x9F:
			order = 188 * (int(a) - 0x81)
		case a >= 0xE0 && a <= 0xEF:
			order = 188 * (int(a) - 0xE0 + 31)
		default:
			return -1
		}
		if b > 0x7F {
			order--
		}
		return order + int(b) - 0x40
	})
	sjis.kana = newKana(0x82, 0x9F)
	eucjp := dist("euc-jp", "shift-jis", rows(0xA1, 0xA0))
	eucjp.kana = newKana(0xA4, 0xA1)
	return newGroup(highBytes, []prober{
		&utf8Prober{machine: newMachine("utf-8")},
		sjis,
		eucjp,
		dist("gb18030", "gb18030", func(a, b byte) int {
			if a < 0xB0 || b < 0xA1 {
				return -1
			}
			return 94*(int(a)-0xB0) + int(b) - 0xA1
		}),
		dist("euc-kr", "euc-kr", rows(0xB0, 0xB0)),
		dist("cp949", "euc-kr", rows(0xB0, 0xB0)),
		dist("big5", "big5", func(a, b byte) int {
			switch {
			case a < 0xA4:
				return -1
			case b >= 0xA1:
				return 157*(int(a)-0xA4) + int(b) - 0xA1 + 63
			}
			return 157*(int(a)-0xA4) + int(b) - 0x40
		}),
		dist("euc-tw", "euc-tw", rows(0xC4, 0xC4)),
	})
}

func (m *multiByte) feed(b []byte) state {
	prev := m.last
	for _, c := range b {
		switch m.next(c) {
		case machineError:
			m.status = notMe
		case machineFound:
			m.status = found
		case machineStart:
			order, two := -1, m.length == 2
			if two {
				order = m.order(prev, c)
			}
			if m.kana != nil {
				m.kana.add(prev, c, two)
			}
			if order >= 0 {
				m.total++
				if order < len(m.frequent) && m.frequent[order] == 1 {
					m.freq++
				}
			}
		}
		if m.status != detecting {
			break
		}
		prev = c
	}
	m.last = b[len(b)-1]
	if m.status == detecting {
		enough := m.total > 1024
		if m.kana != nil {
			enough = m.kana.total > 100
		}
		if enough && m.confidence() > 0.95 {
			m.status = found
		}
	}
	return m.status
}

func (m *multiByte) confidence() float32 {
	c := float32(0.01)
	if m.freq > 4 {
		c = 0.99
		if m.total != m.freq {
			c = min(c, float32(m.freq)/(float32(m.total-m.freq)*m.ratio))
		}
	}
	if m.kana != nil {
		c = max(c, m.kana.confidence())
	}
	return c
}

func (m *multiByte) name() string { return m.charset }

// kana bewertet die Abfolge von Hiragana-Zeichen.
type kana struct {
	lead, first byte
	last, total int
	samples     [6]int
}

func newKana(lead, first byte) *kana { return &kana{lead: lead, first: first, last: -1} }

func (k *kana) add(a, b byte, two bool) {
	if k.total > 1000 {
		return
	}
	order := -1
	if two && a == k.lead && b >= k.first && b <= k.first+82 {
		order = int(b - k.first)
	}
	if order >= 0 && k.last >= 0 {
		k.total++
		k.samples[loadTables().Kana[k.last*83+order]%6]++
	}
	k.last = order
}

func (k *kana) confidence() float32 {
	if k.total <= 4 {
		return -1
	}
	return float32(k.total-k.samples[0]) / float32(k.total)
}

type utf8Prober struct {
	*machine
	chars  int
	status state
}

func (u *utf8Prober) feed(b []byte) state {
	for _, c := range b {
		switch u.next(c) {
		case machineError:
			u.status = notMe
			return u.status
		case machineFound:
			u.status = found
			return u.status
		case machineStart:
			if u.length >= 2 {
				u.chars++
			}
		}
	}
	if u.status == detecting && u.confidence() > 0.95 {
		u.status = found
	}
	return u.status
}

func (u *utf8Prober) confidence() float32 {
	if u.chars >= 6 {
		return 0.99
	}
	unlike := float32(0.99)
	for range u.chars {
		unlike *= 0.5
	}
	return 1 - unlike
}

func (u *utf8Prober) name() string { return u.charset }

// escape erkennt die Zeichensätze, die mit Escape-Folgen umschalten (ISO-2022, HZ).
type escape struct {
	machines []*machine
	detected string
	status   state
}

func newEscape() *escape {
	e := &escape{}
	for _, n := range []string{"hz-gb-2312", "iso-2022-cn", "iso-2022-jp", "iso-2022-kr"} {
		e.machines = append(e.machines, newMachine(n))
	}
	return e
}

func (e *escape) feed(b []byte) state {
	for _, c := range b {
		if e.status != detecting {
			break
		}
		for i := len(e.machines) - 1; i >= 0; i-- {
			switch e.machines[i].next(c) {
			case machineError:
				e.machines = append(e.machines[:i], e.machines[i+1:]...)
				if len(e.machines) == 0 {
					e.status = notMe
					return e.status
				}
			case machineFound:
				e.status, e.detected = found, e.machines[i].charset
				return e.status
			}
		}
	}
	return e.status
}

func (e *escape) confidence() float32 { return 0.99 }

func (e *escape) name() string { return e.detected }
