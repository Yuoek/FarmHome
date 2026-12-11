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

  function clearDetectionOverlay() {
    lastDetections = [];
    lastDetectionCount = 0;
    if (detectionOverlay) {
      const context = detectionOverlay.getContext("2d");
      context?.clearRect(0, 0, detectionOverlay.width, detectionOverlay.height);
    }
  }

  function drawDetectionBoxes(detections = []) {
    if (!detectionOverlay) return;
    const width = Math.max(1, Math.round(viewer.clientWidth));
    const height = Math.max(1, Math.round(viewer.clientHeight));
    if (detectionOverlay.width !== width || detectionOverlay.height !== height) {
      detectionOverlay.width = width;
      detectionOverlay.height = height;
    }
    const context = detectionOverlay.getContext("2d");
    if (!context) return;
    context.clearRect(0, 0, width, height);
    if (!stream.naturalWidth || !stream.naturalHeight || !Array.isArray(detections)) return;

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

    detections.forEach((item) => {
      const left = Number(item.left ?? item.x1);
      const top = Number(item.top ?? item.y1);
      const right = Number(item.right ?? item.x2);
      const bottom = Number(item.bottom ?? item.y2);
      if (![left, top, right, bottom].every(Number.isFinite)) return;
      const x = offsetX + Math.min(left, right) * drawWidth;
      const y = offsetY + Math.min(top, bottom) * drawHeight;
      const boxWidth = Math.max(2, Math.abs(right - left) * drawWidth);
      const boxHeight = Math.max(2, Math.abs(bottom - top) * drawHeight);
      const isPerson = String(item.label || "").toLowerCase().includes("person") ||
        Number(item.class_id) === 0;
      const color = isPerson ? "#b8df86" : "#f0bd67";
      context.strokeStyle = color;
      context.fillStyle = color;
      context.strokeRect(x, y, boxWidth, boxHeight);
      const label = `${item.label || t("inference.person")} ${Math.round((Number(item.confidence) || 0) * 100)}%`;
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

  function updateInferenceRuntime(payload) {
    const detections = Array.isArray(payload?.detections) ? payload.detections : [];
    const persons = detections.filter((item) =>
      String(item.label || "").toLowerCase().includes("person") ||
      Number(item.class_id) === 0
    ).length;
    lastDetections = detections;
    drawDetectionBoxes(detections);
    inferenceFrames += 1;
    const elapsed = Math.max(1, Date.now() - inferenceStartedAt);
    const latency = Number(payload?.inference_ms) || 0;
    const engine = selectedInferenceEngine.toUpperCase();
    document.getElementById("statusPersons").textContent = formatPeople(persons);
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
      const timeout = setTimeout(() => abortController.abort(), 8000);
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
        const confidence = Number(document.getElementById("confidence").value) || 0.4;
        const response = await fetch(
          `/api/inference/detect/${encodeURIComponent(engine)}?confidence=${encodeURIComponent(confidence.toFixed(2))}`,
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
    if (!["cpu", "npu", "gpu"].includes(selectedInferenceEngine)) {
      selectedInferenceEngine = "none";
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
    updateCameraLabels();
    configureCameraMode(activeCamera());
    drawDetectionBoxes(lastDetections);
    startClock(document.getElementById("currentClock"));
    refresh();
  });
})();

window.addEventListener("resize", () => drawDetectionBoxes(lastDetections));
