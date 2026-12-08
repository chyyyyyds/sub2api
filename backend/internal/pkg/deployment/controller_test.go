package deployment

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func serve(t *testing.T, controller *Controller, handler http.Handler) (*http.Server, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: controller.WrapHandler(handler)}
	go server.Serve(controller.WrapListener(listener))
	t.Cleanup(func() { server.Close() })
	return server, "http://" + listener.Addr().String()
}

func TestShutdownKeepsSSEBeyondFiveSeconds(t *testing.T) {
	c := New("6.6.6", nil)
	started, release := make(chan struct{}), make(chan struct{})
	srv, url := serve(t, c, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		close(started)
		<-release
		io.WriteString(w, "data: done\n\n")
	}))
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	defer client.CloseIdleConnections()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Shutdown(ctx, srv, c) }()
	select {
	case err := <-done:
		t.Fatalf("流未完成就提前退出: %v", err)
	case <-time.After(5100 * time.Millisecond):
	}
	close(release)
	content, err := io.ReadAll(resp.Body)
	if err != nil || !strings.Contains(string(content), "data: done") {
		t.Fatalf("流被中断: %q %v", content, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestShutdownWaitsForHijackedConnection(t *testing.T) {
	c := New("6.6.6", nil)
	hijacked := make(chan net.Conn, 1)
	srv, url := serve(t, c, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: upgrade\r\nUpgrade: websocket\r\n\r\n")
		rw.Flush()
		hijacked <- conn
	}))
	client, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	io.WriteString(client, "GET / HTTP/1.1\r\nHost: local\r\n\r\n")
	bufio.NewReader(client).ReadString('\n')
	conn := <-hijacked
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := Shutdown(ctx, srv, c); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("遗漏劫持连接: %v", err)
	}
	if c.Snapshot(context.Background()).ActiveConnections != 1 {
		t.Fatal("劫持连接未计数")
	}
	conn.Close()
	if err := c.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestControlDrainResumeAndDependencyReadiness(t *testing.T) {
	broken := false
	c := New("6.6.6", func(context.Context) error {
		if broken {
			return errors.New("数据库不可用")
		}
		return nil
	})
	handler := c.ControlHandler()
	request := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	if !c.Snapshot(context.Background()).Ready {
		t.Fatal("应当就绪")
	}
	if request("GET", "/drain").Code != 405 {
		t.Fatal("GET 不得改变排空状态")
	}
	if request("POST", "/drain").Code != 200 {
		t.Fatal("排空失败")
	}
	w := httptest.NewRecorder()
	c.WrapHandler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("排空后仍执行了新请求") })).ServeHTTP(w, httptest.NewRequest("POST", "/v1/messages", nil))
	if w.Code != 503 || c.Snapshot(context.Background()).Ready {
		t.Fatal("排空后仍就绪")
	}
	request("POST", "/resume")
	if !c.Snapshot(context.Background()).Ready {
		t.Fatal("恢复接单失败")
	}
	broken = true
	if c.Snapshot(context.Background()).Ready {
		t.Fatal("依赖故障仍报就绪")
	}
}

func TestPromotionSurvivesRestartAndIsIsolatedByInstance(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("SUB2API_DEPLOYMENT_INSTANCE", "green-release-1")
	SetBackgroundEnabled(false)
	t.Cleanup(func() { SetBackgroundEnabled(true) })
	if InitiallyBackgroundEnabled(true) {
		t.Fatal("候选初次启动不应运行主动任务")
	}
	c := New("6.6.6", nil)
	w := httptest.NewRecorder()
	c.ControlHandler().ServeHTTP(w, httptest.NewRequest("POST", "/promote", nil))
	if w.Code != 200 || !BackgroundEnabled() {
		t.Fatal("转正失败")
	}
	if !InitiallyBackgroundEnabled(true) {
		t.Fatal("转正状态未持久化")
	}
	t.Setenv("SUB2API_DEPLOYMENT_INSTANCE", "blue-release-2")
	if InitiallyBackgroundEnabled(true) {
		t.Fatal("旧发布的标记污染了新候选")
	}
}
