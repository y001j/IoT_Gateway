package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
	"github.com/y001j/IoT_Gateway/v3/internal/web/services"
)

// AdapterMonitoringHandler 适配器监控API处理器
type AdapterMonitoringHandler struct {
	monitoringService *services.AdapterMonitoringService
}

// NewAdapterMonitoringHandler 创建适配器监控API处理器
func NewAdapterMonitoringHandler(monitoringService *services.AdapterMonitoringService) *AdapterMonitoringHandler {
	return &AdapterMonitoringHandler{
		monitoringService: monitoringService,
	}
}

// GetAdapterStatus 获取适配器状态列表
// @Summary 获取适配器状态列表
// @Description 获取所有适配器和连接器的状态信息，包括健康状态、指标和概览
// @Tags 适配器监控
// @Accept json
// @Produce json
// @Success 200 {object} models.AdapterStatusListResponse
// @Failure 500 {object} models.BaseResponse
// @Router /api/monitoring/adapters/status [get]
func (h *AdapterMonitoringHandler) GetAdapterStatus(c *gin.Context) {
	adapters, sinks, overview, err := h.monitoringService.GetAdapterStatus()
	if err != nil {
		log.Error().Err(err).Msg("获取适配器状态失败")
		c.JSON(http.StatusInternalServerError, models.BaseResponse{
			Code:    500,
			Message: "获取适配器状态失败",
			Error:   err.Error(),
		})
		return
	}

	response := models.AdapterStatusListResponse{
		BaseResponse: models.BaseResponse{
			Code:    200,
			Message: "获取适配器状态成功",
		},
	}
	response.Data.Adapters = adapters
	response.Data.Sinks = sinks
	response.Data.Overview = overview

	c.JSON(http.StatusOK, response)
}

// GetDataFlowMetrics 获取数据流指标
// @Summary 获取数据流指标
// @Description 获取指定时间范围内的数据流指标，包括吞吐量、延迟等信息
// @Tags 适配器监控
// @Accept json
// @Produce json
// @Param time_range query string false "时间范围" default("1h")
// @Param limit query int false "限制数量" default(100)
// @Success 200 {object} models.DataFlowMetricsResponse
// @Failure 400 {object} models.BaseResponse
// @Failure 503 {object} models.BaseResponse
// @Router /api/monitoring/adapters/data-flow [get]
func (h *AdapterMonitoringHandler) GetDataFlowMetrics(c *gin.Context) {
	// 获取查询参数
	timeRange := c.DefaultQuery("time_range", "1h")
	limitStr := c.DefaultQuery("limit", "100")

	limit, err := strconv.Atoi(limitStr)
	if err != nil || limit <= 0 {
		c.JSON(http.StatusBadRequest, models.BaseResponse{Code: 400, Message: "limit 必须为正整数"})
		return
	}
	if window, err := time.ParseDuration(timeRange); err != nil || window <= 0 {
		c.JSON(http.StatusBadRequest, models.BaseResponse{Code: 400, Message: "time_range 必须为正时长，例如 1m"})
		return
	}

	// 获取数据流指标
	metrics, err := h.monitoringService.GetDataFlowMetrics(timeRange)
	if err != nil {
		log.Error().Err(err).Msg("获取数据流指标失败")
		c.JSON(http.StatusServiceUnavailable, models.BaseResponse{
			Code:    503,
			Message: "获取数据流指标失败",
			Error:   err.Error(),
		})
		return
	}

	seriesCount := len(metrics)
	// 限制返回数量
	if len(metrics) > limit {
		metrics = metrics[:limit]
	}

	response := models.DataFlowMetricsResponse{
		BaseResponse: models.BaseResponse{
			Code:    200,
			Message: "获取数据流指标成功",
		},
	}
	response.Data.Metrics = metrics
	response.Data.TimeRange = timeRange
	response.Data.Granularity = "realtime"
	response.Data.TotalPoints = len(metrics)
	response.Data.TotalSeries = seriesCount

	c.JSON(http.StatusOK, response)
}

// GetAdapterDiagnostics 获取适配器诊断信息
// @Summary 获取适配器诊断信息
// @Description 按实例的实际状态检查配置、运行状态、健康状态、数据活动和错误记录
// @Tags 适配器监控
// @Accept json
// @Produce json
// @Param name path string true "适配器名称"
// @Success 200 {object} models.AdapterDiagnosticsResponse
// @Failure 400 {object} models.BaseResponse
// @Failure 404 {object} models.BaseResponse
// @Failure 500 {object} models.BaseResponse
// @Router /api/monitoring/adapters/{name}/diagnostics [get]
func (h *AdapterMonitoringHandler) GetAdapterDiagnostics(c *gin.Context) {
	adapterName := c.Param("name")
	if adapterName == "" {
		c.JSON(http.StatusBadRequest, models.BaseResponse{
			Code:    400,
			Message: "适配器名称不能为空",
		})
		return
	}

	diagnostics, found := h.monitoringService.Diagnose(adapterName)
	if !found {
		c.JSON(http.StatusNotFound, models.BaseResponse{Code: http.StatusNotFound, Message: fmt.Sprintf("实例 %s 不存在", adapterName)})
		return
	}

	response := models.AdapterDiagnosticsResponse{
		BaseResponse: models.BaseResponse{
			Code:    200,
			Message: "获取适配器诊断信息成功",
		},
		Data: diagnostics,
	}

	c.JSON(http.StatusOK, response)
}

// RestartAdapter 重启适配器
// @Summary 重启适配器
// @Description 重启指定的适配器
// @Tags 适配器监控
// @Accept json
// @Produce json
// @Param name path string true "适配器名称"
// @Success 200 {object} models.BaseResponse
// @Failure 400 {object} models.BaseResponse
// @Failure 404 {object} models.BaseResponse
// @Failure 500 {object} models.BaseResponse
// @Router /api/monitoring/adapters/{name}/restart [post]
func (h *AdapterMonitoringHandler) RestartAdapter(c *gin.Context) {
	adapterName := c.Param("name")
	if adapterName == "" {
		c.JSON(http.StatusBadRequest, models.BaseResponse{
			Code:    400,
			Message: "适配器名称不能为空",
		})
		return
	}

	// 以前这里只记录日志就返回成功，适配器并没有重启
	log.Info().Str("adapter", adapterName).Msg("请求重启适配器")
	if err := h.monitoringService.RestartAdapter(adapterName); err != nil {
		code := http.StatusInternalServerError
		if strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "不存在") {
			code = http.StatusNotFound
		}
		c.JSON(code, models.BaseResponse{Code: code, Message: fmt.Sprintf("重启适配器 %s 失败: %v", adapterName, err)})
		return
	}

	c.JSON(http.StatusOK, models.BaseResponse{
		Code:    200,
		Message: fmt.Sprintf("适配器 %s 已重启", adapterName),
	})
}
