package farmhome

import (
	"os"
	"strings"
	"testing"
)

func readWebPage(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("static/" + name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(data)
}

func TestOverviewContainsInformationAndAlertsOnly(t *testing.T) {
	page := readWebPage(t, "index.html")
	for _, id := range []string{"logList", "lastAlertCard"} {
		if !strings.Contains(page, `id="`+id+`"`) {
			t.Errorf("overview is missing %s", id)
		}
	}
	for _, removed := range []string{
		`id="livePreview"`,
		`id="previewTitle"`,
		`id="inferenceNodeList"`,
		`id="addCameraDialog"`,
		`src="/assets/inference.js`,
		`class="home-camera-rail"`,
		`id="cameraStrip"`,
		`id="refreshCameras"`,
		`data-i18n="index.manageSources"`,
		`aria-labelledby="alarmTitle"`,
		`id="soundToggle"`,
		`id="notifyToggle"`,
		`id="testAlarm"`,
	} {
		if strings.Contains(page, removed) {
			t.Errorf("overview still contains video/source configuration: %s", removed)
		}
	}
	if !strings.Contains(page, `/assets/overview.js`) {
		t.Error("overview page does not load overview.js")
	}
}

func TestMonitorOwnsSourceAndInferenceSettingsWithoutAlertHistory(t *testing.T) {
	page := readWebPage(t, "monitor.html")
	for _, expected := range []string{
		`id="detectionOverlay"`,
		`id="sourceCameraList"`,
		`id="discoverCameraSources"`,
		`id="addCameraDialog"`,
		`id="inferenceNodeList"`,
		`id="inferenceSelector"`,
		`id="inferenceModel"`,
		`data-engine="cpu"`,
		`data-engine="npu"`,
		`data-engine="gpu"`,
		`id="discoverInference"`,
		`id="inferenceDialog"`,
		`src="/assets/source-settings.js`,
		`src="/assets/inference.js`,
	} {
		if !strings.Contains(page, expected) {
			t.Errorf("monitor is missing source/inference configuration: %s", expected)
		}
	}
	for _, removed := range []string{
		`id="monitorLogsTitle"`,
		`id="logList"`,
		`id="cameraSelect"`,
		`class="camera-picker"`,
		`data-i18n="camera.current"`,
	} {
		if strings.Contains(page, removed) {
			t.Errorf("monitor still renders removed component: %s", removed)
		}
	}
}

func TestMonitorSourcesSwitchWithoutHeaderCameraSelector(t *testing.T) {
	for _, scriptName := range []string{"monitor.js", "source-settings.js", "inference.js"} {
		script := readWebPage(t, scriptName)
		if strings.Contains(script, "cameraSelect") {
			t.Errorf("%s still depends on the removed header camera selector", scriptName)
		}
	}
	settings := readWebPage(t, "source-settings.js")
	monitor := readWebPage(t, "monitor.js")
	if !strings.Contains(settings, `new CustomEvent("farm:switchcamera"`) {
		t.Error("source cards do not dispatch a camera switch event")
	}
	if !strings.Contains(monitor, `addEventListener("farm:switchcamera"`) {
		t.Error("monitor does not handle camera switches from source cards")
	}
}

func TestOverviewRendersSensorAnalyticsAndVisibilitySwitch(t *testing.T) {
	page := readWebPage(t, "index.html")
	for _, removed := range []string{`id="sensorHeatmap"`, `id="sensorHistogramChart"`, `sensor-heatmap`, `sensor-histogram`} {
		if strings.Contains(page, removed) {
			t.Errorf("overview still renders removed sensor chart: %s", removed)
		}
	}
	for _, expected := range []string{
		`id="sensorDashboard"`,
		`id="sensorContent"`,
		`id="sensorMetricGrid"`,
		`id="sensorTrendChart"`,
		`data-sensor-toggle`,
		`src="/assets/sensors.js`,
	} {
		if !strings.Contains(page, expected) {
			t.Errorf("overview is missing sensor UI: %s", expected)
		}
	}
}

func TestMonitorShowsSensorOverlayAndVisibilitySwitch(t *testing.T) {
	page := readWebPage(t, "monitor.html")
	for _, expected := range []string{
		`id="viewerSensorCard"`,
		`id="viewerTemperature"`,
		`id="viewerSensorHumidity"`,
		`id="monitorSensorToggle"`,
		`data-sensor-toggle`,
		`src="/assets/sensors.js`,
	} {
		if !strings.Contains(page, expected) {
			t.Errorf("monitor is missing sensor overlay: %s", expected)
		}
	}
}

func TestMonitorSensorReadoutUsesTerminalStyleAndThresholdColors(t *testing.T) {
	page := readWebPage(t, "monitor.html")
	for _, expected := range []string{
		`class="viewer-terminal-line temperature"`,
		`class="viewer-terminal-key">temp:`,
		`class="viewer-terminal-line humidity"`,
		`class="viewer-terminal-key">hum:`,
	} {
		if !strings.Contains(page, expected) {
			t.Errorf("terminal sensor readout is missing %s", expected)
		}
	}
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		`.viewer-sensor-card.is-hot .viewer-terminal-line.temperature`,
		`color: #ff5f56`,
		`.viewer-sensor-card.is-cold .viewer-terminal-line.temperature`,
		`color: #ffffff`,
		`.viewer-sensor-card.is-normal .viewer-terminal-line.temperature`,
		`color: #b8df86`,
		`background: transparent`,
	} {
		if !strings.Contains(string(css), expected) {
			t.Errorf("terminal readout styling is missing %s", expected)
		}
	}
	script := readWebPage(t, "sensors.js")
	for _, expected := range []string{
		`temperatureValue > 25`,
		`temperatureValue < 10`,
		`temperatureValue >= 10 && temperatureValue <= 25`,
	} {
		if !strings.Contains(script, expected) {
			t.Errorf("temperature threshold is missing %s", expected)
		}
	}
}

