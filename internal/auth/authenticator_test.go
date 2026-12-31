package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func newService(t *testing.T, list ...User) (*Service, *memUsers) {
	users := newUsers(list...)
	return New(Options{Users: users, DataDir: t.TempDir(), Log: quiet}), users
}

func TestLocalLogin(t *testing.T) {
	t.Parallel()
	svc, users := newService(t,
		User{Name: "Neu", Password: must(HashPassword("geheim")), AuthProviderID: DefaultProviderID},
		User{Name: "Alt", Password: "$PBKDF2$iterations=1000$73616C74$" + sha1Vector},
		User{Name: "Ohne"}, User{Name: "Kaputt", Password: "$PBKDF2$"},
		User{Name: "Nur SSO", Password: quickHash("x"), AuthProviderID: SSOProviderID})
	ctx := t.Context()
	before := users.get(t, "Neu").Password
	_ = must(svc.Authenticate(ctx, "neu", "geheim", lan))
	if users.get(t, "Neu").Password != before {
		t.Error("aktueller Hash neu geschrieben")
	}
	_ = must(svc.Authenticate(ctx, "alt", "password", lan))
	if h := must(ParsePasswordHash(users.get(t, "Alt").Password)); h.outdated() || !must(h.Verify("password")) {
		t.Error("alter Hash nicht angehoben")
	}
	_ = must(svc.Authenticate(ctx, "Ohne", "", lan))
	for name, pw := range map[string]string{"Neu": "falsch", "Alt": "", "Ohne": "x", "niemand": "x"} {
		_, err := svc.Authenticate(ctx, name, pw, lan)
		wantErr(t, err, ErrInvalidCredentials)
	}
	_, err := svc.Authenticate(ctx, " ", "x", lan)
	wantErr(t, err, ErrBadRequest)
	_, err = svc.Authenticate(ctx, "Nur SSO", "x", lan)
	wantErr(t, err, ErrNoProvider)
	if _, err = svc.Authenticate(ctx, "Kaputt", "x", lan); err == nil || errors.Is(err, ErrInvalidCredentials) {
		t.Error(err)
	}
	if len(svc.locks.m) != 0 {
		t.Error("Sperren bleiben liegen")
	}
}

func TestLockout(t *testing.T) {
	t.Parallel()
	svc, users := newService(t, User{Name: "Max", Password: quickHash("richtig"), MaxInvalidLogins: dto.P(3)}, User{Name: "Frei", Password: quickHash("richtig")})
	for range 2 {
		_, err := svc.Authenticate(t.Context(), "max", "falsch", lan)
		wantErr(t, err, ErrInvalidCredentials)
	}
	_ = must(svc.Authenticate(t.Context(), "max", "richtig", lan))
	if users.get(t, "Max").InvalidLogins != 0 {
		t.Error("Zähler nicht zurückgesetzt")
	}
	var wg sync.WaitGroup
	for range 12 { // gleichzeitig: trotzdem ist nach dem dritten Schluss
		wg.Go(func() { _, _ = svc.Authenticate(t.Context(), "max", "falsch", lan) })
		wg.Go(func() { _, _ = svc.Authenticate(t.Context(), "frei", "falsch", lan) })
	}
	wg.Wait()
	if u := users.get(t, "Max"); !u.IsDisabled {
		t.Errorf("%+v", u)
	}
	_, err := svc.Authenticate(t.Context(), "max", "richtig", lan)
	wantErr(t, err, ErrLockedOut)
	_, err = svc.Authenticate(t.Context(), "max", "falsch", lan)
	wantErr(t, err, ErrInvalidCredentials) // ohne Passwort erfährt niemand etwas über die Sperre
	_ = must(svc.Authenticate(t.Context(), "frei", "richtig", lan))
}

