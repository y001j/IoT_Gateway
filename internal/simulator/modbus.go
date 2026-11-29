package simulator

import (
	"context"
	"encoding/binary"
	"errors"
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

// ServeModbusTCP 运行冷水机组和电表模拟器，并在上下文取消时关闭监听和连接。
func ServeModbusTCP(ctx context.Context, listener net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	stopListener := context.AfterFunc(ctx, func() { _ = listener.Close() })
	var workers sync.WaitGroup
	defer func() {
		cancel()
		stopListener()
		_ = listener.Close()
		workers.Wait()
	}()

	s := newSim()
	workers.Add(1)
	go func() {
		defer workers.Done()
		s.run(ctx.Done())
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			defer stop()
			s.serve(conn)
		}()
	}
}
