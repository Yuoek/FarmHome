package farmhome

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeCameraURL(t *testing.T) {
	tests := []struct {
		name     string
		address  string
		port     string
		wantURL  string
		wantHost string
		wantPort int
		wantErr  bool
	}{
		{
			name:     "ip and separate port",
			address:  "192.168.1.101",
			port:     "8080",
			wantURL:  "http://192.168.1.101:8080",
			wantHost: "192.168.1.101",
			wantPort: 8080,
		},
		{
			name:     "full url defaults detector port",
			address:  "http://192.168.1.101",
			wantURL:  "http://192.168.1.101:8080",
			wantHost: "192.168.1.101",
			wantPort: 8080,
		},
		{
			name:     "https defaults standard port",
			address:  "https://camera.example",
			wantURL:  "https://camera.example:443",
			wantHost: "camera.example",
			wantPort: 443,
		},
		{
			name:     "ipv6",
			address:  "[fd00::20]",
			port:     "9000",
			wantURL:  "http://[fd00::20]:9000",
			wantHost: "fd00::20",
			wantPort: 9000,
		},
		{name: "reject unsupported scheme", address: "ftp://192.168.1.101", wantErr: true},
		{name: "reject credentials", address: "http://user:pass@192.168.1.101", wantErr: true},
		{
			name:     "preserve query for tokenized streams",
			address:  "https://camera.example/live?token=abc123",
			wantURL:  "https://camera.example:443/live?token=abc123",
			wantHost: "camera.example",
			wantPort: 443,
		},
		{name: "reject fragment", address: "http://192.168.1.101#debug", wantErr: true},
		{name: "reject invalid port", address: "192.168.1.101", port: "70000", wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotURL, gotHost, gotPort, err := normalizeCameraURL(test.address, test.port)
			if test.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %q", gotURL)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if gotURL != test.wantURL || gotHost != test.wantHost || gotPort != test.wantPort {
				t.Fatalf("got (%q, %q, %d), want (%q, %q, %d)",
					gotURL, gotHost, gotPort, test.wantURL, test.wantHost, test.wantPort)
			}
		})
	}
}

func TestCameraModeInferenceAndAndroidStreamPath(t *testing.T) {
	mode, err := normalizeCameraMode("", "https://192.168.1.100:4444")
	if err != nil {
		t.Fatal(err)
	}
	if mode != cameraModeMJPEG {
		t.Fatalf("mode = %q, want %q", mode, cameraModeMJPEG)
	}

	camera := cameraDevice{URL: "https://192.168.1.100:4444"}
	target, err := mjpegSourceURL(camera)
	if err != nil {
		t.Fatal(err)
	}
	if target.Path != "/video/mjpeg" {
		t.Fatalf("source path = %q, want /video/mjpeg", target.Path)
	}
	probeTarget, err := mjpegProbeURL(camera)
	if err != nil {
		t.Fatal(err)
	}
	if probeTarget.Path != "/info.json" {
		t.Fatalf("probe path = %q, want /info.json", probeTarget.Path)
	}

	mode, err = normalizeCameraMode("detector", "https://camera.example:4444/live")
	if err != nil {
		t.Fatal(err)
	}
	if mode != cameraModeDetector {
		t.Fatalf("explicit detector mode = %q", mode)
	}

	mode, err = normalizeCameraMode("", "http://192.168.0.2:8095")
	if err != nil {
		t.Fatal(err)
	}
	if mode != cameraModeROS {
		t.Fatalf("ROS bridge mode = %q, want %q", mode, cameraModeROS)
	}
}

func TestCameraStorePersistsAddedDevices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "camera_devices.json")
	store, err := newCameraStore("http://192.168.1.101:8080", path)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.list()) != 1 {
		t.Fatalf("expected the default camera, got %#v", store.list())
	}

	added, err := store.add(cameraInput{
		Name:    "Back barn",
		Address: "192.168.1.102",
		Port:    float64(9090),
	})
	if err != nil {
		t.Fatal(err)
	}
	if added.URL != "http://192.168.1.102:9090" || added.Name != "Back barn" {
		t.Fatalf("unexpected camera: %#v", added)
	}
	if _, err := store.add(cameraInput{Address: "192.168.1.102:9090"}); err != errCameraExists {
		t.Fatalf("duplicate error = %v, want %v", err, errCameraExists)
	}

	reloaded, err := newCameraStore("http://192.0.2.1:8080", path)
	if err != nil {
		t.Fatal(err)
	}
	if cameras := reloaded.list(); len(cameras) != 2 {
		t.Fatalf("expected 2 persisted cameras, got %#v", cameras)
	}
	if err := reloaded.delete(added.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.get(added.ID); ok {
		t.Fatal("deleted camera is still present")
	}
}

