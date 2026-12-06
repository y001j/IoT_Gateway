package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rs/zerolog/log"
	"gopkg.in/yaml.v3"

	"github.com/y001j/IoT_Gateway/internal/northbound"
	"github.com/y001j/IoT_Gateway/internal/southbound"
)

// SecretMask 配置接口中隐藏敏感字段使用的占位值
const SecretMask = "******"

// IsSecretKey 判断配置项是否为密码、令牌等敏感字段
func IsSecretKey(key string) bool {
	k := strings.ToLower(key)
	for _, word := range []string{"password", "passwd", "secret", "token", "api_key", "apikey", "credential", "private_key"} {
		if strings.Contains(k, word) {
			return true
		}
	}
	return false
}

// MaskSecrets 把配置中非空的敏感字段替换为 SecretMask（原地修改）
func MaskSecrets(v interface{}) {
	switch t := v.(type) {
	case map[string]interface{}:
		for k, val := range t {
			if IsSecretKey(k) {
				if str, ok := val.(string); !ok || str != "" {
					t[k] = SecretMask
				}
				continue
			}
			MaskSecrets(val)
		}
	case []interface{}:
		for _, val := range t {
			MaskSecrets(val)
		}
	}
}

// restoreMaskedSecrets 用旧配置中的值替换新配置里仍是 SecretMask 的敏感字段
// （页面上读到的配置已隐藏敏感字段，保存时不应把占位值写回）
func restoreMaskedSecrets(newCfg, oldCfg interface{}) {
	switch n := newCfg.(type) {
	case map[string]interface{}:
		o, _ := oldCfg.(map[string]interface{})
		for k, val := range n {
			if IsSecretKey(k) && val == SecretMask {
				if o != nil {
					if old, ok := o[k]; ok {
						n[k] = old
						continue
					}
				}
				delete(n, k)
				continue
			}
			var oldVal interface{}
			if o != nil {
				oldVal = o[k]
			}
			restoreMaskedSecrets(val, oldVal)
		}
	case []interface{}:
		o, _ := oldCfg.([]interface{})
		for i, val := range n {
			var oldVal interface{}
			if i < len(o) {
				oldVal = o[i]
			}
			restoreMaskedSecrets(val, oldVal)
		}
	}
}

// ErrInvalidInstanceConfig 实例配置无效（校验失败、修改了名称或类型等），Web 接口据此返回 400
var ErrInvalidInstanceConfig = errors.New("插件配置无效")

// invalidConfigError 校验失败的错误：文字是具体原因，errors.Is 可识别为 ErrInvalidInstanceConfig
type invalidConfigError struct{ msg string }

func (e *invalidConfigError) Error() string        { return e.msg }
func (e *invalidConfigError) Is(target error) bool { return target == ErrInvalidInstanceConfig }

func invalidConfig(format string, args ...interface{}) error {
	return &invalidConfigError{msg: fmt.Sprintf(format, args...)}
}

// ErrInstanceNotConfigured 实例不在配置文件中（例如插件目录里的外部插件），无法在页面上修改
var ErrInstanceNotConfigured = errors.New("只能修改 config.yaml 中定义的适配器和连接器")

// ErrInstanceExists 表示实例名已被现有实例或外部插件占用。
var ErrInstanceExists = errors.New("插件实例名称已存在")

var instanceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// CreateInstanceConfig 保存一个默认停用的内置实例，供插件列表和启停接口立即使用。
func (m *Manager) CreateInstanceConfig(kind PluginType, name, typ string, cfg map[string]interface{}) error {
	if !instanceNamePattern.MatchString(name) || name == "rules" {
		return invalidConfig("实例名称须由 1–64 个字母、数字、下划线或短横线组成，以字母或数字开头，且不能使用 rules")
	}
	var key string
	switch kind {
	case TypeAdapter:
		key = "southbound.adapters"
	case TypeSink:
		if typ == northbound.LegacyNATSSubscriberType {
			return invalidConfig("请选择输出连接器，并直接配置 subscriptions")
		}
		key = "northbound.sinks"
	default:
		return invalidConfig("未知的插件类别 %q", kind)
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	_, configuredAdapter := m.findPluginConfigMap(name, string(TypeAdapter))
	_, configuredSink := m.findPluginConfigMap(name, string(TypeSink))
	_, runningAdapter := m.adapters[name]
	_, runningSink := m.sinks[name]
	_, external := m.loader.Get(name)
	if configuredAdapter || configuredSink || runningAdapter || runningSink || external {
		return ErrInstanceExists
	}
	if cfg == nil {
		return invalidConfig("配置必须是一个 JSON 对象")
	}
	merged := copyConfigValue(cfg).(map[string]interface{})
	merged["name"], merged["type"], merged["enabled"] = name, typ, false
	if raw, ok := merged["config"]; ok {
		settings, ok := raw.(map[string]interface{})
		if !ok {
			return invalidConfig("config 必须是一个 JSON 对象")
		}
		settings["name"], settings["type"] = name, typ
	}
	restoreMaskedSecrets(merged, nil)
	if err := validateBuiltinInstance(kind, name, typ, merged); err != nil {
		return err
	}
	path := m.v.ConfigFileUsed()
	if path == "" {
		return errors.New("网关没有使用配置文件，无法保存")
	}
	if err := saveInstanceToFile(path, key, name, merged, true); err != nil {
		return fmt.Errorf("写入配置文件失败: %w", err)
	}
	list, _ := m.v.Get(key).([]interface{})
	updated := make([]interface{}, len(list)+1)
	copy(updated, list)
	updated[len(list)] = merged
	m.v.Set(key, updated)
	m.invalidatePluginCache()
	log.Info().Str("instance", name).Str("type", typ).Msg("已创建插件实例")
	return nil
}

// prepareInstanceConfig 校验并补全新配置：名称、类型不能修改，敏感字段的占位值换回原值，
// 再用新配置初始化一个临时实例（不启动），配置有误时返回错误
func (m *Manager) prepareInstanceConfig(name string, cfg map[string]interface{}) (kind PluginType, merged, old map[string]interface{}, err error) {
	for _, k := range []PluginType{TypeAdapter, TypeSink} {
		if c, ok := m.findPluginConfigMap(name, string(k)); ok {
			kind, old = k, c
			break
		}
	}
	if old == nil {
		return "", nil, nil, ErrInstanceNotConfigured
	}
	merged = copyConfigValue(cfg).(map[string]interface{})
	typ, _ := old["type"].(string)
	if n, ok := merged["name"]; ok && n != name {
		return "", nil, nil, invalidConfig("不能修改实例名称（%v）", n)
	}
	if t, ok := merged["type"]; ok && t != typ {
		return "", nil, nil, invalidConfig("不能修改插件类型（%v → %v），请新建实例", typ, t)
	}
	merged["name"], merged["type"] = name, typ
	restoreMaskedSecrets(merged, old)

	if err := validateBuiltinInstance(kind, name, typ, merged); err != nil {
		return "", nil, nil, err
	}
	return kind, merged, old, nil
}

func validateBuiltinInstance(kind PluginType, name, typ string, merged map[string]interface{}) error {
	if kind == TypeAdapter {
		a, ok := southbound.Create(typ)
		if !ok {
			return invalidConfig("未知的适配器类型 %s", typ)
		}
		data, err := adapterConfigData(merged, name, typ)
		if err != nil {
			return invalidConfig("配置无法序列化: %v", err)
		}
		if err := a.Init(data); err != nil {
			return invalidConfig("配置校验失败: %v", err)
		}
	} else {
		// 连接器的 Init 可能连接目标系统（redis 会 ping、jetstream 会建立连接），这里只做结构校验；
		// 实例正在运行时用新配置重启，失败则回滚（UpdateInstanceConfig）
		if _, ok := northbound.Registry[typ]; !ok {
			return invalidConfig("未知的连接器类型 %s", typ)
		}
		if _, err := parseSinkRouting(merged); err != nil {
			return invalidConfig("配置校验失败: %v", err)
		}
		data, err := sinkConfigData(merged, name, typ)
		if err != nil {
			return invalidConfig("配置无法序列化: %v", err)
		}
		var standard northbound.StandardConfig
		if err := json.Unmarshal(data, &standard); err != nil {
			return invalidConfig("配置校验失败: %v", err)
		}
		if len(standard.Params) > 0 && standard.Params[0] != '{' && string(standard.Params) != "null" {
			return invalidConfig("params 必须是一个 JSON 对象")
		}
	}
	return nil
}

// ValidateInstanceConfig 只校验，不保存
func (m *Manager) ValidateInstanceConfig(name string, cfg map[string]interface{}) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, _, _, err := m.prepareInstanceConfig(name, cfg)
	return err
}

