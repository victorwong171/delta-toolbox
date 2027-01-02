package main

import (
	"bufio"
	"fmt"
	"strings"
)

func confirmFix(promptText string, scanner *bufio.Scanner, interactive bool) bool {
	if !interactive {
		return false
	}
	for {
		fmt.Print(promptText)
		if !scanner.Scan() {
			return false
		}
		input := strings.ToLower(strings.TrimSpace(scanner.Text()))
		if input == "yes" || input == "y" || input == "是" {
			return true
		}
		if input == "no" || input == "n" || input == "否" {
			return false
		}
		fmt.Println(getT(FixConfirmHint))
	}
}

func printFixSummary(report *DiagnosticReport, anyIssues bool, interactive bool) {
	if len(report.ManualReview) > 0 || len(report.CloseWaitLeaks) > 0 || report.DoubleNAT || report.LinkDegraded || report.DNSMismatch || (report.MTUProbeStatus != "" && report.MTUProbeStatus != "unimplemented") {
		anyIssues = true
		printColored("info", "Some findings have no automatic fix and need manual review.")
	}
	if len(report.Unimplemented) > 0 {
		printColored("warning", "Some checks are not implemented on this platform: %s", strings.Join(report.Unimplemented, ", "))
	}
	if !interactive && anyIssues {
		printColored("info", "Interactive fixes were skipped because standard input is not a terminal.")
	}
	if !anyIssues && len(report.Unimplemented) == 0 {
		printColored("success", "No issues found that require automated remediation fixes.")
	}
}
