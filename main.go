package main

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"gopkg.in/ini.v1"
)

// 日志级别类型
type LogLevel int

const (
	LOG_DEBUG LogLevel = iota
	LOG_INFO
	LOG_WARN
	LOG_ERROR
)

// Logger 带级别的日志记录器
type Logger struct {
	level LogLevel
}

// NewLogger 创建新的日志记录器
func NewLogger(level string) *Logger {
	l := &Logger{level: LOG_INFO}
	switch level {
	case "DEBUG":
		l.level = LOG_DEBUG
	case "INFO":
		l.level = LOG_INFO
	case "WARN":
		l.level = LOG_WARN
	case "ERROR":
		l.level = LOG_ERROR
	}
	return l
}

// Debug 调试日志
func (l *Logger) Debug(format string, v ...interface{}) {
	if l.level <= LOG_DEBUG {
		log.Printf("[DEBUG] "+format, v...)
	}
}

// Info 信息日志
func (l *Logger) Info(format string, v ...interface{}) {
	if l.level <= LOG_INFO {
		log.Printf("[INFO] "+format, v...)
	}
}

// Warn 警告日志
func (l *Logger) Warn(format string, v ...interface{}) {
	if l.level <= LOG_WARN {
		log.Printf("[WARN] "+format, v...)
	}
}

// Error 错误日志
func (l *Logger) Error(format string, v ...interface{}) {
	if l.level <= LOG_ERROR {
		log.Printf("[ERROR] "+format, v...)
	}
}

// Fatal 致命错误日志
func (l *Logger) Fatal(format string, v ...interface{}) {
	log.Fatalf("[FATAL] "+format, v...)
}

// Config 代理配置
type Config struct {
	LogLevel       string
	Port           string
	Target         string
	Protocol       string
	MaxConnections int
}

// LoadConfig 从配置文件加载配置
func LoadConfig(cfgFile string, logger *Logger) (*Config, error) {
	cfg, err := ini.Load(cfgFile)
	if err != nil {
		return nil, err
	}

	config := &Config{
		LogLevel:       cfg.Section("server").Key("log_level").MustString("INFO"),
		Port:           cfg.Section("server").Key("port").MustString("8080"),
		Target:         cfg.Section("server").Key("target").String(),
		Protocol:       cfg.Section("server").Key("protocol").String(),
		MaxConnections: cfg.Section("server").Key("max_connections").MustInt(1000),
	}

	// 验证配置
	if config.Target == "" {
		logger.Fatal("配置错误: 目标服务器地址 (target) 不能为空")
	}
	if config.Protocol == "" {
		logger.Fatal("配置错误: 协议类型 (protocol) 不能为空")
	}
	if config.Protocol != "http" && config.Protocol != "tcp" {
		logger.Fatal("配置错误: 不支持的协议类型 '%s'，仅支持 'http' 或 'tcp'", config.Protocol)
	}
	if config.MaxConnections <= 0 {
		logger.Fatal("配置错误: 最大连接数 (max_connections) 必须大于 0")
	}

	logger.Info("配置加载成功 - 端口: %s, 目标: %s, 协议: %s, 最大连接: %d, 日志级别: %s",
		config.Port, config.Target, config.Protocol, config.MaxConnections, config.LogLevel)

	return config, nil
}

func main() {
	// 创建临时logger用于加载配置
	tempLogger := NewLogger("INFO")

	// 加载配置
	config, err := LoadConfig("config.ini", tempLogger)
	if err != nil {
		log.Fatalf("无法加载配置文件: %v", err)
	}

	// 使用配置中的日志级别创建最终logger
	logger := NewLogger(config.LogLevel)

	// 创建连接数限制信号量
	connSem := make(chan struct{}, config.MaxConnections)

	// 创建上下文用于优雅关闭
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 设置信号处理
	setupSignalHandler(cancel, logger)

	// 启动代理服务器
	if config.Protocol == "http" {
		runHTTPProxy(ctx, config.Target, config.Port, logger)
	} else {
		runTCPProxy(ctx, config.Target, config.Port, connSem, logger)
	}
}

// setupSignalHandler 设置信号处理器
func setupSignalHandler(cancel context.CancelFunc, logger *Logger) {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		sig := <-sigChan
		logger.Info("接收到信号: %v，开始优雅关闭...", sig)
		cancel()
	}()
}

