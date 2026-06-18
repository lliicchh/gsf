// protodemo 演示 rorm 把 blob 编码从默认 msgpack 切换到 protobuf:
// 只在启动时多调一行 codecpb.Install(),Store/Save/Get 等业务代码完全不变。
//
// 直接运行: go run ./cmd/protodemo
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/vmihailenco/msgpack/v5"
	"google.golang.org/protobuf/proto"

	"server-base/rorm/codec/codecpb"
	"server-base/rorm/example/pb"
	"server-base/rorm/store"
)

func main() {
	ctx := context.Background()

	mr, err := miniredis.Run()
	if err != nil {
		panic(err)
	}
	defer mr.Close()
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	// ==== 唯一的切换点:把 rorm 的全局 blob 编码设成 protobuf ====
	codecpb.Install()
	fmt.Println("== rorm protobuf codec demo (已切换全局 codec = protobuf) ==")

	ps := store.NewStore(rdb, store.Options{FlushInterval: 100 * time.Millisecond})
	defer ps.Close(ctx)

	const playerID = "30001"
	if err := ps.LoadPlayer(ctx, playerID); err != nil {
		panic(err)
	}

	mail := &pb.MailData{
		Mails: []*pb.MailItem{
			{Id: 1, Title: "新手礼包", Claimed: true},
			{Id: 2, Title: "登录奖励", Claimed: false},
		},
		LastReadTs: 1750000000,
	}

	// 业务代码和 msgpack 版完全一样:SaveMailData 写缓存,后台刷盘
	if err := pb.SaveMailData(ps, playerID, mail); err != nil {
		panic(err)
	}
	time.Sleep(200 * time.Millisecond) // 等一个刷盘周期

	// 打印 redis 里的原始字节,证明是 protobuf 二进制而非 msgpack
	raw, err := rdb.HGet(ctx, "player:"+playerID, pb.FieldMailData).Bytes()
	if err != nil {
		panic(err)
	}
	fmt.Printf("redis 里 field=%q 存的是 protobuf 二进制 (%d 字节): %x\n", pb.FieldMailData, len(raw), raw)

	// 体积对比:protobuf vs msgpack
	pbBytes, _ := proto.Marshal(mail)
	mpBytes, _ := msgpack.Marshal(mail)
	fmt.Printf("同一份数据体积对比: msgpack=%d 字节, protobuf=%d 字节\n", len(mpBytes), len(pbBytes))

	// 重新加载并读回,证明 round-trip 正确(走 protoCodec 反序列化)
	ps.UnloadPlayer(ctx, playerID)
	if err := ps.LoadPlayer(ctx, playerID); err != nil {
		panic(err)
	}
	got, err := pb.GetMailData(ps, playerID)
	if err != nil {
		panic(err)
	}
	fmt.Printf("重新 Load 后读回: 邮件数=%d, 第一封='%s'(已领=%v)\n",
		len(got.Mails), got.Mails[0].Title, got.Mails[0].Claimed)
	fmt.Println("== demo 结束: 切 protobuf 只改了 Install 这一行 ==")
}
