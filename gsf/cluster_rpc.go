package gsf

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
)

// ============================================================
// 服务间 RPC（基于 NATS request/reply）
//
// 用于后端服务之间的同步调用，如：
//   match → battle: "创建房间"
//   lobby → social: "查好友在线状态"
//
// 使用方式：
//   rpc := gsf.NewServiceRPC(natsURL, "match-1")
//   resp, err := rpc.Call("battle.create_room", req, 3*time.Second)
//   rpc.Handle("match.find_match", handler)
// ============================================================

// ServiceRPC 服务间 RPC
type ServiceRPC struct {
	nc        *nats.Conn
	serviceID string
}

// NewServiceRPC 创建服务间 RPC 客户端
func NewServiceRPC(natsURL, serviceID string) (*ServiceRPC, error) {
	nc, err := nats.Connect(natsURL)
	if err != nil {
		return nil, fmt.Errorf("nats connect: %w", err)
	}
	return &ServiceRPC{nc: nc, serviceID: serviceID}, nil
}

// Call 发起 RPC 调用（同步等待响应）
// subject: 目标服务的处理主题，如 "battle.create_room"
// req: 请求数据（会 JSON 编码）
// timeout: 超时时间
func (r *ServiceRPC) Call(subject string, req any, timeout time.Duration) ([]byte, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	msg, err := r.nc.Request(subject, data, timeout)
	if err != nil {
		return nil, fmt.Errorf("rpc call %s: %w", subject, err)
	}

	return msg.Data, nil
}

// CallJSON 发起 RPC 并自动解码响应
func (r *ServiceRPC) CallJSON(subject string, req any, resp any, timeout time.Duration) error {
	data, err := r.Call(subject, req, timeout)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, resp)
}

// Handle 注册 RPC 处理函数
// subject: 监听的主题，如 "battle.create_room"
// handler: 收到请求时调用，返回值作为响应
func (r *ServiceRPC) Handle(subject string, handler func(data []byte) ([]byte, error)) {
	r.nc.Subscribe(subject, func(msg *nats.Msg) {
		resp, err := handler(msg.Data)
		if err != nil {
			// 返回错误
			errResp, _ := json.Marshal(map[string]string{"error": err.Error()})
			msg.Respond(errResp)
			return
		}
		msg.Respond(resp)
	})

	Logger.Info("rpc handler registered",
		slog.String("service", r.serviceID),
		slog.String("subject", subject),
	)
}

// HandleJSON 注册 JSON 自动解码的 RPC 处理函数
func HandleJSON[Req any, Resp any](rpc *ServiceRPC, subject string, handler func(req *Req) (*Resp, error)) {
	rpc.Handle(subject, func(data []byte) ([]byte, error) {
		var req Req
		if err := json.Unmarshal(data, &req); err != nil {
			return nil, fmt.Errorf("unmarshal request: %w", err)
		}
		resp, err := handler(&req)
		if err != nil {
			return nil, err
		}
		return json.Marshal(resp)
	})
}

// Close 关闭 RPC
func (r *ServiceRPC) Close() {
	r.nc.Close()
}

// Publish 发布消息（无需响应）
func (r *ServiceRPC) Publish(subject string, data []byte) error {
	return r.nc.Publish(subject, data)
}

// PublishJSON 发布 JSON 编码的消息
func (r *ServiceRPC) PublishJSON(subject string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return r.nc.Publish(subject, data)
}

// Subscribe 订阅消息（异步回调）
func (r *ServiceRPC) Subscribe(subject string, handler func(data []byte)) error {
	_, err := r.nc.Subscribe(subject, func(msg *nats.Msg) {
		handler(msg.Data)
	})
	if err != nil {
		return fmt.Errorf("subscribe %s: %w", subject, err)
	}
	Logger.Info("subscribed",
		slog.String("service", r.serviceID),
		slog.String("subject", subject),
	)
	return nil
}

// SubscribeWithSubject 订阅消息（回调带 subject，用于通配符订阅时提取路由信息）
func (r *ServiceRPC) SubscribeWithSubject(subject string, handler func(subject string, data []byte)) error {
	_, err := r.nc.Subscribe(subject, func(msg *nats.Msg) {
		handler(msg.Subject, msg.Data)
	})
	if err != nil {
		return fmt.Errorf("subscribe %s: %w", subject, err)
	}
	Logger.Info("subscribed",
		slog.String("service", r.serviceID),
		slog.String("subject", subject),
	)
	return nil
}
