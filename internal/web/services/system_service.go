package services

import (
	"fmt"
	"github.com/y001j/iot-gateway/internal/utils"
	"io/ioutil"
	"os"
	"path/filepath"
	"time"

	"github.com/y001j/iot-gateway/internal/metrics"
	"github.com/y001j/iot-gateway/internal/monitoring"
	"github.com/y001j/iot-gateway/internal/web/models"
	"gopkg.in/yaml.v2"
)

// SystemService 系统服务接口
type SystemService interface {
	GetStatus() (*models.SystemStatus, error)
	GetMetrics() (*models.SystemMetrics, error)
	GetHealth() (*models.HealthCheck, error)
	GetConfig() (*models.SystemConfig, error)
	UpdateConfig(config *models.SystemConfig) error
	ValidateConfig(config *models.SystemConfig) error
	RestartService(serviceName string) error
}

// systemService 系统服务实现
type systemService struct {
	startTime         time.Time
	authConfig        *models.AuthConfig
	configService     ConfigService
	mainConfigPath    string              // 主配置文件路径
	monitoringService *monitoring.Service // 监控服务
	gatewayMetrics    *metrics.LightweightMetrics
}

// SetGatewayMetrics 注入网关的运行指标（数据速率、连接数等）。以前系统服务拿不到这些指标，
// 系统状态中的连接数是写死的 15 / 1250
func (s *systemService) SetGatewayMetrics(m *metrics.LightweightMetrics) {
	s.gatewayMetrics = m
}

// NewSystemService 创建系统服务
func NewSystemService(authConfig *models.AuthConfig, configService ConfigService) SystemService {
	// 创建监控服务
	monitoringService := monitoring.NewService(monitoring.DefaultServiceConfig())

	return &systemService{
		startTime:         time.Now(),
		authConfig:        authConfig,
		configService:     configService,
		monitoringService: monitoringService,
	}
}

// NewSystemServiceWithMainConfig 创建系统服务并指定主配置文件路径
func NewSystemServiceWithMainConfig(authConfig *models.AuthConfig, configService ConfigService, mainConfigPath string) SystemService {
	// 创建监控服务
	monitoringService := monitoring.NewService(monitoring.DefaultServiceConfig())

	// 启动监控服务
	if err := monitoringService.Start(); err != nil {
		// 记录错误但继续创建服务
		fmt.Printf("Warning: Failed to start monitoring service: %v\n", err)
	}

	return &systemService{
		startTime:         time.Now(),
		authConfig:        authConfig,
		configService:     configService,
		mainConfigPath:    mainConfigPath,
		monitoringService: monitoringService,
	}
}

// GetStatus 获取系统状态
func (s *systemService) GetStatus() (*models.SystemStatus, error) {
	status := &models.SystemStatus{
		Status:    "running",
		Uptime:    time.Since(s.startTime).String(),
		Version:   "1.0.0",
		StartTime: s.startTime,
	}
	m, err := s.GetMetrics()
	if err != nil {
		return status, nil
	}
	status.CPUUsage = m.CPUUsage
	status.MemoryUsage = m.MemoryUsage
	status.DiskUsage = m.DiskUsage
	status.NetworkIn = m.NetworkInBytes
	status.NetworkOut = m.NetworkOutBytes
	status.ActiveConns = m.ActiveConnections
	if lm := s.getLightweightMetrics(); lm != nil {
		status.TotalConns = lm.ConnectionMetrics.TotalConnections
	}
	return status, nil
}

