(function () {
  "use strict";

  const { fetchJSON, getSelectedCameraID, runDiscovery, setLoading, showToast, t } = window.FarmApp;
  const list = document.getElementById("inferenceNodeList");
  const dialog = document.getElementById("inferenceDialog");
  const form = document.getElementById("inferenceForm");
  const message = document.getElementById("inferenceMessage");
  const saveButton = document.getElementById("saveInference");
  const discoverButton = document.getElementById("discoverInference");
  const scanState = document.getElementById("inferenceScanState");
  const selector = document.getElementById("inferenceSelector");
  const selectionState = document.getElementById("inferenceSelectionState");
  const modelField = document.getElementById("inferenceModelField");
  const modelSelect = document.getElementById("inferenceModel");
  const engines = ["cpu", "npu", "gpu"];
  const fieldIds = {
    cpu: "cpuNodeUrl",
    npu: "npuNodeUrl",
    gpu: "gpuNodeUrl",
  };
  let nodes = [];
  let loading = false;
  let selectedEngine = "none";

  if (!list || !dialog || !form) return;

  function setMessage(text = "", type = "") {
    message.textContent = text;
    message.className = `camera-form-message${type ? ` ${type}` : ""}`;
  }

  function nodeByEngine(engine) {
    return nodes.find((node) => node.engine === engine) || null;
  }

  function selectionStorageKey() {
    const cameraID = getSelectedCameraID() || "default";
    return `farm.inference_engine.${cameraID}`;
  }

  function modelStorageKey(engine) {
    return `farm.inference_model.${engine}`;
  }

  function modelsForEngine(engine) {
    const node = nodeByEngine(engine);
    return Array.isArray(node?.models) ? node.models : [];
  }

  function selectedModelForEngine(engine) {
    const models = modelsForEngine(engine);
    if (!models.length) return "";
    const node = nodeByEngine(engine);
    const stored = localStorage.getItem(modelStorageKey(engine));
    if (stored && models.some((model) => model.id === stored)) return stored;
    if (node?.selected_model && models.some((model) => model.id === node.selected_model)) {
      return node.selected_model;
    }
    return (models.find((model) => model.recommended) || models[0]).id;
  }

  function renderModelSelection() {
    if (!modelField || !modelSelect) return;
    const models = selectedEngine === "none" ? [] : modelsForEngine(selectedEngine);
    modelField.hidden = models.length === 0;
    modelSelect.replaceChildren();
    if (!models.length) return;
    const selected = selectedModelForEngine(selectedEngine);
    models.forEach((model) => {
      const option = document.createElement("option");
      option.value = model.id;
      option.textContent = model.name || model.id;
      option.selected = model.id === selected;
      if (model.file) option.title = model.file;
      modelSelect.appendChild(option);
    });
    localStorage.setItem(modelStorageKey(selectedEngine), selected);
  }

  function syncSelectionForCamera() {
    const stored = localStorage.getItem(selectionStorageKey()) || "none";
    selectedEngine = ["none", "cpu", "npu", "gpu"].includes(stored) ? stored : "none";
    renderSelection();
    renderNodes();
  }

  function selectEngine(engine) {
    if (!["none", "cpu", "npu", "gpu"].includes(engine)) return;
    const node = engine === "none" ? null : nodeByEngine(engine);
    if (engine !== "none" &&
        (!node || !node.available || (engine === "cpu" && node.builtin))) return;
    selectedEngine = engine;
    localStorage.setItem(selectionStorageKey(), engine);
    renderModelSelection();
    renderSelection();
    renderNodes();
    window.dispatchEvent(new CustomEvent("farm:inferenceenginechange", {
      detail: { cameraId: getSelectedCameraID(), engine },
    }));
  }

  function renderSelection() {
    renderModelSelection();
    if (!selector) return;
    selector.querySelectorAll("[data-engine]").forEach((button) => {
      const engine = button.dataset.engine;
      const node = engine === "none" ? null : nodeByEngine(engine);
      const available = engine === "none" ||
        Boolean(node?.available && !(engine === "cpu" && node.builtin));
      const selected = engine === selectedEngine;
      button.disabled = !available;
      button.classList.toggle("is-selected", selected);
      button.setAttribute("aria-checked", String(selected));
      button.title = !available
        ? t("inference.engineUnavailable", { engine: engine.toUpperCase() })
        : engine === "none"
          ? t("inference.noneHint")
          : node?.detail || node?.url || "";
    });

    if (!selectionState) return;
    if (selectedEngine === "none") {
      selectionState.textContent = t("inference.selectionNone");
      selectionState.classList.remove("is-offline");
      return;
    }
    const node = nodeByEngine(selectedEngine);
    if (!node?.available) {
      selectionState.textContent = t("inference.selectionOffline", {
        engine: selectedEngine.toUpperCase(),
      });
      selectionState.classList.add("is-offline");
      return;
    }
    selectionState.textContent = t("inference.selectionActive", {
      engine: selectedEngine.toUpperCase(),
      detail: node.detail || node.url || "",
    });
    selectionState.classList.remove("is-offline");
  }

  function renderNodes() {
    list.replaceChildren();
    if (!nodes.length) {
      const empty = document.createElement("div");
      empty.className = "node-empty";
      empty.textContent = t("inference.empty");
      list.appendChild(empty);
      renderSelection();
      return;
    }

    nodes.forEach((node) => {
      const row = document.createElement("article");
      row.className = `node-item${node.engine === selectedEngine ? " is-selected" : ""}`;
      row.dataset.engine = node.engine;
      const selectable = node.available && !(node.engine === "cpu" && node.builtin);
      row.tabIndex = selectable ? 0 : -1;
      row.setAttribute("role", "button");
      row.setAttribute("aria-disabled", String(!selectable));
      row.title = selectable
        ? t("inference.selectNode", { engine: String(node.engine).toUpperCase() })
        : node.detail || t("inference.offline");
      if (selectable) {
        row.addEventListener("click", () => selectEngine(node.engine));
        row.addEventListener("keydown", (event) => {
          if (event.key === "Enter" || event.key === " ") {
            event.preventDefault();
            selectEngine(node.engine);
          }
        });
      }
      const badge = document.createElement("span");
      badge.className = `node-engine ${node.engine}`;
      badge.textContent = String(node.engine || "").toUpperCase();

      const copy = document.createElement("div");
      copy.className = "node-copy";
      const title = document.createElement("strong");
      title.textContent = node.name || String(node.engine || "").toUpperCase();
      const detail = document.createElement("span");
      detail.textContent = node.builtin
        ? t("inference.builtinDetail")
        : node.url || node.detail || t("inference.unconfigured");
      copy.append(title, detail);

      const state = document.createElement("span");
      state.className = `node-state${node.available ? " online" : ""}`;
      const dot = document.createElement("span");
      dot.className = `dot${node.available ? " online" : ""}`;
      const stateText = document.createElement("span");
      stateText.textContent = node.available
        ? t("inference.online")
        : node.builtin
          ? t("inference.builtin")
          : t("inference.offline");
      state.title = node.detail || "";
      state.append(dot, stateText);

      row.append(badge, copy, state);
      list.appendChild(row);
    });
    renderSelection();
  }

  async function loadNodes(showErrors = true) {
    if (loading) return;
    loading = true;
    try {
      const response = await fetchJSON("/api/inference/nodes", { timeout: 10000 });
      nodes = Array.isArray(response.nodes) ? response.nodes : [];
      const stored = localStorage.getItem(selectionStorageKey()) || "none";
      selectedEngine = ["none", "cpu", "npu", "gpu"].includes(stored) ? stored : "none";
      const cpuNode = nodeByEngine("cpu");
      if (selectedEngine === "cpu" && cpuNode?.builtin) {
        selectedEngine = "none";
        localStorage.setItem(selectionStorageKey(), "none");
      }
      renderNodes();
    } catch (error) {
      list.replaceChildren();
      const empty = document.createElement("div");
      empty.className = "node-empty error";
      empty.textContent = `${t("inference.loadFailed")}: ${error.message}`;
      list.appendChild(empty);
      if (showErrors) showToast(empty.textContent, "error");
    } finally {
      loading = false;
    }
  }

  async function scanInferenceSources() {
    if (typeof runDiscovery === "function") {
      return runDiscovery("/api/inference/discover");
    }
    const started = await fetchJSON("/api/inference/discover", {
      method: "POST",
      timeout: 10000,
    });
    if (started?.nodes) return started;
    const jobID = started?.job_id || started?.jobId;
    if (!jobID) throw new Error(t("discovery.invalidJob"));
    const deadline = Date.now() + 45000;
    while (Date.now() < deadline) {
      await new Promise((resolve) => setTimeout(resolve, 700));
      const result = await fetchJSON(
        `/api/inference/discover?job=${encodeURIComponent(jobID)}`,
        { timeout: 10000 }
      );
      if (result.status === "complete") return result;
      if (result.status === "error" || result.error) {
        throw new Error(result.error || t("discovery.failed"));
      }
    }
    throw new Error(t("discovery.timeout"));
  }

  async function discoverInferenceNodes() {
    if (!discoverButton) return;
    discoverButton.disabled = true;
    discoverButton.textContent = t("inference.discovering");
    scanState.textContent = t("inference.scanning");
    setLoading(true);
    try {
      const response = await scanInferenceSources();
      const candidates = Array.isArray(response.nodes) ? response.nodes : [];
      const scanned = Number(response.scanned) || 0;
      if (!candidates.length) {
        scanState.textContent = t("inference.scanNone", { n: scanned });
        showToast(scanState.textContent);
        return;
      }

      const added = [];
      let existingCount = 0;
      let lastError = "";
      for (const candidate of candidates) {
        const engine = String(candidate.engine || "").toLowerCase();
        if (!["cpu", "npu", "gpu"].includes(engine) || !candidate.url) continue;
        const existing = nodeByEngine(engine);
        if (existing && !existing.builtin && existing.url === candidate.url) {
          existingCount += 1;
          continue;
        }
        if (existing && !existing.builtin && existing.available) {
          existingCount += 1;
          continue;
        }
        try {
          await fetchJSON(`/api/inference/nodes/${engine}`, {
            method: "PUT",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              name: candidate.name || "",
              url: candidate.url,
              username: "",
              password: "",
              insecure_tls: String(candidate.url).startsWith("https://"),
            }),
          });
          added.push(candidate);
        } catch (error) {
          lastError = error.message || String(error);
        }
      }

      nodes = [];
      await loadNodes(false);
      if (added.length) {
        scanState.textContent = t("inference.scanAdded", { n: added.length });
        showToast(scanState.textContent);
      } else if (lastError) {
        scanState.textContent = `${t("inference.scanFailed")}: ${lastError}`;
        showToast(scanState.textContent, "error");
      } else {
        scanState.textContent = t("inference.scanExisting", { n: existingCount });
        showToast(scanState.textContent);
      }
    } catch (error) {
      scanState.textContent = `${t("inference.scanFailed")}: ${error.message}`;
      showToast(scanState.textContent, "error");
    } finally {
      discoverButton.disabled = false;
      discoverButton.textContent = t("inference.discover");
      setLoading(false);
    }
  }

  function openDialog() {
    engines.forEach((engine) => {
      const node = nodeByEngine(engine);
      document.getElementById(fieldIds[engine]).value =
        node && !node.builtin ? node.url || "" : "";
    });
    document.getElementById("inferenceInsecureTLS").checked = true;
    setMessage();
    if (typeof dialog.showModal === "function") {
      if (!dialog.open) dialog.showModal();
    } else {
      dialog.setAttribute("open", "");
    }
    setTimeout(() => document.getElementById(fieldIds.npu).focus(), 60);
  }

  function closeDialog() {
    if (typeof dialog.close === "function") dialog.close();
    else dialog.removeAttribute("open");
  }

  async function saveEngine(engine, url, insecureTLS) {
    const existing = nodeByEngine(engine);
    if (!url) {
      if (existing && !existing.builtin && existing.url) {
        await fetchJSON(`/api/inference/nodes/${engine}`, { method: "DELETE" });
      }
      return;
    }
    if (existing && !existing.builtin && existing.url === url) return;
    await fetchJSON(`/api/inference/nodes/${engine}`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        name: existing && !existing.builtin ? existing.name : "",
        url,
        username: "",
        password: "",
        insecure_tls: insecureTLS,
      }),
    });
  }

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (!form.reportValidity()) return;
    const values = {};
    for (const engine of engines) {
      const value = document.getElementById(fieldIds[engine]).value.trim();
      if (value && !/^https?:\/\//i.test(value)) {
        setMessage(t("inference.invalidURL"), "error");
        document.getElementById(fieldIds[engine]).focus();
        return;
      }
      values[engine] = value;
    }

    saveButton.disabled = true;
    setMessage(t("inference.saving"));
    try {
      const insecureTLS = document.getElementById("inferenceInsecureTLS").checked;
      for (const engine of engines) {
        await saveEngine(engine, values[engine], insecureTLS);
      }
      nodes = [];
      await loadNodes(false);
      closeDialog();
      showToast(t("inference.saved"));
    } catch (error) {
      setMessage(`${t("inference.saveFailed")}: ${error.message}`, "error");
    } finally {
      saveButton.disabled = false;
    }
  });

  discoverButton?.addEventListener("click", discoverInferenceNodes);
  selector?.querySelectorAll("[data-engine]").forEach((button) => {
    button.addEventListener("click", () => selectEngine(button.dataset.engine));
  });
  modelSelect?.addEventListener("change", () => {
    if (selectedEngine === "none" || !modelsForEngine(selectedEngine).length) return;
    const previous = selectedModelForEngine(selectedEngine);
    localStorage.setItem(modelStorageKey(selectedEngine), modelSelect.value);
    renderModelSelection();
    window.dispatchEvent(new CustomEvent("farm:inferencemodelchange", {
      detail: {
        cameraId: getSelectedCameraID(),
        engine: selectedEngine,
        model: modelSelect.value,
        previousModel: previous,
      },
    }));
  });
  window.addEventListener("farm:monitorcamerachanged", syncSelectionForCamera);
  document.getElementById("configureInference").addEventListener("click", openDialog);
  document.getElementById("closeInference").addEventListener("click", closeDialog);
  document.getElementById("cancelInference").addEventListener("click", closeDialog);
  dialog.addEventListener("click", (event) => {
    if (event.target === dialog) closeDialog();
  });
  window.addEventListener("farm:languagechange", () => {
    renderSelection();
    renderModelSelection();
    renderNodes();
    if (dialog.open) {
      engines.forEach((engine) => {
        const node = nodeByEngine(engine);
        if (!document.getElementById(fieldIds[engine]).value) {
          document.getElementById(fieldIds[engine]).value =
            node && !node.builtin ? node.url || "" : "";
        }
      });
    }
  });

  syncSelectionForCamera();
  loadNodes();
  window.setInterval(() => {
    if (!document.hidden) loadNodes(false);
  }, 15000);
})();
