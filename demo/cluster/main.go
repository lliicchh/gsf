// 集群示例：两个游戏节点通过 NATS 通信
// 演示：玩家 A 在节点 1，玩家 B 在节点 2，跨节点消息互通
//
// 前置条件: NATS 服务已启动（默认 localhost:4222）
// 运行: go run ./demo/cluster/

package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"time"

	"github.com/nats-io/nats.go"

	"server-base/network"
)

// ============================================================
// 1. NATS 实现 ClusterTransport
// ============================================================

const clusterSubject = "game.cluster"

// NatsTransport 基于 NATS 的集群传输实现
type NatsTransport struct {
	nodeID string
	nc     *nats.Conn
	inbox  chan *network.ClusterMsg
	sub    *nats.Subscription
}

func NewNatsTransport(nodeID, natsURL string) (*NatsTransport, error) {
	nc, err := nats.Connect(natsURL)
	if err != nil {
		return nil, fmt.Errorf("nats connect: %w", err)
	}

	t := &NatsTransport{
		nodeID: nodeID,
		nc:     nc,
		inbox:  make(chan *network.ClusterMsg, 1024),
	}

	// 订阅集群主题
	sub, err := nc.Subscribe(clusterSubject, func(m *nats.Msg) {
		var cmsg network.ClusterMsg
		if err := json.Unmarshal(m.Data, &cmsg); err != nil {
			return
		}
		select {
		case t.inbox <- &cmsg:
		default:
			// inbox 满了，丢弃
		}
	})
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("nats subscribe: %w", err)
	}
	t.sub = sub

	return t, nil
}

func (t *NatsTransport) NodeID() string { return t.nodeID }

func (t *NatsTransport) Publish(msg *network.ClusterMsg) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return t.nc.Publish(clusterSubject, data)
}

func (t *NatsTransport) Subscribe() <-chan *network.ClusterMsg {
	return t.inbox
}

func (t *NatsTransport) Close() error {
	if t.sub != nil {
		t.sub.Unsubscribe()
	}
	t.nc.Close()
	return nil
}

// ClusterMsg 需要 JSON 序列化支持
// 给 network.Msg 加 JSON tag（通过包装）
func init() {
	// network.ClusterMsg 的字段已经是导出的，json.Marshal 可以直接用
}

// ============================================================
// 2. 主程序
// ============================================================

func main() {
	natsURL := nats.DefaultURL // localhost:4222

	// --- 节点 1 (端口 9001) ---
	transport1, err := NewNatsTransport("node-1", natsURL)
	if err != nil {
		log.Fatalf("Node-1 NATS 连接失败: %v", err)
	}

	router1 := network.NewRouter()
	server1, _ := network.NewServer("127.0.0.1:9001", router1,
		network.WithShutdownDrainTime(100*time.Millisecond),
	)
	server1.SetHooks(network.Hooks{
		OnSessionCreate: func(s *network.Session) {
			fmt.Printf("[Node-1] 玩家上线 session=%d\n", s.ID())
		},
	})
	cluster1 := network.NewCluster(transport1, server1)
	go server1.Start()
	cluster1.Start()

	// --- 节点 2 (端口 9002) ---
	transport2, err := NewNatsTransport("node-2", natsURL)
	if err != nil {
		log.Fatalf("Node-2 NATS 连接失败: %v", err)
	}

	router2 := network.NewRouter()
	server2, _ := network.NewServer("127.0.0.1:9002", router2,
		network.WithShutdownDrainTime(100*time.Millisecond),
	)
	server2.SetHooks(network.Hooks{
		OnSessionCreate: func(s *network.Session) {
			fmt.Printf("[Node-2] 玩家上线 session=%d\n", s.ID())
		},
		OnClusterRoomMsg: func(roomID string, msg *network.Msg) {
			fmt.Printf("[Node-2] 收到跨节点房间消息 room=%s: %s\n", roomID, string(msg.Data))
			server2.Broadcast(msg)
		},
	})
	cluster2 := network.NewCluster(transport2, server2)
	go server2.Start()
	cluster2.Start()

	time.Sleep(500 * time.Millisecond)
	fmt.Println("=== 两个节点启动完毕 (通过 NATS 通信) ===")
	fmt.Println("  Node-1: :9001")
	fmt.Println("  Node-2: :9002")
	fmt.Printf("  NATS:   %s\n\n", natsURL)

	// ============================================================
	// 3. 连接客户端
	// ============================================================

	clientA := mustConnect("127.0.0.1:9001")
	defer clientA.Close()
	fmt.Println("[ClientA] 已连接到 Node-1")

	clientB := mustConnect("127.0.0.1:9002")
	defer clientB.Close()
	fmt.Println("[ClientB] 已连接到 Node-2")

	time.Sleep(200 * time.Millisecond)

	// 玩家 B 后台收消息
	go func() {
		for {
			msg, err := recvMsg(clientB)
			if err != nil {
				return
			}
			if msg.Type == network.MsgTypeHeartbeat {
				continue
			}
			fmt.Printf("[ClientB] ← 收到消息: %s\n", string(msg.Data))
		}
	}()

	// ============================================================
	// 4. 演示跨节点通信
	// ============================================================

	fmt.Println("\n--- 演示 1: 全服广播 ---")
	fmt.Println("[Node-1] 广播: '维护通知: 5分钟后停服'")
	cluster1.Broadcast(&network.Msg{Type: 10, Data: []byte("维护通知: 5分钟后停服")})
	time.Sleep(500 * time.Millisecond)

	fmt.Println("\n--- 演示 2: 跨节点房间消息 ---")
	fmt.Println("[Node-1] 向房间 lobby 发送: '新玩家加入'")
	cluster1.SendToRoom("lobby", &network.Msg{Type: 10, Data: []byte("新玩家加入")})
	time.Sleep(500 * time.Millisecond)

	fmt.Println("\n--- 演示 3: 跨节点点对点 ---")
	fmt.Println("[Node-1] 发给 Node-2 的 session=1: '私聊: 你好!'")
	cluster1.SendToSession(1, &network.Msg{Type: 10, Data: []byte("私聊: 你好!")})
	time.Sleep(500 * time.Millisecond)

	fmt.Println("\n=== 演示结束 ===")

	cluster1.Stop()
	cluster2.Stop()
	server1.Stop()
	server2.Stop()
}

// ============================================================
// 客户端工具
// ============================================================

func mustConnect(addr string) net.Conn {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		panic(err)
	}
	body := make([]byte, 2)
	binary.BigEndian.PutUint16(body, network.ProtocolVersion)
	buf := make([]byte, network.MsgHeaderSize+2)
	binary.BigEndian.PutUint32(buf[0:4], 2)
	binary.BigEndian.PutUint16(buf[4:6], network.MsgTypeHandshake)
	binary.BigEndian.PutUint32(buf[6:10], 0)
	copy(buf[network.MsgHeaderSize:], body)
	conn.Write(buf)
	resp := make([]byte, network.MsgHeaderSize+2)
	io.ReadFull(conn, resp)
	return conn
}

func recvMsg(conn net.Conn) (*network.Msg, error) {
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	header := make([]byte, network.MsgHeaderSize)
	if _, err := io.ReadFull(conn, header); err != nil {
		return nil, err
	}
	bodyLen := binary.BigEndian.Uint32(header[0:4])
	msgType := binary.BigEndian.Uint16(header[4:6])
	var payload []byte
	if bodyLen > 0 {
		payload = make([]byte, bodyLen)
		if _, err := io.ReadFull(conn, payload); err != nil {
			return nil, err
		}
	}
	return &network.Msg{Type: msgType, Data: payload}, nil
}
