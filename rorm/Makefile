.PHONY: all gen build test run clean help

MODEL_DIR := ./example/model

# --- 默认 ---
all: gen build

# --- 代码生成 ---
gen: ## 根据 model 生成 Redis 存取代码
	go run ./cmd/datagen $(MODEL_DIR)

# --- 编译 ---
build: ## 编译所有包
	go build ./...

# --- 测试 ---
test: ## 运行全部测试
	go test ./... -count=1

test-v: ## 运行全部测试 (verbose)
	go test ./... -v -count=1

# --- 运行示例 ---
run: ## 运行完整示例 (内嵌 miniredis)
	go run ./example/

# --- 清理 ---
clean: ## 清理生成文件
	rm -f $(MODEL_DIR)/*_gen.go $(MODEL_DIR)/pdata_gen.go

# --- 帮助 ---
help: ## 显示帮助
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'
