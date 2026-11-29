//go:build unix

package core

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestSupervisorUsesDataPipelineHeartbeat(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "maien-notify-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "notify.sock")
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	t.Setenv("NOTIFY_SOCKET", path)
	t.Setenv("WATCHDOG_USEC", "90000")
	t.Setenv("WATCHDOG_PID", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var healthy atomic.Bool
	stalled := make(chan struct{}, 1)
	healthy.Store(true)
	if err := NotifySupervisor(ctx, func() bool {
		if healthy.Load() {
			return true
		}
		select {
		case stalled <- struct{}{}:
		default:
		}
		return false
	}); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		t.Helper()
		buf := make([]byte, 64)
		if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		size, err := conn.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		return string(buf[:size])
	}
	if got := read(); got != "READY=1" {
		t.Fatal(got)
	}
	if got := read(); got != "WATCHDOG=1" {
		t.Fatal(got)
	}
	healthy.Store(false)
	select {
	case <-stalled:
	case <-time.After(time.Second):
		t.Fatal("supervisor did not inspect the stalled pipeline")
	}
	if err := conn.SetReadDeadline(time.Now().Add(time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	for {
		var buf [64]byte
		if _, err := conn.Read(buf[:]); err != nil {
			break
		}
	}
	if err := conn.SetReadDeadline(time.Now().Add(70 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	for {
		var buf [64]byte
		if _, err := conn.Read(buf[:]); err != nil {
			if e, ok := err.(net.Error); !ok || !e.Timeout() {
				t.Fatal(err)
			}
			break
		}
		t.Error("watchdog continued with a stalled pipeline")
	}
}
