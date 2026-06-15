#!/bin/bash
# 查看所有节点状态

PID_DIR="./run"

echo "=== 节点状态 ==="

shopt -s nullglob
pidfiles=("$PID_DIR"/*.pid)
shopt -u nullglob

if [ ${#pidfiles[@]} -eq 0 ]; then
    echo "没有运行中的节点"
    exit 0
fi

for pidfile in "${pidfiles[@]}"; do
    PID=$(cat "$pidfile")
    NODE=$(basename "$pidfile" .pid)
    if kill -0 "$PID" 2>/dev/null; then
        echo "  ✅ $NODE (PID: $PID) 运行中"
    else
        echo "  ❌ $NODE (PID: $PID) 已停止"
    fi
done
