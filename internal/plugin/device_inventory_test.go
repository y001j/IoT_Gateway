package plugin

import (
	"context"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/spf13/viper"
	"github.com/y001j/IoT_Gateway/internal/model"
)

func TestDeviceInventorySeparatesSameSeriesByAdapter(t *testing.T) {
	m := NewManager(t.TempDir(), nil, viper.New())
	a, b := &fakeWriter{name: "a"}, &fakeWriter{name: "b"}
	m.adapters["a"] = a
	m.adapters["b"] = b
	now := time.Now()
	idA, idB := DeviceIdentity{"a", "shared"}, DeviceIdentity{"b", "shared"}
	m.recent.observe("a", model.Point{DeviceID: "shared", Key: "k", Value: int64(9007199254740993), Timestamp: now, Type: model.TypeInt}, now)
	m.recent.observe("b", model.Point{DeviceID: "shared", Key: "k", Value: 42, Timestamp: now, Type: model.TypeInt}, now)
	m.recent.observe("a", model.Point{DeviceID: "shared", Key: "k", Value: 0, Timestamp: now.Add(-time.Second), Type: model.TypeInt}, now)
	da, oka := m.DeviceDetail(idA)
	db, okb := m.DeviceDetail(idB)
	if !oka || !okb || da.Points[0].Sample.Value != "9007199254740993" || db.Points[0].Sample.Value != 42 {
		t.Fatalf("sample identity or order mismatch: %+v %+v", da, db)
	}
	m.markStarted("a")
	da, _ = m.DeviceDetail(idA)
	if da.Status != "stale" || !da.Points[0].Stale {
		t.Fatalf("samples from the previous adapter run must be stale: %+v", da)
	}
}

func TestDeviceStoreRecordsNATSActorAndPending(t *testing.T) {
	m, writer, _ := newControlManager(t)
	store, err := OpenDeviceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	m.ConfigureDeviceStore(store)
	ctx := context.Background()
	m.handleCommand(&nats.Msg{Subject: DefaultCommandSubject + ".pump.on", Data: []byte(`{"value":true}`)}, DefaultCommandSubject, time.Second)
	output := nats.NewMsg(DefaultCommandSubject + ".pump.on")
	output.Header.Set(model.RuleOutputHeader, model.RuleOutputHeaderValue)
	output.Data = []byte(`{"value":true}`)
	m.handleCommand(output, DefaultCommandSubject, time.Second)
	if len(writer.writes) != 1 {
		t.Fatalf("rules must not bypass write action permissions through a NATS forward: %v", writer.writes)
	}
	rows, err := m.ControlRecords(ctx, ControlRecordFilter{Source: "nats", Limit: 10})
	if err != nil || len(rows) != 1 || rows[0].Status != "acknowledged" {
		t.Fatalf("unexpected audit: %+v %v", rows, err)
	}
	rec := ControlRecord{Actor: rows[0].Actor, DeviceIdentity: rows[0].DeviceIdentity, Key: "on", StartedAt: time.Now(), Value: []byte("true")}
	rec.Status = "pending"
	if err := store.begin(ctx, &rec); err != nil {
		t.Fatal(err)
	}
	rows, err = m.ControlRecords(ctx, ControlRecordFilter{Limit: 10})
	if err != nil || len(rows) != 2 || rows[0].Status != "pending" || rows[0].CompletedAt != nil {
		t.Fatalf("unexpected unresolved record: %+v %v", rows, err)
	}
}
