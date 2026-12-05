package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
	"github.com/y001j/iot-gateway/internal/video"
	"github.com/y001j/iot-gateway/internal/web/services"
)

// VideoHandler 摄像头按需推流接口
type VideoHandler struct {
	*BaseHandler
}

// NewVideoHandler 创建视频处理器
func NewVideoHandler(svc *services.Services) *VideoHandler {
	return &VideoHandler{BaseHandler: NewBaseHandler(svc)}
}

func (h *VideoHandler) controller(c *gin.Context) video.Controller {
	if h.services != nil && h.services.Video != nil {
		return h.services.Video
	}
	h.ErrorResponse(c, http.StatusServiceUnavailable, "视频功能未启用 (video.enabled)")
	return nil
}

// ListCameras 列出摄像头和推流状态
func (h *VideoHandler) ListCameras(c *gin.Context) {
	ctl := h.controller(c)
	if ctl == nil {
		return
	}
	h.SuccessResponse(c, ctl.Cameras(c.Request.Context()))
}

type videoStartRequest struct {
	// DurationSeconds 省略或为 0 时使用默认时长
	DurationSeconds int64 `json:"duration_seconds"`
}

// StartStream 开始推流
func (h *VideoHandler) StartStream(c *gin.Context) {
	ctl := h.controller(c)
	if ctl == nil {
		return
	}
	var req videoStartRequest
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10))
	// 拒绝未知字段：时长字段名写错时不能静默使用默认值
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil && err != io.EOF {
		h.ErrorResponse(c, http.StatusBadRequest, "请求体格式错误: "+err.Error())
		return
	}
	// 先限制范围，避免换算成 Duration 时溢出
	if req.DurationSeconds < 0 || req.DurationSeconds > 7*24*3600 {
		h.ErrorResponse(c, http.StatusBadRequest, video.ErrDuration.Error())
		return
	}
	status, err := ctl.StartStream(c.Request.Context(), c.Param("name"), time.Duration(req.DurationSeconds)*time.Second)
	h.audit(c, "start", err)
	if err != nil {
		h.ErrorResponse(c, videoErrorStatus(err), err.Error())
		return
	}
	h.SuccessResponse(c, status)
}

// StopStream 停止推流
func (h *VideoHandler) StopStream(c *gin.Context) {
	ctl := h.controller(c)
	if ctl == nil {
		return
	}
	err := ctl.StopStream(c.Request.Context(), c.Param("name"))
	h.audit(c, "stop", err)
	if err != nil {
		h.ErrorResponse(c, videoErrorStatus(err), err.Error())
		return
	}
	h.SuccessResponse(c, gin.H{"name": c.Param("name"), "active": false})
}

// audit 打开摄像头涉及现场画面，每次操作都记录
func (h *VideoHandler) audit(c *gin.Context, action string, err error) {
	ev := log.Info()
	if err != nil {
		ev = log.Warn().Err(err)
	}
	ev.Str("audit", "video_stream").Str("action", action).Str("camera", c.Param("name")).
		Str("user_id", h.GetUserID(c)).Str("username", c.GetString("username")).
		Str("client_ip", c.ClientIP()).Msg("视频推流操作")
}

func videoErrorStatus(err error) int {
	switch {
	case errors.Is(err, video.ErrUnknownCamera):
		return http.StatusNotFound
	case errors.Is(err, video.ErrDuration):
		return http.StatusBadRequest
	case errors.Is(err, video.ErrTooMany):
		return http.StatusConflict
	case errors.Is(err, video.ErrUnavailable):
		return http.StatusServiceUnavailable
	default:
		return http.StatusBadGateway
	}
}
