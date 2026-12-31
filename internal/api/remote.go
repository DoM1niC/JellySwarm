package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/remote"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Eigene Wege dieses Servers. Das Original kennt sie nicht und antwortet mit 404, daran erkennt ihn ein verbundener Server.
func init() {
	admin := []string{"RequiresElevation"}
	registerPairRoutes(admin)
	legacy = append(legacy,
		ContractRoute{"GET", "/Instant/Info", "GetInstantInfo", nil},
		ContractRoute{"GET", "/Instant/Servers", "GetRemoteServers", admin},
		ContractRoute{"POST", "/Instant/Servers", "AddRemoteServer", admin},
		ContractRoute{"POST", "/Instant/Servers/{serverId}", "UpdateRemoteServer", admin},
		ContractRoute{"DELETE", "/Instant/Servers/{serverId}", "DeleteRemoteServer", admin},
		ContractRoute{"POST", "/Instant/Servers/{serverId}/Login", "LoginRemoteServer", admin},
		ContractRoute{"POST", "/Instant/Servers/{serverId}/Sync", "SyncRemoteServer", admin},
		ContractRoute{"POST", "/Instant/Tickets", "CreateTicket", angemeldet},
		ContractRoute{"GET", "/Instant/Tickets/{ticketId}", "GetTicket", angemeldet},
	)
}

func isRemote(i *store.Item) bool { _, _, ok := i.Remote(); return ok }

// remoteServerDto beschreibt eine Verbindung ohne den Zugang.
type remoteServerDto struct {
	Id                          dto.ID
	Name, Url, PublicUrl, Mode  string
	UserName, ServerId, Version string
	IsEnabled, IsInstant        bool
	Access                      *accessDto `json:",omitzero"`
	Libraries                   dto.List[remoteLibraryDto]
	DateCreated                 dto.Time
	DateLastSync                *dto.Time `json:"DateLastSync,omitzero"`
	LastError                   string
}

type remoteLibraryDto struct {
	Id                          dto.ID
	Name, Title, CollectionType string
	IsHidden                    bool
}

func remoteDto(x *store.RemoteServer) remoteServerDto {
	d := remoteServerDto{Id: x.ID, Name: x.Name, Url: x.URL, PublicUrl: x.PublicURL, Mode: x.Mode, UserName: x.UserName, ServerId: x.ServerID, Version: x.Version,
		IsEnabled: x.Enabled, IsInstant: x.Instant, DateCreated: x.Created, DateLastSync: x.LastSync.Ptr(), LastError: x.LastError, Libraries: dto.List[remoteLibraryDto]{}}
	for _, b := range x.Libraries {
		d.Libraries = append(d.Libraries, remoteLibraryDto{Id: b.ID, Name: b.Name, Title: b.Title, CollectionType: b.Type, IsHidden: b.Hidden})
	}
	return d
}

func (s *Server) registerRemote() {
	s.registerTickets()
	s.on("GetInstantInfo", func(c *Ctx) error {
		return c.JSON(struct {
			Version  string
			Features []string
		}{Version, []string{"tickets", "pair", "app", "news", "me", "popular", "reports", "groups", "sso-app"}})
	})
	if s.Remote == nil {
		return
	}
	s.SetRemote(federation{s, s.Remote})
	s.on("GetRemoteServers", func(c *Ctx) error {
		peers, err := s.Store.Peers(c.R.Context())
		if err != nil {
			return err
		}
		l := dto.List[remoteServerDto]{}
		for _, x := range s.Remote.Servers() {
			d := remoteDto(x)
			for _, p := range peers {
				if p.ServerID == x.ServerID {
					d.Access = &accessDto{UserId: p.UserID, IsGroup: p.Group, AllLibraries: p.All, Libraries: append(dto.List[dto.ID]{}, p.Folders...)}
				}
			}
			l = append(l, d)
		}
		return c.JSON(l)
	})
	connect := func(c *Ctx) error {
		var in remote.Login
		if err := c.Body(&in); err != nil {
			return err
		}
		id := dto.EmptyID
		if c.Op == "LoginRemoteServer" {
			id = c.ID("serverId")
			if s.Remote.Server(id) == nil {
				return ErrNotFound
			}
		}
		x, err := s.Remote.Connect(c.R.Context(), id, in)
		if err != nil {
			return s.settingsError(c, err)
		}
		return c.JSON(remoteDto(x))
	}
	s.on("AddRemoteServer", connect)
	s.on("LoginRemoteServer", connect)
	s.on("UpdateRemoteServer", func(c *Ctx) error {
		var in remote.Settings
		if err := c.Body(&in); err != nil {
			return err
		}
		if err := s.Remote.Update(c.R.Context(), c.ID("serverId"), in); err != nil {
			return s.settingsError(c, err)
		}
		return c.NoContent()
	})
	s.on("DeleteRemoteServer", func(c *Ctx) error {
		if err := s.Remote.Remove(context.WithoutCancel(c.R.Context()), c.ID("serverId")); err != nil {
			return s.settingsError(c, err)
		}
		return c.NoContent()
	})
	s.on("SyncRemoteServer", func(c *Ctx) error {
		id := c.ID("serverId")
		if s.Remote.Server(id) == nil {
			return ErrNotFound
		}
		s.Remote.SyncLater(id)
		return c.NoContent()
	})
	s.registerPair()
	s.wrapRemote()
}

