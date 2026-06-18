.PHONY: all build build-bench build-client test test-v lint clean proto pdata gen run start stop status bench smoke docker up down help

# 从 examples/ 目录运行(或 `make -C examples <target>`)。
# 框架(gsf、rorm)在上一级,通过模块 replace 解析,无需在此引用。

# --- 变量(均相对 examples/)---
BINARY       := ./bin/server
BENCH_BIN    := ./bin/bench
CONFIG       := ./config/config.yaml
PROTO_DIR    := ./proto
GEN_DIR      := ./gen
TS_DIR       := ./ts
GSF_DIR      := ../gsf
GSF_IMPORT   := server-base/gsf
RORM_DIR     := ../rorm
MODEL_DIR    := $(RORM_DIR)/model

# --- 默认目标 ---
all: gen build

# --- 编译 ---
build: ## 编译游戏服务器
	go build -o $(BINARY) ./gameserver/

build-client: ## 编译客户端
	go build -o ./bin/client ./client/

build-bench: ## 编译压测工具
	go build -o $(BENCH_BIN) ./bench/

# --- 代码生成 ---
gen: proto pdata ## 执行所有代码生成

proto: ## proto → Go 消息/Handler/注册 + 前端 TS 接口（protogen 现属 gsf 框架）
	cd $(GSF_DIR) && go build -o $(CURDIR)/bin/protogen ./cmd/protogen
	./bin/protogen -input=$(CURDIR)/proto/ -outdir=$(CURDIR)/gen -package=gen -ts-out=$(CURDIR)/ts -gsf-import=$(GSF_IMPORT)
	gofmt -w $(GEN_DIR)

pdata: ## model → Redis 存取代码
	cd $(RORM_DIR) && go build -o $(CURDIR)/bin/datagen ./cmd/datagen
	./bin/datagen $(CURDIR)/gameserver/model

# --- 测试 ---
test: ## 运行全部测试(examples + rorm)
	go test ./... -count=1
	cd $(RORM_DIR) && go test ./... -count=1

test-v: ## 运行全部测试 (verbose)
	go test ./... -v -count=1
	cd $(RORM_DIR) && go test ./... -v -count=1

bench: build-bench ## 运行压测
	$(BENCH_BIN)

# --- 冒烟测试 ---
smoke: build build-client ## 启动 dev 服务 → 跑客户端连接测试 → 停止服务
	@echo "=== 冒烟测试: 启动 server (dev 模式) ==="
	@$(BINARY) -service=dev -config=$(CONFIG) & SERVER_PID=$$!; \
	sleep 1; \
	echo "=== 冒烟测试: 运行 client ===" ; \
	./bin/client :9000 ; \
	CLIENT_EXIT=$$? ; \
	echo "=== 冒烟测试: 停止 server (pid=$$SERVER_PID) ===" ; \
	kill $$SERVER_PID 2>/dev/null; \
	wait $$SERVER_PID 2>/dev/null; \
	if [ $$CLIENT_EXIT -eq 0 ]; then \
		echo "✅ 冒烟测试通过"; \
	else \
		echo "❌ 冒烟测试失败 (exit=$$CLIENT_EXIT)"; \
		exit 1; \
	fi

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
docker: ## 构建 Docker 镜像(构建上下文 = 仓库根)
	docker build -t server-base -f Dockerfile ..

up: ## docker compose 启动全集群
	docker compose up -d

down: ## docker compose 停止
	docker compose down

# --- 清理 ---
clean: ## 清理编译产物和日志
	rm -rf ./bin
	rm -f $(GEN_DIR)/*_gen.go $(GEN_DIR)/register.go $(GEN_DIR)/validation.go
	rm -f $(MODEL_DIR)/*_gen.go $(MODEL_DIR)/rorm_gen.go
	rm -rf ./run/*.pid
	rm -rf ./logs/*.log

# --- 帮助 ---
help: ## 显示帮助
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'
