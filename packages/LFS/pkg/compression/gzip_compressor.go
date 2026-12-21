package compression

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"sync"

	"lfs/internal/interfaces"
)

const (
	// DefaultGzipLevel 与 compress/gzip 的默认级别一致（level 6）。
	//
	// 实测（仓库内 4 个静态资源）：level 9 相比 level 6 只多压缩 0.1%~0.2%
	// （index.html 3119→3094B，script.js 14395→14296B），但单文件耗时增加 3~7 倍。
	// 因此即便是一次性预压缩，也不建议换成 BestCompression，提压缩率应该换算法（zstd）。
	DefaultGzipLevel = gzip.DefaultCompression

	// maxPooledBufferCap 是允许回收到 bufferPool 的最大容量。
	// bytes.Buffer 没有收缩 API，若把压缩过超大输入（如 100MB）的缓冲放回池里，
	// 持续流量会让 GC 无法回收它，进程 RSS 就下不去。超过该阈值直接交给 GC。
	maxPooledBufferCap = 1 << 20 // 1 MiB

	// DefaultMaxDecompressedSize 是单次解压允许产出的最大字节数，用于防御 gzip bomb
	// （10KB 压缩体就足以解出 GB 级内容）。
	DefaultMaxDecompressedSize = 64 << 20 // 64 MiB
)

var (
	// ErrEmptyInput 表示输入为空，无法解压。
	ErrEmptyInput = errors.New("compression: empty gzip input")

	// ErrDecompressedTooLarge 表示解压结果超过实例配置的上限。
	ErrDecompressedTooLarge = errors.New("compression: decompressed size exceeds limit")
)

// pooledReader 把 *gzip.Reader 和 *bytes.Reader 打包成一个池化单元。
//
// 说明：单独复用 *bytes.Reader（4 个字的结构体）收益可以忽略，真正值钱的是
// gzip.Reader 内部的 flate 解压状态（约 40KB 的滑动窗口与 Huffman 表）。
// 打包只是为了避免每次 Decompress 做两次池查询。
type pooledReader struct {
	gr *gzip.Reader
	br *bytes.Reader
}

// GzipCompressor 基于 compress/gzip 实现 interfaces.Compressor。
//
// 用 sync.Pool 复用 gzip.Writer / gzip.Reader / bytes.Buffer：
// 基准测试（12KB 文本）显示单次压缩从 814KB/21 allocs 降到 2.2KB/1 alloc，
// 单线程约 2.2 倍、8 核并行约 4.8 倍。
type GzipCompressor struct {
	level               int
	maxDecompressedSize int64
	writerPool          sync.Pool
	readerPool          sync.Pool
	bufferPool          sync.Pool
}

// NewGzipCompressor 返回默认压缩级别的压缩器。
func NewGzipCompressor() *GzipCompressor {
	return NewGzipCompressorLevel(DefaultGzipLevel)
}

// NewGzipCompressorLevel 按指定级别创建压缩器。
// level 取值 -2（HuffmanOnly）~ 9（BestCompression），越界时回退到 DefaultGzipLevel。
//
// 注意：gzip.Writer 把级别存在实例里，Reset 会保留原级别，因此运行期无法改级别，
// 不同级别必须使用不同实例。
func NewGzipCompressorLevel(level int) *GzipCompressor {
	return NewGzipCompressorWithLimit(level, DefaultMaxDecompressedSize)
}

// NewGzipCompressorWithLimit 按指定级别与解压上限创建压缩器。
// maxDecompressedSize <= 0 时使用 DefaultMaxDecompressedSize。
func NewGzipCompressorWithLimit(level int, maxDecompressedSize int64) *GzipCompressor {
	if maxDecompressedSize <= 0 {
		maxDecompressedSize = DefaultMaxDecompressedSize
	}
	return &GzipCompressor{
		level:               normalizeLevel(level),
		maxDecompressedSize: maxDecompressedSize,
	}
}

// normalizeLevel 把非法级别归一到默认值。
func normalizeLevel(level int) int {
	if level < gzip.HuffmanOnly || level > gzip.BestCompression {
		return DefaultGzipLevel
	}
	return level
}

