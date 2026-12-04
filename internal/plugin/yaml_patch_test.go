package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const patchSample = `# 顶部注释
gateway:
  http_port: 8080             # 对齐的注释

northbound:
  sinks:
    # 控制台示例
#    - name: "console_debug"

    # 实例 a
    - name: "a"   # 名称
      type: "mqtt"
      enabled: false

      params:
        broker: 'tcp://x:1883'   # 地址
        qos: 1
        origins: ["*"]
        topics:
          # 第一个主题
          - { topic: a/1, key: t1 }
          - { topic: a/2, key: t2 }
        Headers:
          X-Token: abc

    # 实例 b
    - name: b
      type: console

web_ui:
  port: 8081
`

// patchInstance 读出实例 a，经 edit 修改后写回，返回新文件内容
func patchInstance(t *testing.T, content string, edit func(map[string]interface{})) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Northbound struct {
			Sinks []map[string]interface{} `yaml:"sinks"`
		} `yaml:"northbound"`
	}
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		t.Fatal(err)
	}
	cfg := doc.Northbound.Sinks[0]
	edit(cfg)
	if err := writeInstanceToFile(path, "northbound.sinks", "a", cfg); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func params(c map[string]interface{}) map[string]interface{} {
	return c["params"].(map[string]interface{})
}

func replaceOnce(t *testing.T, s, old, new string) string {
	t.Helper()
	if strings.Count(s, old) != 1 {
		t.Fatalf("%q 在样例中应出现一次", old)
	}
	return strings.Replace(s, old, new, 1)
}

func TestPatchYAMLKeepsFormatting(t *testing.T) {
	cases := []struct {
		name     string
		edit     func(map[string]interface{})
		old, new string
	}{
		{"没有修改", func(map[string]interface{}) {}, "", ""},
		{"键大小写与 viper 一致", func(c map[string]interface{}) {
			p := params(c)
			p["headers"] = map[string]interface{}{"x-token": "abc"}
			delete(p, "Headers")
			p["qos"] = float64(1) // JSON 解码出的数值类型
		}, "", ""},
		{"改标量", func(c map[string]interface{}) {
			c["enabled"] = true
			params(c)["broker"] = "tcp://y:1883"
			params(c)["qos"] = float64(1000000)
		}, "enabled: false\n\n      params:\n        broker: 'tcp://x:1883'   # 地址\n        qos: 1\n",
			"enabled: true\n\n      params:\n        broker: 'tcp://y:1883'   # 地址\n        qos: 1000000\n"},
		{"改流式映射中的值", func(c map[string]interface{}) {
			params(c)["topics"].([]interface{})[1].(map[string]interface{})["key"] = "x,y"
		}, "key: t2 }", `key: "x,y" }`},
		{"流式列表增加元素", func(c map[string]interface{}) {
			params(c)["origins"] = []interface{}{"a", "b"}
		}, `origins: ["*"]`, `origins: [a, b]`},
		{"追加列表元素", func(c map[string]interface{}) {
			p := params(c)
			p["topics"] = append(p["topics"].([]interface{}), map[string]interface{}{"topic": "a/3", "key": "t3"})
		}, "key: t2 }\n", "key: t2 }\n          - {key: t3, topic: a/3}\n"},
		{"删除列表中间元素", func(c map[string]interface{}) {
			p := params(c)
			p["topics"] = p["topics"].([]interface{})[1:]
		}, "          - { topic: a/1, key: t1 }\n", ""},
		{"增加键", func(c map[string]interface{}) {
			params(c)["retained"] = true
		}, "X-Token: abc\n", "X-Token: abc\n        retained: true\n"},
		{"删除键", func(c map[string]interface{}) {
			delete(params(c), "qos")
		}, "        qos: 1\n", ""},
		{"值改变结构", func(c map[string]interface{}) {
			params(c)["qos"] = map[string]interface{}{"level": 2}
		}, "        qos: 1\n", "        qos:\n          level: 2\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := patchSample
			if tc.old != "" {
				want = replaceOnce(t, want, tc.old, tc.new)
			}
			if got := patchInstance(t, patchSample, tc.edit); got != want {
				t.Errorf("结果不符:\n%s", got)
			}
		})
	}
}

func TestPatchYAMLKeepsCRLF(t *testing.T) {
	crlf := strings.ReplaceAll(patchSample, "\n", "\r\n")
	got := patchInstance(t, crlf, func(c map[string]interface{}) { c["enabled"] = true })
	if want := replaceOnce(t, crlf, "enabled: false", "enabled: true"); got != want {
		t.Errorf("结果不符: %q", got)
	}
}

func TestCreateInstanceKeepsFormatting(t *testing.T) {
	item := map[string]interface{}{"name": "c", "type": "console"}
	added := "    - name: c\n      type: console\n"
	cases := []struct{ name, content, want string }{
		{"追加到已有列表",
			patchSample,
			replaceOnce(t, patchSample, "      type: console\n", "      type: console\n"+added)},
		{"空列表", "northbound:\n  sinks: []\n\nweb_ui: {}\n", "northbound:\n  sinks:\n    - name: c\n      type: console\n\nweb_ui: {}\n"},
		{"缺少配置段", "# 注释\n\nweb_ui: {}\n", "# 注释\n\nweb_ui: {}\nnorthbound:\n  sinks:\n    - name: c\n      type: console\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := saveInstanceToFile(path, "northbound.sinks", "c", item, true); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("结果不符:\n%s", got)
			}
		})
	}
}

// 仓库配置中的每个实例原样保存不应改动文件，切换 enabled 只改一行
func TestRepoConfigSaveIsMinimal(t *testing.T) {
	for _, file := range []string{"../../config.yaml", "../../config_no_hotreload.yaml"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]interface{}
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		for section, list := range map[string]string{"southbound": "adapters", "northbound": "sinks"} {
			parent, _ := doc[section].(map[string]interface{})
			items, _ := parent[list].([]interface{})
			for _, entry := range items {
				cfg := entry.(map[string]interface{})
				name := cfg["name"].(string)
				path := filepath.Join(t.TempDir(), "config.yaml")
				if err := os.WriteFile(path, raw, 0o600); err != nil {
					t.Fatal(err)
				}
				save := func() []string {
					if err := writeInstanceToFile(path, section+"."+list, name, cfg); err != nil {
						t.Fatalf("%s %s: %v", file, name, err)
					}
					out, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					return strings.Split(string(out), "\n")
				}
				before := strings.Split(string(raw), "\n")
				if got := save(); strings.Join(got, "\n") != string(raw) {
					t.Errorf("%s: 原样保存 %s 改动了文件", file, name)
				}
				enabled, ok := cfg["enabled"].(bool)
				if !ok {
					continue
				}
				cfg["enabled"] = !enabled
				got := save()
				changed := 0
				for i := range min(len(got), len(before)) {
					if got[i] != before[i] {
						changed++
					}
				}
				if len(got) != len(before) || changed != 1 {
					t.Errorf("%s: 切换 %s 的 enabled 改动了 %d 行（行数 %d → %d）", file, name, changed, len(before), len(got))
				}
			}
		}
	}
}
