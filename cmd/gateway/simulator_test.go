package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/y001j/IoT_Gateway/v3/internal/plugin"
	"github.com/y001j/IoT_Gateway/v3/internal/simulator"
	"github.com/y001j/IoT_Gateway/v3/internal/testutil"
	"github.com/y001j/IoT_Gateway/v3/internal/web/api"
	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
	"github.com/y001j/IoT_Gateway/v3/internal/web/services"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == simulator.ChildFlag {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestSimulatorManagementUsesOwnedLocalProcesses(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("IOT_GATEWAY_DATA_DIR", dir)
	t.Setenv("IOT_GATEWAY_ADMIN_PASSWORD", "simulator-integration-123")
	_, nc := testutil.StartNATS(t)
	presets := simulator.Presets()
	listeners := make([]net.Listener, len(presets))
	ports := make([]int, len(presets))
	for i := range presets {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[i], ports[i] = listener, listener.Addr().(*net.TCPAddr).Port
		t.Cleanup(func() { _ = listener.Close() })
	}
	example, err := os.ReadFile("../../configs/examples/southbound-sim.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg := strings.NewReplacer("127.0.0.1:1884", fmt.Sprintf("127.0.0.1:%d", ports[1]),
		"127.0.0.1:18090", fmt.Sprintf("127.0.0.1:%d", ports[2]),
		"port: 1503", fmt.Sprintf("port: %d", ports[0]),
	).Replace(string(example))
	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(strings.NewReader(cfg)); err != nil {
		t.Fatal(err)
	}
	for i, preset := range presets {
		v.Set("gateway.simulator_ports."+preset.Protocol, ports[i])
	}
	m := plugin.NewManager(dir, nc, v)
	svc, err := services.NewServices(&services.ServiceConfig{
		DBPath: filepath.Join(dir, "auth.db"), PluginManager: m,
		Auth: &models.AuthConfig{TokenDuration: time.Hour, PasswordMinLength: 6, BcryptCost: 4},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	if err := svc.Auth.CreateUser(&models.User{Username: "operator", Password: "operator-test-pass", Email: "operator@example.test", Role: "operator", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	token := func(name, pass string) string {
		t.Helper()
		res, err := svc.Auth.Login(&models.LoginRequest{Username: name, Password: pass})
		if err != nil {
			t.Fatal(err)
		}
		return res.Token
	}
	admin := token("admin", "simulator-integration-123")
	operator := token("operator", "operator-test-pass")
	ctx, cancel := context.WithCancel(context.Background())
	if err := m.Start(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	stopped := false
	t.Cleanup(func() {
		cancel()
		if !stopped {
			_ = m.Stop(ctx)
		}
	})
	gin.SetMode(gin.TestMode)
	router := gin.New()
	api.SetupRoutes(router, svc, nil)
	request := func(method, path, auth, body string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/devices/simulators"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+auth)
		r.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		router.ServeHTTP(out, r)
		if out.Code != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, out.Code, want, out.Body)
		}
		return out.Body.Bytes()
	}
	request("GET", "", operator, "", http.StatusForbidden)
	request("POST", "/http/start", operator, "{}", http.StatusForbidden)
	request("POST", "/unknown/start", admin, "{}", http.StatusNotFound)
	body := request("POST", "/http/start", admin, "{}", http.StatusConflict)
	if !bytes.Contains(body, []byte("已被占用")) {
		t.Fatalf("expected bind conflict: %s", body)
	}
	request("POST", "/http/stop", admin, "", http.StatusOK)
	conn, err := net.DialTimeout("tcp", listeners[2].Addr().String(), time.Second)
	if err != nil {
		t.Fatal("stopping from the page must leave the external listener alone", err)
	}
	_ = conn.Close()

	for i, preset := range presets {
		_ = listeners[i].Close()
		body := request("POST", "/"+preset.Protocol+"/start", admin, `{"start_adapter":true}`, http.StatusOK)
		var out struct{ Data []plugin.SimulatorStatus }
		if err := json.Unmarshal(body, &out); err != nil || len(out.Data) != len(presets) || !out.Data[i].Running || !out.Data[i].AdapterOwned {
			t.Fatalf("incorrect simulator status: %s (%v)", body, err)
		}
	}
	testutil.WaitFor(t, 6*time.Second, func() bool {
		devices := m.DeviceInventory()
		if len(devices) != 4 {
			return false
		}
		for _, d := range devices {
			if !d.Simulated || d.Status != "reporting" {
				return false
			}
		}
		return true
	}, "模拟设备未全部开始采集")
	// 从插件页重新启动的实例已换代，模拟器停止时不能把它一并停止。
	if err := m.RestartPlugin("sim_http"); err != nil {
		t.Fatal(err)
	}
	request("POST", "/http/stop", admin, "", http.StatusOK)
	request("POST", "/mqtt/stop", admin, "", http.StatusOK)
	for _, s := range m.SimulatorStatuses() {
		if s.Protocol == "http" && (s.Running || !s.AdapterRunning) {
			t.Fatalf("independently restarted adapter must stay running: %+v", s)
		}
		if s.Protocol == "mqtt" && (s.Running || s.AdapterRunning) {
			t.Fatalf("owned adapter must stop with simulator: %+v", s)
		}
	}
	cancel()
	_ = m.Stop(ctx)
	stopped = true
	for _, port := range ports {
		ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatalf("simulator port %d was not released: %v", port, err)
		}
		_ = ln.Close()
	}
}
