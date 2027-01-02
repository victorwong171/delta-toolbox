//go:build windows || darwin

package main

import (
	"context"
	"net"
	"strings"
	"time"
)

func isVPNOrProxyAdapter(ad Adapter) bool {
	if ad.Status != "Up" {
		return false
	}
	name := strings.ToLower(ad.Name)
	desc := strings.ToLower(ad.InterfaceDescription)

	keywords := []string{"clash", "mihomo", "wireguard", "tailscale", "zerotier", "openvpn", "vpn", "anyconnect", "fortissl", "forticlient", "globalprotect"}
	for _, kw := range keywords {
		if strings.Contains(name, kw) || strings.Contains(desc, kw) {
			if strings.Contains(desc, "vmware") || strings.Contains(desc, "virtualbox") || strings.Contains(desc, "vbox") {
				continue
			}
			return true
		}
	}
	return false
}

func validProbeIP(value string) bool {
	return net.ParseIP(strings.TrimSpace(value)) != nil
}

func withTimeout(timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), timeout)
}
