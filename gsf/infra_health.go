package gsf

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	_ "net/http/pprof" // 注册 pprof handler 到 DefaultServeMux
)

// HealthServer 健康检查 HTTP 服务
// 提供 /healthz（存活）和 /readyz（就绪）端点
type HealthServer struct {
	srv     *Server
	httpSrv *http.Server
}

// NewHealthServer 创建健康检查 HTTP 服务
func NewHealthServer(gameServer *Server, addr string) *HealthServer {
	hs := &HealthServer{srv: gameServer}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", hs.handleHealthz)
	mux.HandleFunc("GET /readyz", hs.handleReadyz)
	mux.HandleFunc("GET /metrics", hs.handleMetrics)
	mux.HandleFunc("GET /metrics/prometheus", hs.handlePrometheus)
	mux.HandleFunc("GET /debug/pprof/", hs.handlePprof)

	hs.httpSrv = &http.Server{
		Addr:    addr,
		Handler: mux,
	}

	return hs
}

// Start 启动健康检查 HTTP 服务（非阻塞）
func (hs *HealthServer) Start() {
	go func() {
		Logger.Info("health server started", slog.String("addr", hs.httpSrv.Addr))
		if err := hs.httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			Logger.Error("health server error", slog.String("error", err.Error()))
		}
	}()
}

// Stop 停止健康检查服务
func (hs *HealthServer) Stop() {
	hs.httpSrv.Close()
}

// handleHealthz 存活探针 — 只要进程在就返回 200
func (hs *HealthServer) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}

// handleReadyz 就绪探针 — 服务器未关闭且能接受连接时返回 200
func (hs *HealthServer) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if hs.srv.closing.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte("shutting down"))
		return
	}
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ready"))
}

// handleMetrics 返回 JSON 格式的运行时指标
func (hs *HealthServer) handleMetrics(w http.ResponseWriter, r *http.Request) {
	snap := hs.srv.Metrics().Snapshot()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(snap)
}

// handlePrometheus 输出 Prometheus 文本格式的指标
func (hs *HealthServer) handlePrometheus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")

	serviceID := hs.srv.Metrics().ServiceID
	if serviceID != "" {
		fmt.Fprintf(w, "# service_id: %s\n\n", serviceID)
	}

	// 框架核心指标（直接从 atomic 读取，零开销）
	writeServerMetrics(w, hs.srv.Metrics())

	// 业务扩展指标（histogram、自定义 counter/gauge）
	Registry().WritePrometheus(w)
}

func writeServerMetrics(w http.ResponseWriter, m *Metrics) {
	type metric struct {
		name, help, mtype string
		value             int64
	}
	metrics := []metric{
		{"gsf_connections_total", "Total connections since start", "counter", int64(m.ConnectionsTotal.Load())},
		{"gsf_connections_current", "Current active connections", "gauge", m.ConnectionsCurrent.Load()},
		{"gsf_messages_in_total", "Total inbound messages", "counter", int64(m.MessagesIn.Load())},
		{"gsf_messages_out_total", "Total outbound messages", "counter", int64(m.MessagesOut.Load())},
		{"gsf_messages_bytes_in_total", "Total inbound bytes", "counter", int64(m.MessagesBytesIn.Load())},
		{"gsf_messages_bytes_out_total", "Total outbound bytes", "counter", int64(m.MessagesBytesOut.Load())},
		{"gsf_handshake_errors_total", "Handshake failures", "counter", int64(m.HandshakeErrors.Load())},
		{"gsf_rate_limit_drops_total", "Messages dropped by rate limiter", "counter", int64(m.RateLimitDrops.Load())},
		{"gsf_slow_client_kicks_total", "Slow clients kicked", "counter", int64(m.SlowClientKicks.Load())},
		{"gsf_panic_count_total", "Handler panics recovered", "counter", int64(m.PanicCount.Load())},
		{"gsf_seq_mismatch_total", "Sequence number mismatches", "counter", int64(m.SeqMismatch.Load())},
	}
	for _, met := range metrics {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n%s %d\n\n",
			met.name, met.help, met.name, met.mtype, met.name, met.value)
	}
}

// handlePprof 内置 pprof 端点
// 访问: /debug/pprof/, /debug/pprof/goroutine, /debug/pprof/heap, etc.
func (hs *HealthServer) handlePprof(w http.ResponseWriter, r *http.Request) {
	// 使用标准库的 pprof handler
	http.DefaultServeMux.ServeHTTP(w, r)
}
