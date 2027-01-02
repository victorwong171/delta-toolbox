//go:build windows

package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

func enableAnsiColor() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode := kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode := kernel32.NewProc("SetConsoleMode")

	handle, err := syscall.GetStdHandle(syscall.STD_OUTPUT_HANDLE)
	if err != nil {
		return
	}

	var mode uint32
	ret, _, _ := procGetConsoleMode.Call(uintptr(handle), uintptr(unsafe.Pointer(&mode)))
	if ret == 0 {
		return
	}

	mode |= 0x0004 // ENABLE_VIRTUAL_TERMINAL_PROCESSING
	_, _, _ = procSetConsoleMode.Call(uintptr(handle), uintptr(mode))

	procSetConsoleOutputCP := kernel32.NewProc("SetConsoleOutputCP")
	_, _, _ = procSetConsoleOutputCP.Call(65001)
}

func mtuProbeSupported() bool {
	return true
}

func runTimedCommand(timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := withTimeout(timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ping", args...) //nolint:gosec // binary is ping; callers validate IP arguments
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

func detectLanguagePlatform() bool {
	cmd := exec.Command("reg", "query", "HKCU\\Control Panel\\International", "/v", "LocaleName")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err == nil {
		output := out.String()
		if strings.Contains(output, "zh-") {
			return true
		}
	}
	return false
}

func getHostsPath() string {
	return filepath.Join(os.Getenv("SystemRoot"), "System32", "drivers", "etc", "hosts")
}

func isAdminOrRoot() bool {
	ret, _, _ := syscall.NewLazyDLL("shell32.dll").NewProc("IsUserAnAdmin").Call()
	return ret != 0
}

func getNetAdapters() ([]Adapter, error) {
	cmd := exec.Command("powershell", "-NoProfile", "-Command", `[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; Get-NetAdapter | ForEach-Object {
		$config = Get-NetIPConfiguration -InterfaceIndex $_.InterfaceIndex -ErrorAction SilentlyContinue
		$ipv4 = $config.IPv4Address.IPAddress
		if ($ipv4 -is [array]) { $ipv4 = $ipv4[0] }
		$gw = $config.IPv4DefaultGateway.NextHop
		if ($gw -is [array]) { $gw = $gw[0] }
		[PSCustomObject]@{
			Index                = $_.InterfaceIndex
			Name                 = $_.Name
			InterfaceDescription = $_.InterfaceDescription
			LinkSpeed            = $_.LinkSpeed
			Status               = $_.Status
			IPv4Address          = $ipv4
			Gateway              = $gw
		}
	} | ConvertTo-Json`)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}

	var adapters AdapterList
	if err := json.Unmarshal(out.Bytes(), &adapters); err != nil {
		return nil, err
	}
	return []Adapter(adapters), nil
}

func probePing(sourceIP, target string) (time.Duration, float64) {
	if !validProbeIP(sourceIP) || !validProbeIP(target) {
		return 0, 100.0
	}
	args := []string{"-n", "2", "-w", "500", "-S", sourceIP, target}
	if strings.Contains(sourceIP, ":") {
		args = append([]string{"-6"}, args...)
	}
	output, _ := runTimedCommand(commandTimeout, args...)
	return parsePingOutput(output)
}

func runFinalGatewayPing(report *DiagnosticReport) {
	if report.GatewayIP == "" || report.SelectedAdapterIP == "" {
		return
	}
	if !validProbeIP(report.SelectedAdapterIP) || !validProbeIP(report.GatewayIP) {
		report.GatewayLoss = 100
		return
	}
	args := []string{"-n", "4", "-w", "1000", "-S", report.SelectedAdapterIP, report.GatewayIP}
	if strings.Contains(report.SelectedAdapterIP, ":") {
		args = append([]string{"-6"}, args...)
	}
	output, _ := runTimedCommand(commandTimeout, args...)
	report.GatewayLatency, report.GatewayLoss = parsePingOutput(output)
}

func getProcessMap() (map[int]string, error) {
	cmd := exec.Command("tasklist", "/FO", "CSV", "/NH")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}

	r := csv.NewReader(&out)
	records, err := r.ReadAll()
	if err != nil {
		return nil, err
	}

	processMap := make(map[int]string)
	for _, record := range records {
		if len(record) >= 2 {
			name := record[0]
			pidStr := record[1]
			var pid int
			if _, err := fmt.Sscanf(pidStr, "%d", &pid); err == nil {
				processMap[pid] = name
			}
		}
	}
	return processMap, nil
}

func parseProxySettings(output string) (bool, string, string) {
	enabled := false
	server := ""
	pacUrl := ""

	lines := strings.Split(output, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ProxyEnable") {
			parts := strings.Fields(line)
			if len(parts) >= 3 {
				val := parts[len(parts)-1]
				if val == "0x1" {
					enabled = true
				}
			}
		} else if strings.HasPrefix(line, "ProxyServer") {
			parts := strings.Fields(line)
			if len(parts) >= 3 {
				server = strings.Join(parts[2:], " ")
			}
		} else if strings.HasPrefix(line, "AutoConfigURL") {
			parts := strings.Fields(line)
			if len(parts) >= 3 {
				pacUrl = strings.Join(parts[2:], " ")
				if pacUrl != "" {
					enabled = true
				}
			}
		}
	}
	return enabled, server, pacUrl
}

