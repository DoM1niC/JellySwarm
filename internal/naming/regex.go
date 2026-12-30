package naming

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// regex führt die Ausdrücke des Originals unverändert aus. regexp kennt weder Lookarounds noch atomare Gruppen;
// dieser Automat merkt sich jede schon gescheiterte Verzweigung (Stelle im Programm, Stelle im Text), damit auch
// böswillige Dateinamen nur linear viel Zeit kosten. Wie in .NET: \d \w \s sind Unicode, $ passt auch vor einem
// letzten \n, unbenannte Gruppen werden vor den benannten gezählt.
type regex struct {
	prog     []inst
	slots    int
	groups   int // einschließlich Gruppe 0
	names    map[string]int
	anchored bool        // beginnt mit ^
	dotStar  bool        // beginnt mit .*: neue Anläufe nur am Zeilenanfang
	first    *[257]bool  // mögliche erste Bytes, 256 = Textende
	required [][2]uint64 // aus jeder dieser ASCII-Mengen muss ein Zeichen vorkommen
}

type match struct {
	re   *regex
	s    string
	caps []int
}

func (m match) group(n int) (string, bool) {
	if m.caps[2*n] < 0 || m.caps[2*n+1] < 0 {
		return "", false
	}
	return m.s[m.caps[2*n]:m.caps[2*n+1]], true
}

func (m match) value(n int) string { v, _ := m.group(n); return v }

func (m match) has(name string) bool { _, ok := m.re.names[name]; return ok }

func (m match) named(name string) (string, bool) {
	n, ok := m.re.names[name]
	if !ok {
		return "", false
	}
	return m.group(n)
}

func (m match) text(name string) string { v, _ := m.named(name); return v }

// ---- Zeichenmengen ----

type charset struct {
	ascii [2]uint64
	wide  func(rune) bool // nil: nichts ab U+0080
}

func (c *charset) has(r rune) bool {
	if r < utf8.RuneSelf {
		return c.ascii[r>>6]>>(r&63)&1 != 0
	}
	return c.wide != nil && c.wide(r)
}

func isDigit(r rune) bool { return unicode.IsDigit(r) }
func isWord(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.In(r, unicode.Mn, unicode.Pc)
}

func class(c byte) func(rune) bool {
	f := map[byte]func(rune) bool{'d': isDigit, 'w': isWord, 's': unicode.IsSpace}[c|0x20]
	if c < 'a' {
		return func(r rune) bool { return !f(r) }
	}
	return f
}

func newSet(neg, fold bool, ranges [][2]rune, classes []func(rune) bool) *charset {
	in := func(r rune) bool {
		for _, x := range ranges {
			if x[0] <= r && r <= x[1] {
				return true
			}
		}
		for _, f := range classes {
			if f(r) {
				return true
			}
		}
		return false
	}
	test := func(r rune) bool {
		if in(r) {
			return !neg
		}
		if fold {
			for o := unicode.SimpleFold(r); o != r; o = unicode.SimpleFold(o) {
				if unicode.ToLower(o) == unicode.ToLower(r) && in(o) {
					return !neg
				}
			}
		}
		return neg
	}
	c := &charset{}
	for r := range rune(utf8.RuneSelf) {
		if test(r) {
			c.ascii[r>>6] |= 1 << (r & 63)
		}
	}
	wide := neg || len(classes) > 0
	for _, x := range ranges {
		wide = wide || x[1] >= utf8.RuneSelf
	}
	if wide {
		c.wide = test
	}
	return c
}

// ---- Syntaxbaum ----

type nodeKind uint8

const (
	nEmpty nodeKind = iota
	nSet
	nCat
	nAlt
	nRep
	nCap
	nLook
	nAtomic
	nAssert
)

type node struct {
	kind     nodeKind
	set      *charset
	subs     []*node
	min, max int // nRep; max -1 = unbegrenzt
	lazy     bool
	group    int  // nCap: Reihenfolge der Klammer
	assert   byte // ^ $ b
	neg      bool // nLook
	behind   bool
}

type parser struct {
	src   string
	pos   int
	fold  bool
	names []string // je Klammer, "" = unbenannt
}

func (p *parser) fail(msg string) { panic(fmt.Sprintf("naming: %s bei %d in %q", msg, p.pos, p.src)) }
func (p *parser) more() bool      { return p.pos < len(p.src) }
func (p *parser) peek() byte {
	if p.more() {
		return p.src[p.pos]
	}
	return 0
}

