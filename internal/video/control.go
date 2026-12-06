package video

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/internal/config"
)

// Control 接收云平台的观看指令并上报摄像头状态（配置段 video.control，不配置时只能本地操作）。
//
// 指令只能让已配置的摄像头开始推流：推流地址来自 target.url，时长受 max_duration 限制。
type Control struct {
	// Broker 形如 ssl://host:8883；只有回环地址允许 tcp://
	Broker   string `mapstructure:"broker"`
	ClientID string `mapstructure:"client_id"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	// TopicPrefix 形如 v1/租户/网关
	TopicPrefix string `mapstructure:"topic_prefix"`
	TLS         struct {
		CACert string `mapstructure:"ca_cert"`
	} `mapstructure:"tls"`
}

func (c *Control) enabled() bool { return c.Broker != "" }

func (c *Control) normalize() error {
	if !c.enabled() {
		return nil
	}
	u, err := url.Parse(c.Broker)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("control.broker 必须形如 ssl://host:8883")
	}
	switch u.Scheme {
	case "ssl", "tls":
	case "tcp":
		// 指令里带推流口令，不能明文经过网络
		if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("control.broker 必须使用 ssl://（只有回环地址允许 tcp://）")
		}
		if c.TLS.CACert != "" {
			return fmt.Errorf("control.tls 需要 ssl:// 的 broker")
		}
	default:
		return fmt.Errorf("control.broker 必须形如 ssl://host:8883")
	}
	if c.ClientID == "" {
		return fmt.Errorf("control.client_id 不能为空（不能与 MQTT 连接器相同）")
	}
	c.TopicPrefix = strings.TrimRight(c.TopicPrefix, "/")
	if c.TopicPrefix == "" || strings.ContainsAny(c.TopicPrefix, "+#") {
		return fmt.Errorf("control.topic_prefix 必须形如 v1/租户/网关")
	}
	return nil
}

// command 云端下发的指令
type command struct {
	Action          string `json:"action"`
	Camera          string `json:"camera"`
	DurationSeconds int64  `json:"duration_seconds"`
	Publish         struct {
		Username string `json:"username"`
		Password string `json:"password"`
	} `json:"publish"`
	Fingerprint string `json:"fingerprint"`
}

const (
	maxCommandBytes = 4 << 10
	statusEvery     = 30 * time.Second
)

// runControl 连接云端，处理指令并上报状态，直到 ctx 取消
func (s *Service) runControl(ctx context.Context) {
	defer s.wg.Done()
	c := s.cfg.Control
	tlsConfig, err := (&config.TLSConfig{CACert: c.TLS.CACert}).Build()
	if err != nil {
		log.Error().Err(err).Msg("视频指令通道未启动")
		return
	}

	// paho 的回调中不能做耗时操作，指令交给本协程处理
	commands := make(chan []byte, 8)
	connected := make(chan struct{}, 1)
	opts := mqtt.NewClientOptions().
		AddBroker(c.Broker).
		SetClientID(c.ClientID).
		SetUsername(c.Username).
		SetPassword(c.Password).
		SetCleanSession(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(5 * time.Second).
		SetMaxReconnectInterval(time.Minute).
		SetAutoReconnect(true)
	if tlsConfig != nil {
		opts.SetTLSConfig(tlsConfig)
	}
	opts.SetOnConnectHandler(func(client mqtt.Client) {
		// QoS 0：离线期间的指令不补发，过期的观看请求没有意义
		token := client.Subscribe(c.TopicPrefix+"/cmd/video", 0, func(_ mqtt.Client, m mqtt.Message) {
			if m.Retained() || len(m.Payload()) > maxCommandBytes {
				return
			}
			select {
			case commands <- m.Payload():
			default:
				log.Warn().Msg("视频指令过多，已丢弃")
			}
		})
		go func() {
			if token.Wait() && token.Error() != nil {
				log.Error().Err(token.Error()).Msg("订阅视频指令失败")
				return
			}
			log.Info().Msg("视频指令通道已连接")
			select {
			case connected <- struct{}{}:
			default:
			}
		}()
	})
	client := mqtt.NewClient(opts)
	client.Connect()
	defer client.Disconnect(250)

	publishStatus := func() {
		if !client.IsConnectionOpen() {
			return
		}
		type camera struct {
			Name   string `json:"name"`
			Active bool   `json:"active"`
			Error  string `json:"error,omitempty"`
		}
		var cameras []camera
		for _, st := range s.Cameras(ctx) {
			cameras = append(cameras, camera{st.Name, st.Active, st.Error})
		}
		data, err := json.Marshal(map[string]any{"cameras": cameras})
		if err == nil {
			client.Publish(c.TopicPrefix+"/status/video", 0, false, data)
		}
	}

	ticker := time.NewTicker(min(statusEvery, s.statusEvery))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-connected:
		case <-ticker.C:
		case payload := <-commands:
			s.handleCommand(ctx, payload)
		}
		publishStatus()
	}
}

func (s *Service) handleCommand(ctx context.Context, payload []byte) {
	var cmd command
	if err := json.Unmarshal(payload, &cmd); err != nil || cmd.Action != "start" {
		log.Warn().Msg("忽略无法识别的视频指令")
		return
	}
	// 超过上限的时长截到上限；先比较秒数，避免换算溢出
	duration := s.cfg.MaxDuration
	if cmd.DurationSeconds >= 0 && cmd.DurationSeconds < int64(duration/time.Second) {
		duration = time.Duration(cmd.DurationSeconds) * time.Second
	}
	target := s.cfg.Target
	if cmd.Publish.Password != "" {
		target.Username, target.Password = cmd.Publish.Username, cmd.Publish.Password
	}
	// 本地配置的指纹优先
	if target.Fingerprint == "" && cmd.Fingerprint != "" {
		fp, err := normalizeFingerprint(cmd.Fingerprint)
		if err != nil {
			log.Warn().Msg("视频指令中的证书指纹格式错误")
			return
		}
		target.Fingerprint = fp
	}

	_, err := s.start(ctx, cmd.Camera, duration, target)
	ev := log.Info()
	if err != nil {
		ev = log.Warn().Err(err)
	}
	ev.Str("audit", "video_stream").Str("source", "cloud").Str("action", cmd.Action).
		Str("camera", cmd.Camera).Msg("视频推流操作")
}
