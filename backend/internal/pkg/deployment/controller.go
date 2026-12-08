// Package deployment 提供容器内发布控制与连接排空，控制接口不挂载到业务路由。
package deployment

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const ControlAddress = "127.0.0.1:19090"

var backgroundPaused atomic.Bool

// SetBackgroundEnabled 只控制主动探测、定时生成等任务，账单写入和缓存订阅始终运行。
func SetBackgroundEnabled(enabled bool) { backgroundPaused.Store(!enabled) }
func BackgroundEnabled() bool           { return !backgroundPaused.Load() }

// promotionPath 按唯一实例名隔离标记，候选转正后即使容器重启也不会再次暂停后台任务。
func promotionPath() string {
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "/app/data"
	}
	key := sha256.Sum256([]byte(os.Getenv("SUB2API_DEPLOYMENT_INSTANCE")))
	return filepath.Join(dataDir, ".deployment", fmt.Sprintf("%x.active", key))
}

func InitiallyBackgroundEnabled(standby bool) bool {
	if !standby {
		return true
	}
	if os.Getenv("SUB2API_DEPLOYMENT_INSTANCE") == "" {
		return false
	}
	content, err := os.ReadFile(promotionPath())
	return err == nil && string(content) == "active\n"
}

func persistPromotion() error {
	if os.Getenv("SUB2API_DEPLOYMENT_INSTANCE") == "" {
		return nil
	}
	path := promotionPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".promote-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString("active\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Status 是仅供本机发布脚本读取的排空状态。
type Status struct {
	Ready             bool   `json:"ready" example:"true"`                 // 是否可以接收新请求，包含数据库与 Redis 探活
	Draining          bool   `json:"draining" example:"false"`             // 是否已禁止新请求
	ActiveRequests    int    `json:"active_requests" example:"0"`          // 正在处理的业务请求数，包含流式处理
	ActiveConnections int    `json:"active_connections" example:"0"`       // 尚未关闭的业务连接数，包含 WebSocket
	Version           string `json:"version" example:"6.6.6"`              // 应用版本
	Capability        string `json:"capability" example:"blue-green-v1"`   // 蓝绿发布协议标识
	BackgroundEnabled bool   `json:"background_enabled" example:"false"`   // 候选实例在旧实例退役前暂停主动后台任务
	Instance          string `json:"instance" example:"sub2api-b2b-green"` // 实例标识，用于核实两个域名的实际转发目标
}

type Controller struct {
	mu       sync.Mutex
	draining bool
	active   int
	conns    map[*trackedConn]struct{}
	version  string
	probe    func(context.Context) error
}

func New(version string, probe func(context.Context) error) *Controller {
	return &Controller{version: version, probe: probe, conns: make(map[*trackedConn]struct{})}
}

func (c *Controller) SetDraining(value bool) {
	c.mu.Lock()
	c.draining = value
	c.mu.Unlock()
}

func (c *Controller) Snapshot(ctx context.Context) Status {
	c.mu.Lock()
	s := Status{Ready: !c.draining, Draining: c.draining, ActiveRequests: c.active,
		ActiveConnections: len(c.conns), Version: c.version, Capability: "blue-green-v1"}
	s.BackgroundEnabled = BackgroundEnabled()
	s.Instance = os.Getenv("SUB2API_DEPLOYMENT_INSTANCE")
	c.mu.Unlock()
	if s.Ready && c.probe != nil {
		s.Ready = c.probe(ctx) == nil
	}
	return s
}

// WrapHandler 只计数，不包装 ResponseWriter，保留流式刷新和 WebSocket Hijacker 接口。
func (c *Controller) WrapHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		if c.draining {
			c.mu.Unlock()
			w.Header().Set("Retry-After", "1")
			http.Error(w, "服务正在排空，请稍后重试", http.StatusServiceUnavailable)
			return
		}
		c.active++
		c.mu.Unlock()
		if r.URL.Path == "/health" {
			w.Header().Set("X-Sub2api-Instance", os.Getenv("SUB2API_DEPLOYMENT_INSTANCE"))
		}
		defer func() { c.mu.Lock(); c.active--; c.mu.Unlock() }()
		next.ServeHTTP(w, r)
	})
}

