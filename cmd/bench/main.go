// 压测工具
// 批量建连、高频发消息，验证服务器承载能力
//
// 用法:
//   go run ./cmd/bench -addr=:9000 -clients=100 -duration=10s -rate=50
//   go run ./cmd/bench -addr=:9100 -clients=1000 -duration=30s -rate=100 -msg=move
//
// 参数:
//   -addr       目标服务器地址（默认 :9000）
//   -clients    并发连接数（默认 100）
//   -duration   压测持续时间（默认 10s）
//   -rate       每个连接每秒发送消息数（默认 50）
//   -msg        消息类型: ping / move / chat / join / mix（默认 mix）

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"server-base/gen"
	"server-base/network"
)

var (
	addr     = flag.String("addr", ":9000", "目标服务器地址")
	clients  = flag.Int("clients", 100, "并发连接数")
	duration = flag.Duration("duration", 10*time.Second, "压测持续时间")
	rate     = flag.Int("rate", 50, "每连接每秒消息数")
	msgType  = flag.String("msg", "mix", "消息类型: ping/move/chat/join/mix")
)

// 统计
var stats struct {
	connected  atomic.Int64
	connFailed atomic.Int64
	sent       atomic.Int64
	received   atomic.Int64
	errors     atomic.Int64
	latencySum atomic.Int64 // 纳秒总和
	latencyMax atomic.Int64
	latencyMin atomic.Int64
}

func main() {
	flag.Parse()

	fmt.Println("=== 游戏服务器压测工具 ===")
	fmt.Printf("  目标:     %s\n", *addr)
	fmt.Printf("  连接数:   %d\n", *clients)
	fmt.Printf("  持续时间: %s\n", *duration)
	fmt.Printf("  发送频率: %d msg/s/conn\n", *rate)
	fmt.Printf("  消息类型: %s\n", *msgType)
	fmt.Printf("  预计 QPS: %d\n", *clients**rate)
	fmt.Println()

	stats.latencyMin.Store(int64(time.Hour)) // 初始化为极大值

	stopCh := make(chan struct{})
	var wg sync.WaitGroup

	// 建连阶段
	fmt.Printf("🔗 建立连接中...\n")
	startTime := time.Now()

	for i := range *clients {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			runBot(id, stopCh)
		}(i)
		// 控制建连速度，避免瞬间打满
		if i > 0 && i%100 == 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}

	// 等待所有连接建立
	time.Sleep(time.Duration(*clients/100+1) * 100 * time.Millisecond)
	fmt.Printf("✅ 已连接: %d / 失败: %d (耗时 %v)\n\n",
		stats.connected.Load(), stats.connFailed.Load(), time.Since(startTime).Round(time.Millisecond))

	// 压测阶段
	fmt.Printf("🚀 压测开始 (%s)...\n", *duration)
	pressStart := time.Now()

	// 实时统计打印
	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		var lastSent, lastRecv int64
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				sent := stats.sent.Load()
				recv := stats.received.Load()
				fmt.Printf("  [%3.0fs] sent=%d (+%d/s) recv=%d (+%d/s) err=%d\n",
					time.Since(pressStart).Seconds(),
					sent, sent-lastSent,
					recv, recv-lastRecv,
					stats.errors.Load(),
				)
				lastSent = sent
				lastRecv = recv
			}
		}
	}()

	// 等待持续时间
	time.Sleep(*duration)
	close(stopCh)

	// 等待所有 goroutine 退出
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}

	// 输出报告
	printReport(time.Since(pressStart))
}

func runBot(id int, stopCh chan struct{}) {
	client, err := network.Dial(*addr)
	if err != nil {
		stats.connFailed.Add(1)
		return
	}
	defer client.Close()
	stats.connected.Add(1)

	// 启动读循环
	client.Start(func(msg *network.Msg) {
		stats.received.Add(1)
	})

	// 发送循环
	interval := time.Second / time.Duration(*rate)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			start := time.Now()
			sendMessage(client)
			latency := time.Since(start).Nanoseconds()

			stats.sent.Add(1)
			stats.latencySum.Add(latency)

			// 更新最大延迟
			for {
				old := stats.latencyMax.Load()
				if latency <= old || stats.latencyMax.CompareAndSwap(old, latency) {
					break
				}
			}
			// 更新最小延迟
			for {
				old := stats.latencyMin.Load()
				if latency >= old || stats.latencyMin.CompareAndSwap(old, latency) {
					break
				}
			}
		}
	}
}