// 处理TCP连接
func handleTCPConnection(conn net.Conn, target string, logger *Logger) {
	defer conn.Close()

	// 设置连接超时
	conn.SetDeadline(time.Now().Add(30 * time.Second))

	// 连接到目标服务器（带超时）
	targetConn, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		logger.Error("连接目标服务器错误 [目标: %s]: %v", target, err)
		return
	}
	defer targetConn.Close()

	logger.Debug("成功建立TCP连接 [客户端: %s -> 目标: %s]", conn.RemoteAddr(), target)

	// 取消连接超时，允许长时间传输
	conn.SetDeadline(time.Time{})
	targetConn.SetDeadline(time.Time{})

	// 使用 channel 确保双向数据转发完成后才返回，避免 goroutine 泄漏
	done := make(chan struct{}, 2)

	// 客户端 -> 目标服务器
	go func() {
		defer func() {
			done <- struct{}{}
			// 关闭连接以中断另一个方向的复制
			targetConn.Close()
		}()
		n, err := io.Copy(targetConn, conn)
		if err != nil {
			logger.Warn("客户端到目标服务器数据转发错误 [已传输: %d bytes]: %v", n, err)
		} else {
			logger.Debug("客户端到目标服务器数据传输完成 [传输: %d bytes]", n)
		}
	}()

	// 目标服务器 -> 客户端
	go func() {
		defer func() {
			done <- struct{}{}
			// 关闭连接以中断另一个方向的复制
			conn.Close()
		}()
		n, err := io.Copy(conn, targetConn)
		if err != nil {
			logger.Warn("目标服务器到客户端数据转发错误 [已传输: %d bytes]: %v", n, err)
		} else {
			logger.Debug("目标服务器到客户端数据传输完成 [传输: %d bytes]", n)
		}
	}()

	// 等待两个方向的数据转发都完成
	<-done
	<-done

	logger.Debug("TCP连接已关闭 [客户端: %s]", conn.RemoteAddr())
}

// 运行HTTP代理
func runHTTPProxy(ctx context.Context, target, port string, logger *Logger) {
	// 解析目标URL
	targetURL, err := url.Parse(target)
	if err != nil {
		logger.Fatal("解析URL错误: %v", err)
	}

	// 预创建 proxy 对象避免重复创建
	proxy := httputil.NewSingleHostReverseProxy(targetURL)
	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, err error) {
		http.Error(rw, "代理错误", http.StatusBadGateway)
		logger.Error("HTTP代理错误 [路径: %s]: %v", req.URL.Path, err)
	}

	// 创建HTTP服务器
	server := &http.Server{
		Addr:    ":" + port,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			logger.Debug("HTTP请求 [方法: %s, 路径: %s, 来源: %s]", r.Method, r.URL.Path, r.RemoteAddr)
			proxy.ServeHTTP(w, r)
		}),
	}

	// 在goroutine中启动服务器
	go func() {
		logger.Info("HTTP代理正在监听端口 %s 并转发到 %s", port, target)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Fatal("HTTP服务器错误: %v", err)
		}
	}()

	// 等待中断信号
	<-ctx.Done()

	// 优雅关闭HTTP服务器
	logger.Info("正在关闭HTTP代理服务器...")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP服务器关闭错误: %v", err)
	}
	logger.Info("HTTP代理服务器已关闭")
}

// 运行TCP代理
func runTCPProxy(ctx context.Context, target, port string, connSem chan struct{}, logger *Logger) {
	listener, err := net.Listen("tcp", ":"+port)
	if err != nil {
		logger.Fatal("监听端口错误: %v", err)
	}

	// 使用WaitGroup等待所有连接处理完成
	var wg sync.WaitGroup

	logger.Info("TCP代理正在监听端口 %s 并转发到 %s (最大连接数: %d)", port, target, cap(connSem))

	// 在goroutine中接受连接
	go func() {
		<-ctx.Done()
		logger.Info("正在关闭TCP代理服务器...")
		listener.Close()
	}()

	for {
		conn, err := listener.Accept()
		if err != nil {
			// 检查是否是关闭导致的错误
			if ctx.Err() != nil {
				break
			}
			logger.Error("接受连接错误: %v", err)
			continue
		}

		// 尝试获取连接槽位
		select {
		case connSem <- struct{}{}:
			// 获取到槽位，处理连接
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-connSem }() // 释放槽位
				handleTCPConnection(conn, target, logger)
			}()
		default:
			// 连接数已达上限，拒绝连接
			logger.Warn("连接数已达上限 %d，拒绝新连接来自 %s", cap(connSem), conn.RemoteAddr())
			conn.Close()
		}
	}

	// 等待所有连接处理完成
	wg.Wait()
	logger.Info("TCP代理服务器已关闭")
}
