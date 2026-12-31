// Package db öffnet die Datenbank (SQLite im Format von Jellyfin 12.4 oder PostgreSQL) und gleicht die Dialekte aus.
//
// Abfragen werden einmal geschrieben: Bezeichner in "…", Platzhalter ?, TRUE/FALSE, NULLS FIRST/LAST, ON CONFLICT.
package db

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

//go:embed schema_sqlite.sql
var schemaSQLite string

//go:embed schema_instant.sql
var schemaInstant string

//go:embed migrations_ef.txt
var migrationsEF string

// Dialect ist die Datenbankart.
type Dialect int

const (
	SQLite Dialect = iota
	Postgres
)

// Querier ist, was DB und Tx gemeinsam haben.
type Querier interface {
	Query(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRow(ctx context.Context, q string, args ...any) *sql.Row
	Exec(ctx context.Context, q string, args ...any) (sql.Result, error)
	Dialect() Dialect
}

// DB hat getrennte Verbindungen zum Lesen und Schreiben: SQLite erlaubt nur einen Schreiber,
// Leser werden dank WAL davon nicht aufgehalten.
type DB struct {
	read, write *sql.DB
	dialect     Dialect
	stmts       sync.Map // Abfragetext → *prepared (nur Lesen)
	stmtCount   atomic.Int32
	stmtClock   atomic.Int64
	evicting    sync.Mutex
	slow        time.Duration
}

// Open öffnet „sqlite:<pfad>“ bzw. einen Pfad oder „postgres://…“ und legt fehlende Tabellen an.
func Open(ctx context.Context, dsn string) (*DB, error) {
	d := &DB{slow: 500 * time.Millisecond}
	if t, err := time.ParseDuration(os.Getenv("INSTANT_SLOW_QUERY")); err == nil { // zur Fehlersuche, z. B. 50ms
		d.slow = t
	}
	var err error
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		d.dialect = Postgres
		u, err := url.Parse(dsn)
		if err != nil {
			return nil, errors.New("ungültige PostgreSQL-Adresse")
		}
		q := u.Query()
		q.Set("timezone", "UTC")
		if !q.Has("jit") { // lohnt sich nur bei Auswertungen über sehr viele Zeilen und kostet hier je Abfrage bis zu einer Sekunde
			q.Set("jit", "off")
		}
		u.RawQuery = q.Encode()
		if d.write, err = sql.Open("pgx", u.String()); err != nil {
			return nil, err
		}
		d.write.SetMaxOpenConns(24)
		d.write.SetMaxIdleConns(12)
		d.write.SetConnMaxIdleTime(5 * time.Minute)
		d.read = d.write
	} else {
		pfad := strings.TrimPrefix(dsn, "sqlite:")
		if _, err := os.Stat(pfad); errors.Is(err, fs.ErrNotExist) {
			if _, err := os.Stat(filepath.Join(filepath.Dir(pfad), "library.db")); err == nil { // vor 10.7 gab es nur diese
				return nil, errOld
			}
		}
		if err := os.MkdirAll(filepath.Dir(pfad), 0o755); err != nil {
			return nil, err
		}
		pragma := "_pragma=busy_timeout(15000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-32768)&_pragma=temp_store(MEMORY)&_pragma=mmap_size(1073741824)"
		basis := "file:" + (&url.URL{Path: pfad}).EscapedPath() + "?" + pragma
		if d.write, err = sql.Open("sqlite", basis+"&_txlock=immediate"); err != nil {
			return nil, err
		}
		d.write.SetMaxOpenConns(1)
		if err := d.write.PingContext(ctx); err != nil {
			return nil, fmt.Errorf("Datenbank %s: %w", pfad, err)
		}
		if d.read, err = sql.Open("sqlite", basis+"&_pragma=query_only(1)"); err != nil {
			return nil, err
		}
		d.read.SetMaxOpenConns(8)
		d.read.SetMaxIdleConns(8)
	}
	if err := d.write.PingContext(ctx); err != nil {
		d.Close()
		return nil, fmt.Errorf("Datenbank nicht erreichbar: %w", err)
	}
	if err := d.prepareSchema(ctx); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// Close schließt alle Verbindungen.
func (d *DB) Close() error {
	d.stmts.Range(func(q, x any) bool {
		if d.stmts.CompareAndDelete(q, x) {
			x.(*prepared).release()
		}
		return true
	})
	if d.read != nil && d.read != d.write {
		d.read.Close()
	}
	if d.write != nil {
		return d.write.Close()
	}
	return nil
}

// Ping prüft, ob die Datenbank antwortet.
func (d *DB) Ping(ctx context.Context) error {
	var n int
	return d.QueryRow(ctx, "SELECT 1").Scan(&n)
}

// Dialect liefert die Datenbankart.
func (d *DB) Dialect() Dialect { return d.dialect }

// maxStmts begrenzt die vorbereiteten Abfragen: Filter aus Anfragen ergeben beliebig viele Abfragetexte, und bei SQLite hält jede Verbindung
// zu jedem einige zehn Kilobyte.
const maxStmts = 300

// prepared ist eine vorbereitete Leseabfrage. Geschlossen wird sie, wenn sie verdrängt ist und sie niemand mehr in der Hand hat; Zeilen, die dann noch
// gelesen werden, schützt database/sql selbst.
type prepared struct {
	*sql.Stmt
	refs atomic.Int32 // der Vorrat und alle, die sie gerade benutzen; 0 = geschlossen
	used atomic.Int64
}

func (p *prepared) take() bool {
	for {
		n := p.refs.Load()
		if n == 0 {
			return false
		}
		if p.refs.CompareAndSwap(n, n+1) {
			return true
		}
	}
}

func (p *prepared) release() {
	if p.refs.Add(-1) == 0 {
		p.Close()
	}
}

// stmt hält vorbereitete Leseabfragen vor; das Übersetzen kostet bei SQLite oft mehr als das Ausführen. Wer eine bekommt, gibt sie mit release zurück.
func (d *DB) stmt(ctx context.Context, q string) *prepared {
	if x, ok := d.stmts.Load(q); ok {
		if p := x.(*prepared); p.take() {
			p.used.Store(d.stmtClock.Add(1))
			return p
		}
	}
	s, err := d.read.PrepareContext(ctx, Rebind(d.dialect, q))
	if err != nil {
		return nil
	}
	p := &prepared{Stmt: s}
	p.refs.Store(2)
	p.used.Store(d.stmtClock.Add(1))
	for {
		x, there := d.stmts.LoadOrStore(q, p)
		if !there {
			break
		}
		if old := x.(*prepared); old.take() {
			s.Close()
			return old
		}
	}
	if d.stmtCount.Add(1) > maxStmts {
		d.evict()
	}
	return p
}

// evict verdrängt, was am längsten niemand mehr gebraucht hat.
func (d *DB) evict() {
	d.evicting.Lock()
	defer d.evicting.Unlock()
	for d.stmtCount.Load() > maxStmts {
		var key any
		var oldest *prepared
		d.stmts.Range(func(q, x any) bool {
			if p := x.(*prepared); oldest == nil || p.used.Load() < oldest.used.Load() {
				key, oldest = q, p
			}
			return true
		})
		if oldest == nil || !d.stmts.CompareAndDelete(key, oldest) { // nur, wenn die Datenbank gerade geschlossen wird
			return
		}
		d.stmtCount.Add(-1)
		oldest.release()
	}
}

func (d *DB) messen(q string, start time.Time) {
	if t := time.Since(start); t > d.slow {
		slog.Warn("langsame Abfrage", "dauer", t.Round(time.Millisecond), "sql", kurz(q))
	}
}

func kurz(q string) string {
	q = strings.Join(strings.Fields(q), " ")
	if len(q) > 600 {
		q = q[:600] + "…"
	}
	return q
}

// Slow meldet eine Abfrage, die samt Lesen aller Zeilen zu lange gedauert hat.
func (d *DB) Slow(q string, start time.Time) { d.messen(q, start) }

// Query liest mehrere Zeilen.
func (d *DB) Query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	var r *sql.Rows
	var err error
	if s := d.stmt(ctx, q); s != nil {
		r, err = s.QueryContext(ctx, args...)
		s.release()
	} else {
		r, err = d.read.QueryContext(ctx, Rebind(d.dialect, q), args...)
	}
	if err != nil && ctx.Err() == nil {
		return nil, fmt.Errorf("%w (%s)", err, kurz(q))
	}
	return r, err
}

