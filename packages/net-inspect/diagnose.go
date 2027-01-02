package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

var errNotImplemented = errors.New("not implemented on this platform")

const (
	dnsQueryTimeout   = 3 * time.Second
	commandTimeout    = 8 * time.Second
	traceTimeout      = 12 * time.Second
	mtuProbeBudget    = 20 * time.Second
	publicDNSResolver = "223.5.5.5:53"
	publicDNSPod      = "119.29.29.29:53"
)

type DiagnosticReport struct {
	GatewayIP           string
	GatewayKnown        bool
	GatewayLatency      time.Duration
	GatewayLoss         float64
	GatewayProbed       bool
	AdapterName         string
	AdapterSpeed        string
	AdapterLinkOK       bool
	Adapters            []Adapter
	SelectedAdapterIP   string
	SelectedAdapterName string
	LinkDegraded        bool

	MaxPayload     int
	OptimumMTU     int
	MTUProbeStatus string

	ActiveConns    int
	TCPConns       int
	UDPConns       int
	CloseWaitLeaks []CloseWaitLeak
	NATChecked     bool
	DoubleNAT      bool
	TraceComplete  bool

	ProxyEnabled    bool
	ProxyServer     string
	PACUrl          string
	ProxyIsOrphaned bool
	EnvProxies      []string

	TotalHosts     int
	HostsAnomalies []HostsAnomaly
	HostsBlocks    []HostsAnomaly

	LocalDNSSpeed time.Duration
	AliDNSSpeed   time.Duration
	DNSPodSpeed   time.Duration
	DNSHijacked   bool
	DNSFailed     bool
	DNSCompared   bool
	DNSMismatch   bool

	Failed        bool
	Unimplemented []string
	ManualReview  []string
}

type HostsAnomaly struct {
	Domain string
	IP     string
	Reason string
}

type CloseWaitLeak struct {
	PID         int
	ProcessName string
	Count       int
}

type Adapter struct {
	Index                int    `json:"Index"`
	Name                 string `json:"Name"`
	InterfaceDescription string `json:"InterfaceDescription"`
	LinkSpeed            string `json:"LinkSpeed"`
	Status               string `json:"Status"`
	IPv4Address          string `json:"IPv4Address"`
	Gateway              string `json:"Gateway"`
	GatewayLatency       time.Duration
	GatewayLoss          float64
	InternetOK           bool
	IsOK                 bool
}

type AdapterList []Adapter

func (al *AdapterList) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '[' {
		type Alias AdapterList
		return json.Unmarshal(trimmed, (*Alias)(al))
	}
	var single Adapter
	if err := json.Unmarshal(trimmed, &single); err != nil {
		return err
	}
	*al = []Adapter{single}
	return nil
}

func (r *DiagnosticReport) markFailed() {
	r.Failed = true
}

func (r *DiagnosticReport) noteUnimplemented(check string) {
	r.Unimplemented = append(r.Unimplemented, check)
	r.Failed = true
}

func (r *DiagnosticReport) noteManual(item string) {
	r.ManualReview = append(r.ManualReview, item)
}

func isPrivateIP(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	if ip4[0] == 10 {
		return true
	}
	if ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31 {
		return true
	}
	if ip4[0] == 192 && ip4[1] == 168 {
		return true
	}
	if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
		return true
	}
	return false
}

func isBlockOrLoopbackIP(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsUnspecified()
}

func parsePingOutput(output string) (time.Duration, float64) {
	var avgLatency time.Duration
	loss := 100.0

	lossIndex := strings.Index(output, "%")
	if lossIndex != -1 {
		start := lossIndex
		for start > 0 && ((output[start-1] >= '0' && output[start-1] <= '9') || output[start-1] == '.') {
			start--
		}
		if start < lossIndex {
			_, _ = fmt.Sscanf(output[start:lossIndex], "%f", &loss)
		}
	}

	rtIndex := strings.Index(output, "round-trip")
	if rtIndex != -1 {
		lines := strings.Split(output[rtIndex:], "\n")
		if len(lines) > 0 {
			line := lines[0]
			eqIndex := strings.Index(line, "=")
			if eqIndex != -1 {
				statsStr := strings.TrimSpace(line[eqIndex+1:])
				statsStr = strings.TrimSuffix(statsStr, " ms")
				parts := strings.Split(statsStr, "/")
				if len(parts) >= 2 {
					var avgMs float64
					if _, err := fmt.Sscanf(parts[1], "%f", &avgMs); err == nil {
						avgLatency = time.Duration(avgMs * float64(time.Millisecond))
					}
				}
			}
		}
	} else {
		avgIndex := strings.Index(output, "Average =")
		if avgIndex == -1 {
			avgIndex = strings.Index(output, "平均 =")
		}
		if avgIndex != -1 {
			str := output[avgIndex:]
			msIndex := strings.Index(str, "ms")
			if msIndex != -1 {
				var msVal int
				equalIndex := strings.Index(str, "=")
				if equalIndex != -1 && equalIndex < msIndex {
					numStr := strings.TrimSpace(str[equalIndex+1 : msIndex])
					if strings.Contains(numStr, "<") {
						numStr = "0"
					}
					_, _ = fmt.Sscanf(numStr, "%d", &msVal)
					avgLatency = time.Duration(msVal) * time.Millisecond
				}
			}
		}
	}
	return avgLatency, loss
}

