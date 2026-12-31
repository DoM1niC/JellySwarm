package syncplay

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

const (
	maxPending  = 256 // Nachrichten je Sitzung, die auf den Versand warten dürfen
	sendTimeout = 10 * time.Second
)

type message struct {
	kind dto.SessionMessageType
	data any
}

// outbox verschickt außerhalb aller Sperren: je Sitzung der Reihe nach, verschiedene Sitzungen unabhängig voneinander.
type outbox struct {
	ctx  context.Context
	send func(ctx context.Context, sessionID string, messageType dto.SessionMessageType, data any)
	log  *slog.Logger

	mu     sync.Mutex
	queues map[string][]message // ein Eintrag besteht genau so lange, wie drain für ihn läuft
}

// put blockiert nie. Kommt eine Sitzung nicht hinterher, entfällt die älteste Nachricht.
func (o *outbox) put(sessionID string, kind dto.SessionMessageType, data any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.ctx.Err() != nil {
		return
	}
	q, running := o.queues[sessionID]
	if len(q) >= maxPending {
		o.log.Warn("SyncPlay: Sitzung nimmt keine Nachrichten ab, älteste verworfen", "session", sessionID)
		q = q[1:]
	}
	o.queues[sessionID] = append(q, message{kind, data})
	if !running {
		go o.drain(sessionID)
	}
}

func (o *outbox) drain(sessionID string) {
	for {
		o.mu.Lock()
		q := o.queues[sessionID]
		if len(q) == 0 || o.ctx.Err() != nil {
			delete(o.queues, sessionID)
			o.mu.Unlock()
			return
		}
		o.queues[sessionID] = q[1:]
		o.mu.Unlock()

		rescue.Do(o.log, "Nachricht von SyncPlay", func() {
			ctx, cancel := context.WithTimeout(o.ctx, sendTimeout)
			defer cancel()
			o.send(ctx, sessionID, q[0].kind, q[0].data)
		})
	}
}
