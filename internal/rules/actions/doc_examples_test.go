package actions

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/y001j/IoT_Gateway/v3/internal/rules"
)

// 文档中的规则和动作示例必须能通过规则引擎的校验（与加载规则时相同），防止文档里的示例过时。
// 只检查 ```json 代码块；说明性的片段（带注释、省略号的）请用 ```jsonc，不参与检查。
func TestDocJSONExamplesAreValid(t *testing.T) {
	root := "../../.."
	var files []string
	for _, pattern := range []string{"*.md", "docs/*.md", "docs/*/*.md", "rules/*.md"} {
		m, _ := filepath.Glob(filepath.Join(root, pattern))
		files = append(files, m...)
	}
	if len(files) == 0 {
		t.Fatal("没有找到文档")
	}
	checked := 0
	for _, f := range files {
		for _, b := range jsonBlocks(t, f) {
			where := fmt.Sprintf("%s:%d", strings.TrimPrefix(f, root+"/"), b.line)
			var v interface{}
			if err := json.Unmarshal([]byte(b.text), &v); err != nil {
				t.Errorf("%s: JSON 无法解析（说明性片段请用 ```jsonc）: %v", where, err)
				continue
			}
			checked += checkExample(t, where, v)
		}
	}
	t.Logf("检查了 %d 个文档中的 %d 个规则/动作示例", len(files), checked)
}

type codeBlock struct {
	line int
	text string
}

func jsonBlocks(t *testing.T, path string) []codeBlock {
	t.Helper()
	f, err := os.Open(path) // #nosec G304 -- 测试读取仓库中的文档
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var blocks []codeBlock
	var cur *codeBlock
	var sb strings.Builder
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		switch {
		case cur == nil && trimmed == "```json":
			cur = &codeBlock{line: n + 1}
			sb.Reset()
		case cur != nil && strings.HasPrefix(trimmed, "```"):
			cur.text = sb.String()
			blocks = append(blocks, *cur)
			cur = nil
		case cur != nil:
			sb.WriteString(line)
			sb.WriteByte('\n')
		}
	}
	return blocks
}

// checkExample 校验规则（含 conditions 和 actions 的对象）、规则数组和单个动作（type + config）
func checkExample(t *testing.T, where string, v interface{}) int {
	switch x := v.(type) {
	case []interface{}:
		n := 0
		for _, item := range x {
			n += checkExample(t, where, item)
		}
		return n
	case map[string]interface{}:
		_, hasCond := x["conditions"]
		_, hasActions := x["actions"]
		if hasCond && hasActions {
			var r rules.Rule
			if err := strictDecode(x, &r); err != nil {
				t.Errorf("%s: 规则结构错误（字段名不对，例如 and/or 条件应写 \"and\": [...] 而不是 \"conditions\": [...]）: %v", where, err)
				return 1
			}
			if r.ID == "" {
				r.ID = "doc_example"
			}
			if r.Name == "" {
				r.Name = r.ID
			}
			if err := rules.ValidateRule(&r); err != nil {
				t.Errorf("%s: 规则 %s 校验失败: %v", where, r.ID, err)
			}
			return 1
		}
		if hasCond && !hasActions {
			if c, ok := x["conditions"].(map[string]interface{}); ok {
				return checkCondition(t, where, c)
			}
		}
		if looksLikeCondition(x) {
			return checkCondition(t, where, x)
		}
		typ, isStr := x["type"].(string)
		cfg, hasCfg := x["config"].(map[string]interface{})
		if isStr && hasCfg && isActionType(typ) {
			if err := rules.ValidateAction(&rules.Action{Type: typ, Config: cfg}); err != nil {
				t.Errorf("%s: %s 动作校验失败: %v", where, typ, err)
			}
			return 1
		}
	}
	return 0
}

// looksLikeCondition 单独写出的条件片段：有 field+operator、expression，或 and/or/not，且没有动作的 config
func looksLikeCondition(x map[string]interface{}) bool {
	if _, ok := x["config"]; ok {
		return false
	}
	_, f := x["field"]
	_, op := x["operator"]
	_, e := x["expression"]
	_, a := x["and"]
	_, o := x["or"]
	_, n := x["not"]
	_, cs := x["conditions"] // 常见错误写法
	typ, _ := x["type"].(string)
	return (f && op) || e || a || o || n || (cs && (typ == "and" || typ == "or"))
}

func checkCondition(t *testing.T, where string, x map[string]interface{}) int {
	var c rules.Condition
	if err := strictDecode(x, &c); err != nil {
		t.Errorf("%s: 条件结构错误（and/or 写 \"and\": [...]，取反写 \"not\": {...}）: %v", where, err)
		return 1
	}
	if err := rules.ValidateCondition(&c); err != nil {
		t.Errorf("%s: 条件校验失败: %v", where, err)
	}
	return 1
}

// strictDecode 解码时不允许未知字段（写错的字段名会被规则引擎静默忽略）
func strictDecode(v interface{}, out interface{}) error {
	data, _ := json.Marshal(v)
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(out)
}

func isActionType(t string) bool {
	switch t {
	case "alert", "transform", "filter", "aggregate", "forward", "write":
		return true
	}
	return false
}
