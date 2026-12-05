package telemetry

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// Service 定期上报。任何失败都只记调试日志，不影响网关
type Service struct {
	cfg     Config
	dataDir string
	// snapshot 返回当前的部署概况
	snapshot func() Deployment

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// New 创建服务。调用方应在 cfg 启用且有接收地址时才注册
func New(cfg Config, dataDir string, snapshot func() Deployment) *Service {
	return &Service{cfg: cfg, dataDir: dataDir, snapshot: snapshot}
}

func (s *Service) Name() string { return "telemetry" }

func (s *Service) Init(any) error { return nil }

// Start 启动后台上报。首次上报在 InitialDelay 之后
func (s *Service) Start(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return nil
	}
	// 用 log.Log() 使提示不受日志级别影响：使用者必须能看到
	log.Log().Str("endpoint", s.cfg.Endpoint).Str("first_report_after", s.cfg.InitialDelay.String()).
		Msg("安装统计已开启：定期上报硬件和部署概况（不含配置内容和测点数据），说明见 docs/telemetry.md。" +
			"关闭方法：配置 telemetry.enabled: false 或设置环境变量 IOT_GATEWAY_TELEMETRY=off")
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel, s.done = cancel, make(chan struct{})
	go s.run(ctx, s.done)
	return nil
}

// Stop 可重复调用
func (s *Service) Stop(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
		<-s.done
		s.cancel = nil
	}
	return nil
}

func (s *Service) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	wait := s.cfg.InitialDelay
	for {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if err := s.reportOnce(ctx); err != nil && ctx.Err() == nil {
			log.Debug().Err(err).Msg("安装统计上报失败")
		}
		// 错开各网关的上报时间
		wait = s.cfg.Interval + rand.N(s.cfg.Interval/10+1) // #nosec G404 -- 只用于错开时间
		if wait < minInterval && s.cfg.Interval >= minInterval {
			wait = minInterval
		}
	}
}

func (s *Service) reportOnce(ctx context.Context) error {
	// 身份在首次真正上报时才生成：关闭统计的网关不会留下任何文件
	id, err := LoadIdentity(s.dataDir)
	if err != nil {
		return err
	}
	client, err := newClient(s.cfg)
	if err != nil {
		return err
	}
	return send(ctx, client, s.cfg.Endpoint, id, NewReport(id, CollectHardware(s.dataDir), s.snapshot()))
}
