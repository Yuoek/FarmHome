
import os
import threading
import time
import signal
import ssl
import base64
from pathlib import Path
from urllib.parse import urlsplit
from urllib.request import Request, urlopen

import cv2
import numpy as np
import torch
from ais_bench.infer.interface import InferSession
from flask import Flask, Response, abort, jsonify, request, send_from_directory


app = Flask(__name__)

frame_condition = threading.Condition()
latest_frame = None
latest_raw_frame = None
frame_version = 0
raw_frame_version = 0

# 补上缺失的锁
settings_lock = threading.Lock()
log_lock = threading.Lock()
state_lock = threading.Lock()
camera_source_lock = threading.Lock()

# 以脚本文件所在位置为基准，固定路径
BASE_DIR = Path(__file__).resolve().parent
cfg = {
    "conf_thres": float(os.getenv("CONF_THRES", "0.4")),
    "iou_thres": 0.5,
    "input_shape": [640, 640],
    "debounce_frames": int(os.getenv("DEBOUNCE_FRAME_CNT", "3")),
    "alert_cooldown": float(os.getenv("ALERT_COOLDOWN", "8")),
}

inference_engine = os.getenv("INFERENCE_ENGINE", "npu").strip().lower()
if inference_engine not in {"cpu", "npu", "gpu"}:
    inference_engine = "npu"
engine_labels = {
    "cpu": "CPU YOLO",
    "npu": "Huawei Ascend NPU",
    "gpu": "CUDA GPU",
}
inference_backend_label = os.getenv(
    "INFERENCE_BACKEND_LABEL",
    engine_labels[inference_engine],
).strip()

model_path = os.getenv("YOLO_MODEL_PATH", str(BASE_DIR / "yolo.om"))
label_path = os.getenv("YOLO_LABEL_PATH", BASE_DIR / "coco_names.txt")
inference_only = os.getenv("INFERENCE_ONLY", "1").strip().lower() not in {
    "0",
    "false",
    "no",
    "off",
}
camera_stream_url = (
    ""
    if inference_only
    else os.getenv("CAMERA_STREAM_URL", "").strip()
)
camera_insecure_tls = os.getenv("CAMERA_INSECURE_TLS", "0").lower() in {
    "1",
    "true",
    "yes",
    "on",
}
camera_stream_username = os.getenv("CAMERA_USERNAME", "").strip()
camera_stream_password = os.getenv("CAMERA_PASSWORD", "")
camera_stream_generation = 0
camera_stream_response = None
camera_stream_thread_started = False
active_camera_id = ""
active_camera_name = ""
save_dir = BASE_DIR / "snap"
save_dir.mkdir(parents=True, exist_ok=True)
max_logs = max(10, int(os.getenv("MAX_ALERT_LOGS", "100")))

alert_logs = []
last_alert_ts = 0.0
last_alert_date = ""
alerts_today = 0
total_alerts = 0
next_alert_id = 1

consecutive_person = 0
alert_active = False
person_count_now = 0
last_detect_time = ""
last_frame_ts = 0.0
frames_analyzed = 0
inference_ms = 0.0
fps = 0.0
last_processed_mono = 0.0
run_started_mono = time.monotonic()
last_video_error = ""

labels_dict = {}
with open(label_path, "r", encoding="utf-8") as label_file:
    for class_id, line in enumerate(label_file):
        labels_dict[class_id] = line.strip()

model: InferSession | None = None
model_lock = threading.Lock()

def cleanup(signum, frame):
    print("\n[INFO] received exit signal, cleaning up...")
    global model
    if model is not None:
        try:
            model.deinit()
            print("[INFO] model deinit ok")
        except Exception as e:
            print(f"model deinit warn: {e}")
    raise SystemExit(0)

signal.signal(signal.SIGINT, cleanup)
signal.signal(signal.SIGTERM, cleanup)

def current_settings():
    with settings_lock:
        return {
            "debounce_frames": int(cfg["debounce_frames"]),
            "alert_cooldown": float(cfg["alert_cooldown"]),
            "confidence": float(cfg["conf_thres"]),
        }

