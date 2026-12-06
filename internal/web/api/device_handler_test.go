package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/spf13/viper"
	"github.com/y001j/IoT_Gateway/v3/internal/plugin"
	"github.com/y001j/IoT_Gateway/v3/internal/simulator"
	_ "github.com/y001j/IoT_Gateway/v3/internal/southbound/modbus"
	"github.com/y001j/IoT_Gateway/v3/internal/testutil"
	"github.com/y001j/IoT_Gateway/v3/pkg/southbound"
)

func TestDeviceControlWithSimulator(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	simDone := make(chan error, 1)
	go func() { simDone <- simulator.ServeModbusTCP(ctx, ln) }()
	defer func() {
		cancel()
		if err := <-simDone; err != nil {
			t.Error(err)
		}
	}()
	natsServer, nc := testutil.StartNATS(t)
	v := viper.New()
	v.Set("gateway.commands.enabled", true)
	port := ln.Addr().(*net.TCPAddr).Port
	v.SetConfigType("json")
	err = v.MergeConfigMap(map[string]interface{}{"southbound": map[string]interface{}{"adapters": []interface{}{
		map[string]interface{}{"name": "line1", "type": "modbus", "enabled": false, "host": "127.0.0.1", "port": port, "slave_id": 1,
			"interval": "50ms", "registers": []interface{}{
				map[string]interface{}{"address": 1, "type": "holding_register", "scale": 0.1, "device_id": "chiller", "key": "setpoint", "writable": true},
				map[string]interface{}{"address": 0, "type": "coil", "device_id": "chiller", "key": "running", "writable": true},
				map[string]interface{}{"address": 0, "type": "input_register", "device_id": "chiller", "key": "temperature"},
			}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	m := plugin.NewManager(t.TempDir(), nc, v)
	if err := m.Init(nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	store, err := plugin.OpenDeviceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.ConfigureDeviceStore(store)
	t.Cleanup(func() { _ = m.CloseDeviceStore() })
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = m.Stop(ctx) }()
	r, svc := newTestRouterWithPlugins(t, nil, m)
	t.Cleanup(func() { svc.Close() })
	admin, operator, viewer := tokenFor(t, svc, "admin"), tokenFor(t, svc, "operator"), tokenFor(t, svc, "viewer")
	user, err := svc.Auth.ValidateToken(operator)
	if err != nil {
		t.Fatal(err)
	}
	operatorID := strconv.Itoa(user.ID)
	check := func(method, path, token, body string, want int, data interface{}) {
		t.Helper()
		w := do(t, r, method, path, token, body)
		if w.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		if data != nil {
			var envelope struct{ Data json.RawMessage }
			if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(envelope.Data, data); err != nil {
				t.Fatal(err)
			}
		}
	}
	suffix := "?adapter=line1&device_id=chiller"
	var device plugin.Device
	check("GET", "/api/v1/devices/detail"+suffix, viewer, "", http.StatusOK, &device)
	if device.Status != "stopped" || device.PointCount != 3 || device.WritableCount != 2 {
		t.Fatalf("unexpected stopped inventory: %+v", device)
	}
	check("POST", "/api/v1/plugins/line1/start", admin, "", http.StatusOK, nil)

	write := "/api/v1/control/write"
	body := `{"adapter":"line1","device_id":"chiller","key":"setpoint","value":15.24}`
	check("POST", write, operator, body, http.StatusForbidden, nil)
	check("POST", "/api/v1/plugins/rules", operator,
		`{"name":"protected","conditions":{"field":"key","value":"temperature"},"actions":[{"type":"write","config":{}}]}`, http.StatusForbidden, nil)
	check("GET", "/api/v1/devices/profile"+suffix, viewer, "", http.StatusForbidden, nil)
	profileBody := fmt.Sprintf(`{"name":"一号冷机","group":"机房","grants":[{"user_id":%q,"keys":["setpoint"]}]}`, operatorID)
	check("PUT", "/api/v1/devices/profile"+suffix, admin, profileBody, http.StatusOK, nil)
	check("PUT", "/api/v1/devices/profile"+suffix, admin, profileBody, http.StatusConflict, nil)
	check("POST", write, operator, `{"adapter":"line1","device_id":"chiller","key":"running","value":true}`, http.StatusForbidden, nil)

	deadline := time.Now().Add(3 * time.Second)
	for {
		check("GET", "/api/v1/devices/detail"+suffix, operator, "", http.StatusOK, &device)
		if device.Status == "reporting" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("simulator did not report: %+v", device)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if device.Metadata.Name != "一号冷机" || !device.Points[1].CanWrite || device.Points[0].CanWrite {
		t.Fatalf("unexpected metadata/grants: %+v", device)
	}
	var written plugin.ControlRecord
	check("POST", write, operator, body, http.StatusOK, &written)
	if value, ok := written.ReadValue.(float64); written.Status != southbound.WriteVerified || !ok || math.Abs(value-15.2) > 1e-9 || written.ID == 0 {
		t.Fatalf("write read-back: %+v", written)
	}
	// 北向平台通过实际 HTTP 连接和独立 NATS 客户端写入同一模拟寄存器。
	server := httptest.NewServer(r)
	defer server.Close()
	httpCtx, stopHTTP := context.WithTimeout(ctx, 5*time.Second)
	defer stopHTTP()
	expiration := time.Now().UTC().Add(time.Minute).Format(time.RFC3339Nano)
	httpBody := fmt.Sprintf(`{"adapter":"line1","device_id":"chiller","key":"setpoint","value":12.5,"command_id":"http-verify","expires_at":%q}`, expiration)
	writeHTTP := func() (int, plugin.ControlRecord) {
		t.Helper()
		req, err := http.NewRequestWithContext(httpCtx, http.MethodPost, server.URL+write, strings.NewReader(httpBody))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+operator)
		req.Header.Set("Content-Type", "application/json")
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result struct{ Data plugin.ControlRecord }
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, result.Data
	}
	httpStatus, httpResult := writeHTTP()

	checkReadback := func(rec plugin.ControlRecord, want float64, source string) {
		t.Helper()
		value, exact := rec.ReadValue.(float64)
		if rec.ID == 0 || rec.Status != southbound.WriteVerified || !exact || math.Abs(value-want) > 1e-9 || rec.Actor.Source != source {
			t.Fatalf("%s write: got %+v, want verified read-back %v", source, rec, want)
		}
		t.Logf("%s record #%d: %s, device read-back %.1f", source, rec.ID, rec.Status, value)
	}
	if httpStatus != http.StatusOK {
		t.Fatalf("HTTP status %d: %+v", httpStatus, httpResult)
	}
	checkReadback(httpResult, 12.5, "web")
	if status, replay := writeHTTP(); status != http.StatusOK || !replay.Replayed || replay.ID != httpResult.ID {
		t.Fatalf("HTTP retry was not deduplicated: %d %+v", status, replay)
	}

	if err := nc.FlushTimeout(time.Second); err != nil {
		t.Fatal(err)
	}
	platform, err := nats.Connect(natsServer.ClientURL(), nats.Timeout(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer platform.Close()
	natsBody := fmt.Sprintf(`{"adapter":"line1","value":13.5,"command_id":"nats-verify","expires_at":%q}`, expiration)
	type response struct {
		OK     bool
		Result plugin.ControlRecord
	}
	writeNATS := func() response {
		t.Helper()
		msg, err := platform.Request("iot.cmd.write.chiller.setpoint", []byte(natsBody), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		var result response
		if err := json.Unmarshal(msg.Data, &result); err != nil || !result.OK {
			t.Fatalf("NATS write failed: %s (%v)", msg.Data, err)
		}
		return result
	}
	natsResult := writeNATS()
	if replay := writeNATS(); !replay.Result.Replayed || replay.Result.ID != natsResult.Result.ID {
		t.Fatalf("NATS retry was not deduplicated: %+v", replay)
	}

	checkReadback(natsResult.Result, 13.5, "nats")

	if _, err := m.WritePoint(southbound.WithWriteActor(ctx, southbound.WriteActor{Source: "rule", RuleID: "r1"}), "line1", "chiller", "setpoint", 16); err != nil {
		t.Fatal(err)
	}

	var records struct{ Items []plugin.ControlRecord }
	check("GET", "/api/v1/control/records"+suffix+"&source=rule", admin, "", http.StatusOK, &records)
	if len(records.Items) != 1 || records.Items[0].Actor.RuleID != "r1" {
		t.Fatalf("missing rule audit: %+v", records)
	}
	check("GET", "/api/v1/control/records"+suffix, operator, "", http.StatusOK, &records)
	if len(records.Items) != 4 || records.Items[0].ID != httpResult.ID {
		t.Fatalf("operator should see only own records: %+v", records)
	}
	check("GET", "/api/v1/control/records"+suffix, viewer, "", http.StatusForbidden, nil)
	reopened, err := plugin.OpenDeviceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	restarted := plugin.NewManager(t.TempDir(), nil, viper.New())
	restarted.ConfigureDeviceStore(reopened)
	persisted, err := restarted.DeviceProfile(ctx, plugin.DeviceIdentity{Adapter: "line1", DeviceID: "chiller"})
	if err != nil || !persisted.Allows(operatorID, user.CreatedAt.UTC().Format(time.RFC3339Nano), "setpoint") {
		t.Fatalf("profile did not persist: %+v %v", persisted, err)
	}
	rows, err := restarted.ControlRecords(ctx, plugin.ControlRecordFilter{Limit: 10})
	if err != nil || len(rows) != 6 {
		t.Fatalf("control records did not persist: %+v %v", rows, err)
	}
	check("GET", "/api/v1/control/records"+suffix+"&source=nats", admin, "", http.StatusOK, &records)
	if len(records.Items) != 1 || records.Items[0].ID != natsResult.Result.ID {
		t.Fatalf("missing NATS audit: %+v", records)
	}
	check("DELETE", "/api/v1/devices"+suffix+"&revision=1", admin, "", http.StatusNoContent, nil)
	check("POST", write, admin, body, http.StatusNotFound, nil)
	check("POST", write, operator, body, http.StatusNotFound, nil)
	check("GET", "/api/v1/control/records"+suffix+"&source=rule", admin, "", http.StatusOK, &records)
	if len(records.Items) != 1 || records.Items[0].Actor.RuleID != "r1" {
		t.Fatalf("deleting a device must preserve command history: %+v", records)
	}
}

func TestDeviceRegistryCRUD(t *testing.T) {
	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(strings.NewReader(`
southbound:
  adapters:
    - name: test_bus
      type: modbus
      enabled: false
      config:
        host: 127.0.0.1
        port: 1502
        slave_id: 1
        registers:
          - { address: 0, type: holding_register, device_id: discovered, key: value }
`)); err != nil {
		t.Fatal(err)
	}
	m := plugin.NewManager(t.TempDir(), nil, v)
	dir := t.TempDir()
	store, err := plugin.OpenDeviceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.ConfigureDeviceStore(store)
	t.Cleanup(func() { _ = m.CloseDeviceStore() })
	r, svc := newTestRouterWithPlugins(t, nil, m)
	t.Cleanup(func() { svc.Close() })
	admin, operator, viewer := tokenFor(t, svc, "admin"), tokenFor(t, svc, "operator"), tokenFor(t, svc, "viewer")
	request := func(method, path, token, body string, status int) []byte {
		t.Helper()
		res := do(t, r, method, "/api/v1/devices"+path, token, body)
		if res.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, status, res.Body)
		}
		return res.Body.Bytes()
	}
	const registration = `{"adapter":"test_bus","device_id":"manual","name":"待安装设备"}`
	const manual = "?adapter=test_bus&device_id=manual"
	const discovered = "?adapter=test_bus&device_id=discovered"
	request("POST", "", operator, registration, http.StatusForbidden)
	request("GET", "/adapters", operator, "", http.StatusForbidden)
	if names := request("GET", "/adapters", admin, "", http.StatusOK); !bytes.Contains(names, []byte("test_bus")) {
		t.Fatalf("missing configured adapter: %s", names)
	}
	request("POST", "", admin, `{"adapter":"missing","device_id":"manual"}`, http.StatusBadRequest)
	request("POST", "", admin, registration, http.StatusCreated)
	request("POST", "", admin, registration, http.StatusConflict)
	list := request("GET", "", viewer, "", http.StatusOK)
	if !bytes.Contains(list, []byte("待安装设备")) || !bytes.Contains(list, []byte("discovered")) {
		t.Fatalf("expected registered and discovered equipment: %s", list)
	}
	request("PUT", "/profile"+manual, operator, `{"revision":1,"name":"new"}`, http.StatusForbidden)
	request("PUT", "/profile"+manual, admin, `{"revision":1,"name":"已安装设备","location":"A1","deleted":true,"registered":false}`, http.StatusOK)
	detail := request("GET", "/detail"+manual, viewer, "", http.StatusOK)
	if !bytes.Contains(detail, []byte("已安装设备")) || !bytes.Contains(detail, []byte(`"registered":true`)) {
		t.Fatalf("metadata update or protected lifecycle flags incorrect: %s", detail)
	}
	request("DELETE", manual+"&revision=2", operator, "", http.StatusForbidden)
	request("DELETE", manual+"&revision=1", admin, "", http.StatusConflict)
	request("DELETE", manual+"&revision=2", admin, "", http.StatusNoContent)
	request("GET", "/detail"+manual, viewer, "", http.StatusNotFound)
	request("DELETE", discovered+"&revision=0", admin, "", http.StatusNoContent)
	request("GET", "/detail"+discovered, viewer, "", http.StatusNotFound)
	if _, ok := m.DeviceDetail(plugin.DeviceIdentity{Adapter: "test_bus", DeviceID: "discovered"}); !ok {
		t.Fatal("deleting an inventory entry unexpectedly removed the underlying source")
	}
	list = request("GET", "", viewer, "", http.StatusOK)
	if !bytes.Contains(list, []byte(`"total":0`)) {
		t.Fatalf("deleted equipment returned by discovery: %s", list)
	}
	request("POST", "", admin, registration, http.StatusCreated)
	request("PUT", "/profile"+manual, admin, `{"revision":2,"name":"stale edit"}`, http.StatusConflict)

	reopened, err := plugin.OpenDeviceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	other := plugin.NewManager(t.TempDir(), nil, v)
	other.ConfigureDeviceStore(reopened)
	entries, err := other.DeviceRegistrations(context.Background())
	if err != nil || !entries[plugin.DeviceIdentity{Adapter: "test_bus", DeviceID: "manual"}].Registered ||
		!entries[plugin.DeviceIdentity{Adapter: "test_bus", DeviceID: "discovered"}].Deleted {
		t.Fatalf("registry state was not persisted: %+v, %v", entries, err)
	}
}
