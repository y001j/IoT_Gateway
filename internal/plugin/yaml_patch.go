package plugin

// 对 YAML 文本做局部修改：用 yaml.v3 节点的行列号定位，只改写值发生变化的部分，
// 其余字节（空行、注释、对齐、键顺序、引号风格）原样保留。
// 整个文档重新编码会丢空行、挪动注释，所以不能直接用 yaml.Encoder 写回。

import (
	"bytes"
	"errors"
	"math"
	"reflect"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

var errCannotPatch = errors.New("无法在不改动其他内容的情况下修改配置文件（可能使用了锚点、合并键等写法），请手动编辑")

// textEdit 把 [start, end) 行替换为 lines；start == end 表示插入
type textEdit struct {
	start, end int
	lines      []string
}

// spanEdit 替换某一行中 [from, to) 范围的字符（按 rune 计）
type spanEdit struct {
	line, from, to int
	text           string
}

type yamlPatcher struct {
	lines []string
	edits []textEdit
	spans []spanEdit
}

// patchYAML 返回把 raw 的内容改为 want 后的文本。want 必须由 genericValue 生成。
func patchYAML(raw []byte, root *yaml.Node, want interface{}) ([]byte, error) {
	crlf := bytes.Contains(raw, []byte("\r\n"))
	text := string(raw)
	if crlf {
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	p := &yamlPatcher{lines: strings.Split(text, "\n")}
	if !p.patch(root, want, false) {
		return nil, errCannotPatch
	}
	out := p.apply()
	if crlf {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}

	// 写盘前核对：修改后的文本解析出来必须与期望一致
	var got interface{}
	if err := yaml.Unmarshal([]byte(out), &got); err != nil {
		return nil, errCannotPatch
	}
	if !reflect.DeepEqual(foldKeys(normalizeValue(got)), foldKeys(want)) {
		return nil, errCannotPatch
	}
	return []byte(out), nil
}

// genericValue 把任意配置值转换为 yaml 解码出的通用形式，便于比较和重新编码
func genericValue(v interface{}) (interface{}, error) {
	data, err := yaml.Marshal(normalizeValue(v))
	if err != nil {
		return nil, err
	}
	var out interface{}
	if err := yaml.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return normalizeValue(out), nil
}

// normalizeValue 统一数值类型：JSON 解码出的整数是 float64，直接编码会写成 1e+06
func normalizeValue(v interface{}) interface{} {
	switch t := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(t))
		for k, val := range t {
			out[k] = normalizeValue(val)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(t))
		for i, val := range t {
			out[i] = normalizeValue(val)
		}
		return out
	case int:
		return int64(t)
	case float64:
		if t == math.Trunc(t) && math.Abs(t) < 1<<53 {
			return int64(t)
		}
		return t
	default:
		return v
	}
}

// foldKeys 把映射的键转为小写：viper 读出的配置键是小写的
func foldKeys(v interface{}) interface{} {
	switch t := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(t))
		for k, val := range t {
			out[strings.ToLower(k)] = foldKeys(val)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(t))
		for i, val := range t {
			out[i] = foldKeys(val)
		}
		return out
	default:
		return v
	}
}

func nodeValue(n *yaml.Node) (interface{}, bool) {
	var v interface{}
	if err := n.Decode(&v); err != nil {
		return nil, false
	}
	return normalizeValue(v), true
}

func unchanged(n *yaml.Node, want interface{}) bool {
	old, ok := nodeValue(n)
	return ok && reflect.DeepEqual(foldKeys(old), foldKeys(want))
}

// patch 就地修改节点 n，使其值变为 want；做不到时返回 false，由上层整段重写
func (p *yamlPatcher) patch(n *yaml.Node, want interface{}, inFlow bool) bool {
	if unchanged(n, want) {
		return true
	}
	switch n.Kind {
	case yaml.ScalarNode:
		return p.patchScalar(n, want, inFlow)
	case yaml.MappingNode:
		m, ok := want.(map[string]interface{})
		if !ok {
			return false
		}
		if n.Style&yaml.FlowStyle != 0 {
			return p.patchFlow(n, m, func() bool { return p.patchFlowMapping(n, m) }, inFlow)
		}
		return p.tentatively(func() bool { return p.patchBlockMapping(n, m) })
	case yaml.SequenceNode:
		list, ok := want.([]interface{})
		if !ok {
			return false
		}
		if n.Style&yaml.FlowStyle != 0 {
			return p.patchFlow(n, list, func() bool { return p.patchFlowSequence(n, list) }, inFlow)
		}
		return p.tentatively(func() bool { return p.patchBlockSequence(n, list) })
	default:
		return false
	}
}

