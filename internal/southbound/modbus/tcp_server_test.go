package modbus

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/y001j/IoT_Gateway/internal/model"
)

// startTCPSlaves 启动一个模拟的 Modbus TCP 网关：按 Unit ID 区分从站，读保持/输入寄存器时
// 返回 unitID*1000+地址；silent 中的从站不响应（模拟网关后面掉线的设备，响应会在超时后迟到）
func startTCPSlaves(t *testing.T, silent map[byte]time.Duration) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var memMu sync.Mutex
	mem := map[[2]uint16]uint16{} // (unit, 地址) → 写入过的值
	t.Cleanup(func() { ln.Close(); wg.Wait() })
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer conn.Close()
				for {
					hdr := make([]byte, 7)
					if _, err := io.ReadFull(conn, hdr); err != nil {
						return
					}
					n := int(binary.BigEndian.Uint16(hdr[4:])) - 1
					pdu := make([]byte, n)
					if _, err := io.ReadFull(conn, pdu); err != nil {
						return
					}
					unit, fc := hdr[6], pdu[0]
					addr, qty := binary.BigEndian.Uint16(pdu[1:]), binary.BigEndian.Uint16(pdu[3:])
					if d, ok := silent[unit]; ok {
						time.Sleep(d) // 迟到的响应：客户端已经超时
					}
					var resp []byte
					memMu.Lock()
					switch fc {
					case 3, 4:
						resp = []byte{fc, byte(qty * 2)} // #nosec G115 -- 测试请求的数量很小
						for i := uint16(0); i < qty; i++ {
							v, ok := mem[[2]uint16{uint16(unit), addr + i}]
							if !ok {
								v = uint16(unit)*1000 + addr + i
							}
							resp = binary.BigEndian.AppendUint16(resp, v)
						}
					case 6: // 写单个寄存器：原样回显请求
						mem[[2]uint16{uint16(unit), addr}] = qty
						resp = pdu
					case 16:
						for i := uint16(0); i < qty; i++ {
							mem[[2]uint16{uint16(unit), addr + i}] = binary.BigEndian.Uint16(pdu[6+i*2:])
						}
						resp = pdu[:5]
					default:
						resp = []byte{fc | 0x80, 1}
					}
					memMu.Unlock()
					out := append([]byte{}, hdr[:4]...)
					out = binary.BigEndian.AppendUint16(out, uint16(len(resp)+1)) // #nosec G115 -- 响应长度不超过 256
					out = append(out, unit)
					out = append(out, resp...)
					if _, err := conn.Write(out); err != nil {
						return
					}
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func TestTCPMultiSlaveOverRealClient(t *testing.T) {
	addr := startTCPSlaves(t, map[byte]time.Duration{9: 300 * time.Millisecond})
	host, port, _ := net.SplitHostPort(addr)
	a := &ModbusAdapter{}
	cfg := fmt.Sprintf(`{"name":"gw","type":"modbus","host":%q,"port":%s,"interval":"50ms","timeout":"100ms",
		"slaves":[
			{"slave_id":2,"device_id":"d2","registers":[{"address":5,"type":"holding_register","key":"v"}]},
			{"slave_id":9,"device_id":"d9","registers":[{"address":5,"type":"holding_register","key":"v"}]},
			{"slave_id":17,"device_id":"d17","registers":[{"address":1,"type":"input_register","key":"v"}]}
		]}`, host, port)
	if err := a.Init(json.RawMessage(cfg)); err != nil {
		t.Fatal(err)
	}
	ch := make(chan model.Point, 1000)
	if err := a.Start(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	time.Sleep(900 * time.Millisecond)
	a.Stop()

	counts := map[string]int{}
	for len(ch) > 0 {
		p := <-ch
		want := map[string]int64{"d2": 2005, "d17": 17001}[p.DeviceID]
		if p.DeviceID == "d9" {
			t.Fatalf("不响应的从站不应产生数据")
		}
		// 迟到的响应不能被当成后面请求的结果
		if p.Value.(int64) != want {
			t.Fatalf("%s 读到错位的数据 %v，期望 %d", p.DeviceID, p.Value, want)
		}
		counts[p.DeviceID]++
	}
	if counts["d2"] < 5 || counts["d17"] < 5 {
		t.Fatalf("在线从站应持续采集: %v", counts)
	}
	if !a.slaves[9].offline {
		t.Fatalf("不响应的从站应被标记离线")
	}
	if h, _ := a.Health(); h.Status != "degraded" {
		t.Fatalf("health = %+v", h)
	}
}

func TestTCPWriteWhilePolling(t *testing.T) {
	addr := startTCPSlaves(t, nil)
	host, port, _ := net.SplitHostPort(addr)
	a := &ModbusAdapter{}
	cfg := fmt.Sprintf(`{"name":"gw","type":"modbus","host":%q,"port":%s,"interval":"1s","timeout":"500ms",
		"slaves":[
			{"slave_id":2,"device_id":"d2","registers":[
				{"address":5,"type":"holding_register","key":"setpoint","scale":0.1,"writable":true},
				{"address":6,"type":"holding_register","data_type":"float32","key":"f","writable":true}
			]},
			{"slave_id":3,"device_id":"d3","interval":"20ms","registers":[{"address":1,"type":"holding_register","key":"v"}]}
		]}`, host, port)
	if err := a.Init(json.RawMessage(cfg)); err != nil {
		t.Fatal(err)
	}
	ch := make(chan model.Point, 10000)
	if err := a.Start(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	defer a.Stop()
	deadline := time.Now().Add(2 * time.Second)
	for !a.connected.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	// 从站 3 每 20ms 采集一次，写入与采集交替使用同一个连接
	for i := 0; i < 20; i++ {
		if err := a.WritePoint(context.Background(), "d2", "setpoint", float64(i)+0.5); err != nil {
			t.Fatalf("第 %d 次写入失败: %v", i, err)
		}
	}
	if err := a.WritePoint(context.Background(), "d2", "f", -3.25); err != nil {
		t.Fatal(err)
	}
	// 写入后立即重新采集（不用等 1s 的周期）
	got := map[string]interface{}{}
	timeout := time.After(500 * time.Millisecond)
	near := func(v interface{}, want float64) bool {
		f, ok := v.(float64)
		return ok && f > want-0.01 && f < want+0.01
	}
	// 启动时第一次采集到的是写入前的值，一直读到写入后的值为止
	for !near(got["setpoint"], 19.5) || !near(got["f"], -3.25) {
		select {
		case p := <-ch:
			if p.DeviceID == "d3" && p.Value.(int64) != 3001 {
				t.Fatalf("从站 3 读到错位的数据: %v", p.Value)
			}
			if p.DeviceID == "d2" {
				got[p.Key] = p.Value
			}
		case <-timeout:
			t.Fatalf("写入后没有及时重新采集: %v", got)
		}
	}
}
