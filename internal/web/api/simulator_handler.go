package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/v3/internal/simulator"
)

func (h *ControlHandler) listSimulators(c *gin.Context) {
	if m := h.manager(c); m != nil {
		h.SuccessResponse(c, m.SimulatorStatuses())
	}
}

func (h *ControlHandler) startSimulator(c *gin.Context) {
	h.changeSimulator(c, true)
}

func (h *ControlHandler) stopSimulator(c *gin.Context) {
	h.changeSimulator(c, false)
}

func (h *ControlHandler) changeSimulator(c *gin.Context, start bool) {
	m := h.manager(c)
	if m == nil {
		return
	}
	preset, ok := simulator.FindPreset(c.Param("protocol"))
	if !ok {
		h.ErrorResponse(c, http.StatusNotFound, "未知模拟协议")
		return
	}
	var err error
	var opts struct {
		StartAdapter bool `json:"start_adapter"`
	}
	if start {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
		if bindErr := c.ShouldBindJSON(&opts); bindErr != nil {
			h.ErrorResponse(c, http.StatusBadRequest, "请求应包含是否启动采集实例")
			return
		}
		err = m.StartSimulator(c.Request.Context(), preset, opts.StartAdapter)
	} else {
		err = m.StopSimulator(preset)
	}
	ev := log.Info()
	if err != nil {
		ev = log.Warn().Err(err)
	}
	ev.Str("audit", "device_simulator").Str("user_id", h.GetUserID(c)).Str("protocol", preset.Protocol).
		Bool("start", start).Bool("start_adapter", opts.StartAdapter).Msg("设备模拟器操作")
	if err != nil {
		c.JSON(http.StatusConflict, APIResponse{Code: http.StatusConflict, Message: err.Error(), Data: m.SimulatorStatuses()})
		return
	}
	h.SuccessResponse(c, m.SimulatorStatuses())
}
