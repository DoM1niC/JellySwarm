package api

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Der Vergleich stellt dieselben Anfragen wie test/referenz/vergleich.py an einen Jellyfin 12.4 und erwartet dieselben Antworten.
// Die Aufnahme samt Datenbank und Einstellungen liegt in testdata/vergleich.tar.gz.

type aufnahme struct {
	IDs       map[string]string `json:"ids"`
	Antworten map[string]struct {
		Weg    string `json:"weg"`
		Status int    `json:"status"`
		Body   any    `json:"body"`
	} `json:"antworten"`
}

func auspacken(t testing.TB, ziel string) aufnahme {
	t.Helper()
	f, err := os.Open("testdata/vergleich.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var a aufnahme
	for r := tar.NewReader(z); ; {
		k, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case k.Name == "antworten.json":
			if err := json.Unmarshal(b, &a); err != nil {
				t.Fatal(err)
			}
		case k.Typeflag == tar.TypeReg && filepath.IsLocal(k.Name):
			p := filepath.Join(ziel, k.Name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return a
}

// abweichung sammelt gleichartige Unterschiede unter einer Überschrift.
type abweichung struct {
	zahl     int
	beispiel string
}

type vergleich struct {
	m    map[string]*abweichung
	wo   string
	ohne func(anfrage, pfad string, soll, ist any) bool
}

func (v *vergleich) melde(pfad, art string, soll, ist any) {
	if v.ohne != nil && v.ohne(v.wo, pfad, soll, ist) {
		return
	}
	k := pfad + " " + art
	if v.m[k] == nil {
		kurz := func(x any) string {
			b, _ := json.Marshal(x)
			if len(b) > 160 {
				b = append(b[:160], "…"...)
			}
			return string(b)
		}
		v.m[k] = &abweichung{beispiel: fmt.Sprintf("soll %s, ist %s\n      bei %s", kurz(soll), kurz(ist), v.wo)}
	}
	v.m[k].zahl++
}

func (v *vergleich) gleich(pfad string, soll, ist any) {
	switch s := soll.(type) {
	case map[string]any:
		i, ok := ist.(map[string]any)
		if !ok {
			v.melde(pfad, "Art", soll, ist)
			return
		}
		for _, k := range slices.Sorted(maps.Keys(s)) {
			if w, ok := i[k]; ok {
				v.gleich(pfad+"."+k, s[k], w)
			} else {
				v.melde(pfad+"."+k, "fehlt", s[k], nil)
			}
		}
		for _, k := range slices.Sorted(maps.Keys(i)) {
			if _, ok := s[k]; !ok {
				v.melde(pfad+"."+k, "zu viel", nil, i[k])
			}
		}
	case []any:
		i, ok := ist.([]any)
		if !ok {
			v.melde(pfad, "Art", soll, ist)
			return
		}
		name := func(l []any) (n []any) {
			for _, x := range l {
				if m, ok := x.(map[string]any); ok && m["Name"] != nil {
					n = append(n, m["Name"])
				} else if ok && m["BaselineItemName"] != nil {
					n = append(n, m["BaselineItemName"])
				} else {
					n = append(n, x)
				}
			}
			return n
		}
		a, b := name(s), name(i)
		if len(a) != len(b) {
			v.melde(pfad, "Anzahl", a, b)
			return
		}
		if fmt.Sprint(a) != fmt.Sprint(b) {
			v.melde(pfad, "Reihenfolge oder Inhalt", a, b)
			return
		}
		for n := range s {
			v.gleich(pfad+"[]", s[n], i[n])
		}
	case float64:
		if i, ok := ist.(float64); !ok || i-s > 1e-6 || s-i > 1e-6 {
			v.melde(pfad, "Wert", soll, ist)
		}
	default:
		if soll != ist {
			v.melde(pfad, "Wert", soll, ist)
		}
	}
}

// ordne sortiert zufällige Listen nach ID.
func ordne(b any) {
	m, ok := b.(map[string]any)
	if !ok {
		return
	}
	if l, ok := m["Items"].([]any); ok {
		sort.SliceStable(l, func(a, b int) bool {
			x, _ := l[a].(map[string]any)
			y, _ := l[b].(map[string]any)
			return fmt.Sprint(x["Id"]) < fmt.Sprint(y["Id"])
		})
	}
}

var zufaellig = regexp.MustCompile(`(?i)sortBy=Random|/Suggestions|InstantMix|/Similar`)

func vergleichsServer(t testing.TB) (*httptest.Server, aufnahme, string) {
	t.Helper()
	d := t.TempDir()
	a := auspacken(t, d)
	p, err := config.NewPaths(d, filepath.Join(d, "config"), filepath.Join(d, "cache"), filepath.Join(d, "log"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Build(t.Context(), Options{Paths: p, Log: slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn}))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.Store.Paths = store.Paths{Data: "/config/data", Metadata: "/config/metadata"} // Pfade gehen in die Kennzeichen der Bilder ein
	// Ansichten, die älter als einen Tag sind, zeichnet der Server neu; hier fehlen die Bilddateien dafür, und die Kachel fiele weg.
	if _, err := s.Store.DB.Exec(t.Context(), `UPDATE "BaseItems" SET "DateLastRefreshed" = ? WHERE "Type" = ?`, dto.Now(), store.TypeName(dto.BaseItemKindUserView)); err != nil {
		t.Fatal(err)
	}
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	return h, a, d
}

func TestVergleichMitOriginal(t *testing.T) {
	h, a, d := vergleichsServer(t)
	token := map[string]string{"admin": "x9", "kind": "x10", "gast": "x11"}
	v := &vergleich{m: map[string]*abweichung{}, ohne: erlaubt}
	gleich, muster := 0, os.Getenv("VERGLEICH")
	for _, k := range slices.Sorted(maps.Keys(a.Antworten)) {
		if muster != "" && !strings.Contains(k, muster) {
			continue
		}
		soll := a.Antworten[k]
		wer, pfad, _ := strings.Cut(k, " ")
		st, _, b := call(t, h, "GET", pfad, token[wer], "")
		vorher := len(v.m)
		v.wo = k
		if st != soll.Status {
			v.melde("Status "+strings.Split(strings.TrimPrefix(pfad, "/"), "?")[0], "", soll.Status, fmt.Sprintf("%d %.200s", st, b))
			continue
		}
		var ist any
		if err := json.Unmarshal([]byte(strings.ReplaceAll(string(b), d, "/config")), &ist); err != nil {
			ist = string(b)
		}
		if zufaellig.MatchString(pfad) {
			ordne(soll.Body)
			ordne(ist)
		}
		if soll.Status < 300 {
			v.gleich("", soll.Body, ist)
		}
		if len(v.m) == vorher {
			gleich++
		}
	}
	t.Logf("%d von %d Antworten ohne neue Abweichung", gleich, len(a.Antworten))
	for _, k := range slices.SortedFunc(maps.Keys(v.m), func(a, b string) int { return v.m[b].zahl - v.m[a].zahl }) {
		t.Errorf("%4d× %s: %s", v.m[k].zahl, k, v.m[k].beispiel)
	}
}

// erlaubt sind Unterschiede, die so gewollt sind.
func erlaubt(anfrage, pfad string, soll, ist any) bool {
	leer := soll == "0001-01-01T00:00:00.0000000Z" && ist == nil
	switch {
	case strings.HasSuffix(pfad, ".UserData.Key"): // hängt im Original davon ab, welche Anfrage den Zwischenspeicher zuerst gefüllt hat
		return true
	case strings.HasSuffix(pfad, ".PremiereDate") && leer: // Jahr 1 aus einem Lied ohne Datum
		return true
	case strings.HasSuffix(pfad, ".UserData.IsFavorite") && ist == true: // veralteter Zwischenspeicher; in der Datenbank steht der Favorit
		return strings.Contains(anfrage, "/Items/2a34b3e0") || strings.Contains(anfrage, "/Ancestors")
	case strings.Contains(anfrage, "/Years") && (pfad == ".Items" || pfad == ".TotalRecordCount"): // Original: ungeordnet, und gezählt werden die Titel
		return true
	case strings.HasPrefix(pfad, "Status Trailers"): // Original: 500
		return true
	case strings.HasPrefix(anfrage, "kind ") && pfad == "Status Items" && fmt.Sprint(soll) == "200": // Original: Inhalt gesperrter Bibliotheken für jeden, der die ID kennt
		return strings.HasPrefix(fmt.Sprint(ist), "401 ")
	case strings.HasPrefix(anfrage, "gast /Items/Suggestions"), strings.HasPrefix(anfrage, "kind /Items/Suggestions"): // Original: ohne userId auch Gesperrtes
		return pfad == ".Items" || pfad == ".TotalRecordCount"
	case strings.HasPrefix(pfad, ".CustomPrefs.") && soll == nil && ist == "": // null und leer unterscheidet kein Client
		return true
	case strings.Contains(anfrage, "/UserData") && pfad == ".IsFavorite" && ist == true:
		return true
	case strings.Contains(anfrage, "/Views") || strings.Contains(anfrage, "/UserViews"): // Kachel der Wiedergabelisten, erst nach der Aufnahme entstanden
		return slices.Contains([]any{"bd1b2c429483a407dcba7d41a2d64cd3", "59e3434855bb6c729d67fb5700b44fe3", "62514e394fe20c4ce5c0cf3726bcf03a", "d0dba11dca1a30ba58a3631719d3e920", nil}, soll) && slices.Contains([]string{".Items[].Etag", ".Items[].PrimaryImageAspectRatio", ".Items[].ImageTags.Primary", ".Items[].ImageBlurHashes.Primary"}, pfad)
	case strings.HasPrefix(anfrage, "kind /Artists/AlbumArtists?parentId="): // Original: auch Künstler einer gesperrten Bibliothek
		return true
	case strings.HasSuffix(anfrage, "/PhysicalPaths"), strings.HasSuffix(anfrage, "/VirtualFolders"): // Reihenfolge der Datenbank und des Ordners
		a, x := soll.([]any)
		b, y := ist.([]any)
		return x && y && len(a) == len(b)
	case strings.HasSuffix(anfrage, "/ExternalIdInfos"), strings.HasSuffix(pfad, ".ExternalIdInfos"): // zusätzlich eingebaute Anbieter
		return true
	case strings.HasSuffix(anfrage, "/Images"): // braucht die Bilddateien und ist im Original ungeordnet
		return true
	}
	return false
}
