package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParsePingOutputWindowsEnglish(t *testing.T) {
	output := `
Pinging 192.168.1.1 with 32 bytes of data:
Reply from 192.168.1.1: bytes=32 time=1ms TTL=64

Ping statistics for 192.168.1.1:
    Packets: Sent = 4, Received = 4, Lost = 0 (0% loss),
Approximate round trip times in milli-seconds:
    Minimum = 1ms, Maximum = 2ms, Average = 1ms
`
	latency, loss := parsePingOutput(output)
	if loss != 0 {
		t.Fatalf("loss = %v, want 0", loss)
	}
	if latency != time.Millisecond {
		t.Fatalf("latency = %v, want 1ms", latency)
	}
}

func TestParsePingOutputWindowsChinese(t *testing.T) {
	output := `
正在 Ping 192.168.1.1 具有 32 字节的数据:
来自 192.168.1.1 的回复: 字节=32 时间=2ms TTL=64

192.168.1.1 的 Ping 统计信息:
    数据包: 已发送 = 4，已接收 = 3，丢失 = 1 (25% 丢失)，
往返行程的估计时间(以毫秒为单位):
    最短 = 1ms，最长 = 3ms，平均 = 2ms
`
	latency, loss := parsePingOutput(output)
	if loss != 25 {
		t.Fatalf("loss = %v, want 25", loss)
	}
	if latency != 2*time.Millisecond {
		t.Fatalf("latency = %v, want 2ms", latency)
	}
}

func TestParsePingOutputDarwin(t *testing.T) {
	output := `
PING 192.168.1.1 (192.168.1.1): 56 data bytes
64 bytes from 192.168.1.1: icmp_seq=0 ttl=64 time=1.234 ms

--- 192.168.1.1 ping statistics ---
2 packets transmitted, 2 packets received, 0.0% packet loss
round-trip min/avg/max/stddev = 1.011/1.234/1.567/0.200 ms
`
	latency, loss := parsePingOutput(output)
	if loss != 0 {
		t.Fatalf("loss = %v, want 0", loss)
	}
	if latency != time.Duration(1.234*float64(time.Millisecond)) {
		t.Fatalf("latency = %v, want about 1.234ms", latency)
	}
}

func TestParsePingOutputFullLoss(t *testing.T) {
	output := `
Ping statistics for 192.168.1.1:
    Packets: Sent = 4, Received = 0, Lost = 4 (100% loss),
`
	latency, loss := parsePingOutput(output)
	if loss != 100 {
		t.Fatalf("loss = %v, want 100", loss)
	}
	if latency != 0 {
		t.Fatalf("latency = %v, want 0", latency)
	}
}

func TestAuditHostsContent(t *testing.T) {
	content := `
# comment
127.0.0.1 localhost
127.0.0.1 ads.example
0.0.0.0 google.com
192.168.1.20 github.com
8.8.8.8 www.google.com
1.1.1.1 microsoft.com
`
	resolve := func(domain string) ([]string, error) {
		switch domain {
		case "www.google.com":
			return []string{"8.8.8.8"}, nil
		case "microsoft.com":
			return []string{"203.0.113.10"}, nil
		default:
			return nil, nil
		}
	}

	active, anomalies, blocks := auditHostsContent(content, resolve)
	if active != 6 {
		t.Fatalf("active mappings = %d, want 6", active)
	}
	if len(blocks) != 1 || blocks[0].Domain != "google.com" {
		t.Fatalf("blocks = %#v, want google.com loopback/unspecified override only", blocks)
	}
	if len(anomalies) != 2 {
		t.Fatalf("anomalies = %#v, want github private mapping and microsoft mismatch", anomalies)
	}
	got := map[string]string{}
	for _, anomaly := range anomalies {
		got[anomaly.Domain] = anomaly.IP
	}
	if got["github.com"] != "192.168.1.20" {
		t.Fatalf("github anomaly = %q", got["github.com"])
	}
	if got["microsoft.com"] != "1.1.1.1" {
		t.Fatalf("microsoft anomaly = %q", got["microsoft.com"])
	}
}

func TestRemoveFlaggedHostsMappingsKeepsOtherLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hosts")
	original := "127.0.0.1 localhost\n192.168.1.20 github.com\n10.0.0.8 keep.internal\n8.8.8.8 www.google.com ads.example\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	err := removeFlaggedHostsMappings(path, []HostsAnomaly{
		{Domain: "github.com", IP: "192.168.1.20"},
		{Domain: "www.google.com", IP: "8.8.8.8"},
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(path) //nolint:gosec // test reads the temp hosts file it just wrote
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if containsAll(text, "github.com") {
		t.Fatalf("flagged github mapping still present:\n%s", text)
	}
	if containsAll(text, "www.google.com") {
		t.Fatalf("flagged google mapping still present:\n%s", text)
	}
	if !containsAll(text, "127.0.0.1 localhost", "10.0.0.8 keep.internal", "8.8.8.8 ads.example") {
		t.Fatalf("unflagged mappings were removed:\n%s", text)
	}
}

func TestBackupHostsFileDoesNotOverwriteStableBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hosts")
	if err := os.WriteFile(path, []byte("first\n"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := backupHostsFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("second\n"), 0600); err != nil {
		t.Fatal(err)
	}
	second, err := backupHostsFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("expected a new timestamped backup, both were %s", first)
	}
	stable, err := os.ReadFile(path + ".bak") //nolint:gosec // test reads the backup beside the temp hosts file
	if err != nil {
		t.Fatal(err)
	}
	if string(stable) != "first\n" {
		t.Fatalf("stable backup was overwritten: %q", stable)
	}
}

func containsAll(text string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(text, part) {
			return false
		}
	}
	return true
}
