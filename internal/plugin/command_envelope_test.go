package plugin

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/y001j/IoT_Gateway/internal/southbound"
)

func TestDeviceCommandEnvelopeSurvivesRetryAndRestart(t *testing.T) {
	m, writer, _ := newControlManager(t)
	dir := t.TempDir()
	open := func() *DeviceStore {
		t.Helper()
		store, err := OpenDeviceStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	store := open()
	m.ConfigureDeviceStore(store)
	defer func() { _ = m.CloseDeviceStore() }()
	ctx := southbound.WithWriteActor(context.Background(), southbound.WriteActor{Source: "nats"})
	expires := time.Now().UTC().Add(time.Minute)
	meta := CommandEnvelope{CommandID: "job-1", ExpiresAt: &expires}
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec, err := m.ExecuteCommand(ctx, "a", "pump", "on", true, meta)
			if err != nil && !errors.Is(err, ErrCommandPending) {
				t.Error(err)
			}
			if rec.ID == 0 {
				t.Error("confirmed and pending results must carry the durable audit ID")
			}
		}()
	}
	wg.Wait()
	if len(writer.writes) != 1 {
		t.Fatalf("concurrent duplicate performed %d writes", len(writer.writes))
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	m.ConfigureDeviceStore(open())
	rec, err := m.ExecuteCommand(ctx, "a", "pump", "on", true, meta)
	if err != nil || !rec.Replayed || rec.Status != southbound.WriteAcknowledged || len(writer.writes) != 1 {
		t.Fatalf("persisted result unavailable: %+v %v", rec, err)
	}
	if _, err := m.ExecuteCommand(ctx, "a", "pump", "on", false, meta); !errors.Is(err, ErrCommandConflict) {
		t.Fatalf("reused ID with changed value: %v", err)
	}
	past := time.Now().Add(-time.Second)
	if _, err := m.ExecuteCommand(ctx, "a", "pump", "on", true, CommandEnvelope{CommandID: "expired", ExpiresAt: &past}); !errors.Is(err, ErrCommandExpired) {
		t.Fatalf("expired command: %v", err)
	}
	if len(writer.writes) != 1 {
		t.Fatal("expired or conflicting command was executed")
	}
}

func TestPendingDeviceCommandIsNeverReissued(t *testing.T) {
	m, writer, _ := newControlManager(t)
	store, err := OpenDeviceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	m.ConfigureDeviceStore(store)
	ctx := southbound.WithWriteActor(context.Background(), southbound.WriteActor{Source: "nats"})
	expires := time.Now().UTC().Add(time.Minute)
	meta := CommandEnvelope{CommandID: "unknown-after-loss", ExpiresAt: &expires}
	rec := ControlRecord{CommandEnvelope: meta, DeviceIdentity: DeviceIdentity{Adapter: "a", DeviceID: "pump"},
		Key: "on", Actor: southbound.WriteActorFromContext(ctx), Value: []byte("true"), StartedAt: time.Now(),
		WriteResult: southbound.WriteResult{Status: southbound.WritePending}}
	if existing, err := store.claimCommand(ctx, &rec); existing || err != nil {
		t.Fatalf("claim: %v %v", existing, err)
	}
	actual, err := m.ExecuteCommand(ctx, "a", "pump", "on", true, meta)
	if !errors.Is(err, ErrCommandPending) || !actual.Replayed || actual.ID != rec.ID || len(writer.writes) != 0 {
		t.Fatalf("pending operation was not preserved: %+v %v", actual, err)
	}
}
