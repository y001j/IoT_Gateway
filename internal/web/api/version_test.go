package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/y001j/IoT_Gateway/v3/internal/web/services"
)

// 系统状态和健康检查报告构建版本，以前固定为 1.0.0
func TestSystemEndpointsReportBuildVersion(t *testing.T) {
	t.Setenv("IOT_GATEWAY_DATA_DIR", t.TempDir())
	h := NewSystemHandler(services.NewSystemService(nil, nil))
	h.buildVersion = "9.8.7"
	gin.SetMode(gin.TestMode)
	for name, fn := range map[string]gin.HandlerFunc{"status": h.GetStatus, "health": h.GetHealth} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		fn(c)
		if !strings.Contains(w.Body.String(), `"version":"9.8.7"`) {
			t.Errorf("%s: %s", name, w.Body.String())
		}
	}
}
