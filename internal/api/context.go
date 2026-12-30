package api

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/network"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Handler beantwortet eine Anfrage. Ungültige Parameter melden die Lesefunktionen von Ctx selbst (Antwort 400).
type Handler func(c *Ctx) error

// Ctx ist eine laufende Anfrage.
type Ctx struct {
	W      http.ResponseWriter
	R      *http.Request
	S      *Server
	Client network.Client
	Auth   Identity
	Op     string
	path   map[string]string
	query  map[string][]string
	start  time.Time
}

// abort bricht einen Handler wegen eines ungültigen Parameters ab; dispatch fängt es ab.
type abort struct{ err *Error }

func newQuery(roh string) map[string][]string {
	m := map[string][]string{}
	lies := func(t string) {
		for _, p := range strings.Split(t, "&") {
			if p == "" {
				continue
			}
			k, v, _ := strings.Cut(p, "=")
			k, e1 := url.QueryUnescape(k)
			v, e2 := url.QueryUnescape(v)
			if e1 == nil && e2 == nil {
				k = strings.ToLower(k)
				m[k] = append(m[k], v)
			}
		}
	}
	lies(roh)
	if len(m) == 1 && !strings.Contains(roh, "=") { // vollständig kodierte Abfrage (UrlDecodeQueryFeature)
		if t, err := url.QueryUnescape(roh); err == nil && strings.Contains(t, "=") {
			clear(m)
			lies(t)
		}
	}
	return m
}

// Has meldet, ob ein Parameter angegeben ist.
func (c *Ctx) Has(name string) bool {
	k := strings.ToLower(name)
	if _, ok := c.path[k]; ok {
		return true
	}
	return len(c.query[k]) > 0
}

// Str liest einen Parameter aus Pfad oder Abfrage; Groß-/Kleinschreibung des Namens ist egal.
func (c *Ctx) Str(name string) string {
	k := strings.ToLower(name)
	if v, ok := c.path[k]; ok {
		return v
	}
	if l := c.query[k]; len(l) > 0 {
		return l[0]
	}
	return ""
}

// Need verlangt einen nicht leeren Parameter.
func (c *Ctx) Need(name string) string {
	v := c.Str(name)
	if v == "" {
		panic(abort{badField(name, "The "+name+" field is required.")})
	}
	return v
}

func (c *Ctx) invalid(name, v string) {
	panic(abort{badField(name, "The value '"+v+"' is not valid.")})
}

// ID liest eine ID; fehlt sie, ist sie leer.
func (c *Ctx) ID(name string) dto.ID {
	v := strings.TrimSpace(c.Str(name))
	if v == "" {
		return dto.EmptyID
	}
	id, err := dto.ParseID(v)
	if err != nil {
		c.invalid(name, v)
	}
	return id
}

