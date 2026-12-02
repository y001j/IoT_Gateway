package modbus

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/goburrow/modbus"
	"github.com/rs/zerolog/log"
	"github.com/y001j/iot-gateway/internal/config"
	"github.com/y001j/iot-gateway/internal/model"
	"github.com/y001j/iot-gateway/internal/southbound"
)

func init() {
	southbound.Register("modbus", NewAdapter)
}

const (
	// 单次读取寄存器数量上限（Modbus 协议规定 FC03/FC04 最多 125 个寄存器）
	maxRegistersPerRead = 125
	// 单次读取线圈数量上限（协议规定最多 2000 个）
	maxBitsPerRead     = 2000
	defaultMaxReadGap  = 10
	defaultMaxBackoff  = 60 * time.Second
	initialBackoff     = 1 * time.Second
	defaultPollTimeout = 3 * time.Second
	// 从站连续无响应多少次后暂停采集
	defaultSlaveFailThreshold = 3
	defaultSlaveMaxBackoff    = 60 * time.Second
)

// connHandler 抽象 TCP/RTU 连接处理器，便于测试时替换
type connHandler interface {
	Connect() error
	Close() error
}

// register 解析后的寄存器配置：默认值已填好，并带上所属从站和采集周期
type register struct {
	config.ModbusRegister
	slaveID  byte
	interval time.Duration
}

// slaveState 从站的通信状态，用于故障隔离
type slaveState struct {
	id             byte
	fails          int           // 连续无响应次数
	backoff        time.Duration // 当前暂停时长
	suspendedUntil time.Time
	offline        bool
}

// ModbusAdapter Modbus 适配器，支持 TCP 和 RTU 模式
type ModbusAdapter struct {
	*southbound.BaseAdapter
	southbound.ConnectionState
	mode       string // "tcp" 或 "rtu"
	interval   time.Duration
	client     modbus.Client
	handler    connHandler
	setSlave   func(id byte) // 切换后续请求的从站地址（TCP 为 Unit ID）
	registers  []register
	groups     []*readGroup // 按从站、采集周期、寄存器类型分组
	byteOrder  string
	minBackoff time.Duration
	maxBackoff time.Duration

	// 从站故障隔离
	slaves          map[byte]*slaveState
	slaveOrder      []byte
	failThreshold   int
	slaveMinBackoff time.Duration
	slaveMaxBackoff time.Duration

	// 写入：采集协程和写入请求共用一个连接，切换从站地址和发送请求必须在同一把锁内完成
	busSem    chan struct{}
	writables map[registerPointID]register   // device_id + key → 可写寄存器
	groupOf   map[registerPointID]*readGroup // device_id + key → 所在的读取分组（写入后立即重新采集）
	refreshCh chan *readGroup

	mutex     sync.Mutex
	running   bool
	stopCh    chan struct{}
	doneCh    chan struct{}
	connected atomic.Bool

	parser *config.ConfigParser[config.ModbusConfig]
}

// readGroup 一次 Modbus 请求读取的一组寄存器（同一从站、同一采集周期、同类型、地址连续或间隔很小）
type readGroup struct {
	slaveID  byte
	interval time.Duration
	regType  string
	start    uint16
	count    uint16 // 寄存器数量（或线圈数量）
	members  []register
	nextDue  time.Time // 下一次采集时间（只由采集协程访问）
}

// Name 返回适配器名称
func (a *ModbusAdapter) Name() string {
	return a.BaseAdapter.Name()
}

// Init 初始化适配器
func (a *ModbusAdapter) Init(cfg json.RawMessage) error {
	a.parser = config.NewParserWithDefaults(config.GetDefaultModbusConfig())
	modbusConfig, err := a.parser.Parse(cfg)
	if err != nil {
		return fmt.Errorf("解析Modbus配置失败: %w", err)
	}
	return a.initWithConfig(modbusConfig)
}