func checkProxyAlive(server string) bool {
	if server == "" {
		return false
	}
	endpoints := []string{}
	if strings.Contains(server, ";") {
		parts := strings.Split(server, ";")
		for _, part := range parts {
			if strings.Contains(part, "=") {
				subparts := strings.SplitN(part, "=", 2)
				if len(subparts) == 2 {
					endpoints = append(endpoints, subparts[1])
				}
			} else {
				endpoints = append(endpoints, part)
			}
		}
	} else {
		endpoints = append(endpoints, server)
	}

	for _, ep := range endpoints {
		ep = strings.TrimSpace(ep)
		ep = strings.TrimPrefix(ep, "http://")
		ep = strings.TrimPrefix(ep, "https://")
		if ep == "" {
			continue
		}
		conn, err := net.DialTimeout("tcp", ep, 500*time.Millisecond)
		if err == nil {
			conn.Close()
			return true
		}
	}
	return false
}

func envProxyValues() []string {
	keys := []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"}
	seen := map[string]bool{}
	var out []string
	for _, key := range keys {
		val := strings.TrimSpace(os.Getenv(key))
		if val == "" || seen[val] {
			continue
		}
		seen[val] = true
		out = append(out, key+"="+val)
	}
	return out
}

func formatLatency(d time.Duration) string {
	if d <= 0 {
		return "N/A"
	}
	if d < time.Millisecond {
		return "<1ms"
	}
	return fmt.Sprintf("%dms", d.Milliseconds())
}

func testDNSServer(dnsServer string, domain string, localIP string) ([]string, time.Duration, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dnsQueryTimeout)
	defer cancel()
	r := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialer := &net.Dialer{Timeout: dnsQueryTimeout}
			if localIP != "" {
				if strings.HasPrefix(network, "tcp") {
					if addr, err := net.ResolveTCPAddr("tcp", localIP+":0"); err == nil {
						dialer.LocalAddr = addr
					}
				} else {
					if addr, err := net.ResolveUDPAddr("udp", localIP+":0"); err == nil {
						dialer.LocalAddr = addr
					}
				}
			}
			return dialer.DialContext(ctx, network, dnsServer)
		},
	}
	start := time.Now()
	ips, err := r.LookupHost(ctx, domain)
	return ips, time.Since(start), err
}

func testLocalDNS(domain string, localIP string) ([]string, time.Duration, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dnsQueryTimeout)
	defer cancel()
	if localIP == "" {
		start := time.Now()
		ips, err := net.DefaultResolver.LookupHost(ctx, domain)
		return ips, time.Since(start), err
	}
	r := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialer := &net.Dialer{Timeout: dnsQueryTimeout}
			if strings.HasPrefix(network, "tcp") {
				if addr, err := net.ResolveTCPAddr("tcp", localIP+":0"); err == nil {
					dialer.LocalAddr = addr
				}
			} else {
				if addr, err := net.ResolveUDPAddr("udp", localIP+":0"); err == nil {
					dialer.LocalAddr = addr
				}
			}
			return dialer.DialContext(ctx, network, address)
		},
	}
	start := time.Now()
	ips, err := r.LookupHost(ctx, domain)
	return ips, time.Since(start), err
}

