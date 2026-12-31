package livetv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

// browser gibt das Original gegenüber Sendern an, wenn für den Tuner nichts eingestellt ist.
const browser = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36"

// statusError meldet eine Antwort, die kein Erfolg ist.
type statusError struct {
	host string
	code int
}

func (e *statusError) Error() string { return fmt.Sprintf("%s antwortet mit %d", e.host, e.code) }

// newClient: Verbindungsaufbau und Kopfzeilen sind begrenzt, die Dauer nicht, denn ein Sender endet nie. Wer etwas Endliches lädt, setzt die
// Grenze im context.
func newClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout, t.ResponseHeaderTimeout = 10*time.Second, 30*time.Second
	t.MaxResponseHeaderBytes = 256 << 10
	return &http.Client{Transport: t, CheckRedirect: func(_ *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("zu viele Weiterleitungen")
		}
		return nil
	}}
}

// request holt eine Adresse. In Fehlern steht nur der Rechner, nie die ganze Adresse.
func (s *Service) request(ctx context.Context, method, address, agent string) (*http.Response, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, errors.New("ungültige Adresse")
	}
	r, err := http.NewRequestWithContext(ctx, method, address, nil)
	if err != nil {
		return nil, errors.New("ungültige Adresse")
	}
	if blank(agent) {
		agent = s.agent
	}
	r.Header.Set("User-Agent", agent)
	res, err := s.client.Do(r)
	if err != nil {
		for ue := (*url.Error)(nil); errors.As(err, &ue); {
			err = ue.Err
		}
		return nil, fmt.Errorf("%s: %w", u.Host, err)
	}
	if res.StatusCode/100 != 2 {
		res.Body.Close()
		return nil, &statusError{u.Host, res.StatusCode}
	}
	return res, nil
}

const maxJSON = 32 << 20

func (s *Service) getJSON(ctx context.Context, address string, target any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := s.request(ctx, http.MethodGet, address, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxJSON+1))
	if err != nil {
		return fmt.Errorf("%s: %w", Host(address), err)
	}
	if len(b) > maxJSON {
		return fmt.Errorf("%s: die Antwort ist zu groß", Host(address))
	}
	if err := json.Unmarshal(b, target); err != nil {
		return fmt.Errorf("%s: %w", Host(address), err)
	}
	return nil
}
