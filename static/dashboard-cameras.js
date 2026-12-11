(function () {
  "use strict";

  const {
    AlarmCenter,
    attachStream,
    bindAlarmControls,
    cameraAPI,
    fetchJSON,
    formatPeople,
    getSelectedCameraID,
    renderLogs,
    rewriteCameraSnapshots,
    setLoading,
    setSelectedCameraID,
    setStreamSource,
    showToast,
    startClock,
    t,
  } = window.FarmApp;

  const alarm = new AlarmCenter("farm-dashboard");
  const elements = {
    banner: document.getElementById("errorBanner"),
    connectionDot: document.getElementById("connectionDot"),
    connectionText: document.getElementById("connectionText"),
    previewTitle: document.getElementById("previewTitle"),
    previewSubtitle: document.getElementById("previewSubtitle"),
    previewLink: document.getElementById("previewLink"),
    livePreview: document.getElementById("livePreview"),
    previewDot: document.getElementById("previewDot"),
    previewStatus: document.getElementById("previewStatus"),
    personCount: document.getElementById("personCount"),
    todayAlerts: document.getElementById("todayAlerts"),
    totalAlerts: document.getElementById("totalAlerts"),
    frameRate: document.getElementById("frameRate"),
    previewPersonCount: document.getElementById("previewPersonCount"),
    previewDebounce: document.getElementById("previewDebounce"),
    previewLastTime: document.getElementById("previewLastTime"),
    logList: document.getElementById("logList"),
    logSummary: document.getElementById("logSummary"),
    lastAlertCard: document.getElementById("lastAlertCard"),
    lastAlertTitle: document.getElementById("lastAlertTitle"),
    lastAlertTime: document.getElementById("lastAlertTime"),
    alertStateLabel: document.getElementById("alertStateLabel"),
    cameraStrip: document.getElementById("cameraStrip"),
    cameraCount: document.getElementById("cameraCount"),
  };

  const cameraState = {
    items: [],
    activeId: "",
    health: Object.create(null),
  };
  const dialog = document.getElementById("addCameraDialog");
  const form = document.getElementById("addCameraForm");
  const formMessage = document.getElementById("cameraFormMessage");
  const submitButton = document.getElementById("submitCamera");
  const scanner = document.getElementById("qrScanner");
  const qrVideo = document.getElementById("qrVideo");
  const qrStatus = document.getElementById("qrStatus");
  const cameraMode = document.getElementById("cameraMode");
  const rosTopicFields = document.getElementById("rosTopicFields");
  const cameraROSTopic = document.getElementById("cameraROSTopic");
  const rosDiscoveryStatus = document.getElementById("rosDiscoveryStatus");
  const discoverROSTopicsButton = document.getElementById("discoverROSTopics");

  let failures = 0;
  let refreshing = false;
  let probing = false;
  let lastRenderedEvent = "";
  let lastStatus = null;
  let lastLogs = [];
  let qrMediaStream = null;
  let qrScanTimer = null;
  let qrScanToken = 0;

  startClock(document.getElementById("currentClock"));
  attachStream(elements.livePreview, document.getElementById("previewOffline"));
  bindAlarmControls(
    alarm,
    document.getElementById("soundToggle"),
    document.getElementById("notifyToggle"),
    document.getElementById("testAlarm")
  );

  function activeCamera() {
    return cameraState.items.find((camera) => camera.id === cameraState.activeId) || null;
  }

  function setFormMessage(message = "", type = "") {
    formMessage.textContent = message;
    formMessage.className = `camera-form-message${type ? ` ${type}` : ""}`;
  }

  function setConnection(online, count = 0, rawMode = false) {
    elements.connectionDot.className = `dot ${online ? "online" : ""}`;
    elements.previewDot.className = `dot ${online ? "online" : ""}`;
    elements.connectionText.textContent = t(online ? "connection.detecting" : "connection.offline");
    elements.previewStatus.textContent = t(online ? "index.liveDetecting" : "index.waitingReconnect");
    elements.banner.classList.toggle("visible", !online && failures >= 2);
    elements.banner.textContent = !online
      ? t(rawMode ? "index.rawOfflineBanner" : "index.offlineBanner", {
        count: count ? t("index.failureCount", { n: count }) : "",
      })
      : "";
  }

  function renderCameras() {
    const count = cameraState.items.length;
    elements.cameraCount.textContent = t(count === 1 ? "camera.countOne" : "camera.count", { n: count });
    document.getElementById("openAddCameraInline").textContent = t(
      count ? "camera.addAnother" : "camera.addFirst"
    );
    const signature = JSON.stringify({
      lang: window.FarmI18N?.getLanguage?.(),
      active: cameraState.activeId,
      cameras: cameraState.items.map((camera) => [camera.id, camera.mode]),
      health: cameraState.health,
    });
    if (elements.cameraStrip.__cameraSignature === signature) return;
    elements.cameraStrip.__cameraSignature = signature;
    elements.cameraStrip.replaceChildren();

    if (count === 0) {
      const empty = document.createElement("div");
      empty.className = "camera-empty";
      const image = document.createElement("img");
      image.src = "/assets/farm-guardian-badge.svg";
      image.alt = "";
      const copy = document.createElement("div");
      const title = document.createElement("strong");
      title.textContent = t("camera.empty");
      const hint = document.createElement("span");
      hint.textContent = t("camera.emptyHint");
      const button = document.createElement("button");
      button.type = "button";
      button.className = "button";
      button.textContent = t("camera.addFirst");
      button.addEventListener("click", openDialog);
      copy.append(title, hint, button);
      empty.append(image, copy);
      elements.cameraStrip.appendChild(empty);
      return;
    }

    cameraState.items.forEach((camera) => {
      const card = document.createElement("article");
      card.className = `camera-card${camera.id === cameraState.activeId ? " active" : ""}`;

      const select = document.createElement("button");
      select.type = "button";
      select.className = "camera-select";
      select.setAttribute("aria-pressed", String(camera.id === cameraState.activeId));
      select.title = t("camera.openDevice", { name: camera.name });
      select.addEventListener("click", () => activateCamera(camera.id));

      const avatar = document.createElement("span");
      avatar.className = "camera-avatar";
      avatar.innerHTML =
        '<svg viewBox="0 0 24 24" fill="none" aria-hidden="true">' +
        '<rect x="3.5" y="5" width="17" height="12" rx="2.5" stroke="currentColor" stroke-width="1.6"/>' +
        '<path d="m10 8.5 4 2.5-4 2.5v-5ZM8 20h8M12 17v3" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>' +
        "</svg>";

      const copy = document.createElement("span");
      copy.className = "camera-copy";
      const name = document.createElement("strong");
      name.textContent = camera.name;
      const url = document.createElement("code");
      url.textContent = camera.url;
      const mode = document.createElement("span");
      mode.className = "camera-mode-tag";
      mode.textContent = t(
        camera.mode === "ros"
          ? "camera.modeROS"
          : camera.mode === "mjpeg"
            ? "camera.rawMode"
            : "camera.detectorMode"
      );
      const state = document.createElement("span");
      state.className = "camera-state";
      const dot = document.createElement("span");
      const health = cameraState.health[camera.id];
      dot.className = `dot${health === true ? " online" : ""}`;
      const stateText = document.createElement("span");
      stateText.textContent = t(
        health === true ? "camera.online" : health === false ? "camera.offline" : "camera.checking"
      );
      state.append(dot, stateText);
      copy.append(name, url, mode, state);
      select.append(avatar, copy);

      const remove = document.createElement("button");
      remove.type = "button";
      remove.className = "camera-delete";
      remove.title = t("camera.delete");
      remove.setAttribute("aria-label", t("camera.deleteNamed", { name: camera.name }));
      remove.innerHTML =
        '<svg viewBox="0 0 24 24" fill="none" aria-hidden="true">' +
        '<path d="M4 7h16M9 7V4h6v3m-8 0 1 13h8l1-13M10 11v5m4-5v5" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>' +
        "</svg>";
      remove.addEventListener("click", () => deleteCamera(camera, remove));

      card.append(select, remove);
      elements.cameraStrip.appendChild(card);
    });
  }

  function updateCameraLabels() {
    const camera = activeCamera();
    if (!camera) {
      elements.previewTitle.textContent = t("camera.noActiveTitle");
      elements.previewSubtitle.textContent = t("camera.noActiveHint");
      elements.previewLink.href = "#";
      elements.previewLink.setAttribute("aria-disabled", "true");
      elements.livePreview.alt = "";
      return;
    }
    elements.previewTitle.textContent = t("camera.previewTitle", { name: camera.name });
    elements.previewSubtitle.textContent = t("index.previewSubtitle");
    elements.previewLink.href = `/monitor?camera=${encodeURIComponent(camera.id)}`;
    elements.previewLink.removeAttribute("aria-disabled");
    elements.livePreview.alt = t("camera.streamAlt", { name: camera.name });
    document.title = t("camera.pageTitle", { name: camera.name });
  }

  function clearDashboard() {
    lastStatus = null;
    lastRenderedEvent = "";
    lastLogs = [];
    failures = 0;
    alarm.resetBaseline();
    elements.personCount.textContent = "0";
    elements.todayAlerts.textContent = "0";
    elements.totalAlerts.textContent = "0";
    elements.frameRate.textContent = "0.0";
    elements.previewPersonCount.textContent = formatPeople(0);
    elements.previewDebounce.textContent = t("common.frameUnit", { a: 0, b: 3 });
    elements.previewLastTime.textContent = "--";
    renderLogs(elements.logList, [], 8);
    elements.logSummary.textContent = t("common.alertSummary", { n: 0 });
    elements.lastAlertCard.classList.remove("is-alarm");
    elements.lastAlertCard.classList.add("is-clear");
    elements.alertStateLabel.textContent = t("index.allClear");
    elements.lastAlertTitle.textContent = t("index.noIntrusion");
    elements.lastAlertTime.textContent = t("index.detectingArea");
  }

  function setNoCamera() {
    clearDashboard();
    failures = 0;
    elements.connectionDot.className = "dot";
    elements.previewDot.className = "dot";
    elements.connectionText.textContent = t("camera.noneConnected");
    elements.previewStatus.textContent = t("camera.noneShort");
    elements.banner.classList.remove("visible");
    elements.livePreview.classList.add("is-offline");
    document.getElementById("previewOffline").classList.remove("hidden");
    updateCameraLabels();
  }

  async function activateCamera(id, updateURL = true) {
    const camera = cameraState.items.find((item) => item.id === id);
    if (!camera) return;
    const changed = cameraState.activeId !== id;
    cameraState.activeId = id;
    setSelectedCameraID(id);
    if (changed) clearDashboard();
    if (updateURL) {
      const nextURL = new URL(location.href);
      nextURL.searchParams.set("camera", id);
      history.replaceState(null, "", nextURL);
    }
    updateCameraLabels();
    renderCameras();
    setStreamSource(elements.livePreview, cameraAPI(id, "stream"));
    await refreshCamera();
  }

  function renderStatus(status) {
    lastStatus = status;
    failures = 0;
    const directMode = status.detection_enabled === false;
    const cameraOnline = status.camera_online !== false;
    cameraState.health[cameraState.activeId] = cameraOnline;
    setConnection(directMode ? cameraOnline : true, failures, directMode);
    renderCameras();
    const currentlyIntruding = Boolean(status.alert_active);
    const persons = Number(status.person_count) || 0;
    const debounceFrames = Number(status.debounce_frames ?? status.settings?.debounce_frames ?? 3);
    const consecutive = Number(status.consecutive_frame) || 0;
    const fps = Number(status.fps) || 0;

    elements.personCount.textContent = String(persons);
    elements.todayAlerts.textContent = String(Number(status.alerts_today) || 0);
    elements.totalAlerts.textContent = String(Number(status.total_alerts) || 0);
    elements.frameRate.textContent = fps.toFixed(1);
    elements.previewPersonCount.textContent = formatPeople(persons);
    const personUnit = elements.personCount.parentElement.querySelector("small");
    if (personUnit) personUnit.textContent = t(persons === 1 ? "common.unitPerson" : "common.unitPeople");
    elements.previewDebounce.textContent = t("common.frameUnit", { a: consecutive, b: debounceFrames });
    elements.previewLastTime.textContent = status.last_time || "--";
    elements.previewSubtitle.textContent = status.camera_online === false
      ? t("index.cameraPaused")
      : directMode
        ? t("index.rawVideoSubtitle")
        : t("index.detectionSubtitle");
    if (directMode) {
      elements.connectionText.textContent = t(
        status.camera_online === false ? "connection.videoOffline" : "connection.videoOnline"
      );
      elements.previewStatus.textContent = t(
        status.camera_online === false ? "index.waitingReconnect" : "index.rawVideo"
      );
    }

    elements.lastAlertCard.classList.toggle("is-alarm", currentlyIntruding);
    elements.lastAlertCard.classList.toggle("is-clear", !currentlyIntruding);
    elements.alertStateLabel.textContent = t(
      directMode
        ? "camera.videoOnly"
        : currentlyIntruding
          ? "index.alertActive"
          : "index.allClear"
    );

    if (directMode && !status.last_event) {
      elements.lastAlertTitle.textContent = t("index.rawVideo");
      elements.lastAlertTime.textContent = t("index.rawModeNoDetection");
    } else if (status.last_event) {
      lastRenderedEvent = `${status.last_event.time}|${status.last_event.snapshot || ""}`;
      elements.lastAlertTitle.textContent = t("alerts.personIntrusion");
      elements.lastAlertTime.textContent = status.last_event.time || t("common.unknownTime");
    } else if (!lastRenderedEvent) {
      elements.lastAlertTitle.textContent = t(currentlyIntruding ? "index.intrusionFound" : "index.noIntrusion");
      elements.lastAlertTime.textContent = currentlyIntruding
        ? status.last_time || t("common.justNow")
        : t("index.detectingArea");
    }
  }

  function renderLogsAndAlarm(list) {
    lastLogs = Array.isArray(list) ? list : [];
    renderLogs(elements.logList, lastLogs, 8);
    elements.logSummary.textContent = t("common.alertSummary", { n: lastLogs.length });
    alarm.processLogs(lastLogs);
  }

  async function refreshCamera() {
    if (!cameraState.activeId || refreshing) return;
    refreshing = true;
    const cameraID = cameraState.activeId;
    try {
      const results = await Promise.allSettled([
        fetchJSON(cameraAPI(cameraID, "status")),
        fetchJSON(cameraAPI(cameraID, "logs")),
      ]);
      if (cameraID !== cameraState.activeId) return;
      const [statusResult, logsResult] = results;
      if (statusResult.status === "fulfilled") {
        renderStatus(statusResult.value);
      } else {
        failures += 1;
        cameraState.health[cameraID] = false;
        setConnection(false, failures, activeCamera()?.mode === "mjpeg");
        renderCameras();
      }
      if (logsResult.status === "fulfilled") {
        renderLogsAndAlarm(rewriteCameraSnapshots(cameraID, logsResult.value));
      }
    } finally {
      refreshing = false;
    }
  }

  async function probeCameras() {
    if (probing || cameraState.items.length === 0) return;
    probing = true;
    try {
      await Promise.allSettled(cameraState.items.map(async (camera) => {
        if (camera.id === cameraState.activeId && lastStatus) return;
        try {
          const status = await fetchJSON(cameraAPI(camera.id, "status"), { timeout: 5000 });
          if (cameraState.items.some((item) => item.id === camera.id)) {
            cameraState.health[camera.id] = status.camera_online !== false;
          }
        } catch (_) {
          if (cameraState.items.some((item) => item.id === camera.id)) {
            cameraState.health[camera.id] = false;
          }
        }
      }));
      renderCameras();
    } finally {
      probing = false;
    }
  }

  async function loadCameras() {
    setLoading(true);
    try {
      const response = await fetchJSON("/api/cameras");
      cameraState.items = Array.isArray(response.cameras) ? response.cameras : [];
      elements.banner.classList.remove("visible");
      const requested = new URLSearchParams(location.search).get("camera") || getSelectedCameraID();
      const selected = cameraState.items.find((camera) => camera.id === requested) || cameraState.items[0];
      cameraState.activeId = selected?.id || "";
      renderCameras();
      if (!selected) {
        setSelectedCameraID("");
        setNoCamera();
        return;
      }
      await activateCamera(selected.id);
      probeCameras();
    } catch (error) {
      elements.banner.textContent = `${t("camera.loadFailed")}: ${error.message}`;
      elements.banner.classList.add("visible");
      elements.cameraCount.textContent = t("camera.loadFailed");
      setConnection(false, 2);
    } finally {
      setLoading(false);
    }
  }

  async function deleteCamera(camera, button) {
    if (!confirm(t("camera.confirmDelete", { name: camera.name }))) return;
    button.disabled = true;
    try {
      await fetchJSON(`/api/cameras/${encodeURIComponent(camera.id)}`, { method: "DELETE" });
      delete cameraState.health[camera.id];
      cameraState.items = cameraState.items.filter((item) => item.id !== camera.id);
      if (cameraState.activeId === camera.id) {
        cameraState.activeId = "";
        setSelectedCameraID("");
      }
      showToast(t("camera.deleted", { name: camera.name }));
      await loadCameras();
    } catch (error) {
      button.disabled = false;
      showToast(`${t("camera.deleteFailed")}: ${error.message}`, "error");
    }
  }

  function openDialog() {
    setFormMessage();
    form.reset();
    cameraMode.value = "auto";
    resetROSTopics();
    syncCameraModeFields();
    if (typeof dialog.showModal === "function") {
      if (!dialog.open) dialog.showModal();
    } else {
      dialog.setAttribute("open", "");
    }
    setTimeout(() => document.getElementById("cameraAddress").focus(), 60);
  }

  function closeDialog() {
    stopQRScanner(false);
    if (typeof dialog.close === "function") dialog.close();
    else dialog.removeAttribute("open");
  }


  function resetROSTopics() {
    cameraROSTopic.replaceChildren();
    const option = document.createElement("option");
    option.value = "";
    option.textContent = t("camera.rosTopicAuto");
    cameraROSTopic.appendChild(option);
    rosDiscoveryStatus.textContent = t("camera.rosAddressHint");
  }

  function syncCameraModeFields() {
    const rosMode = cameraMode.value === "ros";
    rosTopicFields.hidden = !rosMode;
    if (rosMode) {
      document.getElementById("cameraPort").value =
        document.getElementById("cameraPort").value || "8095";
    }
  }

  function rosInputPayload() {
    return {
      name: document.getElementById("cameraName").value.trim(),
      address: document.getElementById("cameraAddress").value.trim(),
      port: document.getElementById("cameraPort").value
        ? Number(document.getElementById("cameraPort").value)
        : null,
      mode: "ros",
      ros_topic: "",
      username: document.getElementById("cameraUsername").value.trim(),
      password: document.getElementById("cameraPassword").value,
      insecure_tls: document.getElementById("cameraInsecureTLS").checked,
    };
  }

  async function discoverROSTopics() {
    const payload = rosInputPayload();
    if (!payload.address) {
      setFormMessage(t("camera.invalidAddress"), "error");
      document.getElementById("cameraAddress").focus();
      return;
    }
    discoverROSTopicsButton.disabled = true;
    rosDiscoveryStatus.textContent = t("camera.rosDiscovering");
    try {
      const discovery = await fetchJSON("/api/ros/discover", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      const topics = Array.isArray(discovery.topics) ? discovery.topics : [];
      cameraROSTopic.replaceChildren();
      const auto = document.createElement("option");
      auto.value = "";
      auto.textContent = t("camera.rosTopicAuto");
      cameraROSTopic.appendChild(auto);
      topics.forEach((topic) => {
        const option = document.createElement("option");
        option.value = topic.name;
        const publishers = Array.isArray(topic.publishers) ? topic.publishers.length : 0;
        option.textContent = `${topic.name}${topic.ambiguous ? ` · ${t("camera.rosAmbiguous")}` : publishers ? ` · ${t("camera.rosPublishers", { n: publishers })}` : ""}`;
        option.disabled = Boolean(topic.ambiguous);
        option.selected = topic.name === discovery.current_topic && !topic.ambiguous;
        cameraROSTopic.appendChild(option);
      });
      rosDiscoveryStatus.textContent = topics.length
        ? t("camera.rosDiscovered", { n: topics.length })
        : t("camera.rosNone");
      if (topics.length) setFormMessage(t("camera.rosDiscoveryReady"), "ok");
    } catch (error) {
      rosDiscoveryStatus.textContent = `${t("camera.rosDiscoverFailed")}: ${error.message}`;
      setFormMessage(error.message, "error");
    } finally {
      discoverROSTopicsButton.disabled = false;
    }
  }

  function stopQRScanner(updateStatus = true) {
    qrScanToken += 1;
    clearTimeout(qrScanTimer);
    qrScanTimer = null;
    if (qrMediaStream) {
      qrMediaStream.getTracks().forEach((track) => track.stop());
      qrMediaStream = null;
    }
    qrVideo.srcObject = null;
    scanner.hidden = true;
    if (updateStatus) qrStatus.textContent = t("camera.scanStopped");
  }

  function parseCameraQR(rawValue) {
    let raw = String(rawValue || "").trim();
    if (!raw) throw new Error(t("camera.invalidQR"));
    let metadata = {};

    if (raw.startsWith("{")) {
      try {
        metadata = JSON.parse(raw);
      } catch (_) {
        throw new Error(t("camera.invalidQR"));
      }
      if (!metadata || typeof metadata !== "object" || Array.isArray(metadata)) {
        throw new Error(t("camera.invalidQR"));
      }
      raw = String(metadata.url || metadata.address || metadata.server || "").trim();
    } else if (/^farmguard:\/\//i.test(raw)) {
      const link = new URL(raw);
      metadata = {
        url: link.searchParams.get("url") || link.searchParams.get("address"),
        name: link.searchParams.get("name") || "",
        port: link.searchParams.get("port") || "",
        mode: link.searchParams.get("mode") || "",
        username: link.searchParams.get("username") || "",
        password: link.searchParams.get("password") || "",
      };
      raw = String(metadata.url || "").trim();
    }

    if (!raw) throw new Error(t("camera.invalidQR"));
    if (!raw.includes("://")) raw = `http://${raw}`;
    let parsed;
    try {
      parsed = new URL(raw);
    } catch (_) {
      throw new Error(t("camera.invalidQR"));
    }
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
      throw new Error(t("camera.invalidQR"));
    }
    if (parsed.username || parsed.password || parsed.hash) {
      throw new Error(t("camera.invalidQR"));
    }
    const port = String(metadata.port || parsed.port || (parsed.protocol === "https:" ? "443" : "8080"));
    const path = parsed.pathname === "/" ? "" : parsed.pathname.replace(/\/+$/, "");
    return {
      address: `${parsed.protocol}//${parsed.host}${path}${parsed.search}`,
      port,
      name: String(metadata.name || metadata.device_name || "").slice(0, 60),
      mode: ["auto", "detector", "mjpeg", "ros"].includes(metadata.mode) ? metadata.mode : "auto",
      username: String(metadata.username || "").slice(0, 120),
      password: String(metadata.password || "").slice(0, 256),
    };
  }

  function applyScannedCamera(value) {
    const camera = parseCameraQR(value);
    if (camera.name) document.getElementById("cameraName").value = camera.name;
    document.getElementById("cameraAddress").value = camera.address;
    document.getElementById("cameraPort").value = camera.port;
    cameraMode.value = camera.mode;
    document.getElementById("cameraUsername").value = camera.username;
    document.getElementById("cameraPassword").value = camera.password;
    document.getElementById("cameraInsecureTLS").checked =
      camera.address.startsWith("https://") && /(^|\.)local$|^https:\/\/\d+\.\d+\.\d+\.\d+/i.test(camera.address);
    stopQRScanner();
    syncCameraModeFields();
    setFormMessage(t("camera.scanFound"), "ok");
  }

  async function scanLoop(token, detector) {
    if (token !== qrScanToken || scanner.hidden) return;
    try {
      if (qrVideo.readyState >= HTMLMediaElement.HAVE_CURRENT_DATA) {
        const codes = await detector.detect(qrVideo);
        if (codes.length && codes[0].rawValue) {
          applyScannedCamera(codes[0].rawValue);
          return;
        }
      }
    } catch (_) {
      // A transient detector failure should not close the camera scanner.
    }
    qrScanTimer = setTimeout(() => scanLoop(token, detector), 260);
  }

  async function startQRScanner() {
    setFormMessage();
    if (!("BarcodeDetector" in window)) {
      setFormMessage(t("camera.qrUnsupported"), "error");
      document.getElementById("cameraAddress").focus();
      return;
    }
    if (!navigator.mediaDevices?.getUserMedia) {
      setFormMessage(t("camera.cameraUnavailable"), "error");
      return;
    }

    stopQRScanner(false);
    scanner.hidden = false;
    qrStatus.textContent = t("camera.scanStarting");
    try {
      qrMediaStream = await navigator.mediaDevices.getUserMedia({
        audio: false,
        video: { facingMode: { ideal: "environment" } },
      });
      qrVideo.srcObject = qrMediaStream;
      await qrVideo.play();
      let detector;
      try {
        detector = new window.BarcodeDetector({ formats: ["qr_code"] });
      } catch (_) {
        detector = new window.BarcodeDetector();
      }
      qrStatus.textContent = t("camera.scanReady");
      const token = ++qrScanToken;
      scanLoop(token, detector);
    } catch (error) {
      stopQRScanner(false);
      setFormMessage(`${t("camera.scanFailed")}: ${error.message}`, "error");
    }
  }

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    event.stopPropagation();
    setFormMessage();
    if (!form.reportValidity()) return;

    const address = document.getElementById("cameraAddress").value.trim();
    if (!address) {
      setFormMessage(t("camera.invalidAddress"), "error");
      document.getElementById("cameraAddress").focus();
      return;
    }
    const payload = {
      name: document.getElementById("cameraName").value.trim(),
      address,
      port: document.getElementById("cameraPort").value
        ? Number(document.getElementById("cameraPort").value)
        : null,
      mode: document.getElementById("cameraMode").value,
      username: document.getElementById("cameraUsername").value.trim(),
      password: document.getElementById("cameraPassword").value,
      insecure_tls: document.getElementById("cameraInsecureTLS").checked,
      ros_topic: cameraMode.value === "ros" ? cameraROSTopic.value : "",
    };
    const label = submitButton.querySelector("span");
    const oldLabel = label.textContent;
    submitButton.disabled = true;
    label.textContent = t("camera.adding");
    setLoading(true);
    try {
      const camera = await fetchJSON("/api/cameras", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      closeDialog();
      await loadCameras();
      await activateCamera(camera.id);
      showToast(t("camera.added", { name: camera.name }));
    } catch (error) {
      setFormMessage(error.message, "error");
    } finally {
      setLoading(false);
      submitButton.disabled = false;
      label.textContent = oldLabel;
    }
  });

  document.getElementById("openAddCamera").addEventListener("click", openDialog);
  document.getElementById("openAddCameraInline").addEventListener("click", openDialog);
  document.getElementById("refreshCameras").addEventListener("click", loadCameras);
  document.getElementById("closeAddCamera").addEventListener("click", closeDialog);
  document.getElementById("cancelAddCamera").addEventListener("click", closeDialog);
  cameraMode.addEventListener("change", syncCameraModeFields);
  discoverROSTopicsButton.addEventListener("click", discoverROSTopics);
  document.getElementById("scanCameraQR").addEventListener("click", startQRScanner);
  document.getElementById("stopCameraQR").addEventListener("click", () => stopQRScanner());
  dialog.addEventListener("close", () => stopQRScanner(false));
  dialog.addEventListener("click", (event) => {
    if (event.target === dialog) closeDialog();
  });

  window.addEventListener("farm:languagechange", () => {
    elements.cameraStrip.__cameraSignature = "";
    renderCameras();
    updateCameraLabels();
    if (lastStatus) renderStatus(lastStatus);
    renderLogs(elements.logList, lastLogs, 8);
    elements.logSummary.textContent = t("common.alertSummary", { n: lastLogs.length });
    startClock(document.getElementById("currentClock"));
  });

  refreshCamera();
  loadCameras();
  setInterval(refreshCamera, 1000);
  setInterval(probeCameras, 15000);

  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) {
      refreshCamera();
      probeCameras();
    }
  });
})();
