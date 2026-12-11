(function () {
  "use strict";

  const {
    AlarmCenter,
    cameraAPI,
    fetchJSON,
    formatPeople,
    getSelectedCameraID,
    renderLogs,
    rewriteCameraSnapshots,
    setLoading,
    startClock,
    t,
  } = window.FarmApp;

  const alarm = new AlarmCenter("farm-dashboard");
  const elements = {
    banner: document.getElementById("errorBanner"),
    connectionDot: document.getElementById("connectionDot"),
    connectionText: document.getElementById("connectionText"),
    personCount: document.getElementById("personCount"),
    todayAlerts: document.getElementById("todayAlerts"),
    totalAlerts: document.getElementById("totalAlerts"),
    frameRate: document.getElementById("frameRate"),
    logList: document.getElementById("logList"),
    logSummary: document.getElementById("logSummary"),
    viewAllLogs: document.getElementById("viewAllLogs"),
    alertHistoryDialog: document.getElementById("alertHistoryDialog"),
    alertHistoryList: document.getElementById("alertHistoryList"),
    alertHistorySummary: document.getElementById("alertHistorySummary"),
    alertHistoryDevice: document.getElementById("alertHistoryDevice"),
    closeAlertHistory: document.getElementById("closeAlertHistory"),
    refreshAlertHistory: document.getElementById("refreshAlertHistory"),
    lastAlertCard: document.getElementById("lastAlertCard"),
    lastAlertTitle: document.getElementById("lastAlertTitle"),
    lastAlertTime: document.getElementById("lastAlertTime"),
    alertStateLabel: document.getElementById("alertStateLabel"),
  };

  const cameraState = {
    items: [],
    activeId: "",
  };
  let failures = 0;
  let refreshing = false;
  let lastRenderedEvent = "";
  let lastStatus = null;
  let lastLogs = [];

  startClock(document.getElementById("currentClock"));

  function activeCamera() {
    return cameraState.items.find((camera) => camera.id === cameraState.activeId) || null;
  }

  function setConnection(online, count = 0, rawMode = false) {
    elements.connectionDot.className = `dot ${online ? "online" : ""}`;
    elements.connectionText.textContent = t(
      online
        ? rawMode
          ? "connection.videoOnline"
          : "connection.detecting"
        : rawMode
          ? "connection.videoOffline"
          : "connection.offline"
    );
    elements.banner.classList.toggle("visible", !online && failures >= 2);
    elements.banner.textContent = !online
      ? t(rawMode ? "index.rawOfflineBanner" : "index.offlineBanner", {
        count: count ? t("index.failureCount", { n: count }) : "",
      })
      : "";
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
    renderLogs(elements.logList, [], 8);
    elements.logSummary.textContent = t("alerts.totalSummary", { n: 0 });
    elements.viewAllLogs.textContent = t("alerts.viewAllCount", { n: 0 });
    renderLogs(elements.alertHistoryList, []);
    elements.alertHistorySummary.textContent = t("alerts.historySummary", { n: 0 });
    elements.lastAlertCard.classList.remove("is-alarm");
    elements.lastAlertCard.classList.add("is-clear");
    elements.alertStateLabel.textContent = t("index.allClear");
    elements.lastAlertTitle.textContent = t("index.noIntrusion");
    elements.lastAlertTime.textContent = t("index.detectingArea");
  }

  function setNoCamera() {
    clearDashboard();
    elements.connectionDot.className = "dot";
    elements.connectionText.textContent = t("camera.noneConnected");
    elements.banner.classList.remove("visible");
  }

  function renderStatus(status) {
    lastStatus = status;
    failures = 0;
    const directMode = status.detection_enabled === false;
    const cameraOnline = status.camera_online !== false;
    setConnection(directMode ? cameraOnline : true, failures, directMode);

    const currentlyIntruding = !directMode && Boolean(status.alert_active);
    const persons = Number(status.person_count) || 0;
    const fps = Number(status.fps) || 0;
    elements.personCount.textContent = String(directMode ? 0 : persons);
    elements.todayAlerts.textContent = String(Number(status.alerts_today) || 0);
    elements.totalAlerts.textContent = String(Number(status.total_alerts) || 0);
    elements.frameRate.textContent = dps(fps);
    const personUnit = elements.personCount.parentElement.querySelector("small");
    if (personUnit) personUnit.textContent = t(directMode || persons !== 1 ? "common.unitPeople" : "common.unitPerson");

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
      elements.lastAlertTitle.textContent = t(
        currentlyIntruding ? "index.intrusionFound" : "index.noIntrusion"
      );
      elements.lastAlertTime.textContent = currentlyIntruding
        ? status.last_time || t("common.justNow")
        : t("index.detectingArea");
    }
  }

  function dps(value) {
    return (Number(value) || 0).toFixed(1);
  }

  function renderLogsAndAlarm(list) {
    lastLogs = Array.isArray(list) ? list : [];
    renderAllLogs();
    alarm.processLogs(lastLogs);
  }

  function renderAllLogs() {
    renderLogs(elements.logList, lastLogs, 8);
    elements.logSummary.textContent = t("alerts.totalSummary", { n: lastLogs.length });
    elements.viewAllLogs.textContent = t("alerts.viewAllCount", { n: lastLogs.length });
    renderLogs(elements.alertHistoryList, lastLogs);
    elements.alertHistorySummary.textContent = t("alerts.historySummary", { n: lastLogs.length });
    elements.alertHistoryDevice.textContent = t("alerts.historyDeviceName", {
      name: activeCamera()?.name || t("camera.noneConnected"),
    });
  }

  function openAlertHistory() {
    renderAllLogs();
    if (!elements.alertHistoryDialog.open) elements.alertHistoryDialog.showModal();
  }

  function closeAlertHistory() {
    if (elements.alertHistoryDialog.open) elements.alertHistoryDialog.close();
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
        setConnection(false, failures, activeCamera()?.mode === "mjpeg");
      }
      if (logsResult.status === "fulfilled") {
        renderLogsAndAlarm(rewriteCameraSnapshots(cameraID, logsResult.value));
      }
    } finally {
      refreshing = false;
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
      if (!selected) {
        setNoCamera();
        return;
      }
      await refreshCamera();
    } catch (error) {
      elements.banner.textContent = `${t("camera.loadFailed")}: ${error.message}`;
      elements.banner.classList.add("visible");
      setConnection(false, 2);
    } finally {
      setLoading(false);
    }
  }

  elements.viewAllLogs.addEventListener("click", openAlertHistory);
  elements.closeAlertHistory.addEventListener("click", closeAlertHistory);
  elements.refreshAlertHistory.addEventListener("click", refreshCamera);
  elements.alertHistoryDialog.addEventListener("click", (event) => {
    if (event.target === elements.alertHistoryDialog) closeAlertHistory();
  });

  window.addEventListener("farm:languagechange", () => {
    if (lastStatus) renderStatus(lastStatus);
    renderAllLogs();
    startClock(document.getElementById("currentClock"));
  });

  loadCameras();
  setInterval(refreshCamera, 1000);

  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) {
      refreshCamera();
    }
  });
})();
