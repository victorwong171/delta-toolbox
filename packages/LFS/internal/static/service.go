package static

import (
	"embed"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"

	"lfs/internal/interfaces"
)

// Service implements interfaces.StaticFileService for serving static files.
//
// 启动阶段把每个可压缩资源预压缩成多个 Content-Encoding 变体（zstd / gzip …），
// 请求阶段只做一次 map 查找，零额外 CPU 开销、零额外分配。
type Service struct {
	fs           embed.FS
	subPath      string
	cache        map[string]*cachedFile
	mutex        sync.RWMutex
	compressors  []interfaces.Compressor
	encodings    []string
	mimeTypes    map[string]string
	compressible map[string]bool
}

// cachedFile represents cached file data.
type cachedFile struct {
	data        []byte
	contentType string
	etag        string
	// encoded 保存各 Content-Encoding 对应的压缩结果。
	// 只保留“确实变小”的变体，压缩后反而更大的文件不进缓存。
	encoded map[string][]byte
}

// NewService creates and returns a new static file service instance.
// fs 是嵌入的文件系统，subPath 是子路径，compressors 是可为静态资源预压缩的压缩器，
// 传入顺序即内容协商优先级（例如 zstd、gzip）。
func NewService(fs embed.FS, subPath string, compressors ...interfaces.Compressor) interfaces.StaticFileService {
	service := &Service{
		fs:           fs,
		subPath:      subPath,
		cache:        make(map[string]*cachedFile),
		mimeTypes:    make(map[string]string),
		compressible: make(map[string]bool),
	}

	// 去重（同一编码只保留优先级最高的实例）并记录编码顺序。
	seen := make(map[string]bool, len(compressors))
	for _, compressor := range compressors {
		if compressor == nil {
			continue
		}
		enc := compressor.ContentEncoding()
		if seen[enc] {
			continue
		}
		seen[enc] = true
		service.compressors = append(service.compressors, compressor)
		service.encodings = append(service.encodings, enc)
	}

	// Initialize MIME types
	service.initMimeTypes()
	service.initCompressibleTypes()

	// Preload files
	service.preloadFiles()

	return service
}

// initMimeTypes initializes MIME type mappings.
func (s *Service) initMimeTypes() {
	s.mimeTypes = map[string]string{
		".css":   "text/css; charset=utf-8",
		".js":    "application/javascript; charset=utf-8",
		".html":  "text/html; charset=utf-8",
		".png":   "image/png",
		".jpg":   "image/jpeg",
		".jpeg":  "image/jpeg",
		".gif":   "image/gif",
		".svg":   "image/svg+xml",
		".ico":   "image/x-icon",
		".woff":  "font/woff",
		".woff2": "font/woff2",
		".ttf":   "font/ttf",
		".eot":   "application/vnd.ms-fontobject",
	}
}

// initCompressibleTypes initializes the list of compressible file types.
// 注意：woff/woff2 本身就是压缩格式，重复压缩收益为负，故不列入。
func (s *Service) initCompressibleTypes() {
	types := []string{".html", ".css", ".js", ".svg", ".txt", ".json", ".xml", ".map"}
	for _, t := range types {
		s.compressible[t] = true
	}
}

// preloadFiles preloads all static files into memory cache.
func (s *Service) preloadFiles() {
	fsys, err := fs.Sub(s.fs, s.subPath)
	if err != nil {
		return
	}

	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		s.cacheFile(fsys, entry.Name())
	}
}

// cacheFile loads a single file into memory cache and pre-compresses it.
func (s *Service) cacheFile(fsys fs.FS, fileName string) error {
	data, err := fs.ReadFile(fsys, fileName)
	if err != nil {
		return err
	}

	ext := strings.ToLower(filepath.Ext(fileName))
	contentType := s.getMimeType(ext)
	etag := fmt.Sprintf(`"%x"`, len(data))

	var encoded map[string][]byte
	if s.compressible[ext] && len(s.compressors) > 0 {
		encoded = make(map[string][]byte, len(s.compressors))
		for _, compressor := range s.compressors {
			compressed, err := compressor.Compress(data)
			if err != nil || len(compressed) >= len(data) {
				// 压缩失败或没有收益时不保留该变体，
				// 请求会自然降级到下一个编码，最后回退到未压缩内容。
				continue
			}
			encoded[compressor.ContentEncoding()] = compressed
		}
	}

	s.mutex.Lock()
	s.cache[fileName] = &cachedFile{
		data:        data,
		contentType: contentType,
		etag:        etag,
		encoded:     encoded,
	}
	s.mutex.Unlock()

	return nil
}

// getMimeType returns the corresponding MIME type based on file extension.
func (s *Service) getMimeType(ext string) string {
	if mimeType, ok := s.mimeTypes[ext]; ok {
		return mimeType
	}
	return "application/octet-stream"
}

// GetFile gets the content of a static file.
func (s *Service) GetFile(path string) ([]byte, string, error) {
	s.mutex.RLock()
	file, exists := s.cache[path]
	s.mutex.RUnlock()

	if !exists {
		return nil, "", fmt.Errorf("file not found: %s", path)
	}

	return file.data, file.contentType, nil
}

// GetFileEncoded 获取指定 Content-Encoding 变体的内容。
// encoding 为空或 "identity" 时返回未压缩内容；该编码没有可用变体时返回错误，
// 调用方应降级到其他编码或调用 GetFile。
func (s *Service) GetFileEncoded(path, encoding string) ([]byte, string, error) {
	s.mutex.RLock()
	file, exists := s.cache[path]
	s.mutex.RUnlock()

	if !exists {
		return nil, "", fmt.Errorf("file not found: %s", path)
	}

	if encoding == "" || encoding == "identity" {
		return file.data, file.contentType, nil
	}

	compressed, ok := file.encoded[encoding]
	if !ok || len(compressed) == 0 {
		return nil, "", fmt.Errorf("encoding %q not available for %s", encoding, path)
	}

	return compressed, file.contentType, nil
}

// GetFileGzip 获取 gzip 压缩后的静态文件内容。
//
// Deprecated: 使用 GetFileEncoded(path, "gzip")，以便同时支持 zstd 等其他编码。
func (s *Service) GetFileGzip(path string) ([]byte, string, error) {
	return s.GetFileEncoded(path, "gzip")
}

// Encodings 返回已预压缩的内容编码列表，顺序即优先级（从高到低）。
func (s *Service) Encodings() []string {
	encodings := make([]string, len(s.encodings))
	copy(encodings, s.encodings)
	return encodings
}

// GetETag returns the file's ETag value for cache validation.
func (s *Service) GetETag(path string) string {
	s.mutex.RLock()
	file, exists := s.cache[path]
	s.mutex.RUnlock()

	if !exists {
		return ""
	}

	return file.etag
}

// FileExists checks if the specified file exists.
func (s *Service) FileExists(path string) bool {
	s.mutex.RLock()
	_, exists := s.cache[path]
	s.mutex.RUnlock()
	return exists
}

// ListFiles lists all files.
func (s *Service) ListFiles() ([]string, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	files := make([]string, 0, len(s.cache))
	for name := range s.cache {
		files = append(files, name)
	}
	return files, nil
}
