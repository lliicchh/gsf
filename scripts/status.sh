#!/bin/bash
# 查看所有节点状态

PID_DIR="./run"

echo "=== 节点状态 ==="
for pidfile in "$PID_DIR"/*.pid 2>/dev/null; do
    [ -f "$pidfile" ] || { echo "没有运行中的节点"; exit 0; }
    PID=$(cat "$pidfile")
    NODE=$(basename "$pidfile" .pid)
    if kill -0 "$PID" 2>/dev/null; then
        echo "  ✅ $NODE (PID: $PID) 运行中"
    else
        echo "  ❌ $NODE (PID: $PID) 已停止"
    fi
done
