package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/v3/internal/simulator"
)

var ErrSimulatorConflict = errors.New("模拟器或采集实例无法启动")

type SimulatorStatus struct {
	simulator.Preset
	Running        bool       `json:"running"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	Error          string     `json:"error,omitempty"`
	AdapterReady   bool       `json:"adapter_ready"`
	AdapterRunning bool       `json:"adapter_running"`
	AdapterOwned   bool       `json:"adapter_owned"`
}

type simulatorRun struct {
	address    string
	process    *simulator.Process
	since      time.Time
	ownedSince time.Time
	err        string
}

func (m *Manager) simulatorPresetLocked(preset simulator.Preset) simulator.Preset {
	if m.v != nil {
		if port := m.v.GetInt("gateway.simulator_ports." + preset.Protocol); port != 0 {
			preset.Address = fmt.Sprintf("127.0.0.1:%d", port)
		}
	}
	return preset
}

// 只匹配已配置的内置实例及对应的本机模拟端点，不能以示例名启动现场设备。
func (m *Manager) matchesSimulatorLocked(preset simulator.Preset) bool {
	if m.v == nil {
		return false
	}
	if _, external := m.loader.Get(preset.Adapter); external {
		return false
	}
	cfg, ok := m.findPluginConfigMap(preset.Adapter, string(TypeAdapter))
	if !ok || cfg["type"] != preset.Type {
		return false
	}
	raw, err := adapterConfigData(cfg, preset.Adapter, preset.Type)
	if err != nil {
		return false
	}
	var endpoint struct {
		URL      string `json:"url"`
		Method   string `json:"method"`
		Broker   string `json:"broker"`
		Host     string `json:"host"`
		Protocol string `json:"protocol"`
		Port     int    `json:"port"`
	}
	if json.Unmarshal(raw, &endpoint) != nil {
		return false
	}
	switch preset.Protocol {
	case simulator.MQTT.Protocol:
		return endpoint.Broker == "tcp://"+preset.Address
	case simulator.HTTP.Protocol:
		return endpoint.URL == "http://"+preset.Address+simulator.TelemetryPath &&
			(endpoint.Method == "" || strings.EqualFold(endpoint.Method, "GET"))
	case simulator.Modbus.Protocol:
		return (endpoint.Protocol == "" || strings.EqualFold(endpoint.Protocol, "tcp")) &&
			fmt.Sprintf("%s:%d", endpoint.Host, endpoint.Port) == preset.Address
	default:
		return false
	}
}

func (m *Manager) isSimulatedAdapter(name string) bool {
	for _, preset := range simulator.Presets() {
		if name == preset.Adapter {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.matchesSimulatorLocked(m.simulatorPresetLocked(preset))
		}
	}
	return false
}

func (m *Manager) SimulatorStatuses() []SimulatorStatus {
	m.simMu.Lock()
	defer m.simMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SimulatorStatus, 0, len(simulator.Presets()))
	for _, preset := range simulator.Presets() {
		preset = m.simulatorPresetLocked(preset)
		s := SimulatorStatus{Preset: preset, AdapterReady: m.matchesSimulatorLocked(preset)}
		_, s.AdapterRunning = m.adapters[preset.Adapter]
		if run := m.simulators[preset.Protocol]; run != nil {
			s.Error = run.err
			s.Running = run.process != nil
			if s.Running {
				s.Address = run.address
				now := run.since
				s.StartedAt = &now
			}
			s.AdapterOwned = !run.ownedSince.IsZero() && s.AdapterRunning && m.isAdapterGeneration(preset.Adapter, run.ownedSince)
		}
		out = append(out, s)
	}
	return out
}

func (m *Manager) StartSimulator(ctx context.Context, preset simulator.Preset, withAdapter bool) error {
	m.simMu.Lock()
	defer m.simMu.Unlock()
	if m.ctx == nil || m.ctx.Err() != nil || m.simClosed {
		return fmt.Errorf("%w: 网关未运行", ErrSimulatorConflict)
	}

	// 配置可能在启动子进程时被编辑，因此在启动适配器前还会复核。
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	preset = m.simulatorPresetLocked(preset)
	valid := !withAdapter || m.matchesSimulatorLocked(preset)
	m.mu.Unlock()
	if !valid {
		return fmt.Errorf("%w: 请将实例 %s 配置为对应的本机模拟地址", ErrSimulatorConflict, preset.Adapter)
	}

	if m.simulators == nil {
		m.simulators = make(map[string]*simulatorRun)
	}
	run := m.simulators[preset.Protocol]
	if run != nil && run.process != nil {
		select {
		case <-run.process.Done():
			m.finishSimulatorLocked(preset, run)
		default:
		}
	}
	if run == nil || run.process == nil {
		p, err := simulator.StartProcess(ctx, preset.Protocol, preset.Address)
		if err != nil {
			m.simulators[preset.Protocol] = &simulatorRun{err: err.Error()}
			return fmt.Errorf("%w: %v", ErrSimulatorConflict, err)
		}
		run = &simulatorRun{process: p, since: time.Now(), address: preset.Address}
		m.simulators[preset.Protocol] = run
		go m.watchSimulator(preset, run, p)
	}
	run.err = ""
	if withAdapter {
		if run.address != preset.Address {
			return fmt.Errorf("%w: 模拟端口已变更，请重新启动模拟器", ErrSimulatorConflict)
		}
		if err := m.attachSimulatorAdapter(preset, run); err != nil {
			run.err = err.Error()
			return fmt.Errorf("%w: %v", ErrSimulatorConflict, err)
		}
	}
	return nil
}

func (m *Manager) attachSimulatorAdapter(preset simulator.Preset, run *simulatorRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.matchesSimulatorLocked(preset) {
		return fmt.Errorf("实例 %s 的配置已变更，请检查模拟地址", preset.Adapter)
	}
	if _, running := m.adapters[preset.Adapter]; running {
		return nil
	}
	select {
	case <-run.process.Done():
		return errors.New("模拟器已退出")
	default:
	}
	if err := m.startBuiltinAdapter(preset.Adapter); err != nil {
		return err
	}
	if stamp, ok := m.startedAt.Load(preset.Adapter); ok {
		run.ownedSince = stamp.(time.Time)
	}
	return nil
}

func (m *Manager) StopSimulator(preset simulator.Preset) error {
	m.simMu.Lock()
	defer m.simMu.Unlock()
	return m.stopSimulatorLocked(preset)
}

func (m *Manager) stopSimulatorLocked(preset simulator.Preset) error {
	run := m.simulators[preset.Protocol]
	if run == nil {
		return nil
	}
	m.detachSimulatorAdapter(preset, run)
	if run.process != nil {
		if err := run.process.Stop(); err != nil {
			run.err = err.Error()
			return err
		}
	}
	delete(m.simulators, preset.Protocol)
	return nil
}

func (m *Manager) stopSimulators() {
	m.simMu.Lock()
	defer m.simMu.Unlock()
	m.simClosed = true
	for _, preset := range simulator.Presets() {
		if err := m.stopSimulatorLocked(preset); err != nil {
			log.Warn().Err(err).Str("protocol", preset.Protocol).Msg("停止模拟器失败")
		}
	}
}

func (m *Manager) watchSimulator(preset simulator.Preset, run *simulatorRun, p *simulator.Process) {
	<-p.Done()
	m.simMu.Lock()
	defer m.simMu.Unlock()
	if m.simulators[preset.Protocol] == run && run.process == p {
		m.finishSimulatorLocked(preset, run)
	}
}

func (m *Manager) finishSimulatorLocked(preset simulator.Preset, run *simulatorRun) {
	m.detachSimulatorAdapter(preset, run)
	run.err = "模拟器已退出"
	if err := run.process.Err(); err != nil {
		run.err = err.Error()
	}
	run.process = nil
}

func (m *Manager) isAdapterGeneration(name string, at time.Time) bool {
	stamp, exists := m.startedAt.Load(name)
	return exists && stamp.(time.Time).Equal(at)
}

func (m *Manager) detachSimulatorAdapter(preset simulator.Preset, run *simulatorRun) {
	if run.ownedSince.IsZero() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, running := m.adapters[preset.Adapter]; running && m.isAdapterGeneration(preset.Adapter, run.ownedSince) {
		if err := m.stopPluginLocked(preset.Adapter); err != nil {
			log.Warn().Err(err).Str("adapter", preset.Adapter).Msg("停止模拟采集实例失败")
		}
	}
	run.ownedSince = time.Time{}
}
