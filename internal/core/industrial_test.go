package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/y001j/IoT_Gateway/v3/internal/testutil"
)

func TestIndustrialTemplateReadiness(t *testing.T) {
	t.Run("production defaults", func(t *testing.T) { testIndustrialTemplateReadiness(t, false) })
	t.Run("missing required telemetry", func(t *testing.T) { testIndustrialTemplateReadiness(t, true) })
}

func testIndustrialTemplateReadiness(t *testing.T, requireProbe bool) {
	ns, _ := testutil.StartNATS(t)
	dir := t.TempDir()
	t.Setenv("IOT_GATEWAY_DATA_DIR", filepath.Join(dir, "state"))
	raw, err := os.ReadFile("../../deploy/industrial/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	cfg := strings.NewReplacer(
		"nats_url: embedded", "nats_url: "+ns.ClientURL(),
		"/var/lib/maien-gateway", filepath.Join(dir, "state"),
		"/etc/maien-gateway", filepath.Join(dir, "config"),
		"port: 8081", fmt.Sprintf("port: %d", port),
	).Replace(string(raw))
	if requireProbe {
		// Validate the duration parser without requiring a live field bus in CI.
		cfg = strings.Replace(cfg, "  require_adapter_readiness: true",
			"  require_adapter_readiness: true\n  readiness_probes:\n    - {adapter: lab, max_age: 15s}", 1)
	}
	if err := os.MkdirAll(filepath.Join(dir, "config", "rules"), 0o750); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "gateway.yaml")
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	rt, err := NewRuntime(path)
	if err != nil {
		t.Fatal(err)
	}
	if requireProbe && (len(rt.readinessProbes) != 1 || rt.readinessProbes[0].MaxAge != 15*time.Second) {
		t.Fatalf("readiness probe config was not decoded: %+v", rt.readinessProbes)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); rt.Stop(context.Background()) }()
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	ready := func(wantStatus int, want bool) {
		t.Helper()
		testutil.WaitFor(t, 3*time.Second, func() bool {
			resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/ready", port))
			if err != nil {
				return false
			}
			defer resp.Body.Close()
			var result struct {
				Ready   bool
				Version string
			}
			return resp.StatusCode == wantStatus && json.NewDecoder(resp.Body).Decode(&result) == nil &&
				result.Ready == want && result.Version == BuildVersion
		}, fmt.Sprintf("expected readiness HTTP %d", wantStatus))
	}
	if requireProbe {
		ready(http.StatusServiceUnavailable, false)
	} else {
		ready(http.StatusOK, true)
	}
	if rt.Store == nil || !rt.PluginMgr.PipelineAlive() {
		t.Fatal("production storage or pipeline unavailable")
	}
}
