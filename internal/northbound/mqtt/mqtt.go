package mqtt

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/rs/zerolog/log"
	"github.com/y001j/iot-gateway/internal/config"
	"github.com/y001j/iot-gateway/internal/model"
	"github.com/y001j/iot-gateway/internal/northbound"
)

func init() {
	// 注册连接器工厂
	northbound.Register("mqtt", func() northbound.Sink {
		return NewMQTTSink()
	})
}

// NewMQTTSink 创建一个新的MQTT连接器
func NewMQTTSink() *MQTTSink {
	return &MQTTSink{
		BaseSink: northbound.NewBaseSink("mqtt"),
		stopCh:   make(chan struct{}),
	}
}

// MQTTSink 是一个MQTT连接器，用于发布数据到MQTT服务器
type MQTTSink struct {
	startTimeout time.Duration // 启动时等待连接的时间（默认 10s，测试可调整）
	tlsAddr      string        // TLS 连接的 host:port，用于诊断握手失败
	tlsConfig    *tls.Config
	*northbound.BaseSink
	client   mqtt.Client
	topicTpl string
	qos      byte
	retained bool
	pointCh  chan model.Point
	stopCh   chan struct{}
	stopOnce sync.Once
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	mu       sync.Mutex
}

// MQTTConfig 是MQTT连接器的特定参数配置
type MQTTConfig struct {
	Broker   string `json:"broker"`
	ClientID string `json:"client_id"`
	Username string `json:"username"`
	Password string `json:"password"`
	TopicTpl string `json:"topic_tpl"`
	QoS      byte   `json:"qos"`
	Retained bool   `json:"retained"`
	// TLS 证书配置，broker 需使用 ssl:// 等加密协议；公共 CA 签发的服务器证书不需要配置
	TLS *config.TLSConfig `json:"tls,omitempty"`
}