def preprocess_image(image, run_cfg, bgr2rgb=True):
    img, scale_ratio, pad_size = letterbox(image, new_shape=run_cfg["input_shape"])
    if bgr2rgb:
        img = img[:, :, ::-1]
    img = img.transpose(2, 0, 1)
    img = np.ascontiguousarray(img, dtype=np.float32)
    return img, scale_ratio, pad_size

def letterbox(img, new_shape=(640, 640)):
    shape = img.shape[:2]
    r = min(new_shape[0] / shape[0], new_shape[1] / shape[1])
    new_unpad = int(round(shape[1] * r)), int(round(shape[0] * r))
    dw, dh = new_shape[1] - new_unpad[0], new_shape[0] - new_unpad[1]
    dw /= 2
    dh /= 2
    if (shape[1], shape[0]) != new_unpad:
        img = cv2.resize(img, new_unpad, interpolation=cv2.INTER_LINEAR)
    top, bottom = int(round(dh - 0.1)), int(round(dh + 0.1))
    left, right = int(round(dw - 0.1)), int(round(dw + 0.1))
    img = cv2.copyMakeBorder(img, top, bottom, left, right, cv2.BORDER_CONSTANT, value=(114, 114, 114))
    return img, r, (dw, dh)

def xywh2xyxy(x):
    y = x.clone() if isinstance(x, torch.Tensor) else np.copy(x)
    y[:, 0] = x[:, 0] - x[:, 2] / 2
    y[:, 1] = x[:, 1] - x[:, 3] / 2
    y[:, 2] = x[:, 0] + x[:, 2] / 2
    y[:, 3] = x[:, 1] + x[:, 3] / 2
    return y

def compute_iou(box, boxes):
    x1 = torch.max(box[0], boxes[:, 0])
    y1 = torch.max(box[1], boxes[:, 1])
    x2 = torch.min(box[2], boxes[:, 2])
    y2 = torch.min(box[3], boxes[:, 3])
    inter = torch.clamp(x2 - x1, min=0) * torch.clamp(y2 - y1, min=0)
    area_box = (box[2] - box[0]) * (box[3] - box[1])
    area_b = (boxes[:, 2] - boxes[:, 0]) * (boxes[:, 3] - boxes[:, 1])
    union = area_box + area_b - inter
    return inter / union

def yolo_postprocess(out, conf_thres, iou_thres):
    pred = out[0]
    conf = pred[:, 4]
    mask = conf > conf_thres
    pred = pred[mask]
    if pred.shape[0] == 0:
        return torch.empty((0, 6))
    pred[:, 5:] *= pred[:, 4:5]
    cls_id = torch.argmax(pred[:, 5:], dim=1)
    cls_score = torch.max(pred[:, 5:], dim=1)[0]
    boxes = xywh2xyxy(pred[:, :4])
    det = torch.cat([boxes, cls_score.unsqueeze(1), cls_id.unsqueeze(1)], dim=1)
    keep = []
    for c in det[:, 5].unique():
        dc = det[det[:, 5] == c]
        dc = dc[torch.argsort(dc[:, 4], descending=True)]
        while len(dc):
            keep.append(dc[0:1])
            iou = compute_iou(dc[0, :4], dc[1:, :4])
            dc = dc[1:][iou <= iou_thres]
    if keep:
        return torch.cat(keep, dim=0)
    else:
        return torch.empty((0, 6))

def draw_bbox(bbox, img0, color, wt, names):
    if bbox.shape[0] == 0:
        return img0
    for row in bbox:
        x1, y1, x2, y2, score, cls_id = row
        cls_id = int(cls_id)
        if score < 0.01:
            continue
        x1, y1, x2, y2 = map(int, [x1, y1, x2, y2])
        img0 = cv2.rectangle(img0, (x1, y1), (x2, y2), color, wt)
        label = names.get(cls_id, str(cls_id))
        img0 = cv2.putText(
            img0,
            f"{label} {score:.2f}",
            (x1, max(16, y1 - 7)),
            cv2.FONT_HERSHEY_SIMPLEX,
            0.5,
            (0, 0, 255),
            1,
            cv2.LINE_AA,
        )
    return img0

