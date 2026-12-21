package compression

import (
	"bytes"
	"errors"
	"io"
	"sync"

	"lfs/internal/interfaces"

	"github.com/klauspost/compress/zstd"
)

const (
	// DefaultZstdLevel 默认取 SpeedBetterCompression。
	//
	// 静态资源只会被压缩一次然后长期复用（ETag 固定），因此这里优先压缩率而不是编码速度：
	// 同档输入下 zstd 的 SpeedBetterCompression 一般在 gzip level 9 之上，
	// 而编码耗时仍明显低于 gzip level 9。
	DefaultZstdLevel = zstd.SpeedBetterCompression

	// maxPooledZstdCap 是允许回收到 slicePool 的最大容量，超限交给 GC，防止长期占住大内存。
	maxPooledZstdCap = 4 << 20 // 4 MiB

	// zstdEncodeBufCap 是新建编码缓冲的初始容量。
	zstdEncodeBufCap = 64 << 10 // 64 KiB
)

// ZstdCompressor 基于 github.com/klauspost/compress/zstd 实现 interfaces.Compressor。
//
// 与 GzipCompressor 的关键差异：
//   - 字节路径用 Encoder.EncodeAll / Decoder.DecodeAll 级别的 API，不需要中间 io.Writer；
//   - Decoder 必须显式限长，因为 zstd 的压缩比同样可以做到极高（bomb 风险不低于 gzip）；
//   - 编码器/解码器内部带 goroutine，池化时务必把并发度钉成 1，否则每个实例都会按
//     GOMAXPROCS 开一组 worker，内存占用会远超预期。
type ZstdCompressor struct {
	level               zstd.EncoderLevel
	maxDecompressedSize int64

	encoderPool sync.Pool // *zstd.Encoder
	decoderPool sync.Pool // *zstd.Decoder
	slicePool   sync.Pool // []byte
}

// NewZstdCompressor 返回默认级别的压缩器。
func NewZstdCompressor() *ZstdCompressor {
	return NewZstdCompressorLevel(DefaultZstdLevel)
}

// NewZstdCompressorLevel 按指定级别创建压缩器。
func NewZstdCompressorLevel(level zstd.EncoderLevel) *ZstdCompressor {
	return NewZstdCompressorWithLimit(level, DefaultMaxDecompressedSize)
}

// NewZstdCompressorWithLimit 按指定级别与解压上限创建压缩器。
// maxDecompressedSize <= 0 时使用 DefaultMaxDecompressedSize。
func NewZstdCompressorWithLimit(level zstd.EncoderLevel, maxDecompressedSize int64) *ZstdCompressor {
	if maxDecompressedSize <= 0 {
		maxDecompressedSize = DefaultMaxDecompressedSize
	}
	return &ZstdCompressor{
		level:               level,
		maxDecompressedSize: maxDecompressedSize,
	}
}

// Compress 压缩字节数据。
//
// 与 gzip 实现保持同一约定：压缩后没有变小就原样返回入参，
// 调用方只有在 len(out) < len(data) 时才允许写 Content-Encoding 头。
//
// 注意 zstd 的帧头比 gzip 小得多（无 10 字节固定头 + 8 字节 trailer，CRC 已关闭），
// 因此对 1KB 级的小资源也不容易出现“压完更大”的情况，但极小输入仍需走无收益分支。
func (z *ZstdCompressor) Compress(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return []byte{}, nil
	}

	enc, err := z.acquireEncoder()
	if err != nil {
		return nil, err
	}
	defer z.releaseEncoder(enc)

	dst := z.acquireSlice()
	// EncodeAll 不做错误返回：它只在无法分配内存时 panic，编码本身不存在失败分支。
	encoded := enc.EncodeAll(data, dst)
	// 归还的是容量载体 dst：即便 EncodeAll 因容量不足换了新数组，
	// 把旧数组放回池里也是安全的，而 encoded 的内存不会被跨请求复用。
	z.releaseSlice(dst)

	if len(encoded) >= len(data) {
		return data, nil
	}

	out := make([]byte, len(encoded))
	copy(out, encoded)
	return out, nil
}

// Encode 压缩并返回应写入 Content-Encoding 头的值（未压缩时为空字符串）。
func (z *ZstdCompressor) Encode(data []byte) ([]byte, string, error) {
	out, err := z.Compress(data)
	if err != nil {
		return nil, "", err
	}
	if len(out) >= len(data) {
		return data, "", nil
	}
	return out, z.ContentEncoding(), nil
}

// CompressStream 创建流式压缩写入器。
// 流式路径不复用池：Encoder.Close 会释放内部 worker，实例无法回到池里。
func (z *ZstdCompressor) CompressStream(w io.Writer) (io.WriteCloser, error) {
	return zstd.NewWriter(w, z.encoderOptions()...)
}

