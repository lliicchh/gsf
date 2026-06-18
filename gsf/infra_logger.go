package gsf

import (
	"io"
	"log/slog"
	"os"

	"gopkg.in/natefinch/lumberjack.v2"
)

// Logger 框架全局 logger
var Logger *slog.Logger = slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
	Level: &logLevel,
}))

// logLevel 全局日志级别（支持运行时动态调整）
var logLevel slog.LevelVar

// SetLogger 替换框架 logger
func SetLogger(l *slog.Logger) {
	Logger = l
}

// SetLogLevel 运行时动态修改日志级别（热更新）
func SetLogLevel(level string) {
	switch level {
	case "debug":
		logLevel.Set(slog.LevelDebug)
	case "warn":
		logLevel.Set(slog.LevelWarn)
	case "error":
		logLevel.Set(slog.LevelError)
	default:
		logLevel.Set(slog.LevelInfo)
	}
}

// ============================================================
// 日志配置
// ============================================================

// LogConfig 日志配置
type LogConfig struct {
	// 日志级别: debug / info / warn / error
	Level string `yaml:"level"`

	// 输出格式: json / text
	Format string `yaml:"format"`

	// 输出目标: stdout / stderr / 文件路径
	Output string `yaml:"output"`

	// 日志切割（仅文件模式生效）
	MaxSize    int  `yaml:"max_size"`    // 单文件最大 MB，默认 100
	MaxBackups int  `yaml:"max_backups"` // 保留旧文件数量，默认 10
	MaxAge     int  `yaml:"max_age"`     // 保留天数，默认 30
	Compress   bool `yaml:"compress"`    // 是否压缩旧文件，默认 true
}

// DefaultLogConfig 默认配置
func DefaultLogConfig() LogConfig {
	return LogConfig{
		Level:      "info",
		Format:     "json",
		Output:     "stdout",
		MaxSize:    100,
		MaxBackups: 10,
		MaxAge:     30,
		Compress:   true,
	}
}

// InitLogger 根据配置初始化全局 Logger
// 返回的 closer 用于优雅关闭文件句柄（如果输出到文件）
func InitLogger(cfg LogConfig) io.Closer {
	// 设置全局日志级别（通过 LevelVar 支持运行时调整）
	SetLogLevel(cfg.Level)

	// 确定输出目标
	var writer io.Writer
	var closer io.Closer

	switch cfg.Output {
	case "", "stdout":
		writer = os.Stdout
	case "stderr":
		writer = os.Stderr
	default:
		// 文件输出 + 自动切割
		lj := &lumberjack.Logger{
			Filename:   cfg.Output,
			MaxSize:    cfg.MaxSize,
			MaxBackups: cfg.MaxBackups,
			MaxAge:     cfg.MaxAge,
			Compress:   cfg.Compress,
			LocalTime:  true,
		}
		writer = lj
		closer = lj
	}

	// 创建 handler（使用全局 logLevel 指针，运行时可调）
	opts := &slog.HandlerOptions{Level: &logLevel}
	var handler slog.Handler
	switch cfg.Format {
	case "text":
		handler = slog.NewTextHandler(writer, opts)
	default:
		handler = slog.NewJSONHandler(writer, opts)
	}

	Logger = slog.New(handler)
	return closer
}

// MultiWriter 同时输出到多个 writer（stdout + 文件）
func InitLoggerMultiOutput(cfg LogConfig) io.Closer {
	SetLogLevel(cfg.Level)

	// 文件 writer（带切割）
	lj := &lumberjack.Logger{
		Filename:   cfg.Output,
		MaxSize:    cfg.MaxSize,
		MaxBackups: cfg.MaxBackups,
		MaxAge:     cfg.MaxAge,
		Compress:   cfg.Compress,
		LocalTime:  true,
	}

	// stdout + 文件同时写
	writer := io.MultiWriter(os.Stdout, lj)

	opts := &slog.HandlerOptions{Level: &logLevel}
	var handler slog.Handler
	switch cfg.Format {
	case "text":
		handler = slog.NewTextHandler(writer, opts)
	default:
		handler = slog.NewJSONHandler(writer, opts)
	}

	Logger = slog.New(handler)
	return lj
}
