from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace

import cv2
import numpy as np

sys.path.insert(0, str(Path(__file__).resolve().parent))
from cpu_inference_server import MODEL_SPECS, PERSON_SPEC, OwnerRegistry, create_app  # noqa: E402


class FakeTensor:
    def __init__(self, values):
        self.values = values

    def cpu(self):
        return self

    def tolist(self):
        return self.values


class FakeBoxes:
    def __init__(self, boxes):
        self.xyxy = FakeTensor([item[0] for item in boxes])
        self.conf = FakeTensor([item[1] for item in boxes])
        self.cls = FakeTensor([item[2] for item in boxes])


class FakeCatalog:
    def __init__(self) -> None:
        self.selected = "yolo8"
        self.last_model = ""
        self.last_target = ""
        self.last_confidence = 0.0

    def status(self) -> dict:
        return {
            "engine": "cpu",
            "available": True,
            "selected_model": self.selected,
            "model": self.selected,
            "models": [
                {"id": spec.id, "name": spec.name, "file": spec.filename}
                for spec in MODEL_SPECS
            ],
            "targets": ["all", "chicken", "duck", "pig", "cow", "horse", "person"],
            "person_model": {"id": "person", "available": True},
        }

    def selected_id(self) -> str:
        return self.selected

    def select(self, model_id: str):
        if model_id not in {spec.id for spec in MODEL_SPECS}:
            raise ValueError(f"模型不存在: {model_id}")
        self.selected = model_id
        return next(spec for spec in MODEL_SPECS if spec.id == model_id)

    def predict(self, model_id: str, image: np.ndarray, confidence: float):
        self.last_model = model_id
        self.last_confidence = confidence
        boxes = FakeBoxes(
            [
                ([5, 10, 40, 90], 0.81, 4),
                ([10, 20, 60, 100], 0.72, 0),
            ]
        )
        result = SimpleNamespace(boxes=boxes, names={0: "chicken", 4: "horse"})
        return next(spec for spec in MODEL_SPECS if spec.id == model_id), result, 12.5

    def predict_person(self, image: np.ndarray, confidence: float):
        self.last_target = "person"
        self.last_confidence = confidence
        boxes = FakeBoxes([([3, 4, 45, 100], 0.93, 0)])
        result = SimpleNamespace(boxes=boxes, names={0: "person"})
        return PERSON_SPEC, result, 18.5


class FakeOwners:
    def __init__(self) -> None:
        self.registered_name = ""
        self.samples = 0
        self.backend = "orb"
        self.cleared = False

    def status(self) -> dict:
        return {
            "available": True,
            "backend": self.backend,
            "samples": self.samples,
            "names": [self.registered_name] if self.registered_name else [],
        }

    def register(self, name: str, image: np.ndarray) -> dict:
        self.registered_name = name
        self.samples += 1
        return {"ok": True, "name": name, "backend": "orb", "samples": self.samples}

    def clear(self) -> dict:
        self.cleared = True
        self.registered_name = ""
        self.samples = 0
        return {"ok": True, "samples": 0}

    def match(self, image: np.ndarray, person_boxes: list[list[float]]) -> dict:
        return {
            "matched": True,
            "name": "主人",
            "similarity": 0.76,
            "threshold": 0.28,
            "backend": self.backend,
            "detected": True,
            "box": [0.05, 0.08, 0.55, 0.9],
            "message": "主人，您好，欢迎回来！",
        }

    def unmatched(self, reason: str) -> dict:
        return {
            "matched": False,
            "name": "",
            "similarity": 0,
            "threshold": 0.28,
            "backend": self.backend,
            "registered": self.samples,
            "reason": reason,
            "message": "",
        }