func (a *ModbusAdapter) initWithConfig(cfg *config.ModbusConfig) error {
	a.BaseAdapter = southbound.NewBaseAdapter(cfg.Name, "modbus")
	a.mode = strings.ToLower(cfg.Protocol)
	if a.mode == "" {
		a.mode = "tcp"
	}
	a.interval = cfg.Interval.Duration()
	if a.interval <= 0 {
		a.interval = 5 * time.Second
	}
	a.byteOrder = strings.ToUpper(cfg.ByteOrder)
	if a.byteOrder == "" {
		a.byteOrder = "ABCD"
	}
	a.minBackoff = initialBackoff
	a.maxBackoff = cfg.ReconnectMaxBackoff.Duration()
	if a.maxBackoff <= 0 {
		a.maxBackoff = defaultMaxBackoff
	}

	// 顶层 registers 属于 slave_id（单从站写法），再加上 slaves 中的各个从站
	slaves := make([]config.ModbusSlave, 0, len(cfg.Slaves)+1)
	if len(cfg.Registers) > 0 {
		slaves = append(slaves, config.ModbusSlave{SlaveID: cfg.SlaveID, Registers: cfg.Registers})
	}
	slaves = append(slaves, cfg.Slaves...)
	a.registers = nil
	for _, sl := range slaves {
		if sl.SlaveID > 247 {
			return fmt.Errorf("从站地址 %d 超出范围（0-247）", sl.SlaveID)
		}
		for _, r := range sl.Registers {
			reg, err := a.resolveRegister(r, sl)
			if err != nil {
				return fmt.Errorf("从站 %d 寄存器 %s(地址 %d): %w", sl.SlaveID, r.Key, r.Address, err)
			}
			a.registers = append(a.registers, reg)
		}
	}
	if len(a.registers) == 0 {
		return fmt.Errorf("Modbus 适配器至少需要配置一个寄存器（registers 或 slaves）")
	}

	maxGap := cfg.MaxReadGap
	if maxGap == 0 {
		maxGap = defaultMaxReadGap
	}
	a.groups = buildReadGroups(a.registers, !cfg.DisableMerge, maxGap)

	a.failThreshold = cfg.SlaveFailThreshold
	if a.failThreshold <= 0 {
		a.failThreshold = defaultSlaveFailThreshold
	}
	a.slaveMinBackoff = a.interval
	a.slaveMaxBackoff = cfg.SlaveMaxBackoff.Duration()
	if a.slaveMaxBackoff <= 0 {
		a.slaveMaxBackoff = defaultSlaveMaxBackoff
	}
	if a.slaveMaxBackoff < a.slaveMinBackoff {
		a.slaveMaxBackoff = a.slaveMinBackoff
	}
	a.initSlaves()
	if err := a.initWrite(); err != nil {
		return err
	}

	timeout := cfg.Timeout.Duration()
	if timeout <= 0 {
		timeout = defaultPollTimeout
	}

	switch a.mode {
	case "tcp":
		if cfg.Host == "" {
			return fmt.Errorf("Modbus TCP 模式必须配置 host")
		}
		h := modbus.NewTCPClientHandler(fmt.Sprintf("%s:%d", cfg.Host, cfg.Port))
		h.Timeout = timeout
		h.SlaveId = cfg.SlaveID
		a.handler = h
		a.setSlave = func(id byte) { h.SlaveId = id }
		a.client = modbus.NewClient(h)
	case "rtu":
		if cfg.SerialPort == "" {
			return fmt.Errorf("Modbus RTU 模式必须配置 serial_port")
		}
		h := modbus.NewRTUClientHandler(cfg.SerialPort)
		h.BaudRate = orDefault(cfg.BaudRate, 9600)
		h.DataBits = orDefault(cfg.DataBits, 8)
		h.StopBits = orDefault(cfg.StopBits, 1)
		h.Parity = cfg.Parity
		if h.Parity == "" {
			h.Parity = "N"
		}
		h.Timeout = timeout
		h.SlaveId = cfg.SlaveID
		a.handler = h
		a.setSlave = func(id byte) { h.SlaveId = id }
		a.client = modbus.NewClient(h)
	default:
		return fmt.Errorf("不支持的Modbus模式: %s", a.mode)
	}

	log.Info().
		Str("name", a.Name()).
		Str("mode", a.mode).
		Int("slaves", len(a.slaveOrder)).
		Int("registers", len(a.registers)).
		Int("read_requests_per_poll", len(a.groups)).
		Dur("interval", a.interval).
		Msg("Modbus适配器初始化完成")
	return nil
}