func TestMJPEGCameraProxyUsesTLSBasicAuthAndExactPath(t *testing.T) {
	var gotPath, gotQuery, gotUsername, gotPassword string
	backend := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotUsername, gotPassword, _ = r.BasicAuth()
		w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		_, _ = w.Write([]byte("--frame\r\nContent-Type: image/jpeg\r\n\r\njpeg\r\n"))
	}))
	defer backend.Close()

	store, err := newCameraStore("http://192.0.2.1:8080", "")
	if err != nil {
		t.Fatal(err)
	}
	camera, err := store.add(cameraInput{
		Name:     "Android camera",
		Address:  backend.URL + "/video/mjpeg?token=abc123",
		Mode:     cameraModeMJPEG,
		Username: "camera-user",
		Password: "camera-pass",
	})
	if err != nil {
		t.Fatal(err)
	}

	streamRequest := httptest.NewRequest(http.MethodGet, "/api/cameras/"+camera.ID+"/stream?retry=1", nil)
	streamResponse := httptest.NewRecorder()
	store.handleCameraRoute(streamResponse, streamRequest)
	if streamResponse.Code != http.StatusOK {
		t.Fatalf("stream status = %d, body = %s", streamResponse.Code, streamResponse.Body.String())
	}
	if gotPath != "/video/mjpeg" || gotQuery != "token=abc123" {
		t.Fatalf("backend target = %q?%s", gotPath, gotQuery)
	}
	if gotUsername != "camera-user" || gotPassword != "camera-pass" {
		t.Fatalf("backend credentials = %q / %q", gotUsername, gotPassword)
	}
	body, _ := io.ReadAll(streamResponse.Body)
	if !strings.Contains(string(body), "image/jpeg") {
		t.Fatalf("unexpected MJPEG body: %q", body)
	}

	rawRequest := httptest.NewRequest(http.MethodGet, "/api/cameras/"+camera.ID+"/raw?retry=1", nil)
	rawResponse := httptest.NewRecorder()
	store.handleCameraRoute(rawResponse, rawRequest)
	if rawResponse.Code != http.StatusOK {
		t.Fatalf("raw status = %d, body = %s", rawResponse.Code, rawResponse.Body.String())
	}
	rawBody, _ := io.ReadAll(rawResponse.Body)
	if !strings.Contains(string(rawBody), "image/jpeg") {
		t.Fatalf("unexpected raw MJPEG body: %q", rawBody)
	}

	statusRequest := httptest.NewRequest(http.MethodGet, "/api/cameras/"+camera.ID+"/status", nil)
	statusResponse := httptest.NewRecorder()
	store.handleCameraRoute(statusResponse, statusRequest)
	if statusResponse.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", statusResponse.Code, statusResponse.Body.String())
	}
	var status map[string]any
	if err := json.NewDecoder(statusResponse.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	if status["detection_enabled"] != false || status["camera_online"] != true {
		t.Fatalf("unexpected direct camera status: %#v", status)
	}

	publicJSON, err := json.Marshal(camera.publicView())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(publicJSON), "camera-pass") || !strings.Contains(string(publicJSON), `"has_credentials":true`) {
		t.Fatalf("credentials leaked in public camera JSON: %s", publicJSON)
	}
}

func TestCameraHandlersAddListAndDelete(t *testing.T) {
	store, err := newCameraStore("http://192.168.1.101:8080", "")
	if err != nil {
		t.Fatal(err)
	}
	body := `{"name":"Hen house","address":"http://192.168.1.120","port":8080}`
	add := httptest.NewRequest(http.MethodPost, "/api/cameras", strings.NewReader(body))
	add.Header.Set("Content-Type", "application/json")
	addResponse := httptest.NewRecorder()
	store.handleCameras(addResponse, add)
	if addResponse.Code != http.StatusCreated {
		t.Fatalf("add status = %d, body = %s", addResponse.Code, addResponse.Body.String())
	}
	var added cameraDevice
	if err := json.NewDecoder(addResponse.Body).Decode(&added); err != nil {
		t.Fatal(err)
	}
	if added.URL != "http://192.168.1.120:8080" {
		t.Fatalf("unexpected URL %q", added.URL)
	}

	list := httptest.NewRequest(http.MethodGet, "/api/cameras", nil)
	listResponse := httptest.NewRecorder()
	store.handleCameras(listResponse, list)
	if listResponse.Code != http.StatusOK {
		t.Fatalf("list status = %d", listResponse.Code)
	}
	var listed struct {
		Cameras []cameraDevice `json:"cameras"`
		Total   int            `json:"total"`
	}
	if err := json.NewDecoder(listResponse.Body).Decode(&listed); err != nil {
		t.Fatal(err)
	}
	if listed.Total != 2 || len(listed.Cameras) != 2 {
		t.Fatalf("unexpected list: %#v", listed)
	}

	deleteRequest := httptest.NewRequest(http.MethodDelete, "/api/cameras/"+added.ID, nil)
	deleteResponse := httptest.NewRecorder()
	store.handleCameraRoute(deleteResponse, deleteRequest)
	if deleteResponse.Code != http.StatusOK {
		t.Fatalf("delete status = %d, body = %s", deleteResponse.Code, deleteResponse.Body.String())
	}
}

