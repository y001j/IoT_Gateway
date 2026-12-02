package mqtt_sub

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/y001j/iot-gateway/internal/model"
)

// broker 重启后应自动重连并恢复订阅，连接状态随之变化
func TestResubscribeAfterBrokerRestart(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	dir := t.TempDir()
	start := func() *server.Server {
		o := &server.Options{ServerName: "m", Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true, JetStream: true, StoreDir: dir, JetStreamMaxMemory: 64 << 20, JetStreamMaxStore: 1 << 30}
		o.MQTT.Host, o.MQTT.Port = "127.0.0.1", port
		s, err := server.NewServer(o)
		if err != nil {
			t.Fatal(err)
		}
		s.Start()
		if !s.ReadyForConnections(5 * time.Second) {
			t.Fatal("not ready")
		}
		return s
	}
	s := start()
	a := &MQTTSubAdapter{}
	if err := a.Init(json.RawMessage(fmt.Sprintf(`{"name":"s","type":"mqtt_sub","broker":"tcp://127.0.0.1:%d","client_id":"probe","topics":[{"topic":"a/b","key":"k","type":"float","qos":1}]}`, port))); err != nil {
		t.Fatal(err)
	}
	ch := make(chan model.Point, 100)
	if err := a.Start(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Stop() }()
	receive := func(s *server.Server, d time.Duration) bool {
		nc, err := nats.Connect(s.ClientURL())
		if err != nil {
			t.Fatal(err)
		}
		defer nc.Close()
		deadline := time.After(d)
		for {
			_ = nc.Publish("a.b", []byte("1"))
			select {
			case <-ch:
				return true
			case <-deadline:
				return false
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
	if !receive(s, 5*time.Second) {
		t.Fatal("重启前未收到数据")
	}
	s.Shutdown()
	s.WaitForShutdown()
	time.Sleep(time.Second)
	if a.ConnectionError() == nil {
		t.Fatal("代理停机时应报告连接异常")
	}
	s = start()
	defer s.Shutdown()
	for i := 0; i < 150 && a.ConnectionError() != nil; i++ {
		time.Sleep(200 * time.Millisecond)
	}
	for len(ch) > 0 {
		<-ch
	}
	if err := a.ConnectionError(); err != nil {
		t.Fatalf("重连后应恢复正常: %v", err)
	}
	if !receive(s, 8*time.Second) {
		t.Fatal("重启后没有恢复订阅")
	}
}
