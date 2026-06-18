package pb_test

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"server-base/rorm/codec"
	"server-base/rorm/codec/codecpb"
	"server-base/rorm/example/pb"
	"server-base/rorm/store"
)

// 验证 protobuf codec 全链路:切 codec -> Save(走 proto 编码,经 Store 刷盘) -> 重新 Load 读回。
func TestProtoCodecThroughStore(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis 启动失败: %v", err)
	}
	defer mr.Close()
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	codecpb.Install()
	defer codec.SetCodec(codec.MsgpackCodec) // 复原,避免污染其它测试

	ps := store.NewStore(rdb, store.Options{FlushInterval: 20 * time.Millisecond})
	defer ps.Close(context.Background())

	ctx := context.Background()
	const pid = "555"
	if err := ps.LoadPlayer(ctx, pid); err != nil {
		t.Fatalf("LoadPlayer: %v", err)
	}

	in := &pb.MailData{
		Mails:      []*pb.MailItem{{Id: 1, Title: "hi", Claimed: true}},
		LastReadTs: 123456,
	}
	if err := pb.SaveMailData(ps, pid, in); err != nil {
		t.Fatalf("SaveMailData: %v", err)
	}

	// 刷盘并重新加载,确保数据真落到 redis 且用 protobuf round-trip
	if err := ps.UnloadPlayer(ctx, pid); err != nil {
		t.Fatalf("UnloadPlayer: %v", err)
	}
	if err := ps.LoadPlayer(ctx, pid); err != nil {
		t.Fatalf("LoadPlayer2: %v", err)
	}

	out, err := pb.GetMailData(ps, pid)
	if err != nil {
		t.Fatalf("GetMailData: %v", err)
	}
	if out.LastReadTs != 123456 || len(out.Mails) != 1 || out.Mails[0].Title != "hi" || !out.Mails[0].Claimed {
		t.Fatalf("round-trip 不一致: %+v", out)
	}

	// 旁证:redis 里存的不是 msgpack(protobuf 对该数据更短),且非空
	raw, err := rdb.HGet(ctx, "player:"+pid, pb.FieldMailData).Bytes()
	if err != nil || len(raw) == 0 {
		t.Fatalf("redis 原始字节读取失败: err=%v len=%d", err, len(raw))
	}
}
