#!/usr/bin/env python3
"""Publish an MJPEG camera as sensor_msgs/Image for the farm guard app."""

import os
import ssl
import time
from urllib.parse import urlsplit
from urllib.request import Request, urlopen

import cv2
import numpy as np
import rclpy
from rclpy.node import Node
from sensor_msgs.msg import Image


DEFAULT_CAMERA_URL = "https://192.168.0.1:8092/video/mjpeg"
# Keep the forwarded IP camera separate from usb_cam's /image_raw topic.
DEFAULT_IMAGE_TOPIC = "/farm_camera/image_raw"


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


class CameraPublisher(Node):
    def __init__(self):
        super().__init__("farm_camera_publisher")
        self.topic = (
            os.getenv("ROS_IMAGE_TOPIC", DEFAULT_IMAGE_TOPIC).strip()
            or DEFAULT_IMAGE_TOPIC
        )
        self.camera_url = os.getenv("ROS_CAMERA_URL", DEFAULT_CAMERA_URL).strip()
        self.frame_id = os.getenv("ROS_IMAGE_FRAME_ID", "farm_camera").strip()
        self.insecure_tls = os.getenv("ROS_CAMERA_INSECURE_TLS", "1").lower() in {
            "1",
            "true",
            "yes",
            "on",
        }
        self.target_fps = max(1.0, float(os.getenv("ROS_CAMERA_FPS", "15")))
        self.publisher = self.create_publisher(Image, self.topic, 10)
        self.last_publish = 0.0
        self.get_logger().info(f"publishing {self.camera_url} to {self.topic}")

    def stream(self):
        retry_delay = 1.0
        context = ssl._create_unverified_context() if self.insecure_tls else None
        headers = {
            "Accept": "multipart/x-mixed-replace,image/*,*/*",
            "User-Agent": "farmhome-ros-publisher/1.0",
        }
        while rclpy.ok():
            response = None
            try:
                request = Request(self.camera_url, headers=headers)
                if urlsplit(self.camera_url).scheme.lower() == "https":
                    response = urlopen(request, timeout=15, context=context)
                else:
                    response = urlopen(request, timeout=15)
                retry_delay = 1.0
                self.get_logger().info(f"camera connected: {self.camera_url}")
                for jpeg in jpeg_frames_from_mjpeg(response):
                    now = time.monotonic()
                    interval = 1.0 / self.target_fps
                    if now - self.last_publish < interval:
                        continue
                    image = cv2.imdecode(np.frombuffer(jpeg, np.uint8), cv2.IMREAD_COLOR)
                    if image is None:
                        continue
                    self.publish_image(image)
                    self.last_publish = now
            except Exception as error:
                self.get_logger().warn(f"camera stream error: {type(error).__name__}: {error}")
            finally:
                if response is not None:
                    try:
                        response.close()
                    except Exception:
                        pass
            time.sleep(retry_delay)
            retry_delay = min(10.0, retry_delay * 2.0)

    def publish_image(self, image):
        message = Image()
        now = self.get_clock().now().to_msg()
        message.header.stamp = now
        message.header.frame_id = self.frame_id
        message.height, message.width = image.shape[:2]
        message.encoding = "bgr8"
        message.is_bigendian = False
        message.step = message.width * 3
        message.data = np.ascontiguousarray(image).tobytes()
        self.publisher.publish(message)


def main():
    rclpy.init()
    node = CameraPublisher()
    try:
        node.stream()
    finally:
        node.destroy_node()
        rclpy.shutdown()


if __name__ == "__main__":
    main()
