package app

import (
	"embed"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"

	"lfs/config"
	"lfs/internal/handlers"
	"lfs/internal/interfaces"
	"lfs/internal/services"
	"lfs/internal/static"
	"lfs/internal/storage"
	"lfs/pkg/compression"

	"github.com/gin-gonic/gin"
	"golang.org/x/net/http2"
)

// App represents the core application structure.
// It uses dependency injection to assemble all components including services, handlers, and HTTP server.
type App struct {
	config         config.Config
	fileService    interfaces.FileService
	chatService    interfaces.ChatService
	metricsService interfaces.MetricsService
	staticService  interfaces.StaticFileService
	sysService     interfaces.SystemControlService
	fileHandlers   *handlers.FileHandlers
	chatHandlers   *handlers.ChatHandlers
	sysHandlers    *handlers.SystemHandlers
	router         *gin.Engine
	server         *http.Server
	encodings      []string
}

// NewApp creates and initializes a new application instance.
// cfg is the application configuration, staticFiles is the embedded static file system.
// Returns a configured App instance with all dependencies initialized via dependency injection.
func NewApp(cfg config.Config, staticFiles embed.FS) *App {
	// Initialize compressors. 切片顺序即内容协商优先级：zstd 优先，gzip 兜底。
	// 两者都在启动期各预压一份变体，请求期按 Accept-Encoding 选取，
	// 因此顺序只影响“客户端都支持时选谁”，不影响兼容性。
	compressors := []interfaces.Compressor{
		compression.NewZstdCompressor(),
		compression.NewGzipCompressor(),
	}

	// Initialize static file service (subPath is "web/static" because embed path is "web/static/*")
	staticService := static.NewService(staticFiles, "web/static", compressors...)

	// Initialize MD5 cache and calculator based on pluggable config
	var md5Cache interfaces.MD5Cache
	var md5Calculator interfaces.MD5Calculator

	if cfg.EnableMD5 {
		md5Cache = storage.NewMD5CacheAdapter()
		md5Calculator = storage.NewMD5CalculatorAdapter(cfg.StoragePath, md5Cache, true)
	} else {
		md5Cache = storage.NewNullMD5Cache()
		md5Calculator = storage.NewNullMD5Calculator()
	}

	// Initialize storage adapter
	storageAdapter := storage.NewStorageAdapter(cfg.StoragePath, md5Cache, cfg.EnableMD5)

	// Initialize service layer
	fileService := services.NewFileService(storageAdapter, md5Calculator, cfg.StoragePath)
	chatService := services.NewChatService()
	metricsService := services.NewMetricsService()

	// Initialize handlers
	fileHandlers := handlers.NewFileHandlers(fileService)
	chatHandlers := handlers.NewChatHandlers(chatService)

	// === 增量装配开始 ===
	hostController := storage.NewLocalHostController()
	sysService := services.NewSystemControlService(hostController)
	fileService.AddTransferActivityListener(sysService) // 注册监听器
	sysHandlers := handlers.NewSystemHandlers(sysService)
	// === 增量装配结束 ===

	// Create Gin engine
	router := gin.New()

	// Apply middleware
	setupMiddleware(router)

	// Register routes
	fileHandlers.Register(router)
	chatHandlers.Register(router)
	sysHandlers.Register(router) // 注册新路由
	setupStaticRoutes(router, staticService)
	setupMetricsRoute(router, metricsService)

	// Create HTTP server
	server := &http.Server{
		Addr:    ":8080",
		Handler: router,
	}

	// Configure HTTP/2
	http2.ConfigureServer(server, &http2.Server{
		MaxConcurrentStreams: 1000,
		MaxReadFrameSize:     1048576, // 1MB
	})

	return &App{
		config:         cfg,
		fileService:    fileService,
		chatService:    chatService,
		metricsService: metricsService,
		staticService:  staticService,
		sysService:     sysService,
		fileHandlers:   fileHandlers,
		chatHandlers:   chatHandlers,
		sysHandlers:    sysHandlers,
		router:         router,
		server:         server,
		encodings:      staticService.Encodings(),
	}
}

// Run starts the HTTP server and begins listening for requests.
// It outputs the server listening address and access information before starting.
func (a *App) Run() error {
	addr := a.server.Addr
	if addr == "" {
		addr = ":http"
	}

	// Parse address
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		// If address format is incorrect, try to parse port
		if strings.HasPrefix(addr, ":") {
			port = addr[1:]
			host = ""
		} else {
			port = addr
			host = ""
		}
	}

	// Output listening information
	if host == "" || host == "0.0.0.0" {
		log.Printf("LFS Server listening on 0.0.0.0:%s (all interfaces)", port)
		log.Printf("Access the server at: http://localhost:%s", port)

		// Get local IP addresses
		if localIPs := getLocalIPs(); len(localIPs) > 0 {
			log.Print("Or access via local network:")
			for _, ip := range localIPs {
				log.Printf("  http://%s:%s", ip, port)
			}
		}
	} else {
		log.Printf("LFS Server listening on %s:%s", host, port)
		log.Printf("Access the server at: http://%s:%s", host, port)
	}

	log.Println("Static files embedded and cached successfully")
	if len(a.encodings) > 0 {
		log.Printf("HTTP/2 enabled, static content encodings: %s", strings.Join(a.encodings, ", "))
	} else {
		log.Println("HTTP/2 enabled, static content compression disabled")
	}
	return a.server.ListenAndServe()
}

