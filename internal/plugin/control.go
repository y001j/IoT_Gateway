package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/internal/model"
	"github.com/y001j/IoT_Gateway/internal/southbound"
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
	for name, w := range m.writers() {
		for _, point := range w.WritablePoints() {
			point.Adapter = name
			out = append(out, point)
		}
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

// WritePoint 保留规则引擎及其他调用方需要的接口。
func (m *Manager) WritePoint(ctx context.Context, adapter, deviceID, key string, value interface{}) (string, error) {
	record, err := m.ExecuteControl(ctx, adapter, deviceID, key, value)
	if err != nil && record.Status == southbound.WriteUnknown {
		err = fmt.Errorf("%w: %w", southbound.ErrWriteUncertain, err)
	}
	return record.Adapter, err
}

func (m *Manager) ExecuteControl(ctx context.Context, adapter, deviceID, key string, value interface{}) (ControlRecord, error) {
	return m.ExecuteCommand(ctx, adapter, deviceID, key, value, CommandEnvelope{})
}

func (m *Manager) ExecuteCommand(ctx context.Context, adapter, deviceID, key string, value interface{}, envelope CommandEnvelope) (ControlRecord, error) {
	rec := ControlRecord{
		CommandEnvelope: envelope, DeviceIdentity: DeviceIdentity{adapter, deviceID}, Key: key, Actor: southbound.WriteActorFromContext(ctx),
		StartedAt: time.Now(), WriteResult: southbound.WriteResult{Status: southbound.WritePending},
	}
	if err := validateCommand(envelope, rec.Actor, adapter, rec.Actor.Role == southbound.ControlAccountRole || m.commandEnvelopeRequired &&
		(rec.Actor.Source == "web" || rec.Actor.Source == "nats")); err != nil {
		rec.Status = southbound.WriteFailed
		return rec, err
	}
	raw, encodeErr := json.Marshal(value)
	if encodeErr != nil {
		rec.Status = southbound.WriteFailed
		return rec, fmt.Errorf("%w: %v", southbound.ErrInvalidValue, encodeErr)
	}
	if m.deviceStore != nil && m.deviceStore.controlSuspendedUntil.After(time.Now()) {
		rec.Status = southbound.WriteFailed
		return rec, fmt.Errorf("%w: 状态恢复后暂缓写入，直到 %s", ErrControlUnavailable, m.deviceStore.controlSuspendedUntil.UTC().Format(time.RFC3339))
	}
	rec.Value = raw
	if numeric, ok := value.(json.Number); ok {
		if n, err := strconv.ParseFloat(numeric.String(), 64); err == nil && (n >= 1<<53 || n <= -(1<<53)) {
			rec.ValueText = numeric.String()
		}
	} else {
		switch value.(type) {
		case int64, uint64:
			if exact, ok := displaySampleValue(value).(string); ok {
				rec.ValueText = exact
			}
		}
	}

	target, writer, err := m.resolveWriter(adapter, deviceID, key)
	rec.Adapter = target
	if err == nil || envelope.CommandID != "" {
		if authErr := m.checkControlAccess(ctx, rec.Actor, rec.DeviceIdentity, key); authErr != nil {
			if envelope.CommandID != "" {
				rec.Status = southbound.WriteFailed
				return rec, authErr
			}
			err = authErr
		}
	}
	if envelope.CommandID != "" {
		if m.deviceStore == nil {
			rec.Status = southbound.WriteFailed
			return rec, ErrControlUnavailable
		}
		replayed, claimErr := m.deviceStore.claimCommand(ctx, &rec)
		if replayed {
			return rec, claimErr
		}
		if claimErr != nil {
			rec.Status = southbound.WriteFailed
			if errors.Is(claimErr, ErrCommandEnvelope) || errors.Is(claimErr, ErrCommandExpired) || errors.Is(claimErr, ErrCommandConflict) {
				return rec, claimErr
			}
			return rec, fmt.Errorf("%w: %v", ErrControlUnavailable, claimErr)
		}
		commandCtx, cancel := context.WithDeadline(ctx, *envelope.ExpiresAt)
		defer cancel()
		ctx = commandCtx
	} else if m.deviceStore != nil {
		// 先落盘再下发，进程在设备应答前退出时仍可查到未确认的命令。
		if saveErr := m.deviceStore.begin(ctx, &rec); saveErr != nil {
			rec.Status = southbound.WriteFailed
			return rec, fmt.Errorf("%w: %v", ErrControlUnavailable, saveErr)
		}
	} else if m.deviceStoreRequired {
		rec.Status = southbound.WriteFailed
		return rec, ErrControlUnavailable
	}

	switch {
	case err != nil:
		rec.Status = southbound.WriteFailed
	case ctx.Err() != nil:
		rec.Status, err = southbound.WriteFailed, ctx.Err()
	default:
		rec.WriteResult, err = executeDeviceWrite(ctx, writer, deviceID, key, value)
	}
	if err != nil {
		rec.Error = err.Error()
	}
	if rec.ReadAt != nil {
		m.recent.observe(rec.Adapter, model.Point{DeviceID: deviceID, Key: key, Value: rec.ReadValue, Timestamp: *rec.ReadAt}, *rec.ReadAt)
	}
	rec.ReadValue = displaySampleValue(rec.ReadValue)
	completed := time.Now()
	rec.CompletedAt = &completed
	if m.deviceStore != nil {
		// 客户端取消以后仍保存现场操作结果。
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if saveErr := m.deviceStore.finish(saveCtx, rec); saveErr != nil {
			log.Error().Err(saveErr).Int64("command_id", rec.ID).Msg("保存设备控制结果失败")
			rec.Detail = strings.TrimSpace(rec.Detail + " 控制记录结果未能保存，请用记录编号核对。")
		}
	}
	return rec, err
}

func executeDeviceWrite(ctx context.Context, writer southbound.Writer, deviceID, key string, value interface{}) (southbound.WriteResult, error) {
	if verified, ok := writer.(southbound.VerifiedWriter); ok {
		return verified.WritePointVerified(ctx, deviceID, key, value)
	}
	err := writer.WritePoint(ctx, deviceID, key, value)
	if err != nil {
		result := southbound.WriteResult{Status: southbound.WriteUnknown}
		if errors.Is(err, southbound.ErrPointNotWritable) || errors.Is(err, southbound.ErrInvalidValue) || errors.Is(err, southbound.ErrNotConnected) {
			result.Status = southbound.WriteFailed
		}
		return result, err
	}
	return southbound.WriteResult{Status: southbound.WriteAcknowledged}, nil
}

// adapter 为空时要求目标点位在运行中的实例中唯一。
func (m *Manager) resolveWriter(adapter, deviceID, key string) (string, southbound.Writer, error) {
	if deviceID == "" || key == "" {
		return adapter, nil, fmt.Errorf("%w: 必须指定 device_id 和 key", southbound.ErrInvalidValue)
	}
	writers := m.writers()
	if adapter != "" {
		w, ok := writers[adapter]
		if !ok {
			return adapter, nil, fmt.Errorf("%w: 适配器 %s 未运行或不支持写入", southbound.ErrPointNotWritable, adapter)
		}
		return adapter, w, nil
	}
	var target string
	for name, w := range writers {
		for _, p := range w.WritablePoints() {
			if p.DeviceID == deviceID && p.Key == key {
				if target != "" && target != name {
					return "", nil, ErrAmbiguousPoint
				}
				target = name
			}
		}
	}
	if target == "" {
		return "", nil, fmt.Errorf("%w: %s/%s", southbound.ErrPointNotWritable, deviceID, key)
	}
	return target, writers[target], nil
}

// commandRequest NATS 写入命令的请求体
type commandRequest struct {
	CommandEnvelope
	Value   interface{} `json:"value"`
	Adapter string      `json:"adapter,omitempty"`
}

// commandReply NATS 写入命令的响应
type commandReply struct {
	OK      bool           `json:"ok"`
	Adapter string         `json:"adapter,omitempty"`
	Error   string         `json:"error,omitempty"`
	Result  *ControlRecord `json:"result,omitempty"`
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
	case msg.Header.Get(model.RuleOutputHeader) == model.RuleOutputHeaderValue:
		reply.Error = "规则输出不能作为控制命令，请使用 write 动作"
	case len(tokens) != 2:
		reply.Error = "主题格式应为 " + prefix + ".<device>.<key>"
	case dec.Decode(&req) != nil:
		reply.Error = `请求体应为 JSON：{"value": ...}`
	case req.Value == nil:
		reply.Error = "缺少 value"
	default:
		deviceID, key := model.DecodeSubjectToken(tokens[0]), model.DecodeSubjectToken(tokens[1])
		ctx, cancel := context.WithTimeout(m.baseContext(), timeout)
		actor := southbound.WriteActor{Source: "nats"}
		record, err := m.ExecuteCommand(southbound.WithWriteActor(ctx, actor), req.Adapter, deviceID, key, req.Value, req.CommandEnvelope)
		cancel()
		reply.Adapter = record.Adapter
		reply.Result = &record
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
