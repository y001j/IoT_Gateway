package modbus

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goburrow/modbus"
	"github.com/y001j/IoT_Gateway/internal/config"
	"github.com/y001j/IoT_Gateway/internal/model"
	"github.com/y001j/IoT_Gateway/internal/southbound"
)

// fakeClient 模拟一条总线上的 Modbus 从站：寄存器和线圈保存在内存中（顶层字段是 1 号从站的数据，
// 其他从站在 others 中），并记录请求次数
type fakeClient struct {
	modbus.Client // 未实现的方法调用时会 panic
	mu            sync.Mutex
	holding       map[uint16]uint16
	coils         map[uint16]bool
	others        map[byte]map[uint16]uint16
	slave         byte
	requests      int
	slaveRequests map[byte]int
	failWith      error
	slaveFail     map[byte]error // 指定从站返回的错误
	lastFC        int            // 最近一次写入使用的功能码
}

func newFakeClient() *fakeClient {
	return &fakeClient{holding: map[uint16]uint16{}, coils: map[uint16]bool{}, others: map[byte]map[uint16]uint16{},
		slave: 1, slaveRequests: map[byte]int{}, slaveFail: map[byte]error{}}
}

func (f *fakeClient) setSlave(id byte) {
	f.mu.Lock()
	f.slave = id
	f.mu.Unlock()
}

func (f *fakeClient) begin() error {
	f.requests++
	f.slaveRequests[f.slave]++
	if f.failWith != nil {
		return f.failWith
	}
	return f.slaveFail[f.slave]
}

func (f *fakeClient) readRegs(addr, qty uint16) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(); err != nil {
		return nil, err
	}
	regs := f.holding
	if f.slave != 1 {
		regs = f.others[f.slave]
	}
	out := make([]byte, int(qty)*2)
	for i := uint16(0); i < qty; i++ {
		binary.BigEndian.PutUint16(out[i*2:], regs[addr+i])
	}
	return out, nil
}
func (f *fakeClient) ReadHoldingRegisters(a, q uint16) ([]byte, error) { return f.readRegs(a, q) }
func (f *fakeClient) ReadInputRegisters(a, q uint16) ([]byte, error)   { return f.readRegs(a, q) }
func (f *fakeClient) readBits(addr, qty uint16) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(); err != nil {
		return nil, err
	}
	out := make([]byte, (qty+7)/8)
	for i := uint16(0); i < qty; i++ {
		if f.coils[addr+i] {
			out[i/8] |= 1 << (i % 8)
		}
	}
	return out, nil
}
func (f *fakeClient) ReadCoils(a, q uint16) ([]byte, error) { return f.readBits(a, q) }

// 写入：记录使用的功能码，便于检查 FC06/FC16 的选择
func (f *fakeClient) regsFor() map[uint16]uint16 {
	if f.slave == 1 {
		return f.holding
	}
	if f.others[f.slave] == nil {
		f.others[f.slave] = map[uint16]uint16{}
	}
	return f.others[f.slave]
}
func (f *fakeClient) WriteSingleCoil(addr, v uint16) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(); err != nil {
		return nil, err
	}
	f.lastFC = 5
	f.coils[addr] = v == 0xFF00
	return nil, nil
}
func (f *fakeClient) WriteSingleRegister(addr, v uint16) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(); err != nil {
		return nil, err
	}
	f.lastFC = 6
	f.regsFor()[addr] = v
	return nil, nil
}
func (f *fakeClient) WriteMultipleRegisters(addr, qty uint16, data []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(); err != nil {
		return nil, err
	}
	f.lastFC = 16
	regs := f.regsFor()
	for i := uint16(0); i < qty; i++ {
		regs[addr+i] = binary.BigEndian.Uint16(data[i*2:])
	}
	return nil, nil
}
func (f *fakeClient) ReadDiscreteInputs(a, q uint16) ([]byte, error) { return f.readBits(a, q) }

type fakeHandler struct {
	connectErr error
	connects   int32
	closes     int32
}

