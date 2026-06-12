package main

import (
	"encoding/binary"
	"io"
	"net"
	"time"

	"server-base/network"
)

type Client struct {
	conn   net.Conn
	sendCh chan *network.Msg
	stopCh chan struct{}
}

func encode(msg *network.Msg) []byte {
	buf := make([]byte, network.MsgHeaderSize+len(msg.Data))
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(msg.Data)))
	binary.BigEndian.PutUint16(buf[4:6], msg.Type)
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

	var payload []byte
	if bodyLen > 0 {
		payload = make([]byte, bodyLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			return nil, err
		}
	}
	return &network.Msg{Type: msgType, Data: payload}, nil
}
func NewClient(addr string) (*Client, error) {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}
	return &Client{
		conn:   conn,
		sendCh: make(chan *network.Msg, 64),
		stopCh: make(chan struct{}),
	}, nil
}

func (c *Client) Send(msg *network.Msg) {
	select {
	case c.sendCh <- msg:
	case <-c.stopCh:
	}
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
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := encode(msg); err != nil {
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

func main() {
	client, err := NewClient(":8901")
	if err != nil {
		panic(err)
	}
	defer client.Close()

	client.Start(func(msg *network.Msg) {
		println("Received message:", string(msg.Data))
	})

	client.Send(&network.Msg{Type: 1, Data: []byte("Hello, server!")})

	client.Send(&network.Msg{Type: 2, Data: []byte("P1 move!")})

	time.Sleep(2 * time.Second)
}