// settingsError zeigt dem Administrator, woran es liegt.
func (s *Server) settingsError(c *Ctx, err error) error {
	if errors.Is(err, remote.ErrUnknown) {
		return ErrNotFound
	}
	if c.R.Context().Err() != nil {
		return c.R.Context().Err()
	}
	s.Log.Warn("Verbindung zu einem anderen Server", "fehler", err)
	return Bad(err.Error())
}

// smallOps liefern Beiwerk zur Wiedergabe. Ihre Handler kennen nur eigene Dateien; gehört der Titel einem anderen Server, antwortet dieser.
var smallOps = map[string]string{
	"GetSubtitle": "routeItemId", "GetSubtitleWithTicks": "routeItemId", "GetSubtitlePlaylist": "itemId", "GetAttachment": "videoId",
	"GetTrickplayHlsPlaylist": "itemId", "GetTrickplayTileImage": "itemId", "GetLyrics": "itemId", "GetItemSegments": "itemId",
}

// ownerOps ändern einen Titel. Das geht nur dort, wo er liegt; hier ginge es beim nächsten Abgleich verloren.
var ownerOps = []string{
	"DeleteItem", "UpdateItem", "UpdateItemContentType", "ApplySearchCriteria", "DownloadRemoteSubtitles", "SearchRemoteSubtitles", "UploadSubtitle", "DeleteSubtitle",
	"SetItemImage", "SetItemImageByIndex", "DeleteItemImage", "DeleteItemImageByIndex", "UpdateItemImageIndex", "DownloadRemoteImage",
	"UploadLyrics", "DeleteLyrics", "DownloadRemoteLyrics", "SearchRemoteLyrics", "DeleteAlternateSources",
}

func (s *Server) wrap(op string, f func(c *Ctx, next Handler) error) {
	next := s.ops[op]
	if next == nil {
		return
	}
	s.ops[op] = func(c *Ctx) error { return f(c, next) }
}