func testPingDF(target string, size int, sourceIP string) (bool, error) {
	if !validProbeIP(target) {
		return false, fmt.Errorf("invalid ping target")
	}
	args := []string{target, "-f", "-n", "1", "-l", fmt.Sprintf("%d", size), "-w", "1000"}
	if sourceIP != "" {
		if !validProbeIP(sourceIP) {
			return false, fmt.Errorf("invalid source address")
		}
		if strings.Contains(sourceIP, ":") {
			args = append([]string{"-6"}, args...)
		}
		args = append(args, "-S", sourceIP)
	}
	output, _ := runTimedCommand(commandTimeout, args...)
	if strings.Contains(output, "Reply from") || strings.Contains(output, "来自") || strings.Contains(output, "bytes=") || strings.Contains(output, "字节=") {
		return true, nil
	}
	if strings.Contains(output, "fragmented") || strings.Contains(output, "分片") {
		return false, nil
	}
	return false, fmt.Errorf("timeout or unreachable")
}

func diagnoseLink(report *DiagnosticReport) {
	cmd := exec.Command("powershell", "-NoProfile", "-Command", "[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; Get-NetRoute -DestinationPrefix '0.0.0.0/0' | Sort-Object RouteMetric | Select-Object -First 1 -ExpandProperty NextHop")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err == nil {
		report.GatewayIP = strings.TrimSpace(out.String())
	}
	if report.GatewayIP == "" {
		report.GatewayKnown = false
		printColored("warning", getT(ResultWarning), "Default gateway was not found.")
	} else {
		report.GatewayKnown = true
	}

	adapters, err := getNetAdapters()
	if err != nil {
		report.markFailed()
		printColored("danger", "Failed to retrieve network adapters: "+err.Error())
		return
	}

	var wg sync.WaitGroup
	probedAdapters := make([]Adapter, len(adapters))
	copy(probedAdapters, adapters)

	for i := range probedAdapters {
		ad := &probedAdapters[i]
		if ad.Status != "Up" || ad.IPv4Address == "" {
			continue
		}

		wg.Add(1)
		go func(a *Adapter) {
			defer wg.Done()
			gwLatency := time.Duration(0)
			gwLoss := 100.0
			internetOK := false

			// Probe gateway
			if a.Gateway != "" {
				gwLatency, gwLoss = probePing(a.IPv4Address, a.Gateway)
			}

			// Probe internet
			_, pubLoss := probePing(a.IPv4Address, "223.5.5.5")
			if pubLoss < 100.0 {
				internetOK = true
			}

			a.GatewayLatency = gwLatency
			a.GatewayLoss = gwLoss
			a.InternetOK = internetOK
			a.IsOK = (gwLoss < 100.0 || internetOK)
		}(ad)
	}
	wg.Wait()

	report.Adapters = probedAdapters
}

