package main

import (
	"context"
	"fmt"

	"server-base/examples/gameserver/model"
	"server-base/examples/gen"
	"server-base/gsf"
)

// ============================================================
// PlayerData 服务 — 基于 rorm 的玩家数据存取
//
// 协议定义: proto/svc_playerdata.proto
// 消息类型: gen.MsgTypeGetWalletReq (50) ~ gen.MsgTypeUpdateActivityResp (59)
// ============================================================

// playerDataHandler 实现 gen.SvcPlayerdataHandler 接口
type playerDataHandler struct{}

func (h *playerDataHandler) HandleGetWallet(s *gsf.Session, _ *gen.GetWalletReq) (*gen.GetWalletResp, error) {
	uid := gsf.GetUID(s)
	coins, _ := model.GetWalletCoins(SharedPData, uid)
	diamonds, _ := model.GetWalletDiamonds(SharedPData, uid)
	return &gen.GetWalletResp{Coins: coins, Diamonds: diamonds}, nil
}

func (h *playerDataHandler) HandleAddCoins(s *gsf.Session, req *gen.AddCoinsReq) (*gen.AddCoinsResp, error) {
	uid := gsf.GetUID(s)
	ctx := context.Background()
	newCoins, err := model.IncrWalletCoins(ctx, SharedPData, uid, req.Delta)
	if err != nil {
		return &gen.AddCoinsResp{Ok: false, Reason: err.Error()}, nil
	}
	gsf.Logger.Info("wallet: coins changed", "uid", uid, "delta", req.Delta, "new_balance", newCoins)
	return &gen.AddCoinsResp{Ok: true, NewCoins: newCoins}, nil
}

func (h *playerDataHandler) HandleAddDiamonds(s *gsf.Session, req *gen.AddDiamondsReq) (*gen.AddDiamondsResp, error) {
	uid := gsf.GetUID(s)
	ctx := context.Background()
	newDiamonds, err := model.IncrWalletDiamonds(ctx, SharedPData, uid, req.Delta)
	if err != nil {
		return &gen.AddDiamondsResp{Ok: false, Reason: err.Error()}, nil
	}
	gsf.Logger.Info("wallet: diamonds changed", "uid", uid, "delta", req.Delta, "new_balance", newDiamonds)
	return &gen.AddDiamondsResp{Ok: true, NewDiamonds: newDiamonds}, nil
}

func (h *playerDataHandler) HandleGetActivity(s *gsf.Session, _ *gen.GetActivityReq) (*gen.GetActivityResp, error) {
	uid := gsf.GetUID(s)
	activity, err := model.GetActivityData(SharedPData, uid)
	if err != nil {
		return &gen.GetActivityResp{}, nil
	}
	return &gen.GetActivityResp{
		Progress:     int32(activity.Progress),
		ClaimedCount: int32(len(activity.ClaimedIDs)),
	}, nil
}

func (h *playerDataHandler) HandleUpdateActivity(s *gsf.Session, req *gen.UpdateActivityReq) (*gen.UpdateActivityResp, error) {
	uid := gsf.GetUID(s)

	activity, _ := model.GetActivityData(SharedPData, uid)
	if activity == nil {
		activity = &model.ActivityData{}
	}

	if req.Progress > 0 {
		activity.Progress = int(req.Progress)
	}
	if req.ClaimId != "" {
		activity.ClaimedIDs = append(activity.ClaimedIDs, req.ClaimId)
	}
	if req.ExtraKey != "" {
		if activity.Extra == nil {
			activity.Extra = make(map[string]int)
		}
		activity.Extra[req.ExtraKey] = int(req.ExtraValue)
	}

	if err := model.SaveActivityData(SharedPData, uid, activity); err != nil {
		return &gen.UpdateActivityResp{Ok: false, Reason: err.Error()}, nil
	}

	gsf.Logger.Info("activity: updated", "uid", uid, "progress", activity.Progress, "claimed", len(activity.ClaimedIDs))
	return &gen.UpdateActivityResp{Ok: true}, nil
}

// registerPlayerData 注册 PlayerData 服务
func registerPlayerData(router *gsf.Router) {
	fmt.Println("  注册: PlayerData（钱包/活动数据）")
	if SharedPData == nil {
		fmt.Println("  ⚠️  rorm Store 未初始化，PlayerData 功能不可用")
		return
	}
	gen.RegisterSvcPlayerdataHandlers(router, &playerDataHandler{})
}
