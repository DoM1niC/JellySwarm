package api

import (
	"context"
	"errors"
	"io/fs"
	"net/http"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/livetv"
)

// Error ist eine Antwort mit Fehlerstatus. Text geht an den Client und darf keine internen Angaben enthalten.
type Error struct {
	Status int
	Text   string
	fields map[string][]string
	leer   bool // Antwort ohne Inhalt wie bei der Rechteprüfung des Originals
}

func (e *Error) Error() string {
	if e.Text != "" {
		return e.Text
	}
	return http.StatusText(e.Status)
}

// Häufige Antworten.
var (
	ErrNotFound     = &Error{Status: http.StatusNotFound}
	ErrForbidden    = &Error{Status: http.StatusForbidden}
	ErrUnauthorized = &Error{Status: http.StatusUnauthorized}
)

// Bad meldet eine ungültige Anfrage.
func Bad(text string) error { return &Error{Status: http.StatusBadRequest, Text: text} }

func badField(name, text string) *Error {
	return &Error{Status: http.StatusBadRequest, fields: map[string][]string{name: {text}}}
}

// asError ordnet Fehler wie ExceptionMiddleware einem Status zu.
func asError(err error) *Error {
	var e *Error
	var zuGross *http.MaxBytesError
	switch {
	case errors.As(err, &e):
		return e
	case errors.As(err, &zuGross):
		return &Error{Status: http.StatusRequestEntityTooLarge}
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case errors.Is(err, config.ErrInvalid), errors.Is(err, config.ErrUnknown):
		return &Error{Status: http.StatusBadRequest}
	case errors.Is(err, livetv.ErrNotFound), errors.Is(err, livetv.ErrInvalid), errors.Is(err, livetv.ErrUnsupported), errors.Is(err, livetv.ErrBusy):
		return asLiveError(err).(*Error)
	case errors.Is(err, context.Canceled):
		return &Error{Status: 499}
	}
	return &Error{Status: http.StatusInternalServerError}
}

type problem struct {
	Type   string              `json:"type"`
	Title  string              `json:"title"`
	Status int                 `json:"status"`
	Errors map[string][]string `json:"errors,omitzero"`
}

var abschnitt = map[int]string{400: "1", 401: "2", 403: "4", 404: "5", 405: "6", 409: "10", 415: "16", 422: "21"}

func problemOf(e *Error) problem {
	p := problem{Type: "https://tools.ietf.org/html/rfc9110#section-15.5." + abschnitt[e.Status], Title: http.StatusText(e.Status), Status: e.Status, Errors: e.fields}
	if e.Status >= 500 || abschnitt[e.Status] == "" {
		p.Type = "about:blank"
	}
	if len(e.fields) > 0 {
		p.Title = "One or more validation errors occurred."
	}
	return p
}
