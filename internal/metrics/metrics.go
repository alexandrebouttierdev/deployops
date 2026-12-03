// Package metrics exposes minimal technical metrics in the Prometheus text
// format (specification §17): request latencies, task durations, failures
// and pending tasks. It has no dependency and keeps label sets small and
// bounded (route templates, task types).
package metrics

import (
	"crypto/subtle"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Registry holds the metrics of a process.
type Registry struct {
	mu         sync.Mutex
	counters   map[string]*Counter
	histograms map[string]*Histogram
	gauges     map[string]GaugeFunc
	help       map[string]string
}

// GaugeFunc reports gauge values per label set at scrape time.
type GaugeFunc func() map[string]float64

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{counters: map[string]*Counter{}, histograms: map[string]*Histogram{}, gauges: map[string]GaugeFunc{}, help: map[string]string{}}
}

// Labels renders a label set: Labels("method", "GET", "route", "/x").
func Labels(kv ...string) string {
	if len(kv) == 0 {
		return ""
	}
	var b strings.Builder
	for i := 0; i+1 < len(kv); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(kv[i])
		b.WriteString(`="`)
		b.WriteString(escape(kv[i+1]))
		b.WriteByte('"')
	}
	return b.String()
}

func escape(v string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(v)
}

// Counter is a monotonic counter per label set.
type Counter struct {
	mu     sync.Mutex
	values map[string]float64
}

// Counter returns (creating it) the counter called name.
func (r *Registry) Counter(name, help string) *Counter {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.counters[name]; ok {
		return c
	}
	c := &Counter{values: map[string]float64{}}
	r.counters[name], r.help[name] = c, help
	return c
}

// Inc adds one for labels (built with Labels).
func (c *Counter) Inc(labels string) {
	c.mu.Lock()
	c.values[labels]++
	c.mu.Unlock()
}

// DefaultBuckets suit durations from milliseconds to minutes (seconds).
var DefaultBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300, 900}

// Histogram observes values per label set.
type Histogram struct {
	mu      sync.Mutex
	buckets []float64
	series  map[string]*series
}

type series struct {
	counts []uint64
	sum    float64
	count  uint64
}

// Histogram returns (creating it) the histogram called name.
func (r *Registry) Histogram(name, help string, buckets []float64) *Histogram {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h, ok := r.histograms[name]; ok {
		return h
	}
	h := &Histogram{buckets: slices.Clone(buckets), series: map[string]*series{}}
	r.histograms[name], r.help[name] = h, help
	return h
}

// Observe records v for labels.
func (h *Histogram) Observe(labels string, v float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.series[labels]
	if !ok {
		s = &series{counts: make([]uint64, len(h.buckets))}
		h.series[labels] = s
	}
	for i, b := range h.buckets {
		if v <= b {
			s.counts[i]++
		}
	}
	s.sum += v
	s.count++
}

// Gauge registers a gauge computed at scrape time.
func (r *Registry) Gauge(name, help string, f GaugeFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gauges[name], r.help[name] = f, help
}

func num(v float64) string {
	if math.IsInf(v, 1) {
		return "+Inf"
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func withLabels(name, labels string) string {
	if labels == "" {
		return name
	}
	return name + "{" + labels + "}"
}

func joinLabels(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "," + b
}

// Write renders every metric in the Prometheus text format, sorted.
func (r *Registry) Write(w io.Writer) error {
	r.mu.Lock()
	counters, histograms, gauges, help := maps.Clone(r.counters), maps.Clone(r.histograms), maps.Clone(r.gauges), maps.Clone(r.help)
	r.mu.Unlock()
	var b strings.Builder
	head := func(name, kind string) { fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help[name], name, kind) }

	for _, name := range slices.Sorted(maps.Keys(counters)) {
		c := counters[name]
		head(name, "counter")
		c.mu.Lock()
		for _, l := range slices.Sorted(maps.Keys(c.values)) {
			fmt.Fprintf(&b, "%s %s\n", withLabels(name, l), num(c.values[l]))
		}
		c.mu.Unlock()
	}
	for _, name := range slices.Sorted(maps.Keys(histograms)) {
		h := histograms[name]
		head(name, "histogram")
		h.mu.Lock()
		for _, l := range slices.Sorted(maps.Keys(h.series)) {
			s := h.series[l]
			for i, bound := range h.buckets {
				fmt.Fprintf(&b, "%s %d\n", withLabels(name+"_bucket", joinLabels(l, `le="`+num(bound)+`"`)), s.counts[i])
			}
			fmt.Fprintf(&b, "%s %d\n", withLabels(name+"_bucket", joinLabels(l, `le="+Inf"`)), s.count)
			fmt.Fprintf(&b, "%s %s\n", withLabels(name+"_sum", l), num(s.sum))
			fmt.Fprintf(&b, "%s %d\n", withLabels(name+"_count", l), s.count)
		}
		h.mu.Unlock()
	}
	for _, name := range slices.Sorted(maps.Keys(gauges)) {
		head(name, "gauge")
		values := gauges[name]()
		for _, l := range slices.Sorted(maps.Keys(values)) {
			fmt.Fprintf(&b, "%s %s\n", withLabels(name, l), num(values[l]))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// Handler serves the registry. With an empty token the endpoint is
// disabled (404); otherwise the scraper must send "Authorization: Bearer
// <token>" (metrics reveal activity, not secrets).
func Handler(r *Registry, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if token == "" {
			http.NotFound(w, req)
			return
		}
		got, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = r.Write(w)
	})
}
