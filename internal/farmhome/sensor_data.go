package farmhome

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const defaultSensorFile = "data/sensor_result.csv"

type sensorMetric struct {
	Key  string `json:"key"`
	Unit string `json:"unit"`
}

type sensorStats struct {
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
	Average float64 `json:"average"`
	Latest  float64 `json:"latest"`
	Change  float64 `json:"change"`
	Samples int     `json:"samples"`
}

type sensorReading struct {
	Time      string             `json:"time"`
	Timestamp float64            `json:"timestamp"`
	Values    map[string]float64 `json:"values"`
}

type sensorSnapshot struct {
	Source               string                 `json:"source"`
	Dataset              string                 `json:"dataset"`
	Simulated            bool                   `json:"simulated"`
	Count                int                    `json:"count"`
	From                 string                 `json:"from"`
	To                   string                 `json:"to"`
	SampleIntervalSecond int                    `json:"sample_interval_seconds"`
	Metrics              []sensorMetric         `json:"metrics"`
	Stats                map[string]sensorStats `json:"stats"`
	Latest               *sensorReading         `json:"latest"`
	Readings             []sensorReading        `json:"readings"`
}

var sensorUnits = map[string]string{
	"temperature": "°C",
	"humidity":    "%",
}

var sensorNonMetricColumns = map[string]bool{
	"id":           true,
	"device_id":    true,
	"time":         true,
	"create_time":  true,
	"collect_time": true,
	"ts":           true,
	"timestamp":    true,
	"data_valid":   true,
}

func loadSensorSnapshot(path string, simulated bool) (sensorSnapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return sensorSnapshot{}, err
	}
	snapshot, err := parseSensorCSV(string(data))
	if err != nil {
		return sensorSnapshot{}, err
	}
	if simulated {
		snapshot = simulateSensorSnapshot(snapshot, time.Now())
	}
	snapshot.Source = filepath.ToSlash(path)
	snapshot.Dataset = filepath.Base(filepath.Dir(path))
	snapshot.Simulated = simulated
	return snapshot, nil
}

const sensorSimulationInterval = 3

func simulateSensorSnapshot(base sensorSnapshot, now time.Time) sensorSnapshot {
	const sampleCount = 40
	endBucket := now.Unix() / sensorSimulationInterval
	readings := make([]sensorReading, 0, sampleCount)

	for index := 0; index < sampleCount; index++ {
		bucket := endBucket - int64(sampleCount-1-index)
		timestamp := bucket * sensorSimulationInterval
		values := make(map[string]float64, len(base.Metrics))
		for _, metric := range base.Metrics {
			values[metric.Key] = simulatedSensorValue(metric.Key, base.Stats[metric.Key], bucket)
		}
		readings = append(readings, sensorReading{
			Time:      time.Unix(timestamp, 0).In(farmHomeLocation).Format("2006-01-02 15:04:05"),
			Timestamp: float64(timestamp),
			Values:    values,
		})
	}

	snapshot := sensorSnapshotFromReadings(readings, base.Metrics)
	snapshot.Source = base.Source
	snapshot.Dataset = base.Dataset
	snapshot.Simulated = true
	return snapshot
}

func simulatedSensorValue(key string, base sensorStats, bucket int64) float64 {
	phase := float64(bucket) * 0.045
	var value float64
	switch key {
	case "temperature":
		value = 18.5 + 10.5*math.Sin(phase) + 1.15*math.Sin(phase*2.7+0.6)
	case "humidity":
		value = 64 - 20*math.Sin(phase) + 4.5*math.Cos(phase*1.7)
	case "nh3":
		value = 12.5 + 5*math.Sin(phase*1.3+0.7)
	case "co2":
		value = 900 + 220*math.Sin(phase*0.8+2.1)
	case "light", "illumination":
		value = 300 + 180*math.Sin(phase*1.1+1.2)
	default:
		span := base.Max - base.Min
		if span <= 0 {
			span = math.Max(1, math.Abs(base.Average)*0.1)
		}
		value = base.Average + span*0.35*math.Sin(phase+float64(len(key)))
	}
	return math.Round(value*100) / 100
}

