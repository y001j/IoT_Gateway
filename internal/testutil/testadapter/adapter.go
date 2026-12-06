// Package testadapter 为跨包测试注册一个定时发送固定数据的适配器。
package testadapter

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/y001j/IoT_Gateway/internal/model"
	"github.com/y001j/IoT_Gateway/internal/southbound"
)

const kind = "test_source"

func init() {
	southbound.Register(kind, func() southbound.Adapter { return &source{} })
}

type dataPoint struct {
	DeviceID string  `json:"device_id"`
	Key      string  `json:"key"`
	Value    float64 `json:"value"`
}

type source struct {
	*southbound.BaseAdapter
	interval time.Duration
	points   []dataPoint
	cancel   context.CancelFunc
	done     chan struct{}
}

func (s *source) Init(raw json.RawMessage) error {
	cfg := struct {
		Name     string      `json:"name"`
		Interval string      `json:"interval"`
		Points   []dataPoint `json:"data_points"`
	}{Interval: "1s"}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	interval, err := time.ParseDuration(cfg.Interval)
	if err != nil || interval <= 0 {
		return fmt.Errorf("无效的测试采集周期: %q", cfg.Interval)
	}
	if cfg.Name == "" || len(cfg.Points) == 0 {
		return fmt.Errorf("测试适配器须配置实例名和数据点")
	}
	s.BaseAdapter = southbound.NewBaseAdapter(cfg.Name, kind)
	s.interval, s.points = interval, cfg.Points
	return nil
}

func (s *source) Start(ctx context.Context, out chan<- model.Point) error {
	ctx, s.cancel = context.WithCancel(ctx)
	done := make(chan struct{})
	s.done = done
	s.SetRunning(true)
	go func() {
		defer close(done)
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				for _, data := range s.points {
					point := model.NewPoint(data.Key, data.DeviceID, data.Value, model.TypeFloat)
					select {
					case out <- point:
						s.IncrementDataPoints()
					case <-ctx.Done():
						return
					}
				}
			}
		}
	}()
	return nil
}

func (s *source) Stop() error {
	if s.cancel != nil {
		s.cancel()
		<-s.done
		s.cancel = nil
	}
	s.SetRunning(false)
	return nil
}
