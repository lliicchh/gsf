package gsf

import (
	"encoding/json"
	"fmt"
)

// ============================================================
// 统一错误响应
// 当 handler 返回 error 时，框架自动发送错误响应给客户端
//
// 保留消息类型: MsgTypeError = 4
// 格式: {"code": 1001, "msg": "room not found"}
// ============================================================

const (
	MsgTypeError uint16 = 4 // 框架保留：统一错误响应
)

// 预定义错误码
const (
	ErrCodeInternal     = 1000 // 服务器内部错误
	ErrCodeInvalidMsg   = 1001 // 消息格式错误
	ErrCodeUnauthorized = 1002 // 未授权
	ErrCodeRateLimit    = 1003 // 速率超限
	ErrCodeNotFound     = 1004 // 资源不存在
	ErrCodeBadRequest   = 1005 // 参数错误
)

// ErrorResp 错误响应结构
type ErrorResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

// SendError 向客户端发送错误响应
func SendError(s *Session, code int, msg string) {
	data, _ := json.Marshal(&ErrorResp{Code: code, Msg: msg})
	s.Send(&Msg{Type: MsgTypeError, Data: data})
}

// SendErrorf 格式化发送错误
func SendErrorf(s *Session, code int, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	SendError(s, code, msg)
}