func sendMessage(client *network.Client) {
	switch *msgType {
	case "ping":
		client.Send(&network.Msg{Type: network.MsgTypeHeartbeat})
	case "move":
		sendMove(client)
	case "chat":
		sendChat(client)
	case "join":
		sendJoin(client)
	case "mix":
		// 随机混合
		switch rand.IntN(4) {
		case 0:
			sendMove(client)
		case 1:
			sendChat(client)
		case 2:
			sendJoin(client)
		case 3:
			client.Send(&network.Msg{Type: network.MsgTypeHeartbeat})
		}
	}
}

func sendMove(client *network.Client) {
	data, _ := json.Marshal(&gen.MoveReq{
		X: rand.Float32() * 1000,
		Y: rand.Float32() * 1000,
	})
	client.Send(&network.Msg{Type: gen.MsgTypeMoveReq, Data: data})
}

func sendChat(client *network.Client) {
	data, _ := json.Marshal(&gen.ChatReq{
		Content: fmt.Sprintf("msg-%d", rand.IntN(10000)),
		Channel: "world",
	})
	client.Send(&network.Msg{Type: gen.MsgTypeChatReq, Data: data})
}

func sendJoin(client *network.Client) {
	data, _ := json.Marshal(&gen.JoinRoomReq{
		RoomId: fmt.Sprintf("room-%d", rand.IntN(100)),
	})
	client.Send(&network.Msg{Type: gen.MsgTypeJoinRoomReq, Data: data})
}

func printReport(elapsed time.Duration) {
	sent := stats.sent.Load()
	recv := stats.received.Load()
	errs := stats.errors.Load()

	var avgLatency time.Duration
	if sent > 0 {
		avgLatency = time.Duration(stats.latencySum.Load() / sent)
	}

	maxLatency := time.Duration(stats.latencyMax.Load())
	minLatency := time.Duration(stats.latencyMin.Load())
	if minLatency == time.Hour {
		minLatency = 0
	}

	fmt.Println()
	fmt.Println("═══════════════════════════════════════════")
	fmt.Println("              压测报告")
	fmt.Println("═══════════════════════════════════════════")
	fmt.Printf("  持续时间:     %v\n", elapsed.Round(time.Millisecond))
	fmt.Printf("  连接数:       %d (失败 %d)\n", stats.connected.Load(), stats.connFailed.Load())
	fmt.Printf("  发送总量:     %d\n", sent)
	fmt.Printf("  接收总量:     %d\n", recv)
	fmt.Printf("  错误数:       %d\n", errs)
	fmt.Printf("  发送 QPS:     %.0f msg/s\n", float64(sent)/elapsed.Seconds())
	fmt.Printf("  接收 QPS:     %.0f msg/s\n", float64(recv)/elapsed.Seconds())
	fmt.Printf("  平均延迟:     %v\n", avgLatency.Round(time.Microsecond))
	fmt.Printf("  最小延迟:     %v\n", minLatency.Round(time.Microsecond))
	fmt.Printf("  最大延迟:     %v\n", maxLatency.Round(time.Microsecond))
	fmt.Println("═══════════════════════════════════════════")

	// 写入文件
	report := fmt.Sprintf("time=%s clients=%d sent=%d recv=%d qps=%.0f avg_latency=%v\n",
		time.Now().Format(time.RFC3339), stats.connected.Load(), sent, recv,
		float64(sent)/elapsed.Seconds(), avgLatency.Round(time.Microsecond))
	f, err := os.OpenFile("bench_result.txt", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		f.WriteString(report)
		f.Close()
		fmt.Printf("\n  结果已追加到 bench_result.txt\n")
	}
}
