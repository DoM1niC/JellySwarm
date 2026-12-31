package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// OpenTest öffnet eine leere Datenbank: SQLite, mit TEST_POSTGRES zusätzlich PostgreSQL.
func each(t *testing.T, f func(t *testing.T, d *DB)) {
	t.Run("sqlite", func(t *testing.T) {
		d, err := Open(t.Context(), filepath.Join(t.TempDir(), "jellyfin.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		f(t, d)
	})
	if dsn := os.Getenv("TEST_POSTGRES"); dsn != "" {
		t.Run("postgres", func(t *testing.T) {
			d, err := Open(t.Context(), dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			f(t, d)
		})
	}
}

func TestSchema(t *testing.T) {
	each(t, func(t *testing.T, d *DB) {
		ctx := context.Background()
		id := dto.NewID()
		if err := d.Tx(ctx, func(tx *Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO "BaseItems" ("Id","Type","Name","IsFolder","IsInMixedFolder","IsLocked","IsMovie","IsRepeat","IsSeries","IsVirtualItem","DateCreated","CommunityRating","RunTimeTicks")
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, "x", "Ä'\"?", true, false, false, false, false, false, false, dto.Now(), 7.5, int64(1)<<40)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		in, arg := InIDs(d.Dialect(), `"Id"`, []dto.ID{id, dto.NewID()})
		var (
			got    dto.ID
			name   string
			folder bool
			zeit   dto.Time
			ticks  int64
			bew    float64
			parent dto.ID
		)
		if err := d.QueryRow(ctx, `SELECT "Id","Name","IsFolder","DateCreated","RunTimeTicks","CommunityRating","ParentId" FROM "BaseItems" WHERE `+in+` AND "IsFolder" = TRUE ORDER BY "SortName" NULLS FIRST`, arg).
			Scan(&got, &name, &folder, &zeit, &ticks, &bew, &parent); err != nil {
			t.Fatal(err)
		}
		if got != id || name != "Ä'\"?" || !folder || zeit.IsZero() || ticks != 1<<40 || bew != 7.5 || !parent.IsEmpty() {
			t.Error(got, name, folder, zeit, ticks, bew)
		}
		ins, a2 := InStrings(d.Dialect(), `"Name"`, []string{"Ä'\"?", `a\b`})
		var n int
		if err := d.QueryRow(ctx, `SELECT COUNT(*) FROM "BaseItems" WHERE `+ins, a2).Scan(&n); err != nil || n != 1 {
			t.Error(n, err)
		}
		if _, err := d.Exec(ctx, `DELETE FROM "BaseItems" WHERE "Id" = ?`, id); err != nil {
			t.Error(err)
		}
	})
}

func TestReopenAndVersion(t *testing.T) {
	p := filepath.Join(t.TempDir(), "j.db")
	d, err := Open(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(t.Context(), `INSERT INTO "__EFMigrationsHistory" VALUES ('20270101000000_Zukunft','13')`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if _, err = Open(t.Context(), p); err == nil || !strings.Contains(err.Error(), "neueren") {
		t.Error("neuere Datenbank muss abgelehnt werden:", err)
	}
}

// Wer den Schritt über 12.4 auslässt, bekommt das gesagt, und seine Daten bleiben, wie sie sind.
func TestTooOld(t *testing.T) {
	t.Parallel()
	alt := t.TempDir() // wie 10.10: Benutzer in jellyfin.db, Mediathek in library.db
	x, err := sql.Open("sqlite", filepath.Join(alt, "jellyfin.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.Exec(`CREATE TABLE "Users" ("Id" TEXT); CREATE TABLE "__EFMigrationsHistory" ("MigrationId" TEXT PRIMARY KEY, "ProductVersion" TEXT)`); err != nil {
		t.Fatal(err)
	}
	x.Close()
	sehrAlt := t.TempDir()
	if err := os.WriteFile(filepath.Join(sehrAlt, "library.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{alt, sehrAlt} {
		if _, err := Open(t.Context(), filepath.Join(dir, "jellyfin.db")); !errors.Is(err, errOld) {
			t.Error("zu alte Datenbank muss abgelehnt werden:", err)
		}
	}
	if _, err := os.Stat(filepath.Join(sehrAlt, "jellyfin.db")); err == nil {
		t.Error("neue Datenbank neben library.db angelegt")
	}
	vorletzte := filepath.Join(t.TempDir(), "jellyfin.db") // wie 10.11 bis 12.3
	d, err := Open(t.Context(), vorletzte)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(t.Context(), `DELETE FROM "__EFMigrationsHistory" WHERE "MigrationId" = ?`, lastMigration); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if _, err := Open(t.Context(), vorletzte); err == nil || !strings.Contains(err.Error(), "älter als Jellyfin 12.4") {
		t.Error("Datenbank vor 12.4 muss abgelehnt werden:", err)
	}
	if x, err = sql.Open("sqlite", filepath.Join(alt, "jellyfin.db")); err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	var n int
	if err := x.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table'`).Scan(&n); err != nil || n != 2 {
		t.Error("Tabellen verändert:", n, err)
	}
}

func TestPostgresDDL(t *testing.T) {
	ddl, fk := toPostgres(schemaSQLite)
	for _, w := range []string{`"IsOriginal" boolean NOT NULL DEFAULT FALSE`, `"PremiereDate" timestamptz NULL`, `"RetentionDate" timestamptz NULL`, `"NormalizedUsername" text COLLATE "C" NOT NULL DEFAULT ''`} {
		if !strings.Contains(ddl, w) {
			t.Errorf("fehlt: %s", w)
		}
	}
	if strings.Contains(ddl, "FK_") || strings.Count(fk, "ALTER TABLE") < 20 {
		t.Error("Fremdschlüssel nicht getrennt")
	}
}

// Der Vorrat an vorbereiteten Abfragen ist begrenzt; verdrängt wird die am längsten unbenutzte, aber keine, die gerade jemand benutzt.
func TestPreparedLimit(t *testing.T) {
	each(t, func(t *testing.T, d *DB) {
		text := func(n int) string { return "SELECT CAST(? AS INTEGER) + " + strconv.Itoa(n) }
		ask := func(n int) {
			var got int
			if err := d.QueryRow(t.Context(), text(n), 1).Scan(&got); err != nil || got != n+1 {
				t.Errorf("%d: %d, %v", n, got, err)
			}
		}
		stored := func(n int) bool { _, ok := d.stmts.Load(text(n)); return ok }
		for n := range maxStmts {
			ask(n)
		}
		rows, err := d.Query(t.Context(), "SELECT 1 WHERE 1 = ? UNION ALL SELECT 2", 1)
		if err != nil || !rows.Next() {
			t.Fatal(err)
		}
		if ask(1); stored(0) || !stored(1) {
			t.Error("die am längsten unbenutzte Abfrage ist nicht verdrängt")
		}
		var wg sync.WaitGroup
		for g := range 8 {
			wg.Go(func() {
				for n := range 1500 {
					ask(1) // ständig gebraucht
					ask(n % 600)
					ask(1000 + 2000*g + n)
				}
			})
		}
		wg.Wait()
		count := 0
		d.stmts.Range(func(_, _ any) bool { count++; return true })
		if count > maxStmts || int(d.stmtCount.Load()) != count || !stored(1) {
			t.Errorf("%d vorbereitete Abfragen, gezählt %d", count, d.stmtCount.Load())
		}
		if !rows.Next() || rows.Err() != nil {
			t.Error("Zeilen einer verdrängten Abfrage nicht mehr lesbar", rows.Err())
		}
		rows.Close()
	})
}

func TestReboundLimit(t *testing.T) {
	for n := range 3 * maxRebound {
		if s := Rebind(Postgres, "SELECT ?, "+strconv.Itoa(n)); s != "SELECT $1, "+strconv.Itoa(n) {
			t.Fatal(s)
		}
	}
	n := 0
	rebound.Range(func(_, _ any) bool { n++; return true })
	if n > maxRebound {
		t.Error(n)
	}
}

func BenchmarkQueryRow(b *testing.B) {
	d, err := Open(b.Context(), filepath.Join(b.TempDir(), "jellyfin.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	b.RunParallel(func(p *testing.PB) {
		for n := 0; p.Next(); n++ {
			if err := d.QueryRow(b.Context(), `SELECT ? + `+strconv.Itoa(n%50), 1).Scan(new(int)); err != nil {
				b.Error(err)
			}
		}
	})
}
