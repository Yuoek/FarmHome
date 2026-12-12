#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MODEL_DIR="${YOLO_MODEL_DIR:-$HOME/.local/share/farmhome/models}"
PERSON_MODEL="${PERSON_MODEL_PATH:-$MODEL_DIR/person_yolov8n.pt}"

missing=()
for name in yolo26Exp.pt yolo8Exp.pt yolo5Exp.pt; do
  [[ -f "$MODEL_DIR/$name" ]] || missing+=("$MODEL_DIR/$name")
done
[[ -f "$PERSON_MODEL" ]] || missing+=("$PERSON_MODEL")
if ((${#missing[@]})); then
  printf 'Missing model files:\n' >&2
  printf '  %s\n' "${missing[@]}" >&2
  echo "Set YOLO_MODEL_DIR and PERSON_MODEL_PATH before starting the node." >&2
  exit 1
fi

export YOLO_MODEL_DIR="$MODEL_DIR"
export PERSON_MODEL_PATH="$PERSON_MODEL"
export YOLO_MODEL_ID="${YOLO_MODEL_ID:-yolo8}"
export YOLO_INPUT_SIZE="${YOLO_INPUT_SIZE:-640}"
export OWNER_STATE_DIR="${OWNER_STATE_DIR:-$HOME/.local/share/farmhome/owners}"
export OWNER_BACKEND="${OWNER_BACKEND:-auto}"
export CPU_INFERENCE_HOST="${CPU_INFERENCE_HOST:-127.0.0.1}"
export CPU_INFERENCE_PORT="${CPU_INFERENCE_PORT:-8090}"

exec python3 "$ROOT_DIR/pc/cpu_inference_server.py"
