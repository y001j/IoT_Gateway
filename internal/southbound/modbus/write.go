package modbus

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/y001j/iot-gateway/internal/southbound"
)

var _ southbound.Writer = (*ModbusAdapter)(nil)

type registerPointID struct{ deviceID, key string }

func pointKey(deviceID, key string) registerPointID { return registerPointID{deviceID, key} }

var errBeforeModbusWrite = errors.New("命令尚未下发")

// initWrite 建立可写寄存器索引并校验写入配置
func (a *ModbusAdapter) initWrite() error {
	a.busSem = make(chan struct{}, 1)
	a.refreshCh = make(chan *readGroup, 16)
	a.writables = map[registerPointID]register{}
	a.groupOf = map[registerPointID]*readGroup{}
	pointCounts := make(map[registerPointID]int)
	for _, r := range a.registers {
		pointCounts[pointKey(r.DeviceID, r.Key)]++
	}
	for _, g := range a.groups {
		for _, m := range g.members {
			a.groupOf[pointKey(m.DeviceID, m.Key)] = g
		}
	}
	for _, r := range a.registers {
		if !r.Writable {
			continue
		}
		where := fmt.Sprintf("从站 %d 寄存器 %s(地址 %d)", r.slaveID, r.Key, r.Address)
		if r.Type != "coil" && r.Type != "holding_register" {
			return fmt.Errorf("%s: 只有 coil 和 holding_register 可以写入", where)
		}
		if r.Min != nil && r.Max != nil && *r.Min > *r.Max {
			return fmt.Errorf("%s: min 大于 max", where)
		}
		k := pointKey(r.DeviceID, r.Key)
		if pointCounts[k] > 1 {
			return fmt.Errorf("%s: 设备 %s 的 %s 映射到多个寄存器，写入目标不明确", where, r.DeviceID, r.Key)
		}
		a.writables[k] = r
	}
	return nil
}

// lockBus / unlockBus 总线锁。busSem 为 nil（测试中直接构造的适配器）时不加锁
func (a *ModbusAdapter) lockBus() {
	if a.busSem != nil {
		a.busSem <- struct{}{}
	}
}

func (a *ModbusAdapter) unlockBus() {
	if a.busSem != nil {
		<-a.busSem
	}
}

