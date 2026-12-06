package core

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"
	"github.com/y001j/IoT_Gateway/internal/metrics"
	"github.com/y001j/IoT_Gateway/internal/plugin"
	"github.com/y001j/IoT_Gateway/internal/rules"
	"github.com/y001j/IoT_Gateway/internal/video"
	"github.com/y001j/IoT_Gateway/internal/web/api"
	"github.com/y001j/IoT_Gateway/internal/web/models"
	"github.com/y001j/IoT_Gateway/internal/web/services"
)

// WebService provides HTTP API and web interface
type WebService struct {
	server            *http.Server
	services          *services.Services
	config            *WebConfig
	ruleEngineService *rules.RuleEngineService
	natsConn          *nats.Conn
	opsHandler        http.Handler // 网关运维接口，同时由 Web 端口提供
	extraRoutes       func(gin.IRouter, api.RouteDeps)
}

type WebConfig struct {
	Enabled bool              `mapstructure:"enabled"`
	Port    int               `mapstructure:"port"`
	Host    string            `mapstructure:"host"`
	Auth    models.AuthConfig `mapstructure:"auth"`
	CORS    struct {
		AllowedOrigins []string `mapstructure:"allowed_origins"`
	} `mapstructure:"cors"`
}

// loadWebConfig 读取 web_ui 配置。没写的安全项使用默认值；
// 先填默认值再解析，显式写的 0 仍然生效（max_login_attempts: 0 表示不限制）
func loadWebConfig(v *viper.Viper) (WebConfig, error) {
	config := WebConfig{Auth: models.AuthConfig{MaxLoginAttempts: 5, PasswordMinLength: 6}}
	err := v.UnmarshalKey("web_ui", &config)
	return config, err
}

// NewWebService creates a new web service instance
func NewWebService(viper *viper.Viper, pluginMgr *plugin.Manager, ruleMgr rules.RuleManager, natsConn *nats.Conn, metrics *metrics.LightweightMetrics) (*WebService, error) {
	config, err := loadWebConfig(viper)
	if err != nil {
		return nil, fmt.Errorf("failed to parse web config: %w", err)
	}

	if !config.Enabled {
		log.Info().Msg("Web service is disabled")
		return &WebService{config: &config}, nil
	}

	// 确保数据目录存在
	dataDir := services.DataDir()
	// 数据目录包含用户库和 JWT 密钥，不允许其他用户列出
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return nil, fmt.Errorf("failed to create data directory: %w", err)
	}

	// 数据库路径
	dbPath := viper.GetString("database.sqlite.path")
	if dbPath == "" {
		dbPath = filepath.Join(dataDir, "auth.db")
	}

	// 创建服务
	svc, err := services.NewServices(&services.ServiceConfig{
		Auth:          &config.Auth,
		DBPath:        dbPath,
		PluginManager: pluginMgr,
		RuleManager:   ruleMgr,
		NATSConn:      natsConn,
		Metrics:       metrics,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create web services: %w", err)
	}

	// 创建地址
	port := config.Port
	if port == 0 {
		port = 8081
	}
	addr := net.JoinHostPort(config.Host, strconv.Itoa(port))

	return &WebService{
		services: svc,
		config:   &config,
		natsConn: natsConn,
		server: &http.Server{
			Addr:         addr,
			ReadTimeout:  30 * time.Second,
			WriteTimeout: 30 * time.Second,
		},
	}, nil
}

// SetOpsHandler 设置网关运维接口（/health、/metrics、/info、/storage），在 Start 之前调用
func (ws *WebService) SetOpsHandler(h http.Handler) {
	ws.opsHandler = h
}

// SetExtraRoutes 设置外部模块追加的接口，挂在 /api/v1/ext 下，在 Start 之前调用
func (ws *WebService) SetExtraRoutes(fn func(gin.IRouter, api.RouteDeps)) {
	ws.extraRoutes = fn
}

// SetHealthProvider 注入网关组件健康状态的来源
func (ws *WebService) SetHealthProvider(fn func() (string, []models.Check)) {
	if ws.services == nil {
		return
	}
	if s, ok := ws.services.System.(interface {
		SetHealthProvider(func() (string, []models.Check))
	}); ok {
		s.SetHealthProvider(fn)
	}
}

// SetVideoController 注入摄像头推流控制，在 Start 之前调用
func (ws *WebService) SetVideoController(c video.Controller) {
	if ws.services != nil {
		ws.services.Video = c
	}
}

// SetRuleEngineService 设置规则引擎服务的引用
func (ws *WebService) SetRuleEngineService(ruleEngineService *rules.RuleEngineService) {
	ws.ruleEngineService = ruleEngineService
}

func (ws *WebService) Name() string {
	return "WebService"
}

func (ws *WebService) Init(cfg any) error {
	// Configuration is already loaded in NewWebService
	return nil
}

func (ws *WebService) Start(ctx context.Context) error {
	if !ws.config.Enabled {
		log.Info().Msg("Web service is disabled, skipping start")
		return nil
	}

	// 如果有规则引擎服务，获取其规则管理器并更新服务
	if ws.ruleEngineService != nil {
		ruleManager := ws.ruleEngineService.GetRuleManager()
		if ruleManager != nil {
			ws.services.RuleManager = ruleManager
			// 重新创建规则服务以使用新的规则管理器
			if newRuleService, err := services.NewRuleService(ruleManager); err == nil {
				ws.services.Rule = newRuleService
				log.Info().Msg("Web服务规则管理器集成成功")
			} else {
				log.Error().Err(err).Msg("重新创建规则服务失败")
			}
		} else {
			log.Warn().Msg("规则引擎服务返回的规则管理器为nil")
		}
	} else {
		log.Info().Msg("规则引擎服务未启用，Web服务使用空规则服务")
	}

	// 启动服务（包括AlertIntegrationService）
	if err := ws.services.Start(); err != nil {
		log.Error().Err(err).Msg("启动Web服务失败")
		return err
	}

	// 现在设置路由，此时规则服务已更新
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.Recovery())
	api.SetupRoutes(router, ws.services, ws.natsConn, api.RouteOptions{AllowedOrigins: ws.config.CORS.AllowedOrigins, OpsHandler: ws.opsHandler, BuildVersion: BuildVersion, ExtraRoutes: ws.extraRoutes})

	// 设置路由到服务器
	ws.server.Handler = router

	listener, err := net.Listen("tcp", ws.server.Addr)
	if err != nil {
		_ = ws.services.Close()
		return fmt.Errorf("Web 服务监听失败: %w", err)
	}
	go func() {
		if err := ws.server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Error().Err(err).Str("addr", ws.server.Addr).Msg("Web server failed")
		}
	}()
	log.Info().Str("addr", listener.Addr().String()).Msg("Web 服务已就绪")

	return nil
}

func (ws *WebService) Stop(ctx context.Context) error {
	if !ws.config.Enabled || ws.server == nil {
		return nil
	}

	log.Info().Msg("Stopping web service")

	// 停止服务（包括AlertIntegrationService）
	if err := ws.services.Stop(); err != nil {
		log.Error().Err(err).Msg("停止Web服务失败")
	}

	// 创建带超时的上下文
	shutdownCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// 优雅关闭服务器
	if err := ws.server.Shutdown(shutdownCtx); err != nil {
		log.Error().Err(err).Msg("Web server shutdown failed")
		return err
	}

	// 关闭服务
	if ws.services != nil {
		_ = ws.services.Close()
	}

	log.Info().Msg("Web service stopped")
	return nil
}
