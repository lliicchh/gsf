.PHONY: all build test lint clean proto pdata gen run stop status bench docker up down help

# --- 变量 ---
BINARY       := ./bin/server
BENCH_BIN    := ./bin/bench
CONFIG       := ./examples/config/config.yaml
PROTO_DIR    := ./examples/proto
GEN_DIR      := ./examples/gen
RORM_DIR     := ./rorm
MODEL_DIR    := $(RORM_DIR)/model

# --- 默认目标 ---
all: gen build

# --- 编译 ---
build: ## 编译游戏服务器
	go build -o $(BINARY) ./examples/gameserver/

build-bench: ## 编译压测工具
	go build -o $(BENCH_BIN) ./examples/bench/

# --- 代码生成 ---
gen: proto pdata ## 执行所有代码生成

proto: ## proto → Go 消息/Handler/注册
	go run ./examples/protogen -input=$(PROTO_DIR)/ -outdir=$(GEN_DIR) -package=gen

pdata: ## model → Redis 存取代码
	cd $(RORM_DIR) && go run ./cmd/datagen $(CURDIR)/examples/gameserver/model

# --- 测试 ---
test: ## 运行全部测试
	go test ./... -count=1
	cd $(RORM_DIR) && go test ./... -count=1

test-v: ## 运行全部测试 (verbose)
	go test ./... -v -count=1
	cd $(RORM_DIR) && go test ./... -v -count=1

bench: build-bench ## 运行压测
	$(BENCH_BIN)

# --- Lint ---
lint: ## 静态检查 (需要 golangci-lint)
	golangci-lint run ./...
	cd $(RORM_DIR) && golangci-lint run ./...

# --- 运行 ---
run: build ## 开发模式启动
	./scripts/start.sh dev

start: build ## 按配置启动全部服务
	./scripts/start.sh

stop: ## 停止全部节点
	./scripts/stop.sh

status: ## 查看节点状态
	./scripts/status.sh

# --- Docker ---
docker: ## 构建 Docker 镜像
	docker build -t server-base .

up: ## docker compose 启动全集群
	docker compose up -d

down: ## docker compose 停止
	docker compose down

# --- 清理 ---
clean: ## 清理编译产物和日志
	rm -rf ./bin
	rm -f $(GEN_DIR)/*_gen.go $(GEN_DIR)/register.go $(GEN_DIR)/validation.go
	rm -f $(MODEL_DIR)/*_gen.go $(MODEL_DIR)/pdata_gen.go
	rm -rf ./run/*.pid
	rm -rf ./logs/*.log

# --- 帮助 ---
help: ## 显示帮助
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'
