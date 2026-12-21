package compression

import "testing"

func TestNegotiate(t *testing.T) {
	available := []string{"zstd", "gzip"}

	cases := []struct {
		name   string
		header string
		want   string
	}{
		{"空头", "", ""},
		{"仅 gzip", "gzip", "gzip"},
		{"仅 zstd", "zstd", "zstd"},
		{"两者都给", "gzip, zstd", "zstd"},
		{"浏览器典型值", "gzip, deflate, br, zstd", "zstd"},
		{"q 值让 gzip 胜出", "gzip;q=1, zstd;q=0.5", "gzip"},
		{"q 值让 zstd 胜出", "gzip;q=0.2, zstd;q=0.9", "zstd"},
		{"q 值相同时按优先级", "zstd;q=0.5, gzip;q=0.5", "zstd"},
		{"明确拒绝 zstd", "zstd;q=0, gzip", "gzip"},
		{"明确拒绝 gzip", "gzip;q=0, zstd;q=0", ""},
		{"大小写不敏感", "GZIP", "gzip"},
		{"x-gzip 别名", "x-gzip", "gzip"},
		{"通配符", "*", "zstd"},
		{"通配符被拒绝", "*;q=0", ""},
		{"通配符加具体拒绝", "*;q=1, zstd;q=0", "gzip"},
		{"仅不支持的编码", "br, deflate", ""},
		{"identity", "identity", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Negotiate(tc.header, available); got != tc.want {
				t.Fatalf("Negotiate(%q) = %q, want %q", tc.header, got, tc.want)
			}
		})
	}
}

func TestNegotiateWithoutCandidates(t *testing.T) {
	if got := Negotiate("gzip, zstd", nil); got != "" {
		t.Fatalf("无候选编码时应返回空串，got %q", got)
	}
}
