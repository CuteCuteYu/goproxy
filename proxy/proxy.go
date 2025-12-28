package proxy

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"time"

	"goproxy/logger"
)

// RunHTTP 运行HTTP代理
func RunHTTP(ctx context.Context, target, port string, log *logger.Logger) {
	// 解析目标URL
	targetURL, err := url.Parse(target)
	if err != nil {
		log.Fatal("解析URL错误: %v", err)
	}

	// 预创建 proxy 对象避免重复创建
	proxy := httputil.NewSingleHostReverseProxy(targetURL)
	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, err error) {
		http.Error(rw, "代理错误", http.StatusBadGateway)
		log.Error("HTTP代理错误 [路径: %s]: %v", req.URL.Path, err)
	}

	// 创建HTTP服务器
	server := &http.Server{
		Addr: ":" + port,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			log.Debug("HTTP请求 [方法: %s, 路径: %s, 来源: %s]", r.Method, r.URL.Path, r.RemoteAddr)
			proxy.ServeHTTP(w, r)
		}),
	}

	// 在goroutine中启动服务器
	go func() {
		log.Info("HTTP代理正在监听端口 %s 并转发到 %s", port, target)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal("HTTP服务器错误: %v", err)
		}
	}()

	// 等待中断信号
	<-ctx.Done()

	// 优雅关闭HTTP服务器
	log.Info("正在关闭HTTP代理服务器...")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Error("HTTP服务器关闭错误: %v", err)
	}
	log.Info("HTTP代理服务器已关闭")
}

// RunTCP 运行TCP代理
func RunTCP(ctx context.Context, target, port string, connSem chan struct{}, log *logger.Logger) {
	listener, err := net.Listen("tcp", ":"+port)
	if err != nil {
		log.Fatal("监听端口错误: %v", err)
	}

	// 使用WaitGroup等待所有连接处理完成
	var wg sync.WaitGroup

	log.Info("TCP代理正在监听端口 %s 并转发到 %s (最大连接数: %d)", port, target, cap(connSem))

	// 在goroutine中接受连接
	go func() {
		<-ctx.Done()
		log.Info("正在关闭TCP代理服务器...")
		listener.Close()
	}()

	for {
		conn, err := listener.Accept()
		if err != nil {
			// 检查是否是关闭导致的错误
			if ctx.Err() != nil {
				break
			}
			log.Error("接受连接错误: %v", err)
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
				handleTCPConnection(conn, target, log)
			}()
		default:
			// 连接数已达上限，拒绝连接
			log.Warn("连接数已达上限 %d，拒绝新连接来自 %s", cap(connSem), conn.RemoteAddr())
			conn.Close()
		}
	}

	// 等待所有连接处理完成
	wg.Wait()
	log.Info("TCP代理服务器已关闭")
}

// handleTCPConnection 处理TCP连接
func handleTCPConnection(conn net.Conn, target string, log *logger.Logger) {
	defer conn.Close()

	// 设置连接超时
	conn.SetDeadline(time.Now().Add(30 * time.Second))

	// 连接到目标服务器（带超时）
	targetConn, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		log.Error("连接目标服务器错误 [目标: %s]: %v", target, err)
		return
	}
	defer targetConn.Close()

	log.Debug("成功建立TCP连接 [客户端: %s -> 目标: %s]", conn.RemoteAddr(), target)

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
			log.Warn("客户端到目标服务器数据转发错误 [已传输: %d bytes]: %v", n, err)
		} else {
			log.Debug("客户端到目标服务器数据传输完成 [传输: %d bytes]", n)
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
			log.Warn("目标服务器到客户端数据转发错误 [已传输: %d bytes]: %v", n, err)
		} else {
			log.Debug("目标服务器到客户端数据传输完成 [传输: %d bytes]", n)
		}
	}()

	// 等待两个方向的数据转发都完成
	<-done
	<-done

	log.Debug("TCP连接已关闭 [客户端: %s]", conn.RemoteAddr())
}
