package actions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/y001j/IoT_Gateway/v3/internal/rules"
)

// 仓库 rules/ 中的每条规则在注册了动作配置校验（本包 init）后仍然合法。
// rules 包自己的 TestRepoRuleFilesAreValid 不导入本包，动作配置不会按类型校验
func TestRepoRulesPassActionValidation(t *testing.T) {
	root := "../../../rules"
	if _, err := os.Stat(root); err != nil {
		t.Skip("rules 目录不存在")
	}
	n := 0
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || filepath.Ext(path) != ".json" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var list []*rules.Rule
		if err := json.Unmarshal(data, &list); err != nil {
			var one rules.Rule
			if err := json.Unmarshal(data, &one); err != nil {
				return nil // 不是规则文件（例如测试数据）
			}
			list = []*rules.Rule{&one}
		}
		for _, r := range list {
			if r.ID == "" {
				continue
			}
			n++
			if err := rules.ValidateRule(r); err != nil {
				t.Errorf("%s 规则 %s: %v", path, r.ID, err)
			}
		}
		return nil
	})
	if n == 0 {
		t.Fatal("没有找到任何规则")
	}
}

func TestActionConfigValidation(t *testing.T) {
	bad := []rules.Action{
		{Type: "unknown"},
		{Type: "filter", Config: map[string]interface{}{"type": "nope"}},
		{Type: "transform", Config: map[string]interface{}{"type": "scal"}},
		{Type: "transform", Config: map[string]interface{}{"type": "scale", "error_action": "panic"}},
		{Type: "aggregate", Config: map[string]interface{}{"window_type": "time"}},
		{Type: "forward", Config: map[string]interface{}{"subject": "iot.data.>"}},
		{Type: "forward", Config: map[string]interface{}{"subject": 1}},
		{Type: "alert", Config: map[string]interface{}{"throttle": "abc"}},
		{Type: "alert", Config: map[string]interface{}{"level": "fatal"}},
		// 参数名写错（以前能通过校验，运行时每次都失败或静默使用默认值）
		{Type: "transform", Config: map[string]interface{}{"type": "lookup", "lookup_table": map[string]interface{}{"0": "ok"}}},
		{Type: "transform", Config: map[string]interface{}{"type": "scale", "scale": 2.0}},
		{Type: "filter", Config: map[string]interface{}{"type": "range", "lower": 0.0}},
		{Type: "filter", Config: map[string]interface{}{"type": "rate_limit", "rate": 10.0}},
	}
	for _, a := range bad {
		if err := rules.ValidateAction(&a); err == nil {
			t.Errorf("应校验失败: %+v", a)
		}
	}
	good := []rules.Action{
		{Type: "filter", Config: map[string]interface{}{"type": "range", "min": 0.0}},
		{Type: "transform"},
		{Type: "transform", Config: map[string]interface{}{"type": "scale", "parameters": map[string]interface{}{"factor": 2.0}}},
		{Type: "transform", Config: map[string]interface{}{"type": "clamp", "max": 100.0}},
		{Type: "aggregate", Config: map[string]interface{}{"window_type": "count", "size": 10.0}},
		{Type: "forward", Config: map[string]interface{}{"subject": "custom.out"}},
		{Type: "alert", Config: map[string]interface{}{"throttle": 60.0, "for": "30s", "resolve_on_recover": true,
			"condition": map[string]interface{}{"field": "value", "operator": "gt", "value": 40.0}}},
	}
	for _, a := range good {
		if err := rules.ValidateAction(&a); err != nil {
			t.Errorf("合法配置校验失败: %+v: %v", a, err)
		}
	}
	lua := &rules.Rule{ID: "l", Name: "l", Conditions: &rules.Condition{Type: "lua", Script: "return true"}, Actions: []rules.Action{{Type: "alert"}}}
	if err := rules.ValidateRule(lua); err == nil {
		t.Error("lua 条件未实现，应拒绝")
	}
}