func (p *parser) eat(s string) bool {
	if strings.HasPrefix(p.src[p.pos:], s) {
		p.pos += len(s)
		return true
	}
	return false
}

func (p *parser) alt() *node {
	n := &node{kind: nAlt, subs: []*node{p.cat()}}
	for p.eat("|") {
		n.subs = append(n.subs, p.cat())
	}
	if len(n.subs) == 1 {
		return n.subs[0]
	}
	return n
}

func (p *parser) cat() *node {
	n := &node{kind: nCat}
	for p.more() && p.peek() != '|' && p.peek() != ')' {
		n.subs = append(n.subs, p.repeat(p.atom()))
	}
	switch len(n.subs) {
	case 0:
		return &node{kind: nEmpty}
	case 1:
		return n.subs[0]
	}
	return n
}

func (p *parser) repeat(a *node) *node {
	r := &node{kind: nRep, subs: []*node{a}, max: -1}
	switch {
	case p.eat("*"):
	case p.eat("+"):
		r.min = 1
	case p.eat("?"):
		r.max = 1
	case p.eat("{"):
		body, _, ok := strings.Cut(p.src[p.pos:], "}")
		if !ok {
			p.fail("} fehlt")
		}
		p.pos += len(body) + 1
		lo, hi, isRange := strings.Cut(body, ",")
		r.min, _ = strconv.Atoi(lo)
		if r.max = r.min; isRange {
			r.max, _ = strconv.Atoi(hi)
		}
	default:
		return a
	}
	r.lazy = p.eat("?")
	return r
}

func (p *parser) group() *node {
	n := &node{}
	switch {
	case p.eat("?:"):
		n = nil
	case p.eat("?>"):
		n.kind = nAtomic
	case p.eat("?="):
		n.kind = nLook
	case p.eat("?!"):
		n.kind, n.neg = nLook, true
	case p.eat("?<="):
		n.kind, n.behind = nLook, true
	case p.eat("?<!"):
		n.kind, n.behind, n.neg = nLook, true, true
	default:
		n.kind, n.group = nCap, len(p.names)
		name := ""
		if p.eat("?<") {
			name, _, _ = strings.Cut(p.src[p.pos:], ">")
			p.pos += len(name) + 1
		}
		p.names = append(p.names, name)
	}
	sub := p.alt()
	if !p.eat(")") {
		p.fail(") fehlt")
	}
	if n == nil {
		return sub
	}
	n.subs = []*node{sub}
	return n
}

func (p *parser) literal(r rune) *node {
	return &node{kind: nSet, set: newSet(false, p.fold, [][2]rune{{r, r}}, nil)}
}

func (p *parser) next() rune {
	r, w := utf8.DecodeRuneInString(p.src[p.pos:])
	p.pos += w
	return r
}

func (p *parser) atom() *node {
	switch r := p.next(); r {
	case '(':
		return p.group()
	case '[':
		return p.class()
	case '.':
		return &node{kind: nSet, set: newSet(true, false, [][2]rune{{'\n', '\n'}}, nil)}
	case '^', '$':
		return &node{kind: nAssert, assert: byte(r)}
	case '\\':
		switch c := p.next(); c {
		case 'd', 'D', 'w', 'W', 's', 'S':
			return &node{kind: nSet, set: newSet(false, false, nil, []func(rune) bool{class(byte(c))})}
		case 'b':
			return &node{kind: nAssert, assert: 'b'}
		default:
			if isWord(c) && c != '_' {
				p.fail("unbekannte Maskierung")
			}
			return p.literal(c)
		}
	case '*', '+', '?', '{':
		p.fail("Wiederholung ohne Vorgänger")
		return nil
	default:
		return p.literal(r)
	}
}

func (p *parser) class() *node {
	neg := p.eat("^")
	var ranges [][2]rune
	var classes []func(rune) bool
	for start := true; ; start = false {
		if !p.more() {
			p.fail("] fehlt")
		}
		r := p.next()
		if r == ']' && !start {
			break
		}
		if r == '\\' {
			r = p.next()
			switch r {
			case 'd', 'D', 'w', 'W', 's', 'S':
				classes = append(classes, class(byte(r)))
				continue
			}
		}
		hi := r
		if p.peek() == '-' && p.pos+1 < len(p.src) && p.src[p.pos+1] != ']' {
			p.pos++
			if hi = p.next(); hi == '\\' {
				hi = p.next()
			}
			if hi < r {
				p.fail("verkehrter Bereich")
			}
		}
		ranges = append(ranges, [2]rune{r, hi})
	}
	return &node{kind: nSet, set: newSet(neg, p.fold, ranges, classes)}
}