func sensorSnapshotFromReadings(readings []sensorReading, metrics []sensorMetric) sensorSnapshot {
	stats := make(map[string]sensorStats, len(metrics))
	for _, metric := range metrics {
		values := make([]float64, 0, len(readings))
		for _, reading := range readings {
			if value, exists := reading.Values[metric.Key]; exists {
				values = append(values, value)
			}
		}
		if len(values) > 0 {
			stats[metric.Key] = calculateSensorStats(values)
		}
	}
	latest := readings[len(readings)-1]
	return sensorSnapshot{
		Count:                len(readings),
		From:                 readings[0].Time,
		To:                   latest.Time,
		SampleIntervalSecond: medianSampleInterval(readings),
		Metrics:              metrics,
		Stats:                stats,
		Latest:               &latest,
		Readings:             readings,
	}
}

func parseSensorCSV(raw string) (sensorSnapshot, error) {
	raw = strings.TrimPrefix(raw, "\uFEFF")
	reader := csv.NewReader(strings.NewReader(raw))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true

	rows, err := reader.ReadAll()
	if err != nil {
		return sensorSnapshot{}, err
	}
	if len(rows) < 2 {
		return sensorSnapshot{}, errors.New("传感数据为空")
	}

	headers := make([]string, len(rows[0]))
	columns := make(map[string]int, len(headers))
	for index, header := range rows[0] {
		key := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(header, "\uFEFF")))
		headers[index] = key
		columns[key] = index
	}
	timeIndex, hasTime := columns["create_time"]
	if !hasTime {
		timeIndex, hasTime = columns["collect_time"]
	}
	timestampIndex, hasTimestamp := columns["ts"]
	if !hasTimestamp {
		timestampIndex, hasTimestamp = columns["timestamp"]
	}
	if !hasTime && !hasTimestamp {
		return sensorSnapshot{}, errors.New("传感数据缺少时间列")
	}

	metricOrder := make([]string, 0, len(headers))
	metricSeen := make(map[string]bool)
	for _, header := range headers {
		if header == "" || sensorNonMetricColumns[header] || metricSeen[header] {
			continue
		}
		metricSeen[header] = true
		metricOrder = append(metricOrder, header)
	}
	if len(metricOrder) == 0 {
		return sensorSnapshot{}, errors.New("传感数据没有数值指标")
	}

	readings := make([]sensorReading, 0, len(rows)-1)
	for _, row := range rows[1:] {
		if rowEmpty(row) {
			continue
		}
		readingTime, timestamp, ok := parseSensorTime(
			row,
			timeIndex,
			hasTime,
			timestampIndex,
			hasTimestamp,
		)
		if !ok {
			continue
		}
		values := make(map[string]float64)
		for _, metric := range metricOrder {
			index := columns[metric]
			if index >= len(row) {
				continue
			}
			value, parseErr := strconv.ParseFloat(strings.TrimSpace(row[index]), 64)
			if parseErr != nil || math.IsNaN(value) || math.IsInf(value, 0) {
				continue
			}
			values[metric] = value
		}
		if len(values) == 0 {
			continue
		}
		readings = append(readings, sensorReading{
			Time:      readingTime,
			Timestamp: timestamp,
			Values:    values,
		})
	}
	if len(readings) == 0 {
		return sensorSnapshot{}, errors.New("传感数据没有有效记录")
	}

	sort.SliceStable(readings, func(i, j int) bool {
		return readings[i].Timestamp < readings[j].Timestamp
	})

	metrics := make([]sensorMetric, 0, len(metricOrder))
	stats := make(map[string]sensorStats, len(metricOrder))
	for _, key := range metricOrder {
		values := make([]float64, 0, len(readings))
		for _, reading := range readings {
			if value, exists := reading.Values[key]; exists {
				values = append(values, value)
			}
		}
		if len(values) == 0 {
			continue
		}
		metrics = append(metrics, sensorMetric{Key: key, Unit: sensorUnits[key]})
		stats[key] = calculateSensorStats(values)
	}
	if len(metrics) == 0 {
		return sensorSnapshot{}, errors.New("传感数据没有可统计的数值")
	}

	latest := readings[len(readings)-1]
	return sensorSnapshot{
		Count:                len(readings),
		From:                 readings[0].Time,
		To:                   latest.Time,
		SampleIntervalSecond: medianSampleInterval(readings),
		Metrics:              metrics,
		Stats:                stats,
		Latest:               &latest,
		Readings:             readings,
	}, nil
}

