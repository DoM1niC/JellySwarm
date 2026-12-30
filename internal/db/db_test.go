package db

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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
