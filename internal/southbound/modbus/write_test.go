package modbus

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/goburrow/modbus"
	"github.com/y001j/iot-gateway/internal/southbound"
)

// newWriteAdapter 用真实的 Init 构造（校验写入配置），再换成模拟的客户端
func newWriteAdapter(t *testing.T, registers string) (*ModbusAdapter, *fakeClient) {
	t.Helper()
	a := &ModbusAdapter{}
	if err := a.Init(json.RawMessage(`{"name":"plc","type":"modbus","host":"h","slaves":[{"slave_id":1,"device_id":"plc","registers":` + registers + `}]}`)); err != nil {
		t.Fatal(err)
	}
	fc := newFakeClient()
	a.client = fc
	a.setSlave = fc.setSlave
	a.handler = &fakeHandler{}
	a.connected.Store(true)
	return a, fc
}

func TestWriteValueEncoding(t *testing.T) {
	a, fc := newWriteAdapter(t, `[
		{"address":0,"type":"holding_register","data_type":"int16","key":"i16","writable":true},
		{"address":1,"type":"holding_register","data_type":"uint16","scale":0.1,"key":"setpoint","writable":true,"min":0,"max":100},
		{"address":2,"type":"holding_register","data_type":"float32","byte_order":"CDAB","key":"f32","writable":true},
		{"address":4,"type":"holding_register","data_type":"uint64","key":"u64","writable":true},
		{"address":8,"type":"holding_register","data_type":"string","length":3,"key":"name","writable":true},
		{"address":11,"type":"holding_register","data_type":"uint16","key":"fc16","writable":true,"write_multiple":true},
		{"address":12,"type":"holding_register","data_type":"int32","offset":-40,"key":"temp","writable":true},
		{"address":20,"type":"holding_register","key":"readonly"},
		{"address":0,"type":"coil","key":"pump","writable":true}
	]`)
	ctx := context.Background()
	write := func(key string, v interface{}) error { return a.WritePoint(ctx, "plc", key, v) }

	if err := write("i16", -2.0); err != nil || fc.holding[0] != 0xFFFE || fc.lastFC != 6 {
		t.Fatalf("int16 -2: %v %#x fc=%d", err, fc.holding[0], fc.lastFC)
	}
	// 反向换算：23.5 / 0.1 = 235
	if err := write("setpoint", 23.5); err != nil || fc.holding[1] != 235 {
		t.Fatalf("setpoint: %v %d", err, fc.holding[1])
	}
	if err := write("f32", json.Number("12.5")); err != nil {
		t.Fatal(err)
	}
	if fc.holding[2] != 0x0000 || fc.holding[3] != 0x4148 || fc.lastFC != 16 {
		t.Fatalf("float32 CDAB: %#x %#x fc=%d", fc.holding[2], fc.holding[3], fc.lastFC)
	}
	// 64 位整数精确写入（超过 2^53）
	if err := write("u64", json.Number("18446744073709551615")); err != nil {
		t.Fatal(err)
	}
	for i := uint16(4); i < 8; i++ {
		if fc.holding[i] != 0xFFFF {
			t.Fatalf("uint64 最大值写入错误: %#x", fc.holding[i])
		}
	}
	if err := write("name", "ABC"); err != nil || fc.holding[8] != 0x4142 || fc.holding[9] != 0x4300 || fc.holding[10] != 0 {
		t.Fatalf("string: %v %#x %#x %#x", err, fc.holding[8], fc.holding[9], fc.holding[10])
	}
	if err := write("fc16", 7); err != nil || fc.lastFC != 16 || fc.holding[11] != 7 {
		t.Fatalf("write_multiple 应使用 FC16: %v fc=%d", err, fc.lastFC)
	}
	// offset：-10 - (-40) = 30
	if err := write("temp", "-10"); err != nil || fc.holding[12] != 0 || fc.holding[13] != 30 {
		t.Fatalf("offset: %v %d %d", err, fc.holding[12], fc.holding[13])
	}
	if err := write("pump", "on"); err != nil || !fc.coils[0] || fc.lastFC != 5 {
		t.Fatalf("coil: %v %v", err, fc.coils[0])
	}
	if err := write("pump", false); err != nil || fc.coils[0] {
		t.Fatalf("coil off: %v", err)
	}

	before := fc.requests
	for name, c := range map[string]struct {
		key string
		v   interface{}
	}{
		"超出上限":     {"setpoint", 100.5},
		"低于下限":     {"setpoint", -1},
		"int16溢出":  {"i16", 40000},
		"整数写小数":    {"i16", 1.5},
		"非数值":      {"i16", "abc"},
		"字符串过长":    {"name", "ABCDEFG"},
		"字符串类型":    {"name", 12},
		"开关量非法":    {"pump", 2},
		"uint64负数": {"u64", json.Number("-1")},
		"NaN":      {"f32", math.NaN()},
	} {
		if err := write(c.key, c.v); !errors.Is(err, southbound.ErrInvalidValue) {
			t.Errorf("%s: 应返回 ErrInvalidValue, got %v", name, err)
		}
	}
	if fc.requests != before {
		t.Fatalf("非法的值不应发出请求")
	}
	if err := write("readonly", 1); !errors.Is(err, southbound.ErrPointNotWritable) {
		t.Fatalf("未声明 writable 的寄存器不能写: %v", err)
	}
	if err := a.WritePoint(ctx, "other", "i16", 1); !errors.Is(err, southbound.ErrPointNotWritable) {
		t.Fatalf("其他设备不能写: %v", err)
	}

	pts := a.WritablePoints()
	if len(pts) != 8 {
		t.Fatalf("可写数据点数量 = %d", len(pts))
	}
	types := map[string]string{}
	for _, p := range pts {
		types[p.Key] = p.DataType
	}
	if types["i16"] != "int" || types["setpoint"] != "float" || types["name"] != "string" || types["pump"] != "bool" {
		t.Fatalf("数据类型: %v", types)
	}
}