func TestAttemptsPerAddress(t *testing.T) {
	t.Parallel()
	svc, _ := newService(t, User{Name: "Max", Password: quickHash("x"), EnableRemoteAccess: true})
	now := time.Now()
	svc.now = func() time.Time { return now }
	try := func(pw, ip string) error { _, err := svc.Authenticate(t.Context(), "max", pw, ip); return err }
	for i := range throttleTries {
		check(t, try("x", "2001:db8:1:2::1")) // zählt nicht
		wantErr(t, try("falsch", fmt.Sprintf("2001:db8:1:2::%x", i+1)), ErrInvalidCredentials)
		wantErr(t, try("falsch", lan), ErrInvalidCredentials)
	}
	var late TooManyAttempts
	if err := try("x", "2001:db8:1:2::ffff"); !errors.As(err, &late) || late.Wait != throttleWindow {
		t.Error(err, late.Wait)
	}
	_, err := svc.RedeemPin(t.Context(), "11-11-11-11", "2001:db8:1:2::1")
	wantErr(t, err, ErrTooManyAttempts)
	check(t, try("x", "2001:db8:1:3::1"))
	check(t, try("x", lan)) // aus privaten Netzen kommt womöglich ein nicht eingetragener Proxy
	now = now.Add(throttleWindow)
	check(t, try("x", "2001:db8:1:2::1"))

	for i := range throttleFrom + 5 {
		done, err := svc.tries.take(fmt.Sprint(i), now)
		check(t, err)
		done(true)
	}
	if n := len(svc.tries.m); n > throttleFrom {
		t.Errorf("%d Anschlüsse gemerkt", n)
	}
}

func TestAccessRules(t *testing.T) {
	t.Parallel()
	svc, users := newService(t, User{Name: "Max", Password: quickHash("x")})
	id := users.get(t, "Max").ID
	now := time.Date(2026, 12, 30, 20, 30, 0, 0, time.Local) // Mittwoch
	svc.now = func() time.Time { return now }
	try := func(ip string, change func(*User)) error {
		_, _ = users.with(id, change)
		_, err := svc.Authenticate(t.Context(), "max", "x", ip)
		return err
	}
	wantErr(t, try(lan, func(u *User) { u.IsDisabled = true }), ErrDisabled)
	wantErr(t, try("8.8.8.8", func(u *User) { u.IsDisabled, u.EnableRemoteAccess = false, false }), ErrRemoteDenied)
	check(t, try("::ffff:10.0.0.1", nil))
	plan := func(day dto.DynamicDayOfWeek, from, to float64) func(*User) {
		return func(u *User) { u.Schedules = []dto.AccessSchedule{{DayOfWeek: day, StartHour: from, EndHour: to}} }
	}
	wantErr(t, try(lan, plan(dto.DynamicDayOfWeekWeekend, 0, 24)), ErrScheduleDenied)
	wantErr(t, try(lan, plan(dto.DynamicDayOfWeekWednesday, 21, 24)), ErrScheduleDenied)
	check(t, try(lan, plan(dto.DynamicDayOfWeekWednesday, 20.5, 21)))
	check(t, try(lan, plan(dto.DynamicDayOfWeekWeekday, 0, 21)))
	check(t, try(lan, plan(dto.DynamicDayOfWeekEveryday, 0, 24)))
}

func TestChangePasswordAndProviders(t *testing.T) {
	t.Parallel()
	svc, users := newService(t, User{Name: "Admin", IsAdmin: true, Password: quickHash("x")}, User{Name: "Max", Password: quickHash("x")},
		User{Name: "Sso", AuthProviderID: SSOProviderID})
	ctx := t.Context()
	wantErr(t, svc.ChangePassword(ctx, users.get(t, "Admin").ID, " "), ErrEmptyAdminPassword)
	wantErr(t, svc.ChangePassword(ctx, users.get(t, "Sso").ID, "neu"), ErrPasswordUnsupported)
	wantErr(t, svc.ChangePassword(ctx, dto.NewID(), "neu"), ErrNotFound)
	check(t, svc.ChangePassword(ctx, users.get(t, "Max").ID, "neu"))
	_ = must(svc.Authenticate(ctx, "max", "neu", lan))
	check(t, svc.ChangePassword(ctx, users.get(t, "Max").ID, ""))
	_ = must(svc.Authenticate(ctx, "max", "", lan))
	if p := svc.AuthProviders(); len(p) != 1 || p[0].Id != DefaultProviderID {
		t.Errorf("%+v", p)
	}
	with, _ := setup(t, nil, users, nil)
	if p := with.PasswordResetProviders(); len(p) != 2 || p[0].Id != DefaultResetID || p[1].Id != LDAPProviderID {
		t.Errorf("%+v", p)
	}
}

