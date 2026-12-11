(function () {
  "use strict";

  const {
    apply: applyTranslations,
    getLanguage,
    setLanguage,
    t,
  } = window.FarmI18N;

  const state = {
    lastAlertKey: null,
    audioContext: null,
    notificationRegistration: null,
    account: null,
  };

  function escapeHTML(value) {
    return String(value ?? "")
      .replaceAll("&", "&amp;")
      .replaceAll("<", "&lt;")
      .replaceAll(">", "&gt;")
      .replaceAll('"', "&quot;")
      .replaceAll("'", "&#039;");
  }

  async function fetchJSON(url, options = {}) {
    const {
      timeout = 8000,
      skipAuthRedirect = false,
      allowMislabelledJSON = false,
      ...fetchOptions
    } = options;
    const controller = new AbortController();
    const timeoutId = setTimeout(() => controller.abort(), timeout);
    const response = await fetch(url, {
      cache: "no-store",
      credentials: "same-origin",
      ...fetchOptions,
      signal: controller.signal,
    }).finally(() => clearTimeout(timeoutId));

    if (response.status === 401 && !skipAuthRedirect) {
      const next = `${location.pathname}${location.search}`;
      location.replace(`/login?next=${encodeURIComponent(next)}`);
      throw new Error(t("connection.loginExpired"));
    }

    if (!response.ok) {
      let detail = "";
      try {
        const body = await response.json();
        detail = body.error || body.detail || "";
      } catch (_) {
        detail = response.statusText;
      }
      throw new Error(detail || t("connection.failed", { status: response.status }));
    }
    const contentType = response.headers.get("content-type") || "";
    if (!allowMislabelledJSON && !contentType.toLowerCase().includes("application/json")) {
      throw new Error(t("connection.invalidResponse"));
    }
    try {
      return await response.json();
    } catch (_) {
      throw new Error(t("connection.invalidResponse"));
    }
  }

  async function runDiscovery(endpoint, options = {}) {
    const pollInterval = Number(options.pollInterval) || 700;
    const timeout = Number(options.timeout) || 45000;
    const started = await fetchJSON(endpoint, {
      method: "POST",
      timeout: 10000,
    });
    // Keep compatibility with an older server that returned the scan result
    // directly from POST.
    if (started?.cameras || started?.nodes) return started;
    const jobID = started?.job_id || started?.jobId;
    if (!jobID) throw new Error(t("discovery.invalidJob"));

    const deadline = Date.now() + timeout;
    while (Date.now() < deadline) {
      await new Promise((resolve) => setTimeout(resolve, pollInterval));
      const result = await fetchJSON(
        `${endpoint}?job=${encodeURIComponent(jobID)}`,
        { timeout: 10000 }
      );
      if (result.status === "complete") return result;
      if (result.status === "error" || result.error) {
        throw new Error(result.error || t("discovery.failed"));
      }
    }
    throw new Error(t("discovery.timeout"));
  }

  function showToast(message, type = "info", duration = 4200) {
    let stack = document.querySelector(".toast-stack");
    if (!stack) {
      stack = document.createElement("div");
      stack.className = "toast-stack";
      stack.setAttribute("aria-live", "polite");
      document.body.appendChild(stack);
    }
    const item = document.createElement("div");
    item.className = `toast ${type === "error" ? "error" : ""}`;
    item.textContent = message;
    stack.appendChild(item);
    setTimeout(() => item.remove(), duration);
  }

  function setLoading(visible) {
    let bar = document.querySelector(".loading-line");
    if (!bar) {
      bar = document.createElement("div");
      bar.className = "loading-line";
      bar.setAttribute("aria-hidden", "true");
      document.body.appendChild(bar);
    }
    bar.classList.toggle("visible", Boolean(visible));
  }

  function formatDuration(seconds) {
    const value = Math.max(0, Number(seconds) || 0);
    if (value < 60) return t("common.seconds", { n: Math.floor(value) });
    if (value < 3600) return t("common.minutes", { n: Math.floor(value / 60) });
    if (value < 86400) return t("common.hours", { n: (value / 3600).toFixed(1) });
    return t("common.days", { n: (value / 86400).toFixed(1) });
  }

  function formatDate(value) {
    const date = value instanceof Date ? value : new Date(value);
    if (Number.isNaN(date.getTime())) return t("time.unknown");
    return new Intl.DateTimeFormat(getLanguage(), {
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      hour12: false,
    }).format(date);
  }

  function formatPeople(value) {
    const count = Math.max(0, Number(value) || 0);
    if (getLanguage() === "en") {
      return `${count} ${count === 1 ? "person" : "people"}`;
    }
    return `${count} 人`;
  }

  function alertKey(item) {
    if (item.id !== undefined && item.id !== null) return String(item.id);
    return `${item.time || ""}|${item.snap || item.snapshot || ""}`;
  }

  class AlarmCenter {
    constructor(name) {
      this.name = name;
      this.soundEnabled = localStorage.getItem(`${name}.sound`) !== "0";
      this.notifyEnabled = localStorage.getItem(`${name}.notify`) === "1";
      this.bindGesture();
      this.registerServiceWorker();
    }

    bindGesture() {
      const unlock = () => {
        if (this.soundEnabled) this.ensureAudio();
      };
      document.addEventListener("pointerdown", unlock, { once: true, passive: true });
      document.addEventListener("keydown", unlock, { once: true });
    }

    ensureAudio() {
      if (!state.audioContext) {
        const AudioCtor = window.AudioContext || window.webkitAudioContext;
        if (AudioCtor) state.audioContext = new AudioCtor();
      }
      if (state.audioContext?.state === "suspended") {
        state.audioContext.resume().catch(() => {});
      }
      return state.audioContext;
    }

    beep() {
      if (!this.soundEnabled) return;
      const context = this.ensureAudio();
      if (!context) return;
      const start = context.currentTime;
      [0, 0.22, 0.44].forEach((offset, index) => {
        const oscillator = context.createOscillator();
        const gain = context.createGain();
        oscillator.type = "sine";
        oscillator.frequency.value = index === 2 ? 920 : 760;
        gain.gain.setValueAtTime(0.0001, start + offset);
        gain.gain.exponentialRampToValueAtTime(0.16, start + offset + 0.025);
        gain.gain.exponentialRampToValueAtTime(0.0001, start + offset + 0.16);
        oscillator.connect(gain);
        gain.connect(context.destination);
        oscillator.start(start + offset);
        oscillator.stop(start + offset + 0.18);
      });
    }

    async registerServiceWorker() {
      if (!("serviceWorker" in navigator)) return;
      try {
        state.notificationRegistration = await navigator.serviceWorker.register("/sw.js");
      } catch (_) {
        state.notificationRegistration = null;
      }
    }

    async setNotifyEnabled(enabled) {
      if (!enabled) {
        this.notifyEnabled = false;
        localStorage.setItem(`${this.name}.notify`, "0");
        return false;
      }

      if (!("Notification" in window)) {
        showToast(t("notify.unsupported"), "error");
        this.notifyEnabled = false;
        localStorage.setItem(`${this.name}.notify`, "0");
        return false;
      }

      let permission = Notification.permission;
      if (permission === "default") permission = await Notification.requestPermission();
      if (permission !== "granted") {
        showToast(t("notify.permission"), "error");
        this.notifyEnabled = false;
        localStorage.setItem(`${this.name}.notify`, "0");
        return false;
      }

      this.notifyEnabled = true;
      localStorage.setItem(`${this.name}.notify`, "1");
      if (!state.notificationRegistration && "serviceWorker" in navigator) {
        await this.registerServiceWorker();
      }
      return true;
    }

    setSoundEnabled(enabled) {
      this.soundEnabled = Boolean(enabled);
      localStorage.setItem(`${this.name}.sound`, enabled ? "1" : "0");
      if (enabled) this.ensureAudio();
    }

    async notify(item) {
      if (!this.notifyEnabled) return;
      const title = t("alerts.notificationTitle");
      const options = {
        body: t("alerts.notificationBody", { time: item.time || t("common.justNow") }),
        icon: "/assets/farm-guardian-mark.png?v=1.19.0-ui-74",
        badge: "/assets/farm-guardian-mark.png?v=1.19.0-ui-74",
        tag: `farm-intrusion-${alertKey(item)}`,
        renotify: true,
        data: {
          url: item.camera_id
            ? `/monitor?camera=${encodeURIComponent(item.camera_id)}`
            : "/monitor",
        },
      };
      try {
        const registration = state.notificationRegistration ||
          (navigator.serviceWorker && await navigator.serviceWorker.ready);
        if (registration) {
          await registration.showNotification(title, options);
        } else {
          const notification = new Notification(title, options);
          notification.onclick = () => {
            window.focus();
            location.href = options.data.url;
          };
        }
      } catch (error) {
        console.warn(t("notify.failed"), error);
      }
    }

    async trigger(item = {}, test = false) {
      this.beep();
      await this.notify({
        time: test ? formatDate(new Date()) : item.time,
      });
      showToast(test ? t("alerts.testDone") : t("alerts.newIntrusion"));
    }

    processLogs(list) {
      if (!Array.isArray(list) || list.length === 0) {
        if (state.lastAlertKey === null) state.lastAlertKey = "";
        return 0;
      }

      const newest = list[0];
      const newestKey = alertKey(newest);
      if (state.lastAlertKey === null) {
        state.lastAlertKey = newestKey;
        return 0;
      }
      if (newestKey === state.lastAlertKey) return 0;

      const fresh = [];
      for (const item of list) {
        if (alertKey(item) === state.lastAlertKey) break;
        fresh.push(item);
      }
      state.lastAlertKey = newestKey;
      fresh.slice(0, 3).reverse().forEach((item) => {
        this.beep();
        this.notify(item);
        showToast(t("alerts.intrusionToast", { time: item.time || t("common.justNow") }));
      });
      return fresh.length;
    }

    resetBaseline() {
      state.lastAlertKey = null;
    }
  }

  function bindAlarmControls(alarm, soundInput, notifyInput, testButton) {
    if (soundInput) {
      soundInput.checked = alarm.soundEnabled;
      soundInput.addEventListener("change", () => alarm.setSoundEnabled(soundInput.checked));
    }
    if (notifyInput) {
      notifyInput.checked = alarm.notifyEnabled;
      notifyInput.addEventListener("change", async () => {
        notifyInput.checked = await alarm.setNotifyEnabled(notifyInput.checked);
      });
    }
    if (testButton) {
      testButton.addEventListener("click", () => alarm.trigger({}, true));
    }
  }

  function attachStream(img, overlay, source = "") {
    if (!img) return;
    if (!img.__farmStreamState) {
      const state = {
        source: source || img.getAttribute("src") || "/stream",
        overlay,
        retryTimer: null,
        frameProbe: null,
      };
      img.__farmStreamState = state;

      state.load = () => {
        clearTimeout(state.retryTimer);
        state.retryTimer = null;
        img.classList.remove("is-offline");
        state.overlay?.classList.add("hidden");
      };
      state.error = () => {
        img.classList.add("is-offline");
        state.overlay?.classList.remove("hidden");
        clearTimeout(state.retryTimer);
        state.retryTimer = setTimeout(() => {
          const separator = state.source.includes("?") ? "&" : "?";
          img.src = `${state.source}${separator}retry=${Date.now()}`;
        }, 5000);
      };
      state.probe = setInterval(() => {
        if (!img.classList.contains("is-offline") && img.naturalWidth > 0) {
          state.overlay?.classList.add("hidden");
        }
      }, 1200);
      img.addEventListener("load", state.load);
      img.addEventListener("error", state.error);
      window.addEventListener("pagehide", () => {
        clearInterval(state.probe);
        clearTimeout(state.retryTimer);
      }, { once: true });
    }

    const state = img.__farmStreamState;
    if (overlay) state.overlay = overlay;
    if (source) setStreamSource(img, source);
  }

  function setStreamSource(img, source) {
    if (!img) return;
    if (!img.__farmStreamState) {
      attachStream(img, null, source);
      return;
    }
    const state = img.__farmStreamState;
    const next = String(source || "/stream");
    if (state.source === next && !img.classList.contains("is-offline")) return;
    state.source = next;
    clearTimeout(state.retryTimer);
    state.retryTimer = null;
    img.classList.remove("is-offline");
    state.overlay?.classList.add("hidden");
    const separator = next.includes("?") ? "&" : "?";
    img.src = `${next}${separator}v=${Date.now()}`;
  }

  function cameraAPI(cameraId, action) {
    return `/api/cameras/${encodeURIComponent(cameraId)}/${action}`;
  }

  function rewriteCameraSnapshots(cameraId, list) {
    if (!Array.isArray(list)) return [];
    return list.map((item) => {
      const annotated = { ...item, camera_id: cameraId };
      const original = item?.snapshot || item?.snap || "";
      if (!original) return annotated;
      let path = String(original);
      try {
        if (/^https?:\/\//i.test(path)) path = new URL(path).pathname;
      } catch (_) {
        return annotated;
      }
      path = path.replace(/^\/+/, "").replace(/^snap\//, "");
      if (!path || path.includes("..")) return annotated;
      const encoded = path.split("/").map((part) => encodeURIComponent(part)).join("/");
      return {
        ...annotated,
        snap: `snap/${encoded}`,
        snapshot: cameraAPI(cameraId, `snap/${encoded}`),
      };
    });
  }

  function getSelectedCameraID() {
    return localStorage.getItem("farm.camera_id") || "";
  }

  function setSelectedCameraID(cameraId) {
    if (cameraId) localStorage.setItem("farm.camera_id", String(cameraId));
    else localStorage.removeItem("farm.camera_id");
  }

  function renderLogs(container, list, limit = 12) {
    if (!container) return;
    const visible = Array.isArray(list) ? list.slice(0, limit) : [];
    const signature = `${getLanguage()}|${JSON.stringify(visible)}`;
    if (container.__farmLogSignature === signature) return;
    container.__farmLogSignature = signature;
    container.replaceChildren();
    if (visible.length === 0) {
      const empty = document.createElement("div");
      empty.className = "empty-state";
      const heading = document.createElement("strong");
      heading.textContent = t("alerts.emptyTitle");
      const body = document.createElement("span");
      body.textContent = t("alerts.emptyBody");
      empty.append(heading, body);
      container.appendChild(empty);
      return;
    }

    visible.forEach((item) => {
      const snapshot = item.snapshot || (item.snap ? `/${String(item.snap).replace(/^\/+/, "")}` : "");
      const row = document.createElement(snapshot ? "a" : "div");
      row.className = "log-item";
      if (snapshot) {
        row.href = snapshot;
        row.target = "_blank";
        row.rel = "noopener";
        row.title = t("alerts.openScreenshot");
      }

      const thumb = document.createElement("div");
      thumb.className = "log-thumb";
      if (snapshot) {
        const image = document.createElement("img");
        image.src = snapshot;
        image.alt = t("alerts.screenshotAlt");
        image.loading = "lazy";
        thumb.appendChild(image);
      } else {
        thumb.textContent = "!";
      }

      const main = document.createElement("div");
      main.className = "log-main";
      const title = document.createElement("strong");
      title.textContent = t("alerts.personIntrusion");
      const time = document.createElement("span");
      time.textContent = item.time || t("common.unknownTime");
      main.append(title, time);

      const side = document.createElement("div");
      side.className = "log-side";
      const count = document.createElement("b");
      count.textContent = formatPeople(item.count);
      const hint = document.createElement("span");
      hint.textContent = snapshot ? t("alerts.viewScreenshot") : t("alerts.noScreenshot");
      side.append(count, hint);

      row.append(thumb, main, side);
      container.appendChild(row);
    });
  }

  function startClock(element) {
    if (!element) return;
    if (element.__farmClockTimer) clearInterval(element.__farmClockTimer);
    const tick = () => {
      element.textContent = new Intl.DateTimeFormat(getLanguage(), {
        month: "2-digit",
        day: "2-digit",
        weekday: "short",
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
        hour12: false,
      }).format(new Date());
    };
    tick();
    element.__farmClockTimer = setInterval(tick, 1000);
  }

  function setTheme(theme) {
    const next = theme === "dark" ? "dark" : "light";
    document.documentElement.dataset.theme = next;
    document.documentElement.style.colorScheme = next;
    localStorage.setItem("farm.theme", next);
    document.querySelector('meta[name="theme-color"]')?.setAttribute(
      "content",
      next === "dark" ? "#1a211c" : "#f7f0dc"
    );
    const button = document.getElementById("themeToggle");
    if (button) {
      button.dataset.theme = next;
      button.title = t(next === "dark" ? "prefs.light" : "prefs.dark");
      button.setAttribute("aria-label", button.title);
    }
  }

  function initMobileSettingsMenu() {
    const tools = document.querySelector(".topbar-tools");
    const loginPreferences = document.querySelector(".login-preferences");
    let panel = document.querySelector(".preference-actions") || loginPreferences;
    if (!panel || (!tools && !loginPreferences)) return;

    const button = document.createElement("button");
    button.type = "button";
    button.className = "mobile-settings-toggle icon-button";
    button.setAttribute("aria-label", t("prefs.settings"));
    button.setAttribute("data-i18n-aria", "prefs.settings");
    button.setAttribute("aria-expanded", "false");
    button.innerHTML = `<span class="mobile-settings-lines" aria-hidden="true"><span></span><span></span><span></span></span>`;

    if (loginPreferences) {
      const menuPanel = document.createElement("div");
      menuPanel.className = "mobile-settings-menu-panel";
      while (loginPreferences.firstChild) menuPanel.appendChild(loginPreferences.firstChild);
      loginPreferences.replaceChildren(button, menuPanel);
      panel = menuPanel;
    } else {
      tools.insertBefore(button, panel);
    }
    if (!panel.id) panel.id = "mobileSettingsPanel";
    button.setAttribute("aria-controls", panel.id);

    const languageControl = panel.querySelector(".language-control");
    if (languageControl && !languageControl.querySelector(".mobile-setting-label")) {
      const label = document.createElement("span");
      label.className = "mobile-setting-label";
      label.dataset.i18n = "prefs.language";
      languageControl.prepend(label);
    }
    const languageSelect = languageControl?.querySelector("select");
    if (languageSelect && !languageControl.querySelector(".mobile-language-toggle")) {
      const languageButton = document.createElement("button");
      languageButton.type = "button";
      languageButton.className = "mobile-language-toggle";
      const updateLanguageButton = () => {
        languageButton.textContent = getLanguage() === "zh-CN" ? "中文 ⇄ EN" : "EN ⇄ 中文";
        languageButton.setAttribute("aria-label", t("prefs.language"));
      };
      languageButton.addEventListener("click", (event) => {
        event.preventDefault();
        event.stopPropagation();
        const nextLanguage = getLanguage() === "zh-CN" ? "en" : "zh-CN";
        languageSelect.value = nextLanguage;
        setLanguage(nextLanguage);
        setTheme(document.documentElement.dataset.theme);
        updateLanguageButton();
      });
      languageControl.appendChild(languageButton);
      updateLanguageButton();
      window.addEventListener("farm:languagechange", updateLanguageButton);
    }
    const themeButton = panel.querySelector("#themeToggle");
    if (themeButton && !themeButton.querySelector(".mobile-setting-label")) {
      const label = document.createElement("span");
      label.className = "mobile-setting-label";
      label.dataset.i18n = "prefs.theme";
      themeButton.appendChild(label);
    }
    panel.querySelectorAll("[data-action=\"logout\"]").forEach((logoutButton) => {
      if (logoutButton.querySelector(".mobile-setting-label")) return;
      const label = document.createElement("span");
      label.className = "mobile-setting-label";
      label.dataset.i18n = "user.logout";
      logoutButton.appendChild(label);
    });

    const setOpen = (open) => {
      document.body.classList.toggle("mobile-settings-open", open);
      button.setAttribute("aria-expanded", String(open));
    };
    button.addEventListener("click", (event) => {
      event.stopPropagation();
      setOpen(!document.body.classList.contains("mobile-settings-open"));
    });
    document.addEventListener("pointerdown", (event) => {
      if (!document.body.classList.contains("mobile-settings-open")) return;
      if (button.contains(event.target) || panel.contains(event.target)) return;
      setOpen(false);
    }, true);
    document.addEventListener("keydown", (event) => {
      if (event.key === "Escape") setOpen(false);
    });
    panel.addEventListener("click", (event) => {
      if (event.target.closest("a, .version-link, [data-action=logout]")) {
        setOpen(false);
      }
    });
    window.addEventListener("resize", () => {
      if (window.innerWidth > 720) setOpen(false);
    });
  }

  function initPreferences() {
    const themeButton = document.getElementById("themeToggle");
    const languageSelect = document.getElementById("languageSelect");
    if (languageSelect) {
      languageSelect.value = getLanguage();
      languageSelect.setAttribute("aria-label", t("prefs.language"));
      languageSelect.addEventListener("change", () => {
        setLanguage(languageSelect.value);
        setTheme(document.documentElement.dataset.theme);
      });
    }
    if (themeButton) {
      const initialTheme = document.documentElement.dataset.theme === "dark" ? "dark" : "light";
      setTheme(initialTheme);
      themeButton.addEventListener("click", () => {
        setTheme(document.documentElement.dataset.theme === "dark" ? "light" : "dark");
      });
    }
    applyTranslations();
  }

  function getDeviceIdentity() {
    let deviceId = localStorage.getItem("farm.device_id");
    if (!deviceId) {
      deviceId = window.crypto?.randomUUID?.() ||
        `device-${Date.now()}-${Math.random().toString(36).slice(2)}`;
      localStorage.setItem("farm.device_id", deviceId);
    }
    return {
      device_id: deviceId,
      device_name: localStorage.getItem("farm.device_name") || "",
    };
  }

  function saveDeviceName(name) {
    const trimmed = String(name || "").trim();
    if (trimmed) localStorage.setItem("farm.device_name", trimmed.slice(0, 80));
  }

  async function hydrateAccount() {
    const names = document.querySelectorAll("[data-user-name]");
    if (!names.length) return null;
    try {
      const me = await fetchJSON("/api/auth/me", { skipAuthRedirect: true });
      state.account = me;
      names.forEach((element) => {
        element.textContent = me.user || "";
      });
      return me;
    } catch (_) {
      return null;
    }
  }

  async function logout() {
    try {
      await fetchJSON("/api/auth/logout", {
        method: "POST",
        skipAuthRedirect: true,
      });
    } catch (_) {
      // The local session is cleared even if the network is unavailable.
    }
    location.replace("/login");
  }

  function bindLogout() {
    document.querySelectorAll('[data-action="logout"]').forEach((button) => {
      button.addEventListener("click", logout);
    });
  }


  const versionNotice = {
    release: null,
    news: null,
    dialog: null,
    button: null,
    lastFetchedAt: 0,
  };

  const hugoAPIs = {
    version: {
      remote: "https://yuoek.icu/api/farmhome/version/",
      local: "/api/version",
    },
    news: {
      remote: "https://yuoek.icu/api/farmhome/news/",
      local: "/api/news",
    },
  };

  async function fetchHugoJSON(endpoint) {
    try {
      return await fetchJSON(endpoint.remote, {
        timeout: 10000,
        skipAuthRedirect: true,
        allowMislabelledJSON: true,
      });
    } catch (remoteError) {
      console.warn("Hugo API 直连失败，回退到本地接口", endpoint.remote, remoteError);
      return fetchJSON(endpoint.local, {
        timeout: 10000,
        skipAuthRedirect: true,
      });
    }
  }

  try {
    const cached = JSON.parse(localStorage.getItem("farm.version_cache") || "null");
    if (cached && typeof cached === "object") {
      versionNotice.release = cached.release || null;
      versionNotice.news = cached.news || null;
      versionNotice.lastFetchedAt = Number(cached.fetchedAt) || 0;
    }
  } catch (_) {
    localStorage.removeItem("farm.version_cache");
  }

  function cacheVersionNotice() {
    try {
      localStorage.setItem("farm.version_cache", JSON.stringify({
        release: versionNotice.release,
        news: versionNotice.news,
        fetchedAt: versionNotice.lastFetchedAt,
      }));
    } catch (_) {
      // Version content still works when browser storage is unavailable.
    }
  }

  function applyNewsToPages(news) {
    if (!news?.title) return;
    [["homeTitle", news.title], ["homeSubtitle", news.news || ""],
      ["monitorPageTitle", news.subtitle || news.title], ["monitorSubtitle", news.subnews || news.news || ""]]
      .forEach(([id, value]) => {
        const element = document.getElementById(id);
        if (!element) return;
        element.removeAttribute("data-i18n");
        element.textContent = value;
      });
  }

  function getNews() {
    return versionNotice.news;
  }

  const siteStartedYear = "2026";
  let runtimeFooterTimer = null;

  const siteRuntimeState = {
    startedAt: null,
    startedAtText: "",
  };

  function cachedSiteStart() {
    const raw = localStorage.getItem("farm.site_started_at");
    if (!raw) return null;
    const parsed = new Date(raw);
    return Number.isNaN(parsed.getTime()) ? null : parsed;
  }

  function setSiteStart(value) {
    const parsed = value instanceof Date ? value : new Date(value);
    if (Number.isNaN(parsed.getTime())) return false;
    siteRuntimeState.startedAt = parsed;
    siteRuntimeState.startedAtText = parsed.toISOString();
    localStorage.setItem("farm.site_started_at", siteRuntimeState.startedAtText);
    return true;
  }

  async function refreshSiteRuntime() {
    if (!siteRuntimeState.startedAt) setSiteStart(cachedSiteStart() || new Date());
    try {
      const runtime = await fetchJSON("/api/site-runtime", {
        timeout: 5000,
        skipAuthRedirect: true,
      });
      if (runtime?.started_at) setSiteStart(runtime.started_at);
    } catch (_) {
      // Keep the cached start if the public runtime endpoint is unavailable.
    }
  }

  function formatSiteDuration(now = new Date()) {
    if (!siteRuntimeState.startedAt) setSiteStart(cachedSiteStart() || now);
    const totalSeconds = Math.max(
      0,
      Math.floor((now.getTime() - siteRuntimeState.startedAt.getTime()) / 1000)
    );
    return {
      days: String(Math.floor(totalSeconds / 86400)).padStart(2, "0"),
      hours: String(Math.floor((totalSeconds % 86400) / 3600)).padStart(2, "0"),
      minutes: String(Math.floor((totalSeconds % 3600) / 60)).padStart(2, "0"),
      seconds: String(totalSeconds % 60).padStart(2, "0"),
    };
  }

  function ensureRuntimeFooter() {
    let footer = document.querySelector(".site-runtime-footer");
    if (footer?.dataset.ready === "true") return footer;
    if (!footer) footer = document.querySelector(".login-footer");
    if (!footer) {
      footer = document.createElement("footer");
      const pageCanvas = document.querySelector("main.page");
      (pageCanvas || document.body).appendChild(footer);
    }
    footer.classList.add("site-runtime-footer");
    footer.replaceChildren();
    footer.dataset.ready = "true";
    footer.innerHTML = `
      <div class="site-runtime-top">
        <p data-site-copyright></p>
        <span data-site-version></span>
      </div>
      <p class="site-runtime-companion">
        <span data-site-companion></span>
        <time data-site-elapsed>00天 00小时 00分 00秒</time>
      </p>`;
    return footer;
  }

  function renderRuntimeFooter() {
    const footer = ensureRuntimeFooter();
    const version = versionNotice.release?.versionName || "1.0.0";
    footer.querySelector("[data-site-copyright]").textContent = t("footer.copyright", { year: siteStartedYear });
    footer.querySelector("[data-site-version]").textContent = t("footer.version", { version });
    footer.querySelector("[data-site-companion]").textContent = t("footer.companion");
  }

  function initRuntimeFooter() {
    renderRuntimeFooter();
    refreshSiteRuntime().then(() => {
      const elapsed = document.querySelector("[data-site-elapsed]");
      if (elapsed) elapsed.textContent = t("footer.duration", formatSiteDuration());
    });
    window.addEventListener("farm:languagechange", renderRuntimeFooter);
    const tick = () => {
      const elapsed = document.querySelector("[data-site-elapsed]");
      if (elapsed) {
        elapsed.textContent = t("footer.duration", formatSiteDuration());
        if (siteRuntimeState.startedAtText) elapsed.dateTime = siteRuntimeState.startedAtText;
      }
    };
    tick();
    if (runtimeFooterTimer) window.clearInterval(runtimeFooterTimer);
    runtimeFooterTimer = window.setInterval(tick, 1000);
  }

  function initSharedGardenScene() {
    if (document.querySelector(".atlas-scene")) return;
    const scene = document.createElement("div");
    scene.className = "atlas-scene authenticated-scene";
    scene.setAttribute("aria-hidden", "true");
    scene.innerHTML = `
      <img class="atlas-scene-garden" src="/assets/pug-garden-backdrop.png" alt="">
      <div class="atlas-scene-pug">
        <img src="/assets/farm-guardian-mark.png" alt="">
      </div>
      <span class="atlas-scene-ring atlas-scene-ring-one"></span>
      <span class="atlas-scene-ring atlas-scene-ring-two"></span>
      <span class="atlas-scene-glow"></span>`;
    document.body.prepend(scene);
  }

  function versionSeenKey(release, news) {
    return [
      release?.versionCode ?? "",
      release?.versionName ?? "",
      release?.publishedAt ?? "",
      release?.changelog ?? "",
      news?.title ?? "",
      news?.subtitle ?? "",
      news?.news ?? "",
      news?.subnews ?? "",
      news?.publishedAt ?? "",
    ].join("|");
  }

  function markVersionSeen() {
    if (!versionNotice.release) return;
    localStorage.setItem("farm.version_seen", versionSeenKey(versionNotice.release, versionNotice.news));
  }

  function ensureVersionButton() {
    if (!versionNotice.release && !versionNotice.news) return;
    const updateVersionButton = (button) => {
      const versionText = versionNotice.release
        ? `v${versionNotice.release.versionName}`
        : t("version.newsBadge");
      button.innerHTML = `<span class="mobile-setting-label" data-i18n="prefs.version">${escapeHTML(t("prefs.version"))}</span><span class="version-link-value">${escapeHTML(versionText)}</span>`;
      button.title = t("version.open");
      button.setAttribute("aria-label", t("version.open"));
    };
    if (versionNotice.button) {
      updateVersionButton(versionNotice.button);
      return;
    }
    const button = document.createElement("button");
    button.type = "button";
    button.className = "version-link";
    updateVersionButton(button);
    button.addEventListener("click", () => {
      showVersionNotice();
      window.setTimeout(() => {
        refreshVersionNotice().then(() => {
          if (versionNotice.dialog?.open) showVersionNotice();
        });
      }, 0);
    });

    const target = document.querySelector(".mobile-settings-menu-panel") || document.querySelector(".preference-actions") || document.querySelector(".login-preferences");
    if (!target) return;
    target.prepend(button);
    versionNotice.button = button;
  }

  function ensureVersionDialog() {
    if (versionNotice.dialog) return versionNotice.dialog;
    const dialog = document.createElement("dialog");
    dialog.className = "version-dialog";
    dialog.setAttribute("aria-labelledby", "versionDialogTitle");
    dialog.innerHTML = `
      <article class="version-dialog-card">
        <button class="dialog-close version-dialog-close" type="button" aria-label="${escapeHTML(t("version.close"))}">
          <svg viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path d="m6 6 12 12M18 6 6 18" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"/>
          </svg>
        </button>
        <div class="version-dialog-hero">
          <img src="/assets/farm-guardian-mark.png?v=1.19.0-ui-74" alt="">
          <span class="version-dialog-kicker">${escapeHTML(t("version.badge"))}</span>
        </div>
        <div class="version-dialog-body">
          <span class="eyebrow">${escapeHTML(t("version.eyebrow"))}</span>
          <h2 id="versionDialogTitle">${escapeHTML(t("version.title"))}</h2>
          <div class="version-dialog-meta">
            <strong class="version-number"></strong>
            <span class="version-date"></span>
          </div>
          <section class="version-news" hidden>
            <div class="version-news-head">
              <span>${escapeHTML(t("version.newsLabel"))}</span>
              <time class="version-news-date"></time>
            </div>
            <h3 class="version-news-title"></h3>
            <p class="version-news-content"></p>
          </section>
          <section class="version-notes">
            <h3>${escapeHTML(t("version.notesTitle"))}</h3>
            <div class="version-note-lines"></div>
          </section>
          <div class="version-dialog-actions">
            <button class="button version-dismiss" type="button">${escapeHTML(t("version.close"))}</button>
            <a class="button version-download" href="#" target="_blank" rel="noopener" hidden>${escapeHTML(t("version.download"))}</a>
          </div>
        </div>
      </article>`;
    document.body.appendChild(dialog);
    const dismiss = () => dialog.close();
    dialog.querySelector(".version-dialog-close").addEventListener("click", dismiss);
    dialog.querySelector(".version-dismiss").addEventListener("click", dismiss);
    dialog.addEventListener("click", (event) => {
      if (event.target === dialog) dismiss();
    });
    dialog.addEventListener("close", markVersionSeen);
    versionNotice.dialog = dialog;
    return dialog;
  }

  function showVersionNotice() {
    const release = versionNotice.release;
    const news = versionNotice.news;
    if (!release && !news) return;
    const dialog = ensureVersionDialog();
    dialog.querySelector(".version-number").textContent = release
      ? `FarmHome ${release.versionName}`
      : t("version.newsBadge");
    dialog.querySelector(".version-date").textContent = release?.publishedAt
      ? t("version.published", { date: formatDate(release.publishedAt) })
      : "";

    const newsSection = dialog.querySelector(".version-news");
    newsSection.hidden = !news;
    if (news) {
      dialog.querySelector(".version-news-title").textContent = news.title || "";
      dialog.querySelector(".version-news-content").textContent = news.news || "";
      const newsDate = dialog.querySelector(".version-news-date");
      newsDate.textContent = news.publishedAt ? formatDate(news.publishedAt) : "";
      newsDate.dateTime = news.publishedAt || "";
    }

    const notesSection = dialog.querySelector(".version-notes");
    notesSection.hidden = !release;
    const notes = dialog.querySelector(".version-note-lines");
    notes.replaceChildren();
    String(release?.changelog || "")
      .split(/\n+/)
      .map((line) => line.replace(/^\s*[-*]\s+/, "").trim())
      .filter(Boolean)
      .forEach((line) => {
        const item = document.createElement("p");
        item.textContent = line;
        notes.appendChild(item);
      });
    if (!notes.children.length) {
      const item = document.createElement("p");
      item.textContent = t("version.emptyNotes");
      notes.appendChild(item);
    }
    const download = dialog.querySelector(".version-download");
    if (/^https?:\/\//i.test(release.downloadUrl || "")) {
      download.href = release.downloadUrl;
      download.hidden = false;
    } else {
      download.hidden = true;
      download.removeAttribute("href");
    }
    if (!dialog.open) {
      if (typeof dialog.showModal === "function") dialog.showModal();
      else dialog.setAttribute("open", "");
    }
  }

  let noticeRefreshPromise = null;

  async function refreshVersionNotice() {
    if (noticeRefreshPromise) return noticeRefreshPromise;
    noticeRefreshPromise = (async () => {
      const results = await Promise.allSettled([
        fetchHugoJSON(hugoAPIs.version),
        fetchHugoJSON(hugoAPIs.news),
      ]);
      const release = results[0].status === "fulfilled" && results[0].value?.versionName
        ? results[0].value
        : versionNotice.release;
      const news = results[1].status === "fulfilled" && results[1].value?.title
        ? results[1].value
        : versionNotice.news;
      if (!release && !news) {
        console.info("版本与农棚动态暂不可用", results.map((result) => result.reason));
        return false;
      }
      versionNotice.release = release;
      versionNotice.news = news;
      versionNotice.lastFetchedAt = Date.now();
      cacheVersionNotice();
      renderRuntimeFooter();
      applyNewsToPages(news);
      ensureVersionButton();
      window.dispatchEvent(new CustomEvent("farm:newschange", { detail: news }));
      const seen = localStorage.getItem("farm.version_seen");
      const current = versionSeenKey(versionNotice.release, versionNotice.news);
      if (seen !== current) {
        showVersionNotice();
        return true;
      }
      return false;
    })().finally(() => {
      noticeRefreshPromise = null;
    });
    return noticeRefreshPromise;
  }

  async function initVersionNotice() {
    if (versionNotice.release || versionNotice.news) {
      renderRuntimeFooter();
      applyNewsToPages(versionNotice.news);
      ensureVersionButton();
      if (localStorage.getItem("farm.version_seen") !==
        versionSeenKey(versionNotice.release, versionNotice.news)) {
        showVersionNotice();
      }
    }
    refreshVersionNotice();
    window.setInterval(() => {
      if (!document.hidden) refreshVersionNotice();
    }, 15000);
  }


  const glassSelectState = {
    controllers: [],
    menu: null,
    trigger: null,
    select: null,
  };

  function closeGlassSelect(returnFocus = false) {
    if (!glassSelectState.menu) return;
    const trigger = glassSelectState.trigger;
    if (typeof glassSelectState.menu.hidePopover === "function") {
      try {
        glassSelectState.menu.hidePopover();
      } catch (_) {
        // The menu was already dismissed by the browser.
      }
    }
    glassSelectState.menu.remove();
    glassSelectState.menu = null;
    glassSelectState.trigger = null;
    glassSelectState.select = null;
    if (trigger) {
      trigger.setAttribute("aria-expanded", "false");
      if (returnFocus) trigger.focus();
    }
  }

  function positionGlassSelectMenu(menu, trigger) {
    const rect = trigger.getBoundingClientRect();
    const width = Math.max(rect.width, Math.min(240, window.innerWidth - 16));
    menu.style.position = "fixed";
    menu.style.inset = "auto";
    menu.style.margin = "0";
    menu.style.width = width + "px";
    menu.style.left = Math.max(8, Math.min(rect.left, window.innerWidth - width - 8)) + "px";
    menu.style.visibility = "hidden";
    menu.style.top = "0px";
    const menuRect = menu.getBoundingClientRect();
    let top = rect.bottom + 8;
    if (top + menuRect.height > window.innerHeight - 8) {
      top = Math.max(8, rect.top - menuRect.height - 8);
    }
    menu.style.top = top + "px";
    menu.style.visibility = "visible";
  }

  function openGlassSelect(controller, focusSelected = false) {
    closeGlassSelect();
    controller.sync();
    const menu = document.createElement("div");
    menu.className = "glass-select-menu";
    menu.setAttribute("role", "listbox");
    menu.setAttribute("aria-label", controller.trigger.getAttribute("aria-label") || "");

    controller.select.querySelectorAll("option").forEach((option) => {
      const item = document.createElement("button");
      item.type = "button";
      item.className = "glass-select-option";
      item.setAttribute("role", "option");
      item.disabled = option.disabled;
      item.textContent = option.textContent.trim();
      const selected = option.selected;
      item.setAttribute("aria-selected", String(selected));
      item.classList.toggle("is-selected", selected);
      item.addEventListener("click", () => {
        if (option.disabled) return;
        controller.select.value = option.value;
        controller.select.dispatchEvent(new Event("change", { bubbles: true }));
        controller.sync();
        closeGlassSelect(true);
      });
      menu.appendChild(item);
    });

    if (typeof menu.showPopover === "function") {
      menu.setAttribute("popover", "manual");
    }
    document.body.appendChild(menu);
    if (typeof menu.showPopover === "function") {
      menu.showPopover();
    }
    glassSelectState.menu = menu;
    glassSelectState.trigger = controller.trigger;
    glassSelectState.select = controller.select;
    controller.trigger.setAttribute("aria-expanded", "true");
    positionGlassSelectMenu(menu, controller.trigger);

    menu.addEventListener("keydown", (event) => {
      const items = Array.from(menu.querySelectorAll(".glass-select-option:not(:disabled)"));
      const current = items.indexOf(document.activeElement);
      if (event.key === "Escape") {
        event.preventDefault();
        closeGlassSelect(true);
      } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
        event.preventDefault();
        const direction = event.key === "ArrowDown" ? 1 : -1;
        const next = current < 0
          ? (direction > 0 ? 0 : items.length - 1)
          : (current + direction + items.length) % items.length;
        items[next]?.focus();
      } else if (event.key === "Enter" || event.key === " ") {
        const item = document.activeElement;
        if (item?.classList.contains("glass-select-option") && !item.disabled) {
          event.preventDefault();
          item.click();
        }
      }
    });

    if (focusSelected) {
      const target = menu.querySelector('.glass-select-option[aria-selected="true"]:not(:disabled)') ||
        menu.querySelector(".glass-select-option:not(:disabled)");
      target?.focus();
    }
  }

  function initGlassSelects() {
    document.querySelectorAll("select").forEach((select) => {
      if (select.dataset.glassReady === "true" || select.multiple || select.size > 1) return;
      select.dataset.glassReady = "true";
      select.classList.add("glass-select-source");
      select.tabIndex = -1;
      select.setAttribute("aria-hidden", "true");

      const trigger = document.createElement("button");
      trigger.type = "button";
      trigger.className = "glass-select-trigger";
      trigger.setAttribute("aria-haspopup", "listbox");
      trigger.setAttribute("aria-expanded", "false");
      const value = document.createElement("span");
      value.className = "glass-select-value";
      const chevron = document.createElement("span");
      chevron.className = "glass-select-chevron";
      chevron.setAttribute("aria-hidden", "true");
      chevron.textContent = "⌄";
      trigger.append(value, chevron);
      select.after(trigger);

      const controller = {
        select,
        trigger,
        value,
        sync() {
          const selected = select.selectedOptions[0];
          value.textContent = (selected?.textContent || "").trim();
          trigger.disabled = select.disabled;
          trigger.title = select.title || value.textContent;
          const label = select.getAttribute("aria-label") || value.textContent || select.name || "";
          trigger.setAttribute("aria-label", label);
        },
      };

      trigger.addEventListener("click", (event) => {
        event.preventDefault();
        event.stopPropagation();
        if (glassSelectState.select === select && glassSelectState.menu) {
          closeGlassSelect();
        } else {
          openGlassSelect(controller);
        }
      });

      trigger.addEventListener("keydown", (event) => {
        if (event.key === "ArrowDown" || event.key === "ArrowUp") {
          event.preventDefault();
          openGlassSelect(controller, true);
        } else if (event.key === "Escape") {
          closeGlassSelect(true);
        }
      });

      select.addEventListener("change", () => controller.sync());
      new MutationObserver(() => controller.sync()).observe(select, {
        childList: true,
        subtree: true,
        characterData: true,
        attributes: true,
        attributeFilter: ["disabled", "aria-label", "title"],
      });
      controller.sync();
      glassSelectState.controllers.push(controller);
    });

    document.addEventListener("pointerdown", (event) => {
      if (!glassSelectState.menu) return;
      if (glassSelectState.menu.contains(event.target) || glassSelectState.trigger?.contains(event.target)) return;
      closeGlassSelect();
    }, true);
    window.addEventListener("resize", () => closeGlassSelect());
    window.addEventListener("scroll", () => closeGlassSelect(), true);
    window.addEventListener("farm:languagechange", () => {
      glassSelectState.controllers.forEach((controller) => controller.sync());
    });
    window.setInterval(() => {
      glassSelectState.controllers.forEach((controller) => controller.sync());
    }, 1000);
  }

  initMobileSettingsMenu();
  initPreferences();
  initGlassSelects();
  bindLogout();
  hydrateAccount();
  initSharedGardenScene();
  initRuntimeFooter();
  initVersionNotice();

  window.FarmApp = {
    AlarmCenter,
    alertKey,
    attachStream,
    bindAlarmControls,
    cameraAPI,
    escapeHTML,
    fetchJSON,
    formatDuration,
    formatDate,
    formatPeople,
    getDeviceIdentity,
    getLanguage,
    getNews,
    getSelectedCameraID,
    hydrateAccount,
    logout,
    renderLogs,
    rewriteCameraSnapshots,
    runDiscovery,
    saveDeviceName,
    setSelectedCameraID,
    setLoading,
    setStreamSource,
    setTheme,
    showToast,
    showVersionNotice,
    startClock,
    t,
  };
})();
