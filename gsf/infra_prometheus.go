package gsf

import (
	"fmt"
	"io"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================
// Prometheus 风格的指标收集器
//
// 不引入 prometheus/client_golang 依赖，自己实现轻量版本：
//   - Counter: 单调递增计数器
//   - Gauge: 可增减的度量值
//   - Histogram: 延迟分布（预定义桶）
//
// 通过 /metrics/prometheus 端点输出标准 Prometheus 文本格式
// 支持 label（维度标签）用于 service、msg_type 等
// ============================================================

// PrometheusRegistry 全局指标注册表
type PrometheusRegistry struct {
	mu         sync.RWMutex
	counters   map[string]*PrometheusCounter
	gauges     map[string]*PrometheusGauge
	histograms map[string]*PrometheusHistogram
}

var globalRegistry = &PrometheusRegistry{
	counters:   make(map[string]*PrometheusCounter),
	gauges:     make(map[string]*PrometheusGauge),
	histograms: make(map[string]*PrometheusHistogram),
}

// Registry 获取全局指标注册表
func Registry() *PrometheusRegistry {
	return globalRegistry
}

// ============================================================
// Counter
// ============================================================

// PrometheusCounter 计数器（带 label 支持）
type PrometheusCounter struct {
	name   string
	help   string
	mu     sync.RWMutex
	values map[string]*atomic.Uint64 // labelKey → value
}

// NewCounter 创建并注册一个 Counter
func NewCounter(name, help string) *PrometheusCounter {
	c := &PrometheusCounter{
		name:   name,
		help:   help,
		values: make(map[string]*atomic.Uint64),
	}
	globalRegistry.mu.Lock()
	globalRegistry.counters[name] = c
	globalRegistry.mu.Unlock()
	return c
}

// Inc 增加计数（无 label）
func (c *PrometheusCounter) Inc() {
	c.Add(1, "")
}

// Add 增加指定值
func (c *PrometheusCounter) Add(v uint64, labels string) {
	c.mu.RLock()
	counter, ok := c.values[labels]
	c.mu.RUnlock()

	if ok {
		counter.Add(v)
		return
	}

	c.mu.Lock()
	if counter, ok = c.values[labels]; ok {
		c.mu.Unlock()
		counter.Add(v)
		return
	}
	counter = &atomic.Uint64{}
	counter.Add(v)
	c.values[labels] = counter
	c.mu.Unlock()
}

// ============================================================
// Gauge
// ============================================================

// PrometheusGauge 度量值
type PrometheusGauge struct {
	name   string
	help   string
	mu     sync.RWMutex
	values map[string]*atomic.Int64
}

// NewGauge 创建并注册一个 Gauge
func NewGauge(name, help string) *PrometheusGauge {
	g := &PrometheusGauge{
		name:   name,
		help:   help,
		values: make(map[string]*atomic.Int64),
	}
	globalRegistry.mu.Lock()
	globalRegistry.gauges[name] = g
	globalRegistry.mu.Unlock()
	return g
}

// Set 设置值
func (g *PrometheusGauge) Set(v int64, labels string) {
	g.mu.RLock()
	gauge, ok := g.values[labels]
	g.mu.RUnlock()

	if ok {
		gauge.Store(v)
		return
	}

	g.mu.Lock()
	if gauge, ok = g.values[labels]; ok {
		g.mu.Unlock()
		gauge.Store(v)
		return
	}
	gauge = &atomic.Int64{}
	gauge.Store(v)
	g.values[labels] = gauge
	g.mu.Unlock()
}

// Inc 加 1
func (g *PrometheusGauge) Inc(labels string) {
	g.mu.RLock()
	gauge, ok := g.values[labels]
	g.mu.RUnlock()

	if ok {
		gauge.Add(1)
		return
	}

	g.mu.Lock()
	if gauge, ok = g.values[labels]; ok {
		g.mu.Unlock()
		gauge.Add(1)
		return
	}
	gauge = &atomic.Int64{}
	gauge.Store(1)
	g.values[labels] = gauge
	g.mu.Unlock()
}

// Dec 减 1
func (g *PrometheusGauge) Dec(labels string) {
	g.mu.RLock()
	gauge, ok := g.values[labels]
	g.mu.RUnlock()

	if ok {
		gauge.Add(-1)
		return
	}

	g.mu.Lock()
	if gauge, ok = g.values[labels]; ok {
		g.mu.Unlock()
		gauge.Add(-1)
		return
	}
	gauge = &atomic.Int64{}
	gauge.Store(-1)
	g.values[labels] = gauge
	g.mu.Unlock()
}

// ============================================================
// Histogram
// ============================================================

// PrometheusHistogram 延迟直方图
type PrometheusHistogram struct {
	name    string
	help    string
	buckets []float64 // 桶边界（秒）
	mu      sync.RWMutex
	series  map[string]*histogramData // labels → data
}

type histogramData struct {
	counts []atomic.Uint64 // 每个桶的计数
	sum    atomic.Uint64   // 总和（以纳秒存储，输出时转秒）
	count  atomic.Uint64   // 总观测次数
}

// DefaultLatencyBuckets 默认延迟桶（秒）
var DefaultLatencyBuckets = []float64{
	0.0001, 0.0005, 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0,
}

// NewHistogram 创建并注册一个 Histogram
func NewHistogram(name, help string, buckets []float64) *PrometheusHistogram {
	if len(buckets) == 0 {
		buckets = DefaultLatencyBuckets
	}
	sort.Float64s(buckets)

	h := &PrometheusHistogram{
		name:    name,
		help:    help,
		buckets: buckets,
		series:  make(map[string]*histogramData),
	}
	globalRegistry.mu.Lock()
	globalRegistry.histograms[name] = h
	globalRegistry.mu.Unlock()
	return h
}

// Observe 记录一个观测值（秒）
func (h *PrometheusHistogram) Observe(v float64, labels string) {
	data := h.getOrCreate(labels)

	// 累加 sum（纳秒精度）
	data.sum.Add(uint64(v * 1e9))
	data.count.Add(1)

	// 找到对应的桶
	for i, boundary := range h.buckets {
		if v <= boundary {
			data.counts[i].Add(1)
			return
		}
	}
	// 超出所有桶，放入 +Inf（最后一个桶之后）
	data.counts[len(h.buckets)].Add(1)
}

// ObserveDuration 记录一个 time.Duration
func (h *PrometheusHistogram) ObserveDuration(d time.Duration, labels string) {
	h.Observe(d.Seconds(), labels)
}

func (h *PrometheusHistogram) getOrCreate(labels string) *histogramData {
	h.mu.RLock()
	data, ok := h.series[labels]
	h.mu.RUnlock()

	if ok {
		return data
	}

	h.mu.Lock()
	if data, ok = h.series[labels]; ok {
		h.mu.Unlock()
		return data
	}
	data = &histogramData{
		counts: make([]atomic.Uint64, len(h.buckets)+1), // +1 for +Inf
	}
	h.series[labels] = data
	h.mu.Unlock()
	return data
}

// ============================================================
// 输出 Prometheus 文本格式
// ============================================================

// WritePrometheus 将所有注册的指标输出为 Prometheus 文本格式
func (r *PrometheusRegistry) WritePrometheus(w io.Writer) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	// Counters
	for _, c := range r.counters {
		fmt.Fprintf(w, "# HELP %s %s\n", c.name, c.help)
		fmt.Fprintf(w, "# TYPE %s counter\n", c.name)
		c.mu.RLock()
		for labels, val := range c.values {
			if labels == "" {
				fmt.Fprintf(w, "%s %d\n", c.name, val.Load())
			} else {
				fmt.Fprintf(w, "%s{%s} %d\n", c.name, labels, val.Load())
			}
		}
		c.mu.RUnlock()
		fmt.Fprintln(w)
	}

	// Gauges
	for _, g := range r.gauges {
		fmt.Fprintf(w, "# HELP %s %s\n", g.name, g.help)
		fmt.Fprintf(w, "# TYPE %s gauge\n", g.name)
		g.mu.RLock()
		for labels, val := range g.values {
			if labels == "" {
				fmt.Fprintf(w, "%s %d\n", g.name, val.Load())
			} else {
				fmt.Fprintf(w, "%s{%s} %d\n", g.name, labels, val.Load())
			}
		}
		g.mu.RUnlock()
		fmt.Fprintln(w)
	}

	// Histograms
	for _, h := range r.histograms {
		fmt.Fprintf(w, "# HELP %s %s\n", h.name, h.help)
		fmt.Fprintf(w, "# TYPE %s histogram\n", h.name)
		h.mu.RLock()
		for labels, data := range h.series {
			labelPrefix := ""
			if labels != "" {
				labelPrefix = labels + ","
			}

			var cumulative uint64
			for i, boundary := range h.buckets {
				cumulative += data.counts[i].Load()
				le := fmt.Sprintf("%g", boundary)
				fmt.Fprintf(w, "%s_bucket{%sle=\"%s\"} %d\n", h.name, labelPrefix, le, cumulative)
			}
			// +Inf bucket
			cumulative += data.counts[len(h.buckets)].Load()
			fmt.Fprintf(w, "%s_bucket{%sle=\"+Inf\"} %d\n", h.name, labelPrefix, cumulative)

			sumSec := float64(data.sum.Load()) / 1e9
			fmt.Fprintf(w, "%s_sum{%s} %s\n", h.name, labels, formatFloat(sumSec))
			fmt.Fprintf(w, "%s_count{%s} %d\n", h.name, labels, data.count.Load())
		}
		h.mu.RUnlock()
		fmt.Fprintln(w)
	}
}

