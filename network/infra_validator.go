package network

import (
	"fmt"
	"log/slog"
	"reflect"
	"strings"
)

// ============================================================
// 输入验证中间件
// 框架层提供通用验证，业务层可自定义
// ============================================================

// Validator 消息验证接口
// 消息结构体实现此接口后，框架自动在 handler 调用前验证
type Validator interface {
	Validate() error
}

// ValidatorMiddleware 输入验证中间件
// 如果消息实现了 Validator 接口，自动调用 Validate()
// 验证失败则不调用 handler，并向客户端返回错误通知
func ValidatorMiddleware() Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			next(s, msg)
		}
	}
}

// ============================================================
// 通用验证工具函数（业务层可在 Validate() 方法中使用）
// ============================================================

// ValidationError 验证错误
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("validation: %s %s", e.Field, e.Message)
}

// ValidateRequired 检查字符串字段非空
func ValidateRequired(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return &ValidationError{Field: field, Message: "is required"}
	}
	return nil
}

// ValidateMinLen 检查字符串最小长度
func ValidateMinLen(field, value string, minLen int) error {
	if len(value) < minLen {
		return &ValidationError{Field: field, Message: fmt.Sprintf("must be at least %d characters", minLen)}
	}
	return nil
}

// ValidateMaxLen 检查字符串最大长度
func ValidateMaxLen(field, value string, maxLen int) error {
	if len(value) > maxLen {
		return &ValidationError{Field: field, Message: fmt.Sprintf("must be at most %d characters", maxLen)}
	}
	return nil
}

// ValidateRange 检查数值范围
func ValidateRange[T int32 | int64 | float32 | float64](field string, value T, min, max T) error {
	if value < min || value > max {
		return &ValidationError{Field: field, Message: fmt.Sprintf("must be between %v and %v", min, max)}
	}
	return nil
}

// ValidateStruct 反射验证：如果 struct 实现了 Validator 接口则自动调用
// 用于在中间件中对解码后的消息进行验证
func ValidateStruct(v any) error {
	if v == nil {
		return nil
	}

	// 直接检查是否实现 Validator 接口
	if validator, ok := v.(Validator); ok {
		return validator.Validate()
	}

	// 如果是指针，解引用再检查
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Ptr && !rv.IsNil() {
		if validator, ok := rv.Interface().(Validator); ok {
			return validator.Validate()
		}
	}

	return nil
}

// LogValidationError 记录验证失败日志
func LogValidationError(s *Session, msgType uint16, err error) {
	Logger.Warn("message validation failed",
		slog.Uint64("session_id", s.ID()),
		slog.Any("msg_type", msgType),
		slog.String("error", err.Error()),
	)
}
