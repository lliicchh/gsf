package pb

import (
	"server-base/rorm/codec"
	"server-base/rorm/store"
)

// FieldMailData 是邮件 module 在玩家 hash 中的 field 名。
const FieldMailData = "maildata"

// GetMailData / SaveMailData 是邮件 module 的 blob 存取,等价于 datagen 为
// 普通 struct 生成的 Get/Save —— 这里手写,是因为 datagen 识别的是 `orm` tag,
// 而 protoc 生成的结构体带的是 protobuf tag,不会被 datagen 当成 model。
// 逻辑完全一致:都走 codec.Marshal/Unmarshal(由全局 Codec 决定编码)+ Store 缓存。

// GetMailData 从玩家缓存读出邮件 module 并按当前 Codec 反序列化。
func GetMailData(s *store.Store, playerID string) (*MailData, error) {
	raw, ok := s.GetField(playerID, FieldMailData)
	if !ok {
		return nil, store.ErrNotFound
	}
	var obj MailData
	if err := codec.Unmarshal([]byte(raw), &obj); err != nil {
		return nil, err
	}
	return &obj, nil
}

// SaveMailData 按当前 Codec 序列化邮件 module,写入玩家缓存(脏标记,稍后刷盘)。
func SaveMailData(s *store.Store, playerID string, obj *MailData) error {
	data, err := codec.Marshal(obj)
	if err != nil {
		return err
	}
	s.SetField(playerID, FieldMailData, string(data))
	return nil
}
