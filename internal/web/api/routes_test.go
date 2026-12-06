package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	_ "github.com/y001j/IoT_Gateway/v3/internal/northbound/console"
	"github.com/y001j/IoT_Gateway/v3/internal/plugin"
	_ "github.com/y001j/IoT_Gateway/v3/internal/southbound/modbus"
	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
	"github.com/y001j/IoT_Gateway/v3/internal/web/services"
	"github.com/y001j/IoT_Gateway/v3/internal/web/utils"
)

func newTestRouter(t *testing.T, origins []string) (*gin.Engine, *services.Services) {
	t.Helper()
	return newTestRouterWithPlugins(t, origins, plugin.NewManager(t.TempDir(), nil, viper.New()))
}

func newTestRouterWithPlugins(t *testing.T, origins []string, manager plugin.PluginManager) (*gin.Engine, *services.Services) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("IOT_GATEWAY_DATA_DIR", t.TempDir())
	t.Setenv("IOT_GATEWAY_ADMIN_PASSWORD", "route-test-pass")
	svc, err := services.NewServices(&services.ServiceConfig{
		Auth: &models.AuthConfig{
			JWTSecret: "routes-test-secret-0123456789", TokenDuration: time.Hour,
			PasswordMinLength: 6, BcryptCost: 4,
		},
		PluginManager: manager,
	})
	if err != nil {
		t.Fatalf("创建服务失败: %v", err)
	}
	r := gin.New()
	SetupRoutes(r, svc, nil, RouteOptions{AllowedOrigins: origins})
	return r, svc
}

func tokenFor(t *testing.T, svc *services.Services, role string) string {
	t.Helper()
	// 令牌必须对应一个有效会话（中间件会校验会话），所以创建真实用户并登录
	username := "user_" + role
	if _, err := svc.Auth.Login(&models.LoginRequest{Username: username, Password: "role-pass-123"}); err != nil {
		if err := svc.Auth.CreateUser(&models.User{Username: username, Password: "role-pass-123", Role: role, Status: "active", Email: username + "@example.com"}); err != nil {
			t.Fatalf("创建用户失败: %v", err)
		}
	}
	resp, err := svc.Auth.Login(&models.LoginRequest{Username: username, Password: "role-pass-123"})
	if err != nil {
		t.Fatalf("登录失败: %v", err)
	}
	return resp.Token
}

func TestTokenRevokedAfterLogoutAndForgedTokenRejected(t *testing.T) {
	r, svc := newTestRouter(t, nil)
	tok := tokenFor(t, svc, "viewer")
	if code := call(r, "GET", "/api/v1/plugins", tok, nil); code != http.StatusOK {
		t.Fatalf("有效令牌应可访问, got %d", code)
	}
	if code := call(r, "POST", "/api/v1/auth/logout", tok, nil); code != http.StatusOK {
		t.Fatalf("登出失败: %d", code)
	}
	// 以前 JWT 不检查会话，登出后令牌在过期前仍然有效
	if code := call(r, "GET", "/api/v1/plugins", tok, nil); code != http.StatusUnauthorized {
		t.Fatalf("登出后令牌应失效, got %d", code)
	}
	// 签名正确但没有对应会话的令牌（例如密钥泄漏后伪造）也应被拒绝
	forged, _ := utils.GenerateJWT(1, "admin", "admin", &utils.JWTConfig{SecretKey: svc.Auth.JWTSecret(), TokenDuration: time.Hour})
	if code := call(r, "GET", "/api/v1/plugins", forged, nil); code != http.StatusUnauthorized {
		t.Fatalf("没有会话的令牌应被拒绝, got %d", code)
	}
}

