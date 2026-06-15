package gen

import "server-base/gsf"

// ============================================================
// 输入校验
// 为 generated 的请求结构体实现 gsf.Validator 接口
// 独立文件，不被 protogen 覆盖
// ============================================================

// --- Game Messages ---

func (r *MoveReq) Validate() error {
	// 坐标范围校验（防止客户端发送非法坐标）
	if err := gsf.ValidateRange("x", r.X, -10000, 10000); err != nil {
		return err
	}
	if err := gsf.ValidateRange("y", r.Y, -10000, 10000); err != nil {
		return err
	}
	if err := gsf.ValidateRange("z", r.Z, -10000, 10000); err != nil {
		return err
	}
	return nil
}

func (r *ChatReq) Validate() error {
	if err := gsf.ValidateRequired("content", r.Content); err != nil {
		return err
	}
	if err := gsf.ValidateMaxLen("content", r.Content, 500); err != nil {
		return err
	}
	// channel 校验
	if r.Channel != "" {
		if err := gsf.ValidateMaxLen("channel", r.Channel, 32); err != nil {
			return err
		}
	}
	return nil
}

func (r *JoinRoomReq) Validate() error {
	if err := gsf.ValidateRequired("room_id", r.RoomId); err != nil {
		return err
	}
	if err := gsf.ValidateMaxLen("room_id", r.RoomId, 64); err != nil {
		return err
	}
	return nil
}

// --- Social Messages ---

func (r *AddFriendReq) Validate() error {
	if err := gsf.ValidateRequired("target_id", r.TargetId); err != nil {
		return err
	}
	if err := gsf.ValidateMaxLen("target_id", r.TargetId, 64); err != nil {
		return err
	}
	if r.Message != "" {
		if err := gsf.ValidateMaxLen("message", r.Message, 200); err != nil {
			return err
		}
	}
	return nil
}

func (r *FriendListReq) Validate() error {
	if r.Page < 0 {
		return &gsf.ValidationError{Field: "page", Message: "must be non-negative"}
	}
	if r.Size <= 0 || r.Size > 100 {
		return &gsf.ValidationError{Field: "size", Message: "must be between 1 and 100"}
	}
	return nil
}