// lockBusCtx 等待总线锁，ctx 结束时放弃（采集一轮最多占用一个请求的超时时间）
func (a *ModbusAdapter) lockBusCtx(ctx context.Context) error {
	if a.busSem == nil {
		return nil
	}
	select {
	case a.busSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func registerDataType(r register) string {
	switch {
	case r.Type == "coil" || r.Type == "discrete_input" || r.Bit != nil:
		return "bool"
	case r.DataType == "string":
		return "string"
	case r.DataType != "float32" && r.DataType != "float64" && r.Scale == 1 && r.Offset == 0:
		return "int"
	default:
		return "float"
	}
}

// ConfiguredPoints 包括只读点位，适配器未连接时也可使用。
func (a *ModbusAdapter) ConfiguredPoints() []southbound.ConfiguredPoint {
	out := make([]southbound.ConfiguredPoint, 0, len(a.registers))
	for _, r := range a.registers {
		out = append(out, southbound.ConfiguredPoint{DeviceID: r.DeviceID, Key: r.Key,
			DataType: registerDataType(r), Interval: r.interval, Writable: r.Writable, Description: r.Description})
	}
	return out
}

// WritablePoints 返回配置为可写的数据点。
func (a *ModbusAdapter) WritablePoints() []southbound.WritablePoint {
	out := make([]southbound.WritablePoint, 0, len(a.writables))
	for _, r := range a.registers {
		if r.Writable {
			out = append(out, southbound.WritablePoint{Adapter: a.Name(), DeviceID: r.DeviceID, Key: r.Key,
				DataType: registerDataType(r), Min: r.Min, Max: r.Max, Description: r.Description})
		}
	}
	return out
}

// WritePoint 保留原有的单次写入接口。
func (a *ModbusAdapter) WritePoint(ctx context.Context, deviceID, key string, value interface{}) error {
	_, err := a.writePoint(ctx, deviceID, key, value, false)
	return err
}

func (a *ModbusAdapter) WritePointVerified(ctx context.Context, deviceID, key string, value interface{}) (southbound.WriteResult, error) {
	return a.writePoint(ctx, deviceID, key, value, true)
}

func (a *ModbusAdapter) writePoint(ctx context.Context, deviceID, key string, value interface{}, verify bool) (southbound.WriteResult, error) {
	result := southbound.WriteResult{Status: southbound.WriteFailed}
	r, ok := a.writables[pointKey(deviceID, key)]
	if !ok {
		return result, fmt.Errorf("%w: %s/%s", southbound.ErrPointNotWritable, deviceID, key)
	}
	var op func() error
	var expected []byte
	var expectedBit bool
	switch {
	case r.Type == "coil" || r.Bit != nil:
		b, err := toBool(value)
		if err != nil {
			return result, err
		}
		expectedBit = b
		if r.Type == "coil" {
			v := uint16(0)
			if b {
				v = 0xFF00
			}
			op = func() error { _, err := a.client.WriteSingleCoil(r.Address, v); return err }
		} else {
			op = func() error { return a.writeBit(ctx, r, b) }
		}
	default:
		data, err := encodeRegisterValue(r, value)
		if err != nil {
			return result, err
		}
		expected = data
		op = func() error { return a.writeRegisters(r, data) }
	}

	if err := a.lockBusCtx(ctx); err != nil {
		return result, fmt.Errorf("等待总线超时: %w", err)
	}
	defer a.unlockBus()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if !a.connected.Load() {
		return result, southbound.ErrNotConnected
	}
	if a.setSlave != nil {
		a.setSlave(r.slaveID)
	}
	if err := op(); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return result, err
		}
		if a.handleWriteIOError(err) != errException && !errors.Is(err, errBeforeModbusWrite) {
			result.Status = southbound.WriteUnknown
		}
		return result, err
	}
	result.Status = southbound.WriteAcknowledged
	if verify {
		if ctx.Err() != nil {
			result.Detail = "设备已应答，读回前请求超时"
		} else {
			result = a.verifyWrite(r, expected, expectedBit)
		}
	}
	if g := a.groupOf[pointKey(deviceID, key)]; g != nil && a.refreshCh != nil {
		select {
		case a.refreshCh <- g:
		default:
		}
	}
	return result, nil
}

func (a *ModbusAdapter) handleWriteIOError(err error) errKind {
	kind := a.classifyError(err)
	switch kind {
	case errConnection:
		a.closeConn()
	case errNoResponse:
		a.resetTransport()
	}
	return kind
}

func (a *ModbusAdapter) verifyWrite(r register, expected []byte, expectedBit bool) southbound.WriteResult {
	result := southbound.WriteResult{Status: southbound.WriteAcknowledged}
	g := readGroup{regType: r.Type, start: r.Address, count: registerWidth(r.ModbusRegister)}
	raw, err := a.readGroup(&g)
	if err != nil {
		a.handleWriteIOError(err)
		result.Detail = "设备已应答，读回失败: " + err.Error()
		return result
	}
	value, _, err := extractValue(raw, &g, r)
	if err != nil {
		result.Detail = err.Error()
		return result
	}
	at := time.Now()
	result.ReadAt = &at
	result.ReadValue = value
	// 比较实际写入的寄存器字节，保留缩放、舍入及浮点编码的语义。
	match := len(raw) >= len(expected) && bytes.Equal(raw[:len(expected)], expected)
	if expected == nil {
		match = value == expectedBit
	}
	result.Status = southbound.WriteMismatch
	if match {
		result.Status = southbound.WriteVerified
	}
	return result
}

// writeRegisters 写保持寄存器：单个 16 位寄存器默认用 FC06，其余用 FC16
func (a *ModbusAdapter) writeRegisters(r register, data []byte) error {
	if len(data) == 2 && !r.WriteMultiple {
		_, err := a.client.WriteSingleRegister(r.Address, binary.BigEndian.Uint16(data))
		return err
	}
	_, err := a.client.WriteMultipleRegisters(r.Address, uint16(len(data)/2), data) // #nosec G115 -- 最多 125 个寄存器
	return err
}