func call(r http.Handler, method, path, tok string, headers map[string]string) int {
	req := httptest.NewRequest(method, path, bytes.NewBufferString("{}"))
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

func TestRoutesRequireAuthentication(t *testing.T) {
	r, _ := newTestRouter(t, nil)
	for _, path := range []string{"/api/v1/plugins", "/api/v1/alerts", "/api/v1/system/status", "/api/v1/plugins/rules"} {
		if code := call(r, "GET", path, "", nil); code != http.StatusUnauthorized {
			t.Errorf("GET %s 未登录应返回 401, got %d", path, code)
		}
	}
	if code := call(r, "GET", "/health", "", nil); code != http.StatusOK {
		t.Errorf("/health 无需认证, got %d", code)
	}
}

func TestWriteRoutesRequireOperator(t *testing.T) {
	r, svc := newTestRouter(t, nil)
	viewer := tokenFor(t, svc, "viewer")
	operator := tokenFor(t, svc, "operator")

	writes := []struct{ method, path string }{
		{"POST", "/api/v1/plugins/x/start"},
		{"POST", "/api/v1/plugins/x/stop"},
		{"POST", "/api/v1/plugins/x/restart"},
		{"POST", "/api/v1/plugins/rules"},
		{"PUT", "/api/v1/plugins/rules/x"},
		{"DELETE", "/api/v1/plugins/rules/x"},
		{"POST", "/api/v1/plugins/rules/x/enable"},
		{"POST", "/api/v1/alerts"},
		{"POST", "/api/v1/alerts/x/acknowledge"},
		{"DELETE", "/api/v1/alerts/x"},
		{"POST", "/api/v1/alerts/rules"},
	}
	for _, w := range writes {
		if code := call(r, w.method, w.path, viewer, nil); code != http.StatusForbidden {
			t.Errorf("viewer %s %s 应返回 403, got %d", w.method, w.path, code)
		}
		if code := call(r, w.method, w.path, operator, nil); code == http.StatusForbidden || code == http.StatusUnauthorized {
			t.Errorf("operator %s %s 不应被拒绝, got %d", w.method, w.path, code)
		}
	}
	// 读操作对普通用户开放
	if code := call(r, "GET", "/api/v1/plugins", viewer, nil); code == http.StatusForbidden || code == http.StatusUnauthorized {
		t.Errorf("viewer 读插件列表不应被拒绝, got %d", code)
	}
}

func TestNotificationChannelsAdminOnly(t *testing.T) {
	r, svc := newTestRouter(t, nil)
	operator := tokenFor(t, svc, "operator")
	admin := tokenFor(t, svc, "admin")
	if code := call(r, "GET", "/api/v1/alerts/channels", operator, nil); code != http.StatusForbidden {
		t.Errorf("通知渠道包含敏感信息，operator 应返回 403, got %d", code)
	}
	if code := call(r, "GET", "/api/v1/alerts/channels", admin, nil); code == http.StatusForbidden {
		t.Errorf("admin 应可访问通知渠道, got %d", code)
	}
	if code := call(r, "PUT", "/api/v1/system/config", operator, nil); code != http.StatusForbidden {
		t.Errorf("修改系统配置仅限 admin, got %d", code)
	}
}

func TestLoginAndCORS(t *testing.T) {
	r, _ := newTestRouter(t, []string{"http://ui.local"})
	req := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBufferString(`{"username":"admin","password":"route-test-pass"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://ui.local")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("登录失败: %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "http://ui.local" {
		t.Fatalf("白名单来源应返回 CORS 头")
	}

	req = httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBufferString(`{"username":"admin","password":"admin123"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.com")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code == http.StatusOK {
		t.Fatalf("默认密码 admin123 不应能登录")
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("非白名单来源不应返回 CORS 头")
	}
}

func TestPluginInstanceCreateRoutes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	const original = "# 保留注释\ngateway:\n  name: regression\nsouthbound:\n  adapters: []\nnorthbound:\n  sinks: # 尚未配置\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	v := viper.New()
	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		t.Fatal(err)
	}
	pm := plugin.NewManager(filepath.Join(dir, "plugins"), nil, v)
	if err := pm.Init(nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := pm.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pm.Stop(context.Background()) }()
	r, svc := newTestRouterWithPlugins(t, nil, pm)
	admin := tokenFor(t, svc, "admin")
	operator := tokenFor(t, svc, "operator")
	request := func(method, path, token, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: 状态码 %d，预期 %d: %s", method, path, w.Code, want, w.Body)
		}
		return w
	}

	const pluginsPath = "/api/v1/plugins"
	const catalogPath = "/api/v1/plugin-types"
	const modbusRequest = `{"kind":"adapter","type":"modbus","name":"plc_lab","settings":{"config":{"protocol":"tcp","host":"127.0.0.1","port":1503,"slaves":[{"slave_id":1,"device_id":"plc_lab","registers":[{"address":0,"type":"holding_register","data_type":"uint16","key":"temperature"}]}]}}}`
	const sinkRequest = `{"kind":"sink","type":"console","name":"console_lab","settings":{}}`
	const legacyRequest = `{"kind":"sink","type":"nats_subscriber","name":"legacy_lab","settings":{}}`
	request(http.MethodGet, catalogPath, operator, "", http.StatusForbidden)
	catalog := request(http.MethodGet, catalogPath, admin, "", http.StatusOK)
	if !strings.Contains(catalog.Body.String(), `"modbus"`) || !strings.Contains(catalog.Body.String(), `"console"`) {
		t.Fatalf("插件目录缺少已注册类型: %s", catalog.Body)
	}
	if strings.Contains(catalog.Body.String(), `"nats_subscriber"`) {
		t.Fatalf("新增实例目录仍包含旧订阅器: %s", catalog.Body)
	}
	request(http.MethodPost, pluginsPath, admin, legacyRequest, http.StatusBadRequest)
	request(http.MethodPost, pluginsPath, "", modbusRequest, http.StatusUnauthorized)
	request(http.MethodPost, pluginsPath, operator, modbusRequest, http.StatusForbidden)
	request(http.MethodPost, pluginsPath, admin, `{"kind":"adapter","type":"modbus","name":"broken","settings":{"config":{"protocol":"unknown"}}}`, http.StatusBadRequest)
	unchanged, err := os.ReadFile(path)
	if err != nil || string(unchanged) != original {
		t.Fatalf("拒绝的请求修改了配置文件: %s (%v)", unchanged, err)
	}

	w := request(http.MethodPost, pluginsPath, admin, modbusRequest, http.StatusCreated)
	var created struct {
		Data models.Plugin `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Data.Name != "plc_lab" ||
		created.Data.PluginType != "modbus" || created.Data.Status != "stopped" || created.Data.Enabled {
		t.Fatalf("新实例内容有误: %+v (%v)", created.Data, err)
	}
	request(http.MethodPost, pluginsPath, admin, `{"kind":"sink","type":"console","name":"plc_lab","settings":{}}`, http.StatusConflict)
	request(http.MethodPost, pluginsPath, admin, sinkRequest, http.StatusCreated)
	list := request(http.MethodGet, pluginsPath+"?page=1&page_size=10", operator, "", http.StatusOK)
	if !strings.Contains(list.Body.String(), `"plc_lab"`) || !strings.Contains(list.Body.String(), `"console_lab"`) {
		t.Fatalf("新实例未出现在列表: %s", list.Body)
	}
	request(http.MethodPost, pluginsPath+"/console_lab/start", operator, "", http.StatusOK)

	// 从文件重新加载，验证启停与配置持久化各自独立。
	next := viper.New()
	next.SetConfigFile(path)
	if err := next.ReadInConfig(); err != nil {
		t.Fatal(err)
	}
	reloaded := plugin.NewManager(filepath.Join(dir, "plugins"), nil, next)
	if cfg, ok := reloaded.InstanceConfig("plc_lab"); !ok || cfg["type"] != "modbus" || cfg["enabled"] != false {
		t.Fatalf("Modbus 配置未正确保存: %v", cfg)
	}
	if cfg, ok := reloaded.InstanceConfig("console_lab"); !ok || cfg["type"] != "console" || cfg["enabled"] != false {
		t.Fatalf("连接器配置未正确保存: %v", cfg)
	}
	saved, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(saved), "# 保留注释") || !strings.Contains(string(saved), "# 尚未配置") {
		t.Fatalf("保存时丢失原配置注释: %s (%v)", saved, err)
	}
}