// width liefert die feste Länge in Zeichen (für Lookbehind).
func (n *node) width() int {
	w := 0
	switch n.kind {
	case nSet:
		return 1
	case nRep:
		if n.min != n.max {
			panic("naming: Lookbehind braucht eine feste Länge")
		}
		return n.min * n.subs[0].width()
	case nAlt:
		w = n.subs[0].width()
		for _, s := range n.subs {
			if s.width() != w {
				panic("naming: Lookbehind braucht eine feste Länge")
			}
		}
	case nCat, nCap, nAtomic:
		for _, s := range n.subs {
			w += s.width()
		}
	}
	return w
}

// ---- Programm ----

type opcode uint8

const (
	opSet    opcode = iota
	opAlt           // to: Ziele nach Vorrang
	opLoop          // Menge beliebig oft, möglichst viele
	opLazy          // Menge beliebig oft, möglichst wenige
	opCap           // n: Register
	opLook          // x: Fortsetzung; Unterprogramm folgt direkt
	opAtomic        // wie opLook
	opAssert
	opEnd
)

type inst struct {
	op      opcode
	assert  byte
	neg     bool
	behind  bool
	n       int
	x       int
	slot    int // Zeile im Gedächtnis
	slotEnd int // opLook, opAtomic: Zeilen des Unterprogramms bis hier
	set     *charset
	to      []int
	first   *[257]bool // opLoop, opLazy: womit es weitergehen kann
	class   *[257]uint8
	lists   [][]int32 // opAlt: Ziele, die zum nächsten Byte passen
}

type compiler struct {
	prog  []inst
	slots int
	index []int // Klammer -> Gruppennummer
}

func (c *compiler) emit(i inst) int { c.prog = append(c.prog, i); return len(c.prog) - 1 }
func (c *compiler) slot() int       { c.slots++; return c.slots - 1 }

func (c *compiler) gen(n *node) {
	switch n.kind {
	case nSet:
		c.emit(inst{op: opSet, set: n.set})
	case nCat:
		for _, s := range n.subs {
			c.gen(s)
		}
	case nAlt:
		at := c.emit(inst{op: opAlt, slot: c.slot()})
		var jumps, to []int
		for i, s := range n.subs {
			to = append(to, len(c.prog))
			c.gen(s)
			if i < len(n.subs)-1 {
				jumps = append(jumps, c.emit(inst{op: opAlt}))
			}
		}
		c.prog[at].to = to
		for _, j := range jumps {
			c.prog[j].to = []int{len(c.prog)}
		}
	case nRep:
		c.genRepeat(n)
	case nCap:
		g := c.index[n.group]
		c.emit(inst{op: opCap, n: 2 * g})
		c.gen(n.subs[0])
		c.emit(inst{op: opCap, n: 2*g + 1})
	case nLook, nAtomic:
		i := inst{op: opAtomic, slot: c.slots}
		if n.kind == nLook {
			i.op, i.neg, i.behind = opLook, n.neg, n.behind
			if n.behind {
				i.n = n.subs[0].width()
			}
		}
		at := c.emit(i)
		c.gen(n.subs[0])
		c.emit(inst{op: opEnd})
		c.prog[at].x, c.prog[at].slotEnd = len(c.prog), c.slots
	case nAssert:
		c.emit(inst{op: opAssert, assert: n.assert})
	}
}

func (c *compiler) genRepeat(n *node) {
	body := n.subs[0]
	for range n.min {
		c.gen(body)
	}
	if n.max < 0 && body.kind == nSet {
		op := opLoop
		if n.lazy {
			op = opLazy
		}
		c.emit(inst{op: op, slot: c.slot(), set: body.set})
		return
	}
	branch := func() int { return c.emit(inst{op: opAlt, slot: c.slot()}) }
	target := func(at, in, out int) {
		if c.prog[at].to = []int{in, out}; n.lazy {
			c.prog[at].to = []int{out, in}
		}
	}
	if n.max < 0 {
		at := branch()
		c.gen(body)
		c.emit(inst{op: opAlt, to: []int{at}})
		target(at, at+1, len(c.prog))
		return
	}
	var ats []int
	for range n.max - n.min {
		ats = append(ats, branch())
		c.gen(body)
	}
	for _, at := range ats {
		target(at, at+1, len(c.prog))
	}
}

