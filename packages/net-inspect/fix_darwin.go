//go:build darwin

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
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

func disableMacProxy() error {
	cmd := exec.Command("networksetup", "-listallnetworkservices")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return err
	}
	var failures []string
	lines := strings.Split(out.String(), "\n")
	changed := 0
	for _, service := range lines {
		service = strings.TrimSpace(service)
		if service == "" || strings.Contains(service, "*") || strings.Contains(service, "An asterisk") {
			continue
		}
		for _, flag := range []string{"-setwebproxystate", "-setsecurewebproxystate", "-setautoproxyurlstate"} {
			if err := exec.Command("networksetup", flag, service, "off").Run(); err != nil { //nolint:gosec // service comes from networksetup
				failures = append(failures, service+": "+err.Error())
				continue
			}
			changed++
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("failed to disable proxy on %d service action(s): %s", len(failures), strings.Join(failures, "; "))
	}
	if changed == 0 {
		return fmt.Errorf("no network services were updated")
	}
	return nil
}

func runFixes(report *DiagnosticReport, scanner *bufio.Scanner, interactive bool) {
	anyIssues := false

	if report.ProxyIsOrphaned {
		anyIssues = true
		prompt := fmt.Sprintf(getT(FixPrompt), "Disable System Proxy / 禁用系统代理")
		if confirmFix(prompt, scanner, interactive) {
			if !isAdminOrRoot() {
				printColored("warning", "Disabling system proxy may require root privileges on macOS.")
			}
			if err := disableMacProxy(); err == nil {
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
				printColored("danger", "This action requires root privileges! Please run with: sudo ./net_inspect")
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
				printColored("warning", "mDNSResponder reload requires root privileges.")
			}
			_ = exec.Command("dscacheutil", "-flushcache").Run()
			cmd := exec.Command("killall", "-HUP", "mDNSResponder")
			if err := cmd.Run(); err == nil {
				printColored("success", getT(FixSuccess), "DNS cache flushed and mDNSResponder restarted.")
			} else {
				printColored("danger", getT(FixFailed), err.Error())
			}
		} else if interactive {
			fmt.Println(getT(FixSkipped))
		}
	}

	if report.GatewayProbed && report.GatewayLoss == 100 && report.AdapterName != "" {
		anyIssues = true
		prompt := fmt.Sprintf(getT(FixPrompt), fmt.Sprintf("Renew DHCP configuration on %s / 重新获取 IP 地址", report.AdapterName))
		if confirmFix(prompt, scanner, interactive) {
			if !isAdminOrRoot() {
				printColored("danger", "Renewing DHCP requires root privileges! Please run with: sudo ./net_inspect")
			} else {
				printColored("info", fmt.Sprintf("Renewing DHCP on interface %s...", report.AdapterName))
				cmd := exec.Command("ipconfig", "set", report.AdapterName, "DHCP")
				if err := cmd.Run(); err == nil {
					printColored("success", getT(FixSuccess), "DHCP lease renewed.")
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
