// 聊天室客户端
// 用法: go run ./examples/chatroom/client -nick=Alice

package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"server-base/gsf"
)

const (
	MsgLogin    uint16 = 10
	MsgLoginOK  uint16 = 11
	MsgChat     uint16 = 12
	MsgChatPush uint16 = 13
	MsgOnline   uint16 = 14
	MsgOffline  uint16 = 15
)

var nickname = flag.String("nick", "Player", "你的昵称")

func main() {
	flag.Parse()

	client, err := gsf.Dial(":9000", gsf.WithOnDisconnect(func() {
		fmt.Println("\n⚠️  与服务器断开连接")
		os.Exit(1)
	}))
	if err != nil {
		fmt.Printf("连接失败: %v\n", err)
		os.Exit(1)
	}
	defer client.Close()

	// 消息回调
	client.Start(func(msg *gsf.Msg) {
		switch msg.Type {
		case MsgLoginOK:
			var resp struct {
				Ok      bool   `json:"ok"`
				Players int    `json:"players"`
				Msg     string `json:"msg"`
			}
			json.Unmarshal(msg.Data, &resp)
			if resp.Ok {
				fmt.Printf("✅ 登录成功，当前在线: %d\n", resp.Players)
			} else {
				fmt.Printf("❌ 登录失败: %s\n", resp.Msg)
			}

		case MsgChatPush:
			var chat struct {
				From    string `json:"from"`
				Content string `json:"content"`
				Time    int64  `json:"time"`
			}
			json.Unmarshal(msg.Data, &chat)
			t := time.UnixMilli(chat.Time).Format("15:04:05")
			fmt.Printf("[%s] %s: %s\n", t, chat.From, chat.Content)

		case MsgOnline:
			var event struct {
				Nickname string `json:"nickname"`
				Online   int    `json:"online"`
			}
			json.Unmarshal(msg.Data, &event)
			fmt.Printf("📢 %s 加入了聊天室 (在线: %d)\n", event.Nickname, event.Online)

		case MsgOffline:
			var event struct {
				Nickname string `json:"nickname"`
				Online   int    `json:"online"`
			}
			json.Unmarshal(msg.Data, &event)
			fmt.Printf("📢 %s 离开了 (在线: %d)\n", event.Nickname, event.Online)

		case gsf.MsgTypeError:
			var errResp struct {
				Code int    `json:"code"`
				Msg  string `json:"msg"`
			}
			json.Unmarshal(msg.Data, &errResp)
			fmt.Printf("⚠️  错误: %s\n", errResp.Msg)
		}
	})

	// 登录
	loginData, _ := json.Marshal(map[string]string{"nickname": *nickname})
	client.Send(&gsf.Msg{Type: MsgLogin, Data: loginData})
	time.Sleep(300 * time.Millisecond)

	// 输入循环
	fmt.Println("输入消息回车发送，Ctrl+C 退出")
	fmt.Println("---")

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		text := scanner.Text()
		if text == "" {
			continue
		}
		data, _ := json.Marshal(map[string]string{"text": text})
		client.Send(&gsf.Msg{Type: MsgChat, Data: data})
	}
}
