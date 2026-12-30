package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/auth"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/remote"
	"git.3dns.eu/3DNS/instant-server/internal/session"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Verbinden mit Schlüssel. Ablauf und Absicherung stehen in internal/remote/pair.go.
func registerPairRoutes(admin []string) {
	legacy = append(legacy,
		ContractRoute{"GET", "/Instant/Keys", "GetPairKeys", admin},
		ContractRoute{"POST", "/Instant/Keys", "CreatePairKey", admin},
		ContractRoute{"DELETE", "/Instant/Keys/{keyId}", "DeletePairKey", admin},
		ContractRoute{"POST", "/Instant/Join", "JoinWithKey", admin},
		ContractRoute{"POST", "/Instant/Pair", "PairServer", nil}, // weist sich mit dem Schlüssel aus
		// Nur für verbundene Server
		ContractRoute{"GET", "/Instant/Peers", "GetPeers", angemeldet},
		ContractRoute{"POST", "/Instant/Peers/Leave", "LeavePeer", angemeldet},
		ContractRoute{"POST", "/Instant/Peers/{serverId}/Introduce", "IntroducePeer", angemeldet},
		ContractRoute{"POST", "/Instant/Peers/{serverId}/Invite", "InvitePeer", angemeldet},
	)
}

// accessDto beschreibt, was ein anderer Server hier sieht.
type accessDto struct {
	UserId                dto.ID
	IsGroup, AllLibraries bool
	Libraries             dto.List[dto.ID]
}

type pairKeyDto struct {
	Id                       string
	Uses                     int
	IsGroup, AllLibraries    bool
	Libraries                dto.List[dto.ID]
	DateCreated, DateExpires dto.Time
	Key                      string `json:",omitzero"` // nur in der Antwort auf das Erzeugen
}

func keyDto(k *store.PairKey) pairKeyDto {
	return pairKeyDto{Id: k.ID, Uses: k.Uses, IsGroup: k.Group, AllLibraries: k.All, Libraries: append(dto.List[dto.ID]{}, k.Folders...), DateCreated: k.Created, DateExpires: k.Expires}
}

func (s *Server) registerPair() {
	s.Remote.Host = pairHost{s}
	s.on("GetPairKeys", func(c *Ctx) error {
		ctx := c.R.Context()
		type library struct {
			Id   dto.ID
			Name string
		}
		var r struct {
			Url       string
			Keys      dto.List[pairKeyDto]
			Libraries dto.List[library]
		}
		r.Keys, r.Libraries = dto.List[pairKeyDto]{}, dto.List[library]{}
		var err error
		if r.Url, err = s.Remote.OwnURL(ctx); err != nil {
			return err
		}
		keys, err := s.Store.PairKeys(ctx)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if k.ForServer == "" { // Einladungen im Verbund stellt der Server selbst aus
				r.Keys = append(r.Keys, keyDto(k))
			}
		}
		own, err := s.Remote.OwnLibraries(ctx)
		if err != nil {
			return err
		}
		for _, i := range own {
			r.Libraries = append(r.Libraries, library{i.ID, i.Name})
		}
		return c.JSON(r)
	})
	shared := func(l *[]dto.ID) store.Shared {
		if l == nil {
			return store.Shared{All: true}
		}
		return store.Shared{Folders: *l}
	}
	s.on("CreatePairKey", func(c *Ctx) error {
		in := struct {
			Url       string
			Hours     int
			IsGroup   bool
			Libraries *[]dto.ID // fehlt = alle eigenen, auch künftige
		}{Hours: 24, IsGroup: true}
		if err := c.Body(&in); err != nil {
			return err
		}
		text, k, err := s.Remote.CreateKey(c.R.Context(), remote.KeyOptions{Url: in.Url, Hours: in.Hours, Group: in.IsGroup, Shared: shared(in.Libraries)})
		if err != nil {
			return s.settingsError(c, err)
		}
		d := keyDto(k)
		d.Key = text
		c.W.Header().Set("Cache-Control", "no-store")
		return c.JSON(d)
	})
	s.on("DeletePairKey", func(c *Ctx) error {
		if err := s.Store.DeletePairKey(c.R.Context(), c.path["keyid"]); err != nil {
			return err
		}
		return c.NoContent()
	})
	s.on("JoinWithKey", func(c *Ctx) error {
		in := struct {
			Key, Url  string
			IsGroup   bool
			Libraries *[]dto.ID
		}{IsGroup: true}
		if err := c.Body(&in); err != nil {
			return err
		}
		// Ein Abbruch mittendrin ließe eine halbe Verbindung zurück.
		l, err := s.Remote.Join(context.WithoutCancel(c.R.Context()), remote.JoinOptions{Key: in.Key, Url: in.Url, Group: in.IsGroup, Shared: shared(in.Libraries)})
		if err != nil {
			return s.settingsError(c, err)
		}
		return c.JSON(append(dto.List[remote.Joined]{}, l...))
	})
	s.on("PairServer", func(c *Ctx) error {
		var in remote.PairRequest
		if err := limitedBody(c, smallBody, &in); err != nil {
			return err
		}
		a, err := s.Remote.Accept(context.WithoutCancel(c.R.Context()), in)
		if err != nil {
			s.Log.Warn("Verbindung mit Schlüssel abgelehnt", "von", clientIP(c), "fehler", err)
			if !remote.Refused(err) {
				return err
			}
			return Bad(err.Error())
		}
		return c.JSON(a)
	})
	peer := func(f func(c *Ctx, p *store.Peer) error) Handler {
		return func(c *Ctx) error {
			p, err := s.Remote.PeerOf(c.R.Context(), c.User())
			if err != nil {
				return err
			}
			if p == nil {
				return ErrForbidden
			}
			return f(c, p)
		}
	}
	s.on("GetPeers", peer(func(c *Ctx, p *store.Peer) error {
		l, err := s.Remote.Members(c.R.Context(), p)
		if err != nil {
			return err
		}
		return c.JSON(struct{ Members dto.List[remote.Member] }{l})
	}))
	s.on("LeavePeer", peer(func(c *Ctx, p *store.Peer) error {
		if err := s.Remote.Leave(context.WithoutCancel(c.R.Context()), p); err != nil {
			return err
		}
		return c.NoContent()
	}))
	invite := func(f func(ctx context.Context, p *store.Peer, serverID string) (string, error)) Handler {
		return peer(func(c *Ctx, p *store.Peer) error {
			k, err := f(c.R.Context(), p, c.ID("serverId").String())
			if errors.Is(err, remote.ErrUnknown) {
				return ErrNotFound
			}
			if err != nil {
				s.Log.Warn("Server nicht miteinander bekannt gemacht", "auf_wunsch_von", p.Name, "fehler", err)
				return &Error{Status: http.StatusBadGateway}
			}
			c.W.Header().Set("Cache-Control", "no-store")
			return c.JSON(struct{ Key string }{k})
		})
	}
	s.on("IntroducePeer", invite(s.Remote.Introduce))
	s.on("InvitePeer", invite(s.Remote.Invite))
}

