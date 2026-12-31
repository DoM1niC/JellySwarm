package api

import (
	"errors"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/syncplay"
)

func (s *Server) registerSyncPlay() {
	if s.SyncPlay == nil {
		return
	}
	p := s.SyncPlay
	s.on("SyncPlayGetGroups", func(c *Ctx) error {
		x, err := s.syncSession(c)
		if err != nil {
			return err
		}
		return c.JSON(p.List(x))
	})
	s.on("SyncPlayGetGroup", func(c *Ctx) error {
		id := c.ID("id")
		x, err := s.syncSession(c)
		if err != nil {
			return err
		}
		g, ok := p.Get(x, id)
		if !ok {
			return ErrNotFound
		}
		return c.JSON(g)
	})
	s.on("SyncPlayCreateGroup", func(c *Ctx) error {
		var b dto.NewGroupRequestDto
		if err := c.Body(&b); err != nil {
			return err
		}
		x, err := s.syncSession(c)
		if err != nil {
			return err
		}
		g, err := p.New(x, b)
		if errors.Is(err, syncplay.ErrGroupName) {
			return badField("GroupName", "Group name must not exceed 200 characters.")
		}
		if err != nil {
			return err
		}
		return c.JSON(g)
	})
	for op, f := range map[string]func(syncplay.Session){"SyncPlayLeaveGroup": p.Leave, "SyncPlayUnpause": p.Unpause, "SyncPlayPause": p.Pause, "SyncPlayStop": p.Stop} {
		s.on(op, func(c *Ctx) error {
			x, err := s.syncSession(c)
			if err != nil {
				return err
			}
			f(x)
			return c.NoContent()
		})
	}
	syncOp(s, "SyncPlayJoinGroup", p.Join)
	syncOp(s, "SyncPlaySetNewQueue", p.SetNewQueue)
	syncOp(s, "SyncPlaySetPlaylistItem", p.SetPlaylistItem)
	syncOp(s, "SyncPlayRemoveFromPlaylist", p.RemoveFromPlaylist)
	syncOp(s, "SyncPlayMovePlaylistItem", p.MovePlaylistItem)
	syncOp(s, "SyncPlayQueue", p.Queue)
	syncOp(s, "SyncPlaySeek", p.Seek)
	syncOp(s, "SyncPlayBuffering", p.Buffering)
	syncOp(s, "SyncPlayReady", p.Ready)
	syncOp(s, "SyncPlaySetIgnoreWait", p.SetIgnoreWait)
	syncOp(s, "SyncPlayNextItem", p.NextItem)
	syncOp(s, "SyncPlayPreviousItem", p.PreviousItem)
	syncOp(s, "SyncPlaySetRepeatMode", p.SetRepeatMode)
	syncOp(s, "SyncPlaySetShuffleMode", p.SetShuffleMode)
	syncOp(s, "SyncPlayPing", p.Ping)
	s.on("GetInstantGroups", func(c *Ctx) error {
		x, err := s.syncSession(c)
		if err != nil {
			return err
		}
		l := dto.List[groupDetailDto]{}
		for _, g := range p.Details(x) {
			d := groupDetailDto{GroupId: g.ID, GroupName: g.Name, State: g.State, ItemId: g.ItemID, PositionTicks: g.PositionTicks, Own: g.Own}
			for _, m := range g.Members {
				k := groupMemberDto{Id: m.UserID, Name: m.Name, State: m.State, Ping: m.Ping}
				if u, err := s.Store.User(c.R.Context(), m.UserID); err == nil && u != nil && u.ImagePath != "" {
					k.PrimaryImageTag = images.CacheTag(u.ImagePath, u.ImageModified)
				}
				d.Members = append(d.Members, k)
			}
			l = append(l, d)
		}
		return c.JSON(l)
	})
}

func init() {
	legacy = append(legacy, ContractRoute{"GET", "/Instant/Groups", "GetInstantGroups", []string{"DefaultAuthorization", "SyncPlayHasAccess", "SyncPlayJoinGroup"}})
}

// groupDetailDto ergänzt /SyncPlay/List für die eigenen Clients: was läuft und auf wen gewartet wird.
type groupDetailDto struct {
	GroupId       dto.ID
	GroupName     string
	State         dto.GroupStateType
	ItemId        dto.ID `json:",omitzero"`
	PositionTicks int64
	Own           bool
	Members       dto.List[groupMemberDto]
}

type groupMemberDto struct {
	Id              dto.ID
	Name            string
	PrimaryImageTag string `json:",omitempty"`
	State           string // ready, loading, away, absent
	Ping            int64
}

// syncOp meldet einen Handler an, der eine Anfrage an die Gruppe der Sitzung weitergibt; das Ergebnis kommt über den WebSocket.
func syncOp[T any](s *Server, op string, f func(syncplay.Session, T)) {
	s.on(op, func(c *Ctx) error {
		var b T
		if err := c.Body(&b); err != nil {
			return err
		}
		x, err := s.syncSession(c)
		if err != nil {
			return err
		}
		f(x, b)
		return c.NoContent()
	})
}

func (s *Server) syncSession(c *Ctx) (x syncplay.Session, err error) {
	if x.ID, err = s.session(c); err != nil {
		return x, err
	}
	if u := c.User(); u != nil {
		x.UserID, x.UserName = u.ID, u.Label()
	}
	return x, nil
}
