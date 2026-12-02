package pipeline

import (
	"context"
	"encoding/base64"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"deployops/internal/domain/deployment"
)

// minSecretLength: shorter secrets are not masked, as replacing one or two
// characters everywhere would make logs unreadable for no real protection.
const minSecretLength = 3

const (
	logBatch    = 100
	logInterval = time.Second
	truncated   = "[DeployOps] Logs tronqués : limite de lignes atteinte pour ce déploiement."
)

// logWriter persists deployment output in batches, masking secrets and
// enforcing the size limits of ADR-009.
type logWriter struct {
	store  Store
	id     uuid.UUID
	now    func() time.Time
	logger *slog.Logger

	mu      sync.Mutex
	step    deployment.StepName
	seq     int64
	written int
	pending []deployment.LogLine
	secrets []string
	cut     bool
	stop    chan struct{}
	done    chan struct{}
}

func newLogWriter(ctx context.Context, store Store, id uuid.UUID, now func() time.Time, logger *slog.Logger) (*logWriter, error) {
	seq, err := store.NextLogSeq(ctx, id)
	if err != nil {
		return nil, err
	}
	w := &logWriter{store: store, id: id, now: now, logger: logger, seq: seq, written: int(seq),
		stop: make(chan struct{}), done: make(chan struct{})}
	go w.loop()
	return w, nil
}

// mask registers values to hide; their base64 forms are masked too, as
// tools sometimes print encoded credentials.
func (w *logWriter) mask(values ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, v := range values {
		if len(v) < minSecretLength {
			continue
		}
		w.secrets = append(w.secrets, v, base64.StdEncoding.EncodeToString([]byte(v)))
	}
	// Longest first, so that a secret containing another is fully masked.
	sort.Slice(w.secrets, func(i, j int) bool { return len(w.secrets[i]) > len(w.secrets[j]) })
}

func (w *logWriter) setStep(s deployment.StepName) {
	w.mu.Lock()
	w.step = s
	w.mu.Unlock()
}

// sink adapts the writer to tool output.
func (w *logWriter) sink(stream, line string) { w.write(stream, line) }

// system writes a DeployOps message.
func (w *logWriter) system(line string) { w.write("system", line) }

func (w *logWriter) write(stream, line string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cut {
		return
	}
	if w.written >= deployment.MaxLogLines {
		w.cut = true
		w.append("system", truncated)
		return
	}
	for _, s := range w.secrets {
		line = strings.ReplaceAll(line, s, "***")
	}
	if len(line) > deployment.MaxLogLineBytes {
		line = line[:deployment.MaxLogLineBytes]
		for !utf8.ValidString(line) {
			line = line[:len(line)-1]
		}
	}
	w.append(stream, line)
}

// append adds a line; w.mu is held.
func (w *logWriter) append(stream, line string) {
	w.seq++
	w.written++
	w.pending = append(w.pending, deployment.LogLine{Seq: w.seq, Step: w.step, Stream: stream, Line: line, CreatedAt: w.now().UTC()})
	if len(w.pending) >= logBatch {
		w.flushLocked()
	}
}

func (w *logWriter) flushLocked() {
	if len(w.pending) == 0 {
		return
	}
	batch := w.pending
	w.pending = nil
	// Logs must survive a cancelled pipeline context.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := w.store.AppendLogs(ctx, w.id, batch); err != nil {
		w.logger.Warn("deployment logs lost", "deployment_id", w.id, "lines", len(batch), "error", err)
	}
}

func (w *logWriter) loop() {
	defer close(w.done)
	t := time.NewTicker(logInterval)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			w.mu.Lock()
			w.flushLocked()
			w.mu.Unlock()
		case <-w.stop:
			return
		}
	}
}

// close flushes the remaining lines and stops the writer.
func (w *logWriter) close() {
	close(w.stop)
	<-w.done
	w.mu.Lock()
	w.flushLocked()
	w.mu.Unlock()
}
