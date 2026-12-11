#!/usr/bin/env python3
"""Local CPU YOLO inference node for the FarmHome web console."""

import os
import platform
import threading
import time

# Ultralytics rejects Termux because Android is not one of its desktop targets.
# PyTorch itself works here, so expose the Linux-compatible code path.
platform.system = lambda: "Linux"

import cv2
import numpy as np
from flask import Flask, jsonify, request
from ultralytics import YOLO

app = Flask(__name__)
engine = "cpu"
backend = os.getenv("CPU_INFERENCE_BACKEND", "PyTorch CPU · Ultralytics YOLO")
model_path = os.getenv("YOLO_MODEL_PATH", "yolov8n.pt")
input_size = int(os.getenv("YOLO_INPUT_SIZE", "320"))
model = YOLO(model_path)
model_lock = threading.Lock()


def status_payload():
    return {
        "engine": engine,
        "backend": backend,
        "available": True,
        "video_source": "client-uploaded-jpeg",
        "model": os.path.basename(model_path),
    }


@app.get("/api/inference")
def api_inference():
    return jsonify(status_payload())


@app.get("/api/status")
def api_status():
    return jsonify(status_payload())


@app.post("/api/detect")
def api_detect():
    payload = request.get_data(cache=False)
    if not payload:
        return jsonify({"error": "推理帧为空"}), 400
    if len(payload) > 16 * 1024 * 1024:
        return jsonify({"error": "推理帧过大"}), 413
    image = cv2.imdecode(np.frombuffer(payload, np.uint8), cv2.IMREAD_COLOR)
    if image is None:
        return jsonify({"error": "无法解码 JPEG 推理帧"}), 400
    try:
        confidence = float(request.args.get("confidence", "0.4"))
    except (TypeError, ValueError):
        return jsonify({"error": "置信度格式不正确"}), 400
    confidence = max(0.1, min(0.95, confidence))
    started = time.perf_counter()
    try:
        with model_lock:
            result = model.predict(
                source=image,
                imgsz=input_size,
                conf=confidence,
                device="cpu",
                verbose=False,
            )[0]
    except Exception as error:
        return jsonify({"error": f"CPU 推理失败: {type(error).__name__}: {error}"}), 500
    elapsed_ms = (time.perf_counter() - started) * 1000.0
    height, width = image.shape[:2]
    detections = []
    if result.boxes is not None:
        names = result.names or {}
        xyxy = result.boxes.xyxy.cpu().tolist()
        confidences = result.boxes.conf.cpu().tolist()
        classes = result.boxes.cls.cpu().tolist()
        for box, score, class_id in zip(xyxy, confidences, classes):
            class_id = int(class_id)
            left, top, right, bottom = [float(value) for value in box]
            detections.append({
                "class_id": class_id,
                "label": str(names.get(class_id, class_id)),
                "confidence": max(0.0, min(1.0, float(score))),
                "left": max(0.0, min(1.0, left / width)),
                "top": max(0.0, min(1.0, top / height)),
                "right": max(0.0, min(1.0, right / width)),
                "bottom": max(0.0, min(1.0, bottom / height)),
            })
    return jsonify({
        "engine": engine,
        "backend": backend,
        "inference_ms": round(elapsed_ms, 1),
        "detections": detections,
    })


if __name__ == "__main__":
    host = os.getenv("CPU_INFERENCE_HOST", "127.0.0.1")
    port = int(os.getenv("CPU_INFERENCE_PORT", "8090"))
    print(f"[INFO] CPU YOLO node listening on http://{host}:{port}", flush=True)
    print(f"[INFO] model={model_path} input={input_size}", flush=True)
    app.run(host=host, port=port, debug=False, threaded=True)
