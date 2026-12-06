package services

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"
	"github.com/y001j/IoT_Gateway/v3/internal/metrics"
	"github.com/y001j/IoT_Gateway/v3/internal/plugin"
	"github.com/y001j/IoT_Gateway/v3/internal/testutil"
	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
)

// 退出时 WebService 先 Stop 再 Close（Close 内部再次 Stop），不能因此记告警或错误日志
func TestRepeatedStopLogsNoWarnings(t *testing.T) {
	_, nc := testutil.StartNATS(t)
	t.Setenv("IOT_GATEWAY_DATA_DIR", t.TempDir())
	t.Setenv("IOT_GATEWAY_ADMIN_PASSWORD", "svc-test-pass")
	svc, err := NewServices(&ServiceConfig{
		Auth:          &models.AuthConfig{JWTSecret: "svc-test-secret-0123456789", TokenDuration: time.Hour, PasswordMinLength: 6, BcryptCost: 4},
		DBPath:        filepath.Join(t.TempDir(), "auth.db"),
		PluginManager: plugin.NewManager(t.TempDir(), nc, viper.New()),
		NATSConn:      nc,
		Metrics:       metrics.NewLightweightMetrics(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Start(); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	original := log.Logger
	log.Logger = zerolog.New(zerolog.SyncWriter(&buf))
	defer func() { log.Logger = original }()

	if err := svc.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, `"level":"warn"`) || strings.Contains(line, `"level":"error"`) {
			t.Errorf("停止时不应有告警或错误日志: %s", line)
		}
	}
}
