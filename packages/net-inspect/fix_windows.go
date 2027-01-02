//go:build windows

package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"time"
)

func isHostsWritable() bool {
	hostsPath := getHostsPath()
	file, err := os.OpenFile(hostsPath, os.O_WRONLY, 0) //nolint:gosec // path is the platform hosts file
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}

func runFixes(report *DiagnosticReport, scanner *bufio.Scanner, interactive bool) {
	anyIssues := false

	if report.ProxyIsOrphaned {
		anyIssues = true
		prompt := fmt.Sprintf(getT(FixPrompt), "Disable System Proxy / 禁用系统代理")
		if confirmFix(prompt, scanner, interactive) {
			cmd := exec.Command("reg", "add", "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Internet Settings", "/v", "ProxyEnable", "/t", "REG_DWORD", "/d", "0", "/f")
			if err := cmd.Run(); err == nil {
				printColored("success", getT(FixSuccess), "System Proxy disabled.")
			} else {
				printColored("danger", getT(FixFailed), err.Error())
			}
		} else if interactive {
			fmt.Println(getT(FixSkipped))
		}
	}

	if len(report.HostsAnomalies) > 0 {
		anyIssues = true
		prompt := fmt.Sprintf(getT(FixPrompt), "Remove flagged Hosts mappings / 仅删除已标记的 Hosts 映射")
		if confirmFix(prompt, scanner, interactive) {
			if !isAdminOrRoot() || !isHostsWritable() {
				printColored("danger", "%s", getT(AdminRequired))
			} else if err := applyHostsFix(report.HostsAnomalies); err == nil {
				printColored("success", getT(FixSuccess), "Flagged hosts mappings removed.")
			} else {
				printColored("danger", getT(FixFailed), err.Error())
			}
		} else if interactive {
			fmt.Println(getT(FixSkipped))
		}
	}

	if report.DNSHijacked || report.DNSFailed || report.GatewayLoss > 0 || report.LocalDNSSpeed > 100*time.Millisecond {
		anyIssues = true
		prompt := fmt.Sprintf(getT(FixPrompt), "Flush DNS Cache / 清理 DNS 缓存")
		if confirmFix(prompt, scanner, interactive) {
			if !isAdminOrRoot() {
				printColored("warning", "Running without Administrator privileges. Flush DNS might fail.")
			}
			cmd := exec.Command("ipconfig", "/flushdns")
			if err := cmd.Run(); err == nil {
				printColored("success", getT(FixSuccess), "DNS cache flushed.")
			} else {
				printColored("danger", getT(FixFailed), err.Error())
			}
		} else if interactive {
			fmt.Println(getT(FixSkipped))
		}
	}

	if report.GatewayProbed && report.GatewayLoss == 100 {
		anyIssues = true
		adapter := report.SelectedAdapterName
		if adapter == "" {
			adapter = report.AdapterName
		}
		prompt := fmt.Sprintf(getT(FixPrompt), "Release & Renew DHCP IP Lease on the selected adapter / 仅对所选网卡重新获取 IP")
		if confirmFix(prompt, scanner, interactive) {
			if adapter == "" {
				printColored("danger", getT(FixFailed), "No selected adapter is available, so DHCP renew was not applied to every interface.")
			} else if !isAdminOrRoot() {
				printColored("danger", "%s", getT(AdminRequired))
			} else {
				printColored("info", "Releasing IP on %s...", adapter)
				_ = exec.Command("ipconfig", "/release", adapter).Run() //nolint:gosec // adapter name comes from the OS adapter list
				printColored("info", "Renewing IP on %s...", adapter)
				cmd := exec.Command("ipconfig", "/renew", adapter) //nolint:gosec // adapter name comes from the OS adapter list
				if err := cmd.Run(); err == nil {
					printColored("success", getT(FixSuccess), "IP address renewed on "+adapter+".")
				} else {
					printColored("danger", getT(FixFailed), err.Error())
				}
			}
		} else if interactive {
			fmt.Println(getT(FixSkipped))
		}
	}

	printFixSummary(report, anyIssues, interactive)
}