// tentatively 执行一组修改，失败时撤销已记录的部分
func (p *yamlPatcher) tentatively(fn func() bool) bool {
	edits, spans := len(p.edits), len(p.spans)
	if fn() {
		return true
	}
	p.edits, p.spans = p.edits[:edits], p.spans[:spans]
	return false
}

func (p *yamlPatcher) patchScalar(n *yaml.Node, want interface{}, inFlow bool) bool {
	switch want.(type) {
	case map[string]interface{}, []interface{}:
		return false
	}
	line, from := n.Line-1, n.Column-1
	if line < 0 || line >= len(p.lines) {
		return false
	}
	runes := []rune(p.lines[line])
	to, ok := scalarEnd(runes, from, n)
	if !ok {
		return false
	}
	text, ok := renderScalar(want, n.Style, inFlow)
	if !ok {
		return false
	}
	p.spans = append(p.spans, spanEdit{line: line, from: from, to: to, text: text})
	return true
}

// scalarEnd 返回单行标量在行内的结束位置；块标量、多行标量、带标签或锚点的返回 false
func scalarEnd(runes []rune, from int, n *yaml.Node) (int, bool) {
	if from < 0 || from >= len(runes) {
		return 0, false
	}
	switch {
	case n.Style&yaml.DoubleQuotedStyle != 0:
		if runes[from] != '"' {
			return 0, false
		}
		for i := from + 1; i < len(runes); i++ {
			switch runes[i] {
			case '\\':
				i++
			case '"':
				return i + 1, true
			}
		}
	case n.Style&yaml.SingleQuotedStyle != 0:
		if runes[from] != '\'' {
			return 0, false
		}
		for i := from + 1; i < len(runes); i++ {
			if runes[i] != '\'' {
				continue
			}
			if i+1 < len(runes) && runes[i+1] == '\'' {
				i++
				continue
			}
			return i + 1, true
		}
	case n.Style == 0:
		value := []rune(n.Value)
		end := from + len(value)
		if len(value) > 0 && end <= len(runes) && string(runes[from:end]) == n.Value {
			return end, true
		}
	}
	return 0, false
}

func renderScalar(v interface{}, style yaml.Style, inFlow bool) (string, bool) {
	var node yaml.Node
	if err := node.Encode(v); err != nil {
		return "", false
	}
	if s, ok := v.(string); ok {
		switch {
		case style&yaml.DoubleQuotedStyle != 0:
			node.Style = yaml.DoubleQuotedStyle
		case style&yaml.SingleQuotedStyle != 0:
			node.Style = yaml.SingleQuotedStyle
		case inFlow && strings.ContainsAny(s, ",[]{}:#"):
			node.Style = yaml.DoubleQuotedStyle
		}
	}
	lines, ok := encodeLines(&node)
	if !ok || len(lines) != 1 {
		return "", false
	}
	return lines[0], true
}

func encodeLines(v interface{}) ([]string, bool) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return nil, false
	}
	if err := enc.Close(); err != nil {
		return nil, false
	}
	return strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n"), true
}

// patchFlow 处理 {...} / [...]：优先逐项修改；增删成员时把整个集合按单行重写
func (p *yamlPatcher) patchFlow(n *yaml.Node, want interface{}, inPlace func() bool, inFlow bool) bool {
	if p.tentatively(inPlace) {
		return true
	}
	// 空的 [] / {} 变为非空时交给上层按块格式重写
	if len(n.Content) == 0 && !inFlow {
		return false
	}
	line, from := n.Line-1, n.Column-1
	if line < 0 || line >= len(p.lines) {
		return false
	}
	to, ok := flowEnd([]rune(p.lines[line]), from)
	if !ok {
		return false
	}
	var node yaml.Node
	if err := node.Encode(want); err != nil {
		return false
	}
	setFlowStyle(&node)
	lines, ok := encodeLines(&node)
	if !ok || len(lines) != 1 {
		return false
	}
	p.spans = append(p.spans, spanEdit{line: line, from: from, to: to, text: lines[0]})
	return true
}

func (p *yamlPatcher) patchFlowMapping(n *yaml.Node, want map[string]interface{}) bool {
	keys, ok := matchKeys(n, want)
	if !ok || len(keys) != len(want) || len(keys)*2 != len(n.Content) {
		return false
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, ok := keys[n.Content[i].Value]
		if !ok || !p.patch(n.Content[i+1], want[key], true) {
			return false
		}
	}
	return true
}

func (p *yamlPatcher) patchFlowSequence(n *yaml.Node, want []interface{}) bool {
	if len(n.Content) != len(want) {
		return false
	}
	for i, item := range n.Content {
		if !p.patch(item, want[i], true) {
			return false
		}
	}
	return true
}

