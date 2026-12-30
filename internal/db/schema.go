package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
)

// lastMigration ist der letzte Schemastand von Jellyfin 12.4, den dieser Server versteht.
const lastMigration = "20261002210711_MakeOwnerIdIndexesPartial"

// errOld: Bis 10.10 lag die Mediathek in library.db, daneben gab es jellyfin.db schon mit Benutzern und der Liste der Umstellungen.
var errOld = errors.New("die Datenbank ist älter als Jellyfin 10.11; bitte erst einmal mit Jellyfin 12.4 starten, damit sie umgestellt wird")

func (d *DB) prepareSchema(ctx context.Context) error {
	var vorhanden, verlauf int
	pruef := `SELECT COUNT(CASE WHEN name = 'BaseItems' THEN 1 END), COUNT(CASE WHEN name = '__EFMigrationsHistory' THEN 1 END) FROM sqlite_master WHERE type = 'table'`
	if d.dialect == Postgres {
		pruef = `SELECT COUNT(CASE WHEN table_name = 'BaseItems' THEN 1 END), COUNT(CASE WHEN table_name = '__EFMigrationsHistory' THEN 1 END) FROM information_schema.tables WHERE table_schema = current_schema()`
	}
	if err := d.write.QueryRowContext(ctx, pruef).Scan(&vorhanden, &verlauf); err != nil {
		return err
	}
	if vorhanden == 0 && verlauf > 0 {
		return errOld
	}
	if vorhanden == 0 {
		slog.Info("Datenbank wird angelegt")
		if err := d.createSchema(ctx); err != nil {
			return fmt.Errorf("Datenbank anlegen: %w", err)
		}
	} else if err := d.checkVersion(ctx); err != nil {
		return err
	}
	eigene := schemaInstant
	if d.dialect == Postgres {
		eigene, _ = toPostgres(eigene)
	}
	_, err := d.write.ExecContext(ctx, eigene)
	return err
}

func (d *DB) checkVersion(ctx context.Context) error {
	rows, err := d.write.QueryContext(ctx, `SELECT "MigrationId" FROM "__EFMigrationsHistory"`)
	if err != nil {
		return errOld
	}
	defer rows.Close()
	bekannt := map[string]bool{}
	for _, z := range strings.Fields(migrationsEF) {
		id, _, _ := strings.Cut(z, "|")
		bekannt[id] = true
	}
	aktuell := false
	var neuer []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		aktuell = aktuell || id == lastMigration
		if !bekannt[id] && id > lastMigration {
			neuer = append(neuer, id)
		}
	}
	if !aktuell {
		return errors.New("die Datenbank ist älter als Jellyfin 12.4; bitte erst einmal mit Jellyfin 12.4 starten, damit sie umgestellt wird")
	}
	if len(neuer) > 0 {
		return fmt.Errorf("die Datenbank stammt von einem neueren Jellyfin als 12.4 (%s); dieser Server würde sie womöglich beschädigen", strings.Join(neuer, ", "))
	}
	return rows.Err()
}

func (d *DB) createSchema(ctx context.Context) error {
	tx, err := d.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ddl, danach := schemaSQLite, ""
	if d.dialect == Postgres {
		ddl, danach = toPostgres(schemaSQLite)
	}
	if _, err := tx.ExecContext(ctx, ddl); err != nil {
		return err
	}
	if danach != "" {
		if _, err := tx.ExecContext(ctx, danach); err != nil {
			return err
		}
	}
	// Die Liste der Umstellungen gehört dazu, damit auch das Original diese Datenbank öffnen kann.
	for _, z := range strings.Fields(migrationsEF) {
		id, version, _ := strings.Cut(z, "|")
		if _, err := tx.ExecContext(ctx, Rebind(d.dialect, `INSERT INTO "__EFMigrationsHistory" ("MigrationId", "ProductVersion") VALUES (?, ?)`), id, version); err != nil {
			return err
		}
	}
	const platzhalter = "This is a placeholder item for UserData that has been detached from its original item"
	if _, err := tx.ExecContext(ctx, Rebind(d.dialect, `INSERT INTO "BaseItems" ("Id", "Type", "Name", "CleanName", "IsFolder", "IsInMixedFolder", "IsLocked", "IsMovie", "IsRepeat", "IsSeries", "IsVirtualItem")
		VALUES (?, 'PLACEHOLDER', ?, ?, FALSE, FALSE, FALSE, FALSE, FALSE, FALSE, FALSE)`), "00000000-0000-0000-0000-000000000001", platzhalter, strings.ToLower(platzhalter)); err != nil {
		return err
	}
	return tx.Commit()
}

