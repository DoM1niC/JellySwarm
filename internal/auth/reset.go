package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const (
	pinPrefix   = "passwordreset"
	pinLifetime = 30 * time.Minute
	pinMaxFiles = 1000
	pinTries    = 100 // falsche PINs je Zeitfenster für alle zusammen, denn die PIN (32 Bit) gilt ohne Namen
	pinWindow   = 10 * time.Minute
)

// pinFile entspricht SerializablePasswordReset.
type pinFile struct {
	Pin            string
	UserName       string
	PinFile        string
	ExpirationDate dto.Time
}

type pinGuard struct {
	mu    sync.Mutex
	fails []time.Time
}

// ForgotPassword beginnt das Zurücksetzen. Die Antwort verrät nicht, ob es den Namen gibt.
func (s *Service) ForgotPassword(ctx context.Context, name string, isInNetwork bool) (dto.ForgotPasswordResult, error) {
	var zero dto.ForgotPasswordResult
	if name = strings.TrimSpace(name); name == "" || len(name) > maxNameLen {
		return zero, fmt.Errorf("%w: kein Benutzername", ErrBadRequest)
	}
	u, err := s.Users.ByName(ctx, name)
	if err != nil {
		return zero, err
	}
	if u != nil && isProvider(u.PasswordResetProviderID, LDAPProviderID) {
		return s.forgotLDAP(u), nil
	}
	expires := s.now().Add(pinLifetime)
	path := filepath.Join(s.DataDir, pinPrefix+dto.MD5ID(strings.ToUpper(name)).String()+".json")
	if u != nil && isInNetwork && isProvider(providerOf(u), DefaultProviderID) {
		b := make([]byte, 4)
		_, _ = rand.Read(b)
		pin := fmt.Sprintf("%02X-%02X-%02X-%02X", b[0], b[1], b[2], b[3])
		data, err := json.Marshal(pinFile{pin, u.Name, path, dto.At(expires)})
		if err == nil {
			_ = os.Remove(path) // damit auch eine ältere, für alle lesbare Datei neu und mit 0600 entsteht
			err = writeFile(path, data)
		}
		if err != nil {
			return zero, fmt.Errorf("PIN-Datei: %w", err)
		}
		s.Log.Info("PIN zum Zurücksetzen abgelegt", "nutzer", u.Name, "datei", path)
	}
	return dto.ForgotPasswordResult{Action: dto.ForgotPasswordActionPinCode, PinExpirationDate: dto.P(dto.At(expires)), PinFile: path}, nil
}

// forgotLDAP nennt wie das Plugin die eingetragene Adresse; ohne Adresse hilft nur der Administrator.
func (s *Service) forgotLDAP(u *User) dto.ForgotPasswordResult {
	if s.LDAP != nil {
		if target := s.LDAP.Config().PasswordResetUrl; target != "" {
			target = strings.NewReplacer("$userId", u.ID.String(), "$userName", strings.ReplaceAll(url.QueryEscape(strings.ToLower(u.Name)), "+", "%20")).Replace(target)
			return dto.ForgotPasswordResult{Action: dto.ForgotPasswordActionPinCode, PinFile: target}
		}
	}
	return dto.ForgotPasswordResult{Action: dto.ForgotPasswordActionContactAdmin}
}

// RedeemPin löst eine PIN ein: Sie wird das neue Passwort. Falsche PINs sind begrenzt.
func (s *Service) RedeemPin(ctx context.Context, pin, remoteIP string) (r dto.PinRedeemResult, err error) {
	err = s.limited(remoteIP, func() (err error) { r, err = s.redeemPin(ctx, pin); return err })
	return r, err
}

func (s *Service) redeemPin(ctx context.Context, pin string) (dto.PinRedeemResult, error) {
	var zero dto.PinRedeemResult
	s.pins.mu.Lock()
	defer s.pins.mu.Unlock()
	now := s.now()
	for len(s.pins.fails) > 0 && now.Sub(s.pins.fails[0]) > pinWindow {
		s.pins.fails = s.pins.fails[1:]
	}
	if len(s.pins.fails) >= pinTries {
		return zero, TooManyAttempts{pinWindow - now.Sub(s.pins.fails[0])}
	}
	want := normalPin(pin)
	if want == "" {
		return zero, fmt.Errorf("%w: keine PIN", ErrBadRequest)
	}
	files, _ := filepath.Glob(filepath.Join(globEscape(s.DataDir), pinPrefix+"*"))
	res := dto.PinRedeemResult{UsersReset: dto.List[string]{}}
	for i, path := range files {
		if i == pinMaxFiles {
			break
		}
		f, err := readPin(path)
		if err != nil {
			s.Log.Warn("PIN-Datei nicht lesbar", "datei", path, "err", err)
			continue
		}
		if f.ExpirationDate.Before(now) {
			_ = os.Remove(path)
			continue
		}
		have := normalPin(f.Pin)
		if len(have) < 8 || subtle.ConstantTimeCompare([]byte(have), []byte(want)) != 1 {
			continue
		}
		u, err := s.Users.ByName(ctx, f.UserName)
		if err != nil {
			return zero, err
		}
		if u == nil {
			return zero, fmt.Errorf("%w: Nutzer zur PIN", ErrNotFound)
		}
		// Erst löschen: Lässt sich die Datei nicht entfernen, gälte die PIN sonst weiter.
		if err := os.Remove(path); err != nil {
			return zero, fmt.Errorf("PIN-Datei: %w", err)
		}
		if err := s.ChangePassword(ctx, u.ID, strings.TrimSpace(pin)); err != nil {
			return zero, err
		}
		s.Log.Info("Passwort per PIN zurückgesetzt", "nutzer", u.Name)
		res.UsersReset = append(res.UsersReset, u.Name)
	}
	if len(res.UsersReset) == 0 {
		s.pins.fails = append(s.pins.fails, now)
		return zero, fmt.Errorf("%w: keine Anfrage mit dieser PIN", ErrNotFound)
	}
	res.Success = true
	return res, nil
}

func normalPin(s string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), "-", ""))
}

func globEscape(dir string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(dir)
}

func readPin(path string) (f pinFile, err error) {
	if st, err := os.Lstat(path); err != nil {
		return f, err
	} else if !st.Mode().IsRegular() {
		return f, errors.New("keine gewöhnliche Datei")
	}
	r, err := os.Open(path)
	if err != nil {
		return f, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, 16<<10))
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	return f, err
}
