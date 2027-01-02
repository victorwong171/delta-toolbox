package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
)

const appVersion = "1.1.0"

var colorEnabled = true
var quietOutput = false

func stdoutIsTerminal() bool {
	return fileIsTerminal(os.Stdout)
}

func stdinIsTerminal() bool {
	return fileIsTerminal(os.Stdin)
}

type Lang string

const (
	ZH Lang = "zh-CN"
	EN Lang = "en-US"
)

var currentLang Lang = EN

type TransKey int

const (
	Title TransKey = iota
	SystemInfo
	LocDetected
	PressAnyKey
	CategoryLink
	CategoryMTU
	CategoryNAT
	CategoryProxy
	CategoryHosts
	CategoryDNS
	Scanning
	ScanComplete
	ResultSuccess
	ResultWarning
	ResultDanger
	ResultInfo
	GatewayPing
	LinkSpeed
	PMTUOpt
	NATConnections
	CLOSEWAITLeak
	DoubleNAT
	ProxyStatus
	L3ProxyStatus
	HostsStatus
	DNSStatus
	FixPrompt
	FixSuccess
	FixFailed
	AdminRequired
	FixConfirmHint
	FixSkipped
	AdapterListHeader
	AdapterListItem
	DefaultAdapterPrompt
	SelectAdapterPrompt
	InvalidAdapterIndex
)

var translations = map[Lang]map[TransKey]string{
	ZH: {
		Title:                "==================== 网络卫士 (NetInspect) ====================",
		SystemInfo:           "系统语言: %s | 诊断开始时间: %s",
		LocDetected:          "系统语言设为中文 (zh-CN)。",
		PressAnyKey:          "\n诊断结束，请按回车键退出...",
		CategoryLink:         "[1] 物理链路与网关测试",
		CategoryMTU:          "[2] 路径 MTU (PMTU) 探测",
		CategoryNAT:          "[3] NAT 会话与套接字分析",
		CategoryProxy:        "[4] 代理与拦截器检测",
		CategoryHosts:        "[5] Hosts 文件审计",
		CategoryDNS:          "[6] DNS 健康度与劫持检测",
		Scanning:             "正在扫描 %s...",
		ScanComplete:         "所有诊断已完成！",
		ResultSuccess:        " [✔] 正常: %s",
		ResultWarning:        " [⚠] 警告: %s",
		ResultDanger:         " [✘] 严重: %s",
		ResultInfo:           " [i] 提示: %s",
		GatewayPing:          "网关 IP: %s, 延迟: %s, 丢包率: %s",
		LinkSpeed:            "网口名称: %s, 协商速率: %s, 状态: %s",
		PMTUOpt:              "最佳路径 MTU: %d 字节 (最大载荷: %d 字节)",
		NATConnections:       "活动连接数: %d (TCP: %d, UDP: %d)",
		CLOSEWAITLeak:        "进程 %s (PID: %d) 存在异常 CLOSE_WAIT 堆积 (%d 个)",
		DoubleNAT:            "检测到多重 NAT / CGNAT (第一跳: %s, 第二跳: %s, 第三跳: %s)",
		ProxyStatus:          "系统代理: %s, 代理地址: %s, PAC配置: %s",
		L3ProxyStatus:        "检测到活跃的 L3 虚拟网卡代理/VPN: %s (%s)",
		HostsStatus:          "Hosts 文件共 %d 条有效映射，异常条目: %d",
		DNSStatus:            "解析延迟: 本地DNS %s | AliDNS %s | DNSPod %s",
		FixPrompt:            "--> 是否尝试修复此问题？[%s] (yes/no): ",
		FixSuccess:           "修复成功: %s",
		FixFailed:            "修复失败: %s",
		AdminRequired:        "此操作需要管理员权限！请右键以管理员身份运行此程序。",
		FixConfirmHint:       "请输入 yes 或 no 确认！",
		FixSkipped:           "已跳过此项修复。",
		AdapterListHeader:    "检测到的网卡列表 / Detected Network Adapters:",
		AdapterListItem:      "[%d] 网卡: %-25s | IP: %-15s | 网关: %-15s | 状态: %-12s | 互联网: %s",
		DefaultAdapterPrompt: "默认通畅网卡为: [%d] %s (%s)。是否基于此网卡进行下一步探测？(y/n, 默认 yes): ",
		SelectAdapterPrompt:  "请输入要使用的网卡序号 (1-%d): ",
		InvalidAdapterIndex:  "无效的序号，请重新输入！",
	},
	EN: {
		Title:                "==================== NetInspect Diagnostics ====================",
		SystemInfo:           "System Language: %s | Diagnostic Time: %s",
		LocDetected:          "System language set to English (en-US).",
		PressAnyKey:          "\nDiagnostics finished, press enter to exit...",
		CategoryLink:         "[1] Physical Link & Gateway Diagnostic",
		CategoryMTU:          "[2] Path MTU (PMTU) Discovery",
		CategoryNAT:          "[3] NAT Session & Socket Analysis",
		CategoryProxy:        "[4] Proxy & Interceptor Diagnostic",
		CategoryHosts:        "[5] Hosts File Auditor",
		CategoryDNS:          "[6] DNS Health & Hijacking Audit",
		Scanning:             "Scanning %s...",
		ScanComplete:         "All diagnostics completed!",
		ResultSuccess:        " [✔] Normal: %s",
		ResultWarning:        " [⚠] Warning: %s",
		ResultDanger:         " [✘] Danger: %s",
		ResultInfo:           " [i] Info: %s",
		GatewayPing:          "Gateway IP: %s, Latency: %s, Packet Loss: %s",
		LinkSpeed:            "Adapter: %s, Negotiation Speed: %s, Status: %s",
		PMTUOpt:              "Optimal Path MTU: %d bytes (Max Payload: %d bytes)",
		NATConnections:       "Active connections: %d (TCP: %d, UDP: %d)",
		CLOSEWAITLeak:        "Process %s (PID: %d) has CLOSE_WAIT socket accumulation (%d connections)",
		DoubleNAT:            "Double NAT or CGNAT detected (Hop 1: %s, Hop 2: %s, Hop 3: %s)",
		ProxyStatus:          "System Proxy: %s, Server: %s, PAC Url: %s",
		L3ProxyStatus:        "Active L3 TUN/TAP Proxy/VPN detected: %s (%s)",
		HostsStatus:          "Hosts File: %d active mappings, %d anomalies",
		DNSStatus:            "Resolution Latency: Local DNS %s | AliDNS %s | DNSPod %s",
		FixPrompt:            "--> Do you want to fix this? [%s] (yes/no): ",
		FixSuccess:           "Fix succeeded: %s",
		FixFailed:            "Fix failed: %s",
		AdminRequired:        "This action requires Administrator privileges! Please re-run as Administrator.",
		FixConfirmHint:       "Please enter yes or no to confirm!",
		FixSkipped:           "Skipped this fix.",
		AdapterListHeader:    "Detected Network Adapters:",
		AdapterListItem:      "[%d] Adapter: %-25s | IP: %-15s | GW: %-15s | Status: %-12s | Internet: %s",
		DefaultAdapterPrompt: "Default adapter: [%d] %s (%s). Proceed with this adapter? (y/n, default yes): ",
		SelectAdapterPrompt:  "Please enter the adapter number to use (1-%d): ",
		InvalidAdapterIndex:  "Invalid number, please try again!",
	},
}

