package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// ErrNameTaken meldet einen Benutzernamen, den es (ohne Rücksicht auf Groß-/Kleinschreibung) schon gibt.
var ErrNameTaken = errors.New("Benutzername schon vergeben")

// userWrites ordnet Änderungen an Konten. SaveUser schreibt den ganzen Datensatz; ohne Reihenfolge ginge von zwei gleichzeitigen
// Änderungen eine verloren, und Prüfungen wie „letzter Administrator“ wären umgehbar.
var userWrites sync.Mutex

func (s *Store) nameFree(ctx context.Context, u *User) error {
	var n int
	if err := s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM "Users" WHERE "NormalizedUsername" = ? AND "Id" <> ?`, strings.ToUpper(u.Name), u.ID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrNameTaken
	}
	return nil
}

// AddUser speichert einen neuen Benutzer, wenn sein Name frei ist.
func (s *Store) AddUser(ctx context.Context, u *User) error {
	userWrites.Lock()
	defer userWrites.Unlock()
	if err := s.nameFree(ctx, u); err != nil {
		return err
	}
	return s.SaveUser(ctx, u)
}

// UpdateUser liest einen Benutzer, lässt f ihn ändern und speichert ihn, ohne dass eine andere Änderung dazwischenkommt. Ein Fehler von f
// verwirft alles. f darf lesen, aber selbst kein Konto ändern. Gibt es den Benutzer nicht, ist das Ergebnis nil.
func (s *Store) UpdateUser(ctx context.Context, id dto.ID, f func(u *User) error) (*User, error) {
	userWrites.Lock()
	defer userWrites.Unlock()
	u, err := s.User(ctx, id)
	if err != nil || u == nil {
		return nil, err
	}
	name := u.Name
	if err := f(u); err != nil {
		return nil, err
	}
	if u.Name != name {
		if err := s.nameFree(ctx, u); err != nil {
			return nil, err
		}
	}
	return u, s.SaveUser(ctx, u)
}

// RemoveUser löscht einen Benutzer, wenn check nichts dagegen hat; all sind alle Konten. Gibt es ihn nicht, ist das Ergebnis nil.
func (s *Store) RemoveUser(ctx context.Context, id dto.ID, check func(u *User, all []*User) error) (*User, error) {
	userWrites.Lock()
	defer userWrites.Unlock()
	l, err := s.Users(ctx)
	if err != nil {
		return nil, err
	}
	for _, u := range l {
		if u.ID == id {
			if err := check(u, l); err != nil {
				return nil, err
			}
			return u, s.DeleteUser(ctx, id)
		}
	}
	return nil, nil
}

// LoginDone setzt den Zähler der Fehlversuche zurück und hält mit session auch die Zeit der Anmeldung fest.
func (s *Store) LoginDone(ctx context.Context, id dto.ID, session bool) error {
	userWrites.Lock()
	defer userWrites.Unlock()
	if session {
		return s.TouchUser(ctx, id, true)
	}
	_, err := s.DB.Exec(ctx, `UPDATE "Users" SET "InvalidLoginAttemptCount" = 0 WHERE "Id" = ?`, id)
	return err
}

// LoginFailed ist FailedLogin in der Reihenfolge der übrigen Änderungen.
func (s *Store) LoginFailed(ctx context.Context, id dto.ID) (int, error) {
	userWrites.Lock()
	defer userWrites.Unlock()
	return s.FailedLogin(ctx, id)
}

// DeviceOptions liest den eigenen Namen eines Geräts; nil, wenn nie einer vergeben wurde.
func (s *Store) DeviceOptions(ctx context.Context, deviceID string) (*dto.DeviceOptionsDto, error) {
	d := &dto.DeviceOptionsDto{}
	err := s.DB.QueryRow(ctx, `SELECT "Id", "DeviceId", "CustomName" FROM "DeviceOptions" WHERE "DeviceId" = ?`, deviceID).Scan(&d.Id, &d.DeviceId, str{&d.CustomName})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return d, nil
}