// UpdateInstanceConfig 校验后把实例配置写回配置文件（只替换该实例这一项，文件其余部分和注释保留），
// 更新内存中的配置；实例正在运行时用新配置重启，重启失败则回滚到旧配置。返回是否重启了实例。
func (m *Manager) UpdateInstanceConfig(name string, cfg map[string]interface{}) (restarted bool, err error) {
	m.mu.Lock()
	kind, merged, old, err := m.prepareInstanceConfig(name, cfg)
	if err != nil {
		m.mu.Unlock()
		return false, err
	}
	key := "southbound.adapters"
	if kind == TypeSink {
		key = "northbound.sinks"
	}
	path := m.v.ConfigFileUsed()
	if path == "" {
		m.mu.Unlock()
		return false, errors.New("网关没有使用配置文件，无法保存")
	}
	before, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		m.mu.Unlock()
		return false, fmt.Errorf("读取配置文件失败: %w", err)
	}
	if err := m.applyInstanceConfigLocked(path, key, name, merged); err != nil {
		m.mu.Unlock()
		return false, err
	}
	after, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		m.mu.Unlock()
		return false, fmt.Errorf("读取配置文件失败: %w", err)
	}
	_, runningAdapter := m.adapters[name]
	_, runningSink := m.sinks[name]
	m.mu.Unlock()

	log.Info().Str("instance", name).Str("file", path).Msg("插件实例配置已保存")
	if !runningAdapter && !runningSink {
		return false, nil
	}
	if err := m.RestartPlugin(name); err != nil {
		// 新配置无法启动：恢复旧配置并用它重新启动，避免实例停摆、配置文件留下坏配置
		m.mu.Lock()
		rbErr := m.rollbackInstanceConfigLocked(path, key, name, old, before, after)
		m.mu.Unlock()
		if rbErr != nil {
			return false, fmt.Errorf("新配置启动失败（%v），恢复旧配置也失败: %w", err, rbErr)
		}
		if rsErr := m.StartPlugin(name); rsErr != nil {
			log.Error().Err(rsErr).Str("instance", name).Msg("恢复旧配置后启动失败")
		}
		return false, fmt.Errorf("新配置启动失败，已恢复原配置: %w", err)
	}
	return true, nil
}

// applyInstanceConfigLocked 写入配置文件并更新内存中的配置（持有 m.mu）
func (m *Manager) applyInstanceConfigLocked(path, key, name string, cfg map[string]interface{}) error {
	if err := writeInstanceToFile(path, key, name, cfg); err != nil {
		return fmt.Errorf("写入配置文件失败: %w", err)
	}
	m.setInstanceInMemoryLocked(key, name, cfg)
	return nil
}

// rollbackInstanceConfigLocked 恢复保存前的配置。文件在此期间没有其他改动时原样写回旧内容，
// 否则只把该实例改回旧值。
func (m *Manager) rollbackInstanceConfigLocked(path, key, name string, old map[string]interface{}, before, after []byte) error {
	current, err := os.ReadFile(filepath.Clean(path))
	if err != nil || !bytes.Equal(current, after) {
		return m.applyInstanceConfigLocked(path, key, name, old)
	}
	if err := replaceFile(path, before); err != nil {
		return fmt.Errorf("写入配置文件失败: %w", err)
	}
	m.setInstanceInMemoryLocked(key, name, old)
	return nil
}

