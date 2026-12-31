package livetv

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

const (
	packet     = 188     // Länge eines Pakets in MPEG-TS
	liveBehind = 20000   // so viel vor dem Ende steigt ein neuer Leser ein
	keepBehind = 1 << 30 // so viel bleibt für Zuschauer stehen, die angehalten haben; älterer Platz wird freigegeben
	readStall  = 30 * time.Second
)

// sharedStream schreibt einen Sender in eine Datei, aus der beliebig viele Zuschauer lesen (SharedHttpStream).
type sharedStream struct {
	id, file string
	begin    time.Time
	cancel   context.CancelFunc
	done     chan struct{}

	mu       sync.Mutex
	more     chan struct{} // zu, sobald Neues da ist
	size     int64
	start    int64 // davor ist der Platz freigegeben
	err      error
	finished bool
	readers  int
	last     time.Time
}

// share ruft einen Sender ab und wartet auf die ersten Bytes.
func (s *Service) share(ctx context.Context, address, agent string) (*sharedStream, error) {
	run, cancel := context.WithCancel(s.base)
	x := &sharedStream{id: dto.NewID().String(), begin: time.Now(), last: time.Now(), cancel: cancel, done: make(chan struct{}), more: make(chan struct{})}
	x.file = filepath.Join(s.Config.Transcodes(), x.id+".ts")
	fail := func(err error) (*sharedStream, error) { cancel(); return nil, err }
	if err := os.MkdirAll(filepath.Dir(x.file), 0o755); err != nil {
		return fail(err)
	}
	stop := context.AfterFunc(ctx, cancel) // nur bis die ersten Bytes da sind; danach gehört der Strom allen
	res, err := s.request(run, http.MethodGet, address, agent)
	if err != nil {
		return fail(err)
	}
	f, err := os.OpenFile(x.file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		res.Body.Close()
		return fail(err)
	}
	first := make(chan struct{})
	s.wg.Go(func() {
		defer close(x.done)
		err := rescue.Call(s.log, "Abruf eines Senders", func() error { return x.copy(run, f, res.Body, first) })
		if err != nil && run.Err() == nil {
			s.log.Warn("Sender abgebrochen", "quelle", Host(address), "fehler", err)
		}
		x.finish(err)
		_ = os.Remove(x.file) // wer noch liest, behält die Datei offen
	})
	select {
	case <-first:
		stop()
		return x, nil
	case <-x.done:
		stop()
		if x.err == nil {
			return fail(errors.New("der Sender liefert nichts"))
		}
		return fail(x.err)
	}
}

func (x *sharedStream) copy(ctx context.Context, f *os.File, body io.ReadCloser, first chan struct{}) error {
	defer f.Close()
	defer body.Close()
	stalled := time.AfterFunc(readStall, func() { body.Close() }) // ein Sender, der nichts mehr schickt, hält sonst den Tuner
	defer stalled.Stop()
	b := make([]byte, 128<<10)
	for {
		n, err := body.Read(b)
		stalled.Reset(readStall)
		if n > 0 {
			if _, e := f.Write(b[:n]); e != nil {
				return e
			}
			if x.grow(int64(n)) == int64(n) {
				close(first)
			}
			x.free(f)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return errors.Join(ctx.Err(), err)
		}
	}
}

func (x *sharedStream) grow(n int64) int64 {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.size += n
	close(x.more)
	x.more = make(chan struct{})
	return x.size
}

// free gibt in großen Schritten Platz am Anfang der Datei frei.
func (x *sharedStream) free(f *os.File) {
	const step = 64 << 20
	x.mu.Lock()
	from, to := x.start, x.size-keepBehind
	x.mu.Unlock()
	if to -= to % step; to-from < step {
		return
	}
	if punch(f, from, to-from) != nil {
		to = from // das Dateisystem kann es nicht; dann wächst die Datei wie im Original
	}
	x.mu.Lock()
	x.start = to
	x.mu.Unlock()
}

func (x *sharedStream) finish(err error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.finished, x.err = true, err
	close(x.more)
	x.more = make(chan struct{})
}

func (x *sharedStream) ended() bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.finished
}

func (x *sharedStream) activity() (reading bool, last time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.readers > 0, x.last
}

func (x *sharedStream) close() {
	x.cancel()
	<-x.done
}

// open liest ab kurz vor dem Ende; am Anfang des Stroms ab dem Beginn.
func (x *sharedStream) open(ctx context.Context) (io.ReadCloser, error) {
	f, err := os.Open(x.file)
	if err != nil {
		return nil, ErrNotFound
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	r := &streamReader{x: x, f: f, ctx: ctx}
	if time.Since(x.begin) > 10*time.Second {
		r.pos = max(x.size-liveBehind, x.start, 0)
		r.pos -= r.pos % packet
	}
	x.readers++
	return r, nil
}

type streamReader struct {
	x    *sharedStream
	f    *os.File
	ctx  context.Context
	pos  int64
	once sync.Once
}

func (r *streamReader) Read(b []byte) (int, error) {
	for {
		r.x.mu.Lock()
		size, start, finished, more := r.x.size, r.x.start, r.x.finished, r.x.more
		r.x.mu.Unlock()
		if r.pos < start { // zu lange angehalten: weiter geht es dort, wo noch etwas da ist
			r.pos = start + (packet-start%packet)%packet
		}
		if r.pos < size {
			n, err := r.f.ReadAt(b[:min(int64(len(b)), size-r.pos)], r.pos)
			r.pos += int64(n)
			if n > 0 {
				return n, nil
			}
			return 0, err
		}
		if finished {
			return 0, io.EOF
		}
		select {
		case <-more:
		case <-r.ctx.Done():
			return 0, r.ctx.Err()
		}
	}
}

func (r *streamReader) Close() error {
	r.once.Do(func() {
		r.x.mu.Lock()
		r.x.readers--
		r.x.last = time.Now()
		r.x.mu.Unlock()
	})
	return r.f.Close()
}
