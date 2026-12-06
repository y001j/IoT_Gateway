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
	"context"
	"flag"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/y001j/IoT_Gateway/v3/internal/simulator"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:1502", "监听地址")
	flag.Parse()

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatalf("监听 %s 失败: %v", *addr, err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("Modbus TCP 模拟器已启动: %s（从站 1 冷水机组，从站 2 电表）", ln.Addr())
	if err := simulator.ServeModbusTCP(ctx, ln); err != nil {
		log.Printf("Modbus TCP 监听失败: %v", err)
		os.Exit(1)
	}
}