func (h *fakeHandler) Connect() error { atomic.AddInt32(&h.connects, 1); return h.connectErr }
func (h *fakeHandler) Close() error   { atomic.AddInt32(&h.closes, 1); return nil }

func reg(addr uint16, typ, dt, key string) register {
	return register{
		ModbusRegister: config.ModbusRegister{Address: addr, Type: typ, DataType: dt, DeviceID: "plc", Key: key, Scale: 1, ByteOrder: "ABCD"},
		slaveID:        1,
		interval:       20 * time.Millisecond,
	}
}

func TestParseRegisterDataScaling(t *testing.T) {
	be16 := func(v uint16) []byte { b := make([]byte, 2); binary.BigEndian.PutUint16(b, v); return b }

	// 回归：scale 未配置（0）时以前所有读数都等于 offset
	r := config.ModbusRegister{DataType: "uint16"}
	v, typ, err := parseRegisterData(be16(1234), r)
	if err != nil || v.(int64) != 1234 || typ != model.TypeInt {
		t.Fatalf("未配置 scale 时应返回原值: %v %v %v", v, typ, err)
	}

	// 回归：整数乘小数系数以前被截断（235*0.1 = 23）
	r = config.ModbusRegister{DataType: "int16", Scale: 0.1}
	v, typ, _ = parseRegisterData(be16(235), r)
	if typ != model.TypeFloat || math.Abs(v.(float64)-23.5) > 1e-9 {
		t.Fatalf("带小数系数应输出浮点数 23.5, got %v (%s)", v, typ)
	}

	// 负数与 offset
	r = config.ModbusRegister{DataType: "int16", Scale: 1, Offset: -40}
	v, _, _ = parseRegisterData(be16(uint16(0xFFFF)), r) // -1
	if v.(float64) != -41 {
		t.Fatalf("int16 -1 + offset -40 = %v", v)
	}

	// 32/64 位与浮点
	b32 := make([]byte, 4)
	binary.BigEndian.PutUint32(b32, math.Float32bits(12.5))
	v, typ, _ = parseRegisterData(b32, config.ModbusRegister{DataType: "float32"})
	if typ != model.TypeFloat || v.(float64) != 12.5 {
		t.Fatalf("float32 = %v", v)
	}
	binary.BigEndian.PutUint32(b32, uint32(0xFFFFFFFE))
	v, _, _ = parseRegisterData(b32, config.ModbusRegister{DataType: "int32"})
	if v.(int64) != -2 {
		t.Fatalf("int32 = %v", v)
	}
	v, _, _ = parseRegisterData(b32, config.ModbusRegister{DataType: "uint32"})
	if v.(int64) != 0xFFFFFFFE {
		t.Fatalf("uint32 = %v", v)
	}
	b64 := make([]byte, 8)
	binary.BigEndian.PutUint64(b64, math.Float64bits(-3.25))
	v, _, _ = parseRegisterData(b64, config.ModbusRegister{DataType: "float64"})
	if v.(float64) != -3.25 {
		t.Fatalf("float64 = %v", v)
	}
	binary.BigEndian.PutUint64(b64, math.MaxUint64)
	v, typ, _ = parseRegisterData(b64, config.ModbusRegister{DataType: "uint64"})
	if typ != model.TypeFloat {
		t.Fatalf("超出 int64 范围的 uint64 应输出浮点数, got %v %s", v, typ)
	}
	v, _, _ = parseRegisterData(b64, config.ModbusRegister{DataType: "int64"})
	if v.(int64) != -1 {
		t.Fatalf("int64 = %v", v)
	}

	if _, _, err := parseRegisterData([]byte{1}, config.ModbusRegister{DataType: "uint16"}); err == nil {
		t.Fatalf("数据不足应报错")
	}
	if _, _, err := parseRegisterData(be16(1), config.ModbusRegister{DataType: "int128"}); err == nil {
		t.Fatalf("不支持的数据类型应报错")
	}
}

