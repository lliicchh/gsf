package gsf

import (
	"log/slog"
	"runtime/debug"
)

// safeGo 安全执行 goroutine，panic 时 recover 并记录日志
// 防止框架内部 goroutine panic 导致整个进程崩溃
func safeGo(name string, fn func()) {
	defer func() {
		if err := recover(); err != nil {
			Logger.Error("goroutine panic recovered",
				slog.String("goroutine", name),
				slog.Any("error", err),
				slog.String("stack", string(debug.Stack())),
			)
		}
	}()
	fn()
}
