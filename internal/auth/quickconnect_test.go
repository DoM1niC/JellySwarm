package auth

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func newQuick(enabled bool) *QuickConnect {
	return NewQuickConnect(func() bool { return enabled },
		func(_ context.Context, id dto.ID, app, device, deviceID, version string) (dto.AuthenticationResult, error) {
			return dto.AuthenticationResult{AccessToken: app + device + deviceID + version, ServerId: id.String()}, nil
		}, quiet)
}

var quickClient = ClientInfo{"Client", "Device", "DeviceId", "1.0.0"}

// Aus QuickConnectManagerTests.cs.
func TestQuickConnectDisabled(t *testing.T) {
	t.Parallel()
	q := newQuick(false)
	if q.Enabled() {
		t.Error("eingeschaltet")
	}
	_, err1 := q.TryConnect(quickClient, lan)
	_, err2 := q.CheckRequestStatus("")
	err3 := q.AuthorizeRequest(t.Context(), dto.EmptyID, "")
	_, err4 := q.AuthorizedRequest("")
	for _, err := range []error{err1, err2, err3, err4} {
		wantErr(t, err, ErrQuickConnectDisabled)
	}
}

func TestQuickConnect(t *testing.T) {
	t.Parallel()
	q := newQuick(true)
	if !q.Enabled() {
		t.Error("ausgeschaltet")
	}
	for _, c := range []ClientInfo{{"", "D", "I", "1"}, {"C", "", "I", "1"}, {"C", "D", "", "1"}, {"C", "D", "I", ""}} {
		_, err := q.TryConnect(c, lan)
		wantErr(t, err, ErrBadRequest)
	}
	_, err := q.CheckRequestStatus("Unknown secret")
	wantErr(t, err, ErrNotFound)
	_, err = q.AuthorizedRequest("Unknown secret")
	wantErr(t, err, ErrNotFound)

	res := must(q.TryConnect(quickClient, lan))
	if len(res.Code) != 6 || len(res.Secret) != 64 || res.Authenticated {
		t.Fatalf("%+v", res)
	}
	if got := must(q.CheckRequestStatus(res.Secret)); got != res {
		t.Errorf("Stand %+v, erwartet %+v", got, res)
	}
	_, err = q.AuthorizedRequest(res.Secret)
	wantErr(t, err, ErrNotFound)
	user := dto.NewID()
	wantErr(t, q.AuthorizeRequest(t.Context(), user, "000000"), ErrNotFound)

	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range 8 {
		wg.Go(func() {
			if err := q.AuthorizeRequest(t.Context(), user, res.Code); err == nil {
				mu.Lock()
				won++
				mu.Unlock()
			} else if !errors.Is(err, ErrAlreadyAuthorized) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if won != 1 {
		t.Errorf("%d Freigaben", won)
	}
	if !must(q.CheckRequestStatus(res.Secret)).Authenticated {
		t.Error("nicht freigegeben")
	}
	if got := must(q.AuthorizedRequest(res.Secret)); got.AccessToken != "ClientDeviceDeviceId1.0.0" || got.ServerId != user.String() {
		t.Errorf("%+v", got)
	}
}

func TestQuickConnectPerAddress(t *testing.T) {
	t.Parallel()
	q := newQuick(true)
	now := time.Now()
	q.now = func() time.Time { now = now.Add(time.Millisecond); return now }
	long := must(q.TryConnect(ClientInfo{strings.Repeat("ä", 2000), "Device", "DeviceId", "1"}, "203.0.113.1"))
	if n := len(long.AppName); n != quickField || !utf8.ValidString(long.AppName) {
		t.Errorf("%d Bytes behalten", n)
	}
	first := must(q.TryConnect(quickClient, "203.0.113.9"))
	check(t, q.AuthorizeRequest(t.Context(), dto.NewID(), first.Code))
	second := must(q.TryConnect(quickClient, "203.0.113.9"))
	for range quickPerOwner {
		_ = must(q.TryConnect(quickClient, "203.0.113.9"))
	}
	if n := len(q.requests); n != quickPerOwner+2 {
		t.Errorf("%d Anfragen offen", n)
	}
	_, err := q.CheckRequestStatus(second.Secret)
	wantErr(t, err, ErrNotFound)
	_ = must(q.CheckRequestStatus(first.Secret))
	_ = must(q.CheckRequestStatus(long.Secret))
}

func TestQuickConnectExpiry(t *testing.T) {
	t.Parallel()
	q := newQuick(true)
	now := time.Now()
	q.now = func() time.Time { return now }
	res := must(q.TryConnect(quickClient, lan))
	open := must(q.TryConnect(quickClient, lan))
	check(t, q.AuthorizeRequest(t.Context(), dto.NewID(), res.Code))
	now = now.Add(10*time.Minute + 30*time.Second)
	if _, err := q.CheckRequestStatus(res.Secret); err != nil {
		t.Error("freigegebene Anfrage zu früh weg")
	}
	_, err := q.CheckRequestStatus(open.Secret)
	wantErr(t, err, ErrNotFound)
	_, err = q.AuthorizedRequest(res.Secret)
	wantErr(t, err, ErrNotFound)
	for range quickMax - 1 {
		_ = must(q.TryConnect(quickClient, lan))
	}
	_, err = q.TryConnect(quickClient, lan)
	wantErr(t, err, ErrServerBusy)

	q.createSession = func(context.Context, dto.ID, string, string, string, string) (dto.AuthenticationResult, error) {
		return dto.AuthenticationResult{}, ErrDisabled
	}
	for code := range q.requests {
		if !q.requests[code].Authenticated {
			wantErr(t, q.AuthorizeRequest(t.Context(), dto.NewID(), code), ErrDisabled)
			wantErr(t, q.AuthorizeRequest(t.Context(), dto.NewID(), code), ErrDisabled) // bleibt offen
			break
		}
	}
}
