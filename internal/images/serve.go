package images

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const cacheSeconds = 365 * 24 * 60 * 60

// Serve beantwortet eine Anfrage nach einem Bild samt Content-Type, Cache-Angaben und 304. Ein Fehler kommt zurück, bevor etwas geschrieben
// wurde: fs.ErrNotExist und ErrNoImage bedeuten 404.
func (p *Processor) Serve(w http.ResponseWriter, r *http.Request, q Request) error {
	c, err := p.open(r.Context(), &q)
	if err != nil {
		return err
	}
	defer c.Close()
	h := w.Header()
	h.Set("Content-Type", c.mime)
	h.Set("Vary", "Accept")
	h.Set("Content-Disposition", "attachment")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("transferMode.dlna.org", "Interactive")
	h.Set("realTimeInfo.dlna.org", "DLNA.ORG_TLAG=*")
	if c.mime == mimeSVG {
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}
	age := max(int64(time.Since(c.modified)/time.Second), 0)
	modified := c.modified
	switch {
	case slices.Contains(r.Header.Values("Cache-Control"), "no-cache"):
		h.Set("Cache-Control", "no-cache, no-store, must-revalidate")
		h.Set("Pragma", "no-cache, no-store, must-revalidate")
		modified = time.Time{} // ohne Datum prüft ServeContent nicht auf 304
	case q.Tag != "":
		h.Set("Cache-Control", fmt.Sprintf("public, max-age=%d, immutable", cacheSeconds))
		// Mit seinem wahren Alter wäre ein Bild von vor einem Jahr schon beim Empfang abgelaufen
		age = min(age, cacheSeconds/2)
		if etag := `"` + q.Tag + `"`; validTag(q.Tag) {
			h.Set("ETag", etag)
			if r.Header.Get("If-None-Match") == q.Tag { // manche Clients lassen die Anführungszeichen weg
				r = r.Clone(r.Context())
				r.Header.Set("If-None-Match", etag)
			}
		}
	default:
		h.Set("Cache-Control", "public")
	}
	h.Set("Age", strconv.FormatInt(age, 10))
	http.ServeContent(w, r, "", modified, c)
	return nil
}

// validTag lässt nur druckbare Zeichen ohne Anführungszeichen in die Kopfzeile.
func validTag(s string) bool {
	return len(s) <= 256 && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' || r == '"' })
}

// OutputFormats nennt die Formate, die der Client annimmt: das ausdrücklich verlangte oder die aus der Kopfzeile Accept.
func OutputFormats(r *http.Request, format *dto.ImageFormat) []dto.ImageFormat {
	if format != nil && *format != "" {
		return []dto.ImageFormat{*format}
	}
	var types []string
	for _, l := range r.Header.Values("Accept") {
		for t := range strings.SplitSeq(l, ",") {
			t, _, _ = strings.Cut(t, ";")
			types = append(types, strings.ToLower(strings.TrimSpace(t)))
		}
	}
	param := ""
	if i := strings.Index(strings.ToLower(r.URL.RawQuery), "accept="); i >= 0 {
		param = queryValue(r.URL.Query(), "accept")
	}
	agent := strings.ToLower(r.UserAgent())
	var l []dto.ImageFormat
	if slices.Contains(types, mimeWebP) || strings.EqualFold(param, "webp") || strings.Contains(agent, "crosswalk") && strings.Contains(agent, "android") {
		l = append(l, dto.ImageFormatWebp)
	}
	l = append(l, dto.ImageFormatJpg, dto.ImageFormatPng)
	if slices.Contains(types, mimeGIF) || slices.Contains(types, "*/*") || strings.EqualFold(param, "gif") {
		l = append(l, dto.ImageFormatGif)
	}
	return l
}

func queryValue(q url.Values, name string) string {
	for k, v := range q {
		if strings.EqualFold(k, name) && len(v) > 0 {
			return v[0]
		}
	}
	return ""
}
