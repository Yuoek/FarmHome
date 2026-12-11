package farmhome

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseSensorCSVBuildsGenericMetricsAndStats(t *testing.T) {
	raw := "\uFEFFtemperature,humidity,nh3,create_time,ts\n" +
		"26.00,60.00,8.00,2026-11-29 16:17:31,1795940251.0\n" +
		"28.00,70.00,NaN,2026-11-29 16:17:34,1795940254.0\n" +
		",72.00,10.00,2026-11-29 16:17:37,1795940257.0\n"

	snapshot, err := parseSensorCSV(raw)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Count != 3 || snapshot.SampleIntervalSecond != 3 {
		t.Fatalf("unexpected count/interval: %#v", snapshot)
	}
	if len(snapshot.Metrics) != 3 {
		t.Fatalf("metrics = %#v", snapshot.Metrics)
	}
	temperature := snapshot.Stats["temperature"]
	if temperature.Min != 26 || temperature.Max != 28 || temperature.Average != 27 {
		t.Fatalf("temperature stats = %#v", temperature)
	}
	if temperature.Latest != 28 || temperature.Samples != 2 || temperature.Change != 2 {
		t.Fatalf("temperature latest stats = %#v", temperature)
	}
	if snapshot.Latest.Values["humidity"] != 72 {
		t.Fatalf("latest values = %#v", snapshot.Latest.Values)
	}
	if snapshot.Metrics[0].Unit != "°C" || snapshot.Metrics[1].Unit != "%" {
		t.Fatalf("units = %#v", snapshot.Metrics)
	}
}

func TestSensorHandlerServesHugoCSVWithoutCaching(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sensor.csv")
	raw := "temperature,humidity,create_time,ts\n26.4,68.2,2026-11-29 16:20:18,1795940418.8\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/sensors", nil)
	response := httptest.NewRecorder()
	sensorHandler(path, false).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	for _, expected := range []string{
		`"simulated":false`,
		`"temperature"`,
		`"average":26.4`,
		`"values":{"humidity":68.2,"temperature":26.4}`,
	} {
		if !strings.Contains(response.Body.String(), expected) {
			t.Errorf("response is missing %s: %s", expected, response.Body.String())
		}
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache control = %q", response.Header().Get("Cache-Control"))
	}
}

func TestParseSensorCSVRejectsDataWithoutTime(t *testing.T) {
	_, err := parseSensorCSV("temperature\n26.4\n")
	if err == nil {
		t.Fatal("expected an error for sensor data without a time column")
	}
}

func TestSimulateSensorSnapshotAdvancesTimeNodesAndCrossesColorThresholds(t *testing.T) {
	base, err := parseSensorCSV("temperature,humidity,create_time,ts\n26.4,68.2,2026-11-29 16:20:18,1795940418.8\n")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 10, 18, 30, 0, 0, farmHomeLocation)
	first := simulateSensorSnapshot(base, start)
	second := simulateSensorSnapshot(base, start.Add(3*time.Second))
	if first.Count != 40 || first.SampleIntervalSecond != 3 || second.SampleIntervalSecond != 3 {
		t.Fatalf("unexpected simulation window: first=%#v second=%#v", first, second)
	}
	if first.Latest.Timestamp+3 != second.Latest.Timestamp {
		t.Fatalf("latest timestamps did not advance: %v -> %v", first.Latest.Timestamp, second.Latest.Timestamp)
	}
	if first.Latest.Values["temperature"] == second.Latest.Values["temperature"] {
		t.Fatal("simulated temperature did not change at the next time node")
	}

	hasHot := false
	hasCold := false
	for offset := time.Duration(0); offset < 10*time.Minute; offset += 3 * time.Second {
		snapshot := simulateSensorSnapshot(base, start.Add(offset))
		temperature := snapshot.Latest.Values["temperature"]
		hasHot = hasHot || temperature > 25
		hasCold = hasCold || temperature < 10
	}
	if !hasHot || !hasCold {
		t.Fatalf("simulation must cross both temperature colors: hot=%v cold=%v", hasHot, hasCold)
	}
}