func TestByteOrders(t *testing.T) {
	// 0x41480000 = float32(12.5)，按不同字节序排列
	cases := map[string][]byte{
		"ABCD": {0x41, 0x48, 0x00, 0x00},
		"CDAB": {0x00, 0x00, 0x41, 0x48},
		"BADC": {0x48, 0x41, 0x00, 0x00},
		"DCBA": {0x00, 0x00, 0x48, 0x41},
	}
	for order, raw := range cases {
		v, _, err := parseRegisterData(raw, config.ModbusRegister{DataType: "float32", ByteOrder: order})
		if err != nil || v.(float64) != 12.5 {
			t.Errorf("字节序 %s: got %v %v", order, v, err)
		}
	}
	// 16 位：BADC/DCBA 交换字节，CDAB 不变
	v, _, _ := parseRegisterData([]byte{0x34, 0x12}, config.ModbusRegister{DataType: "uint16", ByteOrder: "DCBA"})
	if v.(int64) != 0x1234 {
		t.Errorf("16 位小端 = %#x", v)
	}
	v, _, _ = parseRegisterData([]byte{0x12, 0x34}, config.ModbusRegister{DataType: "uint16", ByteOrder: "CDAB"})
	if v.(int64) != 0x1234 {
		t.Errorf("16 位 CDAB = %#x", v)
	}
}

func TestBuildReadGroupsMergesContiguous(t *testing.T) {
	regs := []register{
		reg(10, "holding_register", "float32", "a"), // 10-11
		reg(0, "holding_register", "uint16", "b"),   // 0
		reg(2, "holding_register", "uint32", "c"),   // 2-3
		reg(500, "holding_register", "uint16", "far"),
		reg(0, "coil", "", "c0"),
		reg(5, "coil", "", "c5"),
		reg(1, "input_register", "uint16", "ir"),
	}
	groups := buildReadGroups(regs, true, 10)
	// coil 1 组、holding 2 组（0-11 合并，500 单独）、input 1 组
	if len(groups) != 4 {
		t.Fatalf("分组数量 = %d: %+v", len(groups), groups)
	}
	var hold []*readGroup
	for _, g := range groups {
		if g.regType == "holding_register" {
			hold = append(hold, g)
		}
	}
	if len(hold) != 2 || hold[0].start != 0 || hold[0].count != 12 || len(hold[0].members) != 3 {
		t.Fatalf("holding 合并错误: %+v", hold)
	}
	if hold[1].start != 500 || hold[1].count != 1 {
		t.Fatalf("远处寄存器应单独读取: %+v", hold[1])
	}

	// 关闭合并后每个寄存器一组
	if n := len(buildReadGroups(regs, false, 10)); n != len(regs) {
		t.Fatalf("关闭合并后分组数 = %d", n)
	}

	// 单次读取不能超过 125 个寄存器
	var many []register
	for i := 0; i < 300; i++ {
		many = append(many, reg(uint16(i), "holding_register", "uint16", "k"))
	}
	for _, g := range buildReadGroups(many, true, 10) {
		if g.count > maxRegistersPerRead {
			t.Fatalf("单次读取 %d 个寄存器，超过协议上限", g.count)
		}
	}
}

func newTestAdapter(t *testing.T, regs []register) (*ModbusAdapter, *fakeClient, *fakeHandler) {
	t.Helper()
	fc := newFakeClient()
	fh := &fakeHandler{}
	a := &ModbusAdapter{
		BaseAdapter:     southbound.NewBaseAdapter("plc1", "modbus"),
		mode:            "tcp",
		interval:        20 * time.Millisecond,
		client:          fc,
		handler:         fh,
		setSlave:        fc.setSlave,
		registers:       regs,
		groups:          buildReadGroups(regs, true, 10),
		minBackoff:      30 * time.Millisecond,
		maxBackoff:      120 * time.Millisecond,
		failThreshold:   defaultSlaveFailThreshold,
		slaveMinBackoff: 100 * time.Millisecond,
		slaveMaxBackoff: 400 * time.Millisecond,
	}
	a.initSlaves()
	return a, fc, fh
}

