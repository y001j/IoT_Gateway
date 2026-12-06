package gateway

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/y001j/IoT_Gateway/v3/internal/testutil"
)

var errBoom = errors.New("boom")

// 最小配置。使用随机端口的外部 NATS：内嵌模式会占用或加入本机 4222 端口上的 NATS
func writeMinimalConfig(t *testing.T) string {
	t.Helper()
	srv, _ := testutil.StartNATS(t)
	dir := t.TempDir()
	cfg := fmt.Sprintf("gateway:\n  nats_url: %q\n  http_port: 0\n  plugins_dir: %q\nweb_ui:\n  enabled: false\nrule_engine:\n  enabled: false\nstorage:\n  enabled: false\n",
		srv.ClientURL(), filepath.Join(dir, "plugins"))
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
