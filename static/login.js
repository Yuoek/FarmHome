(function () {
  "use strict";

  const { getDeviceIdentity, saveDeviceName, t } = window.FarmApp;
  const loginEntry = document.getElementById("loginEntry");
  const loginPanel = document.getElementById("loginPanel");
  const enterLogin = document.getElementById("enterLogin");
  const backToEntry = document.getElementById("backToEntry");
  const loginView = document.getElementById("loginView");
  const registerView = document.getElementById("registerView");
  const loginTab = document.getElementById("showLogin");
  const registerTab = document.getElementById("showRegister");
  const loginForm = document.getElementById("loginForm");
  const registerForm = document.getElementById("registerForm");
  const loginError = document.getElementById("loginError");
  const registerError = document.getElementById("registerError");
  const loginSubmit = document.getElementById("loginSubmit");
  const registerSubmit = document.getElementById("registerSubmit");
  const password = document.getElementById("password");
  const togglePassword = document.getElementById("togglePassword");
  const identity = getDeviceIdentity();

  document.getElementById("deviceName").value = identity.device_name || "";

  function closeMobileSettingsMenu() {
    document.body.classList.remove("mobile-settings-open");
    document.querySelector(".mobile-settings-toggle")?.setAttribute("aria-expanded", "false");
  }

  function showAuth() {
    closeMobileSettingsMenu();
    loginEntry.hidden = true;
    loginPanel.hidden = false;
    document.body.classList.remove("atlas-entry-mode");
    document.body.classList.add("atlas-auth-mode");
    requestAnimationFrame(() => document.getElementById("username").focus());
  }

  function showEntry() {
    closeMobileSettingsMenu();
    loginEntry.hidden = false;
    loginPanel.hidden = true;
    document.body.classList.remove("atlas-auth-mode");
    document.body.classList.add("atlas-entry-mode");
    requestAnimationFrame(() => enterLogin.focus());
  }

  enterLogin.addEventListener("click", showAuth);
  backToEntry.addEventListener("click", showEntry);

  togglePassword.addEventListener("click", () => {
    const visible = password.type === "text";
    password.type = visible ? "password" : "text";
    togglePassword.textContent = t(visible ? "login.showPassword" : "login.hidePassword");
    togglePassword.setAttribute(
      "aria-label",
      t(visible ? "login.showPassword" : "login.hidePassword"),
    );
  });

  function safeNext() {
    const value = new URLSearchParams(location.search).get("next") || "/";
    if (!value.startsWith("/") || value.startsWith("//") || value.startsWith("/login")) {
      return "/";
    }
    return value;
  }

  function setError(element, message) {
    element.textContent = message;
    element.classList.toggle("visible", Boolean(message));
  }

  function switchMode(mode) {
    const registering = mode === "register";
    loginView.hidden = registering;
    registerView.hidden = !registering;
    loginTab.classList.toggle("active", !registering);
    registerTab.classList.toggle("active", registering);
    loginTab.setAttribute("aria-selected", String(!registering));
    registerTab.setAttribute("aria-selected", String(registering));
    setError(loginError, "");
    setError(registerError, "");
    const target = registering
      ? document.getElementById("registerUsername")
      : document.getElementById("username");
    requestAnimationFrame(() => target.focus());
  }

  function setBusy(button, busy, idleKey, busyKey) {
    button.disabled = busy;
    button.querySelector("span").textContent = t(busy ? busyKey : idleKey);
  }

  async function sendAuth(url, payload) {
    return fetch(url, {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
  }

  async function errorFromResponse(response, fallbackKey) {
    if (response.status === 401) return t("login.invalid");
    if (response.status === 429) return t("login.rateLimited");
    try {
      const body = await response.json();
      return body.error || t(fallbackKey);
    } catch (_) {
      return t(fallbackKey);
    }
  }

  loginTab.addEventListener("click", () => switchMode("login"));
  registerTab.addEventListener("click", () => switchMode("register"));

  loginForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    setError(loginError, "");
    const username = document.getElementById("username").value.trim();
    const passwordValue = password.value;
    if (!username || !passwordValue) {
      setError(loginError, t("login.required"));
      return;
    }

    const deviceName = document.getElementById("deviceName").value.trim();
    setBusy(loginSubmit, true, "login.submit", "login.submitting");
    try {
      const response = await sendAuth("/api/auth/login", {
        username,
        password: passwordValue,
        device_id: identity.device_id,
        device_name: deviceName,
      });
      if (!response.ok) {
        throw new Error(await errorFromResponse(response, "login.genericError"));
      }
      saveDeviceName(deviceName);
      location.replace(safeNext());
    } catch (error) {
      setError(loginError, error.message || t("login.genericError"));
      setBusy(loginSubmit, false, "login.submit", "login.submitting");
      password.focus();
      password.select();
    }
  });

  registerForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    setError(registerError, "");
    const username = document.getElementById("registerUsername").value.trim();
    const passwordValue = document.getElementById("registerPassword").value;
    const confirmValue = document.getElementById("registerConfirm").value;
    if (username.length < 2 || passwordValue.length < 8) {
      setError(registerError, t("register.requirements"));
      return;
    }
    if (passwordValue !== confirmValue) {
      setError(registerError, t("register.passwordMismatch"));
      return;
    }

    setBusy(registerSubmit, true, "register.submit", "register.submitting");
    try {
      const response = await sendAuth("/api/auth/register", {
        username,
        password: passwordValue,
        device_id: identity.device_id,
        device_name: identity.device_name || "",
      });
      if (!response.ok) {
        throw new Error(await errorFromResponse(response, "register.genericError"));
      }
      location.replace(safeNext());
    } catch (error) {
      setError(registerError, error.message || t("register.genericError"));
      setBusy(registerSubmit, false, "register.submit", "register.submitting");
    }
  });
})();