// firstOf sammelt, mit welchen Bytes es ab pc weitergehen kann. Im Zweifel zu viele.
func (c *compiler) firstOf(pc int, out *[257]bool, seen map[int]bool) {
	if seen[pc] {
		return
	}
	seen[pc] = true
	addSet := func(s *charset) {
		for b := range 256 {
			if b < utf8.RuneSelf && s.has(rune(b)) || b >= utf8.RuneSelf && s.wide != nil {
				out[b] = true
			}
		}
	}
	switch in := &c.prog[pc]; in.op {
	case opSet:
		addSet(in.set)
	case opLoop, opLazy:
		addSet(in.set)
		c.firstOf(pc+1, out, seen)
	case opAlt:
		for _, t := range in.to {
			c.firstOf(t, out, seen)
		}
	case opCap, opAtomic:
		c.firstOf(pc+1, out, seen)
	case opLook:
		c.firstOf(in.x, out, seen)
	case opAssert:
		if in.assert == '$' {
			out['\n'], out[256] = true, true
			return
		}
		c.firstOf(pc+1, out, seen)
	case opEnd:
		for b := range out {
			out[b] = true
		}
	}
}

func (c *compiler) link() {
	for pc := range c.prog {
		in := &c.prog[pc]
		switch in.op {
		case opLoop, opLazy:
			in.first = new([257]bool)
			c.firstOf(pc+1, in.first, map[int]bool{})
		case opAlt:
			firsts := make([][257]bool, len(in.to))
			for i, t := range in.to {
				c.firstOf(t, &firsts[i], map[int]bool{})
			}
			in.class = new([257]uint8)
			known := map[string]uint8{}
			for b := range 257 {
				var list []int32
				for i, t := range in.to {
					if firsts[i][b] {
						list = append(list, int32(t))
					}
				}
				key := fmt.Sprint(list)
				id, ok := known[key]
				if !ok {
					id = uint8(len(in.lists))
					known[key] = id
					in.lists = append(in.lists, list)
				}
				in.class[b] = id
			}
		}
	}
}

// requiredSets sammelt kleine ASCII-Mengen, ohne die der Ausdruck nie passt.
func requiredSets(n *node, out [][2]uint64) [][2]uint64 {
	switch n.kind {
	case nSet:
		count := 0
		for r := range rune(utf8.RuneSelf) {
			if n.set.has(r) {
				count++
			}
		}
		if n.set.wide == nil && count <= 16 {
			for _, o := range out {
				if o == n.set.ascii {
					return out
				}
			}
			out = append(out, n.set.ascii)
		}
	case nCat, nCap, nAtomic:
		for _, s := range n.subs {
			out = requiredSets(s, out)
		}
	case nRep:
		if n.min > 0 {
			out = requiredSets(n.subs[0], out)
		}
	}
	return out
}

func mustRegex(src string, fold bool) *regex {
	p := &parser{src: src, fold: fold}
	root := p.alt()
	if p.more() {
		p.fail("überzählige )")
	}
	re := &regex{names: map[string]int{}, groups: 1, required: requiredSets(root, nil)}
	c := &compiler{index: make([]int, len(p.names))}
	for _, named := range []bool{false, true} {
		for i, name := range p.names {
			if (name != "") != named {
				continue
			}
			if n, ok := re.names[name]; ok {
				c.index[i] = n
				continue
			}
			c.index[i] = re.groups
			if named {
				re.names[name] = re.groups
			}
			re.groups++
		}
	}
	c.gen(root)
	c.emit(inst{op: opEnd})
	c.link()
	re.prog, re.slots = c.prog, c.slots
	re.first = new([257]bool)
	c.firstOf(0, re.first, map[int]bool{})
	pc := 0
	for re.prog[pc].op == opCap {
		pc++
	}
	re.anchored = re.prog[pc].op == opAssert && re.prog[pc].assert == '^'
	re.dotStar = re.prog[pc].op == opLoop && re.prog[pc].set.ascii == [2]uint64{^uint64(1 << '\n'), ^uint64(0)}
	return re
}

// ---- Ausführung ----

type frameKind uint8

const (
	fCap frameKind = iota
	fAlt
	fLoop
	fLazy
)

