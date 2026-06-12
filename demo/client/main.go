package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"time"

	"server-base/gen"
	"server-base/network"
)

// ============================================================
// 简单客户端（演示用）
// 真实项目中客户端可以是 Unity/Unreal/Web 等
// ============================================================

type Client struct {
	conn   net.Conn
	sendCh chan *network.Msg
	stopCh chan struct{}
	outSeq atomic.Uint32
}

func NewClient(addr string) (*Client, error) {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}
	c := &Client{
		conn:   conn,
		sendCh: make(chan *network.Msg, 64),
		stopCh: make(chan struct{}),
	}
	if err := c.handshake(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("握手失败: %w", err)
	}
	return c, nil
}

func (c *Client) handshake() error {
	body := make([]byte, 2)
	binary.BigEndian.PutUint16(body, network.ProtocolVersion)
	buf := encode(&network.Msg{Type: network.MsgTypeHandshake, Data: body})

	c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.conn.Write(buf); err != nil {
		return err
	}

	c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, err := decode(c.conn)
	if err != nil {
		return err
	}
	if resp.Type != network.MsgTypeHandshake || len(resp.Data) < 2 {
		return fmt.Errorf("握手回复异常")
	}
	return nil
}

// SendProto 发送 JSON 编码的消息
func (c *Client) SendProto(msgType uint16, v any) {
	data, _ := json.Marshal(v)
	c.sendCh <- &network.Msg{Type: msgType, Data: data}
}

func (c *Client) Start(onMsg func(msg *network.Msg)) {
	go c.writeLoop()
	go c.readLoop(onMsg)
}

func (c *Client) readLoop(onMessage func(*network.Msg)) {
	defer c.Close()
	for {
		c.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		msg, err := decode(c.conn)
		if err != nil {
			return
		}
		if onMessage != nil {
			onMessage(msg)
		}
	}
}

func (c *Client) writeLoop() {
	for {
		select {
		case msg := <-c.sendCh:
			msg.Seq = c.outSeq.Add(1)
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := c.conn.Write(encode(msg)); err != nil {
				c.Close()
				return
			}
		case <-c.stopCh:
			return
		}
	}
}

func (c *Client) Close() {
	select {
	case <-c.stopCh:
	default:
		close(c.stopCh)
		c.conn.Close()
	}
}

func encode(msg *network.Msg) []byte {
	buf := make([]byte, network.MsgHeaderSize+len(msg.Data))
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(msg.Data)))
	binary.BigEndian.PutUint16(buf[4:6], msg.Type)
	binary.BigEndian.PutUint32(buf[6:10], msg.Seq)
	copy(buf[network.MsgHeaderSize:], msg.Data)
	return buf
}

func decode(r io.Reader) (*network.Msg, error) {
	header := make([]byte, network.MsgHeaderSize)
	if _, err := io.ReadFull(r, header); err != nil {
		return nil, err
	}
	bodyLen := binary.BigEndian.Uint32(header[0:4])
	msgType := binary.BigEndian.Uint16(header[4:6])
	seq := binary.BigEndian.Uint32(header[6:10])
	var payload []byte
	if bodyLen > 0 {
		payload = make([]byte, bodyLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			return nil, err
		}
	}
	return &network.Msg{Type: msgType, Seq: seq, Data: payload}, nil
}

// ============================================================
// main：模拟客户端行为
// ============================================================

func main() {
	client, err := NewClient(":8901")
	if err != nil {
		panic(err)
	}
	defer client.Close()

	fmt.Println("[Client] 连接成功，握手通过")

	client.Start(func(msg *network.Msg) {
		switch msg.Type {
		case network.MsgTypeHeartbeat:
			client.sendCh <- &network.Msg{Type: network.MsgTypeHeartbeat}
		case gen.MsgTypeMoveResp:
			var resp gen.MoveResp
			json.Unmarshal(msg.Data, &resp)
			fmt.Printf("[Client] 移动结果: ok=%v\n", resp.Ok)
		case gen.MsgTypeChatResp:
			var resp gen.ChatResp
			json.Unmarshal(msg.Data, &resp)
			fmt.Printf("[Client] 聊天结果: ok=%v ts=%d\n", resp.Ok, resp.Timestamp)
		case gen.MsgTypeJoinRoomResp:
			var resp gen.JoinRoomResp
			json.Unmarshal(msg.Data, &resp)
			fmt.Printf("[Client] 加入房间: ok=%v 房间人数=%d\n", resp.Ok, resp.PlayerCount)
		default:
			fmt.Printf("[Client] 收到消息 type=%d data=%s\n", msg.Type, string(msg.Data))
		}
	})

	// 模拟游戏操作
	fmt.Println("\n--- 开始游戏 ---")

	fmt.Println("[Client] → 加入房间 lobby")
	client.SendProto(gen.MsgTypeJoinRoomReq, &gen.JoinRoomReq{RoomId: "lobby"})
	time.Sleep(300 * time.Millisecond)

	fmt.Println("[Client] → 移动到 (10.5, 20.3)")
	client.SendProto(gen.MsgTypeMoveReq, &gen.MoveReq{X: 10.5, Y: 20.3})
	time.Sleep(300 * time.Millisecond)

	fmt.Println("[Client] → 发送聊天")
	client.SendProto(gen.MsgTypeChatReq, &gen.ChatReq{Content: "大家好!", Channel: "world"})
	time.Sleep(300 * time.Millisecond)

	fmt.Println("[Client] → 再次移动到 (50.0, 80.0)")
	client.SendProto(gen.MsgTypeMoveReq, &gen.MoveReq{X: 50.0, Y: 80.0})
	time.Sleep(500 * time.Millisecond)

	fmt.Println("\n--- 游戏结束 ---")
}