func (m *Manager) setInstanceInMemoryLocked(key, name string, cfg map[string]interface{}) {
	list, _ := m.v.Get(key).([]interface{})
	updated := make([]interface{}, len(list))
	for i, item := range list {
		updated[i] = item
		if c, ok := item.(map[string]interface{}); ok && c["name"] == name {
			updated[i] = cfg
		}
	}
	m.v.Set(key, updated)
	m.invalidatePluginCache()
}

// writeInstanceToFile 在 YAML 文件中找到 key（如 northbound.sinks）列表里 name 匹配的一项并修改为 cfg，
// 只改写值发生变化的部分，空行、注释和书写格式保持不变（yaml_patch.go）
func writeInstanceToFile(path, key, name string, cfg map[string]interface{}) error {
	return saveInstanceToFile(path, key, name, cfg, false)
}

func saveInstanceToFile(path, key, name string, cfg map[string]interface{}, create bool) error {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return errors.New("配置文件为空")
	}
	root := doc.Content[0]
	if create {
		// 也检查磁盘上已手动添加、但运行中的网关尚未加载的实例。
		for _, section := range []struct{ name, list string }{{"southbound", "adapters"}, {"northbound", "sinks"}} {
			list := mappingValue(mappingValue(root, section.name), section.list)
			if list != nil && list.Kind == yaml.SequenceNode && yamlInstance(list, name) != nil {
				return ErrInstanceExists
			}
		}
	}

	// 在解码出的值上做修改，再把差异写回文本
	var current interface{}
	if err := root.Decode(&current); err != nil {
		return err
	}
	value, err := genericValue(cfg)
	if err != nil {
		return err
	}
	want, err := setInstance(normalizeValue(current), strings.Split(key, "."), key, name, value, create)
	if err != nil {
		return err
	}
	out, err := patchYAML(raw, root, want)
	if err != nil {
		return err
	}
	if bytes.Equal(out, raw) {
		return nil
	}
	return replaceFile(path, out)
}

// setInstance 返回在 node 中沿 parts 找到实例列表并替换（或追加）实例后的值
func setInstance(node interface{}, parts []string, key, name string, value interface{}, create bool) (interface{}, error) {
	if len(parts) == 0 {
		list, ok := node.([]interface{})
		if !ok && !(create && node == nil) {
			return nil, fmt.Errorf("%s 不是列表", key)
		}
		if create {
			return append(list, value), nil
		}
		for i, item := range list {
			if m, ok := item.(map[string]interface{}); ok && m["name"] == name {
				list[i] = value
				return list, nil
			}
		}
		return nil, fmt.Errorf("配置文件的 %s 中没有 %s", key, name)
	}
	m, ok := node.(map[string]interface{})
	if !ok {
		if !create || node != nil {
			return nil, fmt.Errorf("配置文件中的 %s 上级必须是映射", key)
		}
		m = map[string]interface{}{}
	}
	child, exists := m[parts[0]]
	if !exists && !create {
		return nil, fmt.Errorf("配置文件中没有 %s", key)
	}
	updated, err := setInstance(child, parts[1:], key, name, value, create)
	if err != nil {
		return nil, err
	}
	m[parts[0]] = updated
	return m, nil
}

// replaceFile 先写临时文件再改名，避免写到一半的文件
func replaceFile(path string, data []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // 改名成功后文件已不存在，Remove 返回错误可忽略
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func yamlInstance(list *yaml.Node, name string) *yaml.Node {
	for _, item := range list.Content {
		if field := mappingValue(item, "name"); field != nil && field.Value == name {
			return item
		}
	}
	return nil
}

// mappingValue 返回 YAML 映射节点中键对应的值节点
func mappingValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}