func rowEmpty(row []string) bool {
	for _, value := range row {
		if strings.TrimSpace(value) != "" {
			return false
		}
	}
	return true
}

func parseSensorTime(
	row []string,
	timeIndex int,
	hasTime bool,
	timestampIndex int,
	hasTimestamp bool,
) (string, float64, bool) {
	if hasTimestamp && timestampIndex < len(row) {
		if timestamp, err := strconv.ParseFloat(strings.TrimSpace(row[timestampIndex]), 64); err == nil &&
			!math.IsNaN(timestamp) && !math.IsInf(timestamp, 0) {
			label := ""
			if hasTime && timeIndex < len(row) {
				label = strings.TrimSpace(row[timeIndex])
			}
			if label == "" {
				label = time.UnixMilli(int64(timestamp * 1000)).Format("2006-01-02 15:04:05")
			}
			return label, timestamp, true
		}
	}
	if !hasTime || timeIndex >= len(row) {
		return "", 0, false
	}
	label := strings.TrimSpace(row[timeIndex])
	for _, layout := range []string{
		"2006-01-02 15:04:05",
		time.RFC3339,
		"2006/01/02 15:04:05",
	} {
		parsed, err := time.ParseInLocation(layout, label, time.Local)
		if err == nil {
			return label, float64(parsed.UnixNano()) / 1e9, true
		}
	}
	return "", 0, false
}

func calculateSensorStats(values []float64) sensorStats {
	minimum := values[0]
	maximum := values[0]
	sum := 0.0
	for _, value := range values {
		minimum = math.Min(minimum, value)
		maximum = math.Max(maximum, value)
		sum += value
	}
	latest := values[len(values)-1]
	change := 0.0
	if len(values) > 1 {
		change = latest - values[len(values)-2]
	}
	return sensorStats{
		Min:     minimum,
		Max:     maximum,
		Average: sum / float64(len(values)),
		Latest:  latest,
		Change:  change,
		Samples: len(values),
	}
}

func medianSampleInterval(readings []sensorReading) int {
	if len(readings) < 2 {
		return 0
	}
	intervals := make([]float64, 0, len(readings)-1)
	for index := 1; index < len(readings); index++ {
		delta := readings[index].Timestamp - readings[index-1].Timestamp
		if delta > 0 {
			intervals = append(intervals, delta)
		}
	}
	if len(intervals) == 0 {
		return 0
	}
	sort.Float64s(intervals)
	middle := len(intervals) / 2
	median := intervals[middle]
	if len(intervals)%2 == 0 {
		median = (intervals[middle-1] + intervals[middle]) / 2
	}
	return int(math.Round(median))
}

func sensorHandler(path string, simulated bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			methodNotAllowed(w, http.MethodGet+", "+http.MethodHead)
			return
		}
		snapshot, err := loadSensorSnapshot(path, simulated)
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSONError(w, http.StatusServiceUnavailable, "传感数据暂时不可用: "+err.Error())
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_ = json.NewEncoder(w).Encode(snapshot)
	}
}
