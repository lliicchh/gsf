package network

import (
	"log/slog"
	"os"
)

// Logger 框架全局 logger，可被业务层替换
var Logger *slog.Logger = slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
	Level: slog.LevelInfo,
}))

// SetLogger 替换框架 logger
func SetLogger(l *slog.Logger) {
	Logger = l
}
