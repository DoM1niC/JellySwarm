package api

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func TestReports(t *testing.T) {
	t.Parallel()
	e, guest, visitor := viewerServer(t)
	q := store.NewQuery(nil)
	q.IncludeTypes = []store.Kind{dto.BaseItemKindMovie}
	films, _, err := e.Store.Find(t.Context(), q, store.Load{})
	if err != nil || len(films) < 2 {
		t.Fatal(len(films), err)
	}
	first, second := films[0].ID.String(), films[1].ID.String()
	body := func(m map[string]any) string { b, _ := json.Marshal(m); return string(b) }
	var one, again reportDto
	var l reportsDto

	// Melden kann jeder, aber nur, was er sehen darf.
	e.do(404, "POST", "/Instant/Me/Reports", guest, body(map[string]any{"ItemId": first, "Reason": "audio"}))
	visitor.Policy.EnableAllFolders = true
	if err := e.Store.SaveUser(t.Context(), visitor); err != nil {
		t.Fatal(err)
	}
	e.do(401, "POST", "/Instant/Me/Reports", "", body(map[string]any{"ItemId": first, "Reason": "audio"}))
	for _, bad := range []map[string]any{{"ItemId": first, "Reason": "quatsch"}, {"ItemId": first, "Reason": "other"}, {"ItemId": first, "Reason": "audio", "Text": strings.Repeat("ä", maxReportText+1)}} {
		e.do(400, "POST", "/Instant/Me/Reports", guest, body(bad))
	}
	e.do(200, "POST", "/Instant/Me/Reports", guest, body(map[string]any{"ItemId": first, "Reason": "audio", "Text": " Ton\r\nasynchron\x07 ", "PositionTicks": 50_000_000, "Detail": "HEVC"}), &one)
	if one.Text != "Ton\nasynchron" || one.Status != store.ReportOpen || one.Name != films[0].Name || dto.V(one.PositionTicks) != 50_000_000 || one.UserName != "" {
		t.Errorf("%+v", one)
	}
	// Dasselbe noch einmal ergänzt die offene Meldung, statt eine zweite anzulegen.
	e.do(200, "POST", "/Instant/Me/Reports", guest, body(map[string]any{"ItemId": first, "Reason": "audio", "Text": "ab Minute 5", "PositionTicks": int64(1) << 60}), &again)
	if again.Id != one.Id || again.PositionTicks != nil {
		t.Errorf("%+v", again)
	}
	e.do(200, "POST", "/Instant/Me/Reports", guest, body(map[string]any{"ItemId": second, "Reason": "other", "Text": "100 % falsch"}))
	e.do(200, "POST", "/Instant/Me/Reports", e.tok, body(map[string]any{"ItemId": first, "Reason": "video"}))

	// Jeder liest nur Eigenes; die Verwaltung liest alles.
	if e.do(200, "GET", "/Instant/Me/Reports", guest, "", &l); l.TotalRecordCount != 2 || len(l.Items) != 2 || l.Items[0].Name != films[1].Name || l.Items[1].Client != "" {
		t.Errorf("%+v", l)
	}
	for _, x := range [][2]string{{"GET", "/Instant/Reports"}, {"POST", "/Instant/Reports"}, {"DELETE", "/Instant/Reports/" + one.Id.String()}} {
		e.do(401, x[0], x[1], "", "{}")
		e.do(403, x[0], x[1], guest, "{}")
	}
	list := func(q string, want int) []reportDto {
		t.Helper()
		l = reportsDto{} // sonst bleiben Felder der vorigen Antwort stehen
		if e.do(200, "GET", "/Instant/Reports?"+q, e.tok, "", &l); l.TotalRecordCount != want {
			t.Errorf("%s: %d statt %d", q, l.TotalRecordCount, want)
		}
		return l.Items
	}
	if x := list("reason=audio", 1); len(x) != 1 || x[0].UserName != "zuschauer" || x[0].Others != 1 || x[0].Text != "ab Minute 5" || x[0].Gone || !strings.HasPrefix(x[0].Client, "Test") {
		t.Errorf("%+v", x)
	}
	list("", 3)
	list("status=open,working", 3)
	list("status=done", 0)
	list("search="+url.QueryEscape("100 %"), 1)
	list("search="+url.QueryEscape(strings.ToUpper(films[0].Name)), 2)
	if x := list("limit=1&startIndex=2&reverse=true", 3); len(x) != 1 || x[0].Reason != "video" {
		t.Errorf("%+v", x)
	}

	// Bearbeiten: Die Antwort kommt beim Benutzer an, zurückziehen kann er nur, was noch offen ist.
	e.do(400, "POST", "/Instant/Reports", e.tok, body(map[string]any{"Ids": []dto.ID{one.Id}, "Status": "weg"}))
	e.do(404, "POST", "/Instant/Reports", e.tok, body(map[string]any{"Ids": []dto.ID{dto.NewID()}, "Status": "done"}))
	e.do(204, "POST", "/Instant/Reports", e.tok, body(map[string]any{"Ids": []dto.ID{one.Id}, "Status": "done", "Answer": "Neue Fassung liegt bereit"}))
	if e.do(200, "GET", "/Instant/Me/Reports?itemId="+first, guest, "", &l); len(l.Items) != 1 || l.Items[0].Status != "done" || l.Items[0].Answer != "Neue Fassung liegt bereit" || !l.Items[0].DateUpdated.After(l.Items[0].DateCreated.Time) {
		t.Errorf("%+v", l)
	}
	if x := list("status=done", 1); x[0].HandledBy == "" {
		t.Errorf("%+v", x)
	}
	e.do(404, "DELETE", "/Instant/Me/Reports/"+one.Id.String(), guest, "")
	// Nach dem Erledigen ist dasselbe Problem eine neue Meldung.
	if e.do(200, "POST", "/Instant/Me/Reports", guest, body(map[string]any{"ItemId": first, "Reason": "audio"}), &again); again.Id == one.Id {
		t.Error("erledigte Meldung überschrieben")
	}
	e.do(404, "DELETE", "/Instant/Me/Reports/"+again.Id.String(), e.tok, "") // nicht die eigene
	e.do(204, "DELETE", "/Instant/Me/Reports/"+again.Id.String(), guest, "")
	e.do(204, "DELETE", "/Instant/Reports/"+one.Id.String(), e.tok, "")
	list("", 2)

	// Gelöschter Titel und gelöschtes Konto: Die Meldung bleibt lesbar.
	r := &store.Report{ID: dto.NewID(), UserID: dto.NewID(), ItemID: dto.NewID(), Kind: dto.BaseItemKindMovie, Name: "Weg", Reason: "missing", Status: store.ReportOpen, Created: dto.Now(), Updated: dto.Now()}
	if err := e.Store.AddReport(t.Context(), r, 1); err != nil {
		t.Fatal(err)
	}
	if x := list("reason=missing", 1); !x[0].Gone || x[0].UserName != "" {
		t.Errorf("%+v", x)
	}
	r.ID, r.ItemID = dto.NewID(), dto.NewID()
	if err := e.Store.AddReport(t.Context(), r, 1); err != store.ErrTooManyReports {
		t.Error(err)
	}
}