// QueryRow liest eine Zeile.
func (d *DB) QueryRow(ctx context.Context, q string, args ...any) *sql.Row {
	defer d.messen(q, time.Now())
	if s := d.stmt(ctx, q); s != nil {
		defer s.release()
		return s.QueryRowContext(ctx, args...)
	}
	return d.read.QueryRowContext(ctx, Rebind(d.dialect, q), args...)
}

// Exec schreibt außerhalb einer Transaktion.
func (d *DB) Exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	defer d.messen(q, time.Now())
	r, err := d.write.ExecContext(ctx, Rebind(d.dialect, q), args...)
	if err != nil {
		return nil, fmt.Errorf("%w (%s)", err, kurz(q))
	}
	return r, nil
}

// Tx ist eine Schreibtransaktion.
type Tx struct {
	tx      *sql.Tx
	dialect Dialect
	stmts   map[string]*sql.Stmt
}

func (t *Tx) Dialect() Dialect { return t.dialect }

func (t *Tx) stmt(ctx context.Context, q string) (*sql.Stmt, error) {
	if s, ok := t.stmts[q]; ok {
		return s, nil
	}
	s, err := t.tx.PrepareContext(ctx, Rebind(t.dialect, q))
	if err != nil {
		return nil, fmt.Errorf("%w (%s)", err, kurz(q))
	}
	t.stmts[q] = s
	return s, nil
}

