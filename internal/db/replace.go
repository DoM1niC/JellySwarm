package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Snapshot führt f auf einem festen Stand der Datenbank aus, ohne Schreiber aufzuhalten. f darf nur lesen.
func (d *DB) Snapshot(ctx context.Context, f func(*Tx) error) error {
	var o *sql.TxOptions
	if d.dialect == Postgres {
		o = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	tx, err := d.read.BeginTx(ctx, o)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return f(&Tx{tx: tx, dialect: d.dialect, stmts: map[string]*sql.Stmt{}})
}

// Replace leert die Tabellen und lässt f sie neu füllen, alles in einer Transaktion. Fremdschlüssel werden erst danach geprüft,
// die Reihenfolge der Zeilen ist also egal. Bei einem Fehler bleibt der alte Stand. last läuft erst, wenn alles geprüft ist, unmittelbar vor dem Abschluss.
func (d *DB) Replace(ctx context.Context, tables []string, f func(*Tx) error, last func() error) error {
	return d.Tx(ctx, func(t *Tx) error {
		run := func(q string) error {
			_, err := t.tx.ExecContext(ctx, q)
			if err != nil {
				return fmt.Errorf("%w (%s)", err, kurz(q))
			}
			return nil
		}
		var keys [][2]string // Tabelle und Fremdschlüssel bei PostgreSQL
		if d.dialect == Postgres {
			rows, err := t.Query(ctx, `SELECT c.conrelid::regclass::text, quote_ident(c.conname) FROM pg_constraint c JOIN pg_namespace n ON n.oid = c.connamespace
				WHERE c.contype = 'f' AND NOT c.condeferrable AND n.nspname = current_schema()`)
			if err != nil {
				return err
			}
			for rows.Next() {
				var k [2]string
				if err := rows.Scan(&k[0], &k[1]); err != nil {
					rows.Close()
					return err
				}
				keys = append(keys, k)
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
			for _, k := range keys {
				if err := run("ALTER TABLE " + k[0] + " ALTER CONSTRAINT " + k[1] + " DEFERRABLE INITIALLY DEFERRED"); err != nil {
					return err
				}
			}
		} else if err := run("PRAGMA defer_foreign_keys = ON"); err != nil {
			return err
		}
		for _, n := range slices.Backward(tables) {
			if err := run(`DELETE FROM "` + n + `"`); err != nil {
				return err
			}
		}
		if err := f(t); err != nil {
			return err
		}
		if d.dialect == SQLite {
			if err := checkForeignKeys(ctx, t); err != nil {
				return err
			}
			return last()
		}
		if err := run("SET CONSTRAINTS ALL IMMEDIATE"); err != nil {
			return err
		}
		for _, k := range keys {
			if err := run("ALTER TABLE " + k[0] + " ALTER CONSTRAINT " + k[1] + " NOT DEFERRABLE"); err != nil {
				return err
			}
		}
		for _, n := range tables { // Zähler hinter die eingespielten Nummern setzen
			var serie sql.NullString
			q := `SELECT pg_get_serial_sequence(quote_ident(current_schema()) || '."` + n + `"', 'Id') WHERE EXISTS (SELECT 1 FROM information_schema.columns
				WHERE table_schema = current_schema() AND table_name = '` + n + `' AND column_name = 'Id')`
			if err := t.tx.QueryRowContext(ctx, q).Scan(&serie); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if serie.Valid {
				if err := run(`SELECT setval('` + strings.ReplaceAll(serie.String, "'", "''") + `', (SELECT COALESCE(MAX("Id"), 0) + 1 FROM "` + n + `"), FALSE)`); err != nil {
					return err
				}
			}
		}
		return last()
	})
}

func checkForeignKeys(ctx context.Context, t *Tx) error {
	rows, err := t.tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		var von, nach string
		var zeile sql.NullInt64
		var nr int
		if err := rows.Scan(&von, &zeile, &nach, &nr); err != nil {
			return err
		}
		return fmt.Errorf("%s verweist auf fehlende Zeilen in %s", von, nach)
	}
	return rows.Err()
}

// Columns liefert die Spalten einer Tabelle mit ihrem Typ; leer, wenn es sie nicht gibt.
func (t *Tx) Columns(ctx context.Context, table string) (map[string]string, error) {
	q := `SELECT name, type FROM pragma_table_info(?)`
	if t.dialect == Postgres {
		q = `SELECT column_name, data_type FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ?`
	}
	rows, err := t.Query(ctx, q, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var n, typ string
		if err := rows.Scan(&n, &typ); err != nil {
			return nil, err
		}
		m[n] = strings.ToLower(typ)
	}
	return m, rows.Err()
}

// CheckMigrations prüft eine Liste von Umstellungen wie die Datenbank beim Öffnen: Sie muss genau den Stand 12.4 beschreiben.
func CheckMigrations(ids []string) error {
	if !slices.Contains(ids, lastMigration) {
		return errors.New("der Stand ist älter als Jellyfin 12.4")
	}
	for _, id := range ids {
		if id > lastMigration && !strings.Contains(migrationsEF, id+"|") {
			return fmt.Errorf("der Stand ist neuer als Jellyfin 12.4 (%s)", id)
		}
	}
	return nil
}