func getT(key TransKey) string {
	return translations[currentLang][key]
}

func detectLanguage() {
	if detectLanguagePlatform() {
		currentLang = ZH
		return
	}
	langEnv := os.Getenv("LANG")
	if strings.Contains(strings.ToLower(langEnv), "zh") {
		currentLang = ZH
		return
	}
	currentLang = EN
}

func printColored(level string, format string, args ...interface{}) {
	out := os.Stdout
	if quietOutput {
		out = os.Stderr
	}
	if !colorEnabled {
		_, _ = fmt.Fprintf(out, format+"\n", args...)
		return
	}
	var color string
	switch level {
	case "success":
		color = "\033[32m"
	case "warning":
		color = "\033[33m"
	case "danger":
		color = "\033[31m"
	case "info":
		color = "\033[36m"
	default:
		color = "\033[0m"
	}
	reset := "\033[0m"
	_, _ = fmt.Fprintf(out, "%s"+format+"%s\n", append([]interface{}{color}, append(args, reset)...)...)
}

func main() {
	// CLI Flag parsing
	clashMode := flag.Bool("clash", false, "Enable Clash Verge all-node latency testing mode / 开启 Clash Verge 全节点延迟测试模式")
	clashHosts := flag.String("clash-hosts", "http://www.google.com/generate_204,https://www.github.com", "Comma-separated target hosts/URLs for latency testing / 逗号分隔的延迟测试目标 URL")
	clashAPI := flag.String("clash-api", "", "Manual Clash controller URL (e.g. http://127.0.0.1:9097) / 手动指定 Clash API 控制器地址")
	clashSecret := flag.String("clash-secret", "", "Manual Clash controller secret / 手动指定 Clash 密钥")
	clashConcurrency := flag.Int("clash-concurrency", 15, "Max concurrent latency tests / 最大并发测试协程数")
	clashTimeout := flag.Int("clash-timeout", 3000, "Timeout for each latency test in ms / 每个测试的超时时间 (毫秒)")
	jsonOut := flag.Bool("json", false, "Print machine-readable JSON and skip interactive prompts / 输出 JSON 并跳过交互确认")
	showVersion := flag.Bool("version", false, "Print version and exit / 打印版本后退出")

	flag.Parse()

	if *showVersion {
		fmt.Println(appVersion)
		return
	}

	enableAnsiColor()
	colorEnabled = stdoutIsTerminal() && os.Getenv("NO_COLOR") == ""
	detectLanguage()

	if *clashMode {
		quietOutput = *jsonOut
		if err := runClashTest(*clashHosts, *clashAPI, *clashSecret, *clashConcurrency, *clashTimeout, *jsonOut); err != nil {
			os.Exit(1)
		}
		return
	}

	interactive := stdinIsTerminal() && !*jsonOut
	quietOutput = *jsonOut
	if !*jsonOut {
		fmt.Println(getT(Title))
		fmt.Printf(getT(SystemInfo)+"\n", string(currentLang), time.Now().Format("2006-01-02 15:04:05"))
		fmt.Println(strings.Repeat("-", 60))
	}

	report := &DiagnosticReport{}
	scanner := bufio.NewScanner(os.Stdin)

	runDiagnosticStep(CategoryLink, func() {
		diagnoseLink(report)
	})

	selectAdapterInteractive(report, scanner, interactive)

	runDiagnosticStep(CategoryMTU, func() {
		diagnoseMTU(report)
	})

	runDiagnosticStep(CategoryNAT, func() {
		diagnoseNAT(report)
	})

	runDiagnosticStep(CategoryProxy, func() {
		diagnoseProxy(report)
	})

	runDiagnosticStep(CategoryHosts, func() {
		diagnoseHosts(report)
	})

	runDiagnosticStep(CategoryDNS, func() {
		diagnoseDNS(report)
	})

	if !*jsonOut {
		fmt.Println("\n" + getT(ScanComplete))
		fmt.Println(strings.Repeat("=", 60))
		runFixes(report, scanner, interactive)
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			os.Exit(1)
		}
	} else if interactive {
		fmt.Println(getT(PressAnyKey))
		_ = scanner.Scan()
	}

	if report.Failed {
		os.Exit(1)
	}
}

