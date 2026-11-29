// modbus-sim 本地 Modbus TCP 从站模拟器，用于在没有真实设备时试用 Modbus 适配器（采集、多从站、按位、字符串、写入）。
//
//	go run ./cmd/tools/modbus-sim                 # 监听 127.0.0.1:1502
//	go run ./cmd/tools/modbus-sim -addr :1502     # 允许其他机器连接
//
// 模拟两台从站（与 config.yaml 中的 modbus_demo 实例对应）：
//
//	从站 1 冷水机组 chiller_1
//	  保持寄存器 0      int16  出水温度 ×10（65.0~95.0 ℃ 缓慢变化，会越过 80）
//	  保持寄存器 1      uint16 温度设定 ×10（可写）
//	  保持寄存器 2-3    float32 压缩机频率 Hz（可写）
//	  保持寄存器 4      状态字：bit0 运行（跟随水泵线圈）、bit1 高温报警（温度 > 85）、bit2 远程模式（可写）
//	  保持寄存器 10-17  字符串 型号 "CH-2000"
//	  线圈 0            水泵启停（可写）
//	从站 2 电表 meter_1
//	  输入寄存器 0-1    float32 电压 V
//	  输入寄存器 2-3    float32 电流 A
//	  输入寄存器 4-5    uint32  累计电量 Wh（持续增加）
//
// 其他从站地址返回异常码 0x0B（网关目标设备无响应），可以用来观察适配器的故障隔离。
package main

import (
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"sync"
	"time"
)

type slave struct {
	holding map[uint16]uint16
	input   map[uint16]uint16
	coils   map[uint16]bool
}

type sim struct {
	mu     sync.Mutex
	slaves map[byte]*slave
	start  time.Time
	energy uint32
}

func newSim() *sim {
	s := &sim{start: time.Now(), slaves: map[byte]*slave{
		1: {holding: map[uint16]uint16{}, input: map[uint16]uint16{}, coils: map[uint16]bool{0: true}},
		2: {holding: map[uint16]uint16{}, input: map[uint16]uint16{}, coils: map[uint16]bool{}},
	}}
	c := s.slaves[1]
	c.holding[1] = 120 // 设定 12.0 ℃
	putFloat32(c.holding, 2, 45)
	for i, ch := range []byte("CH-2000\x00") {
		addr := uint16(10 + i/2) // #nosec G115 -- 固定长度的字符串
		if i%2 == 0 {
			c.holding[addr] = uint16(ch) << 8
		} else {
			c.holding[addr] |= uint16(ch)
		}
	}
	s.energy = 123456
	s.update()
	return s
}

func putFloat32(m map[uint16]uint16, addr uint16, v float32) {
	b := math.Float32bits(v)
	m[addr], m[addr+1] = uint16(b>>16), uint16(b) // #nosec G115 -- 拆分 32 位值的高低字
}

func putUint32(m map[uint16]uint16, addr uint16, v uint32) {
	m[addr], m[addr+1] = uint16(v>>16), uint16(v) // #nosec G115 -- 拆分 32 位值的高低字
}

// update 按时间生成平滑变化的读数（不用随机数，曲线可预期）
func (s *sim) update() {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := time.Since(s.start).Seconds()

	c := s.slaves[1]
	temp := 80 + 15*math.Sin(2*math.Pi*t/120)           // 两分钟一个周期
	c.holding[0] = uint16(int16(math.Round(temp * 10))) // #nosec G115 -- 650~950，按补码写入 int16
	c.holding[4] &^= 1 << 1
	if temp > 85 {
		c.holding[4] |= 1 << 1
	}
	s.syncRunningLocked()

	m := s.slaves[2]
	putFloat32(m.input, 0, float32(220+3*math.Sin(t/7)))
	putFloat32(m.input, 2, float32(12+2*math.Sin(t/11)))
	s.energy++
	putUint32(m.input, 4, s.energy)
}

// syncRunningLocked 状态字 bit0（运行）跟随水泵线圈，bit2（远程模式）保持写入的值
func (s *sim) syncRunningLocked() {
	c := s.slaves[1]
	c.holding[4] &^= 1
	if c.coils[0] {
		c.holding[4] |= 1
	}
}

