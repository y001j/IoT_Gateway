package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/y001j/IoT_Gateway/v3/internal/plugin"
	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
	"github.com/y001j/IoT_Gateway/v3/internal/web/services"
)

// 外部模块通过 ExtraRoutes 追加的接口：挂在 /api/v1/ext 下，必须登录，可以按角色限制
func TestExtraRoutesRequireLoginAndRole(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("IOT_GATEWAY_DATA_DIR", t.TempDir())
	t.Setenv("IOT_GATEWAY_ADMIN_PASSWORD", "route-test-pass")
	svc, err := services.NewServices(&services.ServiceConfig{
		Auth: &models.AuthConfig{
			JWTSecret: "routes-test-secret-0123456789", TokenDuration: time.Hour,
			PasswordMinLength: 6, BcryptCost: 4,
		},
		PluginManager: plugin.NewManager(t.TempDir(), nil, viper.New()),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	SetupRoutes(r, svc, nil, RouteOptions{ExtraRoutes: func(router gin.IRouter, deps RouteDeps) {
		router.GET("/ping", func(c *gin.Context) { c.String(http.StatusOK, "pong") })
		router.POST("/change", deps.RequireRole("operator"), func(c *gin.Context) { c.String(http.StatusOK, "changed") })
	}})

	if code := call(r, "GET", "/api/v1/ext/ping", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("未登录应返回 401, got %d", code)
	}
	if code := call(r, "GET", "/ext/ping", tokenFor(t, svc, "viewer"), nil); code != http.StatusNotFound {
		t.Fatalf("扩展路由只应出现在 /api/v1/ext 下, got %d", code)
	}
	viewer, operator := tokenFor(t, svc, "viewer"), tokenFor(t, svc, "operator")
	if code := call(r, "GET", "/api/v1/ext/ping", viewer, nil); code != http.StatusOK {
		t.Fatalf("登录后应可访问, got %d", code)
	}
	if code := call(r, "POST", "/api/v1/ext/change", viewer, nil); code != http.StatusForbidden {
		t.Fatalf("viewer 不应通过 operator 限制, got %d", code)
	}
	if code := call(r, "POST", "/api/v1/ext/change", operator, nil); code != http.StatusOK {
		t.Fatalf("operator 应通过, got %d", code)
	}
}
