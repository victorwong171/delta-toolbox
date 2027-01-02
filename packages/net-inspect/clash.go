package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	clashResponseLimit = 4 << 20
	delayUntested      = -2
	delayFailed        = -1
)

// Leaf proxy types whitelist
var leafProxyTypes = map[string]bool{
	"shadowsocks": true,
	"ss":          true,
	"vmess":       true,
	"vless":       true,
	"trojan":      true,
	"hysteria":    true,
	"hysteria2":   true,
	"tuic":        true,
	"snell":       true,
	"socks5":      true,
	"socks":       true,
	"http":        true,
	"wireguard":   true,
	"ssr":         true,
}

type ProxyDetail struct {
	Type string   `json:"type"`
	All  []string `json:"all"`
}

type ProxiesResponse struct {
	Proxies map[string]ProxyDetail `json:"proxies"`
}

type DelayResponse struct {
	Delay int `json:"delay"`
}

type NodeResult struct {
	Name         string         `json:"name"`
	Type         string         `json:"type"`
	Delays       map[string]int `json:"delays"`
	Avg          float64        `json:"average_ms"`
	SuccessCount int            `json:"success_count"`
	TargetCount  int            `json:"target_count"`
}

func clashConfigCandidates() []string {
	var paths []string

	home := os.Getenv("HOME")
	if home == "" {
		home = os.Getenv("USERPROFILE")
	}
	appData := os.Getenv("APPDATA")
	localAppData := os.Getenv("LOCALAPPDATA")

	addClient := func(root, name string) {
		if root == "" {
			return
		}
		dir := filepath.Join(root, name)
		paths = append(paths,
			filepath.Join(dir, "clash-verge.yaml"),
			filepath.Join(dir, "config.yaml"),
			filepath.Join(dir, "run", "config.yaml"),
			filepath.Join(dir, "verge.yaml"),
		)
	}

	if appData != "" {
		addClient(appData, "io.github.clash-verge-rev.clash-verge-rev")
		addClient(appData, "clash-verge")
		addClient(appData, "io.github.clash-verge.clash-verge-rev")
		addClient(appData, "mihomo-party")
		addClient(appData, "clash-nyanpasu")
	}
	if localAppData != "" {
		addClient(localAppData, "io.github.clash-verge-rev.clash-verge-rev")
	}

	if home != "" {
		macRoot := filepath.Join(home, "Library", "Application Support")
		addClient(macRoot, "io.github.clash-verge-rev.clash-verge-rev")
		addClient(macRoot, "clash-verge")
		addClient(macRoot, "mihomo-party")
		addClient(macRoot, "clash-nyanpasu")

		linuxShare := filepath.Join(home, ".local", "share")
		linuxConfig := filepath.Join(home, ".config")
		addClient(linuxShare, "io.github.clash-verge-rev.clash-verge-rev")
		addClient(linuxConfig, "io.github.clash-verge-rev.clash-verge-rev")
		addClient(linuxShare, "clash-verge")
		addClient(linuxConfig, "clash-verge")
		addClient(linuxShare, "mihomo-party")
		addClient(linuxConfig, "mihomo-party")
		addClient(linuxShare, "clash-nyanpasu")
		addClient(linuxConfig, "clash-nyanpasu")

		paths = append(paths,
			filepath.Join(home, ".config", "clash", "config.yaml"),
			filepath.Join(home, ".config", "mihomo", "config.yaml"),
			filepath.Join(home, ".config", "clash-verge", "clash-verge.yaml"),
			filepath.Join(home, ".config", "clash-verge", "config.yaml"),
		)
	}
	return paths
}