// StandardConfig 是标准配置格式
type StandardConfig struct {
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	BatchSize  int               `json:"batch_size,omitempty"`
	BufferSize int               `json:"buffer_size,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
	Params     json.RawMessage   `json:"params"` // 连接器特定的参数
}

// Init 初始化连接器
func (s *MQTTSink) Init(cfg json.RawMessage) error {

	// 使用标准化配置解析来设置基础属性
	if _, err := s.ParseStandardConfig(cfg); err != nil {
		return fmt.Errorf("解析MQTT sink标准配置失败: %w", err)
	}

	// 解析MQTT特定参数 - 直接从params字段解析
	var tempConfig struct {
		Params MQTTConfig `json:"params"`
	}
	if err := json.Unmarshal(cfg, &tempConfig); err != nil {
		return fmt.Errorf("解析MQTT配置失败: %w", err)
	}
	mqttConfig := tempConfig.Params

	// 设置默认值
	s.topicTpl = mqttConfig.TopicTpl
	if s.topicTpl == "" {
		s.topicTpl = "iot/data/%s/%s" // 默认主题模板: iot/data/{deviceID}/{key}
	}
	s.qos = mqttConfig.QoS
	s.retained = mqttConfig.Retained

	// 创建MQTT客户端选项
	opts := mqtt.NewClientOptions()
	opts.AddBroker(mqttConfig.Broker)
	opts.SetClientID(mqttConfig.ClientID)
	opts.SetUsername(mqttConfig.Username)
	opts.SetPassword(mqttConfig.Password)
	opts.SetAutoReconnect(true)
	opts.SetConnectRetry(true)
	opts.SetMaxReconnectInterval(30 * time.Second)
	opts.SetCleanSession(true)
	opts.SetOrderMatters(false)

	// 保存名称到本地变量，避免闭包问题
	name := s.Name()
	opts.SetOnConnectHandler(func(client mqtt.Client) {
		log.Info().Str("name", name).Msg("MQTT连接成功")
	})
	opts.SetConnectionLostHandler(func(client mqtt.Client, err error) {
		s.HandleError(err, "MQTT连接断开")
	})

	tlsConfig, err := mqttConfig.TLS.Build()
	if err != nil {
		return fmt.Errorf("MQTT TLS配置: %w", err)
	}
	s.tlsAddr, s.tlsConfig = "", nil
	if u, err := url.Parse(mqttConfig.Broker); err == nil && isTLSScheme(u.Scheme) {
		s.tlsAddr, s.tlsConfig = u.Host, tlsConfig
	} else if tlsConfig != nil {
		// 其他协议下 TLS 配置不会生效，数据会明文发送
		return fmt.Errorf("配置了 tls 时 broker 必须使用 ssl://、tls://、mqtts:// 或 wss://")
	}
	if tlsConfig != nil {
		opts.SetTLSConfig(tlsConfig)
		if tlsConfig.InsecureSkipVerify {
			log.Warn().Str("name", s.Name()).Msg("已关闭服务器证书校验（skip_verify），连接可能被冒充")
		}
	}

	// 创建MQTT客户端
	s.client = mqtt.NewClient(opts)
	s.pointCh = make(chan model.Point, s.GetBufferSize())

	log.Info().
		Str("name", s.Name()).
		Str("broker", mqttConfig.Broker).
		Str("topic_tpl", s.topicTpl).
		Int("batch_size", s.GetBatchSize()).
		Int("buffer_size", s.GetBufferSize()).
		Msg("MQTT连接器初始化完成")

	return nil
}

// Start 启动连接器
func (s *MQTTSink) Start(ctx context.Context) error {
	s.SetRunning(true)
	s.ctx, s.cancel = context.WithCancel(ctx)

	// 连接MQTT服务器。开启了 ConnectRetry 时 token 会一直等到连接成功，
	// broker 不可达会让网关启动无限阻塞；这里最多等待 connectTimeout，
	// 超时后由客户端在后台继续重连（期间的数据在 pointCh 中缓冲）。
	token := s.client.Connect()
	if !token.WaitTimeout(s.connectTimeout()) {
		log.Warn().Str("name", s.Name()).Msg("MQTT服务器暂不可达，将在后台继续重连")
		if err := s.checkTLS(); err != nil {
			log.Warn().Err(err).Str("name", s.Name()).Msg("MQTT TLS握手失败，请检查证书和服务器地址")
		}
	} else if token.Error() != nil {
		s.HandleError(token.Error(), "连接MQTT服务器")
		return fmt.Errorf("连接MQTT服务器失败: %w", token.Error())
	}

	// 启动后台发布协程
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.publishLoop()
	}()

	log.Info().Str("name", s.Name()).Msg("MQTT连接器启动")
	return nil
}

func isTLSScheme(scheme string) bool {
	switch scheme {
	case "ssl", "tls", "mqtts", "mqtt+ssl", "tcps", "wss":
		return true
	}
	return false
}

// checkTLS 单独做一次 TLS 握手。客户端在后台重试时不返回失败原因，
// 证书错误需要这样才能写进日志。非 TLS 连接返回 nil。
func (s *MQTTSink) checkTLS() error {
	if s.tlsAddr == "" {
		return nil
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", s.tlsAddr, s.tlsConfig)
	if err != nil {
		return err
	}
	return conn.Close()
}

// Publish 发布数据点
func (s *MQTTSink) Publish(batch []model.Point) error {
	if !s.IsRunning() {
		return fmt.Errorf("MQTT连接器未启动")
	}

	if len(batch) == 0 {
		return nil
	}

	// 记录发布操作开始时间
	publishStart := time.Now()

	// 使用BaseSink的SafePublishBatch方法，自动处理统计
	return s.SafePublishBatch(batch, func(batch []model.Point) error {
		// 使用基础方法添加标签
		s.AddTags(batch)

		for _, point := range batch {
			select {
			case s.pointCh <- point:
				// 成功加入缓冲区
				log.Debug().
					Str("name", s.Name()).
					Str("device_id", point.DeviceID).
					Str("key", point.Key).
					Msg("数据点已加入发布队列")
			default:
				return fmt.Errorf("MQTT缓冲区已满，丢弃数据点")
			}
		}

		return nil
	}, publishStart)
}

// Stop 停止连接器
func (s *MQTTSink) Stop() error {
	s.SetRunning(false)

	if s.cancel != nil {
		s.cancel()
	}

	// 关闭通道（Stop 可以重复调用）
	s.stopOnce.Do(func() { close(s.stopCh) })

	// 断开MQTT连接
	if s.client != nil && s.client.IsConnected() {
		s.client.Disconnect(250) // 等待250ms完成断开
	}

	// 等待协程完成
	s.wg.Wait()

	log.Info().Str("name", s.Name()).Msg("MQTT连接器停止")
	return nil
}

// publishLoop 是后台发布循环
func (s *MQTTSink) publishLoop() {
	log.Info().Str("name", s.Name()).Msg("启动MQTT发布循环")

	for {
		select {
		case point := <-s.pointCh:
			topic, payload, err := s.buildMessage(point)
			if err != nil {
				s.HandleError(err, "序列化数据点值")
				continue
			}

			// 发布消息
			token := s.client.Publish(topic, s.qos, s.retained, payload)
			if token.Wait() && token.Error() != nil {
				s.HandleError(token.Error(), "发布MQTT消息")
			} else {
				log.Debug().
					Str("name", s.Name()).
					Str("device_id", point.DeviceID).
					Str("key", point.Key).
					Str("topic", topic).
					Interface("tags", point.GetTagsCopy()).
					Msg("成功发布数据点到MQTT")
			}

		case <-s.stopCh:
			return

		case <-s.ctx.Done():
			return
		}
	}
}

// Healthy 检查连接器健康状态
func (s *MQTTSink) Healthy() error {
	if !s.IsRunning() {
		return fmt.Errorf("MQTT连接器未运行")
	}
	// IsConnected() 在自动重连/连接重试期间也返回 true，必须用 IsConnectionOpen() 判断真实连接状态
	if s.client == nil || !s.client.IsConnectionOpen() {
		return fmt.Errorf("MQTT客户端未连接")
	}
	return nil
}

// connectTimeout 启动时等待 MQTT 连接的最长时间
func (s *MQTTSink) connectTimeout() time.Duration {
	if s.startTimeout > 0 {
		return s.startTimeout
	}
	return 10 * time.Second
}

// buildMessage 构建 MQTT 主题和消息体
func (s *MQTTSink) buildMessage(point model.Point) (string, []byte, error) {
	topic := fmt.Sprintf(s.topicTpl, point.DeviceID, point.Key)
	message := map[string]interface{}{
		"device_id": point.DeviceID,
		"key":       point.Key,
		"value":     northbound.NormalizeValueOrZero(point),
		"type":      point.Type,
		"timestamp": point.Timestamp,
		"tags":      point.GetTagsCopy(),
	}
	if point.Quality != 0 { // 只在异常时带质量码，正常数据格式不变
		message["quality"] = point.Quality
	}
	payload, err := json.Marshal(message)
	return topic, payload, err
}

// WriteBatch 同步发布（实现 northbound.BatchWriter）：QoS>=1 时等待 broker 确认后才返回。
// QoS 0 没有确认机制，只能保证消息已交给客户端发送。
func (s *MQTTSink) WriteBatch(ctx context.Context, batch []model.Point) error {
	if s.client == nil || !s.client.IsConnectionOpen() {
		return fmt.Errorf("MQTT客户端未连接")
	}
	s.AddTags(batch)
	tokens := make([]mqtt.Token, 0, len(batch))
	for _, point := range batch {
		topic, payload, err := s.buildMessage(point)
		if err != nil {
			return fmt.Errorf("%w: 序列化数据点失败: %v", northbound.ErrPermanent, err)
		}
		tokens = append(tokens, s.client.Publish(topic, s.qos, s.retained, payload))
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(10 * time.Second)
	}
	for _, tk := range tokens {
		if !tk.WaitTimeout(time.Until(deadline)) {
			return fmt.Errorf("等待MQTT确认超时")
		}
		if err := tk.Error(); err != nil {
			return fmt.Errorf("MQTT发布失败: %w", err)
		}
	}
	return nil
}