// resolveRegister 校验寄存器配置并填入默认值（设备 ID、字节序、采集周期继承从站和适配器的配置）
func (a *ModbusAdapter) resolveRegister(r config.ModbusRegister, sl config.ModbusSlave) (register, error) {
	if r.Key == "" {
		return register{}, fmt.Errorf("必须配置 key")
	}
	if r.DeviceID == "" {
		r.DeviceID = sl.DeviceID
	}
	if r.DeviceID == "" {
		return register{}, fmt.Errorf("必须配置 device_id（寄存器或从站）")
	}
	if r.Scale == 0 {
		// scale 未配置时按 1 处理（以前为 0，导致所有读数都等于 offset）
		r.Scale = 1
	}
	if r.ByteOrder == "" {
		r.ByteOrder = strings.ToUpper(sl.ByteOrder)
	}
	if r.ByteOrder == "" {
		r.ByteOrder = a.byteOrder
	}
	isBitType := r.Type == "coil" || r.Type == "discrete_input"
	if r.DataType == "" && !isBitType {
		r.DataType = "uint16"
	}
	switch {
	case r.DataType == "string":
		if isBitType {
			return register{}, fmt.Errorf("线圈和离散输入不能使用 string 类型")
		}
		if r.Length == 0 || r.Length > maxRegistersPerRead {
			return register{}, fmt.Errorf("string 类型必须配置 length（寄存器数量，1-%d）", maxRegistersPerRead)
		}
		if r.Bit != nil {
			return register{}, fmt.Errorf("string 类型不能配置 bit")
		}
	case r.Bit != nil:
		if isBitType {
			return register{}, fmt.Errorf("线圈和离散输入本身就是位，不需要配置 bit")
		}
		if r.DataType == "float32" || r.DataType == "float64" {
			return register{}, fmt.Errorf("浮点类型不能按位读取")
		}
		if *r.Bit < 0 || *r.Bit >= int(getRegisterCount(r.DataType))*16 {
			return register{}, fmt.Errorf("bit %d 超出 %s 的范围（0-%d）", *r.Bit, r.DataType, int(getRegisterCount(r.DataType))*16-1)
		}
	}
	interval := r.Interval.Duration()
	if interval <= 0 {
		interval = sl.Interval.Duration()
	}
	if interval <= 0 {
		interval = a.interval
	}
	return register{ModbusRegister: r, slaveID: sl.SlaveID, interval: interval}, nil
}

// initSlaves 为每个出现过的从站创建状态
func (a *ModbusAdapter) initSlaves() {
	a.slaves = map[byte]*slaveState{}
	a.slaveOrder = nil
	for _, r := range a.registers {
		if _, ok := a.slaves[r.slaveID]; !ok {
			a.slaves[r.slaveID] = &slaveState{id: r.slaveID}
			a.slaveOrder = append(a.slaveOrder, r.slaveID)
		}
	}
	sort.Slice(a.slaveOrder, func(i, j int) bool { return a.slaveOrder[i] < a.slaveOrder[j] })
}