// Int liest eine Ganzzahl; nil, wenn sie fehlt.
func (c *Ctx) Int(name string) *int {
	v := strings.TrimSpace(c.Str(name))
	if v == "" {
		return nil
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil {
		c.invalid(name, v)
	}
	return dto.P(int(n))
}

// Int64 liest eine große Ganzzahl; nil, wenn sie fehlt.
func (c *Ctx) Int64(name string) *int64 {
	v := strings.TrimSpace(c.Str(name))
	if v == "" {
		return nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		c.invalid(name, v)
	}
	return &n
}

// Float liest eine Kommazahl; nil, wenn sie fehlt.
func (c *Ctx) Float(name string) *float64 {
	v := strings.TrimSpace(c.Str(name))
	if v == "" {
		return nil
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		c.invalid(name, v)
	}
	return &n
}

// Bool liest einen Wahrheitswert; nil, wenn er fehlt.
func (c *Ctx) Bool(name string) *bool {
	v := strings.TrimSpace(c.Str(name))
	switch strings.ToLower(v) {
	case "":
		return nil
	case "true":
		return dto.P(true)
	case "false":
		return dto.P(false)
	}
	c.invalid(name, v)
	return nil
}

// BoolOr liest einen Wahrheitswert mit Vorgabe.
func (c *Ctx) BoolOr(name string, vorgabe bool) bool {
	if b := c.Bool(name); b != nil {
		return *b
	}
	return vorgabe
}

// Time liest einen Zeitpunkt, auch in der alten Form yyyyMMddHHmmss; nil, wenn er fehlt.
func (c *Ctx) Time(name string) *dto.Time {
	v := strings.TrimSpace(c.Str(name))
	if v == "" {
		return nil
	}
	if t, err := time.Parse("20060102150405", v); err == nil {
		return dto.At(t).Ptr()
	}
	t, err := dto.ParseTime(v)
	if err != nil {
		if d, err := time.Parse("01/02/2006 15:04:05", v); err == nil {
			return dto.At(d).Ptr()
		}
		c.invalid(name, v)
	}
	return &t
}

func (c *Ctx) split(name, trenner string) []string {
	k := strings.ToLower(name)
	l := c.query[k]
	if v, ok := c.path[k]; ok {
		l = []string{v}
	}
	if len(l) == 0 {
		return nil
	}
	if len(l) == 1 {
		l = strings.Split(l[0], trenner)
	}
	r := make([]string, 0, len(l))
	for _, t := range l {
		if t = strings.TrimSpace(t); t != "" {
			r = append(r, t)
		}
	}
	return r
}

// List liest eine mit Kommas getrennte oder mehrfach angegebene Liste.
func (c *Ctx) List(name string) []string { return c.split(name, ",") }

// Pipe liest eine mit | getrennte oder mehrfach angegebene Liste.
func (c *Ctx) Pipe(name string) []string { return c.split(name, "|") }

// IDs liest eine Liste von IDs; Unlesbares wird wie im Original übergangen.
func (c *Ctx) IDs(name string) []dto.ID {
	var r []dto.ID
	for _, t := range c.List(name) {
		if id, err := dto.ParseID(t); err == nil {
			r = append(r, id)
		}
	}
	return r
}

// Ints liest eine Liste von Ganzzahlen.
func (c *Ctx) Ints(name string) []int {
	var r []int
	for _, t := range c.List(name) {
		if n, err := strconv.Atoi(t); err == nil {
			r = append(r, n)
		}
	}
	return r
}

func parseEnum[T dto.Enum](t string) (T, bool) {
	if w, err := dto.ParseEnum[T](t); err == nil {
		return w, true
	}
	var z T
	if n, err := strconv.Atoi(t); err == nil {
		if l := z.Values(); n >= 0 && n < len(l) {
			return T(l[n]), true
		}
	}
	return z, false
}

// EnumOf liest eine Aufzählung; ok ist falsch, wenn sie fehlt oder (wie beim NullableEnumModelBinder) nicht lesbar ist.
func EnumOf[T dto.Enum](c *Ctx, name string) (T, bool) {
	return parseEnum[T](strings.TrimSpace(c.Str(name)))
}

// NeedEnum verlangt einen gültigen Aufzählungswert, etwa im Pfad.
func NeedEnum[T dto.Enum](c *Ctx, name string) T {
	w, ok := EnumOf[T](c, name)
	if !ok {
		c.invalid(name, c.Str(name))
	}
	return w
}

// Enums liest eine Liste von Aufzählungswerten; Unbekanntes wird übergangen.
func Enums[T dto.Enum](c *Ctx, name string) []T {
	var r []T
	for _, t := range c.List(name) {
		if w, ok := parseEnum[T](t); ok {
			r = append(r, w)
		}
	}
	return r
}

// Options liest ein verschachteltes Objekt aus der Abfrage (streamOptions[name]=wert).
func (c *Ctx) Options(name string) map[string]string {
	m := map[string]string{}
	vor := strings.ToLower(name) + "["
	for k, v := range c.query {
		if strings.HasPrefix(k, vor) && strings.HasSuffix(k, "]") && len(v) > 0 {
			m[k[len(vor):len(k)-1]] = v[0]
		}
	}
	return m
}

// Query liefert die Abfrage mit klein geschriebenen Namen.
func (c *Ctx) Query() map[string][]string { return c.query }

const maxBody = 32 << 20

// Body liest JSON aus der Anfrage in ziel; leer ist ein Fehler.
func (c *Ctx) Body(ziel any) error {
	err := dto.Decode(http.MaxBytesReader(c.W, c.R.Body, maxBody), ziel)
	if errors.Is(err, io.EOF) {
		return badField("", "A non-empty request body is required.")
	}
	var gross *http.MaxBytesError
	if err != nil && !errors.As(err, &gross) {
		return badField("$", "The JSON value could not be converted.")
	}
	return err
}

// BodyOptional liest JSON, falls die Anfrage welches enthält.
func (c *Ctx) BodyOptional(ziel any) error {
	art, _, _ := mime.ParseMediaType(c.R.Header.Get("Content-Type"))
	if c.R.Body == nil || c.R.ContentLength == 0 || art != "" && !strings.HasSuffix(art, "json") {
		return nil
	}
	err := dto.Decode(http.MaxBytesReader(c.W, c.R.Body, maxBody), ziel)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return badField("$", "The JSON value could not be converted.")
	}
	return nil
}