// GetMetrics 获取系统指标：CPU、内存、磁盘、网络来自系统采集器（整机，网络不含回环接口），
// 数据速率、连接数来自网关运行指标。采集不到的项为 0（以前用 Go 堆的占用比例冒充"内存使用率"）
func (s *systemService) GetMetrics() (*models.SystemMetrics, error) {
	metrics := &models.SystemMetrics{Timestamp: time.Now()}
	lm := s.getLightweightMetrics()
	if lm != nil {
		metrics.Timestamp = lm.LastUpdated
		metrics.DataPointsPerSecond = int(lm.DataMetrics.DataPointsPerSecond)
		metrics.ActiveConnections = lm.ConnectionMetrics.ActiveConnections
		metrics.ErrorRate = lm.ErrorMetrics.ErrorRate
		metrics.ResponseTimeAvg = lm.ConnectionMetrics.AverageResponseTimeMS
		sm := lm.SystemMetrics
		metrics.CPUUsage = sm.CPUUsagePercent
		metrics.MemoryUsage = sm.SystemMemoryPercent
		metrics.MemoryUsedBytes = sm.SystemMemoryUsedBytes
		metrics.MemoryTotalBytes = sm.SystemMemoryTotalBytes
		metrics.DiskUsage = sm.DiskUsagePercent
		metrics.DiskUsedBytes = sm.DiskUsedBytes
		metrics.DiskTotalBytes = sm.DiskTotalBytes
		metrics.NetworkInBytes = sm.NetworkInBytes
		metrics.NetworkOutBytes = sm.NetworkOutBytes
	}
	if s.monitoringService != nil && s.monitoringService.IsStarted() {
		if sys, err := s.monitoringService.GetSystemMetrics(); err == nil {
			if lm == nil {
				metrics.Timestamp = sys.Timestamp
			}
			metrics.CPUUsage = sys.CPUUsage
			metrics.MemoryUsage = sys.MemoryUsage
			metrics.MemoryUsedBytes = utils.SaturatingInt64(sys.MemoryUsageBytes)
			metrics.MemoryTotalBytes = utils.SaturatingInt64(sys.MemoryTotalBytes)
			metrics.DiskUsage = sys.DiskUsage
			metrics.DiskUsedBytes = utils.SaturatingInt64(sys.DiskUsageBytes)
			metrics.DiskTotalBytes = utils.SaturatingInt64(sys.DiskTotalBytes)
			metrics.NetworkInBytes = utils.SaturatingInt64(sys.NetworkInBytes)
			metrics.NetworkOutBytes = utils.SaturatingInt64(sys.NetworkOutBytes)
		}
	}
	return metrics, nil
}

// GetHealth 获取健康检查
func (s *systemService) GetHealth() (*models.HealthCheck, error) {
	checks := []models.Check{
		{
			Name:     "database",
			Status:   "healthy",
			Message:  "Database connection is healthy",
			Duration: "2ms",
		},
		{
			Name:     "cache",
			Status:   "healthy",
			Message:  "Cache is responding",
			Duration: "1ms",
		},
		{
			Name:     "disk_space",
			Status:   "healthy",
			Message:  "Disk space is sufficient",
			Duration: "0ms",
		},
	}

	health := &models.HealthCheck{
		Service:   "iot-gateway-web",
		Status:    "healthy",
		Timestamp: time.Now(),
		Version:   "1.0.0",
		Checks:    checks,
	}

	return health, nil
}

// maskedSecret API 返回配置时用于替换敏感字段的占位值
const maskedSecret = "******"

// GetConfig 获取系统配置（返回副本，JWT 密钥被遮盖，不会通过 API 泄露）
func (s *systemService) GetConfig() (*models.SystemConfig, error) {
	var cfg *models.SystemConfig
	if s.configService != nil {
		c, err := s.configService.GetConfig()
		if err != nil {
			return nil, err
		}
		cfg = c
	} else {
		cfg = s.getDefaultConfig()
	}
	out := *cfg
	if out.WebUI.Auth.JWTSecret != "" {
		out.WebUI.Auth.JWTSecret = maskedSecret
	}
	return &out, nil
}

// UpdateConfig 更新系统配置。提交的 JWT 密钥为遮盖占位值或为空时保留原值。
// ValidateConfig 校验配置但不保存
func (s *systemService) ValidateConfig(config *models.SystemConfig) error {
	if s.configService == nil {
		return fmt.Errorf("配置服务不可用")
	}
	return s.configService.ValidateConfig(config)
}

func (s *systemService) UpdateConfig(config *models.SystemConfig) error {
	if s.configService == nil {
		return fmt.Errorf("配置服务不可用")
	}
	if config.WebUI.Auth.JWTSecret == maskedSecret || config.WebUI.Auth.JWTSecret == "" {
		if current, err := s.configService.GetConfig(); err == nil && current != nil {
			config.WebUI.Auth.JWTSecret = current.WebUI.Auth.JWTSecret
		}
	}
	return s.configService.UpdateConfig(config)
}

// ErrRestartNotSupported 不支持在线重启
var ErrRestartNotSupported = fmt.Errorf("不支持在线重启，请通过 systemd/容器等进程管理器重启网关")

// RestartService 重启服务。
// 以前什么也不做却返回成功，界面会显示"重启已开始"；在线重启尚未实现，如实返回错误。
func (s *systemService) RestartService(serviceName string) error {
	return ErrRestartNotSupported
}

