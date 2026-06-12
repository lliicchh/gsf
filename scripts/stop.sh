#!/bin/bash
# 停止所有游戏服务器节点

PID_DIR="./run"

if [ ! -d "$PID_DIR" ]; then
    echo "没有运行中的节点"
    exit 0
fi

echo "=== 停止所有节点 ==="
for pidfile in "$PID_DIR"/*.pid; do
    [ -f "$pidfile" ] || continue
    PID=$(cat "$pidfile")
    NODE=$(basename "$pidfile" .pid)
    if kill -0 "$PID" 2>/dev/null; then
        echo "停止 $NODE (PID: $PID)..."
        kill -TERM "$PID"
    else
        echo "$NODE 已停止"
    fi
    rm -f "$pidfile"
done

echo "全部已停止"
