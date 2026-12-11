#!/usr/bin/env python3
"""Expose a ROS 2 sensor_msgs/Image topic as a raw MJPEG HTTP stream.

This process intentionally contains no inference code. The Android app reads
raw JPEG frames from this bridge and, when enabled, sends those same frames to
the independently configured CPU/NPU/GPU inference node.
"""

import os
import signal
import threading
import time

import cv2
import numpy as np
import rclpy
from flask import Flask, Response, jsonify, request
from rclpy.node import Node
from sensor_msgs.msg import Image


DEFAULT_TOPIC = "/image_raw"
IMAGE_TYPES = {"sensor_msgs/msg/Image", "sensor_msgs/Image"}

app = Flask(__name__)
frame_condition = threading.Condition()
latest_jpeg = None
frame_version = 0
last_frame_at = 0.0
frames_received = 0
last_error = ""
fps = 0.0

graph_lock = threading.Lock()
current_topic = (os.getenv("ROS_IMAGE_TOPIC", DEFAULT_TOPIC).strip() or DEFAULT_TOPIC)
pending_topic = None
discovery = {
    "source": "ros",
    "current_topic": current_topic,
    "topics": [],
    "detail": "正在等待 ROS 图像发布者",
}

camera_online = False
node = None
executor_thread = None


def decode_ros_image(message):
    height = int(message.height)
    width = int(message.width)
    encoding = str(message.encoding).lower()
    data = np.frombuffer(message.data, dtype=np.uint8)
    if encoding in {"bgr8", "8uc3"}:
        return data.reshape((height, width, 3))
    if encoding == "rgb8":
        return cv2.cvtColor(data.reshape((height, width, 3)), cv2.COLOR_RGB2BGR)
    if encoding in {"yuv422_yuy2", "yuyv"}:
        return cv2.cvtColor(data.reshape((height, width, 2)), cv2.COLOR_YUV2BGR_YUY2)
    if encoding == "mono8":
        return cv2.cvtColor(data.reshape((height, width)), cv2.COLOR_GRAY2BGR)
    raise ValueError(f"不支持的 ROS 图像编码: {message.encoding}")


def publish_frame(message, token, topic):
    global latest_jpeg, frame_version, last_frame_at
    global frames_received, fps, last_error, camera_online

    if node is None or token is not node.subscription_token or topic != node.active_topic:
        return
    try:
        image = decode_ros_image(message)
        encoded, buffer = cv2.imencode(
            ".jpg",
            image,
            [int(cv2.IMWRITE_JPEG_QUALITY), 85],
        )
        if not encoded:
            raise ValueError("JPEG 编码失败")
        now = time.monotonic()
        with frame_condition:
            previous = last_frame_at
            latest_jpeg = buffer.tobytes()
            frame_version += 1
            last_frame_at = now
            frames_received += 1
            camera_online = True
            fps = 0.0 if previous <= 0 else 1.0 / max(0.001, now - previous)
            last_error = ""
            frame_condition.notify_all()
    except Exception as error:
        with frame_condition:
            last_error = f"{type(error).__name__}: {error}"


class RosVideoBridgeNode(Node):
    def __init__(self):
        super().__init__("farmhome_ros_video_bridge")
        self.subscription = None
        self.subscription_token = object()
        self.active_topic = ""
        self.apply_topic(current_topic)
        self.create_timer(0.1, self.apply_pending_topic)
        self.create_timer(1.0, self.refresh_graph)

    def apply_topic(self, topic):
        global current_topic
        previous = self.subscription
        token = object()
        self.subscription_token = token
        self.subscription = self.create_subscription(
            Image,
            topic,
            lambda message, active_token=token, active_topic=topic: publish_frame(
                message,
                active_token,
                active_topic,
            ),
            10,
        )
        self.active_topic = topic
        current_topic = topic
        if previous is not None:
            self.destroy_subscription(previous)
        with graph_lock:
            discovery["source"] = "ros"
            discovery["current_topic"] = topic
            discovery["detail"] = f"原始视频桥已订阅 {topic}"
        self.get_logger().info(f"raw video bridge subscribed to {topic}")

    def apply_pending_topic(self):
        global pending_topic, camera_online, last_frame_at
        with graph_lock:
            topic = pending_topic
            pending_topic = None
        if topic is None or topic == self.active_topic:
            return
        try:
            self.apply_topic(topic)
            with frame_condition:
                camera_online = False
                last_frame_at = 0.0
        except Exception as error:
            with graph_lock:
                discovery["detail"] = f"切换 {topic} 失败: {error}"
            self.get_logger().error(f"failed to switch ROS video topic: {error}")

    def refresh_graph(self):
        topics = []
        try:
            for topic, types in self.get_topic_names_and_types():
                if not any(item in IMAGE_TYPES for item in types):
                    continue
                publishers = []
                try:
                    for endpoint in self.get_publishers_info_by_topic(topic):
                        namespace = endpoint.node_namespace.rstrip("/")
                        name = f"{namespace}/{endpoint.node_name}".replace("//", "/")
                        publishers.append(name)
                except Exception:
                    pass
                unique = sorted(set(publishers))
                topics.append({
                    "name": topic,
                    "type": next(item for item in types if item in IMAGE_TYPES),
                    "publishers": unique,
                    "nodes": unique,
                    "available": bool(unique),
                    "ambiguous": len(unique) > 1,
                })
        except Exception as error:
            with graph_lock:
                discovery["detail"] = f"ROS 图发现失败: {error}"
            return

        topics.sort(key=lambda item: (not item["available"], item["name"]))
        with graph_lock:
            discovery.update({
                "source": "ros",
                "current_topic": self.active_topic,
                "topics": topics,
                "detail": (
                    f"视频桥发现 {len(topics)} 个 Image 话题"
                    if topics
                    else "尚未发现 sensor_msgs/Image 话题"
                ),
            })


