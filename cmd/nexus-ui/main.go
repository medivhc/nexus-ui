package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/medivhc/nexus-ui/internal/registry"
	"github.com/medivhc/nexus-ui/internal/web"
)

const version = "0.1.0-i3"

func main() {
	addr := flag.String("addr", env("NEXUS_UI_ADDR", "127.0.0.1:8090"),
		"监听地址（env NEXUS_UI_ADDR）")
	registryPath := flag.String("registry", env("NEXUS_REGISTRY", registry.DefaultPath),
		"注册表 Markdown 路径，可指向 platoon 的 docs/integration-registry.md（env NEXUS_REGISTRY，默认 docs/integration-registry.md）")
	redispatchURL := flag.String("redispatch-url", env("PLATOON_REDISPATCH_URL", web.DefaultRedispatchURL),
		"platoon 重派接口完整 URL（env PLATOON_REDISPATCH_URL）")
	timeout := flag.Duration("timeout", 3*time.Second, "每个服务 health/metrics/trace 的采集超时")
	traceLines := flag.Int("trace-lines", 20, "每个服务保留的 trace 尾部行数")
	showVersion := flag.Bool("version", false, "打印版本后退出")
	flag.Parse()

	if *showVersion {
		fmt.Println("nexus-ui " + version)
		return
	}

	token := os.Getenv("PLATOON_TOKEN")

	if reg, err := registry.Load(*registryPath); err != nil {
		log.Printf("警告：注册表 %q 不可读：%v；看板将以空/上次快照启动", *registryPath, err)
	} else {
		log.Printf("注册表 %s：%d 个服务", *registryPath, len(reg.Services))
		for _, warning := range reg.Warnings {
			log.Printf("注册表警告：%s", warning)
		}
	}
	if !isLoopback(*addr) {
		log.Printf("警告：监听非回环地址 %q；看板没有鉴权且可触发重派，请勿直接暴露到公网", *addr)
	}
	if token == "" {
		log.Printf("提示：未设置 PLATOON_TOKEN，重派请求不会携带 Authorization")
	}

	server := web.New(web.Config{
		RegistryPath:  *registryPath,
		RedispatchURL: *redispatchURL,
		Token:         token,
		Timeout:       *timeout,
		TraceLines:    *traceLines,
		Version:       version,
	})

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           server,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		log.Printf("nexus-ui %s 监听 http://%s（registry=%s, redispatch=%s）",
			version, *addr, *registryPath, *redispatchURL)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("HTTP 服务退出：%v", err)
		}
	case <-ctx.Done():
		log.Printf("收到退出信号，正在关闭…")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			log.Printf("关闭失败：%v", err)
		}
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if host == "localhost" {
		return true
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