func orDefault(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

// registerWidth 返回寄存器占用的宽度（寄存器数量，线圈为 1 位）
func registerWidth(reg config.ModbusRegister) uint16 {
	switch reg.Type {
	case "coil", "discrete_input":
		return 1
	}
	if reg.DataType == "string" {
		return reg.Length
	}
	return getRegisterCount(reg.DataType)
}

// getRegisterCount 返回数据类型需要的寄存器数量
func getRegisterCount(dataType string) uint16 {
	switch dataType {
	case "uint32", "int32", "float32":
		return 2
	case "uint64", "int64", "float64":
		return 4
	default:
		return 1
	}
}

// groupKey 只有同一从站、同一采集周期、同类型的寄存器才能合并为一次请求
type groupKey struct {
	slaveID  byte
	interval time.Duration
	regType  string
}

// buildReadGroups 把寄存器按从站、采集周期和类型分组，并把地址相邻（间隔不超过 maxGap）的寄存器合并为一次读取。
// 以前每个寄存器单独发一次请求，100 个寄存器就要 100 次往返。同一从站的分组排在一起，采集时连续读取。
func buildReadGroups(regs []register, merge bool, maxGap uint16) []*readGroup {
	byKey := map[groupKey][]register{}
	var keys []groupKey
	for _, r := range regs {
		k := groupKey{r.slaveID, r.interval, r.Type}
		if _, ok := byKey[k]; !ok {
			keys = append(keys, k)
		}
		byKey[k] = append(byKey[k], r)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].slaveID != keys[j].slaveID {
			return keys[i].slaveID < keys[j].slaveID
		}
		if keys[i].interval != keys[j].interval {
			return keys[i].interval < keys[j].interval
		}
		return keys[i].regType < keys[j].regType
	})

	var groups []*readGroup
	for _, k := range keys {
		list := byKey[k]
		sort.SliceStable(list, func(i, j int) bool { return list[i].Address < list[j].Address })
		limit := uint32(maxRegistersPerRead)
		if k.regType == "coil" || k.regType == "discrete_input" {
			limit = maxBitsPerRead
		}
		var cur *readGroup
		for _, r := range list {
			w := uint32(registerWidth(r.ModbusRegister))
			end := uint32(r.Address) + w // 不含
			if cur != nil && merge {
				curEnd := uint32(cur.start) + uint32(cur.count)
				newEnd := end
				if curEnd > newEnd {
					newEnd = curEnd
				}
				if uint32(r.Address) <= curEnd+uint32(maxGap) && newEnd-uint32(cur.start) <= limit {
					cur.count = uint16(newEnd - uint32(cur.start)) // #nosec G115 -- 受 limit（≤2000）约束
					cur.members = append(cur.members, r)
					continue
				}
			}
			cur = &readGroup{slaveID: k.slaveID, interval: k.interval, regType: k.regType, start: r.Address,
				count: uint16(w), members: []register{r}} // #nosec G115 -- 寄存器宽度最多 125
			groups = append(groups, cur)
		}
	}
	return groups
}

// Start 启动适配器。连接在后台建立，设备暂时不可达不会阻塞网关启动。
func (a *ModbusAdapter) Start(ctx context.Context, ch chan<- model.Point) error {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	if a.running {
		return nil
	}
	a.running = true
	a.stopCh = make(chan struct{})
	a.doneCh = make(chan struct{})
	a.SetRunning(true)

	go a.loop(ctx, ch, a.stopCh, a.doneCh)
	log.Info().Str("name", a.Name()).Msg("Modbus适配器启动")
	return nil
}

func (a *ModbusAdapter) loop(ctx context.Context, ch chan<- model.Point, stopCh, doneCh chan struct{}) {
	defer close(doneCh)
	defer a.disconnect()

	minBackoff := a.minBackoff
	if minBackoff <= 0 {
		minBackoff = initialBackoff
	}
	backoff := minBackoff
	var nextConnect time.Time

	now := time.Now()
	for _, g := range a.groups {
		g.nextDue = now
	}
	a.resetSlaves()
	a.SetConnectionError(nil)

	poll := func(now time.Time) {
		// 先推进采集计划：连接不上时也按周期等待，不会每次唤醒都重试
		due := a.dueGroups(now)
		if len(due) == 0 {
			return
		}
		if !a.connected.Load() {
			if now.Before(nextConnect) {
				return
			}
			if err := a.connect(); err != nil {
				a.SetLastError(err)
				a.SetHealthStatus("unhealthy", "连接失败: "+err.Error())
				a.SetConnectionError(err)
				log.Warn().Err(err).Str("name", a.Name()).Dur("retry_in", backoff).Msg("Modbus连接失败，稍后重试")
				nextConnect = now.Add(backoff)
				backoff *= 2
				if backoff > a.maxBackoff {
					backoff = a.maxBackoff
				}
				return
			}
			backoff = minBackoff
		}
		if reconnect, _ := a.pollGroups(ch, due, now); reconnect {
			a.disconnect()
		}
	}

	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			poll(time.Now())
			timer.Reset(time.Until(a.nextWake()))
		case g := <-a.refreshCh:
			// 写入成功后立即重新采集该寄存器所在的分组，界面上很快就能看到设备的实际值
			g.nextDue = time.Now()
			timer.Reset(0)
		case <-stopCh:
			log.Info().Str("name", a.Name()).Msg("Modbus适配器停止")
			return
		case <-ctx.Done():
			return
		}
	}
}