// run 每 0.5s 刷新一次读数，stop 关闭时退出
func (s *sim) run(stop <-chan struct{}) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			s.update()
		}
	}
}

// handle 处理一个请求 PDU，返回响应 PDU
func (s *sim) handle(unit byte, pdu []byte) []byte {
	if len(pdu) < 5 {
		return []byte{pdu[0] | 0x80, 3}
	}
	fc := pdu[0]
	addr, qty := binary.BigEndian.Uint16(pdu[1:]), binary.BigEndian.Uint16(pdu[3:])
	s.mu.Lock()
	defer s.mu.Unlock()
	sl := s.slaves[unit]
	if sl == nil {
		return []byte{fc | 0x80, 0x0B} // 目标设备无响应
	}
	switch fc {
	case 1, 2: // 读线圈 / 离散输入
		if qty == 0 || qty > 2000 {
			return []byte{fc | 0x80, 3}
		}
		out := make([]byte, (qty+7)/8)
		for i := uint16(0); i < qty; i++ {
			if sl.coils[addr+i] {
				out[i/8] |= 1 << (i % 8)
			}
		}
		return append([]byte{fc, byte(len(out))}, out...) // #nosec G115 -- 最多 250 字节
	case 3, 4: // 读保持 / 输入寄存器
		if qty == 0 || qty > 125 {
			return []byte{fc | 0x80, 3}
		}
		regs := sl.holding
		if fc == 4 {
			regs = sl.input
		}
		out := []byte{fc, byte(qty * 2)} // #nosec G115 -- 最多 250 字节
		for i := uint16(0); i < qty; i++ {
			out = binary.BigEndian.AppendUint16(out, regs[addr+i])
		}
		return out
	case 5: // 写单个线圈
		sl.coils[addr] = qty == 0xFF00
		s.syncRunningLocked()
		log.Printf("从站 %d 写线圈 %d = %v", unit, addr, sl.coils[addr])
		return pdu[:5]
	case 6: // 写单个寄存器
		sl.holding[addr] = qty
		log.Printf("从站 %d 写寄存器 %d = %d", unit, addr, qty)
		return pdu[:5]
	case 16: // 写多个寄存器
		if len(pdu) < 6+int(qty)*2 {
			return []byte{fc | 0x80, 3}
		}
		for i := uint16(0); i < qty; i++ {
			sl.holding[addr+i] = binary.BigEndian.Uint16(pdu[6+i*2:])
		}
		log.Printf("从站 %d 写寄存器 %d-%d", unit, addr, addr+qty-1)
		return pdu[:5]
	}
	return []byte{fc | 0x80, 1} // 不支持的功能码
}

func (s *sim) serve(conn net.Conn) {
	defer conn.Close()
	for {
		hdr := make([]byte, 7)
		if _, err := io.ReadFull(conn, hdr); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint16(hdr[4:])) - 1
		if n < 1 || n > 253 {
			return
		}
		pdu := make([]byte, n)
		if _, err := io.ReadFull(conn, pdu); err != nil {
			return
		}
		resp := s.handle(hdr[6], pdu)
		out := append([]byte{}, hdr[:4]...)
		out = binary.BigEndian.AppendUint16(out, uint16(len(resp)+1)) // #nosec G115 -- 响应不超过 254 字节
		out = append(out, hdr[6])
		out = append(out, resp...)
		if _, err := conn.Write(out); err != nil {
			return
		}
	}
}

func main() {
	addr := flag.String("addr", "127.0.0.1:1502", "监听地址")
	flag.Parse()

	s := newSim()
	go s.run(make(chan struct{}))

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatalf("监听 %s 失败: %v", *addr, err)
	}
	fmt.Printf("Modbus TCP 模拟器已启动: %s（从站 1 冷水机组，从站 2 电表）\n", ln.Addr())
	s.acceptLoop(ln)
}

func (s *sim) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			log.Printf("接受连接失败: %v", err)
			continue
		}
		log.Printf("新连接: %s", conn.RemoteAddr())
		go s.serve(conn)
	}
}