func TestWriteBitReadModifyWrite(t *testing.T) {
	a, fc := newWriteAdapter(t, `[
		{"address":5,"type":"holding_register","bit":3,"key":"b3","writable":true},
		{"address":6,"type":"holding_register","data_type":"uint32","byte_order":"CDAB","bit":16,"key":"b16","writable":true}
	]`)
	fc.holding[5] = 0x8001
	if err := a.WritePoint(context.Background(), "plc", "b3", true); err != nil {
		t.Fatal(err)
	}
	if fc.holding[5] != 0x8009 {
		t.Fatalf("置位后应保留其他位: %#x", fc.holding[5])
	}
	if err := a.WritePoint(context.Background(), "plc", "b3", 0); err != nil || fc.holding[5] != 0x8001 {
		t.Fatalf("清位: %v %#x", err, fc.holding[5])
	}
	// CDAB：低字在前，bit 16 是高字（第二个寄存器）的最低位，与读取时的解释一致
	if err := a.WritePoint(context.Background(), "plc", "b16", true); err != nil {
		t.Fatal(err)
	}
	if fc.holding[6] != 0 || fc.holding[7] != 0x0001 {
		t.Fatalf("CDAB bit 16: %#x %#x", fc.holding[6], fc.holding[7])
	}
}

func TestWriteErrorsAndRefresh(t *testing.T) {
	a, fc := newWriteAdapter(t, `[{"address":0,"type":"holding_register","key":"x","writable":true}]`)
	ctx := context.Background()

	a.connected.Store(false)
	if err := a.WritePoint(ctx, "plc", "x", 1); !errors.Is(err, southbound.ErrNotConnected) {
		t.Fatalf("未连接: %v", err)
	}
	a.connected.Store(true)

	// 写入成功后通知采集协程立即重新采集
	if err := a.WritePoint(ctx, "plc", "x", 1); err != nil {
		t.Fatal(err)
	}
	select {
	case g := <-a.refreshCh:
		if g != a.groups[0] {
			t.Fatalf("应刷新寄存器所在的分组")
		}
	default:
		t.Fatalf("写入后应触发重新采集")
	}

	fc.failWith = &modbus.ModbusError{FunctionCode: 6, ExceptionCode: modbus.ExceptionCodeIllegalDataValue}
	if err := a.WritePoint(ctx, "plc", "x", 1); err == nil || !a.connected.Load() {
		t.Fatalf("设备拒绝写入应返回错误且不断开连接: %v", err)
	}
	fc.failWith = errors.New("write tcp: broken pipe")
	if err := a.WritePoint(ctx, "plc", "x", 1); err == nil || a.connected.Load() {
		t.Fatalf("连接断开应标记为未连接: %v", err)
	}

	// 总线被占用时按 ctx 超时放弃
	a.connected.Store(true)
	fc.failWith = nil
	a.lockBus()
	tctx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if err := a.WritePoint(tctx, "plc", "x", 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("应等待总线超时: %v", err)
	}
	a.unlockBus()
}

func TestWriteConfigValidation(t *testing.T) {
	for name, regs := range map[string]string{
		"输入寄存器可写":  `[{"address":0,"type":"input_register","key":"k","writable":true}]`,
		"离散输入可写":   `[{"address":0,"type":"discrete_input","key":"k","writable":true}]`,
		"min大于max": `[{"address":0,"type":"holding_register","key":"k","writable":true,"min":10,"max":1}]`,
		"重复的可写点":   `[{"address":0,"type":"holding_register","key":"k","writable":true},{"address":1,"type":"holding_register","key":"k","writable":true}]`,
	} {
		t.Run(name, func(t *testing.T) {
			a := &ModbusAdapter{}
			err := a.Init(json.RawMessage(`{"name":"plc","type":"modbus","host":"h","slaves":[{"slave_id":1,"device_id":"d","registers":` + regs + `}]}`))
			if err == nil {
				t.Fatalf("应初始化失败")
			}
		})
	}
}

type readbackClient struct {
	*fakeClient
	raw []byte
	err error
}

func (c *readbackClient) ReadHoldingRegisters(uint16, uint16) ([]byte, error) {
	return c.raw, c.err
}

func TestWritePointVerifiedDistinguishesReadbackOutcomes(t *testing.T) {
	a, fc := newWriteAdapter(t, `[{"address":2,"type":"holding_register","key":"sp","writable":true}]`)
	ctx := context.Background()
	for _, test := range []struct {
		name, want string
		raw        []byte
		err        error
	}{
		{name: "match", want: southbound.WriteVerified, raw: []byte{0, 12}},
		{name: "mismatch", want: southbound.WriteMismatch, raw: []byte{0, 13}},
		{name: "read timeout after acknowledgment", want: southbound.WriteAcknowledged, err: errors.New("i/o timeout")},
	} {
		t.Run(test.name, func(t *testing.T) {
			a.client = &readbackClient{fakeClient: fc, raw: test.raw, err: test.err}
			r, err := a.WritePointVerified(ctx, "plc", "sp", 12)
			if err != nil || r.Status != test.want || (r.ReadAt == nil) != (test.err != nil) {
				t.Fatalf("write result: %+v, %v", r, err)
			}
		})
	}
	fc.failWith = errors.New("i/o timeout")
	r, err := a.WritePointVerified(ctx, "plc", "sp", 12)
	if err == nil || r.Status != southbound.WriteUnknown {
		t.Fatalf("a missing write response must remain uncertain: %+v, %v", r, err)
	}
}