func formatFloat(f float64) string {
	if f == 0 {
		return "0"
	}
	if math.IsInf(f, 1) {
		return "+Inf"
	}
	return fmt.Sprintf("%.6f", f)
}

// ============================================================
// 预定义业务指标（框架层 + 游戏业务层）
// ============================================================

var (
	// Handler 处理延迟
	MetricHandlerDuration = NewHistogram(
		"gsf_handler_duration_seconds",
		"Handler processing time in seconds",
		DefaultLatencyBuckets,
	)

	// 认证相关
	MetricAuthAttempts = NewCounter("gsf_auth_attempts_total", "Total authentication attempts")
	MetricAuthSuccess  = NewCounter("gsf_auth_success_total", "Successful authentications")
	MetricAuthFailures = NewCounter("gsf_auth_failures_total", "Failed authentications")

	// 匹配相关
	MetricMatchQueueSize = NewGauge("gsf_match_queue_size", "Current match queue size")
	MetricMatchSuccess   = NewCounter("gsf_match_success_total", "Successful matches")
	MetricMatchTimeout   = NewCounter("gsf_match_timeout_total", "Match timeouts")
	MetricMatchDuration  = NewHistogram("gsf_match_duration_seconds", "Time from enqueue to match", nil)

	// 战斗相关
	MetricBattleRooms   = NewGauge("gsf_battle_rooms_active", "Active battle rooms")
	MetricBattleTickLag = NewHistogram("gsf_battle_tick_lag_seconds", "Battle tick processing lag", nil)

	// 断线重连
	MetricReconnectAttempts = NewCounter("gsf_reconnect_attempts_total", "Reconnection attempts")
	MetricReconnectSuccess  = NewCounter("gsf_reconnect_success_total", "Successful reconnections")

	// Gateway 转发
	MetricGatewayForwards = NewCounter("gsf_gateway_forwards_total", "Messages forwarded by gateway")
	MetricGatewayLatency  = NewHistogram("gsf_gateway_forward_duration_seconds", "Gateway forward latency", nil)
)

// ============================================================
// MetricsMiddleware (增强版) — 记录每个 handler 的延迟
// ============================================================

// PrometheusMetricsMiddleware 使用 Histogram 记录 handler 延迟
func PrometheusMetricsMiddleware() Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			start := time.Now()
			next(s, msg)
			duration := time.Since(start)
			labels := fmt.Sprintf(`msg_type="%d"`, msg.Type)
			MetricHandlerDuration.ObserveDuration(duration, labels)
		}
	}
}