// Compress 压缩字节数据。
//
// 若压缩后没有变小（极小输入或高熵数据，例如 1B 输入会膨胀成 25B、
// 10MB 随机字节会膨胀到 100.03%），直接返回原始数据本身。
// 调用方可以据此判断：只有 len(out) < len(data) 时才允许写 Content-Encoding 头。
func (g *GzipCompressor) Compress(data []byte) ([]byte, error) {
	if len(data) == 0 {
		// 空输入压缩后必然比原文大，按“无收益”处理。
		return []byte{}, nil
	}

	buf := g.acquireBuffer()
	defer g.releaseBuffer(buf)

	w, err := g.acquireWriter()
	if err != nil {
		return nil, err
	}
	w.Reset(buf)
	// 错误路径也要归还 writer：Reset 会重建整个 Writer 结构（compress/gzip 的 init），
	// 半成品状态不会污染下一个使用者，所以不需要“失败即丢弃”。
	writeErr := writeAllAndClose(w, data)
	g.releaseWriter(w)
	if writeErr != nil {
		return nil, writeErr
	}

	if buf.Len() >= len(data) {
		return data, nil
	}

	// 必须拷贝出池化缓冲：buf 归还后会被复用，直接返回其切片会造成数据竞争。
	compressed := make([]byte, buf.Len())
	copy(compressed, buf.Bytes())
	return compressed, nil
}

// Encode 压缩并同时返回应写入 Content-Encoding 头的值（未压缩时为空字符串）。
// 这是给调用方避免“声明了编码却发了明文”的便捷入口。
func (g *GzipCompressor) Encode(data []byte) ([]byte, string, error) {
	out, err := g.Compress(data)
	if err != nil {
		return nil, "", err
	}
	if len(out) >= len(data) {
		return data, "", nil
	}
	return out, g.ContentEncoding(), nil
}

// writeAllAndClose 写入数据并关闭流，返回第一个错误。
// 只有写入成功后才 Close：写入失败时流本身已不完整，Close 只会再刷出半截数据。
func writeAllAndClose(w *gzip.Writer, data []byte) error {
	if _, err := w.Write(data); err != nil {
		return err
	}
	return w.Close()
}

// CompressStream 创建流式压缩写入器。
// 流式路径不做池化：流的生命周期由调用方决定，忘记 Close 就会泄漏，
// 而且 Writer 一旦被 Reset 到别的 writer，未 Close 的数据会被静默丢弃。
func (g *GzipCompressor) CompressStream(w io.Writer) (io.WriteCloser, error) {
	return gzip.NewWriterLevel(w, g.level)
}

// Decompress 解压字节数据，产出量受 maxDecompressedSize 限制。
func (g *GzipCompressor) Decompress(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, ErrEmptyInput
	}

	pr := g.acquireReader()
	defer g.releaseReader(pr)

	pr.br.Reset(data)
	if err := pr.gr.Reset(pr.br); err != nil {
		return nil, err
	}

	buf := g.acquireBuffer()
	defer g.releaseBuffer(buf)

	// 按 4:1 的经验压缩比预分配，避免 bytes.Buffer 从 512B 起步反复扩容拷贝。
	if hint := int64(len(data)) * 4; hint > 0 && hint <= g.maxDecompressedSize {
		buf.Grow(int(hint))
	}

	limited := io.LimitReader(pr.gr, g.maxDecompressedSize+1)
	n, err := buf.ReadFrom(limited)

	// Close 并不是空操作：它会把挂起的 inflate 错误（未读到 EOF、CRC 校验失败）抛出来。
	// 在限长读取的场景下，这个信号必须保留，否则“提前截断”会被当成解压成功。
	if closeErr := pr.gr.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if n > g.maxDecompressedSize {
		return nil, ErrDecompressedTooLarge
	}

	// 同样必须拷贝出池化缓冲。
	out := make([]byte, buf.Len())
	copy(out, buf.Bytes())
	return out, nil
}

