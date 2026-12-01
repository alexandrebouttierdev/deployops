package queue

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"
)

func TestSlogAdapterLevels(t *testing.T) {
	var buf bytes.Buffer
	a := slogAdapter{slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))}

	a.Debug("d")
	a.Info("i", 1)
	a.Warn("w")
	a.Error("e")

	want := []struct{ level, msg string }{{"DEBUG", "d"}, {"INFO", "i1"}, {"WARN", "w"}, {"ERROR", "e"}}
	dec := json.NewDecoder(&buf)
	for _, w := range want {
		var rec map[string]any
		if err := dec.Decode(&rec); err != nil {
			t.Fatal(err)
		}
		if rec["level"] != w.level || rec["msg"] != w.msg {
			t.Errorf("record = %v, want %s %q", rec, w.level, w.msg)
		}
	}
}

func TestQueuePriorities(t *testing.T) {
	if !(queuePriorities[QueueCritical] > queuePriorities[QueueDefault] &&
		queuePriorities[QueueDefault] > queuePriorities[QueueLow]) {
		t.Fatalf("priorities must be strictly ordered: %v", queuePriorities)
	}
}
