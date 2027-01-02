//go:build !windows && !darwin

package main

import (
	"bufio"
	"fmt"
	"os"
)

func isHostsWritable() bool {
	file, err := os.OpenFile(getHostsPath(), os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}

func runFixes(report *DiagnosticReport, scanner *bufio.Scanner, interactive bool) {
	anyIssues := false

	if len(report.HostsAnomalies) > 0 {
		anyIssues = true
		prompt := fmt.Sprintf(getT(FixPrompt), "Remove flagged Hosts mappings / 仅删除已标记的 Hosts 映射")
		if confirmFix(prompt, scanner, interactive) {
			if !isAdminOrRoot() || !isHostsWritable() {
				printColored("danger", "This action requires root privileges to edit the hosts file.")
			} else if err := applyHostsFix(report.HostsAnomalies); err == nil {
				printColored("success", getT(FixSuccess), "Flagged hosts mappings removed.")
			} else {
				printColored("danger", getT(FixFailed), err.Error())
			}
		} else if interactive {
			fmt.Println(getT(FixSkipped))
		}
	}

	if report.DNSHijacked || report.DNSFailed {
		anyIssues = true
		printColored("info", "DNS cache flushing is not implemented on this platform.")
	}

	printFixSummary(report, anyIssues, interactive)
	if !anyIssues && len(report.Unimplemented) > 0 {
		printColored("info", "Platform-specific proxy and DHCP repairs are not supported here.")
	}
}