func normalizeController(controller string) string {
	controller = strings.TrimSpace(controller)
	if controller == "" {
		return ""
	}
	controller = strings.TrimPrefix(controller, "http://")
	controller = strings.TrimPrefix(controller, "https://")
	if strings.HasPrefix(controller, ":") {
		controller = "127.0.0.1" + controller
	}
	host, port, err := net.SplitHostPort(controller)
	if err != nil {
		return controller
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

func parseClashConfigYaml(path string) (string, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	var cfg struct {
		ExternalController string `yaml:"external-controller"`
		Secret             string `yaml:"secret"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return "", "", err
	}
	return normalizeController(cfg.ExternalController), cfg.Secret, nil
}

func controllerReachable(controller string) bool {
	controller = normalizeController(controller)
	if controller == "" {
		return false
	}
	conn, err := net.DialTimeout("tcp", controller, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// detectClashConfig finds a Clash/Mihomo controller and secret.
// Runtime files such as clash-verge.yaml are preferred, and a reachable
// controller is chosen over the first file that merely parses.
func detectClashConfig() (string, string) {
	type candidate struct {
		controller string
		secret     string
	}
	var parsed []candidate
	seen := map[string]bool{}

	for _, path := range clashConfigCandidates() {
		if seen[path] {
			continue
		}
		seen[path] = true
		if _, err := os.Stat(path); err != nil {
			continue
		}
		controller, secret, err := parseClashConfigYaml(path)
		if err != nil || controller == "" {
			continue
		}
		parsed = append(parsed, candidate{controller: controller, secret: secret})
		if controllerReachable(controller) {
			return controller, secret
		}
	}
	if len(parsed) > 0 {
		return parsed[0].controller, parsed[0].secret
	}
	return "", ""
}

func resolveClashSecret(manualSecret string) string {
	if manualSecret != "" {
		return manualSecret
	}
	if envSecret := strings.TrimSpace(os.Getenv("CLASH_SECRET")); envSecret != "" {
		return envSecret
	}
	_, secret := detectClashConfig()
	return secret
}

func parseClashTargets(hostsList string) ([]string, error) {
	raw := strings.Split(hostsList, ",")
	var targets []string
	for _, item := range raw {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		targets = append(targets, item)
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("clash hosts list is empty")
	}
	return targets, nil
}

func validateClashOptions(concurrency, timeoutMs int) error {
	if concurrency <= 0 {
		return fmt.Errorf("clash concurrency must be greater than 0")
	}
	if timeoutMs <= 0 {
		return fmt.Errorf("clash timeout must be greater than 0")
	}
	return nil
}

func clashAPIURL(api string) (string, error) {
	api = strings.TrimSpace(api)
	if api == "" {
		return "", fmt.Errorf("clash API address is empty")
	}
	if !strings.HasPrefix(api, "http://") && !strings.HasPrefix(api, "https://") {
		api = "http://" + api
	}
	parsed, err := url.Parse(api)
	if err != nil {
		return "", err
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("clash API address is invalid")
	}
	return strings.TrimRight(api, "/"), nil
}

func warnIfSecretOverHTTP(apiURL, secret string) {
	if secret == "" {
		return
	}
	parsed, err := url.Parse(apiURL)
	if err != nil {
		return
	}
	host := parsed.Hostname()
	ip := net.ParseIP(host)
	loopback := host == "localhost" || (ip != nil && ip.IsLoopback())
	if parsed.Scheme == "http" && !loopback {
		printColored("warning", "Clash secret will be sent over HTTP to a non-loopback controller. Prefer HTTPS or a local controller.")
	}
}

func readLimitedBody(resp *http.Response) ([]byte, error) {
	defer func() { _ = resp.Body.Close() }()
	return io.ReadAll(io.LimitReader(resp.Body, clashResponseLimit))
}

func fetchProxies(ctx context.Context, apiURL, secret string) (map[string]ProxyDetail, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", apiURL+"/proxies", nil)
	if err != nil {
		return nil, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("HTTP status %d", resp.StatusCode)
	}
	body, err := readLimitedBody(resp)
	if err != nil {
		return nil, err
	}
	var res ProxiesResponse
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}
	return res.Proxies, nil
}

func testProxyDelay(ctx context.Context, apiURL, secret, name, targetURL string, timeoutMs int) (int, error) {
	escapedName := url.PathEscape(name)
	query := url.Values{}
	query.Set("timeout", fmt.Sprintf("%d", timeoutMs))
	query.Set("url", targetURL)

	testURL := fmt.Sprintf("%s/proxies/%s/delay?%s", apiURL, escapedName, query.Encode())

	req, err := http.NewRequestWithContext(ctx, "GET", testURL, nil)
	if err != nil {
		return 0, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}

	client := &http.Client{
		Timeout: time.Duration(timeoutMs+1000) * time.Millisecond,
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return 0, fmt.Errorf("HTTP status %d", resp.StatusCode)
	}
	body, err := readLimitedBody(resp)
	if err != nil {
		return 0, err
	}

	var res DelayResponse
	if err := json.Unmarshal(body, &res); err != nil {
		return 0, err
	}
	return res.Delay, nil
}

func stringWidth(s string) int {
	width := 0
	for _, r := range s {
		if r > 127 {
			width += 2
		} else {
			width += 1
		}
	}
	return width
}

func padRight(s string, length int) string {
	w := stringWidth(s)
	if w >= length {
		return s
	}
	return s + strings.Repeat(" ", length-w)
}

func formatClashDelay(delay int) (colored string, raw string) {
	switch {
	case delay == delayUntested:
		return "\033[31mNo result\033[0m", "No result"
	case delay < 0:
		return "\033[31mTimeout\033[0m", "Timeout"
	case delay == 0:
		return "\033[32m<1 ms\033[0m", "<1 ms"
	case delay < 150:
		return fmt.Sprintf("\033[32m%d ms\033[0m", delay), fmt.Sprintf("%d ms", delay)
	case delay < 400:
		return fmt.Sprintf("\033[33m%d ms\033[0m", delay), fmt.Sprintf("%d ms", delay)
	default:
		return fmt.Sprintf("\033[31m%d ms\033[0m", delay), fmt.Sprintf("%d ms", delay)
	}
}

func runClashTest(hostsList, manualAPI, manualSecret string, concurrency, timeoutMs int, jsonOut bool) error {
	if err := validateClashOptions(concurrency, timeoutMs); err != nil {
		printColored("danger", "%s", err.Error())
		return err
	}
	targets, err := parseClashTargets(hostsList)
	if err != nil {
		printColored("danger", "%s", err.Error())
		return err
	}

	if !jsonOut {
		fmt.Println("\n\033[36m==================== Clash Verge Latency Test ====================\033[0m")
	}

	apiURL := manualAPI
	secret := manualSecret

	if apiURL == "" {
		if !jsonOut {
			fmt.Printf("Searching for Clash configuration... ")
		}
		detectedAPI, detectedSecret := detectClashConfig()
		if detectedAPI != "" {
			apiURL = detectedAPI
			if secret == "" {
				secret = detectedSecret
			}
			if !jsonOut {
				fmt.Println("\033[32mFound!\033[0m")
			}
		} else {
			if !jsonOut {
				fmt.Println("\033[31mNot found. Falling back to default localhost:9097.\033[0m")
			}
			apiURL = "127.0.0.1:9097"
		}
	}
	if secret == "" {
		secret = resolveClashSecret("")
	}

	apiURL, err = clashAPIURL(apiURL)
	if err != nil {
		printColored("danger", "%s", err.Error())
		return err
	}
	warnIfSecretOverHTTP(apiURL, secret)

	maskedSecret := "None"
	if secret != "" {
		maskedSecret = "set"
	}

	if !jsonOut {
		fmt.Printf("Controller API: \033[33m%s\033[0m | Secret Token: \033[33m%s\033[0m\n", apiURL, maskedSecret)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	proxies, err := fetchProxies(ctx, apiURL, secret)
	cancel()
	if err != nil {
		printColored("danger", "Failed to retrieve proxy list from Clash core API: %v", err)
		printColored("info", "Please make sure Clash / Clash Verge is running, the external controller is enabled, and the controller port is correct.")
		return err
	}

	var leafProxies []string
	proxyTypes := make(map[string]string)
	for name, detail := range proxies {
		lowerType := strings.ToLower(detail.Type)
		if leafProxyTypes[lowerType] {
			if name == "DIRECT" || name == "REJECT" || name == "GLOBAL" {
				continue
			}
			leafProxies = append(leafProxies, name)
			proxyTypes[name] = detail.Type
		}
	}

	totalNodes := len(leafProxies)
	if totalNodes == 0 {
		printColored("warning", "No backend proxy nodes found in Clash configuration.")
		return fmt.Errorf("no backend proxy nodes found")
	}

	if !jsonOut {
		fmt.Printf("Detected \033[32m%d\033[0m proxy nodes. Parsing target hosts...\n", totalNodes)
		fmt.Printf("Target Hosts: \033[35m%s\033[0m\n", strings.Join(targets, " | "))
		fmt.Printf("Testing with concurrency \033[32m%d\033[0m, timeout \033[32m%dms\033[0m...\n\n", concurrency, timeoutMs)
	}

	type Job struct {
		ProxyName string
		TargetURL string
	}
	type JobResult struct {
		ProxyName string
		TargetURL string
		Delay     int
	}

	jobsCount := len(leafProxies) * len(targets)
	jobs := make(chan Job, jobsCount)
	resultsChan := make(chan JobResult, jobsCount)

	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				ctxTest, cancelTest := context.WithTimeout(context.Background(), time.Duration(timeoutMs+500)*time.Millisecond)
				delay, err := testProxyDelay(ctxTest, apiURL, secret, job.ProxyName, job.TargetURL, timeoutMs)
				cancelTest()
				if err != nil {
					resultsChan <- JobResult{ProxyName: job.ProxyName, TargetURL: job.TargetURL, Delay: delayFailed}
				} else {
					resultsChan <- JobResult{ProxyName: job.ProxyName, TargetURL: job.TargetURL, Delay: delay}
				}
			}
		}()
	}

	for _, name := range leafProxies {
		for _, target := range targets {
			jobs <- Job{ProxyName: name, TargetURL: target}
		}
	}
	close(jobs)

	go func() {
		wg.Wait()
		close(resultsChan)
	}()

	nodeResults := make(map[string]*NodeResult)
	for _, name := range leafProxies {
		delays := make(map[string]int, len(targets))
		for _, target := range targets {
			delays[target] = delayUntested
		}
		nodeResults[name] = &NodeResult{
			Name:        name,
			Type:        proxyTypes[name],
			Delays:      delays,
			TargetCount: len(targets),
		}
	}

	for res := range resultsChan {
		nodeResults[res.ProxyName].Delays[res.TargetURL] = res.Delay
	}

	var list []*NodeResult
	anySuccess := false
	for _, res := range nodeResults {
		sum := 0
		successCount := 0
		for _, delay := range res.Delays {
			if delay >= 0 {
				sum += delay
				successCount++
			}
		}
		res.SuccessCount = successCount
		if successCount > 0 {
			res.Avg = float64(sum) / float64(successCount)
			anySuccess = true
		} else {
			res.Avg = 999999
		}
		list = append(list, res)
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].SuccessCount != list[j].SuccessCount {
			return list[i].SuccessCount > list[j].SuccessCount
		}
		if list[i].Avg != list[j].Avg {
			return list[i].Avg < list[j].Avg
		}
		return list[i].Name < list[j].Name
	})

	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(list); err != nil {
			return err
		}
	} else {
		printClashTable(list, targets)
	}

	if !anySuccess {
		return fmt.Errorf("all clash latency tests failed")
	}
	return nil
}

func printClashTable(list []*NodeResult, targets []string) {
	nameColWidth := 25
	for _, res := range list {
		w := stringWidth(res.Name)
		if w > nameColWidth {
			nameColWidth = w
		}
	}
	if nameColWidth > 45 {
		nameColWidth = 45
	}

	typeColWidth := 12
	targetColWidth := 15

	header := padRight("Proxy Node Name", nameColWidth) + " | " + padRight("Type", typeColWidth)
	for _, t := range targets {
		parsedURL, err := url.Parse(t)
		label := t
		if err == nil && parsedURL.Host != "" {
			label = parsedURL.Host
		}
		if len(label) > targetColWidth {
			label = label[:targetColWidth-3] + "..."
		}
		header += " | " + padRight(label, targetColWidth)
	}
	header += " | " + padRight("OK", 7) + " | " + padRight("Average", targetColWidth)

	fmt.Println(header)
	fmt.Println(strings.Repeat("-", stringWidth(header)))

	for _, res := range list {
		displayName := res.Name
		if stringWidth(displayName) > nameColWidth {
			displayNameRunes := displayName
			displayName = ""
			w := 0
			for _, r := range displayNameRunes {
				rw := 1
				if r > 127 {
					rw = 2
				}
				if w+rw > nameColWidth-3 {
					displayName += "..."
					break
				}
				displayName += string(r)
				w += rw
			}
		}

		line := padRight(displayName, nameColWidth) + " | " + padRight(res.Type, typeColWidth)
		for _, target := range targets {
			delay := res.Delays[target]
			colored, raw := formatClashDelay(delay)
			if !colorEnabled {
				colored = raw
			}
			pad := targetColWidth - stringWidth(raw)
			if pad < 0 {
				pad = 0
			}
			line += " | " + colored + strings.Repeat(" ", pad)
		}

		okRaw := fmt.Sprintf("%d/%d", res.SuccessCount, res.TargetCount)
		line += " | " + padRight(okRaw, 7)

		var avgStr, rawAvgStr string
		if res.SuccessCount == 0 {
			avgStr = "\033[31mFailed\033[0m"
			rawAvgStr = "Failed"
		} else if res.Avg < 1 {
			rawAvgStr = "<1 ms"
			avgStr = "\033[32m<1 ms\033[0m"
		} else if res.SuccessCount < res.TargetCount {
			rawAvgStr = fmt.Sprintf("%.1f ms", res.Avg)
			avgStr = fmt.Sprintf("\033[33m%s\033[0m", rawAvgStr)
		} else if res.Avg < 150 {
			rawAvgStr = fmt.Sprintf("%.1f ms", res.Avg)
			avgStr = fmt.Sprintf("\033[32m%s\033[0m", rawAvgStr)
		} else if res.Avg < 400 {
			rawAvgStr = fmt.Sprintf("%.1f ms", res.Avg)
			avgStr = fmt.Sprintf("\033[33m%s\033[0m", rawAvgStr)
		} else {
			rawAvgStr = fmt.Sprintf("%.1f ms", res.Avg)
			avgStr = fmt.Sprintf("\033[31m%s\033[0m", rawAvgStr)
		}
		if !colorEnabled {
			avgStr = rawAvgStr
		}
		pad := targetColWidth - stringWidth(rawAvgStr)
		if pad < 0 {
			pad = 0
		}
		line += " | " + avgStr + strings.Repeat(" ", pad)
		fmt.Println(line)
	}
	fmt.Println(strings.Repeat("=", stringWidth(header)))
	fmt.Println("Latency test completed.")
}
