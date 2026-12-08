package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"mytoolcamera/internal/server"
)

//go:embed public/*
var embeddedPublic embed.FS

func openBrowser(url string) {
	if os.Getenv("NO_OPEN") == "1" {
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

func listenWithFallback(startPort int, maxRetries int) (net.Listener, int, error) {
	for i := 0; i <= maxRetries; i++ {
		p := startPort + i
		ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", p))
		if err == nil {
			return ln, ln.Addr().(*net.TCPAddr).Port, nil
		}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, 0, err
	}
	return ln, ln.Addr().(*net.TCPAddr).Port, nil
}

func main() {
	startPort := 3789
	if envPort := os.Getenv("PORT"); envPort != "" {
		if p, err := strconv.Atoi(envPort); err == nil && p > 0 && p <= 65535 {
			startPort = p
		}
	}

	publicFS, err := fs.Sub(embeddedPublic, "public")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Khong the doc giao dien nhung: %v\n", err)
		os.Exit(1)
	}

	ln, boundPort, err := listenWithFallback(startPort, 10)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Khong the khoi dong may chu: %v\n", err)
		os.Exit(1)
	}

	var portAtom atomic.Int32
	portAtom.Store(int32(boundPort))

	app := server.New(publicFS, func() int {
		return int(portAtom.Load())
	})

	httpSrv := &http.Server{
		Handler:           app,
		ReadHeaderTimeout: 10 * time.Second,
	}

	url := fmt.Sprintf("http://localhost:%d", boundPort)
	fmt.Println("==================================================")
	fmt.Println("  MyToolCamera - Quan ly Camera IP LAN (Go Portable)")
	fmt.Println("==================================================")
	fmt.Printf("May chu dang chay tai: %s\n", url)
	fmt.Println("Giu cua so nay mo khi dang su dung. Nhan Ctrl+C de thoat.")

	openBrowser(url)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	go func() {
		<-sigCh
		fmt.Println("\nDang dong may chu...")
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
	}()

	if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "Loi may chu: %v\n", err)
		os.Exit(1)
	}
}
