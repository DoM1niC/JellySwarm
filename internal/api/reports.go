package api

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Meldungen: Jeder kann zu einem Titel, den er sehen darf, ein Problem melden und liest später die Antwort. Bearbeitet werden sie unter /admin/reports.
func init() {
	admin := []string{"RequiresElevation"}
	legacy = append(legacy,
		ContractRoute{"POST", "/Instant/Me/Reports", "AddReport", angemeldet},
		ContractRoute{"GET", "/Instant/Me/Reports", "GetMyReports", angemeldet},
		ContractRoute{"DELETE", "/Instant/Me/Reports/{id}", "WithdrawReport", angemeldet},
		ContractRoute{"GET", "/Instant/Reports", "GetReports", admin},
		ContractRoute{"POST", "/Instant/Reports", "HandleReports", admin},
		ContractRoute{"DELETE", "/Instant/Reports/{id}", "DeleteReport", admin},
	)
}

var (
	reportReasons = []string{"video", "audio", "subtitles", "playback", "metadata", "missing", "other"}
	reportStates  = []string{store.ReportOpen, store.ReportWorking, store.ReportDone, store.ReportDeclined}
)

const (
	maxReportText   = 2000
	maxReportDetail = 500
	maxOpenReports  = 50 // je Benutzer
)

type reportDto struct {
	Id, ItemId, SeriesId             dto.ID
	Name, SeriesName                 string
	Kind                             store.Kind
	Season, Episode                  *int
	Reason, Text                     string
	PositionTicks                    *int64
	Status, Answer                   string
	DateCreated, DateUpdated         dto.Time
	UserId                           dto.ID `json:",omitzero"` // dies und alles Weitere nur in der Verwaltung
	UserName, Client, Device, Detail string `json:",omitempty"`
	HandledBy                        string `json:",omitempty"`
	Others                           int    `json:",omitempty"`
	Gone                             bool   `json:",omitempty"` // den Titel gibt es nicht mehr
}

type reportsDto struct {
	Items            dto.List[reportDto]
	TotalRecordCount int
}

func reportOf(r *store.Report) reportDto {
	return reportDto{Id: r.ID, ItemId: r.ItemID, SeriesId: r.SeriesID, Name: r.Name, SeriesName: r.SeriesName, Kind: r.Kind, Season: r.Season, Episode: r.Episode, Reason: r.Reason, Text: r.Text,
		PositionTicks: r.PositionTicks, Status: r.Status, Answer: r.Answer, DateCreated: r.Created, DateUpdated: r.Updated}
}

// note räumt einen freien Text auf: keine Steuerzeichen außer Zeilenumbrüchen, höchstens most Zeichen.
func note(t string, most int) (string, error) {
	t = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ReplaceAll(t, "\r\n", "\n")))
	if utf8.RuneCountInString(t) > most {
		return "", Bad("Der Text ist zu lang")
	}
	return t, nil
}

