package api

import (
	"net/http"
	"regexp"
	"runtime"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/v3/internal/plugin"
	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
	"github.com/y001j/IoT_Gateway/v3/pkg/southbound"
)

func restrictControlAccount(c *gin.Context) {
	if c.GetString("role") == southbound.ControlAccountRole {
		switch c.FullPath() {
		case "/api/v1/control/write", "/api/v1/control/records", "/api/v1/auth/logout", "/api/v1/auth/password", "/api/v1/auth/profile":
		default:
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "平台控制账号只能访问控制和账号自身接口"})
			return
		}
	}
	c.Next()
}

var controllerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{2,63}$`)

func (h *SystemHandler) createControlAccount(c *gin.Context) {
	var req struct {
		Username string `json:"username" binding:"required"`
		Password string `json:"password" binding:"required"`
		Email    string `json:"email" binding:"required,email,max=254"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if err := c.ShouldBindJSON(&req); err != nil || !controllerName.MatchString(req.Username) ||
		len(req.Password) < 12 || len(req.Password) > 72 {
		h.ErrorResponse(c, http.StatusBadRequest, "请填写有效账号名、邮箱和 12–72 字节密码")
		return
	}
	user := &models.User{Username: req.Username, Password: req.Password, Email: req.Email,
		Role: southbound.ControlAccountRole, Status: "active"}
	if err := h.services.Auth.CreateUser(user); err != nil {
		log.Warn().Err(err).Msg("创建平台控制账号失败")
		h.ErrorResponse(c, http.StatusConflict, "无法创建控制账号，请检查用户名或邮箱是否已存在")
		return
	}
	h.SuccessResponseWithCode(c, http.StatusCreated, gin.H{"id": user.ID, "username": user.Username, "role": user.Role})
}

func (h *SystemHandler) deleteControlAccount(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		h.ErrorResponse(c, http.StatusBadRequest, "账号 ID 无效")
		return
	}
	if err := h.services.Auth.DeleteControlAccount(id); err != nil {
		h.ErrorResponse(c, http.StatusNotFound, "无法撤销该平台控制账号")
		return
	}
	c.Status(http.StatusNoContent)
}

// downloadDiagnostics 仅导出白名单字段，避免错误文本、配置和日志中的凭据被导出。
func (h *SystemHandler) downloadDiagnostics(c *gin.Context) {
	m, ok := h.services.PluginManager.(*plugin.Manager)
	if !ok {
		h.ErrorResponse(c, http.StatusServiceUnavailable, "诊断服务不可用")
		return
	}
	components := make(map[string]string)
	if health, err := h.systemService.GetHealth(); err == nil && health != nil {
		for _, check := range health.Checks {
			components[check.Name] = check.Status
		}
	}
	points := m.GetPipelineStats()
	adapters := make([]gin.H, 0)
	for _, instance := range m.InstanceStatuses() {
		if instance.Kind != string(plugin.TypeAdapter) {
			continue
		}
		entry := gin.H{"name": instance.Name, "running": instance.Running, "enabled": instance.Enabled}
		if adapter, found := m.GetAdapter(instance.Name); found {
			if metrics, err := plugin.ReadInstanceMetrics(adapter); err == nil {
				if stats, ok := metrics.(southbound.AdapterMetrics); ok {
					entry["collected"] = stats.DataPointsCollected
					entry["errors"] = stats.ErrorsCount
					entry["last_point"] = stats.LastDataPointTime
				}
			}
		}
		adapters = append(adapters, entry)
	}
	queues := make([]gin.H, 0)
	for _, sink := range m.GetBufferStats() {
		queues = append(queues, gin.H{"name": sink.Name, "state": sink.State,
			"pending": sink.Pending, "lost": sink.Lost, "failed_batches": sink.Failed})
	}
	c.Header("Content-Disposition", `attachment; filename="maien-diagnostics.json"`)
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"generated_at": time.Now().UTC(), "version": h.buildVersion, "architecture": runtime.GOARCH,
		"health": components, "pipeline": points, "adapters": adapters, "storage_queues": queues})
}
