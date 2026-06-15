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

	// 输出框架内置指标（兼容旧格式）
	snap := hs.srv.Metrics().Snapshot()
	fmt.Fprintf(w, "# HELP gsf_connections_total Total connections since start\n")
	fmt.Fprintf(w, "# TYPE gsf_connections_total counter\n")
	fmt.Fprintf(w, "gsf_connections_total %d\n\n", snap.ConnectionsTotal)

	fmt.Fprintf(w, "# HELP gsf_connections_current Current active connections\n")
	fmt.Fprintf(w, "# TYPE gsf_connections_current gauge\n")
	fmt.Fprintf(w, "gsf_connections_current %d\n\n", snap.ConnectionsCurrent)

	fmt.Fprintf(w, "# HELP gsf_messages_in_total Total inbound messages\n")
	fmt.Fprintf(w, "# TYPE gsf_messages_in_total counter\n")
	fmt.Fprintf(w, "gsf_messages_in_total %d\n\n", snap.MessagesIn)

	fmt.Fprintf(w, "# HELP gsf_messages_out_total Total outbound messages\n")
	fmt.Fprintf(w, "# TYPE gsf_messages_out_total counter\n")
	fmt.Fprintf(w, "gsf_messages_out_total %d\n\n", snap.MessagesOut)

	fmt.Fprintf(w, "# HELP gsf_messages_bytes_in_total Total inbound bytes\n")
	fmt.Fprintf(w, "# TYPE gsf_messages_bytes_in_total counter\n")
	fmt.Fprintf(w, "gsf_messages_bytes_in_total %d\n\n", snap.MessagesBytesIn)

	fmt.Fprintf(w, "# HELP gsf_messages_bytes_out_total Total outbound bytes\n")
	fmt.Fprintf(w, "# TYPE gsf_messages_bytes_out_total counter\n")
	fmt.Fprintf(w, "gsf_messages_bytes_out_total %d\n\n", snap.MessagesBytesOut)

	fmt.Fprintf(w, "# HELP gsf_handshake_errors_total Handshake failures\n")
	fmt.Fprintf(w, "# TYPE gsf_handshake_errors_total counter\n")
	fmt.Fprintf(w, "gsf_handshake_errors_total %d\n\n", snap.HandshakeErrors)

	fmt.Fprintf(w, "# HELP gsf_rate_limit_drops_total Messages dropped by rate limiter\n")
	fmt.Fprintf(w, "# TYPE gsf_rate_limit_drops_total counter\n")
	fmt.Fprintf(w, "gsf_rate_limit_drops_total %d\n\n", snap.RateLimitDrops)

	fmt.Fprintf(w, "# HELP gsf_slow_client_kicks_total Slow clients kicked\n")
	fmt.Fprintf(w, "# TYPE gsf_slow_client_kicks_total counter\n")
	fmt.Fprintf(w, "gsf_slow_client_kicks_total %d\n\n", snap.SlowClientKicks)

	fmt.Fprintf(w, "# HELP gsf_panic_count_total Handler panics recovered\n")
	fmt.Fprintf(w, "# TYPE gsf_panic_count_total counter\n")
	fmt.Fprintf(w, "gsf_panic_count_total %d\n\n", snap.PanicCount)

	fmt.Fprintf(w, "# HELP gsf_seq_mismatch_total Sequence number mismatches\n")
	fmt.Fprintf(w, "# TYPE gsf_seq_mismatch_total counter\n")
	fmt.Fprintf(w, "gsf_seq_mismatch_total %d\n\n", snap.SeqMismatch)

	// 输出扩展指标（histogram、业务计数等）
	Registry().WritePrometheus(w)
}

// handlePprof 内置 pprof 端点
// 访问: /debug/pprof/, /debug/pprof/goroutine, /debug/pprof/heap, etc.
func (hs *HealthServer) handlePprof(w http.ResponseWriter, r *http.Request) {
	// 使用标准库的 pprof handler
	http.DefaultServeMux.ServeHTTP(w, r)
}
