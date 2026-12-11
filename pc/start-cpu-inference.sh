#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEFAULT_MODEL="$HOME/project/test/camAndroid/yolov8n.pt"
MODEL_PATH="${YOLO_MODEL_PATH:-}"
if [[ -z "$MODEL_PATH" ]]; then
  if [[ -f "$DEFAULT_MODEL" ]]; then
    MODEL_PATH="$DEFAULT_MODEL"
  elif [[ -f "$ROOT_DIR/pc/yolov8n.pt" ]]; then
    MODEL_PATH="$ROOT_DIR/pc/yolov8n.pt"
  else
    echo "YOLO model not found. Set YOLO_MODEL_PATH=/path/to/yolov8n.pt" >&2
    exit 1
  fi
fi

export YOLO_MODEL_PATH="$MODEL_PATH"
export YOLO_INPUT_SIZE="${YOLO_INPUT_SIZE:-320}"
export CPU_INFERENCE_HOST="${CPU_INFERENCE_HOST:-127.0.0.1}"
export CPU_INFERENCE_PORT="${CPU_INFERENCE_PORT:-8090}"
exec python3 "$ROOT_DIR/pc/cpu_inference_server.py"