func (t *Tx) Query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return t.tx.QueryContext(ctx, Rebind(t.dialect, q), args...)
}

func (t *Tx) QueryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return t.tx.QueryRowContext(ctx, Rebind(t.dialect, q), args...)
}

func (t *Tx) Exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	s, err := t.stmt(ctx, q)
	if err != nil {
		return nil, err
	}
	r, err := s.ExecContext(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("%w (%s)", err, kurz(q))
	}
	return r, nil
}

// Tx führt f in einer Transaktion aus und nimmt alles zurück, wenn f einen Fehler liefert.
func (d *DB) Tx(ctx context.Context, f func(*Tx) error) (err error) {
	tx, err := d.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err = f(&Tx{tx: tx, dialect: d.dialect, stmts: map[string]*sql.Stmt{}}); err != nil {
		return err
	}
	return tx.Commit()
}

const maxRebound = 1000

var (
	rebound      sync.Map
	reboundCount atomic.Int32
)

// Rebind ersetzt ? durch $1, $2 … für PostgreSQL (nicht in Texten und Bezeichnern).
func Rebind(d Dialect, q string) string {
	if d == SQLite {
		return q
	}
	if r, ok := rebound.Load(q); ok {
		return r.(string)
	}
	var b strings.Builder
	n := 0
	var in byte
	for i := 0; i < len(q); i++ {
		c := q[i]
		switch {
		case in != 0:
			if c == in {
				in = 0
			}
		case c == '\'' || c == '"':
			in = c
		case c == '?':
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
			continue
		}
		b.WriteByte(c)
	}
	r := b.String()
	if _, there := rebound.LoadOrStore(q, r); !there && reboundCount.Add(1) > maxRebound { // selten und schnell neu gebaut
		reboundCount.Store(0)
		rebound.Clear()
	}
	return r
}

// InIDs liefert eine Bedingung „spalte IN (…)“ mit genau einem Platzhalter, egal wie viele IDs es sind.
// So bleibt der Abfragetext gleich (vorbereitete Abfragen) und die Grenze für Variablen wird nie erreicht.
func InIDs(d Dialect, column string, ids []dto.ID) (string, any) {
	if d == Postgres {
		var b strings.Builder
		b.WriteByte('{')
		for i, id := range ids {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(id.Dashed())
		}
		b.WriteByte('}')
		return column + " = ANY(CAST(? AS uuid[]))", b.String()
	}
	var b strings.Builder
	b.Grow(len(ids)*39 + 2)
	b.WriteByte('[')
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		b.WriteString(strings.ToUpper(id.Dashed()))
		b.WriteByte('"')
	}
	b.WriteByte(']')
	return column + " IN (SELECT value FROM json_each(?))", b.String()
}

// InStrings ist InIDs für Texte.
func InStrings(d Dialect, column string, werte []string) (string, any) {
	if d == Postgres {
		var b strings.Builder
		b.WriteByte('{')
		for i, w := range werte {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('"')
			b.WriteString(strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(w))
			b.WriteByte('"')
		}
		b.WriteByte('}')
		return column + " = ANY(CAST(? AS text[]))", b.String()
	}
	return column + " IN (SELECT value FROM json_each(?))", jsonStrings(werte)
}

// Backup schreibt eine vollständige, in sich stimmige Kopie der SQLite-Datenbank.
func (d *DB) Backup(ctx context.Context, ziel string) error {
	if d.dialect != SQLite {
		return errors.New("Sicherung über den Server gibt es nur für SQLite; für PostgreSQL pg_dump verwenden")
	}
	_, err := d.write.ExecContext(ctx, "VACUUM INTO ?", ziel)
	return err
}

// Optimize aktualisiert die Statistik des Abfrageplaners.
func (d *DB) Optimize(ctx context.Context) error {
	if d.dialect == Postgres {
		_, err := d.write.ExecContext(ctx, "ANALYZE")
		return err
	}
	_, err := d.write.ExecContext(ctx, "PRAGMA analysis_limit=1000; PRAGMA optimize; PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}