var (
	reTable  = regexp.MustCompile(`^CREATE TABLE IF NOT EXISTS "(\w+)"`)
	reColumn = regexp.MustCompile(`^,?\s*"(\w+)" (TEXT|INTEGER|REAL|BLOB)\b(.*)$`)
	reFK     = regexp.MustCompile(`^\s*CONSTRAINT "FK_`)
	reGUID   = regexp.MustCompile(`^(Id|ItemId|UserId|ParentId|OwnerId|ChannelId|SeriesId|SeasonId|TopParentId|PrimaryVersionId|ItemValueId|PeopleId|ParentItemId|ChildId)$`)
	reDate   = regexp.MustCompile(`^(Date[A-Z]\w*|\w+Date|LastModified|Timestamp|ImageDateModified)$`)
	reBool   = regexp.MustCompile(`^(Is[A-Z]\w*|Enable[A-Z]\w*|Show[A-Z]\w*|Remember[A-Z]\w*|Played|Likes|DisplayCollectionsView|DisplayMissingEpisodes|HidePlayedInLatest|MustUpdatePassword|PlayDefaultAudioTrack)$`)
)

// toPostgres übersetzt das SQLite-Schema: GUIDs werden uuid, Zeiten timestamptz, Wahrheitswerte boolean.
// Fremdschlüssel kommen getrennt zurück, weil PostgreSQL die Zieltabellen schon kennen muss.
func toPostgres(ddl string) (tabellen, fremdschluessel string) {
	// Spalten, die SQLite per ALTER TABLE angehängt hat, stehen mitten in der Zeile
	ddl = regexp.MustCompile(`(NULL(?: DEFAULT [^,\n]+)?), "`).ReplaceAllString(ddl, "$1,\n    \"")
	var b, fk strings.Builder
	tabelle := ""
	var zeilen []string
	fertig := func() {
		for i := range zeilen {
			zeilen[i] = strings.TrimSuffix(strings.TrimSpace(zeilen[i]), ",")
		}
		b.WriteString(strings.Join(zeilen, ",\n  "))
		b.WriteString("\n);\n")
		zeilen = nil
	}
	for _, z := range strings.Split(ddl, "\n") {
		if m := reTable.FindStringSubmatch(z); m != nil {
			tabelle = m[1]
			b.WriteString(`CREATE TABLE IF NOT EXISTS "` + tabelle + "\" (\n  ")
			continue
		}
		if tabelle == "" {
			b.WriteString(z + "\n")
			continue
		}
		t := strings.TrimSpace(z)
		if t == "" {
			continue
		}
		if t == ");" {
			fertig()
			tabelle = ""
			continue
		}
		ende := strings.HasSuffix(t, ");") && !strings.HasPrefix(t, "CONSTRAINT")
		if ende {
			t = strings.TrimSuffix(t, ");")
		}
		if reFK.MatchString(t) {
			fmt.Fprintf(&fk, "ALTER TABLE \"%s\" ADD %s;\n", tabelle, strings.TrimSuffix(t, ","))
		} else if m := reColumn.FindStringSubmatch(t); m != nil {
			zeilen = append(zeilen, `"`+m[1]+`" `+pgColumn(tabelle, m[1], m[2], m[3]))
		} else {
			zeilen = append(zeilen, t)
		}
		if ende {
			fertig()
			tabelle = ""
		}
	}
	return b.String(), fk.String()
}

func pgColumn(tabelle, name, typ, rest string) string {
	rest = strings.TrimSuffix(strings.TrimSpace(rest), ",")
	switch typ {
	case "TEXT":
		switch {
		case tabelle+"."+name == "InstantServers.RemoteServerId", tabelle+"."+name == "InstantPeers.ServerId", tabelle+"."+name == "InstantKeys.Id": // im Programm Text
		case reGUID.MatchString(name) && tabelle != "ActivityLogs", tabelle == "ActivityLogs" && name == "UserId":
			return "uuid " + rest
		case reDate.MatchString(name):
			return "timestamptz " + rest
		}
		return `text COLLATE "C" ` + rest
	case "INTEGER":
		if strings.Contains(rest, "AUTOINCREMENT") {
			return "bigint GENERATED BY DEFAULT AS IDENTITY " + strings.Replace(rest, "AUTOINCREMENT", "", 1)
		}
		if reBool.MatchString(name) || tabelle == "Permissions" && name == "Value" {
			return "boolean " + strings.Replace(strings.Replace(rest, "DEFAULT 0", "DEFAULT FALSE", 1), "DEFAULT 1", "DEFAULT TRUE", 1)
		}
		return "bigint " + rest
	case "REAL":
		return "double precision " + rest
	}
	return "bytea " + rest
}

func jsonStrings(s []string) string {
	if s == nil {
		return "[]"
	}
	b, _ := json.Marshal(s)
	return string(b)
}
