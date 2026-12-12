(function () {
  "use strict";

  const {
    AlarmCenter,
    attachStream,
    bindAlarmControls,
    cameraAPI,
    fetchJSON,
    formatDate,
    formatDuration,
    formatPeople,
    getLanguage,
    getNews,
    getSelectedCameraID,
    rewriteCameraSnapshots,
    setLoading,
    setSelectedCameraID,
    setStreamSource,
    showToast,
    startClock,
    t,
  } = window.FarmApp;

  const alarm = new AlarmCenter("farm-monitor");
  const viewer = document.getElementById("viewer");
  const stream = document.getElementById("stream");
  const detectionOverlay = document.getElementById("detectionOverlay");
  const inferenceFrameCanvas = document.createElement("canvas");
  const zoomRange = document.getElementById("zoomRange");
  const zoomValue = document.getElementById("zoomValue");
  const settingsForm = document.getElementById("settingsForm");
  const saveButton = document.getElementById("saveSettings");
  const saveState = document.getElementById("saveState");
  const errorBanner = document.getElementById("errorBanner");
  const monitorSubtitle = document.getElementById("monitorSubtitle");
  const liveDataCard = document.getElementById("liveDataCard");
  const settingsCard = document.getElementById("settingsCard");
  const alarmSettingsCard = document.getElementById("alarmSettingsCard");
  const directModeCard = document.getElementById("directModeCard");
  const rosTopicCard = document.getElementById("rosTopicCard");
  const rosTopicSelect = document.getElementById("rosTopicSelect");
  const rosTopicStatus = document.getElementById("rosTopicStatus");
  const applyROSTopicButton = document.getElementById("applyROSTopic");
  const refreshROSTopicsButton = document.getElementById("refreshROSTopics");
  const detectionTarget = document.getElementById("detectionTarget");
  const ownerName = document.getElementById("ownerName");
  const ownerPhotoInput = document.getElementById("ownerPhotoInput");
  const uploadOwnerPhoto = document.querySelector(".owner-file-button");
  const clearOwnerPhotos = document.getElementById("clearOwnerPhotos");
  const ownerRecognitionStatus = document.getElementById("ownerRecognitionStatus");
  const ownerRecognitionEnabledInput = document.getElementById("ownerRecognitionEnabled");

  const view = {
    scale: 1,
    x: 0,
    y: 0,
    angle: 0,
    mirrored: false,
    fit: window.matchMedia("(max-width: 720px)").matches ? "cover" : "contain",
  };
  stream.dataset.fit = view.fit;
  let dragging = null;
  let failures = 0;
  let settingsLoaded = false;
  let lastStatus = null;
  let lastSaveState = { key: "monitor.notEdited", className: "save-state" };
  let selectedInferenceEngine = "none";
  let selectedInferenceModel = "";
  let selectedDetectionTarget = "all";
  let lastOwnerStatus = null;
  let lastOwnerGreetingAt = 0;
  let lastGreetedOwner = "";
  let lastOwnerMatch = null;
  let lastOwnerBox = null;
  let lastOwnerBoxUntil = 0;
  let ownerBoxTimer = null;
  let ownerRecognitionBusy = false;
  let ownerRecognitionAbort = null;
  let ownerRecognitionEnabled = localStorage.getItem("farm.owner_recognition_enabled") !== "false";
  let ownerUploadInProgress = false;
  let ownerUploadGeneration = 0;
  let inferenceGeneration = 0;
  let inferenceTimer = null;
  let inferenceBusy = false;
  let inferenceAbort = null;
  let inferencePausedUntil = 0;
  let inferenceFrames = 0;
  let inferenceStartedAt = 0;
  let inferenceLastErrorAt = 0;
  let lastDetections = [];
  let lastDetectionCount = 0;
  const cameraState = {
    items: [],
    activeId: "",
  };

  startClock(document.getElementById("currentClock"));
  attachStream(stream, document.getElementById("streamOffline"));
  bindAlarmControls(
    alarm,
    document.getElementById("soundToggle"),
    document.getElementById("notifyToggle"),
    document.getElementById("testAlarm")
  );

  function applyView() {
    const mirror = view.mirrored ? -1 : 1;
    const transform = [
      `translate(${view.x}px, ${view.y}px)`,
      `rotate(${view.angle}deg)`,
      `scale(${view.scale * mirror}, ${view.scale})`,
    ].join(" ");
    stream.style.transform = transform;
    if (detectionOverlay) detectionOverlay.style.transform = transform;
    zoomRange.value = String(Math.round(view.scale * 100));
    zoomValue.textContent = String(Math.round(view.scale * 100));
    drawDetectionBoxes(lastDetections);
  }

  function inferenceStorageKey() {
    return `farm.inference_engine.${cameraState.activeId || "default"}`;
  }

  function inferenceModelStorageKey(engine) {
    return `farm.inference_model.${engine}`;
  }

  function detectionTargetStorageKey() {
    return `farm.detection_target.${cameraState.activeId || "default"}`;
  }

  function targetLabel(target) {
    return t(`target.${target}`);
  }

  function ownerBackendLabel(status) {
    if (status?.backend === "insightface") return t("owner.insightface");
    if (status?.backend === "opencv_face") return t("owner.opencvFace");
    return t("owner.orb");
  }

  function renderOwnerStatus(status) {
    lastOwnerStatus = status;
    if (!ownerRecognitionStatus) return;
    ownerRecognitionStatus.classList.remove("is-error");
    if (!status) {
      ownerRecognitionStatus.textContent = t("owner.noCPU");
      return;
    }
    if (!Number(status.samples)) {
      ownerRecognitionStatus.textContent = Number(status.incompatible_samples)
        ? `${t("owner.reupload")} · ${ownerBackendLabel(status)}`
        : `${t("owner.none")} · ${ownerBackendLabel(status)}`;
    } else {
      ownerRecognitionStatus.textContent = t("owner.registered", {
        n: Number(status.samples) || 0,
        backend: ownerBackendLabel(status),
      });
    }
    if (clearOwnerPhotos) clearOwnerPhotos.disabled = !Number(status.samples);
    if (selectedInferenceEngine === "cpu") setOwnerUploadEnabled(true);
  }

  function setOwnerUploadEnabled(enabled) {
    if (uploadOwnerPhoto) {
      uploadOwnerPhoto.classList.toggle("is-disabled", !enabled);
      uploadOwnerPhoto.setAttribute("aria-disabled", String(!enabled));
    }
    if (ownerPhotoInput) ownerPhotoInput.disabled = !enabled;
  }

  function updateOwnerControls() {
    const cpuSelected = selectedInferenceEngine === "cpu";
    setOwnerUploadEnabled(cpuSelected);
    if (clearOwnerPhotos) clearOwnerPhotos.disabled = !cpuSelected || !Number(lastOwnerStatus?.samples);
    if (!lastOwnerStatus) {
      renderOwnerStatus(null);
    }
  }

  async function loadOwnerStatus(showErrors = false) {
    if (selectedInferenceEngine !== "cpu") {
      renderOwnerStatus(null);
      updateOwnerControls();
      return;
    }
    try {
      const status = await fetchJSON(
        `/api/inference/owners/${encodeURIComponent(selectedInferenceEngine)}`,
        { timeout: 10000 }
      );
      renderOwnerStatus(status);
    } catch (error) {
      renderOwnerStatus(null);
      ownerRecognitionStatus.textContent = `${t("owner.loading")} ${error.message}`;
      ownerRecognitionStatus.classList.add("is-error");
      if (showErrors) showToast(error.message, "error");
    }
  }

  function greetOwner(owner) {
    if (!owner?.matched) return;
    const now = Date.now();
    const name = String(owner.name || ownerName?.value || "").trim();
    if (name === lastGreetedOwner && now - lastOwnerGreetingAt < 60000) return;
    lastGreetedOwner = name;
    lastOwnerGreetingAt = now;
    const message = owner.message || t("owner.greeting", { name });
    showToast(message);
    if ("speechSynthesis" in window && typeof SpeechSynthesisUtterance === "function") {
      try {
        window.speechSynthesis.cancel();
        const utterance = new SpeechSynthesisUtterance(message);
        utterance.lang = getLanguage() === "en" ? "en-US" : "zh-CN";
        utterance.rate = 1.08;
        utterance.pitch = 1;
        window.speechSynthesis.speak(utterance);
      } catch (_) {
        // Text toast remains available when speech synthesis is blocked.
      }
    }
  }

  function updateOwnerIdentity(payload) {
    const owner = payload?.owner;
    const statusOwner = document.getElementById("statusOwner");
    if (!statusOwner) return null;
    if (!payload?.owner_enabled) {
      lastOwnerMatch = null;
      statusOwner.textContent = t("owner.disabledStatus");
      return null;
    }
    if (owner?.matched) {
      lastOwnerMatch = { ...owner, ownerConfirmed: true };
      statusOwner.textContent = t("owner.recognized", { name: owner.name || ownerName?.value || "" });
      greetOwner(owner);
      return lastOwnerMatch;
    }
    lastOwnerMatch = owner || null;
    if (Number(owner?.registered) === 0) {
      statusOwner.textContent = t("owner.notRegistered");
    } else if (!owner?.detected || owner?.reason === "no_person" || owner?.reason === "face_not_found") {
      statusOwner.textContent = t("owner.waitingEntry");
    } else {
      statusOwner.textContent = t("owner.unknown");
    }
    return null;
  }

  async function normalizeOwnerPhoto(file) {
    if (file.type && !file.type.startsWith("image/")) {
      throw new Error(t("owner.photoHelp"));
    }
    let source;
    let objectURL = "";
    if (typeof createImageBitmap === "function") {
      try {
        source = await createImageBitmap(file, { imageOrientation: "from-image" });
      } catch (_) {
        source = null;
      }
    }
    if (!source && typeof Image === "function") {
      objectURL = URL.createObjectURL(file);
      source = await new Promise((resolve, reject) => {
        const image = new Image();
        image.onload = () => resolve(image);
        image.onerror = () => reject(new Error(t("owner.photoHelp")));
        image.src = objectURL;
      });
    }
    if (!source) throw new Error(t("owner.photoHelp"));
    const sourceWidth = source.width || source.naturalWidth;
    const sourceHeight = source.height || source.naturalHeight;
    if (!sourceWidth || !sourceHeight) throw new Error(t("owner.photoHelp"));
    const scale = Math.min(1, 1600 / Math.max(sourceWidth, sourceHeight));
    const canvas = document.createElement("canvas");
    canvas.width = Math.max(1, Math.round(sourceWidth * scale));
    canvas.height = Math.max(1, Math.round(sourceHeight * scale));
    const context = canvas.getContext("2d");
    if (!context) throw new Error(t("owner.photoHelp"));
    context.drawImage(source, 0, 0, canvas.width, canvas.height);
    const blob = await new Promise((resolve) => canvas.toBlob(resolve, "image/jpeg", 0.9));
    if (source.close) source.close();
    if (objectURL) URL.revokeObjectURL(objectURL);
    if (!blob) throw new Error(t("owner.photoHelp"));
    return blob;
  }

  async function uploadOwnerPhotoFile(file) {
    if (!file || selectedInferenceEngine !== "cpu") {
      showToast(t("owner.noCPU"), "error");
      return;
    }
    if (ownerUploadInProgress) {
      showToast(t("owner.uploading"), "error");
      return;
    }
    ownerUploadInProgress = true;
    const uploadGeneration = ++ownerUploadGeneration;
    if (file.size > 32 * 1024 * 1024) {
      showToast(t("owner.uploadFailed", { detail: "32 MB" }), "error");
      return;
    }
    pauseInferenceForOwnerUpload();
    setOwnerUploadEnabled(false);
    ownerRecognitionStatus.textContent = t("owner.uploading");
    ownerRecognitionStatus.classList.remove("is-error");
    try {
      const name = String(ownerName?.value || "").trim() || "主人";
      const photo = await normalizeOwnerPhoto(file);
      if (photo.size > 16 * 1024 * 1024) {
        throw new Error("16 MB");
      }
      const response = await fetch(
        `/api/inference/owners/${encodeURIComponent(selectedInferenceEngine)}?name=${encodeURIComponent(name)}`,
        {
          method: "POST",
          credentials: "same-origin",
          headers: {
            "Content-Type": "image/jpeg",
            "Cache-Control": "no-store",
          },
          body: photo,
        }
      );
      let payload = null;
      try { payload = await response.json(); } catch (_) {}
      if (!response.ok) throw new Error(payload?.error || response.statusText);
      showToast(t("owner.uploadSuccess"));
      await loadOwnerStatus();
    } catch (error) {
      ownerRecognitionStatus.textContent = t("owner.uploadFailed", { detail: error.message });
      ownerRecognitionStatus.classList.add("is-error");
      showToast(ownerRecognitionStatus.textContent, "error");
    } finally {
      ownerUploadInProgress = false;
      setOwnerUploadEnabled(true);
      if (ownerPhotoInput) ownerPhotoInput.value = "";
      setTimeout(() => {
        if (ownerUploadGeneration === uploadGeneration && !ownerUploadInProgress) {
          restartInference();
        }
      }, 2000);
    }
  }

  async function clearOwnerSamples() {
    if (ownerUploadInProgress) {
      showToast(t("owner.uploading"), "error");
      return;
    }
    if (selectedInferenceEngine !== "cpu" || !window.confirm(t("owner.clearConfirm"))) return;
    clearOwnerPhotos.disabled = true;
    ownerRecognitionStatus.textContent = t("owner.clearing");
    try {
      const response = await fetch(
        `/api/inference/owners/${encodeURIComponent(selectedInferenceEngine)}`,
        { method: "DELETE", credentials: "same-origin" }
      );
      let payload = null;
      try { payload = await response.json(); } catch (_) {}
      if (!response.ok) throw new Error(payload?.error || response.statusText);
      showToast(t("owner.clearSuccess"));
      lastOwnerStatus = null;
      await loadOwnerStatus();
    } catch (error) {
      ownerRecognitionStatus.textContent = t("owner.uploadFailed", { detail: error.message });
      ownerRecognitionStatus.classList.add("is-error");
    } finally {
      updateOwnerControls();
    }
  }

  function clearDetectionOverlay() {
    lastDetections = [];
    lastDetectionCount = 0;
    lastOwnerMatch = null;
    lastOwnerBox = null;
    lastOwnerBoxUntil = 0;
    clearTimeout(ownerBoxTimer);
    ownerBoxTimer = null;
    if (detectionOverlay) {
      const context = detectionOverlay.getContext("2d");
      context?.clearRect(0, 0, detectionOverlay.width, detectionOverlay.height);
    }
  }

  function drawDetectionBoxes(detections = []) {
    if (!detectionOverlay) return;
    const allDetections = Array.isArray(detections) ? [...detections] : [];
    if (lastOwnerBox && Date.now() < lastOwnerBoxUntil) {
      allDetections.push(lastOwnerBox);
    }
    const width = Math.max(1, Math.round(viewer.clientWidth));
    const height = Math.max(1, Math.round(viewer.clientHeight));
    if (detectionOverlay.width !== width || detectionOverlay.height !== height) {
      detectionOverlay.width = width;
      detectionOverlay.height = height;
    }
    const context = detectionOverlay.getContext("2d");
    if (!context) return;
    context.clearRect(0, 0, width, height);
    if (!stream.naturalWidth || !stream.naturalHeight) return;

    const imageAspect = stream.naturalWidth / stream.naturalHeight;
    const viewAspect = width / height;
    let drawWidth;
    let drawHeight;
    if (view.fit === "cover") {
      if (imageAspect > viewAspect) {
        drawHeight = height;
        drawWidth = drawHeight * imageAspect;
      } else {
        drawWidth = width;
        drawHeight = drawWidth / imageAspect;
      }
    } else if (imageAspect > viewAspect) {
      drawWidth = width;
      drawHeight = drawWidth / imageAspect;
    } else {
      drawHeight = height;
      drawWidth = drawHeight * imageAspect;
    }
    const offsetX = (width - drawWidth) / 2;
    const offsetY = (height - drawHeight) / 2;
    context.lineWidth = Math.max(2, width / 520);
    context.font = "700 12px ui-sans-serif, sans-serif";
    context.textBaseline = "top";

    allDetections.forEach((item) => {
      const left = Number(item.left ?? item.x1);
      const top = Number(item.top ?? item.y1);
      const right = Number(item.right ?? item.x2);
      const bottom = Number(item.bottom ?? item.y2);
      if (![left, top, right, bottom].every(Number.isFinite)) return;
      const x = offsetX + Math.min(left, right) * drawWidth;
      const y = offsetY + Math.min(top, bottom) * drawHeight;
      const boxWidth = Math.max(2, Math.abs(right - left) * drawWidth);
      const boxHeight = Math.max(2, Math.abs(bottom - top) * drawHeight);
      const isOwner = item.owner === true;
      const isPerson = String(item.label || "").toLowerCase().includes("person") ||
        Number(item.class_id) === 0;
      const color = isOwner ? (item.ownerConfirmed ? "#63e6a7" : "#f0bd67") : (isPerson ? "#b8df86" : "#f0bd67");
      context.strokeStyle = color;
      context.fillStyle = color;
      context.strokeRect(x, y, boxWidth, boxHeight);
      const ownerLabel = item.ownerConfirmed ? t("owner.family") : t("owner.recognizing");
      const label = `${isOwner ? ownerLabel : (item.label || t("inference.person"))} ${Math.round((Number(item.confidence) || 0) * 100)}%`;
      const labelWidth = context.measureText(label).width + 10;
      context.fillRect(x, Math.max(0, y - 18), labelWidth, 18);
      context.fillStyle = "#142018";
      context.fillText(label, x + 5, Math.max(0, y - 17));
    });
  }

  async function saveBrowserAlertSnapshot(detections, count) {
    if (!cameraState.activeId || !inferenceFrameCanvas.width || !inferenceFrameCanvas.height) return;
    const snapshot = document.createElement("canvas");
    snapshot.width = inferenceFrameCanvas.width;
    snapshot.height = inferenceFrameCanvas.height;
    const context = snapshot.getContext("2d");
    context.drawImage(inferenceFrameCanvas, 0, 0);
    context.lineWidth = Math.max(2, snapshot.width / 520);
    context.font = "700 14px ui-sans-serif, sans-serif";
    context.textBaseline = "top";
    detections.forEach((item) => {
      const left = Number(item.left ?? item.x1);
      const top = Number(item.top ?? item.y1);
      const right = Number(item.right ?? item.x2);
      const bottom = Number(item.bottom ?? item.y2);
      if (![left, top, right, bottom].every(Number.isFinite)) return;
      const x = Math.min(left, right) * snapshot.width;
      const y = Math.min(top, bottom) * snapshot.height;
      const boxWidth = Math.abs(right - left) * snapshot.width;
      const boxHeight = Math.abs(bottom - top) * snapshot.height;
      const isPerson = String(item.label || "").toLowerCase().includes("person") ||
        Number(item.class_id) === 0;
      const color = isPerson ? "#b8df86" : "#f0bd67";
      context.strokeStyle = color;
      context.fillStyle = color;
      context.strokeRect(x, y, boxWidth, boxHeight);
      const label = `${item.label || t("inference.person")} ${Math.round((Number(item.confidence) || 0) * 100)}%`;
      const labelWidth = context.measureText(label).width + 10;
      context.fillRect(x, Math.max(0, y - 20), labelWidth, 20);
      context.fillStyle = "#142018";
      context.fillText(label, x + 5, Math.max(0, y - 19));
    });
    const blob = await new Promise((resolve) => snapshot.toBlob(resolve, "image/jpeg", 0.82));
    if (!blob) throw new Error(t("monitor.inferenceEmptyFrame"));
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 10000);
    try {
      const response = await fetch(
        `${cameraAPI(cameraState.activeId, "alert")}?count=${count}&engine=${encodeURIComponent(selectedInferenceEngine)}`,
        {
          method: "POST",
          credentials: "same-origin",
          headers: { "Content-Type": "image/jpeg", "Cache-Control": "no-store" },
          body: blob,
          signal: controller.signal,
        }
      );
      if (!response.ok) {
        let detail = response.statusText;
        try {
          const failure = await response.json();
          detail = failure.error || failure.detail || detail;
        } catch (_) {
          // Keep the HTTP status when the response is not JSON.
        }
        throw new Error(detail);
      }
      showToast(t("monitor.alertSnapshotSaved"));
    } finally {
      clearTimeout(timeout);
    }
  }

  function applyOwnerBox(ownerMatch) {
    clearTimeout(ownerBoxTimer);
    ownerBoxTimer = null;
    if (ownerMatch?.matched && Array.isArray(ownerMatch.box) && ownerMatch.box.length === 4) {
      lastOwnerBox = {
        left: ownerMatch.box[0],
        top: ownerMatch.box[1],
        right: ownerMatch.box[2],
        bottom: ownerMatch.box[3],
        confidence: ownerMatch.similarity,
        label: t("owner.family"),
        owner: true,
        ownerConfirmed: true,
      };
      lastOwnerBoxUntil = Date.now() + 1500;
      ownerBoxTimer = setTimeout(() => {
        lastOwnerBox = null;
        lastOwnerBoxUntil = 0;
        drawDetectionBoxes(lastDetections);
      }, 1500);
    } else {
      lastOwnerBox = null;
      lastOwnerBoxUntil = 0;
    }
    drawDetectionBoxes(lastDetections);
  }

  async function recognizeOwnerFrame(blob, generation) {
    if (!ownerRecognitionEnabled || selectedInferenceEngine !== "cpu" || ownerRecognitionBusy) return;
    ownerRecognitionBusy = true;
    const controller = new AbortController();
    ownerRecognitionAbort = controller;
    const timeout = setTimeout(() => controller.abort(), 5000);
    try {
      const response = await fetch(
        `/api/inference/owners/${encodeURIComponent(selectedInferenceEngine)}/match`,
        {
          method: "POST",
          credentials: "same-origin",
          headers: { "Content-Type": "image/jpeg", "Cache-Control": "no-store" },
          body: blob,
          signal: controller.signal,
        }
      );
      if (!response.ok) {
        let detail = response.statusText;
        try {
          const failure = await response.json();
          detail = failure.error || failure.detail || detail;
        } catch (_) {}
        throw new Error(detail || response.statusText);
      }
      const owner = await response.json();
      if (generation !== inferenceGeneration) return;
      const ownerMatch = updateOwnerIdentity({ owner_enabled: true, owner });
      applyOwnerBox(ownerMatch);
    } catch (error) {
      if (error.name !== "AbortError") {
        document.getElementById("statusOwner").textContent = t("owner.unknown");
      }
    } finally {
      clearTimeout(timeout);
      if (ownerRecognitionAbort === controller) ownerRecognitionAbort = null;
      ownerRecognitionBusy = false;
    }
  }

  function updateInferenceRuntime(payload) {
    const detections = Array.isArray(payload?.detections) ? payload.detections : [];
    const persons = detections.length;
    lastDetections = detections;
    drawDetectionBoxes(lastDetections);
    inferenceFrames += 1;
    const elapsed = Math.max(1, Date.now() - inferenceStartedAt);
    const latency = Number(payload?.inference_ms) || 0;
    const engine = selectedInferenceEngine.toUpperCase();
    document.getElementById("statusPersons").textContent = String(persons);
    document.getElementById("statusTarget").textContent = targetLabel(payload?.target || selectedDetectionTarget);
    document.getElementById("statusAlert").textContent = t(
      persons > 0 ? "monitor.intrusion" : "monitor.allClear"
    );
    document.getElementById("statusAlert").classList.toggle("danger-text", persons > 0);
    document.getElementById("statusTime").textContent = new Date().toLocaleTimeString(getLanguage(), {
      hour12: false,
    });
    document.getElementById("statusFps").textContent = `${(inferenceFrames * 1000 / elapsed).toFixed(1)} FPS`;
    document.getElementById("statusLatency").textContent = latency ? `${latency.toFixed(0)} ms` : "-- ms";
    document.getElementById("statusFrames").textContent = String(inferenceFrames);
    document.getElementById("streamMeta").textContent = t("monitor.inferenceActive", {
      engine,
      n: persons,
    });
    if (persons > 0 && lastDetectionCount === 0) {
      alarm.trigger({
        time: formatDate(new Date()),
        camera_id: cameraState.activeId,
      });
      saveBrowserAlertSnapshot(detections, persons).catch((error) => {
        showToast(t("monitor.alertSnapshotFailed", { detail: error.message }), "error");
      });
    }
    lastDetectionCount = persons;
  }

  function scheduleInference(delay = 280) {
    clearTimeout(inferenceTimer);
    inferenceTimer = null;
    if (selectedInferenceEngine === "none") return;
    const generation = inferenceGeneration;
    inferenceTimer = setTimeout(async () => {
      if (generation !== inferenceGeneration || inferenceBusy || document.hidden) {
        if (generation === inferenceGeneration) scheduleInference(800);
        return;
      }
      if (Date.now() < inferencePausedUntil || !stream.naturalWidth) {
        scheduleInference(Date.now() < inferencePausedUntil ? 1000 : 500);
        return;
      }
      const mode = activeCamera()?.mode;
      if (!["mjpeg", "ros"].includes(mode)) return;

      inferenceBusy = true;
      const engine = selectedInferenceEngine;
      const abortController = new AbortController();
      inferenceAbort = abortController;
      const timeout = setTimeout(() => abortController.abort(), 50000);
      try {
        const maxSide = 960;
        const ratio = Math.min(1, maxSide / Math.max(stream.naturalWidth, stream.naturalHeight));
        inferenceFrameCanvas.width = Math.max(1, Math.round(stream.naturalWidth * ratio));
        inferenceFrameCanvas.height = Math.max(1, Math.round(stream.naturalHeight * ratio));
        const context = inferenceFrameCanvas.getContext("2d");
        context.drawImage(stream, 0, 0, inferenceFrameCanvas.width, inferenceFrameCanvas.height);
        const blob = await new Promise((resolve) => {
          inferenceFrameCanvas.toBlob(resolve, "image/jpeg", 0.76);
        });
        if (!blob) throw new Error(t("monitor.inferenceEmptyFrame"));
        if (ownerRecognitionEnabled) {
          recognizeOwnerFrame(blob, generation).catch(() => {});
        }
        const confidence = Number(document.getElementById("confidence").value) || 0.4;
        const modelQuery = selectedInferenceModel
          ? `&model=${encodeURIComponent(selectedInferenceModel)}`
          : "";
        const targetQuery = `&target=${encodeURIComponent(selectedDetectionTarget)}`;
        const response = await fetch(
          `/api/inference/detect/${encodeURIComponent(engine)}?confidence=${encodeURIComponent(confidence.toFixed(2))}${modelQuery}${targetQuery}`,
          {
            method: "POST",
            credentials: "same-origin",
            headers: { "Content-Type": "image/jpeg", "Cache-Control": "no-store" },
            body: blob,
            signal: abortController.signal,
          }
        );
        if (!response.ok) {
          let detail = response.statusText;
          try {
            const failure = await response.json();
            detail = failure.error || failure.detail || detail;
          } catch (_) {
            // Keep the HTTP status when the node returns a non-JSON error.
          }
          throw new Error(detail || t("monitor.inferenceFailed", { detail: response.status }));
        }
        const payload = await response.json();
        if (generation !== inferenceGeneration || engine !== selectedInferenceEngine) return;
        updateInferenceRuntime(payload);
      } catch (error) {
        if (generation !== inferenceGeneration) return;
        if (error.name === "AbortError") {
          inferencePausedUntil = Date.now() + 5000;
        } else {
          inferencePausedUntil = Date.now() + 10000;
          clearDetectionOverlay();
          document.getElementById("streamMeta").textContent = t("monitor.inferenceUnavailable", {
            engine: engine.toUpperCase(),
          });
          if (Date.now() - inferenceLastErrorAt > 10000) {
            inferenceLastErrorAt = Date.now();
            showToast(t("monitor.inferenceFailed", { detail: error.message }), "error");
          }
        }
      } finally {
        clearTimeout(timeout);
        if (inferenceAbort === abortController) inferenceAbort = null;
        if (generation === inferenceGeneration) {
          inferenceBusy = false;
          scheduleInference();
        }
      }
    }, delay);
  }

  function restartInference() {
    inferenceGeneration += 1;
    inferenceBusy = false;
    clearTimeout(inferenceTimer);
    inferenceTimer = null;
    inferenceAbort?.abort();
    inferenceAbort = null;
    inferenceFrames = 0;
    inferenceStartedAt = Date.now();
    inferencePausedUntil = 0;
    inferenceLastErrorAt = 0;
    clearDetectionOverlay();
    selectedInferenceEngine = localStorage.getItem(inferenceStorageKey()) || "none";
    selectedInferenceModel = "";
    selectedDetectionTarget = localStorage.getItem(detectionTargetStorageKey()) || "all";
    ownerRecognitionEnabled = localStorage.getItem("farm.owner_recognition_enabled") !== "false";
    if (ownerRecognitionEnabledInput) ownerRecognitionEnabledInput.checked = ownerRecognitionEnabled;
    if (!["all", "chicken", "duck", "pig", "cow", "horse", "person"].includes(selectedDetectionTarget)) {
      selectedDetectionTarget = "all";
    }
    if (detectionTarget) detectionTarget.value = selectedDetectionTarget;
    if (!["cpu", "npu", "gpu"].includes(selectedInferenceEngine)) {
      selectedInferenceEngine = "none";
    }
    if (selectedInferenceEngine !== "none") {
      selectedInferenceModel =
        localStorage.getItem(inferenceModelStorageKey(selectedInferenceEngine)) || "";
    }
    updateOwnerControls();
    loadOwnerStatus();
    document.getElementById("statusTarget").textContent = targetLabel(selectedDetectionTarget);
    if (!ownerRecognitionEnabled) {
      document.getElementById("statusOwner").textContent = t("owner.disabledStatus");
    } else {
      document.getElementById("statusOwner").textContent = t("owner.waitingEntry");
    }
    if (selectedInferenceEngine === "none") {
      document.getElementById("streamMeta").textContent = lastStatus?.detection_enabled === false
        ? t("monitor.rawModeStreamMeta")
        : t("monitor.waitSignalMeta");
      return;
    }
    scheduleInference(0);
  }


  function setScale(nextScale, origin = null) {
    const scale = Math.min(3, Math.max(0.5, nextScale));
    if (origin && view.scale !== scale) {
      const ratio = scale / view.scale;
      view.x = origin.x - (origin.x - view.x) * ratio;
      view.y = origin.y - (origin.y - view.y) * ratio;
    }
    view.scale = scale;
    applyView();
  }

  function resetView() {
    Object.assign(view, { scale: 1, x: 0, y: 0, angle: 0, mirrored: false });
    stream.dataset.fit = view.fit;
    applyView();
  }

  zoomRange.addEventListener("input", () => setScale(Number(zoomRange.value) / 100));
  document.getElementById("zoomIn").addEventListener("click", () => setScale(view.scale + 0.1));
  document.getElementById("zoomOut").addEventListener("click", () => setScale(view.scale - 0.1));
  document.getElementById("resetView").addEventListener("click", resetView);
  document.getElementById("rotateView").addEventListener("click", () => {
    view.angle = (view.angle + 90) % 360;
    applyView();
  });
  document.getElementById("mirrorView").addEventListener("click", () => {
    view.mirrored = !view.mirrored;
    applyView();
  });
  document.getElementById("toggleFit").addEventListener("click", (event) => {
    view.fit = view.fit === "contain" ? "cover" : "contain";
    stream.dataset.fit = view.fit;
    event.currentTarget.textContent = t(view.fit === "contain" ? "monitor.fit" : "monitor.fitBack");
    resetView();
  });
  document.getElementById("fullscreenView").addEventListener("click", async () => {
    try {
      if (document.fullscreenElement) {
        await document.exitFullscreen();
      } else {
        await viewer.requestFullscreen();
      }
    } catch (_) {
      showToast(t("monitor.fullscreenDenied"), "error");
    }
  });

  viewer.addEventListener("wheel", (event) => {
    event.preventDefault();
    const rect = viewer.getBoundingClientRect();
    const origin = {
      x: event.clientX - rect.left - rect.width / 2,
      y: event.clientY - rect.top - rect.height / 2,
    };
    setScale(view.scale + (event.deltaY < 0 ? 0.1 : -0.1), origin);
  }, { passive: false });

  viewer.addEventListener("pointerdown", (event) => {
    if (event.button !== 0) return;
    dragging = {
      pointerId: event.pointerId,
      startX: event.clientX,
      startY: event.clientY,
      viewX: view.x,
      viewY: view.y,
    };
    viewer.setPointerCapture(event.pointerId);
  });

  viewer.addEventListener("pointermove", (event) => {
    if (!dragging || dragging.pointerId !== event.pointerId) return;
    view.x = dragging.viewX + event.clientX - dragging.startX;
    view.y = dragging.viewY + event.clientY - dragging.startY;
    applyView();
  });

  function stopDragging(event) {
    if (!dragging || dragging.pointerId !== event.pointerId) return;
    dragging = null;
    if (viewer.hasPointerCapture(event.pointerId)) viewer.releasePointerCapture(event.pointerId);
  }

  viewer.addEventListener("pointerup", stopDragging);
  viewer.addEventListener("pointercancel", stopDragging);
  viewer.addEventListener("keydown", (event) => {
    if (event.key === "+" || event.key === "=") setScale(view.scale + 0.1);
    else if (event.key === "-" || event.key === "_") setScale(view.scale - 0.1);
    else if (event.key === "0") resetView();
    else if (event.key.toLowerCase() === "r") {
      view.angle = (view.angle + 90) % 360;
      applyView();
    } else {
      return;
    }
    event.preventDefault();
  });

  function setOnline(online, detail = "", rawMode = false) {
    document.getElementById("connectionDot").className = `dot ${online ? "online" : ""}`;
    document.getElementById("cameraDot").className = `dot ${online ? "online" : ""}`;
    document.getElementById("overlayDot").className = `dot ${online ? "online" : ""}`;
    document.getElementById("connectionText").textContent = t(
      online
        ? rawMode
          ? "connection.videoOnline"
          : "connection.detecting"
        : rawMode
          ? "connection.videoOffline"
          : "connection.offline"
    );
    document.getElementById("cameraState").textContent = t(online ? "monitor.signalOk" : "monitor.disconnected");
    document.getElementById("overlayText").textContent = t(online ? "monitor.liveLabel" : "monitor.offlineLabel");
    errorBanner.classList.toggle("visible", !online && failures >= 2);
    errorBanner.textContent = !online
      ? t(rawMode ? "monitor.rawOfflineBanner" : "monitor.offlineBanner", { detail })
      : "";
  }

  function activeCamera() {
    return cameraState.items.find((camera) => camera.id === cameraState.activeId) || null;
  }

  function configureCameraMode(camera) {
    const rosMode = camera?.mode === "ros";
    const rawMode = camera?.mode === "mjpeg" || rosMode;
    liveDataCard.hidden = rawMode;
    settingsCard.hidden = rawMode;
    alarmSettingsCard.hidden = rawMode;
    directModeCard.hidden = !rawMode;
    rosTopicCard.hidden = !rosMode;
    settingsForm.querySelectorAll("input, button").forEach((control) => {
      control.disabled = rawMode;
    });
    monitorSubtitle.textContent = getNews()?.subnews || getNews()?.news || t(
      rosMode ? "monitor.rosSubtitle" : rawMode ? "monitor.rawSubtitle" : "monitor.subtitle"
    );
  }

  function setROSTopicStatus(key, variables = {}, error = false) {
    rosTopicStatus.textContent = t(key, variables);
    rosTopicStatus.classList.toggle("error", error);
  }

  function fillROSTopics(payload) {
    const topics = Array.isArray(payload.topics) ? payload.topics : [];
    rosTopicSelect.replaceChildren();
    if (!topics.length) {
      const empty = document.createElement("option");
      empty.value = "";
      empty.textContent = t("camera.rosNone");
      rosTopicSelect.appendChild(empty);
      rosTopicSelect.disabled = true;
      applyROSTopicButton.disabled = true;
      return;
    }
    topics.forEach((topic) => {
      const option = document.createElement("option");
      option.value = topic.name;
      const publishers = Array.isArray(topic.publishers) ? topic.publishers.length : 0;
      option.textContent = `${topic.name}${topic.ambiguous ? ` · ${t("camera.rosAmbiguous")}` : publishers ? ` · ${t("camera.rosPublishers", { n: publishers })}` : ""}`;
      option.disabled = Boolean(topic.ambiguous);
      option.selected = topic.name === payload.current_topic ||
        (!payload.current_topic && topic.name === activeCamera()?.ros_topic);
      rosTopicSelect.appendChild(option);
    });
    rosTopicSelect.disabled = false;
    const selected = topics.find((topic) => topic.name === rosTopicSelect.value);
    applyROSTopicButton.disabled = Boolean(!selected || selected.ambiguous);
  }

  async function loadROSTopics() {
    const camera = activeCamera();
    if (!camera || camera.mode !== "ros" || !camera.id) return;
    refreshROSTopicsButton.disabled = true;
    setROSTopicStatus("camera.rosTopicLoading");
    try {
      const payload = await fetchJSON(cameraAPI(camera.id, "ros-topics"));
      if (activeCamera()?.id !== camera.id) return;
      fillROSTopics(payload);
      setROSTopicStatus(
        payload.detail ? "camera.rosTopicReadyDetail" : "camera.rosTopicReady",
        { detail: payload.detail || "" }
      );
    } catch (error) {
      rosTopicSelect.replaceChildren();
      rosTopicSelect.disabled = true;
      applyROSTopicButton.disabled = true;
      setROSTopicStatus("camera.rosLoadFailed", { detail: error.message }, true);
    } finally {
      refreshROSTopicsButton.disabled = false;
    }
  }

  async function applyROSTopic() {
    const camera = activeCamera();
    const topic = rosTopicSelect.value;
    if (!camera || camera.mode !== "ros" || !topic) return;
    applyROSTopicButton.disabled = true;
    refreshROSTopicsButton.disabled = true;
    setROSTopicStatus("camera.rosApplying", { topic });
    try {
      const updated = await fetchJSON(cameraAPI(camera.id, "ros-topic"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ topic }),
      });
      const index = cameraState.items.findIndex((item) => item.id === camera.id);
      if (index >= 0) cameraState.items[index] = updated;
      resetMonitorData();
      configureCameraMode(updated);
      setStreamSource(stream, `${cameraAPI(camera.id, "stream")}?topic=${Date.now()}`);
      showToast(t("camera.rosApplied", { topic }));
      await loadROSTopics();
      refresh();
    } catch (error) {
      setROSTopicStatus("camera.rosApplyFailed", { detail: error.message }, true);
    } finally {
      applyROSTopicButton.disabled = false;
      refreshROSTopicsButton.disabled = false;
    }
  }

  function updateCameraLabels() {
    const camera = activeCamera();
    if (!camera) return;
    document.getElementById("monitorEyebrow").textContent = t("camera.monitorEyebrow", { name: camera.name });
    document.getElementById("monitorPageTitle").textContent = getNews()?.subtitle || getNews()?.title || t("camera.monitorTitle", { name: camera.name });
    document.getElementById("overlayText").textContent = t("camera.liveLabel", { name: camera.name });
    document.getElementById("viewer").setAttribute("aria-label", t("camera.viewerAria", { name: camera.name }));
    stream.alt = t("camera.streamAlt", { name: camera.name });
    document.title = t("camera.monitorPageTitle", { name: camera.name });
  }

  function resetMonitorData() {
    inferenceGeneration += 1;
    clearTimeout(inferenceTimer);
    inferenceTimer = null;
    inferenceAbort?.abort();
    inferenceAbort = null;
    inferenceBusy = false;
    clearDetectionOverlay();
    lastStatus = null;
    settingsLoaded = false;
    failures = 0;
    alarm.resetBaseline();
    document.getElementById("statusPersons").textContent = formatPeople(0);
    document.getElementById("statusAlert").textContent = t("monitor.allClear");
    document.getElementById("statusAlert").classList.remove("danger-text");
    document.getElementById("statusDebounce").textContent = t("common.frameUnit", { a: 0, b: 3 });
    document.getElementById("statusTime").textContent = "--";
    document.getElementById("statusFps").textContent = "0.0 FPS";
    document.getElementById("statusLatency").textContent = "-- ms";
    document.getElementById("statusFrames").textContent = "0";
    document.getElementById("statusUptime").textContent = "--";
    document.getElementById("streamMeta").textContent = t("monitor.waitSignalMeta");
    document.getElementById("debounceFrames").value = "3";
    document.getElementById("alertCooldown").value = "8";
    document.getElementById("confidence").value = "0.40";
    setSaveState("monitor.notEdited", "save-state");
  }

  function updateStatus(status) {
    lastStatus = status;
    failures = 0;
    const rawMode = status.detection_enabled === false;
    setOnline(status.camera_online !== false, "", rawMode);
    if (rawMode) {
      document.getElementById("streamMeta").textContent = t("monitor.rawModeStreamMeta");
      document.getElementById("overlayText").textContent = t("camera.liveLabel", {
        name: activeCamera()?.name || "",
      });
      return;
    }
    const frames = Number(status.debounce_frames ?? status.settings?.debounce_frames ?? 3);
    const persons = Number(status.person_count) || 0;
    const fps = Number(status.fps) || 0;
    const latency = Number(status.inference_ms) || 0;

    document.getElementById("statusPersons").textContent = formatPeople(persons);
    document.getElementById("statusAlert").textContent = t(status.alert_active ? "monitor.intrusion" : "monitor.allClear");
    document.getElementById("statusAlert").classList.toggle("danger-text", Boolean(status.alert_active));
    document.getElementById("statusDebounce").textContent = t("common.frameUnit", {
      a: Number(status.consecutive_frame) || 0,
      b: frames,
    });
    document.getElementById("statusTime").textContent = status.last_time || "--";
    document.getElementById("statusFps").textContent = `${fps.toFixed(1)} FPS`;
    document.getElementById("statusLatency").textContent = latency ? `${latency.toFixed(0)} ms` : "-- ms";
    document.getElementById("statusFrames").textContent = String(Number(status.frames_analyzed) || 0);
    document.getElementById("statusUptime").textContent = formatDuration(status.uptime_seconds);
    document.getElementById("streamMeta").textContent = status.last_time
      ? t("monitor.streamMeta", { time: status.last_time, n: persons })
      : t("monitor.waitSignalMeta");

    if (!settingsLoaded && status.settings) {
      fillSettings(status.settings);
    }
  }

  function fillSettings(settings) {
    document.getElementById("debounceFrames").value = settings.debounce_frames ?? 3;
    document.getElementById("alertCooldown").value = settings.alert_cooldown ?? 8;
    document.getElementById("confidence").value = Number(settings.confidence ?? 0.4).toFixed(2);
    settingsLoaded = true;
    setSaveState("monitor.synced", "save-state ok");
  }

  function setSaveState(key, className) {
    lastSaveState = { key, className };
    saveState.textContent = t(key);
    saveState.className = className;
  }

  async function loadSettings() {
    if (!cameraState.activeId) return;
    const cameraID = cameraState.activeId;
    try {
      const settings = await fetchJSON(cameraAPI(cameraID, "settings"));
      if (cameraID === cameraState.activeId) fillSettings(settings);
    } catch (_) {
      if (lastStatus?.settings) fillSettings(lastStatus.settings);
    }
  }

  function formNumber(id) {
    return Number(document.getElementById(id).value);
  }

  settingsForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (!cameraState.activeId) {
      showToast(t("camera.noneConnected"), "error");
      return;
    }
    if (["mjpeg", "ros"].includes(activeCamera()?.mode)) {
      showToast(t("monitor.rawModeNoSettings"), "error");
      return;
    }
    if (!settingsForm.reportValidity()) return;

    const payload = {
      debounce_frames: Math.round(formNumber("debounceFrames")),
      alert_cooldown: Math.round(formNumber("alertCooldown")),
      confidence: formNumber("confidence"),
    };
    setLoading(true);
    saveButton.disabled = true;
    setSaveState("monitor.saving", "save-state");
    try {
      const applied = await fetchJSON(cameraAPI(cameraState.activeId, "settings"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      fillSettings(applied);
      settingsLoaded = true;
      showToast(t("monitor.saved"));
    } catch (error) {
      setSaveState("monitor.saveFailed", "save-state error");
      showToast(`${t("monitor.saveFailed")}: ${error.message}`, "error");
    } finally {
      setLoading(false);
      saveButton.disabled = false;
    }
  });

  settingsForm.addEventListener("input", () => {
    setSaveState("monitor.unsaved", "save-state");
  });

  async function refresh() {
    if (!cameraState.activeId) return;
    const cameraID = cameraState.activeId;
    const results = await Promise.allSettled([
      fetchJSON(cameraAPI(cameraID, "status")),
      fetchJSON(cameraAPI(cameraID, "logs")),
    ]);
    if (cameraID !== cameraState.activeId) return;
    const [statusResult, logsResult] = results;

    if (statusResult.status === "fulfilled") {
      updateStatus(statusResult.value);
    } else {
      failures += 1;
      setOnline(false, failures >= 2 ? t("monitor.checkService") : "");
    }

    if (logsResult.status === "fulfilled") {
      // Alert history stays out of this page; the latest records are still used
      // to drive browser sound and notification preferences.
      const list = rewriteCameraSnapshots(cameraID, logsResult.value);
      alarm.processLogs(list);
    }
  }

  function switchCamera(cameraID) {
    const camera = cameraState.items.find((item) => item.id === cameraID);
    if (!camera) return;
    cameraState.activeId = camera.id;
    setSelectedCameraID(camera.id);
    const nextURL = new URL(location.href);
    nextURL.searchParams.set("camera", camera.id);
    history.replaceState(null, "", nextURL);
    resetMonitorData();
    updateCameraLabels();
    configureCameraMode(camera);
    setStreamSource(stream, cameraAPI(camera.id, "stream"));
    resetView();
    restartInference();
    loadSettings();
    if (camera.mode === "ros") loadROSTopics();
    refresh();
    window.dispatchEvent(new CustomEvent("farm:monitorcamerachanged", {
      detail: { cameraId: camera.id },
    }));
  }

  async function loadCameras(preferredID = "") {
    setLoading(true);
    try {
      const response = await fetchJSON("/api/cameras");
      cameraState.items = Array.isArray(response.cameras) ? response.cameras : [];
      const requested = preferredID || new URLSearchParams(location.search).get("camera") || getSelectedCameraID();
      const selected = cameraState.items.find((camera) => camera.id === requested) || cameraState.items[0];
      cameraState.activeId = selected?.id || "";
      if (!selected) {
        setSelectedCameraID("");
        setOnline(false, t("camera.noneConnected"));
        errorBanner.textContent = t("camera.noneMonitorHint");
        errorBanner.classList.add("visible");
        configureCameraMode(null);
        return;
      }
      configureCameraMode(selected);
      switchCamera(selected.id);
    } catch (error) {
      errorBanner.textContent = `${t("camera.loadFailed")}: ${error.message}`;
      errorBanner.classList.add("visible");
      setOnline(false, error.message);
    } finally {
      setLoading(false);
    }
  }

  ownerRecognitionEnabledInput?.addEventListener("change", () => {
    ownerRecognitionEnabled = ownerRecognitionEnabledInput.checked;
    localStorage.setItem("farm.owner_recognition_enabled", String(ownerRecognitionEnabled));
    document.getElementById("statusOwner").textContent = ownerRecognitionEnabled
      ? t("owner.waitingEntry")
      : t("owner.disabledStatus");
    restartInference();
  });
  detectionTarget?.addEventListener("change", () => {
    selectedDetectionTarget = detectionTarget.value;
    localStorage.setItem(detectionTargetStorageKey(), selectedDetectionTarget);
    document.getElementById("statusTarget").textContent = targetLabel(selectedDetectionTarget);
    document.getElementById("statusOwner").textContent = ownerRecognitionEnabled
      ? t("owner.waitingEntry")
      : t("owner.disabledStatus");
    restartInference();
  });
  ownerPhotoInput?.addEventListener("change", () => {
    const file = ownerPhotoInput.files?.[0];
    if (!file) return;
    if (ownerUploadInProgress) {
      ownerPhotoInput.value = "";
      showToast(t("owner.uploading"), "error");
      return;
    }
    uploadOwnerPhotoFile(file).catch((error) => showToast(error.message, "error"));
  });
  clearOwnerPhotos?.addEventListener("click", () => {
    clearOwnerSamples().catch((error) => showToast(error.message, "error"));
  });

  rosTopicSelect.addEventListener("change", () => {
    const option = rosTopicSelect.selectedOptions[0];
    applyROSTopicButton.disabled = !rosTopicSelect.value || Boolean(option?.disabled);
  });
  refreshROSTopicsButton.addEventListener("click", loadROSTopics);
  applyROSTopicButton.addEventListener("click", applyROSTopic);
  window.addEventListener("farm:switchcamera", (event) => {
    const cameraID = String(event.detail?.cameraId || "");
    if (cameraID) switchCamera(cameraID);
  });
  window.addEventListener("farm:cameraschanged", (event) => {
    loadCameras(event.detail?.cameraId || "");
  });
  window.addEventListener("farm:inferenceenginechange", (event) => {
    if (!event.detail?.cameraId || event.detail.cameraId === cameraState.activeId) {
      restartInference();
    }
  });
  window.addEventListener("farm:inferencemodelchange", (event) => {
    if (!event.detail?.cameraId || event.detail.cameraId === cameraState.activeId) {
      restartInference();
    }
  });

  applyView();
  loadCameras();
  setInterval(refresh, 1000);

  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) refresh();
  });

  window.addEventListener("farm:newschange", (event) => {
    const news = event.detail;
    if (!news?.title) return;
    const title = document.getElementById("monitorPageTitle");
    const subtitle = document.getElementById("monitorSubtitle");
    title.textContent = news.subtitle || news.title;
    subtitle.textContent = news.subnews || news.news || "";
    title.removeAttribute("data-i18n");
    subtitle.removeAttribute("data-i18n");
  });

  window.addEventListener("farm:languagechange", () => {
    if (lastStatus) {
      updateStatus(lastStatus);
    } else {
      setOnline(false);
    }
    document.getElementById("toggleFit").textContent =
      t(view.fit === "contain" ? "monitor.fit" : "monitor.fitBack");
    saveState.textContent = t(lastSaveState.key);
    saveState.className = lastSaveState.className;
    document.getElementById("statusTarget").textContent = targetLabel(selectedDetectionTarget);
    if (!ownerRecognitionEnabled) {
      document.getElementById("statusOwner").textContent = t("owner.disabledStatus");
    } else if (lastOwnerMatch?.matched) {
      document.getElementById("statusOwner").textContent = t("owner.recognized", {
        name: lastOwnerMatch.name || ownerName?.value || "",
      });
    } else if (Number(lastOwnerMatch?.registered) === 0) {
      document.getElementById("statusOwner").textContent = t("owner.notRegistered");
    } else if (lastOwnerMatch?.reason === "no_person") {
      document.getElementById("statusOwner").textContent = t("owner.waitingEntry");
    } else {
      document.getElementById("statusOwner").textContent = t("owner.unknown");
    }
    renderOwnerStatus(lastOwnerStatus);
    updateCameraLabels();
    configureCameraMode(activeCamera());
    drawDetectionBoxes(lastDetections);
    startClock(document.getElementById("currentClock"));
    refresh();
  });
})();

window.addEventListener("resize", () => drawDetectionBoxes(lastDetections));