// dueGroups 返回到期的分组，并推进它们的下一次采集时间（错过的周期直接跳过，不补采）
func (a *ModbusAdapter) dueGroups(now time.Time) []*readGroup {
	var due []*readGroup
	for _, g := range a.groups {
		if now.Before(g.nextDue) {
			continue
		}
		due = append(due, g)
		g.nextDue = g.nextDue.Add(g.interval)
		if !g.nextDue.After(now) {
			g.nextDue = now.Add(g.interval)
		}
	}
	return due
}

// nextWake 最早到期的分组的采集时间
func (a *ModbusAdapter) nextWake() time.Time {
	var next time.Time
	for _, g := range a.groups {
		if next.IsZero() || g.nextDue.Before(next) {
			next = g.nextDue
		}
	}
	return next
}

func (a *ModbusAdapter) resetSlaves() {
	for _, st := range a.slaves {
		*st = slaveState{id: st.id}
	}
}

func (a *ModbusAdapter) connect() error {
	if a.handler == nil {
		return fmt.Errorf("Modbus处理器未初始化")
	}
	a.lockBus()
	defer a.unlockBus()
	if err := a.handler.Connect(); err != nil {
		return err
	}
	a.connected.Store(true)
	log.Info().Str("name", a.Name()).Str("mode", a.mode).Msg("Modbus设备连接成功")
	return nil
}

func (a *ModbusAdapter) disconnect() {
	a.lockBus()
	defer a.unlockBus()
	a.closeConn()
}

// closeConn 关闭连接，调用方持有总线锁
func (a *ModbusAdapter) closeConn() {
	if !a.connected.Swap(false) {
		return
	}
	if a.handler != nil {
		_ = a.handler.Close()
	}
	log.Info().Str("name", a.Name()).Msg("Modbus设备连接已断开")
}

// errKind 读取错误的分类
type errKind int

const (
	errNoResponse errKind = iota // 从站没有响应或响应损坏（超时、CRC、帧错位），只影响这台从站
	errException                 // 从站返回了异常码（地址不存在等），说明从站在线，是配置问题
	errConnection                // 连接本身断开（TCP 被重置、串口不可用），需要重连
)

// classifyError 区分错误影响的范围：以前任何超时都会断开整条连接，一台从站掉线会影响总线上的所有设备
func (a *ModbusAdapter) classifyError(err error) errKind {
	var me *modbus.ModbusError
	if errors.As(err, &me) {
		// 网关返回的"目标设备无响应 / 路径不可用"等同于从站超时
		if me.ExceptionCode == modbus.ExceptionCodeGatewayPathUnavailable ||
			me.ExceptionCode == modbus.ExceptionCodeGatewayTargetDeviceFailedToRespond {
			return errNoResponse
		}
		return errException
	}
	s := strings.ToLower(err.Error())
	for _, k := range []string{"refused", "broken pipe", "reset by peer", "no such file", "closed", "unreachable", "no route", "permission denied", "not connected"} {
		if strings.Contains(s, k) {
			return errConnection
		}
	}
	// TCP 连接收到 EOF 表示对端关闭了连接；串口上的 EOF 只是没有读到完整的帧
	if a.mode != "rtu" && strings.Contains(s, "eof") && !strings.Contains(s, "unexpected eof") {
		return errConnection
	}
	return errNoResponse
}

