// 混合模式集群示例
//
// 所有组件都由框架内置，业务层只需配置连接地址
//
// 前置: etcd (localhost:2379) + Redis (localhost:6379) + NATS (localhost:4222)
// 运行: go run ./demo/cluster/

package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"time"

	"github.com/nats-io/nats.go"

	"server-base/network"
)

func main() {
	// ============================================================
	// 1. 创建组合注册中心（框架内置）
	// ============================================================
	registry, err := network.NewCombinedRegistry(
		[]string{"localhost:2379"}, // etcd
		"localhost:6379",           // redis
	)
	if err != nil {
		log.Fatalf("Registry: %v", err)
	}
	defer registry.Close()

	// ============================================================
	// 2. 启动节点 1
	// ============================================================
	pubsub1, err := network.NewNatsPubSub(nats.DefaultURL)
	if err != nil {
		log.Fatalf("NATS: %v", err)
	}
	peer1, err := network.NewTCPPeerTransport("127.0.0.1:7001")
	if err != nil {
		log.Fatalf("Peer: %v", err)
	}

	router1 := network.NewRouter()
	server1, _ := network.NewServer("127.0.0.1:9001", router1,
		network.WithShutdownDrainTime(100*time.Millisecond),
	)

	cluster1 := network.NewCluster(network.ClusterConfig{
		NodeID:   "node-1",
		Peer:     peer1,
		PubSub:   pubsub1,
		Registry: registry,
	}, server1)

	registry.Register("node-1", "127.0.0.1:7001")
	registry.Etcd().SetCallbacks(
		func(info *network.NodeInfo) { peer1.RegisterPeer(info.NodeID, info.PeerAddr) },
		func(nodeID string) { peer1.RemovePeer(nodeID) },
	)

	server1.SetHooks(network.Hooks{
		OnSessionCreate: func(s *network.Session) {
			cluster1.BindSession(s.ID())
			fmt.Printf("[Node-1] 玩家上线 session=%d\n", s.ID())
		},
		OnSessionDestroy: func(s *network.Session) {
			cluster1.UnbindSession(s.ID())
		},
	})

	go server1.Start()
	cluster1.Start()

	// ============================================================
	// 3. 启动节点 2
	// ============================================================
	pubsub2, err := network.NewNatsPubSub(nats.DefaultURL)
	if err != nil {
		log.Fatalf("NATS: %v", err)
	}
	peer2, err := network.NewTCPPeerTransport("127.0.0.1:7002")
	if err != nil {
		log.Fatalf("Peer: %v", err)
	}

	router2 := network.NewRouter()
	server2, _ := network.NewServer("127.0.0.1:9002", router2,
		network.WithShutdownDrainTime(100*time.Millisecond),
	)

	cluster2 := network.NewCluster(network.ClusterConfig{
		NodeID:   "node-2",
		Peer:     peer2,
		PubSub:   pubsub2,
		Registry: registry,
	}, server2)

	registry.Register("node-2", "127.0.0.1:7002")
	registry.Etcd().SetCallbacks(
		func(info *network.NodeInfo) { peer2.RegisterPeer(info.NodeID, info.PeerAddr) },
		func(nodeID string) { peer2.RemovePeer(nodeID) },
	)

	server2.SetHooks(network.Hooks{
		OnSessionCreate: func(s *network.Session) {
			cluster2.BindSession(s.ID())
			fmt.Printf("[Node-2] 玩家上线 session=%d\n", s.ID())
		},
		OnSessionDestroy: func(s *network.Session) {
			cluster2.UnbindSession(s.ID())
		},
		OnClusterRoomMsg: func(roomID string, msg *network.Msg) {
			fmt.Printf("[Node-2] 房间消息 room=%s: %s\n", roomID, string(msg.Data))
			server2.Broadcast(msg)
		},
	})

	go server2.Start()
	cluster2.Start()

	time.Sleep(800 * time.Millisecond)
	fmt.Println("=== 集群启动完毕 ===\n")

	// ============================================================
	// 4. 连接客户端 + 演示
	// ============================================================
	clientB := mustConnect("127.0.0.1:9002")
	defer clientB.Close()

	go func() {
		for {
			msg, err := recvMsg(clientB)
			if err != nil {
				return
			}
			if msg.Type != network.MsgTypeHeartbeat {
				fmt.Printf("[ClientB] ← %s\n", string(msg.Data))
			}
		}
	}()
	time.Sleep(200 * time.Millisecond)

	fmt.Println("--- 点对点 (Redis→TCP直连) ---")
	cluster1.SendToSession(1, &network.Msg{Type: 10, Data: []byte("私聊: Hi!")})
	time.Sleep(500 * time.Millisecond)

	fmt.Println("--- 广播 (NATS) ---")
	cluster1.Broadcast(&network.Msg{Type: 10, Data: []byte("全服公告!")})
	time.Sleep(500 * time.Millisecond)

	fmt.Println("--- 房间 (NATS) ---")
	cluster1.SendToRoom("lobby", &network.Msg{Type: 10, Data: []byte("有人来了!")})
	time.Sleep(500 * time.Millisecond)

	fmt.Println("\n=== 完成 ===")
	cluster1.Stop()
	cluster2.Stop()
	server1.Stop()
	server2.Stop()
}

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