class CPUNodeAPITests(unittest.TestCase):
    def setUp(self) -> None:
        self.catalog = FakeCatalog()
        self.owners = FakeOwners()
        self.client = create_app(self.catalog, self.owners).test_client()
        image = np.zeros((120, 80, 3), dtype=np.uint8)
        cv2.circle(image, (40, 45), 24, (180, 220, 240), -1)
        cv2.rectangle(image, (18, 68), (62, 118), (30, 90, 150), -1)
        cv2.putText(image, "OWNER", (5, 22), cv2.FONT_HERSHEY_SIMPLEX, 0.5, (255, 255, 255), 1)
        ok, encoded = cv2.imencode(".jpg", image)
        self.assert_jpeg = ok
        self.jpeg = encoded.tobytes()

    def test_status_lists_three_models_and_person_target(self) -> None:
        response = self.client.get("/api/inference")
        self.assertEqual(response.status_code, 200)
        payload = response.get_json()
        self.assertEqual(payload["engine"], "cpu")
        self.assertEqual(payload["selected_model"], "yolo8")
        self.assertEqual([item["id"] for item in payload["models"]], ["yolo26", "yolo8", "yolo5"])
        self.assertIn("person", payload["targets"])
        self.assertEqual(payload["owner_recognition"]["backend"], "orb")

    def test_detect_filters_selected_animal_target(self) -> None:
        self.assertTrue(self.assert_jpeg)
        response = self.client.post(
            "/api/detect?confidence=0.35&model=yolo5&target=horse",
            data=self.jpeg,
            content_type="image/jpeg",
        )
        self.assertEqual(response.status_code, 200)
        payload = response.get_json()
        self.assertEqual(payload["model"], "yolo5")
        self.assertEqual(payload["target"], "horse")
        self.assertEqual([item["label"] for item in payload["detections"]], ["horse"])
        self.assertEqual(self.catalog.last_model, "yolo5")

    def test_person_target_uses_person_model_and_owner_match(self) -> None:
        self.owners.registered_name = "主人"
        self.owners.samples = 1
        response = self.client.post(
            "/api/detect?target=person&confidence=0.4&owner=1",
            data=self.jpeg,
            content_type="image/jpeg",
        )
        self.assertEqual(response.status_code, 200)
        payload = response.get_json()
        self.assertEqual(payload["model"], "person")
        self.assertEqual(payload["target"], "person")
        self.assertEqual(payload["detections"][0]["label"], "person")
        self.assertTrue(payload["owner"]["matched"])
        self.assertIn("您好", payload["owner"]["message"])

    def test_owner_recognition_is_independent_from_animal_target(self) -> None:
        self.owners.registered_name = "主人"
        self.owners.samples = 1
        self.owners.backend = "opencv_face"
        response = self.client.post(
            "/api/detect?target=horse&confidence=0.4&owner=1",
            data=self.jpeg,
            content_type="image/jpeg",
        )
        self.assertEqual(response.status_code, 200)
        payload = response.get_json()
        self.assertEqual(payload["target"], "horse")
        self.assertEqual([item["label"] for item in payload["detections"]], ["horse"])
        self.assertTrue(payload["owner_enabled"])
        self.assertEqual(payload["owner_person_count"], 1)
        self.assertTrue(payload["owner"]["matched"])
        self.assertEqual(payload["owner"]["box"], [0.05, 0.08, 0.55, 0.9])
        self.assertEqual(self.catalog.last_target, "")

    def test_owner_photo_upload_status_and_clear(self) -> None:
        for expected in (1, 2):
            response = self.client.post(
                "/api/owners?name=Yuoek",
                data=self.jpeg,
                content_type="image/jpeg",
            )
            self.assertEqual(response.status_code, 201)
            self.assertEqual(response.get_json()["backend"], "orb")
            self.assertEqual(response.get_json()["samples"], expected)
        status = self.client.get("/api/owners").get_json()
        self.assertEqual(status["names"], ["Yuoek"])
        self.assertEqual(status["samples"], 2)
        clear = self.client.delete("/api/owners")
        self.assertEqual(clear.status_code, 200)
        self.assertTrue(self.owners.cleared)

    def test_invalid_model_and_empty_frame_are_rejected(self) -> None:
        response = self.client.post(
            "/api/detect?model=unknown",
            data=self.jpeg,
            content_type="image/jpeg",
        )
        self.assertEqual(response.status_code, 404)
        response = self.client.post("/api/detect", data=b"", content_type="image/jpeg")
        self.assertEqual(response.status_code, 400)


class OwnerRegistryFallbackTests(unittest.TestCase):
    def test_orb_template_persists_and_matches_same_image(self) -> None:
        rng = np.random.default_rng(2026)
        image = rng.integers(0, 256, size=(240, 320, 3), dtype=np.uint8)
        cv2.putText(image, "FARMHOME OWNER TEST", (12, 36), cv2.FONT_HERSHEY_SIMPLEX, 0.8, (255, 255, 255), 2)
        with tempfile.TemporaryDirectory() as directory:
            registry = OwnerRegistry(Path(directory), backend="orb")
            result = registry.register("主人", image)
            self.assertEqual(result["backend"], "orb")
            status = registry.status()
            self.assertEqual(status["samples"], 1)
            match = registry.match(image, [[0.0, 0.0, 1.0, 1.0]])
            self.assertTrue(match["matched"])
            saved = json.loads((Path(directory) / "owners.json").read_text(encoding="utf-8"))
            self.assertNotIn("image", saved["samples"][0])


if __name__ == "__main__":
    unittest.main()
