(function () {
  "use strict";

  const {
    cameraAPI,
    fetchJSON,
    getSelectedCameraID,
    runDiscovery,
    setLoading,
    showToast,
    t,
  } = window.FarmApp;

  const list = document.getElementById("sourceCameraList");
  const countLabel = document.getElementById("sourceSettingsCount");
  const refreshButton = document.getElementById("refreshCameraSources");
  const discoverButton = document.getElementById("discoverCameraSources");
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

  if (!list || !dialog || !form) return;

  const sources = {
    items: [],
    health: Object.create(null),
    activeId: getSelectedCameraID(),
  };
  let loading = false;
  let probing = false;
  let qrMediaStream = null;
  let qrScanTimer = null;
  let qrScanToken = 0;

  function setFormMessage(message = "", type = "") {
    formMessage.textContent = message;
    formMessage.className = `camera-form-message${type ? ` ${type}` : ""}`;
  }

  function modeLabel(camera) {
    if (camera.mode === "ros") return t("camera.modeROS");
    if (camera.mode === "mjpeg") return t("camera.rawMode");
    return t("camera.detectorMode");
  }

  function renderSources() {
    const count = sources.items.length;
    countLabel.textContent = t(count === 1 ? "camera.countOne" : "camera.count", { n: count });
    const signature = JSON.stringify({
      language: window.FarmI18N?.getLanguage?.(),
      active: sources.activeId,
      items: sources.items.map((camera) => [camera.id, camera.name, camera.url, camera.mode]),
      health: sources.health,
    });
    if (list.__sourceSignature === signature) return;
    list.__sourceSignature = signature;
    list.replaceChildren();

    if (!count) {
      const empty = document.createElement("div");
      empty.className = "node-empty source-empty";
      empty.textContent = t("monitor.noSources");
      list.appendChild(empty);
      return;
    }

    sources.items.forEach((camera) => {
      const card = document.createElement("article");
      card.className = `camera-card${camera.id === sources.activeId ? " active" : ""}`;

      const select = document.createElement("button");
      select.type = "button";
      select.className = "camera-select";
      select.setAttribute("aria-pressed", String(camera.id === sources.activeId));
      select.title = t("camera.openDevice", { name: camera.name });
      select.addEventListener("click", () => {
        sources.activeId = camera.id;
        renderSources();
        window.dispatchEvent(new CustomEvent("farm:switchcamera", {
          detail: { cameraId: camera.id },
        }));
      });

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
      mode.textContent = modeLabel(camera);
      const state = document.createElement("span");
      state.className = "camera-state";
      const dot = document.createElement("span");
      const health = sources.health[camera.id];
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
      list.appendChild(card);
    });
  }

  async function probeSources() {
    if (probing || sources.items.length === 0) return;
    probing = true;
    try {
      await Promise.allSettled(sources.items.map(async (camera) => {
        try {
          const status = await fetchJSON(cameraAPI(camera.id, "status"), { timeout: 5000 });
          if (sources.items.some((item) => item.id === camera.id)) {
            sources.health[camera.id] = status.camera_online !== false;
          }
        } catch (_) {
          if (sources.items.some((item) => item.id === camera.id)) {
            sources.health[camera.id] = false;
          }
        }
      }));
      renderSources();
    } finally {
      probing = false;
    }
  }

  async function loadSources(showErrors = true) {
    if (loading) return;
    loading = true;
    refreshButton.disabled = true;
    try {
      const response = await fetchJSON("/api/cameras");
      sources.items = Array.isArray(response.cameras) ? response.cameras : [];
      sources.activeId = getSelectedCameraID() || sources.items[0]?.id || "";
      const currentIds = new Set(sources.items.map((camera) => camera.id));
      Object.keys(sources.health).forEach((id) => {
        if (!currentIds.has(id)) delete sources.health[id];
      });
      renderSources();
      probeSources();
    } catch (error) {
      list.replaceChildren();
      const empty = document.createElement("div");
      empty.className = "node-empty error";
      empty.textContent = `${t("camera.loadFailed")}: ${error.message}`;
      list.appendChild(empty);
      countLabel.textContent = t("camera.loadFailed");
      if (showErrors) showToast(empty.textContent, "error");
    } finally {
      loading = false;
      refreshButton.disabled = false;
    }
  }

  async function deleteCamera(camera, button) {
    if (!confirm(t("camera.confirmDelete", { name: camera.name }))) return;
    button.disabled = true;
    try {
      await fetchJSON(`/api/cameras/${encodeURIComponent(camera.id)}`, { method: "DELETE" });
      delete sources.health[camera.id];
      sources.items = sources.items.filter((item) => item.id !== camera.id);
      const nextID = sources.items[0]?.id || "";
      const requestedID = camera.id === sources.activeId ? nextID : sources.activeId;
      sources.activeId = requestedID;
      showToast(t("camera.deleted", { name: camera.name }));
      renderSources();
      await loadSources();
      window.dispatchEvent(new CustomEvent("farm:cameraschanged", {
        detail: { cameraId: requestedID },
      }));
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


  async function scanVideoSources() {
    if (typeof runDiscovery === "function") {
      return runDiscovery("/api/cameras/discover");
    }
    const started = await fetchJSON("/api/cameras/discover", {
      method: "POST",
      timeout: 10000,
    });
    if (started?.cameras) return started;
    const jobID = started?.job_id || started?.jobId;
    if (!jobID) throw new Error(t("discovery.invalidJob"));
    const deadline = Date.now() + 45000;
    while (Date.now() < deadline) {
      await new Promise((resolve) => setTimeout(resolve, 700));
      const result = await fetchJSON(
        `/api/cameras/discover?job=${encodeURIComponent(jobID)}`,
        { timeout: 10000 }
      );
      if (result.status === "complete") return result;
      if (result.status === "error" || result.error) {
        throw new Error(result.error || t("discovery.failed"));
      }
    }
    throw new Error(t("discovery.timeout"));
  }

  async function discoverCameraSources() {
    if (!discoverButton) return;
    discoverButton.disabled = true;
    refreshButton.disabled = true;
    discoverButton.textContent = t("camera.discoveringSources");
    setLoading(true);
    try {
      const response = await scanVideoSources();
      const candidates = Array.isArray(response.cameras) ? response.cameras : [];
      if (!candidates.length) {
        showToast(t("camera.discoverNone", { n: Number(response.scanned) || 0 }));
        return;
      }

      const existingResponse = await fetchJSON("/api/cameras");
      const existing = new Set(
        (Array.isArray(existingResponse.cameras) ? existingResponse.cameras : [])
          .map((camera) => String(camera.url || "").toLowerCase())
      );
      const addable = [];
      for (const candidate of candidates) {
        const address = String(candidate.address || "").trim();
        const key = address.toLowerCase();
        if (!address || existing.has(key)) continue;
        existing.add(key);
        addable.push(fetchJSON("/api/cameras", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            name: candidate.name || "",
            address,
            port: Number(candidate.port) || null,
            mode: candidate.mode || "auto",
            ros_topic: candidate.ros_topic || "",
            username: "",
            password: "",
            insecure_tls: address.startsWith("https://"),
          }),
        }));
      }
      const settled = await Promise.allSettled(addable);
      const added = settled
        .filter((result) => result.status === "fulfilled")
        .map((result) => result.value);
      const failed = settled.find((result) => result.status === "rejected");
      const lastError = failed?.reason?.message || "";

      sources.activeId = added[0]?.id || sources.activeId;
      await loadSources();
      if (added.length) {
        window.dispatchEvent(new CustomEvent("farm:cameraschanged", {
          detail: { cameraId: added[0].id },
        }));
        showToast(t("camera.discoverAdded", { n: added.length }));
      } else if (lastError) {
        showToast(`${t("camera.discoverFailed")}: ${lastError}`, "error");
      } else {
        showToast(t("camera.discoverExisting", { n: candidates.length }));
      }
    } catch (error) {
      showToast(`${t("camera.discoverFailed")}: ${error.message}`, "error");
    } finally {
      discoverButton.disabled = false;
      refreshButton.disabled = false;
      discoverButton.textContent = t("camera.discoverSources");
      setLoading(false);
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
      mode: cameraMode.value,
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
      showToast(t("camera.added", { name: camera.name }));
      sources.activeId = camera.id;
      await loadSources();
      window.dispatchEvent(new CustomEvent("farm:cameraschanged", {
        detail: { cameraId: camera.id },
      }));
    } catch (error) {
      setFormMessage(error.message, "error");
    } finally {
      setLoading(false);
      submitButton.disabled = false;
      label.textContent = oldLabel;
    }
  });

  document.getElementById("openAddCamera").addEventListener("click", openDialog);
  discoverButton?.addEventListener("click", discoverCameraSources);
  refreshButton.addEventListener("click", () => loadSources());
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

  window.addEventListener("farm:monitorcamerachanged", (event) => {
    sources.activeId = event.detail?.cameraId || "";
    renderSources();
    loadSources(false);
  });

  window.addEventListener("farm:languagechange", () => {
    list.__sourceSignature = "";
    renderSources();
  });

  loadSources();
  setInterval(probeSources, 15000);
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) loadSources(false);
  });
})();
