package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// RemoteServer ist ein verbundener Server, dessen Bibliotheken hier erscheinen.
type RemoteServer struct {
	ID        dto.ID // aus ServerID gebildet, damit er nach dem Entfernen und Wiederverbinden derselbe ist
	Name      string
	URL       string // so erreicht ihn dieser Server
	PublicURL string // so erreichen ihn die Clients; leer = wie URL
	Token     string // Zugang auf dem anderen Server; geht nie an Clients
	UserID    dto.ID // Benutzer dort
	UserName  string
	ServerID  string // seine eigene Kennung
	Version   string
	Mode      string // auto, direct, proxy
	Enabled   bool
	Instant   bool // läuft mit diesem Server, nicht mit dem Original
	Libraries []RemoteLibrary
	Created   dto.Time
	LastSync  dto.Time
	LastError string
}

// RemoteLibrary ist eine Bibliothek auf dem anderen Server.
type RemoteLibrary struct {
	ID     dto.ID
	Name   string
	Type   string `json:",omitempty"` // movies, tvshows, …; leer = gemischt
	Title  string `json:",omitempty"` // Name hier; leer = wie dort
	Hidden bool   `json:",omitempty"` // wird nicht übernommen
}

// RemoteLink verbindet einen Eintrag hier mit dem auf dem anderen Server.
type RemoteLink struct {
	ItemID, Server dto.ID
	Key            string // Kennung dort, bei Bibliotheken mit Vorsatz
	Etag           string
}

const remoteService = "instant:"

// SetRemote kennzeichnet einen Eintrag als Teil eines verbundenen Servers. Die Spalten nutzt das Original nur für Live-TV.
func (i *Item) SetRemote(server dto.ID, key string) {
	i.ExternalServiceID, i.ExternalID = remoteService+server.String(), key
}

// Remote nennt den verbundenen Server eines Eintrags und dessen Kennung dort.
func (i *Item) Remote() (server dto.ID, key string, ok bool) {
	s, ok := strings.CutPrefix(i.ExternalServiceID, remoteService)
	if !ok {
		return dto.EmptyID, "", false
	}
	server, err := dto.ParseID(s)
	return server, i.ExternalID, err == nil
}

// RemoteServers liefert die verbundenen Server nach Namen.
func (s *Store) RemoteServers(ctx context.Context) ([]*RemoteServer, error) {
	var l []*RemoteServer
	err := s.each(ctx, `SELECT "Id", "Name", "Url", "PublicUrl", "AccessToken", "RemoteUserId", "RemoteUserName", "RemoteServerId", "Version", "Mode", "IsEnabled", "IsInstant",
		"Libraries", "DateCreated", "DateLastSync", "LastError" FROM "InstantServers" ORDER BY "Name", "Id"`, nil, func(r *sql.Rows) error {
		x := &RemoteServer{}
		var libs string
		if err := r.Scan(&x.ID, &x.Name, &x.URL, &x.PublicURL, &x.Token, &x.UserID, &x.UserName, &x.ServerID, &x.Version, &x.Mode, &x.Enabled, &x.Instant,
			&libs, &x.Created, &x.LastSync, &x.LastError); err != nil {
			return err
		}
		l = append(l, x)
		return json.Unmarshal([]byte(libs), &x.Libraries)
	})
	return l, err
}

// SaveRemoteServer legt einen verbundenen Server an oder ändert ihn.
func (s *Store) SaveRemoteServer(ctx context.Context, x *RemoteServer) error {
	libs, err := json.Marshal(append([]RemoteLibrary{}, x.Libraries...))
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO "InstantServers" ("Id", "Name", "Url", "PublicUrl", "AccessToken", "RemoteUserId", "RemoteUserName", "RemoteServerId", "Version", "Mode",
		"IsEnabled", "IsInstant", "Libraries", "DateCreated", "DateLastSync", "LastError") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT ("Id") DO UPDATE SET "Name" = excluded."Name", "Url" = excluded."Url", "PublicUrl" = excluded."PublicUrl", "AccessToken" = excluded."AccessToken",
		"RemoteUserId" = excluded."RemoteUserId", "RemoteUserName" = excluded."RemoteUserName", "RemoteServerId" = excluded."RemoteServerId", "Version" = excluded."Version",
		"Mode" = excluded."Mode", "IsEnabled" = excluded."IsEnabled", "IsInstant" = excluded."IsInstant", "Libraries" = excluded."Libraries",
		"DateLastSync" = excluded."DateLastSync", "LastError" = excluded."LastError"`,
		x.ID, x.Name, x.URL, x.PublicURL, x.Token, x.UserID, x.UserName, x.ServerID, x.Version, x.Mode, x.Enabled, x.Instant, string(libs), x.Created, x.LastSync, x.LastError)
	return err
}

// DeleteRemoteServer vergisst einen verbundenen Server; seine Einträge entfernt vorher der Abgleich.
func (s *Store) DeleteRemoteServer(ctx context.Context, id dto.ID) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM "InstantServers" WHERE "Id" = ?`, id)
	return err
}

