package gsf

import (
	"bytes"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPrometheusCounter_Basic(t *testing.T) {
	c := NewCounter("ptest_counter", "A test counter")
	c.Inc()
	c.Inc()
	c.Add(3, "")

	c.mu.RLock()
	val := c.values[""].Load()
	c.mu.RUnlock()
	if val != 5 {
		t.Fatalf("expected 5, got %d", val)
	}
}

func TestPrometheusCounter_Labels(t *testing.T) {
	c := NewCounter("ptest_labeled", "Counter with labels")
	c.Add(1, `service="lobby"`)
	c.Add(3, `service="lobby"`)
	c.Add(2, `service="battle"`)

	c.mu.RLock()
	lobbyVal := c.values[`service="lobby"`].Load()
	battleVal := c.values[`service="battle"`].Load()
	c.mu.RUnlock()

	if lobbyVal != 4 {
		t.Fatalf("lobby: expected 4, got %d", lobbyVal)
	}
	if battleVal != 2 {
		t.Fatalf("battle: expected 2, got %d", battleVal)
	}
}

func TestPrometheusGauge_Basic(t *testing.T) {
	g := NewGauge("ptest_gauge", "A test gauge")
	g.Set(42, "")
	g.Inc("")
	g.Inc("")
	g.Dec("")

	g.mu.RLock()
	val := g.values[""].Load()
	g.mu.RUnlock()

	if val != 43 {
		t.Fatalf("expected 43, got %d", val)
	}
}

func TestPrometheusHistogram_Buckets(t *testing.T) {
	h := NewHistogram("ptest_histogram", "A test histogram", []float64{0.01, 0.05, 0.1, 0.5, 1.0})

	h.Observe(0.005, "") // bucket 0.01
	h.Observe(0.03, "")  // bucket 0.05
	h.Observe(0.08, "")  // bucket 0.1
	h.Observe(0.3, "")   // bucket 0.5
	h.Observe(2.0, "")   // +Inf

	h.mu.RLock()
	data := h.series[""]
	h.mu.RUnlock()

	if data.count.Load() != 5 {
		t.Fatalf("expected count 5, got %d", data.count.Load())
	}
	if data.counts[0].Load() != 1 {
		t.Fatalf("bucket 0.01: expected 1, got %d", data.counts[0].Load())
	}
	if data.counts[1].Load() != 1 {
		t.Fatalf("bucket 0.05: expected 1, got %d", data.counts[1].Load())
	}
	if data.counts[2].Load() != 1 {
		t.Fatalf("bucket 0.1: expected 1, got %d", data.counts[2].Load())
	}
	if data.counts[3].Load() != 1 {
		t.Fatalf("bucket 0.5: expected 1, got %d", data.counts[3].Load())
	}
	if data.counts[5].Load() != 1 { // +Inf (index = len(buckets))
		t.Fatalf("bucket +Inf: expected 1, got %d", data.counts[5].Load())
	}
}

func TestPrometheusHistogram_Duration(t *testing.T) {
	h := NewHistogram("ptest_duration", "Duration test", DefaultLatencyBuckets)
	h.ObserveDuration(5*time.Millisecond, `handler="move"`)
	h.ObserveDuration(50*time.Millisecond, `handler="move"`)
	h.ObserveDuration(200*time.Millisecond, `handler="move"`)

	h.mu.RLock()
	data := h.series[`handler="move"`]
	h.mu.RUnlock()

	if data.count.Load() != 3 {
		t.Fatalf("expected 3 observations, got %d", data.count.Load())
	}
}

func TestRegistry_WritePrometheus(t *testing.T) {
	reg := &PrometheusRegistry{
		counters:   make(map[string]*PrometheusCounter),
		gauges:     make(map[string]*PrometheusGauge),
		histograms: make(map[string]*PrometheusHistogram),
	}

	c := &PrometheusCounter{
		name:   "write_test_counter",
		help:   "Test",
		values: make(map[string]*atomic.Uint64),
	}
	v := &atomic.Uint64{}
	v.Store(42)
	c.values[""] = v
	reg.counters["write_test_counter"] = c

	var buf bytes.Buffer
	reg.WritePrometheus(&buf)

	output := buf.String()
	if !strings.Contains(output, "write_test_counter 42") {
		t.Fatalf("expected counter in output, got:\n%s", output)
	}
	if !strings.Contains(output, "# TYPE write_test_counter counter") {
		t.Fatalf("expected TYPE header, got:\n%s", output)
	}
}