func diagnoseNAT(report *DiagnosticReport) {
	cmd := exec.Command("netstat", "-ano")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		printColored("danger", getT(ResultDanger), "Failed to execute netstat -ano: "+err.Error())
		return
	}

	lines := strings.Split(out.String(), "\n")
	tcpCount := 0
	udpCount := 0
	closeWaitMap := make(map[int]int)

	for _, line := range lines {
		line = strings.TrimSpace(line)
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		proto := strings.ToUpper(fields[0])
		if proto == "TCP" {
			state := ""
			pid := 0
			if len(fields) >= 5 {
				state = strings.ToUpper(fields[3])
				_, _ = fmt.Sscanf(fields[4], "%d", &pid)
			}
			if state != "LISTENING" && state != "LISTEN" {
				tcpCount++
			}
			if state == "CLOSE_WAIT" && pid > 0 {
				closeWaitMap[pid]++
			}
		} else if proto == "UDP" {
			udpCount++
		}
	}

	report.TCPConns = tcpCount
	report.UDPConns = udpCount
	report.ActiveConns = tcpCount + udpCount

	report.NATChecked = true
	if report.ActiveConns < 500 {
		printColored("success", getT(ResultSuccess), fmt.Sprintf(getT(NATConnections), report.ActiveConns, report.TCPConns, report.UDPConns)+" (local non-listening sockets)")
	} else if report.ActiveConns < 1000 {
		printColored("warning", getT(ResultWarning), fmt.Sprintf(getT(NATConnections), report.ActiveConns, report.TCPConns, report.UDPConns)+" (elevated local socket count)")
	} else {
		printColored("warning", getT(ResultWarning), fmt.Sprintf(getT(NATConnections), report.ActiveConns, report.TCPConns, report.UDPConns)+" (high local socket count; this is not a direct measurement of router NAT capacity)")
	}

	processMap, _ := getProcessMap()
	leakDetected := false
	for pid, count := range closeWaitMap {
		if count >= 30 {
			procName := "Unknown"
			if name, ok := processMap[pid]; ok {
				procName = name
			}
			report.CloseWaitLeaks = append(report.CloseWaitLeaks, CloseWaitLeak{
				PID:         pid,
				ProcessName: procName,
				Count:       count,
			})
			leakDetected = true
			report.markFailed()
			report.noteManual(fmt.Sprintf("CLOSE_WAIT accumulation in %s (%d)", procName, pid))
			printColored("danger", getT(ResultDanger), fmt.Sprintf(getT(CLOSEWAITLeak), procName, pid, count))
		}
	}
	if !leakDetected {
		printColored("success", getT(ResultSuccess), "No CLOSE_WAIT socket leaks detected.")
	}

	traceArgs := []string{"-d", "-h", "3", "8.8.8.8"}
	if report.SelectedAdapterIP != "" && strings.Contains(report.SelectedAdapterIP, ":") && validProbeIP(report.SelectedAdapterIP) {
		traceArgs = []string{"-6", "-S", report.SelectedAdapterIP, "-d", "-h", "3", "2001:4860:4860::8888"}
	} else if report.SelectedAdapterIP != "" {
		printColored("info", "Windows IPv4 traceroute follows the system default route and cannot be bound to the selected adapter.")
	}
	traceCtx, traceCancel := withTimeout(traceTimeout)
	traceCmd := exec.CommandContext(traceCtx, "tracert", traceArgs...)
	var traceOut bytes.Buffer
	traceCmd.Stdout = &traceOut
	traceErr := traceCmd.Run()
	traceCancel()

	traceLines := strings.Split(traceOut.String(), "\n")
	hops := []string{}
	for _, line := range traceLines {
		line = strings.TrimSpace(line)
		fields := strings.Fields(line)
		if len(fields) >= 5 {
			ipCandidate := fields[len(fields)-1]
			if net.ParseIP(ipCandidate) != nil {
				hops = append(hops, ipCandidate)
			}
		}
	}

	privateHops := 0
	privateIPs := []string{"N/A", "N/A", "N/A"}
	for i, hopIP := range hops {
		if i < 3 {
			privateIPs[i] = hopIP
			if isPrivateIP(hopIP) {
				privateHops++
			}
		}
	}

	report.TraceComplete = traceErr == nil && len(hops) >= 2
	if !report.TraceComplete {
		report.noteManual("double NAT check was inconclusive because traceroute returned fewer than two hops")
		printColored("warning", getT(ResultWarning), "Double NAT check was inconclusive because traceroute did not return enough hops.")
	} else if privateHops >= 2 {
		report.DoubleNAT = true
		report.noteManual("double NAT or CGNAT suspected")
		printColored("warning", getT(ResultWarning), fmt.Sprintf(getT(DoubleNAT), privateIPs[0], privateIPs[1], privateIPs[2]))
	} else {
		printColored("success", getT(ResultSuccess), "No double NAT or CGNAT was detected in the observed path hops.")
	}
}

func diagnoseProxy(report *DiagnosticReport) {
	cmd := exec.Command("reg", "query", "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Internet Settings")
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run()

	enabled, server, pacUrl := parseProxySettings(out.String())
	report.ProxyEnabled = enabled
	report.ProxyServer = server
	report.PACUrl = pacUrl
	report.EnvProxies = envProxyValues()

	proxyStr := "Disabled"
	if enabled {
		proxyStr = "Enabled"
	}
	if len(report.EnvProxies) > 0 {
		proxyStr = fmt.Sprintf("%s (Env: %s)", proxyStr, strings.Join(report.EnvProxies, ", "))
	}

	if enabled && server != "" {
		alive := checkProxyAlive(server)
		if !alive {
			report.ProxyIsOrphaned = true
			report.markFailed()
			printColored("danger", getT(ResultDanger), fmt.Sprintf(getT(ProxyStatus), proxyStr, server, pacUrl)+" (configured proxy server is not accepting connections)")
		} else {
			printColored("info", getT(ResultInfo), fmt.Sprintf(getT(ProxyStatus), proxyStr, server, pacUrl))
		}
	} else if enabled {
		printColored("info", getT(ResultInfo), fmt.Sprintf(getT(ProxyStatus), proxyStr, "N/A", pacUrl)+" (PAC is enabled; no manual proxy server was checked)")
	} else if len(report.EnvProxies) > 0 {
		printColored("info", getT(ResultInfo), fmt.Sprintf(getT(ProxyStatus), proxyStr, "N/A", "N/A"))
	} else {
		printColored("success", getT(ResultSuccess), fmt.Sprintf(getT(ProxyStatus), "Disabled", "N/A", "N/A"))
	}

	// Scan active L3 virtual network proxy/VPN adapters
	if adapters, err := getNetAdapters(); err == nil {
		for _, ad := range adapters {
			if isVPNOrProxyAdapter(ad) {
				printColored("info", getT(ResultInfo), fmt.Sprintf(getT(L3ProxyStatus), ad.Name, ad.InterfaceDescription))
			}
		}
	}
}
