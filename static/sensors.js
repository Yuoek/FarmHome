(function () {
  "use strict";

  const {
    escapeHTML,
    fetchJSON,
    t,
  } = window.FarmApp;
  const visibilityKey = "farm.sensors.visible";
  const knownOrder = ["temperature", "humidity", "nh3", "co2", "light", "illumination"];
  const knownColors = {
    temperature: "#d98558",
    humidity: "#6e9fb1",
    nh3: "#9b7bb4",
    co2: "#829364",
    light: "#d1a34e",
    illumination: "#d1a34e",
  };
  const knownIcons = {
    temperature: "T",
    humidity: "H",
    nh3: "NH₃",
    co2: "CO₂",
    light: "L",
    illumination: "L",
  };

  let snapshot = null;
  let loadPromise = null;
  let lastError = "";

  function isVisible() {
    return localStorage.getItem(visibilityKey) !== "0";
  }

  function setVisible(visible) {
    localStorage.setItem(visibilityKey, visible ? "1" : "0");
    document.querySelectorAll("[data-sensor-toggle]").forEach((input) => {
      input.checked = visible;
    });
    render();
    window.dispatchEvent(new CustomEvent("farm:sensorvisibilitychange", {
      detail: { visible },
    }));
    if (visible && !snapshot) load();
  }

  function metricLabel(key) {
    const translationKey = `sensor.metric.${key}`;
    const translated = t(translationKey);
    if (translated !== translationKey) return translated;
    return key.replaceAll("_", " ").replace(/\b\w/g, (character) => character.toUpperCase());
  }

  function metricDigits(key) {
    if (key === "temperature") return 2;
    if (key === "humidity") return 1;
    return 1;
  }

  function numberText(value, digits = 2) {
    const number = Number(value);
    if (!Number.isFinite(number)) return "--";
    return number.toFixed(digits);
  }

  function metricValue(metric, value, digits = metricDigits(metric.key)) {
    return `${numberText(value, digits)}${metric.unit ? ` ${metric.unit}` : ""}`;
  }

  function shortTime(value) {
    const text = String(value || "");
    const match = text.match(/(?:^|\s)(\d{2}:\d{2}:\d{2})$/);
    if (match) return match[1];
    return text || t("time.unknown");
  }

  function sourceText(data) {
    return t("sensor.sourceSummary", {
      source: data.dataset || "Hugo",
      count: data.count || 0,
      interval: data.sample_interval_seconds || 0,
    });
  }

  function bindVisibilityControls() {
    document.querySelectorAll("[data-sensor-toggle]").forEach((input) => {
      input.checked = isVisible();
      if (input.dataset.sensorBound === "1") return;
      input.dataset.sensorBound = "1";
      input.addEventListener("change", () => setVisible(input.checked));
    });
  }

  function orderedMetrics(data) {
    const metrics = Array.isArray(data.metrics) ? data.metrics.slice() : [];
    return metrics.sort((left, right) => {
      const leftIndex = knownOrder.indexOf(left.key);
      const rightIndex = knownOrder.indexOf(right.key);
      return (leftIndex < 0 ? 999 : leftIndex) - (rightIndex < 0 ? 999 : rightIndex);
    });
  }

  function renderMetricCards(data) {
    const container = document.getElementById("sensorMetricGrid");
    if (!container) return;
    const metrics = orderedMetrics(data);
    container.replaceChildren();

    metrics.forEach((metric) => {
      const stats = data.stats?.[metric.key];
      if (!stats) return;
      const card = document.createElement("article");
      card.className = "sensor-metric-card";
      card.dataset.metric = metric.key;
      card.style.setProperty("--metric-color", knownColors[metric.key] || "#87966a");

      const change = Number(stats.change) || 0;
      const changeClass = Math.abs(change) < 0.0001 ? "is-flat" : change > 0 ? "is-up" : "is-down";
      const changeLabel = Math.abs(change) < 0.0001
        ? t("sensor.changeFlat")
        : t(change > 0 ? "sensor.changeUp" : "sensor.changeDown", {
          value: numberText(Math.abs(change), metricDigits(metric.key)),
        });
      card.innerHTML = `
        <div class="sensor-metric-head">
          <span class="sensor-metric-icon" aria-hidden="true">${escapeHTML(knownIcons[metric.key] || "S")}</span>
          <div>
            <strong>${escapeHTML(metricLabel(metric.key))}</strong>
            <small>${escapeHTML(t("sensor.latestValue"))}</small>
          </div>
        </div>
        <div class="sensor-metric-value">
          ${escapeHTML(numberText(stats.latest, metricDigits(metric.key)))}
          <small>${escapeHTML(metric.unit || "")}</small>
        </div>
        <div class="sensor-metric-foot">
          <span><small>${escapeHTML(t("sensor.average"))}</small><strong>${escapeHTML(metricValue(metric, stats.average))}</strong></span>
          <span><small>${escapeHTML(t("sensor.range"))}</small><strong>${escapeHTML(numberText(stats.min, metricDigits(metric.key)))}–${escapeHTML(metricValue(metric, stats.max, metricDigits(metric.key)))}</strong></span>
        </div>
        <span class="sensor-change ${changeClass}">${escapeHTML(changeLabel)}</span>
      `;
      container.appendChild(card);
    });
  }

  function chartMetric(data) {
    const metrics = orderedMetrics(data);
    return metrics.find((metric) => metric.key === "temperature") || metrics[0] || null;
  }

  function readingPoints(data, metric) {
    return (data.readings || [])
      .filter((reading) => Number.isFinite(Number(reading.values?.[metric.key])))
      .map((reading) => ({
        time: reading.time,
        timestamp: Number(reading.timestamp) || 0,
        value: Number(reading.values[metric.key]),
      }));
  }

  function renderTrend(data) {
    const chart = document.getElementById("sensorTrendChart");
    if (!chart) return;
    const metric = chartMetric(data);
    const points = metric ? readingPoints(data, metric) : [];
    if (!metric || points.length < 2) {
      chart.innerHTML = `<text x="24" y="42" class="sensor-chart-empty">${escapeHTML(t("sensor.chartEmpty"))}</text>`;
      return;
    }

    const width = 760;
    const height = 260;
    const padding = { top: 18, right: 22, bottom: 42, left: 58 };
    const innerWidth = width - padding.left - padding.right;
    const innerHeight = height - padding.top - padding.bottom;
    const values = points.map((point) => point.value);
    let minimum = Math.min(...values);
    let maximum = Math.max(...values);
    if (minimum === maximum) {
      minimum -= 1;
      maximum += 1;
    }
    const valuePadding = (maximum - minimum) * 0.12;
    minimum -= valuePadding;
    maximum += valuePadding;
    const xStart = points[0].timestamp || 0;
    const xEnd = points[points.length - 1].timestamp || xStart + points.length - 1;
    const xRange = xEnd - xStart || Math.max(1, points.length - 1);
    const xAt = (point, index) => padding.left +
      ((point.timestamp || xStart + index) - xStart) / xRange * innerWidth;
    const yAt = (value) => padding.top + (maximum - value) / (maximum - minimum) * innerHeight;
    const line = points.map((point, index) => `${index === 0 ? "M" : "L"}${xAt(point, index).toFixed(2)},${yAt(point.value).toFixed(2)}`).join(" ");
    const area = `${line} L${xAt(points[points.length - 1], points.length - 1).toFixed(2)},${(height - padding.bottom).toFixed(2)} L${padding.left},${(height - padding.bottom).toFixed(2)} Z`;
    const grid = [];
    for (let index = 0; index < 4; index += 1) {
      const ratio = index / 3;
      const value = maximum - (maximum - minimum) * ratio;
      const y = padding.top + innerHeight * ratio;
      grid.push(`<line x1="${padding.left}" y1="${y}" x2="${width - padding.right}" y2="${y}" class="sensor-chart-grid-line"/>`);
      grid.push(`<text x="${padding.left - 9}" y="${y + 4}" text-anchor="end" class="sensor-chart-axis-label">${escapeHTML(value.toFixed(metricDigits(metric.key)))}</text>`);
    }
    const labelIndexes = Array.from({ length: 5 }, (_, index) =>
      Math.round(index * (points.length - 1) / 4)
    ).filter((value, index, list) => list.indexOf(value) === index);
    const xLabels = labelIndexes.map((index) => {
      const x = xAt(points[index], index);
      const anchor = index === 0 ? "start" : index === points.length - 1 ? "end" : "middle";
      return `<text x="${x}" y="${height - 14}" text-anchor="${anchor}" class="sensor-chart-axis-label">${escapeHTML(shortTime(points[index].time))}</text>`;
    }).join("");
    const pointDots = points.map((point, index) => {
      const x = xAt(point, index);
      const y = yAt(point.value);
      return `<circle cx="${x}" cy="${y}" r="2.4" class="sensor-chart-point">
        <title>${escapeHTML(`${shortTime(point.time)} · ${metricValue(metric, point.value)}`)}</title>
      </circle>`;
    }).join("");
    const lastPoint = points[points.length - 1];
    const lastX = xAt(lastPoint, points.length - 1);
    const lastY = yAt(lastPoint.value);

    chart.setAttribute("viewBox", `0 0 ${width} ${height}`);
    chart.setAttribute("aria-label", t("sensor.trendAria", {
      metric: metricLabel(metric.key),
      min: metricValue(metric, Math.min(...values)),
      max: metricValue(metric, Math.max(...values)),
    }));
    chart.innerHTML = `
      <defs>
        <linearGradient id="sensorTrendFill" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stop-color="${knownColors[metric.key] || "#87966a"}" stop-opacity="0.34"/>
          <stop offset="100%" stop-color="${knownColors[metric.key] || "#87966a"}" stop-opacity="0.015"/>
        </linearGradient>
      </defs>
      ${grid.join("")}
      <path d="${area}" fill="url(#sensorTrendFill)"/>
      <path d="${line}" fill="none" stroke="${knownColors[metric.key] || "#87966a"}" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"/>
      ${pointDots}
      <circle cx="${lastX}" cy="${lastY}" r="5.5" class="sensor-chart-latest-point" fill="${knownColors[metric.key] || "#87966a"}"/>
      ${xLabels}
      <text x="${lastX - 7}" y="${Math.max(15, lastY - 12)}" text-anchor="end" class="sensor-chart-last-value">${escapeHTML(metricValue(metric, lastPoint.value))}</text>
    `;
  }

  function renderOverview(data) {
    const content = document.getElementById("sensorContent");
    if (!content) return;
    content.hidden = !isVisible();
    const status = document.getElementById("sensorDataStatus");
    const latest = document.getElementById("sensorLatestTime");
    if (status) status.textContent = sourceText(data);
    if (latest) latest.textContent = t("sensor.latestTime", { time: data.to || t("time.unknown") });
    renderMetricCards(data);
    renderTrend(data);
  }

  function renderOverviewError(message) {
    const content = document.getElementById("sensorContent");
    if (content) content.hidden = !isVisible();
    const status = document.getElementById("sensorDataStatus");
    if (status) status.textContent = t("sensor.loadFailed", { detail: message });
    const metricGrid = document.getElementById("sensorMetricGrid");
    if (metricGrid) {
      metricGrid.innerHTML = `<div class="sensor-load-error">${escapeHTML(t("sensor.loadFailed", { detail: message }))}</div>`;
    }
  }

  function renderMonitor(data) {
    const card = document.getElementById("viewerSensorCard");
    if (!card) return;
    const metrics = orderedMetrics(data);
    const temperatureMetric = metrics.find((item) => item.key === "temperature");
    const humidityMetric = metrics.find((item) => item.key === "humidity");
    const values = data.latest?.values || {};
    const temperatureValue = Number(values.temperature);
    if (!temperatureMetric || !Number.isFinite(temperatureValue)) {
      card.hidden = true;
      return;
    }

    card.hidden = !isVisible();
    card.classList.toggle("is-hot", temperatureValue > 25);
    card.classList.toggle("is-cold", temperatureValue < 10);
    card.classList.toggle("is-normal", temperatureValue >= 10 && temperatureValue <= 25);

    const temperature = document.getElementById("viewerTemperature");
    const unit = document.getElementById("viewerTemperatureUnit");
    const humidity = document.getElementById("viewerSensorHumidity");
    const time = document.getElementById("viewerSensorTime");
    if (temperature) temperature.textContent = numberText(temperatureValue, 2);
    if (unit) unit.textContent = temperatureMetric.unit || "°C";
    if (humidity) {
      const humidityValue = Number(values.humidity);
      humidity.textContent = humidityMetric && Number.isFinite(humidityValue)
        ? numberText(humidityValue, 1)
        : "--";
    }
    if (time) time.textContent = shortTime(data.to);
  }

  function render() {
    bindVisibilityControls();
    const overview = document.getElementById("sensorContent");
    if (overview) {
      overview.hidden = !isVisible();
      if (snapshot) renderOverview(snapshot);
      else if (lastError && isVisible()) renderOverviewError(lastError);
    }
    const monitorCard = document.getElementById("viewerSensorCard");
    if (monitorCard) {
      if (snapshot) renderMonitor(snapshot);
      else monitorCard.hidden = true;
    }
  }

  async function load(force = false) {
    if (loadPromise) return loadPromise;
    loadPromise = fetchJSON("/api/sensors", { timeout: 10000 })
      .then((data) => {
        snapshot = data;
        lastError = "";
        render();
        window.dispatchEvent(new CustomEvent("farm:sensorschange", { detail: data }));
        return data;
      })
      .catch((error) => {
        lastError = error.message;
        if (isVisible()) renderOverviewError(error.message);
        return null;
      })
      .finally(() => {
        loadPromise = null;
      });
    return loadPromise;
  }

  function init() {
    bindVisibilityControls();
    render();
    if (isVisible()) load();
    window.addEventListener("farm:languagechange", render);
    window.addEventListener("storage", (event) => {
      if (event.key !== visibilityKey) return;
      bindVisibilityControls();
      render();
      if (isVisible()) load();
    });
    document.addEventListener("visibilitychange", () => {
      if (!document.hidden && isVisible()) load(true);
    });
    window.setInterval(() => {
      if (!document.hidden && isVisible()) load(true);
    }, 3000);
  }

  window.FarmSensors = {
    formatMetric: metricValue,
    isVisible,
    load,
    metricLabel,
    setVisible,
    snapshot: () => snapshot,
  };

  init();
})();
