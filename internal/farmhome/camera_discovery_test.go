package farmhome

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestScanHostsForCIDRsStaysBounded(t *testing.T) {
	hosts := scanHostsForCIDRs([]string{"10.20.30.40/16"}, 254)
	if len(hosts) > 254 {
		t.Fatalf("returned %d hosts, want at most 254", len(hosts))
	}
	found := false
	for _, host := range hosts {
		if host == "10.20.30.40" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("bounded scan omitted the local address")
	}
}

func TestScanHostsForCIDRsSkipsNetworkAndDeduplicates(t *testing.T) {
	hosts := scanHostsForCIDRs([]string{
		"192.168.1.42/24",
		"192.168.1.42/24",
	}, 254)
	if len(hosts) != 254 {
		t.Fatalf("got %d hosts, want 254", len(hosts))
	}
	seen := make(map[string]bool)
	for _, host := range hosts {
		if host == "192.168.1.0" || host == "192.168.1.255" {
			t.Fatalf("scan includes network or broadcast address: %s", host)
		}
		if seen[host] {
			t.Fatalf("duplicate host: %s", host)
		}
		seen[host] = true
	}
}

func TestProbeHTTPSourceRecognizesSuccessfulLocalService(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"camera_online":true}`))
	}))
	defer server.Close()

	if !probeHTTPSource(context.Background(), server.Client(), server.URL+"/api/status") {
		t.Fatal("expected local service probe to succeed")
	}
	if probeHTTPSource(context.Background(), server.Client(), server.URL+"/missing") {
		t.Fatal("expected a missing endpoint to be rejected")
	}
}

func TestProbeLANPortRecognizesOpenAndClosedPorts(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	if !probeLANPort(context.Background(), "127.0.0.1", port) {
		t.Fatal("expected an open local TCP port to be recognized")
	}

	_ = listener.Close()
	if probeLANPort(context.Background(), "127.0.0.1", port) {
		t.Fatal("expected a closed local TCP port to be rejected")
	}
}

func TestCameraDiscoveryRejectsNonPost(t *testing.T) {
	store := &cameraStore{}
	request := httptest.NewRequest(http.MethodPut, "/api/cameras/discover", nil)
	response := httptest.NewRecorder()
	store.handleCameraDiscovery(response, request)
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusMethodNotAllowed)
	}
}

func TestLiveCameraDiscovery(t *testing.T) {
	if os.Getenv("FARMHOME_LIVE_DISCOVERY") == "" {
		t.Skip("set FARMHOME_LIVE_DISCOVERY=1 to scan the current LAN")
	}
	cidrs := localPrivateIPv4CIDRs()
	hosts := scanHostsForCIDRs(cidrs, maxDiscoveryHosts)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cameras := discoverCameraSources(ctx, hosts)
	if len(cameras) == 0 {
		t.Fatalf("no video sources found on %v after scanning %d hosts", cidrs, len(hosts))
	}
	for _, camera := range cameras {
		t.Logf("found %s %s in %s", camera.Mode, camera.Address, camera.Detail)
	}
}