type frame struct {
	kind         frameKind
	pc, pos, aux int
}

type machine struct {
	prog  []inst
	s     string
	words int      // Länge einer Gedächtniszeile
	seen  []uint64 // je Zeile ein Bit pro Stelle im Text
	caps  []int
	stack []frame
}

var machines = sync.Pool{New: func() any { return new(machine) }}

func (m *machine) mark(slot, pos int) bool {
	w, bit := &m.seen[slot*m.words+pos>>6], uint64(1)<<(pos&63)
	if *w&bit != 0 {
		return false
	}
	*w |= bit
	return true
}

func (m *machine) marked(slot, pos int) bool {
	return m.seen[slot*m.words+pos>>6]>>(pos&63)&1 != 0
}

func (m *machine) at(pos int) int {
	if pos < len(m.s) {
		return int(m.s[pos])
	}
	return 256
}

// step liest ein Zeichen aus der Menge und liefert die Stelle dahinter, sonst -1.
func (m *machine) step(set *charset, pos int) int {
	if pos >= len(m.s) {
		return -1
	}
	if c := m.s[pos]; c < utf8.RuneSelf {
		if set.ascii[c>>6]>>(c&63)&1 != 0 {
			return pos + 1
		}
		return -1
	}
	if set.wide == nil {
		return -1
	}
	if r, w := utf8.DecodeRuneInString(m.s[pos:]); set.wide(r) {
		return pos + w
	}
	return -1
}

func (m *machine) assert(kind byte, pos int) bool {
	switch kind {
	case '^':
		return pos == 0
	case '$':
		return pos == len(m.s) || pos == len(m.s)-1 && m.s[pos] == '\n'
	}
	before, _ := utf8.DecodeLastRuneInString(m.s[:pos])
	after, _ := utf8.DecodeRuneInString(m.s[pos:])
	return (pos > 0 && isWord(before)) != (pos < len(m.s) && isWord(after))
}

// sub führt das Unterprogramm hinter pc mit leerem Gedächtnis aus.
func (m *machine) sub(pc, pos int) (int, bool) {
	in := &m.prog[pc]
	clear(m.seen[in.slot*m.words : in.slotEnd*m.words])
	return m.run(pc+1, pos)
}

func (m *machine) look(pc, pos int) bool {
	in := &m.prog[pc]
	for range in.n {
		_, w := utf8.DecodeLastRuneInString(m.s[:pos])
		if w == 0 {
			return in.neg
		}
		pos -= w
	}
	base := len(m.stack)
	_, ok := m.sub(pc, pos)
	m.unwind(base)
	return ok != in.neg
}

// unwind nimmt Gruppen zurück, die ein Unterprogramm gesetzt hat.
func (m *machine) unwind(base int) {
	for i := len(m.stack) - 1; i >= base; i-- {
		if f := m.stack[i]; f.kind == fCap {
			m.caps[f.pc] = f.aux
		}
	}
	m.stack = m.stack[:base]
}

func (m *machine) run(pc, pos int) (int, bool) {
	base := len(m.stack)
	for {
		in := &m.prog[pc]
		switch in.op {
		case opSet:
			if p := m.step(in.set, pos); p >= 0 {
				pos = p
				pc++
				continue
			}
		case opAlt:
			list := in.lists[in.class[m.at(pos)]]
			if len(list) == 1 {
				pc = int(list[0])
				continue
			}
			if len(list) > 1 && m.mark(in.slot, pos) {
				m.stack = append(m.stack, frame{kind: fAlt, pc: pc, pos: pos, aux: 1})
				pc = int(list[0])
				continue
			}
		case opLoop:
			if m.mark(in.slot, pos) {
				low, high := pos, pos
				for {
					p := m.step(in.set, high)
					if p < 0 {
						break
					}
					if !m.mark(in.slot, p) {
						break
					}
					high = p
				}
				m.stack = append(m.stack, frame{kind: fLoop, pc: pc, pos: low, aux: high})
			}
		case opLazy:
			if m.mark(in.slot, pos) {
				m.stack = append(m.stack, frame{kind: fLazy, pc: pc, pos: pos})
				if in.first[m.at(pos)] {
					pc++
					continue
				}
			}
		case opCap:
			m.stack = append(m.stack, frame{kind: fCap, pc: in.n, aux: m.caps[in.n]})
			m.caps[in.n] = pos
			pc++
			continue
		case opLook:
			if m.look(pc, pos) {
				pc = in.x
				continue
			}
		case opAtomic:
			inner := len(m.stack)
			if end, ok := m.sub(pc, pos); ok {
				// Nur die Gruppen bleiben auf dem Stapel, die Verzweigungen sind verworfen.
				keep := m.stack[:inner]
				for _, f := range m.stack[inner:] {
					if f.kind == fCap {
						keep = append(keep, f)
					}
				}
				m.stack = keep
				pos, pc = end, in.x
				continue
			}
		case opAssert:
			if m.assert(in.assert, pos) {
				pc++
				continue
			}
		case opEnd:
			return pos, true
		}
		var ok bool
		if pc, pos, ok = m.back(base); !ok {
			return -1, false
		}
	}
}