// pairHost verwaltet die Konten anderer Server.
type pairHost struct{ s *Server }

// peerName macht aus dem Namen eines Servers einen zulässigen Benutzernamen.
func peerName(name string, n int) string {
	t := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r == ' ' || auth.ValidUsername(string(r)) || r == '.' {
			return r
		}
		return ' '
	}, name)), " ")
	if t = strings.TrimSpace("Server " + t); n > 1 {
		t += " " + strconv.Itoa(n)
	}
	return t
}

func (h pairHost) Grant(ctx context.Context, user dto.ID, name, device string, folders []dto.ID) (*store.User, string, error) {
	s := h.s
	u, err := s.Store.User(ctx, user)
	if err != nil {
		return nil, "", err
	}
	if u == nil {
		if u, err = h.create(ctx, name); err != nil {
			return nil, "", err
		}
	}
	if err := h.Share(ctx, u.ID, folders); err != nil {
		return nil, "", err
	}
	a, err := s.loginSession(ctx, u, session.Info{Client: "Instant Server", Version: Version, DeviceID: device, Device: name})
	return u, a.AccessToken, err
}

// create legt ein Konto an, mit dem sich niemand mit Passwort anmelden kann, weil es niemand kennt.
func (h pairHost) create(ctx context.Context, name string) (*store.User, error) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	hash, err := auth.HashPassword(hex.EncodeToString(secret))
	if err != nil {
		return nil, err
	}
	for n := 1; n <= 100; n++ {
		u := store.NewUser(peerName(name, n))
		u.Password = hash
		p := &u.Policy
		p.IsHidden, p.EnableAllFolders, p.EnabledFolders = true, false, []dto.ID{}
		p.EnableUserPreferenceAccess, p.EnableLiveTvAccess, p.EnableSharedDeviceControl, p.SyncPlayAccess = false, false, false, dto.SyncPlayUserAccessTypeNone
		err := h.s.Store.AddUser(ctx, u)
		if errors.Is(err, store.ErrNameTaken) {
			continue
		}
		if err != nil {
			return nil, err
		}
		h.s.Bus.Publish(event.UserChanged{User: u, Created: true})
		return u, nil
	}
	return nil, fmt.Errorf("Für „%s“ ist kein Benutzername mehr frei", name)
}

func (h pairHost) Share(ctx context.Context, user dto.ID, folders []dto.ID) error {
	return h.s.accounts().SetAccess(ctx, user, auth.Access{AllFolders: dto.P(false), Folders: folders})
}

func (h pairHost) Settle(ctx context.Context, user dto.ID, keep ...string) error {
	l, err := h.s.Store.Devices(ctx, user, "")
	if err != nil {
		return err
	}
	for _, d := range l {
		if !slices.Contains(keep, d.AccessToken) {
			if err := h.s.Sessions.Logout(ctx, d); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h pairHost) Revoke(ctx context.Context, user dto.ID) error { return h.s.removeUser(ctx, user) }

func (h pairHost) Holder(ctx context.Context, token string) (dto.ID, error) {
	d, err := h.s.Store.DeviceByToken(ctx, token)
	if err != nil || d == nil {
		return dto.EmptyID, err
	}
	return d.UserID, nil
}