func TestCameraRouteProxiesToItsBackend(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"camera_online":true,"person_count":2}`))
		case "/raw":
			w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
			_, _ = w.Write([]byte("--frame\r\nContent-Type: image/jpeg\r\n\r\nraw\r\n"))
		default:
			t.Errorf("backend path = %q", r.URL.Path)
		}
	}))
	defer backend.Close()

	store, err := newCameraStore(backend.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/cameras/default/status", nil)
	response := httptest.NewRecorder()
	store.handleCameraRoute(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"person_count":2`) {
		t.Fatalf("unexpected proxied body: %s", response.Body.String())
	}

	rawRequest := httptest.NewRequest(http.MethodGet, "/api/cameras/default/raw", nil)
	rawResponse := httptest.NewRecorder()
	store.handleCameraRoute(rawResponse, rawRequest)
	if rawResponse.Code != http.StatusOK {
		t.Fatalf("raw = %d, body = %s", rawResponse.Code, rawResponse.Body.String())
	}
	if !strings.Contains(rawResponse.Body.String(), "image/jpeg") {
		t.Fatalf("unexpected raw body: %s", rawResponse.Body.String())
	}
}

func TestROSCameraDiscoveryAndTopicSwitch(t *testing.T) {
	var switchedTopic string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/ros/topics":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"source":"ros",
				"current_topic":"/image_raw",
				"detail":"发现 2 个 Image 话题",
				"topics":[
					{"name":"/image_raw","type":"sensor_msgs/msg/Image","publishers":["/pc_camera"],"available":true},
					{"name":"/debug_image","type":"sensor_msgs/msg/Image","publishers":[],"available":false}
				]
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/ros/topic":
			var payload struct {
				Topic string `json:"topic"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatalf("decode topic payload: %v", err)
			}
			switchedTopic = payload.Topic
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"topic":"/camera/image","status":"switching"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	store, err := newCameraStore(backend.URL, filepath.Join(t.TempDir(), "ros-cameras.json"))
	if err != nil {
		t.Fatal(err)
	}
	camera, err := store.add(cameraInput{
		Name:     "PC ROS camera",
		Address:  backend.URL,
		Mode:     cameraModeROS,
		ROSTopic: "/image_raw",
	})
	if err != nil {
		t.Fatal(err)
	}
	if camera.Mode != cameraModeROS || camera.ROSTopic != "/image_raw" {
		t.Fatalf("unexpected ROS camera: %#v", camera)
	}
	if _, err := store.add(cameraInput{
		Address:  backend.URL,
		Mode:     cameraModeROS,
		ROSTopic: "/camera/image",
	}); err != nil {
		t.Fatalf("same ROS service with another topic should be allowed: %v", err)
	}

	discoverRequest := httptest.NewRequest(
		http.MethodGet,
		"/api/cameras/"+camera.ID+"/ros-topics",
		nil,
	)
	discoverResponse := httptest.NewRecorder()
	store.handleCameraRoute(discoverResponse, discoverRequest)
	if discoverResponse.Code != http.StatusOK {
		t.Fatalf("discover status = %d, body = %s",
			discoverResponse.Code, discoverResponse.Body.String())
	}
	var discovery rosTopicsPayload
	if err := json.NewDecoder(discoverResponse.Body).Decode(&discovery); err != nil {
		t.Fatal(err)
	}
	if discovery.CurrentTopic != "/image_raw" || len(discovery.Topics) != 2 {
		t.Fatalf("unexpected discovery: %#v", discovery)
	}

	switchRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/cameras/"+camera.ID+"/ros-topic",
		strings.NewReader(`{"topic":"/camera/image"}`),
	)
	switchRequest.Header.Set("Content-Type", "application/json")
	switchResponse := httptest.NewRecorder()
	store.handleCameraRoute(switchResponse, switchRequest)
	if switchResponse.Code != http.StatusOK {
		t.Fatalf("switch status = %d, body = %s",
			switchResponse.Code, switchResponse.Body.String())
	}
	if switchedTopic != "/camera/image" {
		t.Fatalf("upstream topic = %q", switchedTopic)
	}
	updated, ok := store.get(camera.ID)
	if !ok || updated.ROSTopic != "/camera/image" {
		t.Fatalf("persisted ROS topic = %#v", updated)
	}

	discoverBody := `{"address":"` + backend.URL + `","mode":"ros","ros_topic":"/image_raw"}`
	genericRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/ros/discover",
		strings.NewReader(discoverBody),
	)
	genericRequest.Header.Set("Content-Type", "application/json")
	genericResponse := httptest.NewRecorder()
	store.handleRosDiscover(genericResponse, genericRequest)
	if genericResponse.Code != http.StatusOK {
		t.Fatalf("generic discover status = %d, body = %s",
			genericResponse.Code, genericResponse.Body.String())
	}
	if !strings.Contains(genericResponse.Body.String(), `"/image_raw"`) {
		t.Fatalf("unexpected generic discovery: %s", genericResponse.Body.String())
	}
}

func TestROSTopicValidation(t *testing.T) {
	for _, topic := range []string{"/image_raw", "/camera/front", "/image_2"} {
		if got, err := normalizeROSTopic(topic); err != nil || got != topic {
			t.Fatalf("normalizeROSTopic(%q) = %q, %v", topic, got, err)
		}
	}
	for _, topic := range []string{"image_raw", "/bad topic", "/bad?topic", "/a//b"} {
		if _, err := normalizeROSTopic(topic); err == nil {
			t.Fatalf("normalizeROSTopic(%q) should fail", topic)
		}
	}
}

func TestROSCameraAutoAssignsIsolatedImageTopic(t *testing.T) {
	var switchedTopic string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/ros/topics":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"source":"ros",
				"current_topic":"/image_raw",
				"topics":[
					{"name":"/image_raw","type":"sensor_msgs/msg/Image","publishers":["/usb_cam","/farm_camera_publisher"],"available":true,"ambiguous":true},
					{"name":"/farm_camera/image_raw","type":"sensor_msgs/msg/Image","publishers":["/farm_camera_publisher"],"available":true},
					{"name":"/unused/image","type":"sensor_msgs/msg/Image","publishers":[],"available":false}
				]
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/ros/topic":
			var payload struct {
				Topic string `json:"topic"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatalf("decode topic payload: %v", err)
			}
			switchedTopic = payload.Topic
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"status":"switching"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	store, err := newCameraStore("http://192.0.2.1:8080", "")
	if err != nil {
		t.Fatal(err)
	}
	add := httptest.NewRequest(
		http.MethodPost,
		"/api/cameras",
		strings.NewReader(`{"name":"IP camera over ROS","address":"`+backend.URL+`","mode":"ros"}`),
	)
	add.Header.Set("Content-Type", "application/json")
	addResponse := httptest.NewRecorder()
	store.handleCameras(addResponse, add)
	if addResponse.Code != http.StatusCreated {
		t.Fatalf("add status = %d, body = %s", addResponse.Code, addResponse.Body.String())
	}
	var camera cameraDevice
	if err := json.NewDecoder(addResponse.Body).Decode(&camera); err != nil {
		t.Fatal(err)
	}
	if camera.ROSTopic != "/farm_camera/image_raw" {
		t.Fatalf("auto topic = %q, want /farm_camera/image_raw", camera.ROSTopic)
	}
	if switchedTopic != camera.ROSTopic {
		t.Fatalf("switched topic = %q, want %q", switchedTopic, camera.ROSTopic)
	}
}

func TestROSCameraRawCanBeRelayedAcrossNetworks(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/raw" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
		_, _ = w.Write([]byte("--frame\r\nContent-Type: image/jpeg\r\n\r\nros-jpeg\r\n"))
	}))
	defer backend.Close()

	store, err := newCameraStore("http://192.0.2.1:8080", "")
	if err != nil {
		t.Fatal(err)
	}
	camera, err := store.add(cameraInput{
		Name:     "Remote ROS",
		Address:  backend.URL,
		Mode:     cameraModeROS,
		ROSTopic: "/image_raw",
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(
		http.MethodGet,
		"/api/cameras/"+camera.ID+"/raw",
		nil,
	)
	response := httptest.NewRecorder()
	store.handleCameraRoute(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("raw status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "ros-jpeg") {
		t.Fatalf("unexpected relayed ROS body: %s", response.Body.String())
	}
}
