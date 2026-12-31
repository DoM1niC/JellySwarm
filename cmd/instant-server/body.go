package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"time"
)

const (
	bodyWait = time.Minute // so lange darf eine Anfrage auf ihren Inhalt warten lassen …
	bodyRate = 8 << 10     // … und je so viele Bytes eine Sekunde länger, damit große Dateien auch über langsame Leitungen ankommen
	bodyHead = 64 << 10    // bis hierhin wird der Inhalt vorab gelesen
)

// limitBody setzt Anfragen eine Frist für ihren Inhalt. ReadTimeout taugt dafür nicht: Es liefe während der Antwort weiter und bräche lange Filme ab,
// weil der Server nach dem Inhalt auf das Ende der Verbindung lauscht. Kleine Inhalte liegen deshalb vor dem Handler vollständig vor, und die Frist
// ist dann wieder aufgehoben.
func limitBody(h http.Handler, wait time.Duration, rate int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody { // auch WebSockets
			h.ServeHTTP(w, r)
			return
		}
		b := &body{ReadCloser: r.Body, c: http.NewResponseController(w), until: time.Now().Add(wait), rate: rate}
		head, err := io.ReadAll(io.LimitReader(b, bodyHead))
		if errors.Is(err, os.ErrDeadlineExceeded) {
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusRequestTimeout)
			return
		}
		rest := io.Reader(b)
		if err != nil {
			rest = broken{err}
		}
		q := *r
		q.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(head), rest), b}
		h.ServeHTTP(w, &q)
	})
}

type broken struct{ err error }

func (b broken) Read([]byte) (int, error) { return 0, b.err }

// body verlängert die Frist mit jedem gelesenen Stück und hebt sie am Ende auf.
type body struct {
	io.ReadCloser
	c     *http.ResponseController
	until time.Time
	rate  int
	done  bool
}

func (b *body) Read(p []byte) (int, error) {
	if b.done {
		return 0, io.EOF
	}
	_ = b.c.SetReadDeadline(b.until)
	n, err := b.ReadCloser.Read(p)
	b.until = b.until.Add(time.Duration(n) * time.Second / time.Duration(b.rate))
	if err == io.EOF {
		b.done = true
		_ = b.c.SetReadDeadline(time.Time{})
	}
	return n, err
}