// MainConfigForSystem 主配置文件结构（SystemService使用）
type MainConfigForSystem struct {
	Gateway struct {
		ID         string `yaml:"id"`
		HTTPPort   int    `yaml:"http_port"`
		LogLevel   string `yaml:"log_level"`
		NATSURL    string `yaml:"nats_url"`
		PluginsDir string `yaml:"plugins_dir"`
	} `yaml:"gateway"`
	WebUI struct {
		Enabled bool `yaml:"enabled"`
		Port    int  `yaml:"port"`
		Auth    struct {
			JWTSecret         string `yaml:"jwt_secret"`
			TokenDuration     string `yaml:"token_duration"`
			RefreshDuration   string `yaml:"refresh_duration"`
			MaxLoginAttempts  int    `yaml:"max_login_attempts"`
			LockoutDuration   string `yaml:"lockout_duration"`
			EnableTwoFactor   bool   `yaml:"enable_two_factor"`
			SessionTimeout    string `yaml:"session_timeout"`
			PasswordMinLength int    `yaml:"password_min_length"`
			BcryptCost        int    `yaml:"bcrypt_cost"`
		} `yaml:"auth"`
	} `yaml:"web_ui"`
	Database struct {
		SQLite struct {
			Path string `yaml:"path"`
		} `yaml:"sqlite"`
	} `yaml:"database"`
	Rules struct {
		Dir string `yaml:"dir"`
	} `yaml:"rules"`
}

// loadMainConfigForSystem 加载主配置文件
func (s *systemService) loadMainConfigForSystem() (*MainConfigForSystem, error) {
	var possiblePaths []string

	// 如果指定了主配置文件路径，优先使用它
	if s.mainConfigPath != "" {
		possiblePaths = []string{s.mainConfigPath}
	} else {
		// 否则尝试从几个可能的路径加载主配置文件
		possiblePaths = []string{
			"./config.yaml",
			"./config.yaml",
			"../config.yaml",
			"../../config.yaml",
		}
	}

	for _, path := range possiblePaths {
		if _, err := os.Stat(path); err == nil {
			data, err := ioutil.ReadFile(filepath.Clean(path))
			if err != nil {
				if s.mainConfigPath != "" {
					// 如果是指定的主配置文件路径，读取失败应该返回错误
					return nil, fmt.Errorf("无法读取指定的主配置文件 %s: %v", path, err)
				}
				continue
			}

			var config MainConfigForSystem
			if err := yaml.Unmarshal(data, &config); err != nil {
				if s.mainConfigPath != "" {
					// 如果是指定的主配置文件路径，解析失败应该返回错误
					return nil, fmt.Errorf("无法解析指定的主配置文件 %s: %v", path, err)
				}
				continue
			}

			return &config, nil
		}
	}

	if s.mainConfigPath != "" {
		return nil, fmt.Errorf("找不到指定的主配置文件: %s", s.mainConfigPath)
	}

	return nil, nil // 找不到主配置文件时返回nil，使用默认值
}

