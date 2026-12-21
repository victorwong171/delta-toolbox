package compression

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
)

func TestCompressRoundTrip(t *testing.T) {
	c := NewGzipCompressor()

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
				// 无收益时应原样返回。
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

func TestCompressKeepsSmallInput(t *testing.T) {
	c := NewGzipCompressor()
	in := []byte("x") // 1 字节，gzip 后 25 字节
	out, err := c.Compress(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(in) || !bytes.Equal(out, in) {
		t.Fatalf("小输入应原样返回，got %d bytes", len(out))
	}

	encoded, encoding, err := c.Encode(in)
	if err != nil {
		t.Fatal(err)
	}
	if encoding != "" {
		t.Fatalf("无收益时不应声明 Content-Encoding，got %q", encoding)
	}
	if !bytes.Equal(encoded, in) {
		t.Fatal("Encode 返回内容错误")
	}
}

func TestDecompressEmpty(t *testing.T) {
	c := NewGzipCompressor()
	if _, err := c.Decompress(nil); !errors.Is(err, ErrEmptyInput) {
		t.Fatalf("want ErrEmptyInput, got %v", err)
	}
}

func TestDecompressLimit(t *testing.T) {
	c := NewGzipCompressorWithLimit(DefaultGzipLevel, 1<<20) // 1MB 上限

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

func TestDecompressCorrupt(t *testing.T) {
	c := NewGzipCompressor()

	valid, err := c.Compress(bytes.Repeat([]byte("hello "), 100))
	if err != nil {
		t.Fatal(err)
	}

	// 截断
	if _, err := c.Decompress(valid[:len(valid)/2]); err == nil {
		t.Fatal("截断的流应当报错")
	}
	// 完全不是 gzip
	if _, err := c.Decompress([]byte("not a gzip stream")); err == nil {
		t.Fatal("非 gzip 数据应当报错")
	}
}

func TestSupports(t *testing.T) {
	c := NewGzipCompressor()

	cases := []struct {
		header string
		want   bool
	}{
		{"", false},
		{"gzip", true},
		{"GZIP", true},
		{"gzip, deflate, br", true},
		{"br, gzip", true},
		{"x-gzip", true},    // RFC 9110：历史等价别名
		{"gzip;q=0", false}, // 明确拒绝
		{"gzip;q=0.0", false},
		{"gzip;q=0.1", true},
		{"q=1", false},
		{"deflate;q=1, gzip;q=0", false},
		{"*", true}, // 通配
		{"*;q=0", false},
		{"*;q=1, gzip;q=0", false}, // 具体编码优先于通配
		{"gzip2", false},           // 子串误判回归
		{"notgzip", false},
		{"identity", false},
	}

	for _, tc := range cases {
		if got := c.Supports(tc.header); got != tc.want {
			t.Errorf("Supports(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}

func TestStreamRoundTrip(t *testing.T) {
	c := NewGzipCompressor()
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

func TestConcurrent(t *testing.T) {
	c := NewGzipCompressor()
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

var benchPayload = bytes.Repeat([]byte("<!doctype html><div class=lfs>static asset</div>"), 250)

func BenchmarkCompress(b *testing.B) {
	c := NewGzipCompressor()
	b.ReportAllocs()
	b.SetBytes(int64(len(benchPayload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c.Compress(benchPayload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCompressParallel(b *testing.B) {
	c := NewGzipCompressor()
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

func BenchmarkDecompress(b *testing.B) {
	c := NewGzipCompressor()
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