func (s *Server) wrapRemote() {
	for op, param := range smallOps {
		s.wrap(op, func(c *Ctx, next Handler) error {
			r := s.remote(c.ID(param))
			if r == nil {
				return next(c)
			}
			i, err := c.ItemParam(param)
			if err != nil {
				return err
			}
			return r.Stream(c, i)
		})
	}
	for _, op := range []string{"GetItemImage", "GetItemImageByIndex"} {
		s.wrap(op, func(c *Ctx, next Handler) error {
			if t, ok := EnumOf[dto.ImageType](c, "imageType"); ok && t == dto.ImageTypeChapter { // Kapitelbilder bleiben beim anderen Server
				if r := s.remote(c.ID("itemId")); r != nil {
					i, err := c.ItemParam("itemId")
					if err != nil {
						return err
					}
					return r.Stream(c, i)
				}
			}
			return next(c)
		})
	}
	refuse := func(c *Ctx, id dto.ID) error {
		if !s.Remote.Owns(id) {
			return nil
		}
		i, err := s.Item(c.R.Context(), id, c.User())
		if err != nil {
			return err
		}
		name := ""
		if server, _, ok := i.Remote(); ok {
			if x := s.Remote.Server(server); x != nil {
				name = x.Name
			}
		}
		return Bad("„" + i.Name + "“ gehört dem verbundenen Server „" + name + "“ und lässt sich nur dort ändern.")
	}
	for _, op := range ownerOps {
		s.wrap(op, func(c *Ctx, next Handler) error {
			if err := refuse(c, c.ID("itemId")); err != nil {
				return err
			}
			return next(c)
		})
	}
	for _, op := range []string{"AddToCollection", "RemoveFromCollection"} {
		s.wrap(op, func(c *Ctx, next Handler) error {
			if err := refuse(c, c.ID("collectionId")); err != nil {
				return err
			}
			return next(c)
		})
	}
	for _, op := range []string{"DeleteItems", "MergeVersions"} {
		s.wrap(op, func(c *Ctx, next Handler) error {
			for _, id := range c.IDs("ids") {
				if err := refuse(c, id); err != nil {
					return err
				}
			}
			return next(c)
		})
	}
	s.wrap("RefreshItem", func(c *Ctx, next Handler) error {
		if !s.Remote.Owns(c.ID("itemId")) {
			return next(c)
		}
		i, err := c.ItemParam("itemId")
		if err != nil {
			return err
		}
		server, _, _ := i.Remote()
		s.Remote.SyncLater(server)
		return c.NoContent()
	})
	s.wrap("StopEncodingProcess", func(c *Ctx, next Handler) error {
		s.Remote.StopEncoding(c.R.Context(), c.Str("playSessionId"))
		if s.Transcode == nil {
			return c.NoContent()
		}
		return next(c)
	})
}

// federation gibt Titel verbundener Server wieder.
type federation struct {
	s *Server
	*remote.Service
}

func (f federation) caller(c *Ctx) remote.Caller {
	return remote.Caller{Token: c.Auth.Token, DeviceID: c.Auth.DeviceID, IP: c.Client.IP, Local: f.s.Net.IsLocal(c.Client.IP), Secure: c.Client.Scheme == "https",
		Peer: c.R.Header.Get(remote.PeerHeader) != "", User: c.User(), BitrateLimit: f.s.Config.Server().RemoteClientBitrateLimit}
}

func (f federation) PlaybackInfo(c *Ctx, i *store.Item, in dto.PlaybackInfoDto) (*dto.PlaybackInfoResponse, error) {
	k := f.caller(c)
	if in.UserId != nil && (k.User == nil || k.User.ID != *in.UserId) { // ein Administrator fragt für jemand anderen
		u, err := f.s.Store.User(c.R.Context(), *in.UserId)
		if err != nil {
			return nil, err
		}
		k.User = u
	}
	a, err := f.Service.PlaybackInfo(c.R.Context(), i, in, k)
	return a, f.answer(c, err)
}

func (f federation) Stream(c *Ctx, i *store.Item) error {
	kind := remote.Small
	switch getOp(c.Op) {
	case "GetVideoStream", "GetVideoStreamByContainer", "GetAudioStream", "GetAudioStreamByContainer":
		if kind = remote.Stream; strings.EqualFold(c.Str("static"), "true") {
			kind = remote.Static
		}
	case "GetMasterHlsVideoPlaylist", "GetMasterHlsAudioPlaylist":
		kind = remote.Playlist
	case "GetDownload", "GetFile", "GetUniversalAudioStream":
		kind = remote.Stream
	case "GetVariantHlsVideoPlaylist", "GetVariantHlsAudioPlaylist", "GetHlsVideoSegment", "GetHlsAudioSegment":
		kind = remote.Segment
	}
	return f.answer(c, f.Serve(c.W, c.R, i, c.R.URL.EscapedPath(), kind, f.caller(c)))
}

func (f federation) answer(c *Ctx, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, remote.ErrGone):
		return ErrNotFound
	case errors.Is(err, remote.ErrLoop):
		return &Error{Status: http.StatusLoopDetected}
	}
	f.s.Log.Warn("Titel eines verbundenen Servers nicht abspielbar", "weg", c.Op, "fehler", err)
	return &Error{Status: http.StatusBadGateway}
}