def scale_coords(boxes, img_shape, orig_shape, pad):
    gain = min(img_shape[0] / orig_shape[0], img_shape[1] / orig_shape[1])
    boxes[:, [0, 2]] -= pad[0]
    boxes[:, [1, 3]] -= pad[1]
    boxes /= gain
    boxes[:, 0].clamp_(0, orig_shape[1])
    boxes[:, 1].clamp_(0, orig_shape[0])
    boxes[:, 2].clamp_(0, orig_shape[1])
    boxes[:, 3].clamp_(0, orig_shape[0])
    return boxes

def infer_frame_with_vis(image, run_cfg):
    det = infer_frame_detections(image, run_cfg)
    img_vis = draw_bbox(det, image, (40, 220, 100), 2, labels_dict)
    return img_vis, det

def infer_frame_detections(image, run_cfg):
    img, scale_ratio, pad_size = preprocess_image(image, run_cfg, bgr2rgb=True)
    input_data = np.expand_dims(img, axis=0)
    with model_lock:
        output = model.infer([input_data])
    pred = torch.tensor(output[0])
    det = yolo_postprocess(pred, run_cfg["conf_thres"], run_cfg["iou_thres"])
    if det.shape[0] > 0:
        det[:, :4] = scale_coords(det[:, :4], run_cfg["input_shape"], image.shape[:2], pad_size)
    return det

def save_snapshot(image, ts: float):
    snap_name = time.strftime("%Y%m%d_%H%M%S_us.jpg", time.localtime(ts))
    snap_path = save_dir / snap_name
    ok = cv2.imwrite(str(snap_path), image, [int(cv2.IMWRITE_JPEG_QUALITY), 82])
    print(f"[SNAP] try save {snap_path}, imwrite ret={ok}, exists={snap_path.exists()}")
    if ok and snap_path.exists():
        return snap_name
    else:
        return None

def append_alert(item, event_day):
    global alerts_today, total_alerts, last_alert_date
    with log_lock:
        if event_day != last_alert_date:
            last_alert_date = event_day
            alerts_today = 0
        alerts_today += 1
        total_alerts += 1
        alert_logs.append(item)
        if len(alert_logs) > max_logs:
            del alert_logs[: len(alert_logs) - max_logs]

def status_snapshot():
    now_ts = time.time()
    now_date = time.strftime("%Y-%m-%d", time.localtime(now_ts))
    with camera_source_lock:
        using_mjpeg = bool(camera_stream_url)
        active_source_url = camera_stream_url
        active_source_id = active_camera_id
        active_source_name = active_camera_name
    with state_lock:
        if now_date != last_alert_date:
            today_count = 0
        else:
            today_count = alerts_today
        last_event = dict(alert_logs[-1]) if alert_logs else None
        return {
            "person_count": person_count_now,
            "alert_active": alert_active,
            "last_time": last_detect_time,
            "consecutive_frame": consecutive_person,
            "debounce_frames": int(cfg["debounce_frames"]),
            "camera_online": last_frame_ts > 0 and now_ts - last_frame_ts < 5,
            "alerts_today": today_count,
            "total_alerts": total_alerts,
            "frames_analyzed": frames_analyzed,
            "fps": round(fps, 2),
            "inference_ms": round(inference_ms, 1),
            "uptime_seconds": int(time.monotonic() - run_started_mono),
            "detection_enabled": True,
            "video_source": (
                "mjpeg"
                if using_mjpeg
                else ("client-uploaded-jpeg" if inference_only else "remote-jpeg")
            ),
            "video_source_url": active_source_url,
            "video_source_id": active_source_id,
            "video_source_name": active_source_name,
            "video_error": last_video_error,
            "inference_engine": inference_engine,
            "inference_backend": inference_backend_label,
            "backend_type": inference_engine.upper(),
            "compute_device": os.getenv(
                "INFERENCE_DEVICE_LABEL",
                inference_backend_label,
            ),
            "npu_available": inference_engine == "npu",
            "gpu_available": inference_engine == "gpu",
            "last_event": last_event,
            "settings": current_settings(),
            "inference_only": inference_only,
        }