// writeBit 读-改-写：读出寄存器，修改指定的位后写回（调用方持有总线锁，期间不会有其他请求插入）
func (a *ModbusAdapter) writeBit(ctx context.Context, r register, on bool) error {
	width := getRegisterCount(r.DataType)
	raw, err := a.client.ReadHoldingRegisters(r.Address, width)
	if err != nil {
		return fmt.Errorf("%w: %w", errBeforeModbusWrite, err)
	}
	if len(raw) < int(width)*2 {
		return fmt.Errorf("%w: 读取寄存器返回的数据长度不足", errBeforeModbusWrite)
	}
	b := reorder(raw[:int(width)*2], r.ByteOrder) // 转为大端
	var v uint64
	switch width {
	case 1:
		v = uint64(binary.BigEndian.Uint16(b))
	case 2:
		v = uint64(binary.BigEndian.Uint32(b))
	default:
		v = binary.BigEndian.Uint64(b)
	}
	mask := uint64(1) << uint(*r.Bit) // #nosec G115 -- bit 已在初始化时校验
	if on {
		v |= mask
	} else {
		v &^= mask
	}
	out := make([]byte, int(width)*2)
	switch width {
	case 1:
		binary.BigEndian.PutUint16(out, uint16(v)) // #nosec G115 -- 来自 16 位寄存器
	case 2:
		binary.BigEndian.PutUint32(out, uint32(v)) // #nosec G115 -- 来自 32 位寄存器
	default:
		binary.BigEndian.PutUint64(out, v)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return a.writeRegisters(r, reorder(out, r.ByteOrder))
}

// encodeRegisterValue 把工程值转换为寄存器的线上字节（已按字节序排列）
func encodeRegisterValue(r register, value interface{}) ([]byte, error) {
	if r.DataType == "string" {
		s, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("%w: %s 需要字符串", southbound.ErrInvalidValue, r.Key)
		}
		n := int(r.Length) * 2
		if len(s) > n {
			return nil, fmt.Errorf("%w: 字符串最长 %d 字节", southbound.ErrInvalidValue, n)
		}
		b := make([]byte, n) // 不足部分补 \0
		copy(b, s)
		if r.ByteOrder == "BADC" || r.ByteOrder == "DCBA" {
			for i := 0; i+1 < n; i += 2 {
				b[i], b[i+1] = b[i+1], b[i]
			}
		}
		return b, nil
	}

	f, exact, err := toNumber(value)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", southbound.ErrInvalidValue, r.Key, err)
	}
	if r.Min != nil && f < *r.Min {
		return nil, fmt.Errorf("%w: %v 小于下限 %v", southbound.ErrInvalidValue, f, *r.Min)
	}
	if r.Max != nil && f > *r.Max {
		return nil, fmt.Errorf("%w: %v 大于上限 %v", southbound.ErrInvalidValue, f, *r.Max)
	}
	scale := r.Scale
	if scale == 0 {
		scale = 1
	}
	identity := scale == 1 && r.Offset == 0
	raw := (f - r.Offset) / scale

	be := make([]byte, int(getRegisterCount(r.DataType))*2)
	switch r.DataType {
	case "float32":
		if math.Abs(raw) > math.MaxFloat32 {
			return nil, fmt.Errorf("%w: %v 超出 float32 范围", southbound.ErrInvalidValue, raw)
		}
		binary.BigEndian.PutUint32(be, math.Float32bits(float32(raw)))
	case "float64":
		binary.BigEndian.PutUint64(be, math.Float64bits(raw))
	default:
		var iv int64
		var uv uint64
		signed := strings.HasPrefix(r.DataType, "int")
		// 没有换算的 64 位整数使用精确值（float64 只能精确表示 2^53 以内的整数）
		if identity && exact != "" {
			if signed {
				if iv, err = strconv.ParseInt(exact, 10, 64); err != nil {
					return nil, fmt.Errorf("%w: %s 超出 %s 范围", southbound.ErrInvalidValue, exact, r.DataType)
				}
			} else if uv, err = strconv.ParseUint(exact, 10, 64); err != nil {
				return nil, fmt.Errorf("%w: %s 超出 %s 范围", southbound.ErrInvalidValue, exact, r.DataType)
			}
		} else {
			if identity && raw != math.Trunc(raw) {
				return nil, fmt.Errorf("%w: %s 是整数寄存器，不能写入 %v", southbound.ErrInvalidValue, r.Key, f)
			}
			raw = math.Round(raw) // 有换算时取最接近的整数
			lo, hi := intRange(r.DataType)
			if math.IsNaN(raw) || raw < lo || raw > hi {
				return nil, fmt.Errorf("%w: 换算后的值 %v 超出 %s 范围", southbound.ErrInvalidValue, raw, r.DataType)
			}
			if signed {
				iv = int64(raw)
			} else {
				uv = uint64(raw)
			}
		}
		if signed {
			lo, hi := intRange(r.DataType)
			if float64(iv) < lo || float64(iv) > hi {
				return nil, fmt.Errorf("%w: %d 超出 %s 范围", southbound.ErrInvalidValue, iv, r.DataType)
			}
			uv = uint64(iv) // #nosec G115 -- 按补码写入有符号寄存器
		} else if _, hi := intRange(r.DataType); r.DataType != "uint64" && float64(uv) > hi {
			return nil, fmt.Errorf("%w: %d 超出 %s 范围", southbound.ErrInvalidValue, uv, r.DataType)
		}
		switch len(be) {
		case 2:
			binary.BigEndian.PutUint16(be, uint16(uv)) // #nosec G115 -- 已检查范围（有符号数取低 16 位补码）
		case 4:
			binary.BigEndian.PutUint32(be, uint32(uv)) // #nosec G115 -- 已检查范围（有符号数取低 32 位补码）
		default:
			binary.BigEndian.PutUint64(be, uv)
		}
	}
	return reorder(be, r.ByteOrder), nil
}

