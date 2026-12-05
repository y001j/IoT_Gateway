package video

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

var (
	ErrUnknownCamera = errors.New("没有这个摄像头")
	ErrUnavailable   = errors.New("视频组件 (MediaMTX) 未运行")
	ErrTooMany       = errors.New("同时推流路数已达上限")
	ErrDuration      = errors.New("观看时长超出范围")
)

// Controller 供 Web 接口使用
type Controller interface {
	StartStream(ctx context.Context, camera string, duration time.Duration) (Status, error)
	StopStream(ctx context.Context, camera string) error
	Cameras(ctx context.Context) []Status
}

// Status 一路摄像头的状态。不包含任何地址和凭据
type Status struct {
	Name      string     `json:"name"`
	Active    bool       `json:"active"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// SourceReady 摄像头已连接。不代表云端已经收到
	SourceReady bool `json:"source_ready"`
	// Error 最近一段时间内 MediaMTX 报告的错误（已去除凭据）
	Error string `json:"error,omitempty"`
}

// session 一路进行中的推流。target 记录实际使用的账号和指纹（云端指令可以更换）
type session struct {
	expires time.Time
	target  Target
}

type pathError struct {
	message string
	at      time.Time
}

// errorTTL MediaMTX 失败后约 5 秒重试一次，超过这个时间没有新错误视为已恢复
const errorTTL = 15 * time.Second

var pathLineRe = regexp.MustCompile(`\b(ERR) \[path ([A-Za-z0-9_-]+)\] (.*)$`)

// Service 监管 MediaMTX 并管理推流会话。实现 core.Service。
// MediaMTX 缺失或异常只影响视频功能，不会使网关启动失败。
type Service struct {
	cfg     Config
	cameras map[string]Camera
	redact  redactor
	api     *apiClient

	// 测试中缩短
	minBackoff, maxBackoff, tick, statusEvery time.Duration

	// opMu 串行化对 MediaMTX 路径的增删，保证与 sessions 一致
	opMu sync.Mutex

	mu       sync.Mutex // 保护以下字段
	sessions map[string]session
	errors   map[string]pathError
	ready    bool
	problem  string
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// New 创建服务。cfg 需要来自 ConfigFromViper
func New(cfg Config) (*Service, error) {
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	api, err := newAPIClient(cfg.APIAddress)
	if err != nil {
		return nil, err
	}
	s := &Service{
		cfg: cfg, cameras: map[string]Camera{}, redact: newRedactor(cfg), api: api,
		minBackoff: time.Second, maxBackoff: time.Minute, tick: time.Second, statusEvery: statusEvery,
		sessions: map[string]session{}, errors: map[string]pathError{},
		problem: "尚未启动",
	}
	for _, cam := range cfg.Cameras {
		s.cameras[cam.Name] = cam
	}
	return s, nil
}

func (s *Service) Name() string { return "video" }

func (s *Service) Init(any) error { return nil }

func (s *Service) Start(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.problem = "正在启动"
	s.wg.Add(2)
	go s.supervise(ctx)
	go s.expireLoop(ctx)
	if s.cfg.Control.enabled() {
		s.wg.Add(1)
		go s.runControl(ctx)
	}
	return nil
}

// Stop 结束子进程和所有推流。可重复调用
func (s *Service) Stop(context.Context) error {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	s.wg.Wait()
	s.mu.Lock()
	s.sessions = map[string]session{}
	s.ready, s.problem = false, "已停止"
	s.mu.Unlock()
	return nil
}

// supervise 运行 MediaMTX，异常退出后退避重启
func (s *Service) supervise(ctx context.Context) {
	defer s.wg.Done()
	// Linux 上 Pdeathsig 绑定创建子进程的线程
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	backoff := s.minBackoff
	for ctx.Err() == nil {
		started := time.Now()
		err := s.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > s.maxBackoff {
			backoff = s.minBackoff
		}
		s.setState(false, fmt.Sprintf("MediaMTX 未运行: %v", err))
		log.Error().Err(err).Dur("retry_in", backoff).Msg("视频组件退出")
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, s.maxBackoff)
	}
}

func (s *Service) runOnce(ctx context.Context) error {
	configPath, err := writeConfig(s.cfg, s.api.password)
	if err != nil {
		return fmt.Errorf("写入配置失败: %w", err)
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	cmd, closeOutput, err := newCommand(runCtx, s.cfg.MediaMTXPath, configPath, s.handleOutput)
	if err != nil {
		return err
	}
	defer closeOutput()
	if err := cmd.Start(); err != nil {
		return err
	}
	s.wg.Add(1)
	ready := make(chan struct{})
	go func() {
		defer close(ready)
		defer s.wg.Done()
		s.awaitReady(runCtx)
	}()
	err = cmd.Wait()
	stop()
	<-ready
	if err == nil {
		err = errors.New("进程已退出")
	}
	return err
}

// awaitReady 等待管理接口可用（随机口令验证通过说明是本次启动的进程），然后恢复进行中的会话
func (s *Service) awaitReady(ctx context.Context) {
	for {
		err := s.api.ping(ctx)
		if err == nil {
			break
		}
		s.setState(false, fmt.Sprintf("等待 MediaMTX 接口 %s: %v", s.cfg.APIAddress, err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	s.setState(true, "")
	log.Info().Msg("视频组件已就绪")
	for name, target := range s.activeTargets() {
		if err := s.api.addPath(ctx, s.cameras[name], target); err != nil {
			log.Error().Err(err).Str("camera", name).Msg("恢复推流失败")
			s.removeSession(name)
		}
	}
}

func (s *Service) handleOutput(line string) {
	line = s.redact.clean(line)
	if m := pathLineRe.FindStringSubmatch(line); m != nil {
		s.mu.Lock()
		s.errors[m[2]] = pathError{message: m[3], at: time.Now()}
		s.mu.Unlock()
		log.Warn().Str("component", "mediamtx").Msg(line)
		return
	}
	level := log.Debug()
	// 接口错误由调用方处理（删除不存在的路径是正常情况）
	if strings.Contains(line, " ERR ") && !strings.Contains(line, " ERR [API] ") {
		level = log.Warn()
	}
	level.Str("component", "mediamtx").Msg(line)
}

// StartStream 开始推流，duration 为 0 时用默认时长。已在推流时只延长期限
func (s *Service) StartStream(ctx context.Context, camera string, duration time.Duration) (Status, error) {
	return s.start(ctx, camera, duration, s.cfg.Target)
}

// start 按指定的账号和指纹推流；与进行中的不同时重新建立转发
func (s *Service) start(ctx context.Context, camera string, duration time.Duration, target Target) (Status, error) {
	cam, ok := s.cameras[camera]
	if !ok {
		return Status{}, ErrUnknownCamera
	}
	if duration == 0 {
		duration = s.cfg.DefaultDuration
	}
	if duration < time.Second || duration > s.cfg.MaxDuration {
		return Status{}, fmt.Errorf("%w: 需要在 1s 到 %s 之间", ErrDuration, s.cfg.MaxDuration)
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.Lock()
	ready := s.ready
	current, active := s.sessions[camera]
	count := len(s.sessions)
	s.mu.Unlock()
	if !ready {
		return Status{}, ErrUnavailable
	}
	if !active || current.target != target {
		if !active && count >= s.cfg.MaxStreams {
			return Status{}, ErrTooMany
		}
		// 清除可能残留的同名路径（上次删除失败时）
		if err := s.api.deletePath(ctx, camera); err != nil {
			return Status{}, err
		}
		s.mu.Lock()
		delete(s.errors, camera)
		s.mu.Unlock()
		if err := s.api.addPath(ctx, cam, target); err != nil {
			s.removeSession(camera)
			// 请求超时等情况下路径可能已经添加
			cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = s.api.deletePath(cleanup, camera)
			return Status{}, err
		}
	}
	expires := time.Now().Add(duration)
	s.mu.Lock()
	s.sessions[camera] = session{expires: expires, target: target}
	s.mu.Unlock()
	return Status{Name: camera, Active: true, ExpiresAt: &expires}, nil
}

// StopStream 停止推流。没有在推流时直接返回成功
func (s *Service) StopStream(ctx context.Context, camera string) error {
	if _, ok := s.cameras[camera]; !ok {
		return ErrUnknownCamera
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.stopLocked(ctx, camera)
}

// stopLocked 调用方持有 opMu。删除失败时保留会话，由到期检查重试
func (s *Service) stopLocked(ctx context.Context, camera string) error {
	s.mu.Lock()
	current, active := s.sessions[camera]
	ready := s.ready
	s.mu.Unlock()
	if !active {
		return nil
	}
	// 进程不在运行时路径随之消失
	if ready {
		if err := s.api.deletePath(ctx, camera); err != nil {
			s.mu.Lock()
			s.sessions[camera] = session{expires: time.Now(), target: current.target}
			s.mu.Unlock()
			return err
		}
	}
	s.removeSession(camera)
	return nil
}

func (s *Service) expireLoop(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(s.tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.expire(ctx)
		}
	}
}

func (s *Service) expire(ctx context.Context) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	now := time.Now()
	s.mu.Lock()
	var due []string
	for name, sess := range s.sessions {
		if !now.Before(sess.expires) {
			due = append(due, name)
		}
	}
	s.mu.Unlock()
	for _, name := range due {
		if err := s.stopLocked(ctx, name); err != nil {
			log.Error().Err(err).Str("camera", name).Msg("到期停止推流失败，稍后重试")
		} else {
			log.Info().Str("camera", name).Msg("观看时长到期，已停止推流")
		}
	}
}

// Cameras 按配置顺序返回各摄像头状态
func (s *Service) Cameras(ctx context.Context) []Status {
	out := make([]Status, 0, len(s.cfg.Cameras))
	s.mu.Lock()
	ready := s.ready
	for _, cam := range s.cfg.Cameras {
		st := Status{Name: cam.Name}
		if sess, ok := s.sessions[cam.Name]; ok {
			expires := sess.expires
			st.Active, st.ExpiresAt = true, &expires
			if e, ok := s.errors[cam.Name]; ok && time.Since(e.at) < errorTTL {
				st.Error = e.message
			}
		}
		out = append(out, st)
	}
	s.mu.Unlock()
	for i := range out {
		if out[i].Active && ready {
			out[i].SourceReady = s.api.sourceReady(ctx, out[i].Name)
		}
	}
	return out
}

// Health 返回是否正常和说明。说明中只列摄像头名（/health 不需要登录）
func (s *Service) Health() (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		return false, "视频组件未运行"
	}
	var failing []string
	for _, cam := range s.cfg.Cameras {
		if _, active := s.sessions[cam.Name]; !active {
			continue
		}
		if e, ok := s.errors[cam.Name]; ok && time.Since(e.at) < errorTTL {
			failing = append(failing, cam.Name)
		}
	}
	if len(failing) > 0 {
		return false, fmt.Sprintf("推流异常: %v", failing)
	}
	return true, fmt.Sprintf("%d 路在推流", len(s.sessions))
}

// Problem 视频组件未就绪的原因（已就绪时为空），只用于日志和需要登录的接口
func (s *Service) Problem() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.problem
}

func (s *Service) setState(ready bool, problem string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ready, s.problem = ready, problem
}

func (s *Service) activeTargets() map[string]Target {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]Target, len(s.sessions))
	for name, sess := range s.sessions {
		out[name] = sess.target
	}
	return out
}

func (s *Service) removeSession(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, name)
	delete(s.errors, name)
}