// pollGroups 读取一批到期的分组。返回是否需要重连（连接断开，或本轮所有尝试的从站都没有响应）
func (a *ModbusAdapter) pollGroups(ch chan<- model.Point, groups []*readGroup, now time.Time) (bool, error) {
	pollStart := time.Now()
	var lastErr error
	cycleErrs := 0
	responded, failed := 0, 0
	skip := map[byte]bool{}
	for _, g := range groups {
		st := a.slaves[g.slaveID]
		if skip[g.slaveID] {
			continue
		}
		if now.Before(st.suspendedUntil) {
			skip[g.slaveID] = true
			continue
		}
		a.lockBus()
		if a.setSlave != nil {
			a.setSlave(g.slaveID)
		}
		raw, err := a.readGroup(g)
		a.unlockBus()
		if err != nil {
			lastErr = err
			cycleErrs++
			a.SetLastError(err)
			switch a.classifyError(err) {
			case errConnection:
				log.Error().Err(err).Str("name", a.Name()).Uint8("slave_id", g.slaveID).Msg("Modbus连接断开")
				a.SetHealthStatus("unhealthy", "连接断开: "+err.Error())
				a.SetConnectionError(err)
				return true, err
			case errException:
				responded++
				a.slaveResponded(st)
				log.Error().Err(err).Str("name", a.Name()).Uint8("slave_id", g.slaveID).Str("type", g.regType).
					Uint16("start", g.start).Uint16("count", g.count).Msg("读取寄存器失败")
			default:
				failed++
				skip[g.slaveID] = true // 本轮不再读这台从站的其他分组，避免反复等待超时
				a.lockBus()
				a.resetTransport()
				a.unlockBus()
				a.slaveFailed(st, err, now)
			}
			continue
		}
		responded++
		a.slaveResponded(st)
		for _, reg := range g.members {
			value, dataType, err := extractValue(raw, g, reg)
			if err != nil {
				lastErr = err
				cycleErrs++
				log.Error().Err(err).Str("name", a.Name()).Str("key", reg.Key).Msg("解析寄存器数据失败")
				continue
			}
			point := model.NewPoint(reg.Key, reg.DeviceID, value, dataType)
			point.Timestamp = pollStart
			point.AddTag("source", "modbus")
			point.AddTag("mode", a.mode)
			point.AddTag("slave_id", strconv.Itoa(int(reg.slaveID)))
			point.AddTag("address", strconv.Itoa(int(reg.Address)))
			point.AddTag("type", reg.Type)
			a.SafeSendDataPoint(ch, point, pollStart)
		}
	}
	a.updateHealth(cycleErrs, lastErr)
	// 和以前单从站时一样：一台都没有响应时重建连接（可能是网关或串口转换器的问题）
	return responded == 0 && failed > 0, lastErr
}

// resetTransport 从站超时后关闭底层连接，下一次请求时自动重新建立。
// 迟到的响应会留在 TCP 流或串口缓冲区里，不清掉的话后面所有请求都会读到错位的帧
func (a *ModbusAdapter) resetTransport() {
	if a.handler != nil {
		_ = a.handler.Close()
	}
}

func (a *ModbusAdapter) slaveResponded(st *slaveState) {
	if st.offline {
		log.Info().Str("name", a.Name()).Uint8("slave_id", st.id).Msg("Modbus从站恢复响应")
	}
	*st = slaveState{id: st.id}
}

func (a *ModbusAdapter) slaveFailed(st *slaveState, err error, now time.Time) {
	st.fails++
	if st.fails < a.failThreshold {
		log.Warn().Err(err).Str("name", a.Name()).Uint8("slave_id", st.id).Int("fails", st.fails).Msg("Modbus从站无响应")
		return
	}
	if st.backoff == 0 {
		st.backoff = a.slaveMinBackoff
	} else {
		st.backoff *= 2
	}
	if st.backoff > a.slaveMaxBackoff {
		st.backoff = a.slaveMaxBackoff
	}
	st.suspendedUntil = now.Add(st.backoff)
	ev := log.Debug()
	if !st.offline {
		ev = log.Warn()
	}
	st.offline = true
	ev.Err(err).Str("name", a.Name()).Uint8("slave_id", st.id).Int("fails", st.fails).
		Dur("retry_in", st.backoff).Msg("Modbus从站连续无响应，暂停采集")
}

