package main

import (
	"fmt"
	"os"
	"strings"
	"time"
)

func backupHostsFile(hostsPath string) (string, error) {
	data, err := os.ReadFile(hostsPath)
	if err != nil {
		return "", err
	}

	stableBackup := hostsPath + ".bak"
	if _, err := os.Stat(stableBackup); os.IsNotExist(err) {
		if err := os.WriteFile(stableBackup, data, 0644); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}

	stamp := time.Now().Format("20060102-150405.000000000")
	uniqueBackup := fmt.Sprintf("%s.bak.%s", hostsPath, stamp)
	if err := os.WriteFile(uniqueBackup, data, 0644); err != nil {
		return "", err
	}
	return uniqueBackup, nil
}

func removeFlaggedHostsMappings(hostsPath string, anomalies []HostsAnomaly) error {
	if len(anomalies) == 0 {
		return nil
	}
	data, err := os.ReadFile(hostsPath)
	if err != nil {
		return err
	}

	flagged := map[string]bool{}
	for _, anomaly := range anomalies {
		flagged[strings.ToLower(anomaly.Domain)+"|"+anomaly.IP] = true
	}

	lines := strings.Split(string(data), "\n")
	changed := false
	for i, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		comment := ""
		body := trimmed
		if idx := strings.Index(trimmed, "#"); idx >= 0 {
			comment = strings.TrimSpace(trimmed[idx:])
			body = strings.TrimSpace(trimmed[:idx])
		}
		fields := strings.Fields(body)
		if len(fields) < 2 {
			continue
		}
		ip := fields[0]
		kept := []string{ip}
		removed := false
		for _, domain := range fields[1:] {
			if flagged[strings.ToLower(domain)+"|"+ip] {
				removed = true
				continue
			}
			kept = append(kept, domain)
		}
		if !removed {
			continue
		}
		changed = true
		if len(kept) == 1 {
			lines[i] = ""
			continue
		}
		rebuilt := strings.Join(kept, " ")
		if comment != "" {
			rebuilt += " " + comment
		}
		lines[i] = rebuilt
	}
	if !changed {
		return fmt.Errorf("no flagged hosts mappings were found to remove")
	}

	mode := os.FileMode(0644)
	if info, err := os.Stat(hostsPath); err == nil {
		mode = info.Mode()
	}
	content := strings.Join(lines, "\n")
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return os.WriteFile(hostsPath, []byte(content), mode)
}

func applyHostsFix(anomalies []HostsAnomaly) error {
	hostsPath := getHostsPath()
	backupPath, err := backupHostsFile(hostsPath)
	if err != nil {
		return err
	}
	if err := removeFlaggedHostsMappings(hostsPath, anomalies); err != nil {
		return err
	}
	printColored("info", "Hosts backup saved to %s. Earlier backups were left unchanged.", backupPath)
	return nil
}
