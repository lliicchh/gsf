package network

import (
	"encoding/json"
	"log/slog"
	"net/http"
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
