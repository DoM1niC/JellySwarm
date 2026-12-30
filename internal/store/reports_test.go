package store

import (
	"os"
	"path/filepath"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func TestReports(t *testing.T) {
	t.Parallel()
	for name, target := range map[string]string{"SQLite": filepath.Join(t.TempDir(), "a.db"), "PostgreSQL": os.Getenv("TEST_POSTGRES")} {
		if target == "" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			d, err := db.Open(t.Context(), target)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			s, ctx, user, item := New(d, Paths{}), t.Context(), dto.NewID(), dto.NewID()
			add := func(user dto.ID, reason, text string) *Report {
				t.Helper()
				r := &Report{ID: dto.NewID(), UserID: user, ItemID: item, Kind: dto.BaseItemKindEpisode, Name: "Folge", SeriesName: "100% Serie", Season: dto.P(1), PositionTicks: dto.P(int64(5e9)),
					Reason: reason, Text: text, Status: ReportOpen, Created: dto.Now(), Updated: dto.Now()}
				if err := s.AddReport(ctx, r, 2); err != nil {
					t.Fatal(err)
				}
				return r
			}
			a := add(user, "audio", "alt")
			if b := add(user, "audio", "neu"); b.ID != a.ID {
				t.Error("doppelte Meldung")
			}
			other := add(dto.NewID(), "video", "")
			l, err := s.Reports(ctx, ReportFilter{Item: item, Status: []string{ReportOpen, ReportWorking}, Search: "100% s", Oldest: true, Limit: 5})
			if err != nil || len(l) != 2 || l[0].ID != a.ID || l[0].Text != "neu" || l[0].Others != 1 || *l[0].PositionTicks != 5e9 || *l[0].Season != 1 || l[0].Episode != nil || !l[0].HandledBy.IsEmpty() {
				t.Fatalf("%+v %v", l, err)
			}
			umlaut := add(user, "other", "Ähnlich ÜBER 'zwei' Zeilen")
			for text, want := range map[string]int{"über": 1, "ÄHNLICH ü": 1, "ähnlich ÜBER": 1, "'zwei'": 1, "uber": 0} {
				if l, err := s.Reports(ctx, ReportFilter{Search: text}); err != nil || len(l) != want {
					t.Errorf("Suche %q: %d Treffer statt %d, %v", text, len(l), want, err)
				}
			}
			if ok, err := s.DeleteReport(ctx, umlaut.ID, user); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if n, err := s.HandleReports(ctx, []dto.ID{a.ID, dto.NewID()}, ReportDone, "fertig", user); n != 1 || err != nil {
				t.Error(n, err)
			}
			if l, err = s.Reports(ctx, ReportFilter{User: user}); err != nil || len(l) != 1 || l[0].Status != ReportDone || l[0].Answer != "fertig" || l[0].HandledBy != user {
				t.Errorf("%+v %v", l, err)
			}
			for _, x := range []struct {
				id, user dto.ID
				want     bool
			}{{a.ID, user, false}, {a.ID, dto.EmptyID, true}, {other.ID, other.UserID, true}, {other.ID, dto.EmptyID, false}} {
				if ok, err := s.DeleteReport(ctx, x.id, x.user); ok != x.want || err != nil {
					t.Error(ok, err)
				}
			}
		})
	}
}