// pollAll 立即采集全部分组（相当于以前的 pollOnce）
func (a *ModbusAdapter) pollAll(ch chan<- model.Point) error {
	reconnect, err := a.pollGroups(ch, a.groups, time.Now())
	if reconnect && err == nil {
		return errors.New("reconnect")
	}
	return err
}

func collect(ch chan model.Point) map[string]model.Point {
	out := map[string]model.Point{}
	for {
		select {
		case p := <-ch:
			out[p.Key] = p
		default:
			return out
		}
	}
}

func TestPollOnceReadsMergedGroup(t *testing.T) {
	regs := []register{
		reg(0, "holding_register", "uint16", "speed"),
		reg(1, "holding_register", "int16", "temp"),
		reg(2, "holding_register", "float32", "flow"),
		reg(3, "coil", "", "running"),
	}
	regs[1].Scale = 0.1
	a, fc, _ := newTestAdapter(t, regs)
	fc.holding[0] = 1500
	fc.holding[1] = 235
	bits := math.Float32bits(3.5)
	fc.holding[2] = uint16(bits >> 16)
	fc.holding[3] = uint16(bits)
	fc.coils[3] = true

	ch := make(chan model.Point, 10)
	if err := a.pollAll(ch); err != nil {
		t.Fatal(err)
	}
	if fc.requests != 2 {
		t.Fatalf("4 个寄存器应合并为 2 次请求（寄存器 + 线圈），实际 %d 次", fc.requests)
	}
	got := collect(ch)
	if got["speed"].Value.(int64) != 1500 || math.Abs(got["temp"].Value.(float64)-23.5) > 1e-9 ||
		got["flow"].Value.(float64) != 3.5 || got["running"].Value != true {
		t.Fatalf("读数错误: %+v", got)
	}
	temp := got["temp"]
	if v, _ := temp.GetTag("address"); v != "1" {
		t.Fatalf("address 标签 = %q", v)
	}
	if got["speed"].Timestamp.IsZero() {
		t.Fatalf("数据点应带采集时间")
	}
}

func TestPollReportsConnectionErrors(t *testing.T) {
	a, fc, _ := newTestAdapter(t, []register{reg(0, "holding_register", "uint16", "x")})
	fc.failWith = errors.New("read tcp: connection reset by peer")
	if reconnect, err := a.pollGroups(make(chan model.Point, 1), a.groups, time.Now()); !reconnect || err == nil {
		t.Fatalf("连接断开应要求重连: %v %v", reconnect, err)
	}
	fc.failWith = &modbus.ModbusError{FunctionCode: 3, ExceptionCode: modbus.ExceptionCodeIllegalDataAddress}
	if reconnect, err := a.pollGroups(make(chan model.Point, 1), a.groups, time.Now()); reconnect || err == nil {
		t.Fatalf("协议异常不应重连: %v %v", reconnect, err)
	}
	// 唯一的从站超时：和以前一样重建连接
	fc.failWith = errors.New("read tcp 1.2.3.4:502: i/o timeout")
	if reconnect, _ := a.pollGroups(make(chan model.Point, 1), a.groups, time.Now()); !reconnect {
		t.Fatalf("所有从站都无响应时应重连")
	}
}

