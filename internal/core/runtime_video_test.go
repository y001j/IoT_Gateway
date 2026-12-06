package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/y001j/IoT_Gateway/internal/testutil"
)

// 配置 video 段后整机启动：服务已注册、Web 接口可用。
// 默认指向不存在的 MediaMTX（网关应照常启动）；设置 MEDIAMTX_BIN 时用真实程序开始和停止推流。
func TestRuntimeWithVideo(t *testing.T) {
	binary := os.Getenv("MEDIAMTX_BIN")
	real := binary != ""
	srv, _ := testutil.StartNATS(t)
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("IOT_GATEWAY_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("IOT_GATEWAY_ADMIN_PASSWORD", "runtime-video-pass")
	if !real {
		binary = filepath.Join(dir, "no-mediamtx")
	}
	gwPort, webPort := freeTCPPort(t), freeTCPPort(t)
	cfg := fmt.Sprintf(`
gateway: {name: test, log_level: error, nats_url: %q, http_port: %d, plugins_dir: %q}
southbound: {adapters: []}
northbound: {sinks: []}
web_ui:
  enabled: true
  port: %d
  auth: {jwt_secret: "runtime-video-secret-0123456789", token_duration: 1h, password_min_length: 6, bcrypt_cost: 4}
database: {sqlite: {path: %q}}
video:
  enabled: true
  mediamtx_path: %q
  api_address: "127.0.0.1:%d"
  target: {url: "rtmps://127.0.0.1:%d"}
  cameras:
    - {name: door, source: "rtsp://127.0.0.1:%d/sub"}
`, srv.ClientURL(), gwPort, filepath.Join(dir, "plugins"), webPort, filepath.Join(dir, "auth.db"),
		binary, freeTCPPort(t), freeTCPPort(t), freeTCPPort(t))
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	rt, err := NewRuntime(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer rt.Stop(context.Background())

	base := fmt.Sprintf("http://127.0.0.1:%d", webPort)
	testutil.WaitFor(t, 5*time.Second, func() bool {
		resp, err := http.Get(base + "/health")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return true
	}, "Web 服务未启动")

	var token string
	request := func(method, path, body string) (int, string) {
		req, err := http.NewRequest(method, base+path, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		data, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(data)
	}
	_, body := request("POST", "/api/v1/auth/login", `{"username":"admin","password":"runtime-video-pass"}`)
	var login struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &login); err != nil || login.Data.Token == "" {
		t.Fatalf("登录失败: %s", body)
	}
	token = login.Data.Token

	if code, body := request("GET", "/api/v1/video/cameras", ""); code != http.StatusOK || !strings.Contains(body, `"door"`) {
		t.Fatalf("摄像头列表: %d %s", code, body)
	}
	if !real {
		if code, _ := request("POST", "/api/v1/video/cameras/door/start", ""); code != http.StatusServiceUnavailable {
			t.Fatalf("没有 MediaMTX 时应返回 503: %d", code)
		}
		return
	}
	testutil.WaitFor(t, 10*time.Second, func() bool {
		code, _ := request("POST", "/api/v1/video/cameras/door/start", `{"duration_seconds":30}`)
		return code == http.StatusOK
	}, "无法开始推流")
	if _, body := request("GET", "/api/v1/video/cameras", ""); !strings.Contains(body, `"active":true`) {
		t.Fatalf("应在推流: %s", body)
	}
	if code, body := request("POST", "/api/v1/video/cameras/door/stop", ""); code != http.StatusOK {
		t.Fatalf("停止: %d %s", code, body)
	}
}
