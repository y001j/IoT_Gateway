package jetstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/y001j/IoT_Gateway/v3/internal/testutil"
	"github.com/y001j/IoT_Gateway/v3/pkg/model"
)

func TestJetStreamSinkPublishesBatch(t *testing.T) {
	srv, nc := testutil.StartNATS(t)
	s := NewJetStreamSink()
	cfg := fmt.Sprintf(`{"name":"js","type":"jetstream","batch_size":5,"params":{"url":%q,"stream_name":"TEST","subject":"store.points"}}`, srv.ClientURL())
	if err := s.Init(json.RawMessage(cfg)); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	batch := make([]model.Point, 12)
	for i := range batch {
		batch[i] = model.NewPoint("k", "d", i, model.TypeInt)
	}
	if err := s.Publish(batch); err != nil {
		t.Fatal(err)
	}
	js, _ := nc.JetStream()
	testutil.WaitFor(t, 5*time.Second, func() bool {
		info, err := js.StreamInfo("TEST")
		return err == nil && info.State.Msgs == 12
	}, "12 条数据应全部写入流（满批立即写入，剩余部分由定时刷新写入）")
}

func TestJetStreamSinkHealthAndConsumer(t *testing.T) {
	srv, _ := testutil.StartNATS(t)
	s := NewJetStreamSink()
	if err := s.Healthy(); err == nil {
		t.Fatal("未启动时应不健康")
	}
	if _, err := s.CreateConsumer("c", "deliver.x"); err == nil {
		t.Fatal("未初始化时创建消费者应报错")
	}
	if _, err := s.SubscribeConsumer("c", "deliver.x", nil); err == nil {
		t.Fatal("未连接时订阅应报错")
	}
	cfg := fmt.Sprintf(`{"name":"js","type":"jetstream","batch_size":1,"params":{"url":%q,"stream_name":"HC","subject":"hc.points"}}`, srv.ClientURL())
	if err := s.Init(json.RawMessage(cfg)); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if err := s.Healthy(); err != nil {
		t.Fatalf("启动后应健康: %v", err)
	}

	// 通过推送型消费者读取写入的数据：处理失败的消息会被重新投递，无法解析的消息被确认丢弃
	got := make(chan model.Point, 10)
	var failOnce sync.Once
	sub, err := s.SubscribeConsumer("reader", "deliver.hc", func(p model.Point) error {
		failed := false
		failOnce.Do(func() { failed = true })
		if failed {
			return errors.New("暂时失败")
		}
		got <- p
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	if err := s.Publish([]model.Point{model.NewPoint("k", "dev", 7, model.TypeInt)}); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-got:
		if p.DeviceID != "dev" {
			t.Fatalf("读取的数据错误: %+v", p)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("第一次处理失败后应重新投递")
	}
	// 重复创建同名消费者：配置相同，直接返回
	if info, err := s.CreateConsumer("reader", "deliver.hc"); err != nil || info.Name != "reader" {
		t.Fatalf("重复创建消费者失败: %v", err)
	}

	// 流被删除后不健康
	js, _ := s.conn.JetStream()
	if err := js.DeleteStream("HC"); err != nil {
		t.Fatal(err)
	}
	if err := s.Healthy(); err == nil {
		t.Fatal("流不存在时应不健康")
	}
}