def status_snapshot():
    with frame_condition:
        online = camera_online and time.monotonic() - last_frame_at < 5.0
        current_fps = fps if online else 0.0
        error = last_error
        received = frames_received
    with graph_lock:
        topic = current_topic
    return {
        "camera_online": online,
        "detection_enabled": False,
        "video_source": "ros",
        "ros_topic": topic,
        "fps": round(current_fps, 2),
        "status_text": (
            f"ROS 原始视频在线 · {current_fps:.1f} FPS"
            if online
            else (error or "等待 ROS 图像帧")
        ),
        "frames_received": received,
        "person_count": 0,
        "alert_active": False,
        "alerts_today": 0,
        "total_alerts": 0,
        "inference_ms": 0,
    }


def mjpeg_frames():
    sent_version = -1
    while True:
        with frame_condition:
            frame_condition.wait_for(
                lambda: frame_version != sent_version,
                timeout=15.0,
            )
            if frame_version == sent_version or latest_jpeg is None:
                continue
            sent_version = frame_version
            frame = latest_jpeg
        yield (
            b"--frame\r\n"
            b"Content-Type: image/jpeg\r\n"
            b"Content-Length: " + str(len(frame)).encode("ascii") + b"\r\n\r\n" +
            frame + b"\r\n"
        )


@app.after_request
def disable_cache(response):
    if request.path.startswith("/api/") or request.path in {"/raw", "/stream"}:
        response.headers["Cache-Control"] = "no-store"
    return response


@app.get("/")
def index():
    return jsonify({
        "service": "farmhome ROS raw video bridge",
        "inference": False,
        "raw": "/raw",
        "status": "/api/status",
        "api_ros_topics": "/api/ros/topics",
        "api_ros_topic": "/api/ros/topic",
    })


@app.get("/raw")
@app.get("/stream")
def raw_stream():
    response = Response(
        mjpeg_frames(),
        mimetype="multipart/x-mixed-replace; boundary=frame",
    )
    response.headers["Cache-Control"] = "no-store"
    response.headers["X-Accel-Buffering"] = "no"
    return response


@app.get("/api/status")
def api_status():
    return jsonify(status_snapshot())


@app.get("/api/logs")
def api_logs():
    return jsonify([])


@app.route("/api/settings", methods=["GET", "POST"])
def api_settings():
    return jsonify({
        "mode": "ros-video",
        "debounce_frames": 0,
        "alert_cooldown": 0,
        "confidence": 0,
    })


@app.get("/api/ros/topics")
def api_ros_topics():
    with graph_lock:
        return jsonify(dict(discovery))


@app.post("/api/ros/topic")
def api_ros_topic():
    global pending_topic
    payload = request.get_json(silent=True)
    if not isinstance(payload, dict):
        return jsonify({"error": "请求内容必须是 JSON 对象"}), 400
    topic = str(payload.get("topic", "")).strip()
    if not topic.startswith("/") or any(char in topic for char in " \t\r\n?#"):
        return jsonify({"error": "ROS 话题名称格式不正确"}), 400

    with graph_lock:
        topics = list(discovery.get("topics", []))
        active = discovery.get("current_topic", "")
    available = {item["name"]: item for item in topics if item.get("available")}
    target = available.get(topic)
    if target is not None and target.get("ambiguous"):
        return jsonify({
            "error": f"ROS 话题 {topic} 有多个图像发布者，请为每路摄像头使用独立话题",
            "topics": topics,
        }), 409
    if target is None and topic != active:
        return jsonify({
            "error": f"ROS 话题 {topic} 当前没有可用的图像发布者",
            "topics": topics,
        }), 409

    with graph_lock:
        pending_topic = topic
    return jsonify({"ok": True, "topic": topic, "status": "switching"}), 202


def main():
    global node, executor_thread
    rclpy.init()
    node = RosVideoBridgeNode()
    executor_thread = threading.Thread(target=rclpy.spin, args=(node,), daemon=True)
    executor_thread.start()

    def shutdown(_signum, _frame):
        if node is not None:
            node.destroy_node()
        if rclpy.ok():
            rclpy.shutdown()
        raise SystemExit(0)

    signal.signal(signal.SIGINT, shutdown)
    signal.signal(signal.SIGTERM, shutdown)
    host = os.getenv("ROS_VIDEO_BIND", "0.0.0.0").strip() or "0.0.0.0"
    port = max(1, int(os.getenv("ROS_VIDEO_PORT", "8095")))
    app.run(host=host, port=port, threaded=True, debug=False, use_reloader=False)


if __name__ == "__main__":
    main()
