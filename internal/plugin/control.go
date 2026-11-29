package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"github.com/y001j/iot-gateway/internal/model"
	"github.com/y001j/iot-gateway/internal/southbound"
)

// DefaultCommandSubject NATS 写入命令的主题前缀：<前缀>.<设备>.<键>（设备和键用 model.EncodeSubjectToken 转义）
const DefaultCommandSubject = "iot.cmd.write"

// defaultCommandTimeout NATS 写入命令的超时时间
const defaultCommandTimeout = 10 * time.Second

// ErrAmbiguousPoint 多个适配器都有同名的可写数据点，必须指定适配器
var ErrAmbiguousPoint = errors.New("多个适配器有同名的可写数据点，请指定 adapter")

// WritablePoints 汇总所有运行中适配器的可写数据点
func (m *Manager) WritablePoints() []southbound.WritablePoint {
	var out []southbound.WritablePoint
	for _, w := range m.writers() {
		out = append(out, w.WritablePoints()...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DeviceID != out[j].DeviceID {
			return out[i].DeviceID < out[j].DeviceID
		}
		if out[i].Key != out[j].Key {
			return out[i].Key < out[j].Key
		}
		return out[i].Adapter < out[j].Adapter
	})
	return out
}

// writers 返回实现了写入接口的适配器（实例名 → 适配器）
func (m *Manager) writers() map[string]southbound.Writer {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]southbound.Writer{}
	for name, a := range m.adapters {
		if w, ok := a.(southbound.Writer); ok {
			out[name] = w
		}
	}
	return out
}

// WritePoint 写入一个数据点。adapter 为空时按 device_id + key 查找唯一拥有该可写数据点的适配器。
// 返回实际执行写入的适配器名称
func (m *Manager) WritePoint(ctx context.Context, adapter, deviceID, key string, value interface{}) (string, error) {
	if deviceID == "" || key == "" {
		return "", fmt.Errorf("%w: 必须指定 device_id 和 key", southbound.ErrInvalidValue)
	}
	writers := m.writers()
	if adapter != "" {
		w, ok := writers[adapter]
		if !ok {
			return adapter, fmt.Errorf("%w: 适配器 %s 不存在或不支持写入", southbound.ErrPointNotWritable, adapter)
		}
		return adapter, w.WritePoint(ctx, deviceID, key, value)
	}
	var target string
	for name, w := range writers {
		for _, p := range w.WritablePoints() {
			if p.DeviceID == deviceID && p.Key == key {
				if target != "" && target != name {
					return "", ErrAmbiguousPoint
				}
				target = name
			}
		}
	}
	if target == "" {
		return "", fmt.Errorf("%w: %s/%s", southbound.ErrPointNotWritable, deviceID, key)
	}
	return target, writers[target].WritePoint(ctx, deviceID, key, value)
}

// commandRequest NATS 写入命令的请求体
type commandRequest struct {
	Value   interface{} `json:"value"`
	Adapter string      `json:"adapter,omitempty"`
}

// commandReply NATS 写入命令的响应
type commandReply struct {
	OK      bool   `json:"ok"`
	Adapter string `json:"adapter,omitempty"`
	Error   string `json:"error,omitempty"`
}

// startCommandResponder 按 gateway.commands 配置订阅 NATS 写入命令（默认关闭）。
// 注意：开启后能连到 NATS 的客户端都能写设备；开启内嵌 MQTT 时 MQTT 客户端也可以（主题 iot/cmd/write/...）
func (m *Manager) startCommandResponder() {
	if m.v == nil || m.bus == nil || !m.v.GetBool("gateway.commands.enabled") {
		return
	}
	prefix := strings.TrimSuffix(m.v.GetString("gateway.commands.subject"), ".")
	if prefix == "" {
		prefix = DefaultCommandSubject
	}
	timeout := m.v.GetDuration("gateway.commands.timeout")
	if timeout <= 0 {
		timeout = defaultCommandTimeout
	}
	// 按顺序处理：同一台设备的多条命令保持先后顺序
	sub, err := m.bus.Subscribe(prefix+".*.*", func(msg *nats.Msg) {
		m.handleCommand(msg, prefix, timeout)
	})
	if err != nil {
		log.Error().Err(err).Str("subject", prefix).Msg("订阅写入命令失败")
		return
	}
	m.cmdSub = sub
	log.Warn().Str("subject", prefix+".<device>.<key>").Msg("已开启 NATS 写入命令：能连接 NATS 的客户端都可以写入设备")
}

func (m *Manager) handleCommand(msg *nats.Msg, prefix string, timeout time.Duration) {
	tokens := strings.Split(strings.TrimPrefix(msg.Subject, prefix+"."), ".")
	reply := commandReply{}
	var req commandRequest
	dec := json.NewDecoder(strings.NewReader(string(msg.Data)))
	dec.UseNumber() // 64 位整数保持精确
	switch {
	case len(tokens) != 2:
		reply.Error = "主题格式应为 " + prefix + ".<device>.<key>"
	case dec.Decode(&req) != nil:
		reply.Error = `请求体应为 JSON：{"value": ...}`
	case req.Value == nil:
		reply.Error = "缺少 value"
	default:
		deviceID, key := model.DecodeSubjectToken(tokens[0]), model.DecodeSubjectToken(tokens[1])
		ctx, cancel := context.WithTimeout(m.baseContext(), timeout)
		adapter, err := m.WritePoint(ctx, req.Adapter, deviceID, key, req.Value)
		cancel()
		reply.Adapter = adapter
		if err != nil {
			reply.Error = err.Error()
		} else {
			reply.OK = true
		}
		log.Info().Str("source", "nats").Str("device_id", deviceID).Str("key", key).Interface("value", req.Value).
			Bool("ok", reply.OK).Str("error", reply.Error).Msg("写入命令")
	}
	if msg.Reply == "" {
		return
	}
	data, _ := json.Marshal(reply)
	if err := msg.Respond(data); err != nil {
		log.Warn().Err(err).Msg("回复写入命令失败")
	}
}

func (m *Manager) baseContext() context.Context {
	if m.ctx != nil {
		return m.ctx
	}
	return context.Background()
}

func (m *Manager) stopCommandResponder() {
	if m.cmdSub != nil {
		_ = m.cmdSub.Unsubscribe()
		m.cmdSub = nil
	}
}
