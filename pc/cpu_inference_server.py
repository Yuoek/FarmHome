#!/usr/bin/env python3
"""Experimental CPU YOLO and family-recognition node for FarmHome.

Model weights are not stored in this repository. Configure ``YOLO_MODEL_DIR``
with the experiment checkpoints and ``PERSON_MODEL_PATH`` for the person model.
"""

from __future__ import annotations

import argparse
import base64
import json
import os
import platform
import sys
import tempfile
import threading
import traceback
import time
import uuid
from dataclasses import dataclass
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

# Ultralytics rejects Termux's Android platform string even though PyTorch and
# OpenCV work there. Apply the compatibility path only before importing YOLO.
if platform.system() == "Android":
    platform.system = lambda: "Linux"

import cv2
import numpy as np
from flask import Flask, jsonify, request
from ultralytics import YOLO

try:
    from insightface.app import FaceAnalysis
except Exception:
    FaceAnalysis = None


PC_DIR = Path(__file__).resolve().parent
DEFAULT_STATE_DIR = Path.home() / ".local" / "share" / "farmhome"
DEFAULT_MODEL_DIR = Path(os.getenv("YOLO_MODEL_DIR", str(DEFAULT_STATE_DIR / "models")))
DEFAULT_PERSON_MODEL = Path(
    os.getenv("PERSON_MODEL_PATH", str(DEFAULT_MODEL_DIR / "person_yolov8n.pt"))
)
DEFAULT_OWNER_DIR = Path(os.getenv("OWNER_STATE_DIR", str(DEFAULT_STATE_DIR / "owners")))
MAX_FRAME_SIZE = 16 * 1024 * 1024
MAX_OWNER_SAMPLES = 20
CLASS_NAMES = ("chicken", "duck", "pig", "cow", "horse")
TARGETS = ("all", *CLASS_NAMES, "person")


@dataclass(frozen=True)
class ModelSpec:
    id: str
    name: str
    filename: str
    recommended: bool = False


MODEL_SPECS = (
    ModelSpec("yolo26", "YOLO26n Exp", "yolo26Exp.pt"),
    ModelSpec("yolo8", "YOLOv8n Exp", "yolo8Exp.pt", recommended=True),
    ModelSpec("yolo5", "YOLOv5n Exp", "yolo5Exp.pt"),
)
PERSON_SPEC = ModelSpec("person", "YOLOv8n Person", "person_yolov8n.pt")