func TestPasswordReset(t *testing.T) {
	t.Parallel()
	svc, users := newService(t, User{Name: "Max", Password: quickHash("x")}, User{Name: "Ldap", AuthProviderID: LDAPProviderID, PasswordResetProviderID: LDAPProviderID})
	ctx := t.Context()
	now := time.Now()
	svc.now = func() time.Time { return now }
	for _, name := range []string{"niemand", "max"} { // gleiche Antwort, ob es den Namen gibt oder nicht
		res := must(svc.ForgotPassword(ctx, name, name == "niemand"))
		if res.Action != dto.ForgotPasswordActionPinCode || res.PinFile == "" || res.PinExpirationDate == nil {
			t.Errorf("%+v", res)
		}
		if _, err := os.Stat(res.PinFile); err == nil {
			t.Error("Datei ohne Nutzer oder von außen angelegt")
		}
	}
	res := must(svc.ForgotPassword(ctx, "max", true))
	if want := filepath.Join(svc.DataDir, "passwordreset"+dto.MD5ID("MAX").String()+".json"); res.PinFile != want {
		t.Errorf("%s, erwartet %s", res.PinFile, want)
	}
	var f pinFile
	data := must(os.ReadFile(res.PinFile))
	check(t, json.Unmarshal(data, &f))
	if st := must(os.Stat(res.PinFile)); st.Mode().Perm() != 0o600 || len(f.Pin) != 11 || f.UserName != "Max" {
		t.Errorf("%v %+v", st.Mode(), f)
	}
	check(t, os.WriteFile(filepath.Join(svc.DataDir, "passwordresetkaputt.json"), []byte("{"), 0o600))
	_, err := svc.RedeemPin(ctx, "00-00-00-00-00", lan)
	wantErr(t, err, ErrNotFound)
	_, err = svc.RedeemPin(ctx, "", lan)
	wantErr(t, err, ErrBadRequest)
	pin := strings.ReplaceAll(f.Pin, "-", "")
	if out := must(svc.RedeemPin(ctx, pin, lan)); !out.Success || len(out.UsersReset) != 1 || out.UsersReset[0] != "Max" {
		t.Errorf("%+v", out)
	}
	_ = must(svc.Authenticate(ctx, "max", pin, lan))
	_, err = svc.RedeemPin(ctx, pin, lan)
	wantErr(t, err, ErrNotFound)

	res = must(svc.ForgotPassword(ctx, "max", true))
	check(t, json.Unmarshal(must(os.ReadFile(res.PinFile)), &f))
	now = now.Add(31 * time.Minute)
	_, err = svc.RedeemPin(ctx, f.Pin, lan)
	wantErr(t, err, ErrNotFound)
	if _, err := os.Stat(res.PinFile); err == nil {
		t.Error("abgelaufene PIN-Datei bleibt liegen")
	}
	for range pinTries {
		_, err = svc.RedeemPin(ctx, "11-11-11-11", lan)
	}
	wantErr(t, err, ErrTooManyAttempts)
	now = now.Add(pinWindow + time.Second)
	_, err = svc.RedeemPin(ctx, "11-11-11-11", lan)
	wantErr(t, err, ErrNotFound)

	if res := must(svc.ForgotPassword(ctx, "ldap", true)); res.Action != dto.ForgotPasswordActionContactAdmin {
		t.Errorf("%+v", res)
	}
	with, _ := setup(t, nil, users, func(c *LDAPConfig) { c.PasswordResetUrl = "https://konto.test/$userId?n=$userName" })
	if res := must(with.ForgotPassword(ctx, "ldap", false)); res.PinFile != "https://konto.test/"+users.get(t, "Ldap").ID.String()+"?n=ldap" {
		t.Errorf("%+v", res)
	}
}