// flowEnd 返回单行流式集合的结束位置
func flowEnd(runes []rune, from int) (int, bool) {
	if from < 0 || from >= len(runes) || (runes[from] != '{' && runes[from] != '[') {
		return 0, false
	}
	depth := 0
	var quote rune
	for i := from; i < len(runes); i++ {
		c := runes[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
	}
	return 0, false
}

func setFlowStyle(n *yaml.Node) {
	if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
		n.Style |= yaml.FlowStyle
	}
	for _, c := range n.Content {
		setFlowStyle(c)
	}
}

// matchKeys 建立 文件中的键 → want 中的键 的对应关系（先精确匹配，再忽略大小写，保留文件中的写法）
func matchKeys(n *yaml.Node, want map[string]interface{}) (map[string]string, bool) {
	matched := make(map[string]string)
	used := make(map[string]bool)
	for _, exact := range []bool{true, false} {
		for i := 0; i+1 < len(n.Content); i += 2 {
			name := n.Content[i].Value
			if n.Content[i].Tag == "!!merge" {
				return nil, false
			}
			if _, done := matched[name]; done {
				continue
			}
			for key := range want {
				if !used[key] && (key == name || (!exact && strings.EqualFold(key, name))) {
					matched[name], used[key] = key, true
					break
				}
			}
		}
	}
	return matched, true
}

func (p *yamlPatcher) patchBlockMapping(n *yaml.Node, want map[string]interface{}) bool {
	keys, ok := matchKeys(n, want)
	if !ok || len(n.Content) < 2 || len(want) == 0 {
		return false
	}
	indent := n.Content[0].Column - 1
	end := 0
	used := make(map[string]bool)
	for i := 0; i+1 < len(n.Content); i += 2 {
		keyNode, valNode := n.Content[i], n.Content[i+1]
		line := keyNode.Line - 1
		if line < 0 || line >= len(p.lines) || keyNode.Column-1 != indent {
			return false
		}
		end = p.blockEnd(line, indent, valNode.Kind == yaml.SequenceNode && valNode.Style&yaml.FlowStyle == 0)
		key, kept := keys[keyNode.Value]
		if !kept {
			// 与 "- " 同行的第一个键不能单独删除
			if strings.TrimSpace(string([]rune(p.lines[line])[:indent])) != "" {
				return false
			}
			p.edits = append(p.edits, textEdit{start: line, end: end})
			continue
		}
		used[key] = true
		if p.patch(valNode, want[key], false) {
			continue
		}
		if !p.rewriteEntry(keyNode, valNode, want[key], end) {
			return false
		}
	}

	var added []string
	for key := range want {
		if !used[key] {
			added = append(added, key)
		}
	}
	if len(added) == 0 {
		return true
	}
	sort.Strings(added)
	pad := strings.Repeat(" ", indent)
	var lines []string
	for _, key := range added {
		encoded, ok := encodeLines(map[string]interface{}{key: want[key]})
		if !ok {
			return false
		}
		for _, l := range encoded {
			lines = append(lines, pad+l)
		}
	}
	p.edits = append(p.edits, textEdit{start: end, end: end, lines: lines})
	return true
}

// rewriteEntry 重写 "键: 值" 整段（值的结构发生了变化时）
func (p *yamlPatcher) rewriteEntry(keyNode, valNode *yaml.Node, want interface{}, end int) bool {
	line, col := keyNode.Line-1, keyNode.Column-1
	var value yaml.Node
	if err := value.Encode(want); err != nil {
		return false
	}
	if value.Kind == yaml.ScalarNode {
		value.LineComment = valNode.LineComment
	}
	key := *keyNode
	key.HeadComment, key.FootComment = "", ""
	encoded, ok := encodeLines(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{&key, &value}})
	if !ok {
		return false
	}
	prefix := string([]rune(p.lines[line])[:col])
	pad := strings.Repeat(" ", col)
	lines := make([]string, len(encoded))
	for i, l := range encoded {
		if i == 0 {
			lines[i] = prefix + l
		} else {
			lines[i] = pad + l
		}
	}
	p.edits = append(p.edits, textEdit{start: line, end: end, lines: lines})
	return true
}

type seqItem struct {
	line, end, dash int
}