func TestRuntimeFooterUsesPersistentSiteStart(t *testing.T) {
	script := readWebPage(t, "app.js")
	for _, expected := range []string{
		`/api/site-runtime`,
		`farm.site_started_at`,
		`formatSiteDuration`,
		`totalSeconds / 86400`,
		`totalSeconds % 86400`,
	} {
		if !strings.Contains(script, expected) {
			t.Errorf("runtime footer is missing persistent duration logic: %s", expected)
		}
	}
	for _, removed := range []string{`formatTodayDuration`, `now.getFullYear(), now.getMonth(), now.getDate()`} {
		if strings.Contains(script, removed) {
			t.Errorf("runtime footer still resets at midnight: %s", removed)
		}
	}
}

func TestOverviewProvidesCompleteAlertHistory(t *testing.T) {
	page := readWebPage(t, "index.html")
	for _, expected := range []string{
		`id="viewAllLogs"`,
		`id="alertHistoryDialog"`,
		`class="version-dialog alert-history-dialog"`,
		`class="version-dialog-card alert-history-card"`,
		`class="dialog-close version-dialog-close"`,
		`class="version-dialog-hero"`,
		`id="alertHistoryList"`,
		`id="refreshAlertHistory"`,
		`data-i18n="alerts.historyTitle"`,
	} {
		if !strings.Contains(page, expected) {
			t.Errorf("complete alert history UI is missing %s", expected)
		}
	}
	script := readWebPage(t, "overview.js")
	for _, expected := range []string{
		`renderLogs(elements.logList, lastLogs, 8)`,
		`renderLogs(elements.alertHistoryList, lastLogs)`,
		`elements.alertHistoryDialog.showModal()`,
		`elements.viewAllLogs.addEventListener("click", openAlertHistory)`,
	} {
		if !strings.Contains(script, expected) {
			t.Errorf("complete alert history behavior is missing %s", expected)
		}
	}
}

func TestVersionButtonOpensCachedNoticeBeforeNetworkRefresh(t *testing.T) {
	script := readWebPage(t, "app.js")
	for _, expected := range []string{
		`farm.version_cache`,
		`button.addEventListener("click", () => {`,
		`window.setTimeout(() => {`,
		`refreshVersionNotice().then(() => {`,
	} {
		if !strings.Contains(script, expected) {
			t.Errorf("version button is missing non-blocking cached-open behavior: %s", expected)
		}
	}
	if strings.Contains(script, `button.addEventListener("click", async () => {`) {
		t.Error("version button still waits for the network before opening")
	}
}

func TestMobileHeaderUsesTopNavigationAndSettingsMenu(t *testing.T) {
	script := readWebPage(t, "app.js")
	for _, expected := range []string{
		`function initMobileSettingsMenu()`,
		`mobile-settings-toggle`,
		`mobile-settings-open`,
		`mobile-settings-menu-panel`,
		`tools.insertBefore(button, panel)`,
	} {
		if !strings.Contains(script, expected) {
			t.Errorf("mobile settings menu is missing %s", expected)
		}
	}
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	style := string(css)
	for _, expected := range []string{
		`position: sticky !important`,
		`top: 66px`,
		`body.mobile-settings-open .preference-actions`,
		`inset: 68px 0 88px`,
		`inset: 66px 0 88px`,
		`.login-footer.site-runtime-footer`,
	} {
		if !strings.Contains(style, expected) {
			t.Errorf("mobile layout is missing %s", expected)
		}
	}
}

