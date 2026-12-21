package compression

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestZstdRoundTrip(t *testing.T) {
	c := NewZstdCompressor()

	rnd := make([]byte, 64<<10)
	if _, err := rand.Read(rnd); err != nil {
		t.Fatal(err)
	}

	cases := map[string][]byte{
		"empty":    {},
		"oneByte":  []byte("a"),
		"text":     bytes.Repeat([]byte("lfs static asset "), 500),
		"utf8":     []byte(strings.Repeat("本地文件存储服务，支持分片上传。", 100)),
		"binary":   rnd,
		"newlines": bytes.Repeat([]byte("\n\t\r\v\f"), 200),
	}

	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			compressed, err := c.Compress(data)
			if err != nil {
				t.Fatalf("Compress: %v", err)
			}
			if len(compressed) > len(data) {
				t.Fatalf("压缩结果比原文更大: %d > %d", len(compressed), len(data))
			}
			if len(compressed) == len(data) {
				if !bytes.Equal(compressed, data) {
					t.Fatal("无收益时返回的数据与原文不一致")
				}
				return
			}
			got, err := c.Decompress(compressed)
			if err != nil {
				t.Fatalf("Decompress: %v", err)
			}
			if !bytes.Equal(got, data) {
				t.Fatalf("往返数据不一致: got %d bytes, want %d", len(got), len(data))
			}
		})
	}
}

func TestZstdEncodeHeader(t *testing.T) {
	c := NewZstdCompressor()

	// 有收益时必须给出编码名，否则 HTTP 层会漏写 Content-Encoding。
	payload := bytes.Repeat([]byte("compressible static asset "), 100)
	_, encoding, err := c.Encode(payload)
	if err != nil {
		t.Fatal(err)
	}
	if encoding != "zstd" {
		t.Fatalf("want zstd, got %q", encoding)
	}

	// 无收益时不得声明编码。
	_, encoding, err = c.Encode([]byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if encoding != "" {
		t.Fatalf("无收益时不应声明 Content-Encoding，got %q", encoding)
	}
}

func TestZstdDecompressEmpty(t *testing.T) {
	c := NewZstdCompressor()
	if _, err := c.Decompress(nil); !errors.Is(err, ErrEmptyInput) {
		t.Fatalf("want ErrEmptyInput, got %v", err)
	}
}

func TestZstdDecompressLimit(t *testing.T) {
	c := NewZstdCompressorWithLimit(DefaultZstdLevel, 1<<20) // 1MB 上限

	payload := make([]byte, 4<<20) // 4MB 的零，压缩后极小
	compressed, err := c.Compress(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Decompress(compressed); !errors.Is(err, ErrDecompressedTooLarge) {
		t.Fatalf("want ErrDecompressedTooLarge, got %v", err)
	}

	// 流式路径同样受限。
	r, err := c.DecompressStream(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := io.ReadAll(r); !errors.Is(err, ErrDecompressedTooLarge) {
		t.Fatalf("stream: want ErrDecompressedTooLarge, got %v", err)
	}
}

func TestZstdDecompressCorrupt(t *testing.T) {
	c := NewZstdCompressor()

	valid, err := c.Compress(bytes.Repeat([]byte("hello "), 100))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.Decompress(valid[:len(valid)/2]); err == nil {
		t.Fatal("截断的流应当报错")
	}
	if _, err := c.Decompress([]byte("not a zstd stream")); err == nil {
		t.Fatal("非 zstd 数据应当报错")
	}
}

func TestZstdSupports(t *testing.T) {
	c := NewZstdCompressor()

	cases := []struct {
		header string
		want   bool
	}{
		{"", false},
		{"zstd", true},
		{"ZSTD", true},
		{"gzip, deflate, br, zstd", true},
		{"zstd;q=0", false},
		{"zstd;q=0.5", true},
		{"*", true},
		{"*;q=0", false},
		{"*;q=1, zstd;q=0", false},
		{"zstd2", false},
		{"gzip", false},
		{"identity", false},
	}

	for _, tc := range cases {
		if got := c.Supports(tc.header); got != tc.want {
			t.Errorf("Supports(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}

func TestZstdStreamRoundTrip(t *testing.T) {
	c := NewZstdCompressor()
	payload := bytes.Repeat([]byte("stream test payload "), 1000)

	var buf bytes.Buffer
	w, err := c.CompressStream(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	r, err := c.DecompressStream(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("流式往返数据不一致")
	}
}

func TestZstdConcurrent(t *testing.T) {
	c := NewZstdCompressor()
	payload := bytes.Repeat([]byte("concurrent pool usage "), 500)

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				compressed, err := c.Compress(payload)
				if err != nil {
					t.Errorf("Compress: %v", err)
					return
				}
				got, err := c.Decompress(compressed)
				if err != nil {
					t.Errorf("Decompress: %v", err)
					return
				}
				if !bytes.Equal(got, payload) {
					t.Error("并发往返数据不一致")
					return
				}
			}
		}()
	}
	wg.Wait()
}

// TestZstdPreferredOverGzip 确认端到端协商顺序：客户端同时支持两者时选 zstd。
func TestZstdPreferredOverGzip(t *testing.T) {
	available := []string{
		NewZstdCompressor().ContentEncoding(),
		NewGzipCompressor().ContentEncoding(),
	}

	if got := Negotiate("gzip, deflate, br, zstd", available); got != "zstd" {
		t.Fatalf("want zstd, got %q", got)
	}
	// 只支持 gzip 的客户端要能回落到 gzip。
	if got := Negotiate("gzip", available); got != "gzip" {
		t.Fatalf("want gzip, got %q", got)
	}
	// 明确拒绝 zstd 时不能选它。
	if got := Negotiate("zstd;q=0, gzip", available); got != "gzip" {
		t.Fatalf("want gzip, got %q", got)
	}
}

// TestZstdCrossCodec 保证 zstd 编码的负载不能被 gzip 解压器“蒙对”。
func TestZstdCrossCodec(t *testing.T) {
	payload := bytes.Repeat([]byte("cross codec payload "), 200)

	zst, err := NewZstdCompressor().Compress(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewGzipCompressor().Decompress(zst); err == nil {
		t.Fatal("gzip 解压器不应能解 zstd 数据")
	}
}

func BenchmarkZstdCompress(b *testing.B) {
	c := NewZstdCompressor()
	b.ReportAllocs()
	b.SetBytes(int64(len(benchPayload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c.Compress(benchPayload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkZstdCompressParallel(b *testing.B) {
	c := NewZstdCompressor()
	b.ReportAllocs()
	b.SetBytes(int64(len(benchPayload)))
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := c.Compress(benchPayload); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkZstdDecompress(b *testing.B) {
	c := NewZstdCompressor()
	compressed, err := c.Compress(benchPayload)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(benchPayload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c.Decompress(compressed); err != nil {
			b.Fatal(err)
		}
	}
}

// 确保测试里用到的级别常量稳定存在（升级依赖时提前暴露 API 变更）。
var _ = zstd.SpeedBetterCompression
