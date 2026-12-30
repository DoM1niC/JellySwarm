package auth

import (
	"net/netip"
	"sync"
	"time"
)

// tickets hält kurzlebige Zustände, die genau einmal eingelöst werden. Beide Grenzen verdrängen den ältesten Eintrag: je Absender, damit
// einer nicht alle verdrängt, und insgesamt, damit der Speicher begrenzt bleibt.
type tickets[T any] struct {
	life            time.Duration
	max, maxPerUser int

	mu sync.Mutex
	m  map[string]ticket[T]
}

type ticket[T any] struct {
	owner string
	at    time.Time
	value T
}

func (t *tickets[T]) put(key, owner string, value T, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[string]ticket[T]{}
	}
	var count int
	var oldest, oldestOwn string
	for k, x := range t.m {
		if now.Sub(x.at) >= t.life {
			delete(t.m, k)
			continue
		}
		if oldest == "" || x.at.Before(t.m[oldest].at) {
			oldest = k
		}
		if x.owner == owner {
			if count++; oldestOwn == "" || x.at.Before(t.m[oldestOwn].at) {
				oldestOwn = k
			}
		}
	}
	if count >= t.maxPerUser {
		delete(t.m, oldestOwn)
	} else if len(t.m) >= t.max {
		delete(t.m, oldest)
	}
	t.m[key] = ticket[T]{owner, now, value}
}

// take löst ein Ticket ein.
func (t *tickets[T]) take(key string, now time.Time) (value T, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	x, ok := t.m[key]
	delete(t.m, key)
	if !ok || now.Sub(x.at) >= t.life {
		return value, false
	}
	return x.value, true
}

func (t *tickets[T]) each(now time.Time, fn func(at time.Time, v T)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, x := range t.m {
		if now.Sub(x.at) < t.life {
			fn(x.at, x.value)
		}
	}
}

// ownerOf fasst Adressen zusammen, die ein Anschluss frei wechseln kann (IPv6: /64).
func ownerOf(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	if a = a.Unmap(); a.Is6() {
		p, _ := a.WithZone("").Prefix(64)
		return p.String()
	}
	return a.String()
}