func TestMobileFlatLayoutAndOneTapLanguage(t *testing.T) {
	for _, pageName := range []string{"index.html", "monitor.html", "devices.html"} {
		page := readWebPage(t, pageName)
		nav := strings.Index(page, `<nav class="nav"`)
		headerEnd := strings.Index(page, `</header>`)
		if nav < 0 || headerEnd < 0 || nav > headerEnd {
			t.Errorf("%s does not place primary navigation inside the frosted header", pageName)
		}
	}
	script := readWebPage(t, "app.js")
	for _, expected := range []string{
		`mobile-language-toggle`,
		`getLanguage() === "zh-CN" ? "en" : "zh-CN"`,
		`setLanguage(nextLanguage)`,
	} {
		if !strings.Contains(script, expected) {
			t.Errorf("one-tap language switch is missing %s", expected)
		}
	}
	monitor := readWebPage(t, "monitor.js")
	if !strings.Contains(monitor, `window.matchMedia("(max-width: 720px)").matches ? "cover" : "contain"`) {
		t.Error("mobile video does not default to filling its frame")
	}
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		`Flat mobile surfaces`,
		`.mobile-language-toggle`,
		`object-fit: cover`,
		`viewer-terminal-line`,
	} {
		if !strings.Contains(string(css), expected) {
			t.Errorf("flat mobile styling is missing %s", expected)
		}
	}
}

func TestMobileBackgroundIsStableAndFlatInBothThemes(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	style := string(css)
	for _, expected := range []string{
		`Mobile visual unification pass`,
		`background-attachment: scroll !important`,
		`body.home-page .home-hero-actions .home-quiet-action`,
		`dialog.version-dialog,`,
		`html[data-theme="dark"] .preference-actions`,
		`html[data-theme="dark"] dialog.version-dialog,`,
		`background: transparent !important`,
	} {
		if !strings.Contains(style, expected) {
			t.Errorf("mobile background/theme styling is missing %s", expected)
		}
	}
}

func TestOnlyCurrentNavigationKeepsGreenUnderline(t *testing.T) {
	script := readWebPage(t, "app.js")
	if strings.Contains(script, "initActionUnderline") || strings.Contains(script, "is-clicked-action") {
		t.Error("button clicks still create a green underline state")
	}
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	style := string(css)
	if !strings.Contains(style, `.nav a.active::after`) {
		t.Error("current navigation does not keep its green underline")
	}
	if strings.Contains(style, `.is-clicked-action::after`) {
		t.Error("clicked actions still define a green underline")
	}
}

func TestMonitorSelectsExperimentModelAndCountsGenericTargets(t *testing.T) {
	page := readWebPage(t, "monitor.html")
	for _, expected := range []string{
		`id="inferenceModelField"`,
		`id="inferenceModel"`,
		`data-i18n="inference.modelLabel"`,
		`data-i18n="monitor.persons">目标数量`,
		`id="detectionTarget"`,
		`data-i18n="target.horse">马`,
		`data-i18n="target.person">人`,
		`id="ownerPhotoInput"`,
		`id="ownerRecognitionEnabled"`,
		`class="button owner-file-button"`,
		`id="statusOwner"`,
	} {
		if !strings.Contains(page, expected) {
			t.Errorf("experiment model UI is missing %s", expected)
		}
	}
	inference := readWebPage(t, "inference.js")
	for _, expected := range []string{
		`farm.inference_model.${engine}`,
		`modelsForEngine(selectedEngine)`,
		`farm:inferencemodelchange`,
	} {
		if !strings.Contains(inference, expected) {
			t.Errorf("model selection behavior is missing %s", expected)
		}
	}
	monitor := readWebPage(t, "monitor.js")
	for _, expected := range []string{
		`const persons = detections.length;`,
		`&model=${encodeURIComponent(selectedInferenceModel)}`,
		`&target=${encodeURIComponent(selectedDetectionTarget)}`,
		`/api/inference/owners/${encodeURIComponent(selectedInferenceEngine)}/match`,
		`recognizeOwnerFrame(blob, generation)`,
		`uploadOwnerPhotoFile(file)`,
		`pauseInferenceForOwnerUpload()`,
		`lastOwnerBoxUntil = Date.now() + 1500`,
		`t("owner.family")`,
		`speechSynthesis.speak(utterance)`,
		`farm:inferencemodelchange`,
	} {
		if !strings.Contains(monitor, expected) {
			t.Errorf("model-aware target inference is missing %s", expected)
		}
	}
}
