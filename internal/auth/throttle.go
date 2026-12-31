package auth

import (
	"errors"
	"net/netip"
	"slices"
	"sync"
	"time"
)

const (
	throttleTries  = 20 // Fehlversuche je Anschluss im Zeitfenster, für alle Konten zusammen
	throttleWindow = 5 * time.Minute
	throttleFrom   = 10_000
)

// TooManyAttempts sagt, wann der nächste Versuch wieder zählt.
type TooManyAttempts struct{ Wait time.Duration }

func (TooManyAttempts) Error() string { return ErrTooManyAttempts.Error() }
func (TooManyAttempts) Unwrap() error { return ErrTooManyAttempts }

// throttle bremst das Durchprobieren von Passwörtern über viele Konten hinweg; die Sperre je Konto sieht das nicht.
type throttle struct {
	mu sync.Mutex
	m  map[string][]time.Time // je Anschluss die gescheiterten und die laufenden Versuche, älteste zuerst
}

func recent(l []time.Time, now time.Time) []time.Time {
	n := slices.IndexFunc(l, func(t time.Time) bool { return now.Sub(t) < throttleWindow })
	if n < 0 {
		return nil
	}
	return l[n:]
}

// take belegt einen Versuch, sonst kämen gleichzeitige Anfragen über die Grenze. Mit done(false) wird er wieder frei.
func (t *throttle) take(from string, now time.Time) (done func(failed bool), err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	l := recent(t.m[from], now)
	if len(l) >= throttleTries {
		return nil, TooManyAttempts{throttleWindow - now.Sub(l[0])}
	}
	if t.m == nil {
		t.m = map[string][]time.Time{}
	}
	if len(t.m) >= throttleFrom {
		for k, x := range t.m {
			if len(recent(x, now)) == 0 {
				delete(t.m, k)
			}
		}
		for k := range t.m {
			if len(t.m) < throttleFrom {
				break
			}
			delete(t.m, k)
		}
	}
	t.m[from] = append(l, now)
	return func(failed bool) {
		if failed {
			return
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		l := t.m[from]
		if n := slices.IndexFunc(l, now.Equal); n >= 0 {
			l = slices.Delete(l, n, n+1)
		}
		if t.m[from] = l; len(l) == 0 {
			delete(t.m, from)
		}
	}, nil
}

// publicOwner ist ownerOf, aber leer für private und unlesbare Adressen: Ist der Proxy nicht eingetragen, kommen alle von derselben.
func publicOwner(ip string) string {
	if _, err := netip.ParseAddr(ip); err != nil || privateAddress(ip) {
		return ""
	}
	return ownerOf(ip)
}

// limited führt eine Prüfung aus, solange von dieser Adresse nicht zu viele gescheitert sind.
func (s *Service) limited(remoteIP string, check func() error) error {
	from := publicOwner(remoteIP)
	if from == "" || s.IsLocal(remoteIP) {
		return check()
	}
	done, err := s.tries.take(from, s.now())
	if err != nil {
		return err
	}
	err = check()
	done(errors.Is(err, ErrInvalidCredentials) || errors.Is(err, ErrNoProvider) || errors.Is(err, ErrNotFound))
	return err
}