func (s *Store) remoteLinks(ctx context.Context, where string, args ...any) ([]RemoteLink, error) {
	var l []RemoteLink
	err := s.each(ctx, `SELECT r."ItemId", r."ServerKey", r."RemoteKey", r."Etag" FROM "InstantRemoteItems" r JOIN "BaseItems" e ON e."Id" = r."ItemId" WHERE `+where, args, func(r *sql.Rows) error {
		var x RemoteLink
		err := r.Scan(&x.ItemID, &x.Server, &x.Key, &x.Etag)
		l = append(l, x)
		return err
	})
	return l, err
}

// RemoteLinks liefert alles, was von einem Server übernommen ist und hier noch vorhanden ist.
func (s *Store) RemoteLinks(ctx context.Context, server dto.ID) ([]RemoteLink, error) {
	return s.remoteLinks(ctx, `r."ServerKey" = ?`, server)
}

// RemoteLink liefert die Verbindung eines Eintrags; nil, wenn er diesem Server gehört.
func (s *Store) RemoteLink(ctx context.Context, item dto.ID) (*RemoteLink, error) {
	l, err := s.remoteLinks(ctx, `r."ItemId" = ?`, item)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return &l[0], nil
}

// FixRemoteKeys berichtigt Schlüssel von Serien und Staffeln eines Servers. Frühere Fassungen haben sie beim Laden eines Bildes verstellt,
// danach waren Staffeln und Folgen nicht mehr zu finden.
func (s *Store) FixRemoteKeys(ctx context.Context, server dto.ID) error {
	var l []*Item
	err := s.each(ctx, `SELECT "Id", "Type", "PresentationUniqueKey", "SeriesId", "IndexNumber" FROM "BaseItems" WHERE "ExternalServiceId" = ? AND "Type" IN (?, ?)`,
		[]any{remoteService + server.String(), TypeName(dto.BaseItemKindSeries), TypeName(dto.BaseItemKindSeason)}, func(r *sql.Rows) error {
			i, kind, key, n := &Item{}, "", sql.NullString{}, sql.NullInt64{}
			if err := r.Scan(&i.ID, &kind, &key, &i.SeriesID, &n); err != nil {
				return err
			}
			i.Kind = dto.BaseItemKindSeries
			if kind != TypeName(i.Kind) {
				i.Kind = dto.BaseItemKindSeason
			}
			if n.Valid {
				i.IndexNumber = dto.P(int(n.Int64))
			}
			var series *Item
			if !i.SeriesID.IsEmpty() {
				series = &Item{PresentationUniqueKey: i.SeriesID.String()}
			}
			if i.PresentationUniqueKey = PresentationKey(i, series, false, "", nil); i.PresentationUniqueKey != key.String {
				l = append(l, i)
			}
			return nil
		})
	for _, i := range l {
		if err == nil {
			_, err = s.DB.Exec(ctx, `UPDATE "BaseItems" SET "PresentationUniqueKey" = ? WHERE "Id" = ?`, i.PresentationUniqueKey, i.ID)
		}
	}
	return err
}

// SaveRemoteLinks merkt sich übernommene Einträge und ihren Stand.
func (s *Store) SaveRemoteLinks(ctx context.Context, l ...RemoteLink) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		for _, x := range l {
			if _, err := tx.Exec(ctx, `DELETE FROM "InstantRemoteItems" WHERE "ServerKey" = ? AND "RemoteKey" = ? AND "ItemId" <> ?`, x.Server, x.Key, x.ItemID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO "InstantRemoteItems" ("ItemId", "ServerKey", "RemoteKey", "Etag") VALUES (?, ?, ?, ?)
				ON CONFLICT ("ItemId") DO UPDATE SET "ServerKey" = excluded."ServerKey", "RemoteKey" = excluded."RemoteKey", "Etag" = excluded."Etag"`, x.ItemID, x.Server, x.Key, x.Etag); err != nil {
				return err
			}
		}
		return nil
	})
}

// ForgetRemoteLinks entfernt Verbindungen, deren Einträge es nicht mehr gibt, etwa weil das Original zwischendurch gelaufen ist.
func (s *Store) ForgetRemoteLinks(ctx context.Context) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM "InstantRemoteItems" WHERE NOT EXISTS (SELECT 1 FROM "BaseItems" e WHERE e."Id" = "InstantRemoteItems"."ItemId")`)
	return err
}
