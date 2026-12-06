package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/y001j/IoT_Gateway/v3/internal/plugin"
	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
	"github.com/y001j/IoT_Gateway/v3/internal/web/services"
	"github.com/y001j/IoT_Gateway/v3/pkg/southbound"
)

// 插件管理器必须实现 ControlProvider，否则控制接口不可用
var _ ControlProvider = (*plugin.Manager)(nil)

type fakeControl struct {
	*plugin.Manager
	last  WriteRequest
	value interface{}
	err   error
}

func (f *fakeControl) WritablePoints() []southbound.WritablePoint {
	return []southbound.WritablePoint{{Adapter: "plc", DeviceID: "pump", Key: "on", DataType: "bool"}}
}

func (f *fakeControl) WritePoint(_ context.Context, adapter, deviceID, key string, value interface{}) (string, error) {
	f.last = WriteRequest{Adapter: adapter, DeviceID: deviceID, Key: key}
	f.value = value
	return "plc", f.err
}

func TestControlAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("IOT_GATEWAY_DATA_DIR", t.TempDir())
	t.Setenv("IOT_GATEWAY_ADMIN_PASSWORD", "route-test-pass")
	fc := &fakeControl{Manager: plugin.NewManager(t.TempDir(), nil, viper.New())}
	svc, err := services.NewServices(&services.ServiceConfig{
		Auth:          &models.AuthConfig{JWTSecret: "control-test-secret-0123456789", TokenDuration: time.Hour, PasswordMinLength: 6, BcryptCost: 4},
		PluginManager: fc,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	SetupRoutes(r, svc, nil)
	viewer := tokenFor(t, svc, "viewer")
	operator := tokenFor(t, svc, "operator")

	w := do(t, r, "GET", "/api/v1/control/points", viewer, "")
	if w.Code != http.StatusOK {
		t.Fatalf("查看可写数据点: %d %s", w.Code, w.Body)
	}
	var resp struct {
		Data []southbound.WritablePoint `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp.Data) != 1 || resp.Data[0].Key != "on" {
		t.Fatalf("可写数据点: %s", w.Body)
	}

	body := `{"device_id":"pump","key":"on","value":true}`
	if w := do(t, r, "POST", "/api/v1/control/write", viewer, body); w.Code != http.StatusForbidden {
		t.Fatalf("viewer 不能写入: %d", w.Code)
	}
	if w := do(t, r, "POST", "/api/v1/control/write", "", body); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录不能写入: %d", w.Code)
	}
	if w := do(t, r, "POST", "/api/v1/control/write", operator, body); w.Code != http.StatusOK || fc.value != true {
		t.Fatalf("operator 写入: %d %s", w.Code, w.Body)
	}
	if w := do(t, r, "POST", "/api/v1/control/write", operator, `{"device_id":"d","key":"k","value":9007199254740993}`); w.Code != http.StatusOK {
		t.Fatal(w.Body)
	}
	if n, ok := fc.value.(json.Number); !ok || n.String() != "9007199254740993" {
		t.Fatalf("数值应以 json.Number 传给适配器，保持精确: %T %v", fc.value, fc.value)
	}
	for _, bad := range []string{`{"key":"on","value":1}`, `{"device_id":"pump","key":"on"}`, `not json`} {
		if w := do(t, r, "POST", "/api/v1/control/write", operator, bad); w.Code != http.StatusBadRequest {
			t.Fatalf("%s 应返回 400: %d", bad, w.Code)
		}
	}
	for err, code := range map[error]int{
		fmt.Errorf("%w: x", southbound.ErrPointNotWritable): http.StatusNotFound,
		fmt.Errorf("%w: x", southbound.ErrInvalidValue):     http.StatusBadRequest,
		plugin.ErrAmbiguousPoint:                            http.StatusBadRequest,
		southbound.ErrNotConnected:                          http.StatusServiceUnavailable,
		context.DeadlineExceeded:                            http.StatusGatewayTimeout,
		fmt.Errorf("modbus: exception '3'"):                 http.StatusBadGateway,
	} {
		fc.err = err
		if w := do(t, r, "POST", "/api/v1/control/write", operator, body); w.Code != code {
			t.Errorf("%v 应返回 %d, got %d", err, code, w.Code)
		}
	}
}
