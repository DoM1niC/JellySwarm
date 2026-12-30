package store

import (
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// frag ist ein Stück SQL mit seinen Werten. Bausteine lassen sich mit q() ineinander stecken, ohne dass
// Text und Werte auseinanderlaufen können.
type frag struct {
	s string
	a []any
}

// q ersetzt jedes ? durch das nächste Argument: Bausteine werden eingesetzt, alles andere bleibt Platzhalter.
func q(s string, parts ...any) frag {
	var b strings.Builder
	var args []any
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] != '?' {
			b.WriteByte(s[i])
			continue
		}
		p := parts[n]
		n++
		if f, ok := p.(frag); ok {
			b.WriteString(f.s)
			args = append(args, f.a...)
			continue
		}
		b.WriteByte('?')
		args = append(args, p)
	}
	if n != len(parts) {
		panic("sql: Zahl der Werte passt nicht: " + s)
	}
	return frag{b.String(), args}
}

func join(sep string, l []frag) frag {
	var b strings.Builder
	var args []any
	for i, f := range l {
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteString(f.s)
		args = append(args, f.a...)
	}
	return frag{b.String(), args}
}

func (f frag) not() frag { return frag{"NOT (" + f.s + ")", f.a} }

func or(l ...frag) frag {
	f := join(" OR ", l)
	return frag{"(" + f.s + ")", f.a}
}

func and(l ...frag) frag {
	f := join(" AND ", l)
	return frag{"(" + f.s + ")", f.a}
}

// kurzeListe schreibt wenige Werte einzeln hin: Nur so nimmt SQLite den Index, bei json_each liest es lieber die ganze Tabelle.
// Aufgefüllt wird auf 2, 4, 8 … Werte, damit es bei wenigen Abfragetexten bleibt.
func kurzeListe[T any](col string, l []T) frag {
	n := 2
	for n < len(l) {
		n *= 2
	}
	a := make([]any, n)
	for i := range a {
		a[i] = l[min(i, len(l)-1)]
	}
	return frag{col + " IN (?" + strings.Repeat(", ?", n-1) + ")", a}
}

const maxKurz = 16

func (s *Store) in(col string, ids []dto.ID) frag {
	if len(ids) == 1 {
		return q(col+` = ?`, ids[0])
	}
	if len(ids) > 0 && len(ids) <= maxKurz && !s.pg() {
		return kurzeListe(col, ids)
	}
	c, a := db.InIDs(s.DB.Dialect(), col, ids)
	return frag{c, []any{a}}
}

func (s *Store) inStr(col string, l []string) frag {
	if len(l) == 1 {
		return q(col+` = ?`, l[0])
	}
	if len(l) > 0 && len(l) <= maxKurz && !s.pg() {
		return kurzeListe(col, l)
	}
	c, a := db.InStrings(s.DB.Dialect(), col, l)
	return frag{c, []any{a}}
}

func inInts(col string, l []int) frag {
	if len(l) == 0 {
		return frag{s: "1 = 0"}
	}
	a := make([]any, len(l))
	for i, n := range l {
		a[i] = n
	}
	return frag{col + " IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(l)), ", ") + ")", a}
}

func (s *Store) pg() bool { return s.DB.Dialect() == db.Postgres }

// contains sucht einen Teiltext (Groß-/Kleinschreibung zählt).
func (s *Store) contains(col, t string) frag {
	if s.pg() {
		return q(`strpos(`+col+`, ?) > 0`, t)
	}
	return q(`instr(`+col+`, ?) > 0`, t)
}

// like sucht ohne Rücksicht auf Groß-/Kleinschreibung.
func (s *Store) like(col, t string) frag {
	if s.pg() {
		return q(col+` ILIKE ?`, t)
	}
	return q(col+` LIKE ?`, t)
}

func hasPrefix(col, t string) frag {
	return q(`substr(`+col+`, 1, CAST(? AS INTEGER)) = ?`, len([]rune(t)), t)
}

// minID ist die kleinste ID einer Gruppe; PostgreSQL kennt min(uuid) nicht.
func (s *Store) minID(expr string) string {
	if s.pg() {
		return `CAST(MIN(CAST(` + expr + ` AS text) COLLATE "C") AS uuid)`
	}
	return `MIN(` + expr + `)`
}

// likeText nimmt einem Suchtext die Bedeutung von % am Rand (wie das Original).
func likeText(t string) string { return "%" + strings.Trim(t, "%") + "%" }