// WrapListener 跟踪真实连接关闭，避免 http.Server.Shutdown 漏掉被劫持的 WebSocket。
func (c *Controller) WrapListener(listener net.Listener) net.Listener {
	return &trackedListener{Listener: listener, controller: c}
}

type trackedListener struct {
	net.Listener
	controller *Controller
}

func (l *trackedListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tracked := &trackedConn{Conn: conn, controller: l.controller}
	l.controller.mu.Lock()
	l.controller.conns[tracked] = struct{}{}
	l.controller.mu.Unlock()
	return tracked, nil
}

type trackedConn struct {
	net.Conn
	controller *Controller
	once       sync.Once
}

func (c *trackedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.controller.mu.Lock(); delete(c.controller.conns, c); c.controller.mu.Unlock() })
	return err
}

// Wait 同时等待 HTTP 请求与被劫持的连接；超时由调用方决定是否退出。
func (c *Controller) Wait(ctx context.Context) error {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		c.mu.Lock()
		done := c.active == 0 && len(c.conns) == 0
		c.mu.Unlock()
		if done {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// ControlHandler 仅注册在容器回环监听器上；业务端口不能访问这些接口。
func (c *Controller) ControlHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", c.status)
	mux.HandleFunc("POST /drain", c.drain)
	mux.HandleFunc("POST /resume", c.resume)
	mux.HandleFunc("POST /promote", c.promote)
	return mux
}

// status godoc
// @Summary 查询本实例发布状态（仅容器回环地址）
// @Tags 本机发布控制
// @Produce json
// @Success 200 {object} Status
// @Router /status [get]
func (c *Controller) status(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(c.Snapshot(ctx))
}

// drain godoc
// @Summary 禁止本实例接收新业务请求（仅容器回环地址）
// @Tags 本机发布控制
// @Produce json
// @Success 200 {object} Status
// @Router /drain [post]
func (c *Controller) drain(w http.ResponseWriter, r *http.Request) {
	c.SetDraining(true)
	c.status(w, r)
}

// resume godoc
// @Summary 恢复本实例接收新请求（仅容器回环地址）
// @Tags 本机发布控制
// @Produce json
// @Success 200 {object} Status
// @Router /resume [post]
func (c *Controller) resume(w http.ResponseWriter, r *http.Request) {
	c.SetDraining(false)
	c.status(w, r)
}

// promote godoc
// @Summary 旧实例退役后启用本实例主动后台任务（仅容器回环地址）
// @Tags 本机发布控制
// @Produce json
// @Success 200 {object} Status
// @Router /promote [post]
func (c *Controller) promote(w http.ResponseWriter, r *http.Request) {
	if !BackgroundEnabled() {
		if err := persistPromotion(); err != nil {
			http.Error(w, "无法持久化转正状态", http.StatusInternalServerError)
			return
		}
	}
	SetBackgroundEnabled(true)
	c.status(w, r)
}

// Shutdown 在同一个宽限内停止 HTTP 并等待长连接，不能退回原先固定 5 秒的退出方式。
func Shutdown(ctx context.Context, server *http.Server, controller *Controller) error {
	controller.SetDraining(true)
	if err := server.Shutdown(ctx); err != nil {
		return err
	}
	if err := controller.Wait(ctx); err != nil {
		return err
	}
	return nil
}

// ReadStatus 是容器内命令行控制入口，不从配置、DNS 或外部 URL 读取控制地址。
func ReadStatus(action string) ([]byte, error) {
	method := http.MethodGet
	if action != "status" {
		if action != "drain" && action != "resume" && action != "promote" {
			return nil, errors.New("未知发布控制动作")
		}
		method = http.MethodPost
	}
	req, err := http.NewRequest(method, "http://"+ControlAddress+"/"+action, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("发布控制接口返回异常状态")
	}
	var status Status
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return nil, err
	}
	return json.Marshal(status)
}