func intRange(dataType string) (float64, float64) {
	switch dataType {
	case "int16":
		return math.MinInt16, math.MaxInt16
	case "uint32":
		return 0, math.MaxUint32
	case "int32":
		return math.MinInt32, math.MaxInt32
	case "uint64":
		return 0, math.MaxUint64
	case "int64":
		return math.MinInt64, math.MaxInt64
	default: // uint16
		return 0, math.MaxUint16
	}
}

// toNumber 解析数值。exact 为整数的十进制原文（来自整数类型、json.Number 或整数字符串），用于 64 位整数的精确写入
func toNumber(v interface{}) (float64, string, error) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, "", fmt.Errorf("不是有效的数值")
		}
		if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
			return x, strconv.FormatInt(int64(x), 10), nil
		}
		return x, "", nil
	case float32:
		return toNumber(float64(x))
	case int:
		return float64(x), strconv.Itoa(x), nil
	case int64:
		return float64(x), strconv.FormatInt(x, 10), nil
	case uint64:
		return float64(x), strconv.FormatUint(x, 10), nil
	case bool:
		if x {
			return 1, "1", nil
		}
		return 0, "0", nil
	case json.Number:
		return toNumber(string(x))
	case string:
		s := strings.TrimSpace(x)
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, "", fmt.Errorf("%q 不是数值", x)
		}
		if _, err := strconv.ParseInt(s, 10, 64); err == nil {
			return f, s, nil
		}
		if _, err := strconv.ParseUint(s, 10, 64); err == nil {
			return f, s, nil
		}
		return f, "", nil
	}
	return 0, "", fmt.Errorf("不支持的类型 %T", v)
}

// toBool 解析开关量：布尔值、0/1，或 true/false/on/off 字符串
func toBool(v interface{}) (bool, error) {
	switch x := v.(type) {
	case bool:
		return x, nil
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "true", "on", "1":
			return true, nil
		case "false", "off", "0":
			return false, nil
		}
	default:
		if f, _, err := toNumber(v); err == nil && (f == 0 || f == 1) {
			return f == 1, nil
		}
	}
	return false, fmt.Errorf("%w: %v 不是开关量（true/false、0/1、on/off）", southbound.ErrInvalidValue, v)
}
