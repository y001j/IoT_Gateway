package core

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

var BuildVersion = "development"

// NotifySupervisor 通知 systemd 服务就绪，并只在采集管道仍有心跳时续约。
func NotifySupervisor(ctx context.Context, pipelineAlive func() bool) error {
	socket := os.Getenv("NOTIFY_SOCKET")
	if socket == "" {
		return nil
	}
	if strings.HasPrefix(socket, "@") {
		socket = "\x00" + socket[1:]
	}
	send := func(message string) error {
		conn, err := net.DialTimeout("unixgram", socket, time.Second)
		if err != nil {
			return err
		}
		defer conn.Close()
		if err := conn.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
			return err
		}
		_, err = conn.Write([]byte(message))
		return err
	}
	if err := send("READY=1"); err != nil {
		return fmt.Errorf("通知服务就绪: %w", err)
	}
	watchdog, err := strconv.ParseInt(os.Getenv("WATCHDOG_USEC"), 10, 64)
	if err != nil || watchdog < 2000 || watchdog > int64((24*time.Hour)/time.Microsecond) {
		return nil
	}
	if pid := os.Getenv("WATCHDOG_PID"); pid != "" && pid != strconv.Itoa(os.Getpid()) {
		return nil
	}
	go func() {
		ticker := time.NewTicker(time.Duration(watchdog) * time.Microsecond / 3)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				_ = send("STOPPING=1")
				return
			case <-ticker.C:
				if pipelineAlive() {
					_ = send("WATCHDOG=1")
				}
			}
		}
	}()
	return nil
}
