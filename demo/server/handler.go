package main

import (
	"fmt"

	"server-base/network"
)

type RoomManager struct{}

func (m *RoomManager) BroadcastToRoom(c *network.Conn, msg *network.Msg) {

}

func (m *RoomManager) JoinRoom(c *network.Conn, payload any) {

}

type GameHandler struct {
	rooms *RoomManager
}

func (g *GameHandler) OnClientConnect(c *network.Conn) {
	fmt.Println("GameHandler.OnClientConnect")
}

func (g *GameHandler) OnClientDisconnect(c *network.Conn) {
	fmt.Println("GameHandler.OnClientDisconnect")
}

func (g *GameHandler) OnClientMessage(c *network.Conn, msg *network.Msg) {
	switch msg.Type {
	case 1: // 心跳
		c.Send(&network.Msg{Type: 1})

	case 2: // 玩家移动
		// 解析 payload（用 protobuf 或自定义格式）
		// 广播给同房间玩家
		g.rooms.BroadcastToRoom(c, msg)

	case 3: // 加入房间
		g.rooms.JoinRoom(c, msg.Data)
	}
}