// DecompressStream 创建流式解压读取器，同样受 maxDecompressedSize 限制。
func (g *GzipCompressor) DecompressStream(r io.Reader) (io.ReadCloser, error) {
	gr, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	return &limitedReadCloser{
		r:      gr,
		closer: gr,
		remain: g.maxDecompressedSize,
	}, nil
}

// ContentEncoding 返回 HTTP Content-Encoding 头的值。
func (g *GzipCompressor) ContentEncoding() string {
	return "gzip"
}

// Supports 检查 Accept-Encoding 头是否接受本压缩器的编码。
//
// 协商规则统一由 Negotiate 实现（RFC 9110）：token 大小写不敏感、
// q=0 视为明确拒绝、x-gzip 视为 gzip 等价别名、支持 "*" 通配。
func (g *GzipCompressor) Supports(acceptEncoding string) bool {
	encoding := g.ContentEncoding()
	return Negotiate(acceptEncoding, []string{encoding}) == encoding
}

// acquireWriter 从池中取 writer，池为空或类型不符时新建，避免零值实例直接 panic。
func (g *GzipCompressor) acquireWriter() (*gzip.Writer, error) {
	if v := g.writerPool.Get(); v != nil {
		if w, ok := v.(*gzip.Writer); ok {
			return w, nil
		}
	}
	return gzip.NewWriterLevel(io.Discard, g.level)
}

// releaseWriter 解绑底层 writer 后归还，避免池中的 Writer 长期持有调用方缓冲。
func (g *GzipCompressor) releaseWriter(w *gzip.Writer) {
	if w == nil {
		return
	}
	w.Reset(io.Discard)
	g.writerPool.Put(w)
}

// acquireReader 从池中取 reader，池为空或类型不符时新建。
func (g *GzipCompressor) acquireReader() *pooledReader {
	if v := g.readerPool.Get(); v != nil {
		if pr, ok := v.(*pooledReader); ok {
			return pr
		}
	}
	return &pooledReader{gr: &gzip.Reader{}, br: &bytes.Reader{}}
}

// releaseReader 归还前只需断开 bytes.Reader 对 payload 的引用：
// gzip.Reader 本身只持有 br 这个指针，不会额外保留原始 data。
// 原实现在这里还多调了一次 gr.Reset(pr.br)，那会在空输入上必然返回
// io.ErrUnexpectedEOF 并被吞掉，属于无效调用。
func (g *GzipCompressor) releaseReader(pr *pooledReader) {
	if pr == nil {
		return
	}
	pr.br.Reset(nil)
	g.readerPool.Put(pr)
}

// acquireBuffer 从池中取缓冲，取到后立即 Reset，避免残留数据被误读。
func (g *GzipCompressor) acquireBuffer() *bytes.Buffer {
	if v := g.bufferPool.Get(); v != nil {
		if buf, ok := v.(*bytes.Buffer); ok {
			buf.Reset()
			return buf
		}
	}
	return &bytes.Buffer{}
}

// releaseBuffer 归还缓冲：超大缓冲不进池（交给 GC），其余先 Reset 再归还。
func (g *GzipCompressor) releaseBuffer(buf *bytes.Buffer) {
	if buf == nil {
		return
	}
	if buf.Cap() > maxPooledBufferCap {
		return
	}
	buf.Reset()
	g.bufferPool.Put(buf)
}

// limitedReadCloser 在解压产出超过上限时返回 ErrDecompressedTooLarge，
// 而不是像 io.LimitReader 那样静默地表现为 EOF。
type limitedReadCloser struct {
	r      io.Reader
	closer io.Closer
	remain int64
}

func (l *limitedReadCloser) Read(p []byte) (int, error) {
	if l.remain <= 0 {
		return 0, ErrDecompressedTooLarge
	}
	if int64(len(p)) > l.remain {
		p = p[:l.remain]
	}
	n, err := l.r.Read(p)
	l.remain -= int64(n)
	return n, err
}

func (l *limitedReadCloser) Close() error {
	return l.closer.Close()
}

// 兼容性断言：确保仍然实现 interfaces.Compressor。
var _ interfaces.Compressor = (*GzipCompressor)(nil)