class ExperimentYOLOCatalog:
    """Lazily load experiment and person checkpoints and run CPU inference."""

    def __init__(
        self,
        model_dir: Path,
        default_model: str,
        input_size: int,
        person_model_path: Path = DEFAULT_PERSON_MODEL,
    ) -> None:
        self.model_dir = model_dir.resolve()
        self.person_model_path = person_model_path.resolve()
        self.input_size = input_size
        self._specs = {spec.id: spec for spec in MODEL_SPECS}
        self._models: dict[str, YOLO] = {}
        self._lock = threading.Lock()
        available = self.available_specs()
        if not available:
            raise RuntimeError(f"未找到实验模型: {self.model_dir}")
        requested = default_model.strip()
        if requested not in {spec.id for spec in available}:
            requested = available[0].id
        self._selected = requested

    def available_specs(self) -> list[ModelSpec]:
        return [spec for spec in MODEL_SPECS if (self.model_dir / spec.filename).is_file()]

    def _spec(self, model_id: str) -> ModelSpec:
        spec = self._specs.get(model_id)
        if spec is None or not (self.model_dir / spec.filename).is_file():
            raise ValueError(f"模型不存在: {model_id}")
        return spec

    def select(self, model_id: str) -> ModelSpec:
        spec = self._spec(model_id)
        with self._lock:
            self._selected = spec.id
        return spec

    def selected_id(self) -> str:
        with self._lock:
            return self._selected

    def _selected_spec(self) -> ModelSpec:
        return self._spec(self.selected_id())

    def status(self) -> dict[str, Any]:
        selected = self._selected_spec()
        specs = self.available_specs()
        person_available = self.person_model_path.is_file()
        return {
            "engine": "cpu",
            "backend": "PyTorch CPU · Ultralytics YOLO",
            "available": True,
            "compute_device": "CPU",
            "model": selected.id,
            "selected_model": selected.id,
            "models": [
                {
                    "id": spec.id,
                    "name": spec.name,
                    "file": spec.filename,
                    "recommended": spec.recommended,
                    "classes": list(CLASS_NAMES),
                }
                for spec in specs
            ],
            "targets": list(TARGETS),
            "person_model": {
                "id": PERSON_SPEC.id,
                "name": PERSON_SPEC.name,
                "file": PERSON_SPEC.filename,
                "available": person_available,
            },
            "input_size": self.input_size,
            "video_source": "client-uploaded-jpeg",
        }

    def _predict(self, cache_key: str, model_path: Path, image: np.ndarray, confidence: float) -> tuple[Any, float]:
        with self._lock:
            model = self._models.get(cache_key)
            if model is None:
                model = YOLO(str(model_path))
                self._models[cache_key] = model
            started = time.perf_counter()
            result = model.predict(
                source=image,
                imgsz=self.input_size,
                conf=confidence,
                device="cpu",
                verbose=False,
            )[0]
            elapsed_ms = (time.perf_counter() - started) * 1000.0
        return result, elapsed_ms

    def predict(self, model_id: str, image: np.ndarray, confidence: float) -> tuple[ModelSpec, Any, float]:
        spec = self._spec(model_id)
        with self._lock:
            self._selected = spec.id
        result, elapsed_ms = self._predict(
            spec.id,
            self.model_dir / spec.filename,
            image,
            confidence,
        )
        return spec, result, elapsed_ms

    def predict_person(self, image: np.ndarray, confidence: float) -> tuple[ModelSpec, Any, float]:
        if not self.person_model_path.is_file():
            raise FileNotFoundError(f"人物检测模型不存在: {self.person_model_path}")
        result, elapsed_ms = self._predict(
            PERSON_SPEC.id,
            self.person_model_path,
            image,
            confidence,
        )
        return PERSON_SPEC, result, elapsed_ms


def decode_image(payload: bytes) -> np.ndarray | None:
    return cv2.imdecode(np.frombuffer(payload, np.uint8), cv2.IMREAD_COLOR)


def normalized_detections(result: Any, width: int, height: int) -> list[dict[str, Any]]:
    if result.boxes is None:
        return []
    names = result.names or {}
    detections: list[dict[str, Any]] = []
    for box, score, class_id in zip(
        result.boxes.xyxy.cpu().tolist(),
        result.boxes.conf.cpu().tolist(),
        result.boxes.cls.cpu().tolist(),
    ):
        class_number = int(class_id)
        left, top, right, bottom = (float(value) for value in box)
        detections.append(
            {
                "class_id": class_number,
                "label": str(names.get(class_number, class_number)),
                "confidence": max(0.0, min(1.0, float(score))),
                "left": max(0.0, min(1.0, left / width)),
                "top": max(0.0, min(1.0, top / height)),
                "right": max(0.0, min(1.0, right / width)),
                "bottom": max(0.0, min(1.0, bottom / height)),
            }
        )
    return detections


def _normalize(vector: np.ndarray) -> np.ndarray:
    vector = np.asarray(vector, dtype=np.float32).reshape(-1)
    norm = float(np.linalg.norm(vector))
    return vector / norm if norm > 0 else vector