// updateHealth 按从站在线情况更新健康状态：部分从站离线为 degraded，全部离线为 unhealthy
func (a *ModbusAdapter) updateHealth(cycleErrs int, lastErr error) {
	var offline []string
	for _, id := range a.slaveOrder {
		if a.slaves[id].offline {
			offline = append(offline, strconv.Itoa(int(id)))
		}
	}
	// 异常码等错误说明从站在线，只有从站无响应才算连接异常
	if len(offline) > 0 {
		a.SetConnectionError(fmt.Errorf("从站 %s 无响应", strings.Join(offline, ",")))
	} else {
		a.SetConnectionError(nil)
	}
	switch {
	case len(offline) > 0 && len(offline) == len(a.slaveOrder):
		a.SetHealthStatus("unhealthy", "所有从站无响应")
	case len(offline) > 0:
		a.SetHealthStatus("degraded", fmt.Sprintf("从站 %s 无响应（共 %d 台）", strings.Join(offline, ","), len(a.slaveOrder)))
	case cycleErrs > 0 && lastErr != nil:
		a.SetHealthStatus("degraded", lastErr.Error())
	default:
		a.SetHealthStatus("healthy", "采集正常")
	}
}

func (a *ModbusAdapter) readGroup(g *readGroup) ([]byte, error) {
	switch g.regType {
	case "coil":
		return a.client.ReadCoils(g.start, g.count)
	case "discrete_input":
		return a.client.ReadDiscreteInputs(g.start, g.count)
	case "input_register":
		return a.client.ReadInputRegisters(g.start, g.count)
	case "holding_register":
		return a.client.ReadHoldingRegisters(g.start, g.count)
	default:
		return nil, fmt.Errorf("不支持的寄存器类型: %s", g.regType)
	}
}

// extractValue 从一次合并读取的原始数据中取出单个寄存器的值
func extractValue(raw []byte, g *readGroup, reg register) (interface{}, model.DataType, error) {
	offset := int(reg.Address - g.start)
	switch reg.Type {
	case "coil", "discrete_input":
		byteIdx := offset / 8
		if byteIdx >= len(raw) {
			return nil, "", fmt.Errorf("数据长度不足")
		}
		return raw[byteIdx]&(1<<(uint(offset)%8)) != 0, model.TypeBool, nil // #nosec G115 -- offset 为非负的位偏移
	}
	start := offset * 2
	width := int(registerWidth(reg.ModbusRegister)) * 2
	if start+width > len(raw) {
		return nil, "", fmt.Errorf("数据长度不足，需要%d字节", width)
	}
	data := raw[start : start+width]
	switch {
	case reg.DataType == "string":
		return parseString(data, reg.ByteOrder), model.TypeString, nil
	case reg.Bit != nil:
		return parseBit(data, reg.ModbusRegister)
	}
	return parseRegisterData(data, reg.ModbusRegister)
}

// parseBit 按字节序把寄存器转换为整数后取出指定的位（0 为最低位）
func parseBit(data []byte, reg config.ModbusRegister) (interface{}, model.DataType, error) {
	b := reorder(data, reg.ByteOrder)
	var v uint64
	switch len(b) {
	case 2:
		v = uint64(binary.BigEndian.Uint16(b))
	case 4:
		v = uint64(binary.BigEndian.Uint32(b))
	case 8:
		v = binary.BigEndian.Uint64(b)
	default:
		return nil, "", fmt.Errorf("按位读取不支持 %d 字节的数据", len(b))
	}
	return v&(1<<uint(*reg.Bit)) != 0, model.TypeBool, nil // #nosec G115 -- bit 已在初始化时校验为非负且小于数据宽度
}

// parseString 把连续寄存器解析为 ASCII 字符串。每个寄存器高字节在前；
// 字节序为 BADC 或 DCBA 时交换每个寄存器内的两个字节（部分设备低字节在前）。去掉末尾的 \0 和空格
func parseString(data []byte, order string) string {
	b := make([]byte, len(data))
	copy(b, data)
	if order == "BADC" || order == "DCBA" {
		for i := 0; i+1 < len(b); i += 2 {
			b[i], b[i+1] = b[i+1], b[i]
		}
	}
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		b = b[:i]
	}
	return strings.TrimRight(string(b), " ")
}