// back kehrt zur letzten offenen Verzweigung zurück.
func (m *machine) back(base int) (pc, pos int, ok bool) {
	for len(m.stack) > base {
		f := &m.stack[len(m.stack)-1]
		in := &m.prog[f.pc]
		switch f.kind {
		case fCap:
			m.caps[f.pc] = f.aux
			m.stack = m.stack[:len(m.stack)-1]
		case fAlt:
			list := in.lists[in.class[m.at(f.pos)]]
			pc, pos = int(list[f.aux]), f.pos
			if f.aux++; f.aux == len(list) {
				m.stack = m.stack[:len(m.stack)-1]
			}
			return pc, pos, true
		case fLoop:
			p := f.aux
			for ; p >= f.pos; p-- {
				if c := m.at(p); in.first[c] && (c < utf8.RuneSelf || c == 256 || m.marked(in.slot, p)) {
					break
				}
			}
			if p < f.pos {
				m.stack = m.stack[:len(m.stack)-1]
				continue
			}
			pc, pos = f.pc+1, p
			if f.aux = p - 1; f.aux < f.pos {
				m.stack = m.stack[:len(m.stack)-1]
			}
			return pc, pos, true
		case fLazy:
			for {
				p := m.step(in.set, f.pos)
				if p < 0 || !m.mark(in.slot, p) {
					m.stack = m.stack[:len(m.stack)-1]
					break
				}
				if f.pos = p; in.first[m.at(p)] {
					return f.pc + 1, p, true
				}
			}
		}
	}
	return 0, 0, false
}

func (re *regex) match(s string) (match, bool) { return re.matchFrom(s, 0) }

func (re *regex) matchFrom(s string, from int) (match, bool) {
	if len(re.required) > 0 {
		var have [2]uint64
		for i := from; i < len(s); i++ {
			if c := s[i]; c < utf8.RuneSelf {
				have[c>>6] |= 1 << (c & 63)
			}
		}
		for _, r := range re.required {
			if have[0]&r[0]|have[1]&r[1] == 0 {
				return match{}, false
			}
		}
	}
	m := machines.Get().(*machine)
	defer machines.Put(m)
	m.prog, m.s, m.words, m.stack = re.prog, s, (len(s)+64)>>6, m.stack[:0]
	if n := re.slots * m.words; cap(m.seen) < n {
		m.seen = make([]uint64, n)
	} else {
		m.seen = m.seen[:n]
		clear(m.seen)
	}
	m.caps = m.caps[:0]
	for range 2 * re.groups {
		m.caps = append(m.caps, -1)
	}
	for start := from; start <= len(s); {
		if re.first[m.at(start)] && (!re.dotStar || start == 0 || s[start-1] == '\n') {
			if end, ok := m.run(0, start); ok {
				caps := append([]int(nil), m.caps...)
				caps[0], caps[1] = start, end
				m.s = ""
				return match{re, s, caps}, true
			}
		}
		if re.anchored || start == len(s) {
			break
		}
		_, w := utf8.DecodeRuneInString(s[start:])
		start += w
	}
	m.s = ""
	return match{}, false
}

func (re *regex) matches(s string) bool { _, ok := re.match(s); return ok }

func (re *regex) replaceAll(s, repl string) string {
	var b strings.Builder
	last := 0
	for last < len(s) {
		m, ok := re.matchFrom(s, last)
		if !ok || m.caps[1] == m.caps[0] {
			break
		}
		b.WriteString(s[last:m.caps[0]])
		b.WriteString(repl)
		last = m.caps[1]
	}
	if last == 0 {
		return s
	}
	return b.String() + s[last:]
}
