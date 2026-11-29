package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
	"github.com/y001j/iot-gateway/internal/plugin"
	"github.com/y001j/iot-gateway/internal/southbound"
	"github.com/y001j/iot-gateway/internal/web/services"
)

// controlWriteTimeout 一次写入的最长等待时间（包括等待采集释放总线）
const controlWriteTimeout = 10 * time.Second

// ControlProvider 设备写入（由 plugin.Manager 实现）
type ControlProvider interface {
	WritablePoints() []southbound.WritablePoint
	WritePoint(ctx context.Context, adapter, deviceID, key string, value interface{}) (string, error)
}

// ControlHandler 设备控制（写入）接口
type ControlHandler struct {
	*BaseHandler
}

// NewControlHandler 创建设备控制处理器
func NewControlHandler(svc *services.Services) *ControlHandler {
	return &ControlHandler{BaseHandler: NewBaseHandler(svc)}
}

func (h *ControlHandler) provider(c *gin.Context) ControlProvider {
	if h.services != nil && h.services.PluginManager != nil {
		if p, ok := h.services.PluginManager.(ControlProvider); ok {
			return p
		}
	}
	h.ErrorResponse(c, http.StatusServiceUnavailable, "插件管理器不可用")
	return nil
}

// GetWritablePoints 列出可写的数据点
func (h *ControlHandler) GetWritablePoints(c *gin.Context) {
	p := h.provider(c)
	if p == nil {
		return
	}
	points := p.WritablePoints()
	if points == nil {
		points = []southbound.WritablePoint{}
	}
	h.SuccessResponse(c, points)
}

// WriteRequest 写入请求
type WriteRequest struct {
	Adapter  string      `json:"adapter"`
	DeviceID string      `json:"device_id"`
	Key      string      `json:"key"`
	Value    interface{} `json:"value"`
}

// WritePoint 写入一个数据点。每次写入（成功或失败）都记录审计日志
func (h *ControlHandler) WritePoint(c *gin.Context) {
	p := h.provider(c)
	if p == nil {
		return
	}
	var req WriteRequest
	dec := json.NewDecoder(c.Request.Body)
	dec.UseNumber() // 64 位整数保持精确
	if err := dec.Decode(&req); err != nil {
		h.ErrorResponse(c, http.StatusBadRequest, "请求体格式错误: "+err.Error())
		return
	}
	if req.DeviceID == "" || req.Key == "" || req.Value == nil {
		h.ErrorResponse(c, http.StatusBadRequest, "必须提供 device_id、key 和 value")
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), controlWriteTimeout)
	defer cancel()
	start := time.Now()
	adapter, err := p.WritePoint(ctx, req.Adapter, req.DeviceID, req.Key, req.Value)

	username, _ := c.Get("username")
	ev := log.Info()
	if err != nil {
		ev = log.Warn().Err(err)
	}
	ev.Str("audit", "device_write").Str("user_id", h.GetUserID(c)).Interface("username", username).
		Str("client_ip", c.ClientIP()).Str("adapter", adapter).Str("device_id", req.DeviceID).Str("key", req.Key).
		Interface("value", req.Value).Dur("took", time.Since(start)).Msg("设备写入")

	if err != nil {
		h.ErrorResponse(c, writeErrorStatus(err), err.Error())
		return
	}
	h.SuccessResponse(c, gin.H{"adapter": adapter, "device_id": req.DeviceID, "key": req.Key, "value": req.Value})
}

func writeErrorStatus(err error) int {
	switch {
	case errors.Is(err, southbound.ErrPointNotWritable):
		return http.StatusNotFound
	case errors.Is(err, southbound.ErrInvalidValue), errors.Is(err, plugin.ErrAmbiguousPoint):
		return http.StatusBadRequest
	case errors.Is(err, southbound.ErrNotConnected):
		return http.StatusServiceUnavailable
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	default:
		return http.StatusBadGateway // 设备返回错误或无响应
	}
}