func (p *yamlPatcher) patchBlockSequence(n *yaml.Node, want []interface{}) bool {
	if len(n.Content) == 0 || len(want) == 0 {
		return false
	}
	items := make([]seqItem, len(n.Content))
	for i, item := range n.Content {
		line, col := item.Line-1, item.Column-1
		if line < 0 || line >= len(p.lines) {
			return false
		}
		runes := []rune(p.lines[line])
		if col > len(runes) {
			return false
		}
		before := strings.TrimRight(string(runes[:col]), " ")
		if !strings.HasSuffix(before, "-") {
			return false
		}
		dash := len([]rune(before)) - 1
		items[i] = seqItem{line: line, dash: dash, end: p.blockEnd(line, dash, false)}
	}

	// 跳过首尾没有变化的元素，使中间增删一项时不牵动其他元素
	head := 0
	for head < len(n.Content) && head < len(want) && unchanged(n.Content[head], want[head]) {
		head++
	}
	tail := 0
	for tail < len(n.Content)-head && tail < len(want)-head &&
		unchanged(n.Content[len(n.Content)-1-tail], want[len(want)-1-tail]) {
		tail++
	}
	oldMid, newMid := len(n.Content)-head-tail, len(want)-head-tail

	paired := min(oldMid, newMid)
	for i := head; i < head+paired; i++ {
		if p.patch(n.Content[i], want[i], false) {
			continue
		}
		lines, ok := renderItem(want[i], n.Content[i], items[i].dash)
		if !ok {
			return false
		}
		p.edits = append(p.edits, textEdit{start: items[i].line, end: items[i].end, lines: lines})
	}
	for i := head + paired; i < head+oldMid; i++ {
		p.edits = append(p.edits, textEdit{start: items[i].line, end: items[i].end})
	}
	if newMid > paired {
		at := items[0].line
		if head+paired > 0 {
			at = items[head+paired-1].end
		}
		var lines []string
		for i := head + paired; i < head+newMid; i++ {
			rendered, ok := renderItem(want[i], n.Content[len(n.Content)-1], items[0].dash)
			if !ok {
				return false
			}
			lines = append(lines, rendered...)
		}
		p.edits = append(p.edits, textEdit{start: at, end: at, lines: lines})
	}
	return true
}

// renderItem 编码一个列表元素，沿用相邻元素的流式/块格式
func renderItem(v interface{}, like *yaml.Node, dash int) ([]string, bool) {
	var node yaml.Node
	if err := node.Encode(v); err != nil {
		return nil, false
	}
	if like.Style&yaml.FlowStyle != 0 {
		setFlowStyle(&node)
	}
	encoded, ok := encodeLines(&node)
	if !ok {
		return nil, false
	}
	pad := strings.Repeat(" ", dash)
	lines := make([]string, len(encoded))
	for i, l := range encoded {
		if i == 0 {
			lines[i] = pad + "- " + l
		} else {
			lines[i] = pad + "  " + l
		}
	}
	return lines, true
}

// blockEnd 返回从 start 行开始、缩进大于 indent 的内容块的结束行（不含）；
// 末尾的空行和注释不算在块内。sameIndentDash 用于与键同缩进书写的列表。
func (p *yamlPatcher) blockEnd(start, indent int, sameIndentDash bool) int {
	end := start + 1
	for i := start + 1; i < len(p.lines); i++ {
		trimmed := strings.TrimLeft(p.lines[i], " ")
		if strings.TrimSpace(trimmed) == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		depth := len(p.lines[i]) - len(trimmed)
		isDash := trimmed == "-" || strings.HasPrefix(trimmed, "- ")
		if depth < indent || (depth == indent && !(sameIndentDash && isDash)) {
			break
		}
		end = i + 1
	}
	return end
}

func (p *yamlPatcher) apply() string {
	// 先做行内替换（从右向左，避免列号偏移），它们不改变行号
	sort.Slice(p.spans, func(i, j int) bool {
		if p.spans[i].line != p.spans[j].line {
			return p.spans[i].line < p.spans[j].line
		}
		return p.spans[i].from > p.spans[j].from
	})
	for _, s := range p.spans {
		runes := []rune(p.lines[s.line])
		p.lines[s.line] = string(runes[:s.from]) + s.text + string(runes[s.to:])
	}

	// 同一位置的插入排在替换之前；多个插入保持记录顺序（内层先于外层）
	sort.SliceStable(p.edits, func(i, j int) bool {
		a, b := p.edits[i], p.edits[j]
		if a.start != b.start {
			return a.start < b.start
		}
		return a.start == a.end && b.start != b.end
	})
	var out []string
	next := 0
	for _, e := range p.edits {
		if e.start > next {
			out = append(out, p.lines[next:e.start]...)
		}
		out = append(out, e.lines...)
		next = max(next, e.end)
	}
	out = append(out, p.lines[next:]...)
	return strings.Join(out, "\n")
}
