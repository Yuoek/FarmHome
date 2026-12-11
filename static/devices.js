(function () {
  "use strict";

  const {
    fetchJSON,
    formatDate,
    setLoading,
    showToast,
    startClock,
    t,
  } = window.FarmApp;

  const list = document.getElementById("deviceList");
  const count = document.getElementById("deviceCount");
  const errorBanner = document.getElementById("errorBanner");
  let devices = [];

  startClock(document.getElementById("currentClock"));

  function iconMarkup() {
    return '<svg viewBox="0 0 24 24" fill="none" aria-hidden="true">' +
      '<rect x="4" y="3" width="16" height="13" rx="2.5" stroke="currentColor" stroke-width="1.6"/>' +
      '<path d="M8 20h8M12 16v4" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/>' +
      '</svg>';
  }

  function render() {
    list.replaceChildren();
    count.textContent = t(devices.length === 1 ? "devices.countOne" : "devices.count", {
      n: devices.length,
    });
    if (!devices.length) {
      const empty = document.createElement("div");
      empty.className = "empty-state";
      const title = document.createElement("strong");
      title.textContent = t("devices.empty");
      const body = document.createElement("span");
      body.textContent = t("devices.emptyHint");
      empty.append(title, body);
      list.appendChild(empty);
      return;
    }

    devices.forEach((device) => {
      const card = document.createElement("article");
      card.className = `device-item${device.current ? " current" : ""}`;

      const icon = document.createElement("span");
      icon.className = "device-icon";
      icon.innerHTML = iconMarkup();

      const copy = document.createElement("div");
      copy.className = "device-copy";
      const heading = document.createElement("div");
      heading.className = "device-name";
      const name = document.createElement("strong");
      name.textContent = device.device_name || t("devices.unknownDevice");
      heading.appendChild(name);
      if (device.current) {
        const badge = document.createElement("span");
        badge.className = "current-badge";
        badge.textContent = t("devices.currentBadge");
        heading.appendChild(badge);
      }
      const meta = document.createElement("div");
      meta.className = "device-meta";
      [
        [t("devices.lastSeen"), formatDate(device.last_seen_at)],
        [t("devices.created"), formatDate(device.created_at)],
        [t("devices.expires"), t("common.hours", { n: Math.max(0, Number(device.expires_in_hours) || 0) })],
      ].forEach(([label, value]) => {
        const item = document.createElement("span");
        const small = document.createElement("small");
        small.textContent = label;
        const strong = document.createElement("b");
        strong.textContent = value;
        item.append(small, strong);
        meta.appendChild(item);
      });
      if (device.ip) {
        const ip = document.createElement("code");
        ip.textContent = device.ip;
        meta.appendChild(ip);
      }
      copy.append(heading, meta);

      const revoke = document.createElement("button");
      revoke.className = "button ghost device-revoke";
      revoke.type = "button";
      revoke.textContent = t(device.current ? "devices.revokeCurrent" : "devices.revoke");
      revoke.addEventListener("click", () => revokeDevice(device, revoke));

      card.append(icon, copy, revoke);
      list.appendChild(card);
    });
  }

  async function revokeDevice(device, button) {
    if (device.current && !confirm(t("devices.confirmCurrent"))) return;
    button.disabled = true;
    button.textContent = t("devices.revoking");
    try {
      const result = await fetchJSON(`/api/devices/${encodeURIComponent(device.id)}`, {
        method: "DELETE",
      });
      if (result.current) {
        location.replace("/login");
        return;
      }
      showToast(t("devices.revoked"));
      await loadDevices();
    } catch (error) {
      button.disabled = false;
      button.textContent = t(device.current ? "devices.revokeCurrent" : "devices.revoke");
      showToast(error.message, "error");
    }
  }

  async function loadDevices() {
    setLoading(true);
    try {
      const response = await fetchJSON("/api/devices");
      devices = Array.isArray(response.devices) ? response.devices : [];
      errorBanner.classList.remove("visible");
      render();
    } catch (error) {
      errorBanner.textContent = `${t("devices.loadFailed")}: ${error.message}`;
      errorBanner.classList.add("visible");
    } finally {
      setLoading(false);
    }
  }

  document.getElementById("refreshDevices").addEventListener("click", loadDevices);
  window.addEventListener("farm:languagechange", () => {
    render();
    startClock(document.getElementById("currentClock"));
  });
  loadDevices();
})();
