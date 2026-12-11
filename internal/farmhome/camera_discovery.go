package farmhome

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxDiscoveryHosts        = 254
	maxDiscoveryWorkers      = 48
	maxDiscoveryResponseSize = 64 << 10
	discoveryPortTimeout     = 350 * time.Millisecond
)

type discoveredCameraSource struct {
	Name     string `json:"name"`
	Address  string `json:"address"`
	Port     int    `json:"port"`
	Mode     string `json:"mode"`
	ROSTopic string `json:"ros_topic,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

type cameraDiscoveryResponse struct {
	CIDRs   []string                 `json:"cidrs"`
	Scanned int                      `json:"scanned"`
	Cameras []discoveredCameraSource `json:"cameras"`
}

func (s *cameraStore) handleCameraDiscovery(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		job := startDiscoveryJob("cameras", func(ctx context.Context) (any, error) {
			cidrs := localPrivateIPv4CIDRs()
			hosts := scanHostsForCIDRs(cidrs, maxDiscoveryHosts)
			if len(hosts) == 0 {
				return cameraDiscoveryResponse{
					CIDRs:   cidrs,
					Cameras: []discoveredCameraSource{},
				}, nil
			}
			cameras := discoverCameraSources(ctx, hosts)
			log.Printf("视频源扫描完成 (%s): 检查 %d 个地址，发现 %d 个视频源",
				strings.Join(cidrs, ", "), len(hosts), len(cameras))
			return cameraDiscoveryResponse{
				CIDRs:   cidrs,
				Scanned: len(hosts),
				Cameras: cameras,
			}, nil
		})
		writeJSON(w, http.StatusAccepted, map[string]any{
			"job_id": job.ID,
			"status": job.Status,
		})
	case http.MethodGet:
		job, ok := getDiscoveryJob(r.URL.Query().Get("job"), "cameras")
		if !ok {
			writeJSONError(w, http.StatusNotFound, "扫描任务不存在或已过期")
			return
		}
		payload := map[string]any{
			"job_id": job.ID,
			"status": job.Status,
		}
		if job.Error != "" {
			payload["error"] = job.Error
		}
		statusCode := http.StatusAccepted
		if job.Status == "complete" {
			response := job.Result.(cameraDiscoveryResponse)
			payload["cidrs"] = response.CIDRs
			payload["scanned"] = response.Scanned
			payload["cameras"] = response.Cameras
			statusCode = http.StatusOK
		} else if job.Status == "error" {
			statusCode = http.StatusOK
		}
		writeJSON(w, statusCode, payload)
	default:
		methodNotAllowed(w, http.MethodGet+", "+http.MethodPost)
	}
}

func localPrivateIPv4CIDRs() []string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return []string{}
	}
	seen := make(map[string]struct{})
	result := make([]string, 0, 2)
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, addressErr := iface.Addrs()
		if addressErr != nil {
			continue
		}
		for _, address := range addresses {
			ipNet, ok := address.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			bits, size := ipNet.Mask.Size()
			if ip == nil || size != 32 || bits < 8 || bits > 30 || !ip.IsPrivate() {
				continue
			}
			addr, ok := netip.AddrFromSlice(ip)
			if !ok {
				continue
			}
			cidr := netip.PrefixFrom(addr.Unmap(), bits).String()
			if _, exists := seen[cidr]; exists {
				continue
			}
			seen[cidr] = struct{}{}
			result = append(result, cidr)
		}
	}
	sort.Strings(result)
	return result
}

// scanHostsForCIDRs bounds wide private networks around each local address.
// This mirrors the App's on-device scan so a /16 network cannot turn into a
// multi-million-address request.
func scanHostsForCIDRs(cidrs []string, maxHosts int) []string {
	if maxHosts <= 0 {
		return []string{}
	}
	seen := make(map[netip.Addr]struct{})
	result := make([]string, 0, maxHosts)
	for _, raw := range cidrs {
		original, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err != nil || !original.Addr().Is4() {
			continue
		}
		prefix := original.Masked()
		bits := prefix.Bits()
		if bits < 8 || bits > 30 {
			continue
		}
		network := ipv4ToUint32(prefix.Addr())
		broadcast := network | (^uint32(0) >> bits)
		first := network + 1
		last := broadcast - 1
		if last < first {
			continue
		}
		count := uint64(last-first) + 1
		if count > uint64(maxHosts) {
			// Prefer a bounded window around this interface instead of walking
			// an entire large private network.
			local := ipv4ToUint32(original.Addr())
			start := local
			halfWindow := uint32(maxHosts / 2)
			if local >= first+halfWindow {
				start = local - halfWindow
			} else {
				start = first
			}
			finish := start + uint32(maxHosts) - 1
			if finish > last {
				finish = last
				start = finish - uint32(maxHosts) + 1
			}
			if start < first {
				start = first
			}
			first, last = start, finish
		}
		for value := first; value <= last && len(result) < maxHosts; value++ {
			addr := uint32ToIPv4(value)
			if _, exists := seen[addr]; exists {
				continue
			}
			seen[addr] = struct{}{}
			result = append(result, addr.String())
		}
		if len(result) >= maxHosts {
			break
		}
	}
	return result
}

func ipv4ToUint32(addr netip.Addr) uint32 {
	bytes := addr.As4()
	return binary.BigEndian.Uint32(bytes[:])
}

func uint32ToIPv4(value uint32) netip.Addr {
	var bytes [4]byte
	binary.BigEndian.PutUint32(bytes[:], value)
	return netip.AddrFrom4(bytes)
}

func newLANDiscoveryHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			// Discovery must talk directly to the LAN. An HTTP proxy in the
			// environment cannot reach private camera addresses.
			Proxy: nil,
			DialContext: (&net.Dialer{
				Timeout:   time.Second,
				KeepAlive: 5 * time.Second,
			}).DialContext,
			TLSClientConfig:       &tls.Config{InsecureSkipVerify: true}, // Private-LAN cameras commonly use self-signed certificates.
			TLSHandshakeTimeout:   1500 * time.Millisecond,
			ResponseHeaderTimeout: 1800 * time.Millisecond,
			MaxIdleConns:          maxDiscoveryWorkers * 3,
			IdleConnTimeout:       5 * time.Second,
		},
		Timeout: 3 * time.Second,
	}
}

func discoverCameraSources(ctx context.Context, hosts []string) []discoveredCameraSource {
	client := newLANDiscoveryHTTPClient()
	defer client.CloseIdleConnections()

	jobs := make(chan string)
	results := make(chan discoveredCameraSource, len(hosts)*3)
	var workers sync.WaitGroup
	workerCount := min(maxDiscoveryWorkers, len(hosts))
	for range workerCount {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for host := range jobs {
				for _, candidate := range probeCameraHost(ctx, client, host) {
					results <- candidate
				}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, host := range hosts {
			select {
			case jobs <- host:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		workers.Wait()
		close(results)
	}()

	byAddress := make(map[string]discoveredCameraSource)
	for candidate := range results {
		key := strings.ToLower(candidate.Address)
		if _, exists := byAddress[key]; !exists {
			byAddress[key] = candidate
		}
	}
	cameras := make([]discoveredCameraSource, 0, len(byAddress))
	for _, camera := range byAddress {
		cameras = append(cameras, camera)
	}
	sort.Slice(cameras, func(i, j int) bool {
		if cameras[i].Address == cameras[j].Address {
			return cameras[i].Mode < cameras[j].Mode
		}
		return cameras[i].Address < cameras[j].Address
	})
	return cameras
}

// probeCameraHost checks listening ports before issuing HTTP/TLS requests.
// Private-LAN camera servers often drop concurrent discovery connections, so
// each host's service identification is kept sequential.
func probeCameraHost(ctx context.Context, client *http.Client, host string) []discoveredCameraSource {
	candidates := make([]discoveredCameraSource, 0, 4)
	if probeLANPort(ctx, host, "4444") {
		ipAddress := "https://" + net.JoinHostPort(host, "4444")
		ipFound := probeHTTPSource(ctx, client, ipAddress+"/info.json")
		if !ipFound {
			ipAddress = "http://" + net.JoinHostPort(host, "4444")
			ipFound = probeHTTPSource(ctx, client, ipAddress+"/info.json")
		}
		if ipFound {
			candidates = append(candidates, discoveredCameraSource{
				Name:    "IP 摄像头 · " + host,
				Address: ipAddress,
				Port:    4444,
				Mode:    cameraModeMJPEG,
				Detail:  "同网段 IP 摄像头",
			})
		}
	}

	if probeLANPort(ctx, host, "8095") {
		topic, ok := probeROSCameraSource(ctx, client, host)
		if ok {
			candidates = append(candidates, discoveredCameraSource{
				Name:     "ROS 视频 · " + host,
				Address:  "http://" + net.JoinHostPort(host, "8095"),
				Port:     8095,
				Mode:     cameraModeROS,
				ROSTopic: topic,
				Detail:   "同网段 PC ROS 视频桥",
			})
		}
	}

	for _, port := range []string{"8080", "8081"} {
		if !probeLANPort(ctx, host, port) {
			continue
		}
		for _, scheme := range []string{"http", "https"} {
			baseURL := scheme + "://" + net.JoinHostPort(host, port)
			if probeVideoService(ctx, client, baseURL) {
				candidates = append(candidates, discoveredCameraSource{
					Name:    "检测视频源 · " + host + ":" + port,
					Address: baseURL,
					Port:    portNumber(port),
					Mode:    cameraModeDetector,
					Detail:  "同网段 YOLO 检测服务",
				})
				break
			}
		}
	}
	return candidates
}

func probeLANPort(ctx context.Context, host, port string) bool {
	dialer := net.Dialer{Timeout: discoveryPortTimeout}
	connection, err := dialer.DialContext(
		ctx,
		"tcp",
		net.JoinHostPort(host, port),
	)
	if err != nil {
		return false
	}
	_ = connection.Close()
	return true
}

func probeVideoService(ctx context.Context, client *http.Client, baseURL string) bool {
	for _, route := range []string{"/api/status", "/api/inference"} {
		if probeHTTPSource(ctx, client, strings.TrimRight(baseURL, "/")+route) {
			return true
		}
	}
	return false
}

func portNumber(raw string) int {
	value, _ := strconv.Atoi(raw)
	return value
}

func probeHTTPSource(ctx context.Context, client *http.Client, target string) bool {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return false
	}
	request.Header.Set("Accept", "application/json,image/*,*/*")
	request.Header.Set("Cache-Control", "no-store")
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
	return response.StatusCode >= 200 && response.StatusCode < 300
}

func probeROSCameraSource(ctx context.Context, client *http.Client, host string) (string, bool) {
	target := "http://" + net.JoinHostPort(host, "8095") + "/api/ros/topics"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", false
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cache-Control", "no-store")
	response, err := client.Do(request)
	if err != nil {
		return "", false
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxDiscoveryResponseSize+1))
	if err != nil || len(data) > maxDiscoveryResponseSize {
		return "", false
	}
	var payload rosTopicsPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", false
	}
	topic, err := preferredROSTopic(payload)
	if err != nil {
		return "", false
	}
	return topic, true
}
