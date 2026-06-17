#!/bin/bash
# 启动游戏服务集群
#
# 用法:
#   ./scripts/start.sh                  # 按配置文件 instances 数量启动
#   ./scripts/start.sh -n 2             # 所有服务统一启动 2 个实例
#   ./scripts/start.sh lobby            # 只启动 lobby（按配置数量）
#   ./scripts/start.sh lobby -n 3       # 只启动 lobby，3 个实例
#   ./scripts/start.sh dev              # 开发模式

set -e

BINARY="./bin/server"
CONFIG="./examples/config/config.yaml"
PID_DIR="./run"
SERVICES="gateway lobby social match battle"

# 解析参数
TARGET="all"
OVERRIDE_N=""

while [[ $# -gt 0 ]]; do
    case $1 in
        -n) OVERRIDE_N="$2"; shift 2 ;;
        *)  TARGET="$1"; shift ;;
    esac
done

mkdir -p "$PID_DIR" "logs"

echo "=== 编译 ==="
go build -o "$BINARY" ./examples/gameserver/
echo ""

start_service() {
    local svc=$1
    local count=$2

    echo "  [$svc] × $count"
    for i in $(seq 1 $count); do
        local id="${svc}-${i}"
        local pidfile="$PID_DIR/${id}.pid"
        local logfile="logs/${id}.log"
        $BINARY -config="$CONFIG" -service="$svc" -instance="$i" >> "$logfile" 2>&1 &
        echo $! > "$pidfile"
    done
}

get_instances() {
    local svc=$1
    if [ -n "$OVERRIDE_N" ]; then
        echo "$OVERRIDE_N"
    else
        local n=$(grep -A5 "^  ${svc}:" "$CONFIG" | grep "instances:" | awk '{print $2}' | head -1)
        echo "${n:-1}"
    fi
}

if [ "$TARGET" = "dev" ]; then
    echo "=== 开发模式 ==="
    start_service "dev" 1
elif [ "$TARGET" = "all" ]; then
    echo "=== 启动全部服务 ==="
    for svc in $SERVICES; do
        count=$(get_instances "$svc")
        start_service "$svc" "$count"
    done
else
    count=$(get_instances "$TARGET")
    echo "=== 启动 $TARGET × $count ==="
    start_service "$TARGET" "$count"
fi

echo ""
echo "=== 完成 ==="
echo "  状态: ./scripts/status.sh"
echo "  停止: ./scripts/stop.sh"