func diagnoseMTU(report *DiagnosticReport) {
	if !mtuProbeSupported() {
		report.MTUProbeStatus = "unimplemented"
		report.noteUnimplemented("mtu")
		printColored("warning", "Path MTU discovery is not implemented on this platform.")
		return
	}

	target := "223.5.5.5"
	deadline := time.Now().Add(mtuProbeBudget)

	probe := func(size int) (bool, error) {
		if time.Now().After(deadline) {
			return false, errors.New("mtu probe timed out")
		}
		return testPingDF(target, size, report.SelectedAdapterIP)
	}

	ok, err := probe(1472)
	if err != nil && errors.Is(err, errNotImplemented) {
		report.MTUProbeStatus = "unimplemented"
		report.noteUnimplemented("mtu")
		printColored("warning", "Path MTU discovery is not implemented on this platform.")
		return
	}
	if err == nil && ok {
		report.MaxPayload = 1472
		report.OptimumMTU = 1500
		printColored("success", getT(ResultSuccess), fmt.Sprintf(getT(PMTUOpt), report.OptimumMTU, report.MaxPayload))
		return
	}

	smallOK, smallErr := probe(1000)
	if smallErr != nil || !smallOK {
		report.MTUProbeStatus = "inconclusive"
		report.noteManual("path MTU probe was inconclusive because the ICMP target did not answer")
		printColored("warning", getT(ResultWarning), "Path MTU discovery was inconclusive. Target 223.5.5.5 did not answer ICMP, so no MTU value was inferred.")
		return
	}

	low, high := 1000, 1472
	best := 1000
	for low <= high {
		if time.Now().After(deadline) {
			report.MTUProbeStatus = "timeout"
			report.markFailed()
			printColored("danger", getT(ResultDanger), "Path MTU discovery timed out before a stable payload size was found.")
			return
		}
		mid := (low + high) / 2
		midOK, midErr := probe(mid)
		if midErr == nil && midOK {
			best = mid
			low = mid + 1
		} else {
			high = mid - 1
		}
	}

	report.MaxPayload = best
	report.OptimumMTU = best + 28
	if report.OptimumMTU == 1500 {
		printColored("success", getT(ResultSuccess), fmt.Sprintf(getT(PMTUOpt), report.OptimumMTU, report.MaxPayload))
		return
	}
	report.noteManual(fmt.Sprintf("path MTU is %d bytes", report.OptimumMTU))
	if report.OptimumMTU == 1492 {
		printColored("warning", getT(ResultWarning), fmt.Sprintf(getT(PMTUOpt), report.OptimumMTU, report.MaxPayload)+" (Standard PPPoE MTU detected, ensure router TCP MSS clamping is configured)")
		return
	}
	printColored("warning", getT(ResultWarning), fmt.Sprintf(getT(PMTUOpt), report.OptimumMTU, report.MaxPayload)+" (Sub-optimal Path MTU detected, potential VPN or customized tunneling)")
}

func watchedHostsDomains() map[string]bool {
	return map[string]bool{
		"baidu.com":         true,
		"qq.com":            true,
		"taobao.com":        true,
		"github.com":        true,
		"google.com":        true,
		"microsoft.com":     true,
		"windowsupdate.com": true,
	}
}

func isWatchedDomain(domain string, watched map[string]bool) bool {
	domainLower := strings.ToLower(domain)
	for w := range watched {
		if domainLower == w || strings.HasSuffix(domainLower, "."+w) {
			return true
		}
	}
	return false
}

func auditHostsContent(content string, resolve func(string) ([]string, error)) (int, []HostsAnomaly, []HostsAnomaly) {
	watched := watchedHostsDomains()
	activeMappings := 0
	var anomalies []HostsAnomaly
	var blocks []HostsAnomaly

	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.Index(line, "#"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		activeMappings++
		ip := fields[0]
		for _, domain := range fields[1:] {
			if !isWatchedDomain(domain, watched) {
				continue
			}
			switch {
			case isBlockOrLoopbackIP(ip):
				blocks = append(blocks, HostsAnomaly{Domain: domain, IP: ip, Reason: "local block or loopback override"})
			case isPrivateIP(ip):
				anomalies = append(anomalies, HostsAnomaly{Domain: domain, IP: ip, Reason: "watched domain mapped to a private address"})
			default:
				if resolve == nil {
					continue
				}
				resolved, err := resolve(domain)
				if err != nil || len(resolved) == 0 {
					continue
				}
				if !containsIP(resolved, ip) {
					anomalies = append(anomalies, HostsAnomaly{Domain: domain, IP: ip, Reason: "watched domain mapped to an address that public DNS did not return"})
				}
			}
		}
	}
	return activeMappings, anomalies, blocks
}

func containsIP(ips []string, want string) bool {
	wantIP := net.ParseIP(want)
	for _, ip := range ips {
		if ip == want {
			return true
		}
		if wantIP != nil {
			if parsed := net.ParseIP(ip); parsed != nil && parsed.Equal(wantIP) {
				return true
			}
		}
	}
	return false
}