def process_image(image, raw_jpeg=None):
    global latest_frame, latest_raw_frame, frame_version, raw_frame_version
    global consecutive_person, alert_active, last_alert_ts
    global person_count_now, last_detect_time, last_frame_ts
    global frames_analyzed, inference_ms, fps, last_processed_mono
    global next_alert_id

    with settings_lock:
        run_cfg = dict(cfg)

    started = time.perf_counter()
    out_img, dets = infer_frame_with_vis(image, run_cfg)
    elapsed_ms = (time.perf_counter() - started) * 1000.0

    count = 0
    if dets.shape[0] > 0:
        for row in dets:
            cls_id = int(row[5])
            if labels_dict.get(cls_id, "") == "person":
                count += 1

    now_ts = time.time()
    now_mono = time.monotonic()
    now_str = time.strftime("%Y-%m-%d %H:%M:%S", time.localtime(now_ts))

    with state_lock:
        person_count_now = count
        last_detect_time = now_str
        last_frame_ts = now_ts
        frames_analyzed += 1
        inference_ms = elapsed_ms if inference_ms == 0 else inference_ms * 0.85 + elapsed_ms * 0.15
        if last_processed_mono > 0:
            instant_fps = 1.0 / max(now_mono - last_processed_mono, 0.001)
            fps = instant_fps if fps == 0 else fps * 0.85 + instant_fps * 0.15
        last_processed_mono = now_mono

        if count > 0:
            consecutive_person += 1
        else:
            consecutive_person = 0

        should_alert = (
            consecutive_person >= int(run_cfg["debounce_frames"])
            and not alert_active
        )
        if should_alert:
            alert_active = True
        elif consecutive_person == 0:
            alert_active = False

        cooldown_ready = now_ts - last_alert_ts >= float(run_cfg["alert_cooldown"])
        if should_alert and cooldown_ready:
            last_alert_ts = now_ts
            alert_id = next_alert_id
            next_alert_id += 1
        else:
            alert_id = None

    if alert_id is not None:
        snap_name = save_snapshot(out_img, now_ts)
        snapshot_url = f"/snap/{snap_name}" if snap_name else None
        item = {
            "id": alert_id,
            "time": now_str,
            "type": "人员闯入",
            "snap": snapshot_url[1:] if snapshot_url else "",
            "snapshot": snapshot_url,
            "count": count,
        }
        append_alert(item, time.strftime("%Y-%m-%d", time.localtime(now_ts)))

    encoded, buffer = cv2.imencode(
        ".jpg",
        out_img,
        [int(cv2.IMWRITE_JPEG_QUALITY), 82],
    )
    if not encoded:
        return

    if raw_jpeg is None:
        raw_encoded, raw_buffer = cv2.imencode(
            ".jpg",
            image,
            [int(cv2.IMWRITE_JPEG_QUALITY), 82],
        )
        raw_jpeg = raw_buffer.tobytes() if raw_encoded else None

    with frame_condition:
        latest_frame = buffer.tobytes()
        frame_version += 1
        if raw_jpeg is not None:
            latest_raw_frame = raw_jpeg
            raw_frame_version += 1
        frame_condition.notify_all()


def jpeg_frames_from_mjpeg(response):
    buffer = bytearray()
    max_buffer = 16 * 1024 * 1024
    while True:
        chunk = response.read(64 * 1024)
        if not chunk:
            return
        buffer.extend(chunk)
        if len(buffer) > max_buffer:
            start = buffer.find(b"\xff\xd8")
            if start < 0:
                buffer.clear()
            else:
                del buffer[:start]

        while True:
            start = buffer.find(b"\xff\xd8")
            if start < 0:
                if len(buffer) > 1:
                    del buffer[:-1]
                break
            if start > 0:
                del buffer[:start]
            end = buffer.find(b"\xff\xd9", 2)
            if end < 0:
                break
            frame = bytes(buffer[: end + 2])
            del buffer[: end + 2]
            yield frame


