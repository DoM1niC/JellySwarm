package auth

import (
	"context"
	"sync"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// keyLock sperrt je Nutzer; das Warten endet mit dem Kontext.
type keyLock struct {
	mu sync.Mutex
	m  map[dto.ID]*keyEntry
}

type keyEntry struct {
	held chan struct{}
	refs int
}

func (k *keyLock) lock(ctx context.Context, id dto.ID) (unlock func(), err error) {
	k.mu.Lock()
	if k.m == nil {
		k.m = map[dto.ID]*keyEntry{}
	}
	e := k.m[id]
	if e == nil {
		e = &keyEntry{held: make(chan struct{}, 1)}
		k.m[id] = e
	}
	e.refs++
	k.mu.Unlock()
	done := func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		if e.refs--; e.refs == 0 {
			delete(k.m, id)
		}
	}
	select {
	case e.held <- struct{}{}:
		return func() { <-e.held; done() }, nil
	case <-ctx.Done():
		done()
		return nil, ctx.Err()
	}
}