class OwnerRegistry:
    """Persist owner templates and match them locally.

    InsightFace is preferred when importable. Termux currently lacks a usable
    onnxruntime wheel, so a clearly reported OpenCV ORB fallback is retained.
    """

    def __init__(self, state_dir: Path, backend: str = "auto") -> None:
        self.state_dir = state_dir.resolve()
        self.state_dir.mkdir(parents=True, exist_ok=True)
        self.path = self.state_dir / "owners.json"
        self.requested_backend = backend
        self._lock = threading.Lock()
        self._backend: str | None = None
        self._insight_app: FaceAnalysis | None = None
        self._insight_failed = False
        self._orb = cv2.ORB_create(nfeatures=700, fastThreshold=12)
        self._matcher = cv2.BFMatcher(cv2.NORM_HAMMING)
        cascade_path = Path(os.getenv(
            "OPENCV_FACE_CASCADE",
            str(Path(sys.prefix) / "share/opencv4/haarcascades/haarcascade_frontalface_default.xml"),
        ))
        self._face_cascade = cv2.CascadeClassifier(str(cascade_path))
        self._face_available = not self._face_cascade.empty()
        self._face_hog = cv2.HOGDescriptor((128, 128), (16, 16), (8, 8), (8, 8), 9)
        self._samples: list[dict[str, Any]] = []
        self._load()

    def _load(self) -> None:
        if not self.path.is_file():
            return
        data = json.loads(self.path.read_text(encoding="utf-8"))
        if data.get("version") != 1 or not isinstance(data.get("samples"), list):
            raise ValueError(f"不支持的主人特征文件: {self.path}")
        self._samples = [item for item in data["samples"] if isinstance(item, dict)]

    def _save_locked(self) -> None:
        data = {
            "version": 1,
            "samples": self._samples,
        }
        handle, temp_name = tempfile.mkstemp(prefix=".owners-", suffix=".tmp", dir=self.state_dir)
        try:
            with os.fdopen(handle, "w", encoding="utf-8") as stream:
                json.dump(data, stream, ensure_ascii=False, indent=2)
                stream.write("\n")
                stream.flush()
                os.fsync(stream.fileno())
            os.replace(temp_name, self.path)
        finally:
            if os.path.exists(temp_name):
                os.unlink(temp_name)

    def _activate_backend(self) -> str:
        with self._lock:
            if self._backend is not None:
                return self._backend
            if self.requested_backend == "orb":
                self._backend = "orb"
                return self._backend
            if FaceAnalysis is None or self._insight_failed:
                self._backend = "opencv_face" if self._face_available else "orb"
                return self._backend
            try:
                app = FaceAnalysis(
                    name=os.getenv("INSIGHTFACE_MODEL", "buffalo_l"),
                    providers=["CPUExecutionProvider"],
                )
                try:
                    app.prepare(ctx_id=-1, det_size=(640, 640))
                except TypeError:
                    app.prepare(ctx_id=-1)
                self._insight_app = app
                self._backend = "insightface"
            except Exception:
                self._insight_failed = True
                self._backend = "opencv_face" if self._face_available else "orb"
            return self._backend

    def _insight_vector(self, image: np.ndarray) -> np.ndarray:
        backend = self._activate_backend()
        if backend != "insightface" or self._insight_app is None:
            raise RuntimeError("InsightFace 不可用")
        faces = self._insight_app.get(image)
        if not faces:
            raise ValueError("主人照片中未检测到清晰人脸")
        face = max(faces, key=lambda item: float(item.bbox[2] - item.bbox[0]) * float(item.bbox[3] - item.bbox[1]))
        vector = getattr(face, "normed_embedding", None)
        if vector is None:
            vector = face.embedding
        return _normalize(vector)

    def _orb_descriptors(self, image: np.ndarray) -> np.ndarray | None:
        gray = cv2.cvtColor(image, cv2.COLOR_BGR2GRAY)
        scale = min(1.0, 640.0 / max(gray.shape[:2]))
        if scale < 1.0:
            gray = cv2.resize(gray, None, fx=scale, fy=scale, interpolation=cv2.INTER_AREA)
        gray = cv2.equalizeHist(gray)
        _, descriptors = self._orb.detectAndCompute(gray, None)
        if descriptors is None or len(descriptors) < 20:
            return None
        return descriptors[:700]

    def _detect_faces(
        self,
        image: np.ndarray,
        min_neighbors: int = 5,
    ) -> list[tuple[int, int, int, int]]:
        if not self._face_available:
            return []
        gray = cv2.cvtColor(image, cv2.COLOR_BGR2GRAY)
        work_scale = min(1.0, 960.0 / max(gray.shape[:2]))
        if work_scale < 1.0:
            gray = cv2.resize(gray, None, fx=work_scale, fy=work_scale, interpolation=cv2.INTER_AREA)
        faces: list[tuple[int, int, int, int]] = []
        for scale in (1.0, 1.5, 2.0):
            scaled = (
                gray
                if scale == 1.0
                else cv2.resize(gray, None, fx=scale, fy=scale, interpolation=cv2.INTER_CUBIC)
            )
            scaled = cv2.equalizeHist(scaled)
            detected = self._face_cascade.detectMultiScale(
                scaled,
                scaleFactor=1.08,
                minNeighbors=min_neighbors,
                minSize=(36, 36),
            )
            factor = work_scale * scale
            for x, y, width, height in detected:
                faces.append((int(x / factor), int(y / factor), int(width / factor), int(height / factor)))
        faces.sort(key=lambda box: box[2] * box[3], reverse=True)
        return faces[:5]

    def _face_descriptor(
        self,
        image: np.ndarray,
        min_neighbors: int = 5,
    ) -> tuple[np.ndarray | None, tuple[int, int, int, int] | None]:
        faces = self._detect_faces(image, min_neighbors=min_neighbors)
        if not faces:
            return None, None
        x, y, width, height = faces[0]
        if width < 36 or height < 36:
            return None, None
        margin = int(width * 0.12)
        x1 = max(0, x - margin)
        y1 = max(0, y - margin)
        x2 = min(image.shape[1], x + width + margin)
        y2 = min(image.shape[0], y + height + margin)
        face = cv2.cvtColor(image[y1:y2, x1:x2], cv2.COLOR_BGR2GRAY)
        face = cv2.resize(face, (128, 128), interpolation=cv2.INTER_AREA)
        face = cv2.equalizeHist(face)
        face = np.ascontiguousarray(face)
        try:
            vector = self._face_hog.compute(face).reshape(-1).astype(np.float32)
        except cv2.error:
            return None, None
        return _normalize(vector), (x1, y1, x2, y2)

    def _face_vector(
        self,
        image: np.ndarray,
        min_neighbors: int = 5,
    ) -> np.ndarray | None:
        vector, _ = self._face_descriptor(image, min_neighbors=min_neighbors)
        return vector

    def _match_opencv_face(
        self,
        image: np.ndarray,
        person_boxes: list[list[float]],
    ) -> tuple[dict[str, Any] | None, float, list[float] | None]:
        with self._lock:
            samples = [
                (sample, _normalize(np.asarray(sample.get("vector", []), dtype=np.float32)))
                for sample in self._samples
                if sample.get("kind") == "opencv_face"
            ]
        height, width = image.shape[:2]
        candidates: list[tuple[np.ndarray, int, int]] = [(image, 0, 0)]
        for box in person_boxes:
            left, top, right, bottom = box
            margin_x = (right - left) * 0.08
            margin_y = (bottom - top) * 0.05
            x1 = max(0, int((left - margin_x) * width))
            y1 = max(0, int((top - margin_y) * height))
            x2 = min(width, int((right + margin_x) * width))
            y2 = min(height, int((bottom + margin_y) * height))
            if x2 - x1 >= 24 and y2 - y1 >= 24:
                candidates.append((image[y1:y2, x1:x2], x1, y1))
        best_sample: dict[str, Any] | None = None
        best_similarity = 0.0
        best_box: list[float] | None = None
        for candidate, offset_x, offset_y in candidates:
            vector, face_box = self._face_descriptor(candidate)
            if vector is None or face_box is None:
                continue
            for sample, reference in samples:
                if reference.size == 0 or reference.shape != vector.shape:
                    continue
                similarity = float(np.dot(vector, reference))
                if similarity > best_similarity:
                    best_similarity = similarity
                    best_sample = sample
                    x1, y1, x2, y2 = face_box
                    best_box = [
                        (offset_x + x1) / width,
                        (offset_y + y1) / height,
                        (offset_x + x2) / width,
                        (offset_y + y2) / height,
                    ]
        return best_sample, best_similarity, best_box

    def _new_sample(self, name: str, image: np.ndarray) -> dict[str, Any]:
        backend = self._activate_backend()
        sample: dict[str, Any] = {
            "id": uuid.uuid4().hex,
            "name": name,
            "kind": backend,
            "created_at": datetime.now(timezone.utc).isoformat(),
        }
        if backend == "insightface":
            sample["vector"] = self._insight_vector(image).round(7).tolist()
        elif backend == "opencv_face":
            vector = self._face_vector(image, min_neighbors=3)
            if vector is None:
                raise ValueError("主人照片中未检测到清晰正面人脸；请换一张光线充足、无遮挡的照片")
            sample["vector"] = vector.round(7).tolist()
        else:
            descriptors = self._orb_descriptors(image)
            if descriptors is None:
                raise ValueError("照片纹理不足，无法建立主人特征；请上传更清晰、正面的人像照片")
            sample["descriptors"] = base64.b64encode(descriptors.tobytes()).decode("ascii")
            sample["count"] = int(len(descriptors))
        return sample

    def register(self, name: str, image: np.ndarray) -> dict[str, Any]:
        clean_name = " ".join(name.split())[:60] or "主人"
        sample = self._new_sample(clean_name, image)
        with self._lock:
            if len(self._samples) >= MAX_OWNER_SAMPLES:
                raise ValueError(f"最多保存 {MAX_OWNER_SAMPLES} 张主人特征，请先清空后重新上传")
            self._samples.append(sample)
            self._samples = self._samples[-MAX_OWNER_SAMPLES:]
            self._save_locked()
        return {
            "ok": True,
            "name": clean_name,
            "backend": sample["kind"],
            "samples": len(self._samples),
        }

    def clear(self) -> dict[str, Any]:
        with self._lock:
            self._samples = []
            self._save_locked()
        return {"ok": True, "samples": 0}

    def status(self) -> dict[str, Any]:
        backend = self._activate_backend()
        with self._lock:
            compatible = [sample for sample in self._samples if sample.get("kind") == backend]
            names = sorted({str(sample.get("name", "主人")) for sample in compatible})
            incompatible = len(self._samples) - len(compatible)
        return {
            "available": True,
            "backend": backend,
            "insightface_installed": FaceAnalysis is not None,
            "samples": len(compatible),
            "incompatible_samples": incompatible,
            "names": names,
            "threshold": self._threshold(backend),
            "privacy": "只在本机保存特征向量或 ORB 描述子，不保存原始照片。",
        }

    @staticmethod
    def _threshold(backend: str) -> float:
        configured = os.getenv("OWNER_MATCH_THRESHOLD")
        if configured:
            try:
                return max(0.05, min(0.99, float(configured)))
            except ValueError:
                pass
        if backend == "insightface":
            return 0.42
        if backend == "opencv_face":
            return 0.62
        return 0.28

    @staticmethod
    def _decode_orbs(sample: dict[str, Any]) -> np.ndarray | None:
        try:
            raw = base64.b64decode(str(sample["descriptors"]), validate=True)
            count = int(sample.get("count", 0))
            if count <= 0 or len(raw) != count * 32:
                return None
            return np.frombuffer(raw, dtype=np.uint8).reshape(count, 32)
        except (KeyError, ValueError):
            return None

    def _orb_similarity(self, first: np.ndarray, second: np.ndarray) -> float:
        if len(first) < 2 or len(second) < 2:
            return 0.0
        matches = self._matcher.knnMatch(first, second, k=2)
        good = 0
        for pair in matches:
            if len(pair) == 2 and pair[0].distance < 0.75 * pair[1].distance and pair[0].distance < 68:
                good += 1
        return good / max(1, min(len(first), len(second)))

    def _match_insight(self, image: np.ndarray) -> tuple[dict[str, Any] | None, float]:
        if self._insight_app is None:
            return None, 0.0
        faces = self._insight_app.get(image)
        best_sample: dict[str, Any] | None = None
        best_similarity = 0.0
        with self._lock:
            samples = [sample for sample in self._samples if sample.get("kind") == "insightface"]
        for face in faces:
            vector = getattr(face, "normed_embedding", None)
            if vector is None:
                vector = face.embedding
            vector = _normalize(vector)
            for sample in samples:
                reference = _normalize(np.asarray(sample.get("vector", []), dtype=np.float32))
                if reference.size == 0 or reference.shape != vector.shape:
                    continue
                similarity = float(np.dot(vector, reference))
                if similarity > best_similarity:
                    best_similarity = similarity
                    best_sample = sample
        return best_sample, best_similarity

    def _crop_person(self, image: np.ndarray, box: list[float]) -> np.ndarray | None:
        height, width = image.shape[:2]
        left, top, right, bottom = box
        margin_x = (right - left) * 0.08
        margin_y = (bottom - top) * 0.05
        x1 = max(0, int((left - margin_x) * width))
        y1 = max(0, int((top - margin_y) * height))
        x2 = min(width, int((right + margin_x) * width))
        y2 = min(height, int((bottom + margin_y) * height))
        if x2 - x1 < 24 or y2 - y1 < 24:
            return None
        return image[y1:y2, x1:x2]

    def _match_orb(self, image: np.ndarray, person_boxes: list[list[float]]) -> tuple[dict[str, Any] | None, float]:
        with self._lock:
            samples = [
                (sample, descriptors)
                for sample in self._samples
                if sample.get("kind") == "orb"
                for descriptors in [self._decode_orbs(sample)]
                if descriptors is not None
            ]
        best_sample: dict[str, Any] | None = None
        best_similarity = 0.0
        for box in person_boxes:
            crop = self._crop_person(image, box)
            if crop is None:
                continue
            descriptors = self._orb_descriptors(crop)
            if descriptors is None:
                continue
            for sample, reference in samples:
                similarity = self._orb_similarity(descriptors, reference)
                if similarity > best_similarity:
                    best_similarity = similarity
                    best_sample = sample
        return best_sample, best_similarity

    def match(self, image: np.ndarray, person_boxes: list[list[float]]) -> dict[str, Any]:
        backend = self._activate_backend()
        face_box: list[float] | None = None
        if backend == "insightface":
            sample, similarity = self._match_insight(image)
        elif backend == "opencv_face":
            sample, similarity, face_box = self._match_opencv_face(image, person_boxes)
        else:
            sample, similarity = self._match_orb(image, person_boxes)
        threshold = self._threshold(backend)
        matched = sample is not None and similarity >= threshold
        name = str(sample.get("name", "主人")) if sample else ""
        registered = self.status()["samples"]
        detected = face_box is not None or bool(person_boxes) or sample is not None
        if matched and face_box is None and person_boxes:
            face_box = person_boxes[0]
        return {
            "matched": matched,
            "name": name if matched else "",
            "similarity": round(similarity, 4),
            "threshold": threshold,
            "backend": backend,
            "registered": registered,
            "detected": detected,
            "reason": "owner_matched" if matched else ("face_not_matched" if detected else "face_not_found") if registered else "owner_not_registered",
            "box": face_box if matched else None,
            "message": f"{name or '主人'}，您好，欢迎回来！" if matched else "",
        }

    def unmatched(self, reason: str) -> dict[str, Any]:
        status = self.status()
        return {
            "matched": False,
            "name": "",
            "similarity": 0,
            "threshold": status["threshold"],
            "backend": status["backend"],
            "registered": status["samples"],
            "detected": False,
            "reason": reason,
            "message": "",
        }