def camera_source_snapshot():
    with camera_source_lock:
        return (
            camera_stream_url,
            camera_insecure_tls,
            camera_stream_username,
            camera_stream_password,
            camera_stream_generation,
        )


def start_camera_stream_thread():
    global camera_stream_thread_started
    with camera_source_lock:
        if camera_stream_thread_started:
            return
        camera_stream_thread_started = True
    threading.Thread(target=camera_stream_thread, daemon=True).start()


def camera_stream_thread():
    global last_video_error, camera_stream_response, last_frame_ts
    retry_delay = 1.0

    while True:
        url, insecure_tls, username, password, generation = camera_source_snapshot()
        if not url:
            time.sleep(0.5)
            continue
        headers = {
            "Accept": "multipart/x-mixed-replace,image/*,*/*",
            "User-Agent": "farmhome-ascend-yolo/1.0",
        }
        if username or password:
            token = base64.b64encode(f"{username}:{password}".encode("utf-8")).decode("ascii")
            headers["Authorization"] = f"Basic {token}"
        context = ssl._create_unverified_context() if insecure_tls else None
        response = None
        try:
            request = Request(url, headers=headers)
            if urlsplit(url).scheme.lower() == "https":
                response = urlopen(request, timeout=15, context=context)
            else:
                response = urlopen(request, timeout=15)
            with camera_source_lock:
                if generation != camera_stream_generation:
                    response.close()
                    continue
                camera_stream_response = response
            print(f"[INFO] camera stream connected: {url}")
            last_video_error = ""
            retry_delay = 1.0
            for jpeg in jpeg_frames_from_mjpeg(response):
                with camera_source_lock:
                    if generation != camera_stream_generation:
                        break
                image = cv2.imdecode(np.frombuffer(jpeg, np.uint8), cv2.IMREAD_COLOR)
                if image is None:
                    continue
                process_image(image, raw_jpeg=jpeg)
        except Exception as e:
            last_video_error = f"{type(e).__name__}: {e}"
            print(f"[WARN] camera stream error: {last_video_error}")
        finally:
            with camera_source_lock:
                if camera_stream_response is response:
                    camera_stream_response = None
                switched = generation != camera_stream_generation
            if response is not None:
                try:
                    response.close()
                except Exception:
                    pass
        if switched:
            with camera_source_lock:
                if generation != camera_stream_generation:
                    last_frame_ts = 0.0
            retry_delay = 1.0
            continue
        time.sleep(retry_delay)
        retry_delay = min(10.0, retry_delay * 2.0)


def mjpeg_stream(raw=False):
    sent_version = -1
    while True:
        with frame_condition:
            frame_condition.wait_for(
                lambda: (raw_frame_version if raw else frame_version) != sent_version,
                timeout=15.0,
            )
            current_version = raw_frame_version if raw else frame_version
            current_frame = latest_raw_frame if raw else latest_frame
            if current_version == sent_version or current_frame is None:
                continue
            sent_version = current_version
            frame = current_frame
        yield b"--frame\r\nContent-Type: image/jpeg\r\n\r\n" + frame + b"\r\n"

@app.after_request
def disable_api_cache(response):
    if request.path.startswith("/api/") or request.path in {"/stream", "/raw"}:
        response.headers["Cache-Control"] = "no-store"
    return response

@app.route("/", methods=["GET"])
def index():
    return jsonify({
        "msg": "rosYolo cann detector service",
        "stream": "/stream",
        "raw": "/raw",
        "api_status": "/api/status",
        "api_logs": "/api/logs",
        "api_settings": "/api/settings",
        "api_camera_source": "/api/camera/source",
    })

@app.route("/stream", methods=["GET"])
def stream():
    resp = Response(
        mjpeg_stream(),
        mimetype="multipart/x-mixed-replace; boundary=frame",
    )
    resp.headers["Cache-Control"] = "no-store"
    resp.headers["X-Accel-Buffering"] = "no"
    return resp