func diagnoseHosts(report *DiagnosticReport) {
	hostsPath := getHostsPath()
	data, err := os.ReadFile(hostsPath) //nolint:gosec // path is the platform hosts file, not user input
	if err != nil {
		report.markFailed()
		printColored("danger", getT(ResultDanger), "Failed to read hosts file: "+err.Error())
		return
	}

	resolve := func(domain string) ([]string, error) {
		ips, _, err := testDNSServer(publicDNSResolver, domain, "")
		return ips, err
	}
	active, anomalies, blocks := auditHostsContent(string(data), resolve)
	report.TotalHosts = active
	report.HostsAnomalies = anomalies
	report.HostsBlocks = blocks

	for _, block := range blocks {
		printColored("info", getT(ResultInfo), fmt.Sprintf("Local hosts override: %s -> %s (%s)", block.Domain, block.IP, block.Reason))
	}
	for _, anomaly := range anomalies {
		report.markFailed()
		printColored("danger", getT(ResultDanger), fmt.Sprintf("Suspicious static mapping: %s -> %s (%s)", anomaly.Domain, anomaly.IP, anomaly.Reason))
	}

	if len(anomalies) > 0 {
		printColored("danger", getT(ResultDanger), fmt.Sprintf(getT(HostsStatus), active, len(anomalies)))
	} else {
		printColored("success", getT(ResultSuccess), fmt.Sprintf(getT(HostsStatus), active, 0))
	}
}

func ipListsDisagree(localIPs, publicIPs []string) bool {
	if len(localIPs) == 0 || len(publicIPs) == 0 {
		return false
	}
	for _, local := range localIPs {
		if containsIP(publicIPs, local) {
			return false
		}
	}
	return true
}

func diagnoseDNS(report *DiagnosticReport) {
	domain := "baidu.com"

	localIPs, localDur, localErr := testLocalDNS(domain, report.SelectedAdapterIP)
	aliIPs, aliDur, aliErr := testDNSServer(publicDNSResolver, domain, report.SelectedAdapterIP)
	podIPs, podDur, podErr := testDNSServer(publicDNSPod, domain, report.SelectedAdapterIP)

	localSpeedStr := "N/A"
	if localErr == nil {
		localSpeedStr = formatLatency(localDur)
		report.LocalDNSSpeed = localDur
	}
	aliSpeedStr := "N/A"
	if aliErr == nil {
		aliSpeedStr = formatLatency(aliDur)
		report.AliDNSSpeed = aliDur
	}
	podSpeedStr := "N/A"
	if podErr == nil {
		podSpeedStr = formatLatency(podDur)
		report.DNSPodSpeed = podDur
	}

	printColored("info", getT(ResultInfo), fmt.Sprintf(getT(DNSStatus), localSpeedStr, aliSpeedStr, podSpeedStr))

	if localErr != nil {
		report.DNSFailed = true
		report.DNSHijacked = false
		report.markFailed()
		printColored("danger", getT(ResultDanger), "Local DNS resolution failed. The network may be disconnected or the DNS configuration is invalid.")
		return
	}

	publicIPs := append([]string{}, aliIPs...)
	publicIPs = append(publicIPs, podIPs...)
	report.DNSCompared = aliErr == nil || podErr == nil

	localSuspicious := false
	for _, ip := range localIPs {
		if isBlockOrLoopbackIP(ip) || isPrivateIP(ip) {
			localSuspicious = true
			break
		}
	}

	if localSuspicious {
		publicAllPrivate := len(publicIPs) > 0
		for _, ip := range publicIPs {
			if !isBlockOrLoopbackIP(ip) && !isPrivateIP(ip) {
				publicAllPrivate = false
				break
			}
		}
		if report.DNSCompared && !publicAllPrivate {
			report.DNSHijacked = true
			report.markFailed()
			printColored("danger", getT(ResultDanger), "Local DNS returned a loopback or private address for baidu.com, while public resolvers returned public addresses.")
			return
		}
		printColored("warning", getT(ResultWarning), "Local DNS returned a loopback or private address for baidu.com. Public DNS comparison was unavailable, so this is not treated as confirmed hijacking.")
		return
	}

	if !report.DNSCompared {
		printColored("warning", getT(ResultWarning), "Local DNS resolution succeeded, but public resolvers could not be queried. Address safety was not verified.")
		if localDur > 100*time.Millisecond {
			printColored("warning", getT(ResultWarning), fmt.Sprintf("Local DNS resolution is slow (%s > 100ms)", formatLatency(localDur)))
		}
		return
	}

	if ipListsDisagree(localIPs, publicIPs) {
		report.DNSMismatch = true
		printColored("warning", getT(ResultWarning), "Local DNS answers for baidu.com do not overlap the answers from the queried public resolvers.")
	} else {
		printColored("success", getT(ResultSuccess), "Local DNS answers for baidu.com overlap the queried public resolver answers.")
	}

	if localDur > 100*time.Millisecond {
		printColored("warning", getT(ResultWarning), fmt.Sprintf("Local DNS resolution is slow (%s > 100ms)", formatLatency(localDur)))
	}
}