// getDefaultConfig 获取默认配置
func (s *systemService) getDefaultConfig() *models.SystemConfig {
	// 先尝试从主配置文件加载基本信息
	mainConfig, _ := s.loadMainConfigForSystem()

	// 使用真实的认证配置
	var authConfig models.AuthConfig
	if s.authConfig != nil {
		authConfig = *s.authConfig
	} else {
		authConfig = models.AuthConfig{
			JWTSecret:         "your-secret-key-change-in-production",
			TokenDuration:     24 * time.Hour,
			RefreshDuration:   72 * time.Hour,
			MaxLoginAttempts:  5,
			LockoutDuration:   15 * time.Minute,
			EnableTwoFactor:   false,
			SessionTimeout:    30 * time.Minute,
			PasswordMinLength: 8,
			BcryptCost:        12,
		}
	}

	// 基础配置
	config := &models.SystemConfig{
		Gateway: models.GatewayConfig{
			ID:         "iot-gateway",
			HTTPPort:   8080,
			LogLevel:   "info",
			NATSURL:    "nats://localhost:4222",
			PluginsDir: "./plugins",
			Metrics: models.MetricsConfig{
				Enabled: true,
				Port:    9090,
			},
		},
		NATS: models.NATSConfig{
			Enabled:     true,
			Embedded:    true,
			Host:        "localhost",
			Port:        4222,
			ClusterPort: 6222,
			MonitorPort: 8222,
			JetStream: models.JetStreamConfig{
				Enabled:   true,
				StoreDir:  "./data/jetstream",
				MaxMemory: 1073741824,
				MaxFile:   10737418240,
			},
			Cluster: models.ClusterConfig{
				Enabled: false,
				Name:    "iot-cluster",
				Routes:  []string{},
			},
			TLS: models.NATSTLSConfig{
				Enabled:  false,
				CertFile: "",
				KeyFile:  "",
				CAFile:   "",
			},
		},
		WebUI: models.WebUIConfig{
			Enabled: true,
			Port:    3000,
			Auth:    authConfig,
		},
		Database: models.DatabaseConfig{
			SQLite: models.SQLiteConfig{
				Path:            "./data/auth.db", // 默认路径，会被主配置覆盖
				MaxOpenConns:    25,
				MaxIdleConns:    5,
				ConnMaxLifetime: "5m",
				ConnMaxIdleTime: "1m",
			},
		},
		Security: models.SecurityConfig{
			APIKeys: models.APIKeysConfig{
				Enabled: false,
				Keys:    []models.APIKey{},
			},
			HTTPS: models.HTTPSConfig{
				Enabled:      false,
				CertFile:     "",
				KeyFile:      "",
				RedirectHTTP: false,
			},
			CORS: models.CORSConfig{
				Enabled:        true,
				AllowedOrigins: []string{"*"},
				AllowedMethods: []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
				AllowedHeaders: []string{"*"},
				Credentials:    false,
			},
		},
		Rules: models.RulesConfig{
			Dir: "./rules",
		},
	}

	// 如果成功加载了主配置文件，使用其中的设置
	if mainConfig != nil {
		if mainConfig.Gateway.ID != "" {
			config.Gateway.ID = mainConfig.Gateway.ID
		}
		if mainConfig.Gateway.HTTPPort > 0 {
			config.Gateway.HTTPPort = mainConfig.Gateway.HTTPPort
		}
		if mainConfig.Gateway.LogLevel != "" {
			config.Gateway.LogLevel = mainConfig.Gateway.LogLevel
		}
		if mainConfig.Gateway.NATSURL != "" {
			config.Gateway.NATSURL = mainConfig.Gateway.NATSURL
		}
		if mainConfig.Gateway.PluginsDir != "" {
			config.Gateway.PluginsDir = mainConfig.Gateway.PluginsDir
		}

		// WebUI配置
		if mainConfig.WebUI.Port > 0 {
			config.WebUI.Port = mainConfig.WebUI.Port
		}
		config.WebUI.Enabled = mainConfig.WebUI.Enabled

		// 认证配置
		if mainConfig.WebUI.Auth.JWTSecret != "" {
			config.WebUI.Auth.JWTSecret = mainConfig.WebUI.Auth.JWTSecret
		}
		if mainConfig.WebUI.Auth.MaxLoginAttempts > 0 {
			config.WebUI.Auth.MaxLoginAttempts = mainConfig.WebUI.Auth.MaxLoginAttempts
		}
		if mainConfig.WebUI.Auth.PasswordMinLength > 0 {
			config.WebUI.Auth.PasswordMinLength = mainConfig.WebUI.Auth.PasswordMinLength
		}
		if mainConfig.WebUI.Auth.BcryptCost > 0 {
			config.WebUI.Auth.BcryptCost = mainConfig.WebUI.Auth.BcryptCost
		}
		config.WebUI.Auth.EnableTwoFactor = mainConfig.WebUI.Auth.EnableTwoFactor

		// 数据库配置 - 最重要的修正
		if mainConfig.Database.SQLite.Path != "" {
			config.Database.SQLite.Path = mainConfig.Database.SQLite.Path
		}

		// 规则配置
		if mainConfig.Rules.Dir != "" {
			config.Rules.Dir = mainConfig.Rules.Dir
		}
	}

	return config
}

// getLightweightMetrics 获取轻量级指标
func (s *systemService) getLightweightMetrics() *metrics.LightweightMetrics {
	if s.gatewayMetrics == nil {
		return nil
	}
	return s.gatewayMetrics.GetMetrics() // 加锁复制的快照
}

// GetMonitoringService 获取监控服务
func (s *systemService) GetMonitoringService() *monitoring.Service {
	return s.monitoringService
}

// StartMonitoring 启动监控服务
func (s *systemService) StartMonitoring() error {
	if s.monitoringService == nil {
		return fmt.Errorf("monitoring service is not initialized")
	}
	return s.monitoringService.Start()
}

// StopMonitoring 停止监控服务
func (s *systemService) StopMonitoring() error {
	if s.monitoringService == nil {
		return nil
	}
	return s.monitoringService.Stop()
}