@app.route("/raw", methods=["GET"])
def raw_stream():
    resp = Response(
        mjpeg_stream(raw=True),
        mimetype="multipart/x-mixed-replace; boundary=frame",
    )
    resp.headers["Cache-Control"] = "no-store"
    resp.headers["X-Accel-Buffering"] = "no"
    return resp

@app.route("/api/status", methods=["GET"])
def api_status():
    return jsonify(status_snapshot())

@app.route("/api/inference", methods=["GET"])
def api_inference():
    return jsonify({
        "engine": inference_engine,
        "backend": inference_backend_label,
        "available": model is not None,
        "detect": "/api/detect",
        "input": "image/jpeg",
        "video_source": "client-uploaded-jpeg",
        "inference_only": inference_only,
    })

@app.route("/api/detect", methods=["POST"])
def api_detect():
    if model is None:
        return jsonify({"error": "YOLO 模型尚未加载"}), 503
    payload = request.get_data(cache=False)
    if not payload:
        return jsonify({"error": "推理帧为空"}), 400
    if len(payload) > 16 * 1024 * 1024:
        return jsonify({"error": "推理帧过大"}), 413
    image = cv2.imdecode(np.frombuffer(payload, np.uint8), cv2.IMREAD_COLOR)
    if image is None:
        return jsonify({"error": "无法解码 JPEG 推理帧"}), 400
    try:
        confidence = float(request.args.get("confidence", cfg["conf_thres"]))
    except (TypeError, ValueError):
        return jsonify({"error": "置信度格式不正确"}), 400
    confidence = max(0.1, min(0.95, confidence))
    with settings_lock:
        run_cfg = dict(cfg)
    run_cfg["conf_thres"] = confidence

    started = time.perf_counter()
    try:
        detections = infer_frame_detections(image, run_cfg)
    except Exception as error:
        return jsonify({"error": f"推理失败: {type(error).__name__}: {error}"}), 500
    elapsed_ms = (time.perf_counter() - started) * 1000.0
    height, width = image.shape[:2]
    items = []
    if detections.shape[0] > 0:
        for row in detections:
            x1, y1, x2, y2, score, class_id = [float(value) for value in row]
            class_id = int(class_id)
            items.append({
                "class_id": class_id,
                "label": labels_dict.get(class_id, str(class_id)),
                "confidence": max(0.0, min(1.0, score)),
                "left": max(0.0, min(1.0, x1 / width)),
                "top": max(0.0, min(1.0, y1 / height)),
                "right": max(0.0, min(1.0, x2 / width)),
                "bottom": max(0.0, min(1.0, y2 / height)),
            })
    return jsonify({
        "engine": inference_engine,
        "backend": inference_backend_label,
        "inference_ms": round(elapsed_ms, 1),
        "postprocess_ms": 0,
        "detections": items,
    })


def normalize_camera_source_url(raw_url):
    value = str(raw_url or "").strip()
    parsed = urlsplit(value)
    if parsed.scheme.lower() not in {"http", "https"} or not parsed.hostname:
        raise ValueError("摄像头视频地址必须使用 http 或 https")
    if parsed.username or parsed.password:
        raise ValueError("摄像头视频地址不能包含用户名或密码")
    if parsed.fragment:
        raise ValueError("摄像头视频地址不能包含片段")
    if not parsed.path or parsed.path == "/":
        value = value.rstrip("/") + "/video/mjpeg"
        parsed = urlsplit(value)
    return value


