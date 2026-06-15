#!/bin/bash
# 停止所有游戏服务器节点

PID_DIR="./run"
WAIT_TIMEOUT=8  # 等待进程退出的秒数

if [ ! -d "$PID_DIR" ]; then
    echo "没有运行中的节点"
    exit 0
fi

shopt -s nullglob
pidfiles=("$PID_DIR"/*.pid)
shopt -u nullglob

if [ ${#pidfiles[@]} -eq 0 ]; then
    echo "没有运行中的节点"
    exit 0
fi

echo "=== 停止所有节点 ==="
pids=""
for pidfile in "${pidfiles[@]}"; do
    PID=$(cat "$pidfile")
    NODE=$(basename "$pidfile" .pid)
    if kill -0 "$PID" 2>/dev/null; then
        echo "  停止 $NODE (PID: $PID)..."
        kill -TERM "$PID"
        pids="$pids $PID"
    else
        echo "  $NODE 已停止"
    fi
    rm -f "$pidfile"
done

# 等待进程退出
if [ -n "$pids" ]; then
    echo "  等待进程退出 (最多 ${WAIT_TIMEOUT}s)..."
    for i in $(seq 1 $WAIT_TIMEOUT); do
        all_dead=true
        for pid in $pids; do
            if kill -0 "$pid" 2>/dev/null; then
                all_dead=false
                break
            fi
        done
        if $all_dead; then
            break
        fi
        sleep 1
    done

    # 超时强杀
    for pid in $pids; do
        if kill -0 "$pid" 2>/dev/null; then
            echo "  强制杀死 PID $pid"
            kill -9 "$pid" 2>/dev/null
        fi
    done
fi

echo "全部已停止"
