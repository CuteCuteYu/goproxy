package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"goproxy/config"
	"goproxy/logger"
	"goproxy/proxy"
)

func main() {
	// 创建临时logger用于加载配置
	tempLogger := logger.New("INFO")

	// 加载配置
	cfg, err := config.Load("config.ini", tempLogger)
	if err != nil {
		log.Fatalf("无法加载配置文件: %v", err)
	}

	// 使用配置中的日志级别创建最终logger
	appLogger := logger.New(cfg.LogLevel)

	// 创建连接数限制信号量
	connSem := make(chan struct{}, cfg.MaxConnections)

	// 创建上下文用于优雅关闭
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 设置信号处理
	setupSignalHandler(cancel, appLogger)

	// 启动代理服务器
	if cfg.Protocol == "http" {
		proxy.RunHTTP(ctx, cfg.Target, cfg.Port, appLogger)
	} else {
		proxy.RunTCP(ctx, cfg.Target, cfg.Port, connSem, appLogger)
	}
}

// setupSignalHandler 设置信号处理器
func setupSignalHandler(cancel context.CancelFunc, log *logger.Logger) {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		sig := <-sigChan
		log.Info("接收到信号: %v，开始优雅关闭...", sig)
		cancel()
	}()
}