@app.route("/api/camera/source", methods=["GET", "POST"])
def api_camera_source():
    global camera_stream_url, camera_insecure_tls
    global camera_stream_username, camera_stream_password
    global camera_stream_generation, camera_stream_response
    global active_camera_id, active_camera_name
    global last_video_error, last_frame_ts

    if inference_only:
        return jsonify({
            "error": "该节点只接收 App 上传的 JPEG 帧",
            "inference_only": True,
        }), 410

    if request.method == "GET":
        with camera_source_lock:
            source = {
                "mode": "mjpeg" if camera_stream_url else "ros",
                "url": camera_stream_url,
                "camera_id": active_camera_id,
                "name": active_camera_name,
                "online": last_frame_ts > 0 and time.time() - last_frame_ts < 5,
                "error": last_video_error,
            }
        return jsonify(source)

    payload = request.get_json(silent=True)
    if not isinstance(payload, dict):
        return jsonify({"error": "请求内容必须是 JSON 对象"}), 400
    try:
        url = normalize_camera_source_url(payload.get("url"))
    except ValueError as error:
        return jsonify({"error": str(error)}), 400
    insecure_value = payload.get("insecure_tls", False)
    insecure_tls = (
        insecure_value
        if isinstance(insecure_value, bool)
        else str(insecure_value).lower() in {"1", "true", "yes", "on"}
    )
    username = str(payload.get("username", "") or "").strip()
    password = str(payload.get("password", "") or "")

    old_response = None
    with camera_source_lock:
        camera_stream_url = url
        camera_insecure_tls = insecure_tls
        camera_stream_username = username
        camera_stream_password = password
        camera_stream_generation += 1
        active_camera_id = str(payload.get("camera_id", "") or "").strip()
        active_camera_name = str(payload.get("name", "") or "").strip()
        old_response = camera_stream_response
        camera_stream_response = None
        last_frame_ts = 0.0
        last_video_error = ""
    if old_response is not None:
        try:
            old_response.close()
        except Exception:
            pass
    start_camera_stream_thread()
    return jsonify({
        "ok": True,
        "mode": "mjpeg",
        "url": url,
        "camera_id": active_camera_id,
        "status": "switching",
    }), 202


@app.route("/api/logs", methods=["GET"])
def api_logs():
    with log_lock:
        return jsonify(list(reversed(alert_logs)))

@app.route("/api/settings", methods=["GET"])
def api_settings():
    return jsonify(current_settings())

@app.route("/api/settings", methods=["POST"])
def update_settings():
    payload = request.get_json(silent=True)
    if not isinstance(payload, dict):
        return jsonify({"error": "请求内容必须是 JSON 对象"}), 400

    try:
        debounce_frames = int(payload.get("debounce_frames", cfg["debounce_frames"]))
        alert_cooldown = float(payload.get("alert_cooldown", cfg["alert_cooldown"]))
        confidence = float(payload.get("confidence", cfg["conf_thres"]))
    except (TypeError, ValueError):
        return jsonify({"error": "设置值格式不正确"}), 400

    if not 2 <= debounce_frames <= 30:
        return jsonify({"error": "防抖帧数必须在 2 到 30 之间"}), 400
    if not 2 <= alert_cooldown <= 300:
        return jsonify({"error": "告警冷却必须在 2 到 300 秒之间"}), 400
    if not 0.1 <= confidence <= 0.95:
        return jsonify({"error": "置信度阈值必须在 0.10 到 0.95 之间"}), 400

    with settings_lock:
        cfg["debounce_frames"] = debounce_frames
        cfg["alert_cooldown"] = alert_cooldown
        cfg["conf_thres"] = confidence
    return jsonify(current_settings())

@app.route("/snap/<path:filename>", methods=["GET"])
def get_snap(filename):
    fn = Path(filename).name
    if fn != filename:
        abort(404)
    return send_from_directory(str(save_dir), fn, mimetype="image/jpeg", max_age=3600)

if __name__ == "__main__":
    model = InferSession(0, model_path)
    if camera_stream_url:
        start_camera_stream_thread()
        print(f"[INFO] video source: MJPEG {camera_stream_url}")
    else:
        print("[INFO] video source: uploaded JPEG frames only")
    if inference_only:
        print("[INFO] inference-only mode: camera capture and /api/camera/source are disabled")
    print(f"[INFO] snap dir: {save_dir}")
    app.run(
        host=os.getenv("DETECTOR_HOST", "0.0.0.0"),
        port=int(os.getenv("DETECTOR_PORT", "8080")),
        debug=False,
        threaded=True,
    )