func (s *Server) registerProblems() {
	s.on("AddReport", func(c *Ctx) error {
		ctx := c.R.Context()
		u, err := c.NeedUser("")
		if err != nil {
			return err
		}
		var in struct {
			ItemId               dto.ID
			Reason, Text, Detail string
			PositionTicks        *int64
		}
		if err := c.bodyObject(&in); err != nil {
			return err
		}
		if !slices.Contains(reportReasons, in.Reason) {
			return Bad("Unbekannter Grund")
		}
		text, err := note(in.Text, maxReportText)
		if err != nil {
			return err
		}
		if text == "" && in.Reason == "other" {
			return Bad("Bitte beschreiben, worum es geht")
		}
		detail, err := note(in.Detail, maxReportDetail)
		if err != nil {
			return err
		}
		i, err := s.Item(ctx, in.ItemId, u)
		if err != nil {
			return err
		}
		if p := in.PositionTicks; p != nil && (*p < 0 || i.RunTimeTicks != nil && *p > *i.RunTimeTicks) {
			in.PositionTicks = nil
		}
		now := dto.Now()
		r := &store.Report{ID: dto.NewID(), UserID: u.ID, ItemID: i.ID, SeriesID: i.SeriesID, Kind: i.Kind, Name: i.Name, SeriesName: i.SeriesName, Reason: in.Reason, Text: text,
			PositionTicks: in.PositionTicks, Client: strings.TrimSpace(c.Auth.Client + " " + c.Auth.Version), Device: c.Auth.Device, Detail: detail, Status: store.ReportOpen, Created: now, Updated: now}
		switch i.Kind {
		case dto.BaseItemKindEpisode:
			r.Season, r.Episode = i.ParentIndexNumber, i.IndexNumber
		case dto.BaseItemKindSeason:
			r.Season = i.IndexNumber
		}
		if err := s.Store.AddReport(ctx, r, maxOpenReports); errors.Is(err, store.ErrTooManyReports) {
			return &Error{Status: http.StatusTooManyRequests, Text: "Zu viele offene Meldungen"}
		} else if err != nil {
			return err
		}
		s.Log.Info("Problem gemeldet", "titel", r.Name, "grund", r.Reason, "von", u.Name)
		return c.JSON(reportOf(r))
	})
	s.on("GetMyReports", func(c *Ctx) error {
		u, err := c.NeedUser("")
		if err != nil {
			return err
		}
		f := store.ReportFilter{User: u.ID, Item: c.ID("itemId")}
		total, err := s.Store.ReportCount(c.R.Context(), f)
		if err != nil {
			return err
		}
		f.Start, f.Limit = pageOf(c, 50, 200)
		l, err := s.Store.Reports(c.R.Context(), f)
		if err != nil {
			return err
		}
		r := reportsDto{dto.List[reportDto]{}, total}
		for _, x := range l {
			r.Items = append(r.Items, reportOf(x))
		}
		return c.JSON(r)
	})
	remove := func(mine bool) Handler {
		return func(c *Ctx) error {
			id, user := c.ID("id"), dto.EmptyID
			if mine {
				u, err := c.NeedUser("")
				if err != nil {
					return err
				}
				user = u.ID
			}
			ok, err := s.Store.DeleteReport(c.R.Context(), id, user)
			if err != nil {
				return err
			}
			if !ok {
				return ErrNotFound
			}
			return c.NoContent()
		}
	}
	s.on("WithdrawReport", remove(true))
	s.on("DeleteReport", remove(false))
	s.on("GetReports", s.getReports)
	s.on("HandleReports", func(c *Ctx) error {
		var in struct {
			Ids            []dto.ID
			Status, Answer string
		}
		if err := c.bodyObject(&in); err != nil {
			return err
		}
		if len(in.Ids) == 0 || len(in.Ids) > 500 || !slices.Contains(reportStates, in.Status) {
			return Bad("Ids und Status fehlen oder sind ungültig")
		}
		answer, err := note(in.Answer, maxReportText)
		if err != nil {
			return err
		}
		var by dto.ID // mit einem API-Schlüssel niemand
		if u := c.User(); u != nil {
			by = u.ID
		}
		n, err := s.Store.HandleReports(c.R.Context(), in.Ids, in.Status, answer, by)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return c.NoContent()
	})
}

func (s *Server) getReports(c *Ctx) error {
	ctx := c.R.Context()
	f := store.ReportFilter{User: c.ID("userId"), Item: c.ID("itemId"), Reason: c.Str("reason"), Search: c.Str("search"), Oldest: dto.V(c.Bool("reverse")), Status: c.List("status")}
	total, err := s.Store.ReportCount(ctx, f)
	if err != nil {
		return err
	}
	f.Start, f.Limit = pageOf(c, 50, 500)
	l, err := s.Store.Reports(ctx, f)
	if err != nil {
		return err
	}
	users, err := s.Store.Users(ctx)
	if err != nil {
		return err
	}
	names := map[dto.ID]string{}
	for _, u := range users {
		names[u.ID] = u.Label()
	}
	ids := make([]dto.ID, 0, len(l))
	for _, x := range l {
		ids = append(ids, x.ItemID)
	}
	items, err := s.Store.Items(ctx, ids, store.Load{})
	if err != nil {
		return err
	}
	there := map[dto.ID]bool{}
	for _, i := range items {
		there[i.ID] = true
	}
	r := reportsDto{dto.List[reportDto]{}, total}
	for _, x := range l {
		d := reportOf(x)
		d.UserId, d.UserName, d.Client, d.Device, d.Detail, d.HandledBy, d.Others, d.Gone = x.UserID, names[x.UserID], x.Client, x.Device, x.Detail, names[x.HandledBy], x.Others, !there[x.ItemID]
		r.Items = append(r.Items, d)
	}
	return c.JSON(r)
}
