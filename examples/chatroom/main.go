// 聊天室完整示例
// 演示 gsf 框架的核心用法：路由、中间件、Session 数据、广播
//
// 启动: go run ./examples/chatroom
// 客户端: go run ./examples/chatroom/client

package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"server-base/gsf"
)

// ============================================================
// 消息定义
// ============================================================

const (
	MsgLogin    uint16 = 10
	MsgLoginOK  uint16 = 11
	MsgChat     uint16 = 12
	MsgChatPush uint16 = 13
	MsgOnline   uint16 = 14
	MsgOffline  uint16 = 15
)

type LoginReq struct {
	Nickname string `json:"nickname"`
}

type LoginResp struct {
	Ok      bool   `json:"ok"`
	Players int    `json:"players"`
	Msg     string `json:"msg,omitempty"`
}

type ChatMsg struct {
	From    string `json:"from"`
	Content string `json:"content"`
	Time    int64  `json:"time"`
}

type PlayerEvent struct {
	Nickname string `json:"nickname"`
	Online   int    `json:"online"`
}

// ============================================================
// 房间管理
// ============================================================

type Room struct {
	mu       sync.RWMutex
	sessions map[uint64]*gsf.Session
}

func NewRoom() *Room {
	return &Room{sessions: make(map[uint64]*gsf.Session)}
}

func (r *Room) Join(s *gsf.Session) {
	r.mu.Lock()
	r.sessions[s.ID()] = s
	r.mu.Unlock()
}

func (r *Room) Leave(s *gsf.Session) {
	r.mu.Lock()
	delete(r.sessions, s.ID())
	r.mu.Unlock()
}

func (r *Room) Broadcast(msg *gsf.Msg) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, s := range r.sessions {
		s.Send(msg)
	}
}

func (r *Room) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.sessions)
}

// ============================================================
// 主程序
// ============================================================

var room = NewRoom()

func main() {
	router := gsf.NewRouter()

	// 全局中间件
	router.Use(gsf.DecompressInboundMiddleware()) // 自动解压

	// 注册 handler
	router.Handle(MsgLogin, handleLogin)
	router.Handle(MsgChat, handleChat)

	server, err := gsf.NewServer(":9000", router,
		gsf.WithMaxConnections(1000),
		gsf.WithRateLimit(20, 40),
	)
	if err != nil {
		log.Fatal(err)
	}

	server.SetHooks(gsf.Hooks{
		OnSessionCreate: func(s *gsf.Session) error {
			fmt.Printf("+ 新连接 session=%d\n", s.ID())
			return nil
		},
		OnSessionDestroy: func(s *gsf.Session) {
			nick, _ := gsf.SessionGet[string](s, "nickname")
			if nick != "" {
				room.Leave(s)
				// 广播下线通知
				data, _ := json.Marshal(&PlayerEvent{Nickname: nick, Online: room.Count()})
				room.Broadcast(&gsf.Msg{Type: MsgOffline, Data: data})
				fmt.Printf("- %s 离开了 (在线: %d)\n", nick, room.Count())
			}
		},
	})

	// 启动 WebSocket（H5 客户端可用）
	server.StartWebSocket(":19000")

	// 健康检查
	health := gsf.NewHealthServer(server, ":8080")
	health.Start()

	fmt.Println("=== 聊天室启动 ===")
	fmt.Println("  TCP: :9000")
	fmt.Println("  WS:  :19000/ws")
	fmt.Println("  健康: :8080/healthz")
	fmt.Println()

	// 优雅关闭
	go func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
		<-ch
		fmt.Println("\n正在关闭...")
		server.Stop()
		os.Exit(0)
	}()

	server.Start()
}

func handleLogin(s *gsf.Session, msg *gsf.Msg) {
	var req LoginReq
	json.Unmarshal(msg.Data, &req)

	if req.Nickname == "" {
		data, _ := json.Marshal(&LoginResp{Ok: false, Msg: "nickname required"})
		s.Send(&gsf.Msg{Type: MsgLoginOK, Data: data})
		return
	}

	// 保存昵称到 session
	s.Set("nickname", req.Nickname)

	// 加入房间
	room.Join(s)

	// 回复
	data, _ := json.Marshal(&LoginResp{Ok: true, Players: room.Count()})
	s.Send(&gsf.Msg{Type: MsgLoginOK, Data: data})

	// 广播上线通知
	event, _ := json.Marshal(&PlayerEvent{Nickname: req.Nickname, Online: room.Count()})
	room.Broadcast(&gsf.Msg{Type: MsgOnline, Data: event})

	fmt.Printf("+ %s 加入了聊天室 (在线: %d)\n", req.Nickname, room.Count())
}

func handleChat(s *gsf.Session, msg *gsf.Msg) {
	nick, ok := gsf.SessionGet[string](s, "nickname")
	if !ok {
		gsf.SendError(s, gsf.ErrCodeUnauthorized, "please login first")
		return
	}

	var content struct {
		Text string `json:"text"`
	}
	json.Unmarshal(msg.Data, &content)

	if content.Text == "" {
		return
	}

	// 广播聊天消息
	chat, _ := json.Marshal(&ChatMsg{
		From:    nick,
		Content: content.Text,
		Time:    time.Now().UnixMilli(),
	})
	room.Broadcast(&gsf.Msg{Type: MsgChatPush, Data: chat})

	fmt.Printf("[%s] %s\n", nick, content.Text)
}