def create_app(catalog: ExperimentYOLOCatalog, owners: OwnerRegistry | None = None) -> Flask:
    app = Flask(__name__)
    app.config["MAX_CONTENT_LENGTH"] = MAX_FRAME_SIZE
    owner_registry = owners or OwnerRegistry(DEFAULT_OWNER_DIR)

    @app.errorhandler(413)
    def frame_too_large(_error: Any) -> Any:
        return jsonify({"error": "请求图片过大"}), 413

    @app.get("/healthz")
    def healthz() -> Any:
        return jsonify({"ok": True, "engine": "cpu"})

    @app.get("/api/inference")
    @app.get("/api/status")
    def status() -> Any:
        payload = catalog.status()
        payload["owner_recognition"] = owner_registry.status()
        return jsonify(payload)

    @app.get("/api/models")
    def models() -> Any:
        payload = catalog.status()
        return jsonify(
            {
                "model": payload["selected_model"],
                "models": payload["models"],
                "targets": payload["targets"],
                "person_model": payload["person_model"],
            }
        )

    @app.post("/api/models/<model_id>")
    def select_model(model_id: str) -> Any:
        try:
            spec = catalog.select(model_id)
        except ValueError as error:
            return jsonify({"error": str(error)}), 404
        return jsonify({"ok": True, "model": spec.id, "name": spec.name})

    @app.get("/api/owners")
    def owner_status() -> Any:
        return jsonify(owner_registry.status())

    @app.post("/api/owners")
    def register_owner() -> Any:
        payload = request.stream.read(MAX_FRAME_SIZE + 1)
        if not payload:
            return jsonify({"error": "主人照片为空"}), 400
        if len(payload) > MAX_FRAME_SIZE:
            return jsonify({"error": "主人照片过大"}), 413
        image = decode_image(payload)
        if image is None:
            return jsonify({"error": "无法解码主人照片"}), 400
        name = request.args.get("name", "主人")
        try:
            result = owner_registry.register(name, image)
        except ValueError as error:
            print(f"[OWNER] registration rejected: {error}", flush=True)
            return jsonify({"error": str(error)}), 400
        except Exception as error:
            print(f"[OWNER] registration failed: {type(error).__name__}: {error}", flush=True)
            traceback.print_exc()
            return jsonify({"error": f"主人特征建立失败: {type(error).__name__}: {error}"}), 500
        print(f"[OWNER] registered backend={result['backend']} samples={result['samples']}", flush=True)
        return jsonify(result), 201

    @app.delete("/api/owners")
    def clear_owners() -> Any:
        return jsonify(owner_registry.clear())

    @app.post("/api/owners/match")
    def match_owner_frame() -> Any:
        payload = request.stream.read(MAX_FRAME_SIZE + 1)
        if not payload:
            return jsonify({"error": "家人识别帧为空"}), 400
        if len(payload) > MAX_FRAME_SIZE:
            return jsonify({"error": "家人识别帧过大"}), 413
        image = decode_image(payload)
        if image is None:
            return jsonify({"error": "无法解码家人识别帧"}), 400
        if owner_registry.status()["samples"] == 0:
            return jsonify(owner_registry.unmatched("owner_not_registered"))
        started = time.perf_counter()
        result = owner_registry.match(image, [])
        result["inference_ms"] = round((time.perf_counter() - started) * 1000.0, 1)
        return jsonify(result)

    @app.post("/api/detect")
    def detect() -> Any:
        target = request.args.get("target", "all").strip().lower()
        if target not in TARGETS:
            return jsonify({"error": f"不支持的检测对象: {target}"}), 400
        owner_enabled = request.args.get("owner", "").strip().lower() in {"1", "true", "on", "yes"}
        payload = request.stream.read(MAX_FRAME_SIZE + 1)
        if not payload:
            return jsonify({"error": "推理帧为空"}), 400
        if len(payload) > MAX_FRAME_SIZE:
            return jsonify({"error": "推理帧过大"}), 413
        image = decode_image(payload)
        if image is None:
            return jsonify({"error": "无法解码图片推理帧"}), 400
        try:
            confidence = float(request.args.get("confidence", "0.4"))
        except (TypeError, ValueError):
            return jsonify({"error": "置信度格式不正确"}), 400
        confidence = max(0.1, min(0.95, confidence))

        owner_ready = False
        owner_backend = ""
        if owner_enabled:
            owner_status = owner_registry.status()
            owner_ready = owner_status["samples"] > 0
            owner_backend = str(owner_status["backend"])
        direct_face_owner = owner_ready and owner_backend in {"opencv_face", "insightface"}

        person_result = None
        owner_inference_ms = 0.0
        owner_error = ""
        try:
            if target == "person":
                spec, result, elapsed_ms = catalog.predict_person(image, confidence)
                person_result = result
            else:
                model_id = catalog.selected_id()
                if request.args.get("model"):
                    try:
                        model_id = catalog.select(request.args["model"]).id
                    except ValueError as error:
                        return jsonify({"error": str(error)}), 404
                spec, result, elapsed_ms = catalog.predict(model_id, image, confidence)
                if owner_enabled and owner_ready and not direct_face_owner:
                    try:
                        _, person_result, owner_inference_ms = catalog.predict_person(image, confidence)
                    except Exception as error:
                        owner_error = f"{type(error).__name__}: {error}"
        except FileNotFoundError as error:
            return jsonify({"error": str(error)}), 503
        except ValueError as error:
            return jsonify({"error": str(error)}), 400
        except Exception as error:
            return jsonify({"error": f"CPU 推理失败: {type(error).__name__}: {error}"}), 500

        height, width = image.shape[:2]
        detections = normalized_detections(result, width, height)
        if target not in ("all", "person"):
            detections = [item for item in detections if str(item.get("label", "")).lower() == target]
        elif target == "person":
            detections = [item for item in detections if str(item.get("label", "")).lower() == "person"]

        person_detections: list[dict[str, Any]] = []
        if target == "person":
            person_detections = detections
        elif owner_enabled and person_result is not None:
            person_detections = [
                item
                for item in normalized_detections(person_result, width, height)
                if str(item.get("label", "")).lower() == "person"
            ]

        owner_result = None
        owner_face_count = 0
        if owner_enabled:
            if not owner_ready:
                owner_result = owner_registry.unmatched("owner_not_registered")
            elif owner_error:
                owner_result = owner_registry.unmatched("person_detection_failed")
                owner_result["error"] = owner_error
            elif direct_face_owner:
                owner_started = time.perf_counter()
                owner_result = owner_registry.match(image, [])
                owner_inference_ms = (time.perf_counter() - owner_started) * 1000.0
                owner_face_count = 1 if owner_result.get("detected") else 0
            elif not person_detections:
                owner_result = owner_registry.unmatched("no_person")
            else:
                person_boxes = [
                    [item["left"], item["top"], item["right"], item["bottom"]]
                    for item in person_detections
                ]
                owner_result = owner_registry.match(image, person_boxes)
                owner_face_count = 1 if owner_result.get("detected") else 0

        return jsonify(
            {
                "engine": "cpu",
                "backend": "PyTorch CPU · Ultralytics YOLO",
                "model": spec.id,
                "model_file": spec.filename,
                "target": target,
                "inference_ms": round(elapsed_ms, 1),
                "owner_enabled": owner_enabled,
                "owner_person_count": owner_face_count if direct_face_owner else len(person_detections),
                "owner_inference_ms": round(owner_inference_ms, 1),
                "image": {"width": width, "height": height},
                "detections": detections,
                "owner": owner_result,
            }
        )

    return app


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="FarmHome experiment YOLO CPU node")
    parser.add_argument(
        "--host",
        default=os.getenv("CPU_INFERENCE_HOST", "127.0.0.1"),
        help="监听地址，默认仅本机访问",
    )
    parser.add_argument(
        "--port",
        type=int,
        default=int(os.getenv("CPU_INFERENCE_PORT", "8090")),
        help="监听端口",
    )
    parser.add_argument(
        "--model-dir",
        type=Path,
        default=Path(os.getenv("YOLO_MODEL_DIR", str(DEFAULT_MODEL_DIR))),
    )
    parser.add_argument(
        "--person-model",
        type=Path,
        default=Path(os.getenv("PERSON_MODEL_PATH", str(DEFAULT_PERSON_MODEL))),
    )
    parser.add_argument(
        "--owner-dir",
        type=Path,
        default=Path(os.getenv("OWNER_STATE_DIR", str(DEFAULT_OWNER_DIR))),
    )
    parser.add_argument(
        "--owner-backend",
        choices=("auto", "insightface", "opencv_face", "orb"),
        default=os.getenv("OWNER_BACKEND", "auto"),
    )
    parser.add_argument(
        "--model",
        default=os.getenv("YOLO_MODEL_ID", "yolo8"),
        choices=tuple(spec.id for spec in MODEL_SPECS),
    )
    parser.add_argument(
        "--input-size",
        type=int,
        default=int(os.getenv("YOLO_INPUT_SIZE", "640")),
    )
    return parser.parse_args()


def main() -> None:
    args = parse_args()
    catalog = ExperimentYOLOCatalog(args.model_dir, args.model, args.input_size, args.person_model)
    owners = OwnerRegistry(args.owner_dir, args.owner_backend)
    app = create_app(catalog, owners)
    print(
        f"[INFO] CPU YOLO node http://{args.host}:{args.port} "
        f"model={args.model} input={args.input_size} owner={owners.status()['backend']}",
        flush=True,
    )
    app.run(host=args.host, port=args.port, debug=False, threaded=True)


if __name__ == "__main__":
    main()
