package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"factory/go/internal/hm"
	"factory/go/internal/webui"
)

const (
	uiUsage       = "usage: hivemill ui [--listen HOST] [--port N]"
	uiDefaultPort = 7470
)

// uiContext is what stops `hivemill ui`; tests replace it.
var uiContext = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
}

// uiListening, when set, is told the address once the server accepts connections (tests).
var uiListening func(net.Addr)

// cmdUI: `hivemill ui`, the read-only web UI of a runner home. It needs no runner: the database is opened read-only
// per request by the webui package, and a home without one answers 503 until `hivemill init` made it.
func cmdUI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", "", "bind IP address or localhost (default 127.0.0.1)")
	port := fs.Int("port", uiDefaultPort, "port")
	if fs.Parse(args) != nil || fs.NArg() > 0 {
		fmt.Fprintln(stderr, uiUsage)
		return 2
	}
	if *port < 0 || *port > 65535 {
		fmt.Fprintln(stderr, "hivemill: ui: bad port")
		return 2
	}
	harnesses, err := webui.ParseHarnesses(os.Getenv(webui.HarnessesEnv))
	if err != nil {
		fmt.Fprintf(stderr, "hivemill: ui: %s: %v\n", webui.HarnessesEnv, err)
		return 2
	}
	host := strings.TrimSpace(*listen)
	if host == "" {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if host != "localhost" && ip == nil {
		fmt.Fprintf(stderr, "hivemill: ui: --listen takes an IP address or localhost, not %q\n", host)
		return 2
	}
	if host != "localhost" && !ip.IsLoopback() {
		fmt.Fprintf(stderr, "WARNING: hivemill ui listens on %s: the page is read-only but readable by anyone on that network\n", host)
	}
	env := hm.LoadEnv()
	// The path is resolved per request: `hivemill init` may create db/factory.db after the UI started.
	srv := webui.New(webui.Config{Home: env.Home, DBPathFn: func() string { return hm.LoadEnv().DBPath() }, Harnesses: harnesses})

	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(*port)))
	if err != nil {
		fmt.Fprintln(stderr, "hivemill: ui:", err)
		return 1
	}
	ctx, stop := uiContext()
	defer stop()
	fmt.Fprintf(stdout, "hivemill ui: http://%s/ (read-only; Ctrl-C stops)\n", ln.Addr())
	if uiListening != nil {
		uiListening(ln.Addr())
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan error, 1)
	go func() { done <- hs.Serve(ln) }()
	select {
	case err := <-done:
		fmt.Fprintln(stderr, "hivemill: ui:", err)
		return 1
	case <-ctx.Done():
	}
	shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := hs.Shutdown(shut); err != nil {
		fmt.Fprintln(stderr, "hivemill: ui:", err)
		return 1
	}
	if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(stderr, "hivemill: ui:", err)
		return 1
	}
	return 0
}
