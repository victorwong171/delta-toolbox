//go:build !windows && !darwin

package main

import (
	"os"
	"strings"
)

func enableAnsiColor() {}

func detectLanguagePlatform() bool {
	return false
}

func getHostsPath() string {
	return "/etc/hosts"
}

func mtuProbeSupported() bool {
	return false
}

func getProcessMap() (map[int]string, error) {
	return nil, errNotImplemented
}

func testPingDF(target string, size int, sourceIP string) (bool, error) {
	return false, errNotImplemented
}

func getNetAdapters() ([]Adapter, error) {
	return nil, errNotImplemented
}

func diagnoseLink(report *DiagnosticReport) {
	report.noteUnimplemented("link")
	printColored("warning", "Physical link diagnostics are not implemented on this platform.")
}

func diagnoseNAT(report *DiagnosticReport) {
	report.noteUnimplemented("nat")
	printColored("warning", "NAT diagnostics are not implemented on this platform.")
}

func diagnoseProxy(report *DiagnosticReport) {
	report.EnvProxies = envProxyValues()
	if len(report.EnvProxies) == 0 {
		report.noteUnimplemented("proxy")
		printColored("warning", "System proxy diagnostics are not implemented on this platform.")
		return
	}
	printColored("info", getT(ResultInfo), "Environment proxy variables are set: "+strings.Join(report.EnvProxies, ", "))
	for _, item := range report.EnvProxies {
		_, value, ok := strings.Cut(item, "=")
		if ok && !checkProxyAlive(proxyHostPort(value)) {
			printColored("warning", getT(ResultWarning), "Environment proxy is set but the proxy endpoint did not accept a TCP connection: "+value)
		}
	}
	report.noteUnimplemented("proxy")
	printColored("warning", "System proxy diagnostics are not implemented on this platform.")
}

func proxyHostPort(value string) string {
	value = strings.TrimSpace(value)
	for _, prefix := range []string{"http://", "https://", "socks5://", "socks://"} {
		value = strings.TrimPrefix(value, prefix)
	}
	return value
}

func isAdminOrRoot() bool {
	return os.Geteuid() == 0
}

func runFinalGatewayPing(report *DiagnosticReport) {
	// Not implemented on other platforms
}
