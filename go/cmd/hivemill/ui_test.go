package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"factory/go/internal/hm"
)

// uiHome is a runner-only home in a temp dir; FACTORY_HOME points at it.
func uiHome(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "uihome")
	if _, err := hm.InitHome(home, hm.InitOptions{NoreplyEmail: "1+zz@users.noreply.github.com"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_HOME", home)
	return home
}

// runUI runs `hivemill ui args...` through Main until stop is called; ready gets the listen address.
func runUI(t *testing.T, args ...string) (addr net.Addr, stop func() (code int, stdout, stderr string)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	oldCtx, oldListening := uiContext, uiListening
	ready := make(chan net.Addr, 1)
	uiContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	uiListening = func(a net.Addr) { ready <- a }
	t.Cleanup(func() { uiContext, uiListening = oldCtx, oldListening; cancel() })

	var out, errb bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- Main(append([]string{"ui"}, args...), strings.NewReader(""), &out, &errb) }()
	select {
	case addr = <-ready:
	case code := <-done:
		t.Fatalf("hivemill ui exited %d before listening: %s", code, errb.String())
	case <-time.After(10 * time.Second):
		t.Fatal("hivemill ui did not start")
	}
	return addr, func() (int, string, string) {
		cancel()
		select {
		case code := <-done:
			return code, out.String(), errb.String()
		case <-time.After(10 * time.Second):
			t.Fatal("hivemill ui did not stop")
			return 0, "", ""
		}
	}
}

func getJSON(t *testing.T, url string, v any) *http.Response {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if v != nil {
		if err := json.Unmarshal(b, v); err != nil {
			t.Fatalf("%s: not JSON: %v\n%s", url, err, b)
		}
	}
	return resp
}

func TestUIServesTheAPIOnLoopbackByDefault(t *testing.T) {
	home := uiHome(t)
	t.Setenv("HIVEMILL_UI_HARNESSES", "")
	before, err := os.ReadFile(filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	addr, stop := runUI(t, "--port", "0")
	tcp, ok := addr.(*net.TCPAddr)
	if !ok || !tcp.IP.Equal(net.ParseIP("127.0.0.1")) {
		t.Fatalf("bound %v, want 127.0.0.1", addr)
	}
	base := "http://" + addr.String()

	var meta struct {
		HomeName  string   `json:"home_name"`
		Harnesses []string `json:"harnesses"`
		Pages     []any    `json:"pages"`
	}
	resp := getJSON(t, base+"/api/v1/meta", &meta)
	if resp.StatusCode != 200 || meta.HomeName != "uihome" || strings.Join(meta.Harnesses, ",") != "claude-code,codex" || len(meta.Pages) != 9 {
		t.Errorf("meta: %d %+v", resp.StatusCode, meta)
	}
	var ov map[string]json.RawMessage
	if resp := getJSON(t, base+"/api/v1/overview", &ov); resp.StatusCode != 200 || string(ov["running"]) != "[]" {
		t.Errorf("overview: %d %s", resp.StatusCode, ov["running"])
	}
	if resp, err := http.Post(base+"/api/v1/overview", "application/json", strings.NewReader("{}")); err != nil || resp.StatusCode != 405 {
		t.Errorf("POST: %v %v", resp, err)
	}
	if resp := getJSON(t, base+"/api/nope", nil); resp.StatusCode != 404 {
		t.Errorf("unknown api: %d", resp.StatusCode)
	}
	if resp := getJSON(t, base+"/goals", nil); resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Errorf("/goals: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	code, stdout, stderr := stop()
	if code != 0 || !strings.Contains(stdout, "http://127.0.0.1:") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	after, _ := os.ReadFile(filepath.Join(home, "db", "factory.db"))
	if !bytes.Equal(before, after) {
		t.Error("hivemill ui changed the database")
	}
}

func TestUIHarnessesFromTheEnvironment(t *testing.T) {
	uiHome(t)
	t.Setenv("HIVEMILL_UI_HARNESSES", "claude-code,cursor")
	addr, stop := runUI(t, "--port", "0", "--listen", "127.0.0.1")
	var meta struct {
		Harnesses []string `json:"harnesses"`
	}
	getJSON(t, "http://"+addr.String()+"/api/v1/meta", &meta)
	if strings.Join(meta.Harnesses, ",") != "claude-code,cursor" {
		t.Errorf("harnesses %v", meta.Harnesses)
	}
	if code, _, stderr := stop(); code != 0 {
		t.Errorf("exit %d: %s", code, stderr)
	}
}

func TestUIUnknownHarnessExits2(t *testing.T) {
	uiHome(t)
	t.Setenv("HIVEMILL_UI_HARNESSES", "claude-code,gemini")
	var out, errb bytes.Buffer
	if code := Main([]string{"ui", "--port", "0"}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if !strings.Contains(errb.String(), "gemini") || out.Len() != 0 {
		t.Errorf("stderr %q, stdout %q", errb.String(), out.String())
	}
}

func TestUIBadFlagsExit2(t *testing.T) {
	uiHome(t)
	t.Setenv("HIVEMILL_UI_HARNESSES", "")
	for _, args := range [][]string{{"--port", "x"}, {"--port", "70000"}, {"--port", "-1"}, {"--nope"}, {"extra"}, {"--listen", "not an address"}} {
		var out, errb bytes.Buffer
		if code := Main(append([]string{"ui"}, args...), strings.NewReader(""), &out, &errb); code != 2 {
			t.Errorf("ui %v: exit %d, want 2 (stderr %q)", args, code, errb.String())
		}
	}
}

func TestUIWithoutADatabaseAnswers503AndCreatesNothing(t *testing.T) {
	home := filepath.Join(t.TempDir(), "bare")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_HOME", home)
	t.Setenv("HIVEMILL_UI_HARNESSES", "")
	addr, stop := runUI(t, "--port", "0")
	if resp := getJSON(t, "http://"+addr.String()+"/api/v1/overview", nil); resp.StatusCode != 503 {
		t.Errorf("overview: %d, want 503", resp.StatusCode)
	}
	if code, _, stderr := stop(); code != 0 {
		t.Errorf("exit %d: %s", code, stderr)
	}
	if ents, _ := os.ReadDir(home); len(ents) != 0 {
		t.Errorf("hivemill ui created %d entries in the home", len(ents))
	}
}
