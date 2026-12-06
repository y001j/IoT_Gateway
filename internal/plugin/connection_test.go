package plugin

import (
	"errors"
	"reflect"
	"testing"

	"github.com/y001j/IoT_Gateway/internal/southbound"
)

type connAdapter struct {
	southbound.Adapter
	southbound.ConnectionState
}

func TestDisconnectedAdapters(t *testing.T) {
	m := newTestManager(t, nil)
	down, up := &connAdapter{}, &connAdapter{}
	down.SetConnectionError(errors.New("refused"))
	m.adapters["b_down"], m.adapters["up"] = down, up
	m.adapters["unknown"] = struct{ southbound.Adapter }{} // 未实现接口的适配器不统计
	other := &connAdapter{}
	other.SetConnectionError(errors.New("timeout"))
	m.adapters["a_down"] = other

	if got := m.DisconnectedAdapters(); !reflect.DeepEqual(got, []string{"a_down", "b_down"}) {
		t.Fatalf("got %v", got)
	}
	down.SetConnectionError(nil)
	other.SetConnectionError(nil)
	if got := m.DisconnectedAdapters(); got != nil {
		t.Fatalf("恢复后应为空: %v", got)
	}
}