// Decompress 解压字节数据，产出量受 maxDecompressedSize 限制。
//
// 这里用 Reset + LimitReader 而不是 DecodeAll：DecodeAll 的 WithDecoderMaxMemory
// 只约束窗口/lookup 表，不约束“解出多少字节”，限长必须由调用方施加。
func (z *ZstdCompressor) Decompress(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, ErrEmptyInput
	}

	dec, err := z.acquireDecoder()
	if err != nil {
		return nil, err
	}
	defer z.releaseDecoder(dec)

	if err := dec.Reset(bytes.NewReader(data)); err != nil {
		return nil, translateZstdError(err)
	}

	buf := &bytes.Buffer{}
	if hint := int64(len(data)) * 4; hint > 0 && hint <= z.maxDecompressedSize {
		buf.Grow(int(hint))
	}

	n, err := buf.ReadFrom(io.LimitReader(dec, z.maxDecompressedSize+1))
	if err != nil {
		return nil, translateZstdError(err)
	}
	if n > z.maxDecompressedSize {
		return nil, ErrDecompressedTooLarge
	}

	return buf.Bytes(), nil
}

// DecompressStream 创建流式解压读取器，同样受 maxDecompressedSize 限制。
func (z *ZstdCompressor) DecompressStream(r io.Reader) (io.ReadCloser, error) {
	dec, err := zstd.NewReader(r,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxMemory(uint64(z.maxDecompressedSize)),
	)
	if err != nil {
		return nil, err
	}
	return &limitedReadCloser{
		r:      zstdErrReader{r: dec},
		closer: dec.IOReadCloser(),
		remain: z.maxDecompressedSize,
	}, nil
}

// translateZstdError 把 zstd 自己的“解码结果超过上限”错误（ErrDecoderSizeExceeded，
// 由 WithDecoderMaxMemory 在帧头/窗口校验阶段抛出）映射成压缩包统一的
// ErrDecompressedTooLarge，否则上层要按编解码器分别判断“是不是超限”。
func translateZstdError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, zstd.ErrDecoderSizeExceeded) {
		return errors.Join(ErrDecompressedTooLarge, err)
	}
	return err
}

// zstdErrReader 在流式读取路径上做同样的错误翻译。
type zstdErrReader struct {
	r io.Reader
}

func (z zstdErrReader) Read(p []byte) (int, error) {
	n, err := z.r.Read(p)
	return n, translateZstdError(err)
}

// ContentEncoding 返回 HTTP Content-Encoding 头的值。
func (z *ZstdCompressor) ContentEncoding() string {
	return "zstd"
}

// Supports 检查 Accept-Encoding 头是否接受 zstd，复用与 gzip 一致的协商规则。
func (z *ZstdCompressor) Supports(acceptEncoding string) bool {
	encoding := z.ContentEncoding()
	return Negotiate(acceptEncoding, []string{encoding}) == encoding
}

// encoderOptions 返回编码器选项：并发钉死为 1、关闭 CRC。
//
// 关 CRC 的理由：HTTP 传输层已有校验，帧尾 CRC 对静态资源没有额外价值，
// 却会让每个响应多 4 字节并多一次校验计算。
func (z *ZstdCompressor) encoderOptions() []zstd.EOption {
	return []zstd.EOption{
		zstd.WithEncoderLevel(z.level),
		zstd.WithEncoderConcurrency(1),
		zstd.WithEncoderCRC(false),
	}
}

// acquireEncoder 取编码器；池为空时新建。
//
// 这里的 sync.Pool 不设置 New，因为 zstd.NewWriter 会返回 error，需要显式处理。
func (z *ZstdCompressor) acquireEncoder() (*zstd.Encoder, error) {
	if v := z.encoderPool.Get(); v != nil {
		if enc, ok := v.(*zstd.Encoder); ok {
			return enc, nil
		}
	}
	return zstd.NewWriter(io.Discard, z.encoderOptions()...)
}

// releaseEncoder 归还编码器。
// 不调用 Close：Close 会释放内部 worker 并使实例不可复用，只适合进程退出时调用。
func (z *ZstdCompressor) releaseEncoder(enc *zstd.Encoder) {
	if enc == nil {
		return
	}
	z.encoderPool.Put(enc)
}

// acquireDecoder 取解码器；池为空时新建。
func (z *ZstdCompressor) acquireDecoder() (*zstd.Decoder, error) {
	if v := z.decoderPool.Get(); v != nil {
		if dec, ok := v.(*zstd.Decoder); ok {
			return dec, nil
		}
	}
	return zstd.NewReader(nil,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxMemory(uint64(z.maxDecompressedSize)),
	)
}

// releaseDecoder 断掉对上一次输入的引用后归还。
func (z *ZstdCompressor) releaseDecoder(dec *zstd.Decoder) {
	if dec == nil {
		return
	}
	_ = dec.Reset(nil)
	z.decoderPool.Put(dec)
}

// acquireSlice 取编码缓冲（长度为 0，带已有容量）。
func (z *ZstdCompressor) acquireSlice() []byte {
	if v := z.slicePool.Get(); v != nil {
		if b, ok := v.([]byte); ok {
			return b[:0]
		}
	}
	return make([]byte, 0, zstdEncodeBufCap)
}

// releaseSlice 归还缓冲：超过容量闸门直接丢弃，避免偶发大输入长期拉高 RSS。
func (z *ZstdCompressor) releaseSlice(b []byte) {
	if cap(b) == 0 || cap(b) > maxPooledZstdCap {
		return
	}
	z.slicePool.Put(b[:0])
}

// 兼容性断言。
var _ interfaces.Compressor = (*ZstdCompressor)(nil)
