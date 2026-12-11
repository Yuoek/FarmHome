package farmhome

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
)

type discoveredInferenceNode struct {
	Engine    string `json:"engine"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Detail    string `json:"detail,omitempty"`
	Available bool   `json:"available"`
}

type inferenceDiscoveryResponse struct {
	CIDRs   []string                  `json:"cidrs"`
	Scanned int                       `json:"scanned"`
	Nodes   []discoveredInferenceNode `json:"nodes"`
}

func (s *inferenceNodeStore) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		job := startDiscoveryJob("inference", func(ctx context.Context) (any, error) {
			cidrs := localPrivateIPv4CIDRs()
			hosts := scanHostsForCIDRs(cidrs, maxDiscoveryHosts)
			if len(hosts) == 0 {
				return inferenceDiscoveryResponse{
					CIDRs: cidrs,
					Nodes: []discoveredInferenceNode{},
				}, nil
			}
			nodes := discoverInferenceNodes(ctx, hosts)
			log.Printf("推理节点扫描完成 (%s): 检查 %d 个地址，发现 %d 个节点",
				strings.Join(cidrs, ", "), len(hosts), len(nodes))
			return inferenceDiscoveryResponse{
				CIDRs:   cidrs,
				Scanned: len(hosts),
				Nodes:   nodes,
			}, nil
		})
		writeJSON(w, http.StatusAccepted, map[string]any{
			"job_id": job.ID,
			"status": job.Status,
		})
	case http.MethodGet:
		job, ok := getDiscoveryJob(r.URL.Query().Get("job"), "inference")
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
			response := job.Result.(inferenceDiscoveryResponse)
			payload["cidrs"] = response.CIDRs
			payload["scanned"] = response.Scanned
			payload["nodes"] = response.Nodes
			statusCode = http.StatusOK
		} else if job.Status == "error" {
			statusCode = http.StatusOK
		}
		writeJSON(w, statusCode, payload)
	default:
		methodNotAllowed(w, http.MethodGet+", "+http.MethodPost)
	}
}

func discoverInferenceNodes(ctx context.Context, hosts []string) []discoveredInferenceNode {
	client := newLANDiscoveryHTTPClient()
	defer client.CloseIdleConnections()

	jobs := make(chan string)
	results := make(chan discoveredInferenceNode, len(hosts)*2)
	var workers sync.WaitGroup
	workerCount := min(maxDiscoveryWorkers, len(hosts))
	for range workerCount {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for host := range jobs {
				for _, node := range probeInferenceHost(ctx, client, host) {
					results <- node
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

	byEngine := make(map[string]discoveredInferenceNode)
	for node := range results {
		existing, exists := byEngine[node.Engine]
		if !exists || (!existing.Available && node.Available) {
			byEngine[node.Engine] = node
		}
	}
	nodes := make([]discoveredInferenceNode, 0, len(byEngine))
	for _, node := range byEngine {
		nodes = append(nodes, node)
	}
	sort.Slice(nodes, func(i, j int) bool {
		return inferenceEngineOrder(nodes[i].Engine) < inferenceEngineOrder(nodes[j].Engine)
	})
	return nodes
}

func probeInferenceHost(ctx context.Context, client *http.Client, host string) []discoveredInferenceNode {
	results := make(chan discoveredInferenceNode, 2)
	var probes sync.WaitGroup
	for _, port := range []string{"8090", "8080"} {
		probes.Add(1)
		go func(port string) {
			defer probes.Done()
			for _, scheme := range []string{"http", "https"} {
				baseURL := scheme + "://" + net.JoinHostPort(host, port)
				if node, ok := probeInferenceService(ctx, client, baseURL); ok {
					results <- node
					return
				}
			}
		}(port)
	}
	probes.Wait()
	close(results)
	nodes := make([]discoveredInferenceNode, 0, 2)
	for node := range results {
		nodes = append(nodes, node)
	}
	return nodes
}

func probeInferenceService(ctx context.Context, client *http.Client, baseURL string) (discoveredInferenceNode, bool) {
	for _, route := range []string{"/api/inference", "/api/status"} {
		status, payload, err := discoveryJSONRequest(ctx, client, strings.TrimRight(baseURL, "/")+route)
		if err != nil || status < 200 || status >= 300 {
			continue
		}
		engine := reportedInferenceEngine(payload)
		if engine == "" {
			continue
		}
		available := true
		if value, ok := payload["available"].(bool); ok {
			available = value
		}
		detail := "节点在线"
		if !available {
			detail = "节点在线，但推理模型尚未就绪"
		}
		return discoveredInferenceNode{
			Engine:    engine,
			Name:      defaultInferenceNodeName(engine) + " · " + hostFromBaseURL(baseURL),
			URL:       strings.TrimRight(baseURL, "/"),
			Detail:    detail,
			Available: available,
		}, true
	}
	return discoveredInferenceNode{}, false
}

func discoveryJSONRequest(ctx context.Context, client *http.Client, target string) (int, map[string]any, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cache-Control", "no-store")
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxDiscoveryResponseSize+1))
	if err != nil || len(data) > maxDiscoveryResponseSize {
		return response.StatusCode, nil, err
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		return response.StatusCode, nil, err
	}
	return response.StatusCode, payload, nil
}

func reportedInferenceEngine(payload map[string]any) string {
	label := strings.ToLower(strings.TrimSpace(firstString(
		payload,
		"engine",
		"inference_engine",
		"backend_type",
		"inference_backend",
		"compute_device",
		"backend",
	)))
	switch {
	case strings.Contains(label, "npu"),
		strings.Contains(label, "ascend"),
		strings.Contains(label, "cann"),
		strings.Contains(label, "neural"),
		strings.Contains(label, "tpu"):
		return "npu"
	case strings.Contains(label, "gpu"),
		strings.Contains(label, "cuda"),
		strings.Contains(label, "opencl"),
		strings.Contains(label, "vulkan"):
		return "gpu"
	case strings.Contains(label, "cpu"):
		return "cpu"
	default:
		return ""
	}
}

func hostFromBaseURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		return raw
	}
	return parsed.Hostname()
}
