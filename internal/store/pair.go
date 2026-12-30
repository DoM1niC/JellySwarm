package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// PairKey ist ein Schlüssel, mit dem sich andere Server verbinden können.
type PairKey struct {
	ID        string
	Secret    []byte
	URL       string // Adresse dieses Servers, steht mit im Schlüssel
	ForServer string // nur für diesen Server; leer = für jeden
	MaxUses   int    // 0 = beliebig oft
	Uses      int
	Group     bool // wer ihn benutzt, lernt auch die anderen Server des Verbunds kennen
	Shared
	Created, Expires dto.Time
}

// Shared sind die Bibliotheken, die ein anderer Server hier sieht.
type Shared struct {
	All     bool     // alle eigenen, auch künftige
	Folders []dto.ID // sonst nur diese
}

// Peer ist ein Server, der hier einen Zugang hat.
type Peer struct {
	ServerID string
	UserID   dto.ID // sein Konto hier
	Name     string
	Group    bool
	Shared   // Folders ist auch bei All gefüllt: der Stand, der zuletzt am Konto eingestellt wurde
	Created  dto.Time
}

func folderList(l []dto.ID) string {
	b, _ := json.Marshal(append([]dto.ID{}, l...))
	return string(b)
}

// PairKeys liefert die Schlüssel, die sich noch benutzen lassen, jüngste zuerst.
func (s *Store) PairKeys(ctx context.Context) ([]*PairKey, error) {
	var l []*PairKey
	err := s.each(ctx, `SELECT "Id", "Secret", "Url", "ForServer", "MaxUses", "Uses", "IsGroup", "IsAllFolders", "Folders", "DateCreated", "DateExpires" FROM "InstantKeys"
		WHERE "DateExpires" > ? AND ("MaxUses" = 0 OR "Uses" < "MaxUses") ORDER BY "DateCreated" DESC, "Id"`, []any{dto.Now()}, func(r *sql.Rows) error {
		k := &PairKey{}
		var secret, folders string
		if err := r.Scan(&k.ID, &secret, &k.URL, &k.ForServer, &k.MaxUses, &k.Uses, &k.Group, &k.All, &folders, &k.Created, &k.Expires); err != nil {
			return err
		}
		var err error
		if k.Secret, err = hex.DecodeString(secret); err != nil {
			return err
		}
		l = append(l, k)
		return json.Unmarshal([]byte(folders), &k.Folders)
	})
	return l, err
}

// AddPairKey speichert einen neuen Schlüssel und entfernt abgelaufene und verbrauchte.
func (s *Store) AddPairKey(ctx context.Context, k *PairKey) error {
	if _, err := s.DB.Exec(ctx, `DELETE FROM "InstantKeys" WHERE "DateExpires" <= ? OR "MaxUses" > 0 AND "Uses" >= "MaxUses"`, dto.Now()); err != nil {
		return err
	}
	_, err := s.DB.Exec(ctx, `INSERT INTO "InstantKeys" ("Id", "Secret", "Url", "ForServer", "MaxUses", "Uses", "IsGroup", "IsAllFolders", "Folders", "DateCreated", "DateExpires")
		VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`, k.ID, hex.EncodeToString(k.Secret), k.URL, k.ForServer, k.MaxUses, k.Group, k.All, folderList(k.Folders), k.Created, k.Expires)
	return err
}

// UsePairKey zählt eine Benutzung; false heißt, der Schlüssel ist inzwischen verbraucht oder zurückgezogen.
func (s *Store) UsePairKey(ctx context.Context, id string) (bool, error) {
	r, err := s.DB.Exec(ctx, `UPDATE "InstantKeys" SET "Uses" = "Uses" + 1 WHERE "Id" = ? AND ("MaxUses" = 0 OR "Uses" < "MaxUses")`, id)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// DeletePairKey zieht einen Schlüssel zurück. Verbindungen, die mit ihm entstanden sind, bleiben.
func (s *Store) DeletePairKey(ctx context.Context, id string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM "InstantKeys" WHERE "Id" = ?`, id)
	return err
}

// Peers liefert die Server mit Zugang. Wessen Konto gelöscht wurde, der hat keinen mehr.
func (s *Store) Peers(ctx context.Context) ([]*Peer, error) {
	var l []*Peer
	err := s.each(ctx, `SELECT p."ServerId", p."UserId", p."Name", p."IsGroup", p."IsAllFolders", p."Folders", p."DateCreated" FROM "InstantPeers" p
		WHERE EXISTS (SELECT 1 FROM "Users" u WHERE u."Id" = p."UserId") ORDER BY p."Name", p."ServerId"`, nil, func(r *sql.Rows) error {
		p := &Peer{}
		var folders string
		if err := r.Scan(&p.ServerID, &p.UserID, &p.Name, &p.Group, &p.All, &folders, &p.Created); err != nil {
			return err
		}
		l = append(l, p)
		return json.Unmarshal([]byte(folders), &p.Folders)
	})
	return l, err
}

// SavePeer hält den Zugang eines Servers fest.
func (s *Store) SavePeer(ctx context.Context, p *Peer) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO "InstantPeers" ("ServerId", "UserId", "Name", "IsGroup", "IsAllFolders", "Folders", "DateCreated") VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT ("ServerId") DO UPDATE SET "UserId" = excluded."UserId", "Name" = excluded."Name", "IsGroup" = excluded."IsGroup", "IsAllFolders" = excluded."IsAllFolders",
		"Folders" = excluded."Folders"`, p.ServerID, p.UserID, p.Name, p.Group, p.All, folderList(p.Folders), p.Created)
	return err
}

// DeletePeer vergisst den Zugang eines Servers; das Konto entfernt der Aufrufer.
func (s *Store) DeletePeer(ctx context.Context, serverID string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM "InstantPeers" WHERE "ServerId" = ?`, serverID)
	return err
}
