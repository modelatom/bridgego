#!/usr/bin/env bash
# run_workbuddy.sh — 启动 macOS WorkBuddy Bridge
# 用法：./run_workbuddy.sh [config.json]
# 默认读取同目录 config.workbuddy.json；启动前建议先跑 ./probe_workbuddy.sh

set -euo pipefail
cd "$(dirname "$0")"

case "$(uname -m)" in
  arm64) BIN="./BridgeGo-arm64" ;;
  x86_64) BIN="./BridgeGo-amd64" ;;
  *) echo "不支持的架构: $(uname -m)" >&2; exit 2 ;;
esac
[[ -x "$BIN" ]] || { echo "缺少可执行文件或未 chmod +x: $BIN" >&2; exit 2; }

CONFIG="${1:-config.workbuddy.json}"
[[ -f "$CONFIG" ]] || {
  echo "缺少配置: $CONFIG" >&2
  echo "请复制 config.workbuddy.example.json，并填入 probe_workbuddy.sh 输出的网关值、MQTT/MIO 凭证" >&2
  exit 2
}

echo "== doctor =="
"$BIN" --config "$CONFIG" --adapter workbuddy --doctor || {
  echo "doctor 失败，先按输出修网关/配置，不要直接启动 MQTT" >&2
  exit 1
}

echo "== bridge 启动（Ctrl-C 停止） =="
exec "$BIN" --config "$CONFIG" --adapter workbuddy