// reorder 按字节序把原始数据转换为大端（ABCD）顺序。
//
//	ABCD: 大端（默认）
//	CDAB: 字交换（低字在前），常见于很多 PLC 的 32 位数
//	BADC: 字节交换
//	DCBA: 小端
func reorder(b []byte, order string) []byte {
	out := make([]byte, len(b))
	copy(out, b)
	if len(b) < 4 {
		if order == "BADC" || order == "DCBA" {
			if len(out) == 2 {
				out[0], out[1] = out[1], out[0]
			}
		}
		return out
	}
	switch order {
	case "CDAB":
		// 交换字的顺序
		words := len(b) / 2
		for i := 0; i < words; i++ {
			copy(out[i*2:i*2+2], b[(words-1-i)*2:(words-i)*2])
		}
	case "BADC":
		for i := 0; i+1 < len(b); i += 2 {
			out[i], out[i+1] = b[i+1], b[i]
		}
	case "DCBA":
		for i := range b {
			out[i] = b[len(b)-1-i]
		}
	}
	return out
}

// parseRegisterData 解析寄存器数据并做线性换算
func parseRegisterData(data []byte, reg config.ModbusRegister) (interface{}, model.DataType, error) {
	need := int(getRegisterCount(reg.DataType)) * 2
	if len(data) < need {
		return nil, "", fmt.Errorf("数据长度不足，需要%d字节", need)
	}
	b := reorder(data[:need], reg.ByteOrder)

	var raw float64
	var intVal int64
	var uintVal uint64
	isFloat, isUnsigned := false, false

	switch reg.DataType {
	case "uint16", "":
		uintVal = uint64(binary.BigEndian.Uint16(b))
		isUnsigned = true
	case "int16":
		intVal = int64(int16(binary.BigEndian.Uint16(b))) // #nosec G115 -- 按补码解释有符号寄存器
	case "uint32":
		uintVal = uint64(binary.BigEndian.Uint32(b))
		isUnsigned = true
	case "int32":
		intVal = int64(int32(binary.BigEndian.Uint32(b))) // #nosec G115 -- 按补码解释有符号寄存器
	case "uint64":
		uintVal = binary.BigEndian.Uint64(b)
		isUnsigned = true
	case "int64":
		intVal = int64(binary.BigEndian.Uint64(b)) // #nosec G115 -- 按补码解释有符号寄存器
	case "float32":
		raw = float64(math.Float32frombits(binary.BigEndian.Uint32(b)))
		isFloat = true
	case "float64":
		raw = math.Float64frombits(binary.BigEndian.Uint64(b))
		isFloat = true
	default:
		return nil, "", fmt.Errorf("不支持的数据类型: %s", reg.DataType)
	}

	scale := reg.Scale
	if scale == 0 {
		scale = 1
	}
	if isFloat {
		return raw*scale + reg.Offset, model.TypeFloat, nil
	}
	// 整数：没有换算时保持整数类型；有换算时输出浮点数，避免 23.5 被截断为 23
	if scale == 1 && reg.Offset == 0 {
		if isUnsigned {
			if uintVal > math.MaxInt64 {
				return float64(uintVal), model.TypeFloat, nil
			}
			return int64(uintVal), model.TypeInt, nil
		}
		return intVal, model.TypeInt, nil
	}
	if isUnsigned {
		return float64(uintVal)*scale + reg.Offset, model.TypeFloat, nil
	}
	return float64(intVal)*scale + reg.Offset, model.TypeFloat, nil
}

// Stop 停止适配器并等待采集协程退出
func (a *ModbusAdapter) Stop() error {
	a.mutex.Lock()
	if !a.running {
		a.mutex.Unlock()
		return nil
	}
	a.running = false
	close(a.stopCh)
	done := a.doneCh
	a.mutex.Unlock()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		log.Warn().Str("name", a.Name()).Msg("等待Modbus采集协程退出超时")
	}
	if a.BaseAdapter != nil {
		a.SetRunning(false)
	}
	return nil
}

// NewAdapter 创建一个新的Modbus适配器实例
func NewAdapter() southbound.Adapter {
	return &ModbusAdapter{}
}