func runDiagnosticStep(catKey TransKey, fn func()) {
	if quietOutput {
		fn()
		return
	}
	if !stdoutIsTerminal() {
		fn()
		fmt.Println(getT(catKey))
		return
	}
	fmt.Printf(getT(Scanning)+"\r", getT(catKey))
	fn()
	fmt.Printf("\r\033[K%s\n", getT(catKey))
}

func selectAdapterInteractive(report *DiagnosticReport, scanner *bufio.Scanner, interactive bool) {
	if len(report.Adapters) == 0 {
		if !report.GatewayKnown {
			report.markFailed()
			if !quietOutput {
				printColored("warning", getT(ResultWarning), "No usable network adapter or default gateway was found.")
			}
		}
		return
	}

	if !quietOutput {
		fmt.Println()
		printColored("info", getT(AdapterListHeader))
		for i, ad := range report.Adapters {
			internetStatus := "Failed"
			if ad.InternetOK {
				internetStatus = "OK"
			}
			printColored("info", "  "+getT(AdapterListItem), i+1, ad.Name, ad.IPv4Address, ad.Gateway, ad.Status, internetStatus)
		}
		fmt.Println()
	}

	var selectedAd *Adapter

	// Find default working adapter
	defaultIdx := -1
	// 1. First choice: adapter matching default route gateway and is OK
	for i, ad := range report.Adapters {
		if ad.Gateway == report.GatewayIP && ad.IsOK && report.GatewayIP != "" {
			defaultIdx = i
			break
		}
	}
	// 2. Second choice: first physical adapter that is OK
	if defaultIdx == -1 {
		for i, ad := range report.Adapters {
			if ad.IsOK && !strings.Contains(ad.InterfaceDescription, "Virtual") && !strings.Contains(ad.InterfaceDescription, "VMware") && !strings.Contains(ad.InterfaceDescription, "VirtualBox") {
				defaultIdx = i
				break
			}
		}
	}
	// 3. Third choice: first adapter that is OK
	if defaultIdx == -1 {
		for i, ad := range report.Adapters {
			if ad.IsOK {
				defaultIdx = i
				break
			}
		}
	}
	// 4. Fourth choice: first adapter matching gateway
	if defaultIdx == -1 && report.GatewayIP != "" {
		for i, ad := range report.Adapters {
			if ad.Gateway == report.GatewayIP {
				defaultIdx = i
				break
			}
		}
	}

	if !interactive {
		if defaultIdx >= 0 {
			selectedAd = &report.Adapters[defaultIdx]
		} else if len(report.Adapters) > 0 {
			selectedAd = &report.Adapters[0]
		}
	} else if defaultIdx >= 0 && defaultIdx < len(report.Adapters) {
		defAd := report.Adapters[defaultIdx]
		prompt := fmt.Sprintf(getT(DefaultAdapterPrompt), defaultIdx+1, defAd.Name, defAd.IPv4Address)
		for {
			fmt.Print(prompt)
			if !scanner.Scan() {
				break
			}
			input := strings.ToLower(strings.TrimSpace(scanner.Text()))
			if input == "" || input == "y" || input == "yes" || input == "是" {
				selectedAd = &report.Adapters[defaultIdx]
				break
			}
			if input == "n" || input == "no" || input == "否" {
				break
			}
		}
	}

	if selectedAd == nil && interactive {
		prompt := fmt.Sprintf(getT(SelectAdapterPrompt), len(report.Adapters))
		for {
			fmt.Print(prompt)
			if !scanner.Scan() {
				break
			}
			input := strings.TrimSpace(scanner.Text())
			var idx int
			_, err := fmt.Sscanf(input, "%d", &idx)
			if err == nil && idx >= 1 && idx <= len(report.Adapters) {
				selectedAd = &report.Adapters[idx-1]
				break
			}
			printColored("danger", getT(InvalidAdapterIndex))
		}
	}

	// Update report with the selected adapter
	if selectedAd != nil {
		report.AdapterName = selectedAd.Name
		report.AdapterSpeed = selectedAd.LinkSpeed
		report.AdapterLinkOK = (selectedAd.Status == "Up")
		report.GatewayIP = selectedAd.Gateway
		report.SelectedAdapterIP = selectedAd.IPv4Address
		report.SelectedAdapterName = selectedAd.Name

		// Run final 4-packet gateway ping for detailed stats
		if report.GatewayIP != "" && report.SelectedAdapterIP != "" {
			runFinalGatewayPing(report)
			report.GatewayProbed = true
			report.GatewayKnown = true
		} else {
			report.GatewayLatency = selectedAd.GatewayLatency
			report.GatewayLoss = selectedAd.GatewayLoss
			report.GatewayProbed = selectedAd.Gateway != ""
		}

		if !quietOutput {
			printColored("success", "\n[✔] 已选择网卡 / Selected Adapter: %s (%s)", selectedAd.Name, selectedAd.IPv4Address)
		}
	}

	if quietOutput {
		if !report.GatewayProbed || report.GatewayLoss >= 100 {
			report.markFailed()
		}
		return
	}

	if !report.GatewayProbed {
		report.markFailed()
		printColored("warning", getT(ResultWarning), "Gateway reachability was not measured.")
	} else if report.GatewayLoss == 0 {
		printColored("success", getT(ResultSuccess), fmt.Sprintf(getT(GatewayPing), report.GatewayIP, formatLatency(report.GatewayLatency), fmt.Sprintf("%.0f%%", report.GatewayLoss)))
	} else if report.GatewayLoss < 100 {
		printColored("warning", getT(ResultWarning), fmt.Sprintf(getT(GatewayPing), report.GatewayIP, formatLatency(report.GatewayLatency), fmt.Sprintf("%.0f%%", report.GatewayLoss)))
	} else {
		report.markFailed()
		printColored("danger", getT(ResultDanger), fmt.Sprintf(getT(GatewayPing), report.GatewayIP, "N/A", "100%"))
	}

	if report.AdapterName != "" {
		isDegraded := false
		if strings.Contains(report.AdapterSpeed, "Mbps") {
			var speedVal int
			_, _ = fmt.Sscanf(report.AdapterSpeed, "%d", &speedVal)
			if speedVal <= 100 && (strings.Contains(strings.ToLower(report.AdapterName), "以太网") || strings.Contains(strings.ToLower(report.AdapterName), "ethernet")) {
				isDegraded = true
			}
		}
		if isDegraded {
			report.LinkDegraded = true
			report.noteManual("ethernet link negotiated at 100 Mbps or slower")
			printColored("warning", getT(ResultWarning), fmt.Sprintf(getT(LinkSpeed), report.AdapterName, report.AdapterSpeed, "Degraded (Negotiated at <=100Mbps Ethernet)"))
		} else {
			printColored("success", getT(ResultSuccess), fmt.Sprintf(getT(LinkSpeed), report.AdapterName, report.AdapterSpeed, "OK"))
		}
	}
	fmt.Println()
}