// jsonProfile ist die im Accept-Kopf gewünschte Schreibweise der Feldnamen (leer, CamelCase, PascalCase). Wie bei ASP.NET gilt der erste
// passende Eintrag mit dem höchsten q; „application/json“ ohne Profil ist PascalCase.
func jsonProfile(r *http.Request) string {
	profil, beste := "", 0.0
	for _, a := range strings.Split(strings.Join(r.Header.Values("Accept"), ","), ",") {
		art, p, err := mime.ParseMediaType(a)
		if err != nil {
			continue
		}
		q := 1.0
		if t, ok := p["q"]; ok {
			if q, err = strconv.ParseFloat(t, 64); err != nil {
				continue
			}
		}
		wunsch := ""
		switch art {
		case "application/json":
			switch strings.ToLower(p["profile"]) {
			case "":
			case "camelcase":
				wunsch = "CamelCase"
			case "pascalcase":
				wunsch = "PascalCase"
			default:
				continue
			}
		case "*/*", "application/*":
		default:
			continue
		}
		if q > beste {
			profil, beste = wunsch, q
		}
	}
	return profil
}

// JSON antwortet mit v in der vom Client gewünschten Schreibweise der Feldnamen.
func (c *Ctx) JSON(v any) error { return c.JSONStatus(http.StatusOK, v) }

// JSONStatus ist JSON mit eigenem Status.
func (c *Ctx) JSONStatus(status int, v any) error {
	profil := jsonProfile(c.R)
	b, err := dto.Encode(v, profil == "CamelCase")
	if err != nil {
		return err
	}
	art := "application/json; charset=utf-8"
	if profil != "" {
		art = `application/json; profile="` + profil + `"; charset=utf-8`
	}
	return c.Bytes(status, art, b)
}

var packer = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(io.Discard, 5); return w }}

func gzipAllowed(r *http.Request) bool {
	for _, t := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, q, _ := strings.Cut(strings.TrimSpace(t), ";")
		if (name == "gzip" || name == "*") && strings.TrimSpace(q) != "q=0" {
			return true
		}
	}
	return false
}

// Bytes schreibt eine fertige Antwort, größere Texte gepackt.
func (c *Ctx) Bytes(status int, art string, b []byte) error {
	h := c.W.Header()
	h.Set("Content-Type", art)
	h.Set("X-Response-Time-ms", strconv.FormatFloat(float64(time.Since(c.start).Microseconds())/1000, 'f', 3, 64))
	if len(b) > 1400 && gzipAllowed(c.R) && h.Get("Content-Encoding") == "" && packable(art) {
		var p bytes.Buffer
		p.Grow(len(b) / 4)
		w := packer.Get().(*gzip.Writer)
		w.Reset(&p)
		_, _ = w.Write(b)
		_ = w.Close()
		packer.Put(w)
		h.Set("Content-Encoding", "gzip")
		h.Add("Vary", "Accept-Encoding")
		b = p.Bytes()
	}
	h.Set("Content-Length", strconv.Itoa(len(b)))
	c.W.WriteHeader(status)
	if c.R.Method != http.MethodHead {
		_, _ = c.W.Write(b)
	}
	return nil
}

func packable(art string) bool {
	return strings.HasPrefix(art, "text/") || strings.Contains(art, "json") || strings.Contains(art, "javascript") || strings.Contains(art, "xml") || strings.Contains(art, "wasm")
}

// Text antwortet mit Klartext.
func (c *Ctx) Text(status int, t string) error {
	return c.Bytes(status, "text/plain; charset=utf-8", []byte(t))
}

// NoContent antwortet mit 204.
func (c *Ctx) NoContent() error {
	c.W.WriteHeader(http.StatusNoContent)
	return nil
}

// User ist der angemeldete Benutzer; nil bei API-Schlüsseln und ohne Anmeldung.
func (c *Ctx) User() *store.User { return c.Auth.User }

// IsAdmin meldet Administratoren und API-Schlüssel.
func (c *Ctx) IsAdmin() bool {
	return c.Auth.IsAPIKey || c.Auth.User != nil && c.Auth.User.Policy.IsAdministrator
}

// UserFor bestimmt den Benutzer, für den eine Anfrage gilt (RequestHelpers.GetUserId): den angegebenen oder den angemeldeten.
// Fremde Benutzer dürfen nur Administratoren angeben. Ohne Benutzer (API-Schlüssel) ist das Ergebnis nil.
func (c *Ctx) UserFor(name string) (*store.User, error) {
	id := c.ID(name)
	if c.Auth.User != nil && (id.IsEmpty() || id == c.Auth.User.ID) {
		return c.Auth.User, nil
	}
	if id.IsEmpty() {
		return nil, nil
	}
	if !c.IsAdmin() {
		return nil, &Error{Status: http.StatusForbidden}
	}
	u, err := c.S.Store.User(c.R.Context(), id)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, ErrNotFound
	}
	return u, nil
}

// NeedUser ist UserFor, verlangt aber einen Benutzer.
func (c *Ctx) NeedUser(name string) (*store.User, error) {
	u, err := c.UserFor(name)
	if err == nil && u == nil {
		err = ErrNotFound
	}
	return u, err
}
