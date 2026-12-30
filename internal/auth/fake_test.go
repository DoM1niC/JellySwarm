package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// memUsers ist die Nutzerdatenbank der Tests.
type memUsers struct {
	mu     sync.Mutex
	m      map[dto.ID]*User
	access map[dto.ID]Access
	images map[dto.ID]Image
	logins int
}

func newUsers(list ...User) *memUsers {
	m := &memUsers{m: map[dto.ID]*User{}, access: map[dto.ID]Access{}, images: map[dto.ID]Image{}}
	for _, u := range list {
		if u.ID.IsEmpty() {
			u.ID = dto.NewID()
		}
		u.EnableRemoteAccess = true
		m.m[u.ID] = &u
	}
	return m
}

func (m *memUsers) with(id dto.ID, fn func(*User)) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.m[id]
	if u == nil {
		return nil, nil
	}
	if fn != nil {
		fn(u)
	}
	c := *u
	return &c, nil
}

func (m *memUsers) ByID(_ context.Context, id dto.ID) (*User, error) { return m.with(id, nil) }

func (m *memUsers) ByName(_ context.Context, name string) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.m {
		if strings.EqualFold(u.Name, name) {
			c := *u
			return &c, nil
		}
	}
	return nil, nil
}

func (m *memUsers) Create(ctx context.Context, n NewUser) (*User, error) {
	if u, _ := m.ByName(ctx, n.Name); u != nil {
		return nil, errors.New("gibt es schon")
	}
	u := &User{ID: dto.NewID(), Name: n.Name, Password: n.Password, AuthProviderID: n.AuthProviderID,
		PasswordResetProviderID: n.PasswordResetProviderID, IsAdmin: dto.V(n.Access.Admin), EnableRemoteAccess: true}
	m.mu.Lock()
	m.m[u.ID], m.access[u.ID] = u, n.Access
	m.mu.Unlock()
	return m.with(u.ID, nil)
}

func (m *memUsers) Rename(_ context.Context, id dto.ID, name string) error {
	_, err := m.with(id, func(u *User) { u.Name = name })
	return err
}

func (m *memUsers) All(context.Context) (l []*User, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.m {
		c := *u
		l = append(l, &c)
	}
	return l, nil
}

func (m *memUsers) SetDisplayName(_ context.Context, id dto.ID, name string) error {
	_, err := m.with(id, func(u *User) { u.DisplayName = name })
	return err
}

func (m *memUsers) SavePassword(_ context.Context, id dto.ID, hash string) error {
	_, err := m.with(id, func(u *User) { u.Password = hash })
	return err
}

func (m *memUsers) SetAuthProvider(_ context.Context, id dto.ID, p string) error {
	_, err := m.with(id, func(u *User) { u.AuthProviderID = p })
	return err
}

func (m *memUsers) SetAccess(_ context.Context, id dto.ID, a Access) error {
	_, err := m.with(id, func(u *User) {
		m.access[id] = a
		if a.Admin != nil {
			u.IsAdmin = *a.Admin
		}
	})
	return err
}

func (m *memUsers) SetImage(_ context.Context, id dto.ID, img Image) error {
	_, err := m.with(id, func(u *User) { u.HasImage = true; m.images[id] = img })
	return err
}

func (m *memUsers) DeleteImage(_ context.Context, id dto.ID) error {
	_, err := m.with(id, func(u *User) { u.HasImage = false; delete(m.images, id) })
	return err
}

func (m *memUsers) LoginSucceeded(_ context.Context, id dto.ID, _ bool) error {
	_, err := m.with(id, func(u *User) { u.InvalidLogins = 0; m.logins++ })
	return err
}

func (m *memUsers) LoginFailed(_ context.Context, id dto.ID) (int, error) {
	u, err := m.with(id, func(u *User) { u.InvalidLogins++ })
	return u.InvalidLogins, err
}

func (m *memUsers) Lock(_ context.Context, id dto.ID) error {
	_, err := m.with(id, func(u *User) { u.IsDisabled = true })
	return err
}

func (m *memUsers) get(t *testing.T, name string) User {
	t.Helper()
	u, _ := m.ByName(t.Context(), name)
	if u == nil {
		t.Fatalf("Nutzer %q fehlt", name)
	}
	return *u
}

func (m *memUsers) count() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.m) }

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func wantErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("Fehler %v, erwartet %v", err, want)
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// quickHash ist ein gültiger Hash mit wenigen Runden, damit Tests schnell bleiben.
func quickHash(password string) string {
	h := PasswordHash{ID: "PBKDF2-SHA512", Params: []HashParam{{"iterations", "1000"}}, Salt: []byte("0123456789abcdef")}
	h.Hash = must(h.derive(password))
	return h.String()
}