// getLocalIPs returns a list of all non-loopback IPv4 addresses.
// Used to display the server's network access addresses at startup.
func getLocalIPs() []string {
	var ips []string
	interfaces, err := net.Interfaces()
	if err != nil {
		return ips
	}

	for _, iface := range interfaces {
		// Skip loopback interfaces and disabled interfaces
		if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}

		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}

		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}

			// Only add IPv4 addresses, exclude loopback addresses
			if ip != nil && ip.To4() != nil && !ip.IsLoopback() {
				ips = append(ips, ip.String())
			}
		}
	}

	return ips
}

// setupMiddleware configures HTTP middleware: logging, recovery, and CORS.
//
// 压缩不再由中间件承担：静态资源在启动阶段已预压缩成多个编码变体，
// 由 handler 直接写出并附带正确的 Content-Encoding / Vary 头，
// 避免“中间件再压一遍”和整包缓冲复制的开销。
func setupMiddleware(r *gin.Engine) {
	r.Use(gin.Logger())
	r.Use(gin.Recovery())
	r.Use(corsMiddleware())
}

// setupStaticRoutes configures static file routes.
func setupStaticRoutes(r *gin.Engine, staticService interfaces.StaticFileService) {
	r.GET("/static/*filepath", staticFileHandler(staticService))
	r.GET("/", homeHandler(staticService))
}

// setupMetricsRoute configures the metrics route.
func setupMetricsRoute(r *gin.Engine, metricsService interfaces.MetricsService) {
	r.GET("/metrics", metricsHandler(metricsService))
}

// corsMiddleware returns a CORS (Cross-Origin Resource Sharing) middleware.
func corsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := c.Request.Header.Get("Origin")
		if origin != "" {
			c.Header("Access-Control-Allow-Origin", origin)
		} else {
			c.Header("Access-Control-Allow-Origin", "*")
		}

		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Origin, Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization, Range")
		c.Header("Access-Control-Allow-Credentials", "true")
		c.Header("Access-Control-Max-Age", "86400")

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}

		c.Next()
	}
}

// 静态资源与首页的缓存时长（秒），与原实现保持一致。
const (
	staticCacheMaxAge = 31536000
	homeCacheMaxAge   = 3600
)

// staticFileHandler returns a handler for static file requests.
func staticFileHandler(service interfaces.StaticFileService) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := strings.TrimPrefix(c.Param("filepath"), "/")
		if path == "" {
			path = "index.html"
		}
		serveStatic(c, service, path, staticCacheMaxAge)
	}
}

// homeHandler returns a handler for home page requests.
func homeHandler(service interfaces.StaticFileService) gin.HandlerFunc {
	return func(c *gin.Context) {
		serveStatic(c, service, "index.html", homeCacheMaxAge)
	}
}

// serveStatic 统一处理静态资源响应：内容协商 → 取变体 → 条件请求 → 缓存头。
// 未压缩 / gzip / 未来的 zstd 都走同一条路径，Content-Encoding 只反映实际发送的编码，
// 不再出现“变体缺失却仍声明 gzip”的情况。
func serveStatic(c *gin.Context, service interfaces.StaticFileService, path string, maxAge int) {
	if !service.FileExists(path) {
		c.Status(http.StatusNotFound)
		return
	}

	body, contentType, encoding := pickVariant(c.GetHeader("Accept-Encoding"), service, path)
	if body == nil {
		c.Status(http.StatusNotFound)
		return
	}

	etag := etagForEncoding(service.GetETag(path), encoding)

	// Vary 必加：否则中间缓存可能把压缩内容发给不支持的客户端。
	c.Header("Vary", "Accept-Encoding")
	c.Header("ETag", etag)
	c.Header("Content-Type", contentType)
	c.Header("Cache-Control", fmt.Sprintf("public, max-age=%d", maxAge))
	if encoding != "" {
		c.Header("Content-Encoding", encoding)
	}

	if c.GetHeader("If-None-Match") == etag {
		c.Status(http.StatusNotModified)
		return
	}

	c.Data(http.StatusOK, "", body)
}

// pickVariant 按 Accept-Encoding 与服务端已有变体选出实际发送的编码。
// 客户端最想要的编码若没有对应变体（压缩无收益的文件不保留变体），
// 自动降级到下一个可接受的编码，最后回退到未压缩内容。
func pickVariant(acceptEncoding string, service interfaces.StaticFileService, path string) ([]byte, string, string) {
	candidates := service.Encodings()
	for len(candidates) > 0 {
		encoding := compression.Negotiate(acceptEncoding, candidates)
		if encoding == "" {
			break
		}
		if body, contentType, err := service.GetFileEncoded(path, encoding); err == nil {
			return body, contentType, encoding
		}
		candidates = withoutEncoding(candidates, encoding)
	}

	body, contentType, err := service.GetFile(path)
	if err != nil {
		return nil, "", ""
	}
	return body, contentType, ""
}

// withoutEncoding 从候选列表里移除一个编码，用于跳过没有变体的编码。
func withoutEncoding(encodings []string, target string) []string {
	remaining := make([]string, 0, len(encodings))
	for _, encoding := range encodings {
		if encoding != target {
			remaining = append(remaining, encoding)
		}
	}
	return remaining
}

// etagForEncoding 为不同编码生成独立 ETag（"1a2b" → "1a2b-gzip"）。
// 各编码共用同一个 ETag 会让中间缓存把一种编码的内容当成另一种命中。
func etagForEncoding(etag, encoding string) string {
	if etag == "" || encoding == "" {
		return etag
	}
	return strings.TrimSuffix(etag, `"`) + "-" + encoding + `"`
}

// metricsHandler returns a handler for metrics requests.
func metricsHandler(service interfaces.MetricsService) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, service.GetMetrics())
	}
}