func TestStartDoesNotBlockAndReconnectsWithBackoff(t *testing.T) {
	a, _, fh := newTestAdapter(t, []register{reg(0, "holding_register", "uint16", "x")})
	fh.connectErr = errors.New("dial tcp: connection refused")

	start := time.Now()
	if err := a.Start(context.Background(), make(chan model.Point, 10)); err != nil {
		t.Fatalf("设备不可达时 Start 不应失败: %v", err)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatalf("Start 被连接重试阻塞")
	}
	time.Sleep(300 * time.Millisecond)
	n := atomic.LoadInt32(&fh.connects)
	if n < 2 {
		t.Fatalf("应在后台重试连接, connects=%d", n)
	}
	// 退避：退避时间 30ms→60ms→120ms，300ms 内不应像采集间隔（20ms）那样每次都重试
	if n > 6 {
		t.Fatalf("重连没有退避, connects=%d", n)
	}
	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
	// 可以再次启动（以前重复 Start/Stop 会关闭已关闭的通道而 panic）
	fh.connectErr = nil
	ch := make(chan model.Point, 100)
	if err := a.Start(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(time.Second)
	select {
	case p := <-ch:
		if p.Key != "x" {
			t.Fatalf("unexpected point %+v", p)
		}
	case <-deadline:
		t.Fatalf("恢复连接后应采集到数据")
	}
	a.Stop()
	a.Stop() // 重复 Stop 安全
	if atomic.LoadInt32(&fh.closes) == 0 {
		t.Fatalf("停止时应关闭连接")
	}
}

func TestInitConfig(t *testing.T) {
	a := &ModbusAdapter{}
	err := a.Init(json.RawMessage(`{"name":"m","type":"modbus","host":"127.0.0.1","port":1502,
		"byte_order":"CDAB","registers":[{"address":1,"type":"holding_register","device_id":"d","key":"k"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if a.registers[0].Scale != 1 || a.registers[0].DataType != "uint16" || a.registers[0].ByteOrder != "CDAB" {
		t.Fatalf("寄存器默认值错误: %+v", a.registers[0])
	}
	if a.Name() != "m" || len(a.groups) != 1 {
		t.Fatalf("初始化结果错误")
	}

	rtu := &ModbusAdapter{}
	if err := rtu.Init(json.RawMessage(`{"name":"r","type":"modbus","protocol":"rtu","serial_port":"/dev/ttyUSB0",
		"registers":[{"address":1,"type":"coil","device_id":"d","key":"k"}]}`)); err != nil {
		t.Fatalf("RTU 模式应可初始化: %v", err)
	}
	bad := &ModbusAdapter{}
	if err := bad.Init(json.RawMessage(`{"name":"r","type":"modbus","protocol":"rtu",
		"registers":[{"address":1,"type":"coil","device_id":"d","key":"k"}]}`)); err == nil {
		t.Fatalf("RTU 缺少 serial_port 应报错")
	}
	noHost := &ModbusAdapter{}
	if err := noHost.Init(json.RawMessage(`{"name":"t","type":"modbus",
		"registers":[{"address":1,"type":"coil","device_id":"d","key":"k"}]}`)); err == nil {
		t.Fatalf("TCP 缺少 host 应报错")
	}
}

func TestClassifyError(t *testing.T) {
	tcp := &ModbusAdapter{mode: "tcp"}
	rtu := &ModbusAdapter{mode: "rtu"}
	for _, msg := range []string{"connection refused", "EOF", "broken pipe", "use of closed network connection", "open /dev/ttyUSB0: no such file or directory"} {
		if tcp.classifyError(errors.New(msg)) != errConnection {
			t.Errorf("%q 应视为连接错误", msg)
		}
	}
	for _, msg := range []string{"read tcp: i/o timeout", "serial: timeout", "modbus: response transaction id '3' does not match request '4'", "modbus: response crc 'x' does not match expected 'y'"} {
		if tcp.classifyError(errors.New(msg)) != errNoResponse {
			t.Errorf("%q 应视为从站无响应", msg)
		}
	}
	if rtu.classifyError(errors.New("unexpected EOF")) != errNoResponse || rtu.classifyError(errors.New("EOF")) != errNoResponse {
		t.Errorf("串口读到不完整的帧应视为从站无响应")
	}
	if tcp.classifyError(&modbus.ModbusError{ExceptionCode: modbus.ExceptionCodeIllegalDataAddress}) != errException {
		t.Errorf("异常码应单独分类")
	}
	if tcp.classifyError(&modbus.ModbusError{ExceptionCode: modbus.ExceptionCodeGatewayTargetDeviceFailedToRespond}) != errNoResponse {
		t.Errorf("网关目标无响应应视为从站无响应")
	}
}

func TestModbusRegistered(t *testing.T) {
	a, ok := southbound.Create("modbus")
	if !ok {
		t.Fatal("modbus 适配器应已注册")
	}
	if _, ok := a.(*ModbusAdapter); !ok {
		t.Fatalf("类型错误: %T", a)
	}
}

func TestInitValidation(t *testing.T) {
	cases := map[string]string{
		"缺少device_id": `"registers":[{"type":"coil","key":"k"}]`,
		"没有寄存器":       `"registers":[]`,
		"string缺少长度":  `"registers":[{"type":"holding_register","data_type":"string","device_id":"d","key":"k"}]`,
		"线圈用string":   `"registers":[{"type":"coil","data_type":"string","length":2,"device_id":"d","key":"k"}]`,
		"bit越界":       `"registers":[{"type":"holding_register","bit":16,"device_id":"d","key":"k"}]`,
		"浮点按位":        `"registers":[{"type":"holding_register","data_type":"float32","bit":1,"device_id":"d","key":"k"}]`,
		"线圈配置bit":     `"registers":[{"type":"coil","bit":1,"device_id":"d","key":"k"}]`,
	}
	for name, regs := range cases {
		t.Run(name, func(t *testing.T) {
			a := &ModbusAdapter{}
			if err := a.Init(json.RawMessage(`{"name":"m","type":"modbus","host":"h",` + regs + `}`)); err == nil {
				t.Fatalf("应初始化失败")
			}
		})
	}
	// 32 位按位可以取到 31
	a := &ModbusAdapter{}
	if err := a.Init(json.RawMessage(`{"name":"m","type":"modbus","host":"h","registers":[{"type":"holding_register","data_type":"uint32","bit":31,"device_id":"d","key":"k"}]}`)); err != nil {
		t.Fatal(err)
	}
}

func TestInitMultiSlaveConfig(t *testing.T) {
	a := &ModbusAdapter{}
	err := a.Init(json.RawMessage(`{"name":"bus","type":"modbus","protocol":"rtu","serial_port":"/dev/ttyUSB0",
		"interval":"2s","slave_id":1,"byte_order":"CDAB",
		"registers":[{"address":0,"type":"holding_register","device_id":"legacy","key":"a"}],
		"slaves":[
			{"slave_id":2,"device_id":"meter2","interval":"1s","byte_order":"ABCD","registers":[
				{"address":0,"type":"holding_register","data_type":"float32","key":"voltage"},
				{"address":100,"type":"holding_register","data_type":"uint32","key":"energy","interval":"1m"},
				{"address":200,"type":"holding_register","bit":3,"key":"alarm"},
				{"address":300,"type":"holding_register","data_type":"string","length":8,"key":"model","device_id":"meter2-info"}
			]},
			{"slave_id":3,"device_id":"meter3","registers":[{"address":0,"type":"input_register","key":"t"}]}
		]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(a.slaveOrder) != 3 || a.slaveOrder[0] != 1 || a.slaveOrder[2] != 3 {
		t.Fatalf("从站列表错误: %v", a.slaveOrder)
	}
	byKey := map[string]register{}
	for _, r := range a.registers {
		byKey[r.Key] = r
	}
	if r := byKey["a"]; r.slaveID != 1 || r.interval != 2*time.Second || r.ByteOrder != "CDAB" {
		t.Fatalf("顶层寄存器应属于 slave_id 并继承适配器配置: %+v", r)
	}
	if r := byKey["voltage"]; r.slaveID != 2 || r.DeviceID != "meter2" || r.interval != time.Second || r.ByteOrder != "ABCD" {
		t.Fatalf("从站寄存器应继承从站配置: %+v", r)
	}
	if r := byKey["energy"]; r.interval != time.Minute {
		t.Fatalf("寄存器 interval 应覆盖从站配置: %v", r.interval)
	}
	if r := byKey["model"]; r.DeviceID != "meter2-info" {
		t.Fatalf("寄存器 device_id 应覆盖从站配置: %v", r.DeviceID)
	}
	if r := byKey["t"]; r.interval != 2*time.Second || r.ByteOrder != "CDAB" {
		t.Fatalf("未配置时应使用适配器的周期和字节序: %+v", r)
	}
	// 分组：从站 1 一组；从站 2 按周期分为 1s（0-1、200、300-307 地址相距较远，各自一组）和 1m；从站 3 一组
	for _, g := range a.groups {
		for _, m := range g.members {
			if m.slaveID != g.slaveID || m.interval != g.interval || m.Type != g.regType {
				t.Fatalf("不同从站或周期的寄存器不能合并: %+v", g)
			}
		}
	}
	if a.groups[0].slaveID != 1 || a.groups[len(a.groups)-1].slaveID != 3 {
		t.Fatalf("分组应按从站排序")
	}
}

func TestParseBitAndString(t *testing.T) {
	bit := func(n int) *int { return &n }
	g := &readGroup{start: 0}
	raw := []byte{0x00, 0x08, 0x80, 0x00, 0x00, 0x01} // 寄存器0 = 0x0008，寄存器1-2 = 0x80000001
	r := reg(0, "holding_register", "uint16", "b3")
	r.Bit = bit(3)
	if v, typ, err := extractValue(raw, g, r); err != nil || v != true || typ != model.TypeBool {
		t.Fatalf("bit 3 = %v %v %v", v, typ, err)
	}
	r.Bit = bit(2)
	if v, _, _ := extractValue(raw, g, r); v != false {
		t.Fatalf("bit 2 = %v", v)
	}
	r32 := reg(1, "holding_register", "uint32", "b31")
	r32.Bit = bit(31)
	if v, _, _ := extractValue(raw, g, r32); v != true {
		t.Fatalf("uint32 bit 31 = %v", v)
	}
	r32.Bit = bit(0)
	if v, _, _ := extractValue(raw, g, r32); v != true {
		t.Fatalf("uint32 bit 0 = %v", v)
	}
	// 字交换：CDAB 下寄存器1-2 表示 0x00018000，bit 0 为 0、bit 16 为 1
	r32.ByteOrder = "CDAB"
	if v, _, _ := extractValue(raw, g, r32); v != false {
		t.Fatalf("CDAB bit 0 = %v", v)
	}
	r32.Bit = bit(16)
	if v, _, _ := extractValue(raw, g, r32); v != true {
		t.Fatalf("CDAB bit 16 = %v", v)
	}

	str := []byte("PM2200\x00\x00")
	rs := reg(0, "holding_register", "string", "model")
	rs.Length = 4
	if v, typ, err := extractValue(str, g, rs); err != nil || v != "PM2200" || typ != model.TypeString {
		t.Fatalf("string = %q %v %v", v, typ, err)
	}
	rs.ByteOrder = "BADC"
	if v, _, _ := extractValue([]byte("BAC  D  "), g, rs); v != "AB CD" {
		t.Fatalf("字节交换的字符串 = %q", v)
	}
	rs.Length = 10
	if _, _, err := extractValue(str, g, rs); err == nil {
		t.Fatalf("数据不足应报错")
	}
}

// 一台从站掉线时不能影响同一总线上的其他从站：本轮跳过它剩下的分组，连续失败后暂停，恢复后继续采集
func TestSlaveFaultIsolation(t *testing.T) {
	r1a := reg(0, "holding_register", "uint16", "a")
	r1b := reg(500, "holding_register", "uint16", "b") // 地址较远，单独一组
	r2 := reg(0, "holding_register", "uint16", "c")
	r2.slaveID, r2.DeviceID = 2, "dev2"
	a, fc, fh := newTestAdapter(t, []register{r1a, r1b, r2})
	fc.others[2] = map[uint16]uint16{0: 42}
	fc.slaveFail[1] = errors.New("read tcp: i/o timeout")

	now := time.Now()
	ch := make(chan model.Point, 10)
	reconnect, _ := a.pollGroups(ch, a.groups, now)
	if reconnect {
		t.Fatalf("还有从站在响应时不应重连")
	}
	if fc.slaveRequests[1] != 1 {
		t.Fatalf("从站 1 超时后本轮应跳过它的其他分组, 请求 %d 次", fc.slaveRequests[1])
	}
	if atomic.LoadInt32(&fh.closes) != 1 {
		t.Fatalf("超时后应重建底层连接，清掉迟到的响应")
	}
	got := collect(ch)
	if got["c"].Value.(int64) != 42 || len(got) != 1 {
		t.Fatalf("从站 2 应正常采集: %+v", got)
	}
	pc := got["c"]
	if v, _ := pc.GetTag("slave_id"); v != "2" {
		t.Fatalf("slave_id 标签 = %q", v)
	}

	// 连续 3 次失败后暂停
	a.pollGroups(ch, a.groups, now)
	a.pollGroups(ch, a.groups, now)
	if !a.slaves[1].offline || fc.slaveRequests[1] != 3 {
		t.Fatalf("连续失败后应标记离线: %+v, 请求 %d", a.slaves[1], fc.slaveRequests[1])
	}
	h, _ := a.Health()
	if h.Status != "degraded" {
		t.Fatalf("部分从站离线应为 degraded: %+v", h)
	}
	if a.ConnectionError() == nil {
		t.Fatalf("有从站离线时应报告连接异常")
	}
	a.pollGroups(ch, a.groups, now.Add(50*time.Millisecond))
	if fc.slaveRequests[1] != 3 {
		t.Fatalf("暂停期间不应再请求离线从站")
	}
	// 暂停到期后重试，仍失败则暂停时间翻倍
	a.pollGroups(ch, a.groups, now.Add(150*time.Millisecond))
	if fc.slaveRequests[1] != 4 || a.slaves[1].backoff != 200*time.Millisecond {
		t.Fatalf("到期后应重试一次并加倍暂停时间: 请求 %d, backoff %v", fc.slaveRequests[1], a.slaves[1].backoff)
	}
	// 恢复
	delete(fc.slaveFail, 1)
	fc.holding[0] = 7
	collect(ch)
	a.pollGroups(ch, a.groups, now.Add(time.Second))
	if a.slaves[1].offline || a.slaves[1].fails != 0 {
		t.Fatalf("恢复响应后应清除离线状态: %+v", a.slaves[1])
	}
	if got := collect(ch); got["a"].Value.(int64) != 7 || len(got) != 3 {
		t.Fatalf("恢复后应采集全部数据: %+v", got)
	}
	if h, _ := a.Health(); h.Status != "healthy" {
		t.Fatalf("全部恢复后应为 healthy: %+v", h)
	}
	if err := a.ConnectionError(); err != nil {
		t.Fatalf("恢复后应清除连接异常: %v", err)
	}

	// 异常码说明从站在线：不计入失败
	fc.slaveFail[2] = &modbus.ModbusError{FunctionCode: 3, ExceptionCode: modbus.ExceptionCodeIllegalDataAddress}
	for i := 0; i < 5; i++ {
		a.pollGroups(ch, a.groups, now.Add(2*time.Second))
	}
	if a.slaves[2].offline || a.slaves[2].fails != 0 {
		t.Fatalf("异常响应不应让从站离线: %+v", a.slaves[2])
	}
	if err := a.ConnectionError(); err != nil {
		t.Fatalf("异常码不算连接异常: %v", err)
	}
}

func TestPerRegisterIntervals(t *testing.T) {
	fast := reg(0, "holding_register", "uint16", "fast")
	slow := reg(1, "holding_register", "uint16", "slow")
	fast.interval = 20 * time.Millisecond
	slow.interval = 200 * time.Millisecond
	a, _, _ := newTestAdapter(t, []register{fast, slow})
	if len(a.groups) != 2 {
		t.Fatalf("不同周期的寄存器应分开读取: %d", len(a.groups))
	}
	ch := make(chan model.Point, 1000)
	if err := a.Start(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	time.Sleep(430 * time.Millisecond)
	a.Stop()
	counts := map[string]int{}
	for len(ch) > 0 {
		counts[(<-ch).Key]++
	}
	// 430ms 内：fast 约 22 次，slow 3 次（0、200、400ms）
	if counts["slow"] < 2 || counts["slow"] > 4 {
		t.Fatalf("slow 采集次数 = %d", counts["slow"])
	}
	if counts["fast"] < 10 {
		t.Fatalf("fast 采集次数 = %d", counts["fast"])
	}
}
