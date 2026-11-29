# 规则引擎

规则引擎订阅采集数据，对每个数据点匹配规则，条件成立时按顺序执行规则的动作：告警、转换、过滤、聚合、转发、写入设备。代码在 `internal/rules/`（动作在 `internal/rules/actions/`）。

文档中的 ```json 示例都会被 `go test ./internal/rules/actions/ -run TestDocJSONExamplesAreValid` 用规则引擎的校验检查一遍。

## 1. 数据流

```
适配器 → 插件管理器管道 → NATS iot.data.<设备>.<键>
                              │
                              ▼  订阅 rule_engine.subject（默认 iot.data.>）
                      规则索引筛选候选规则
                              │
                              ▼  按 hash(设备, 键) 分片的工作池（同一序列有序）
                      条件求值 → 动作管道
                              │
       ┌──────────────┬───────┴────────┬──────────────┬─────────────┐
       ▼              ▼                ▼              ▼             ▼
 iot.alerts.*   transformed.*   iot.rules.aggregate.*  iot.rules.forward.*  设备写入
```

- 规则引擎只处理 NATS 上的 `iot.data.>`；规则输出带 `Iot-Origin: rule-engine` 消息头，规则引擎会忽略这类消息，即使把结果转发回 `iot.data.*` 也不会形成环路。
- 每个数据点只有一个 `key` 和一个 `value`。"温度大于 30 且湿度小于 60"这类跨数据点的条件无法用一条规则表达；需要时先用聚合或在设备侧合并。
- 规则索引只使用"必然成立"的约束（只经过 AND 可达的 `device_id`、`key`、`type` 等值条件）筛选候选规则；条件里写明 `device_id`/`key` 能明显减少求值次数。

## 2. 规则结构

规则文件是 `rules_dir`（默认 `./rules`，包括子目录）下的 JSON 文件，内容可以是一条规则或规则数组。也可以通过 Web 界面或 `/api/v1/rules` 接口创建（同样保存为文件）。

```json
{
  "id": "temperature_alert",
  "name": "温度告警",
  "description": "温度超过 40 时告警",
  "enabled": true,
  "priority": 100,
  "conditions": {
    "and": [
      {"field": "key", "operator": "eq", "value": "temperature"},
      {"field": "value", "operator": "gt", "value": 40}
    ]
  },
  "actions": [
    {"type": "alert", "config": {"level": "warning", "message": "{{.DeviceID}} 温度过高: {{.Value}}", "throttle": "5m"}}
  ],
  "tags": {"category": "environment"}
}
```

| 字段 | 说明 |
|---|---|
| `id`、`name` | 必填，`id` 全局唯一 |
| `enabled` | 是否启用 |
| `priority` | 同一数据点匹配多条规则时，**数值大的先执行** |
| `conditions` | 条件，见下节 |
| `actions` | 动作列表，按顺序执行 |
| `tags`、`description`、`version` | 可选 |

每个动作还可以配置执行选项（见 [4.8 动作的执行选项](#48-动作的执行选项)）：`timeout`、`retry`、`async`。

## 3. 条件

### 3.1 简单条件

```json
{"field": "value", "operator": "gte", "value": 30}
```

**字段**：`device_id`、`key`、`value`、`type`、`timestamp`、`tags.<名称>`；复合数据的子字段，如 `value.latitude`、`value.x`、`value.r`（见 [复合数据类型](complex_data_types.md)）。其他名称按标签名查找。**数据点没有该标签时条件求值失败，整条规则不执行**（`not` 也不会把它变成"成立"），所以只对一定带有该标签的数据引用标签。

**操作符**：`eq`（缺省）、`ne`、`gt`、`gte`、`lt`、`lte`、`contains`、`startswith`、`endswith`、`regex`。数值按数值比较，标签值等字符串也会尝试转为数值比较。

### 3.2 组合条件

```json
{
  "or": [
    {"field": "device_id", "operator": "startswith", "value": "temp_"},
    {"and": [
      {"field": "key", "operator": "eq", "value": "humidity"},
      {"not": {"field": "device_id", "operator": "endswith", "value": "_test"}}
    ]}
  ]
}
```

AND/OR 分别写在 `and`、`or` 数组中，取反写在 `not` 对象中（也可以加 `"type": "and"` / `"type": "or"`，可省略）。不要写成 `"conditions": [...]`，这个字段不存在，规则会校验失败。

### 3.3 表达式条件

```json
{"type": "expression", "expression": "key == 'temperature' && value > 30 && hour >= 8"}
```

表达式使用 Go 的语法（`&&`、`||`、`!`、比较、四则运算，字符串可以用单引号）。

- **变量**：`device_id`、`key`、`value`、`num_value`、`quality`、`timestamp`、`tags.<名称>`，时间相关的 `hour`、`minute`、`weekday`、`timestamp_unix` 等；复合数据可以访问子字段（`value.x`、`value.latitude`）。
- **函数**：数学 `abs`、`sqrt`、`pow`、`min`、`max`、`floor`、`ceil`、`round`、`isNaN`；字符串 `len`、`upper`、`lower`、`contains`、`startsWith`、`endsWith`、`regex`；时间 `now`、`timeFormat`、`timeDiff`、`time_range`；类型转换 `toNumber`、`toString`、`toBool`；向量/数组/矩阵/时间序列函数，如 `vectorMagnitude`、`arrayMean`、`matrixTrace`、`timeSeriesTrend`（完整列表见 `internal/rules/expression.go` 中各函数的 `Name()`）。
- `type` 是 Go 关键字，不能在表达式中使用；按数据类型筛选请用简单条件 `{"field": "type", "operator": "eq", "value": "float"}`。
- 只用到基础变量（`device_id`、`key`、`value`、`timestamp`、`quality`、`num_value`）的表达式求值最快。
- 保存和加载规则时会检查表达式语法，语法错误的规则会被拒绝。

`type: "lua"` 未实现，规则校验会拒绝。

## 4. 动作管道

动作按顺序执行，前一个动作的结果决定后一个动作的输入：

| 动作 | 对后续动作的影响 |
|---|---|
| `filter` | 判定过滤时**终止**后续动作 |
| `transform` | 转换后的数据点作为后续动作的输入 |
| `aggregate` | 窗口产出结果时，结果点作为后续输入；还没产出结果时**终止** |
| `alert`、`forward`、`write` | 不改变输入 |

单个动作失败不影响后续动作。

### 4.1 alert：告警

```json
{
  "type": "alert",
  "config": {
    "level": "warning",
    "message": "{{.DeviceID}} 温度过高: {{.Value}}",
    "throttle": "5m",
    "channels": [
      {"type": "console"},
      {"type": "webhook", "config": {"url": "https://example.com/hooks/iot"}}
    ]
  }
}
```

| 配置 | 说明 |
|---|---|
| `level` | `info`（默认）/ `warning` / `error` / `critical` |
| `message` | 消息模板：`{{.DeviceID}}`、`{{.Key}}`、`{{.Value}}`、`{{.Type}}`、`{{.RuleID}}`、`{{.RuleName}}`、`{{.Timestamp}}` |
| `condition` | 可选。对动作的**输入点**再判断一次：与规则条件写法相同的对象，或表达式字符串（如 `"agg_max > 40"`） |
| `throttle` | 同一规则/设备/数据点的最小告警间隔，`"5m"` 或秒数 |
| `for` | 条件需要持续成立多久才告警，`"30s"` 或秒数 |
| `resolve_on_recover` | 条件不再成立时发布恢复事件 `iot.alerts.resolved`，Web 端的告警自动解决 |
| `notify` | "告警管理 → 通知渠道"中配置的渠道（名称或 ID，字符串或数组），由 Web 告警服务发送（邮件、短信、钉钉、Slack、Webhook）。渠道设置了自动通知级别时，不配置 `notify` 也会收到 |
| `channels` | 规则引擎直接发送的渠道，写成类型字符串或 `{type, config}`：`console`（默认）、`webhook`（`url`、`token`）、`nats`（`subject`）、`email`（`smtp_host`、`smtp_port`、`username`、`password`、`from`、`to`，465 端口用 SSL，其他端口支持时用 STARTTLS；可选 `subject` 模板）、`sms`（短信网关 `service_url`、`api_key`、`api_secret`、`phone_numbers`）。webhook、email、sms 在后台发送（最多 32 个并发），失败记录在日志中。配置在保存规则时校验 |

告警总是发布到 `iot.alerts.triggered` 和 `iot.alerts.triggered.<level>`，Web 告警页面据此显示。

- **无状态**（只配置 `throttle` 或什么都不配）：每次命中都告警，节流间隔内只告警一次。没有节流时每个数据点都会告警，Web 端会把同一规则/设备/数据点未解决的告警合并为一条并累加次数。
- **有状态**（配置了 `for` 或 `resolve_on_recover`）：每次"异常 → 恢复"只告警一次。规则条件不再匹配或 `condition` 不再成立时视为恢复。

```json
{
  "type": "alert",
  "config": {"level": "critical", "message": "{{.DeviceID}} 持续高温", "for": "1m", "resolve_on_recover": true}
}
```

告警和通知渠道的更多说明见 [告警与通知](alerts.md)。

### 4.2 transform：转换

```json
{
  "type": "transform",
  "config": {
    "type": "unit_convert",
    "parameters": {"from": "C", "to": "F"},
    "output_key": "temperature_f",
    "precision": 1
  }
}
```

| 配置 | 说明 |
|---|---|
| `type` | 转换类型，见下表 |
| `parameters` | 转换参数（也可以直接写在 `config` 顶层） |
| `output_key` | 输出数据点的键（默认沿用原键） |
| `output_type` | 输出类型，如 `float`、`int`、`string` |
| `precision` | 保留的小数位数 |
| `error_action` | 转换失败时：`error`（默认，动作失败）/ `ignore`（保留原值）/ `default`（使用 `default_value`） |
| `add_tags` | 给输出数据点添加标签 |
| `publish_subject` | 发布主题，默认 `transformed.<设备>.<键>` |

数值转换：

| 类型 | 参数 |
|---|---|
| `scale` | `factor` |
| `offset` | `offset` |
| `unit_convert` | `from`、`to`：温度 `C`/`F`/`K`，长度 `m`/`km`/`cm`/`mm`/`ft`/`in` |
| `expression` | `expression`，如 `"value * 1.8 + 32"` |
| `lookup` | `table`（值 → 结果的对象）、`default` |
| `map` | `mapping` |
| `round` | `decimals`（未配置时使用 `precision`） |
| `clamp` | `min`、`max` |
| `format` | `format`（printf 格式） |
| `pass_through` / `identity` | 不变 |

复合数据转换（GPS、向量、颜色、数组等）有 `geo_distance`、`geo_bearing`、`geo_geofence`、`vector_magnitude`、`vector_normalize`、`vector_stats`、`color_convert`、`array_aggregate`、`array_filter`、`timeseries_analysis` 等，见 [复合数据类型](complex_data_types.md)。

### 4.3 filter：过滤

```json
{"type": "filter", "config": {"type": "range", "min": -40, "max": 85}}
```

判定为"过滤"时数据点被丢弃，后续动作不执行。参数可以写在 `config` 顶层或 `parameters` 中。

| 类型 | 参数 | 过滤掉的数据 |
|---|---|---|
| `range` | `min`、`max` | 超出范围的值 |
| `threshold` | `threshold`、`operator` | 满足阈值比较的值 |
| `null` | | 空值 |
| `duplicate` | `window`、`field` | 窗口内与上一个值相同的数据 |
| `rate_limit` | `max_rate`、`window` | 超出速率的数据 |
| `pattern` | `pattern`、`field` | 不匹配正则的数据 |
| `time_window` | `time_window` | 时间窗口外的数据 |
| `quality` | `allowed_quality` | 质量码不在列表中的数据 |
| `change_rate` | `max_change_rate` | 变化率过大的数据 |
| `statistical_anomaly` | `std_threshold`、`window_size`、`min_samples` | 偏离均值超过 N 倍标准差的数据 |
| `consecutive` | `consecutive_count`、`inner_filter` | 内层过滤器连续命中 N 次后才过滤 |

### 4.4 aggregate：聚合

```json
{
  "type": "aggregate",
  "config": {
    "window_type": "time",
    "window": "5m",
    "functions": ["avg", "max", "p95"],
    "group_by": ["device_id"],
    "output_key": "{{.Key}}_5m",
    "forward": true
  }
}
```

| 配置 | 说明 |
|---|---|
| `window_type` | `count`（默认）或 `time` |
| `window_size` | `count` 窗口的点数（默认 10）；`0` 为累积模式（从启动开始累计） |
| `window` | `time` 窗口的时长，如 `"5m"` |
| `functions` | 聚合函数，共 26 种（另有 `mean`、`average`、`std` 3 个别名），见 [聚合函数](aggregation_functions.md) |
| `group_by` | 分组字段，默认按设备和键 |
| `output_key` | 输出键，支持 `{{.Key}}`、`{{.DeviceID}}` 模板（也可写 `output.key_template`） |
| `upper_limit`、`lower_limit`、`outlier_threshold` | `above_count`、`below_count`、`in_range_count`、`outlier_count` 使用的阈值 |
| `forward` | 发布结果：主函数（`functions` 中第一个算出的）发布到 `iot.rules.aggregate.<设备>.<输出键>`，其余函数发布到 `<输出键>_<函数名>`；`forward_all_functions: false` 只发布主函数 |

输出时机：

- `count` 窗口是**滑动窗口**：攒满 N 个点后，每来一个点都输出最近 N 个点的统计。
- `time` 窗口：每来一个点都输出最近一段时间内的统计。
- 累积模式：每个点都输出。

结果点作为后续动作的输入：`key` 为输出键，`value` 为主函数的值，标签 `agg_<函数名>` 是每个函数的结果（条件里按数值比较），另有 `window_count` 等标签。"5 分钟内最高温度超过 40 告警，恢复后自动解决"：

```json
{
  "id": "temperature_window_alert",
  "name": "温度窗口告警",
  "enabled": true,
  "conditions": {"field": "key", "operator": "eq", "value": "temperature"},
  "actions": [
    {"type": "aggregate", "config": {"window_type": "time", "window": "5m", "functions": ["avg", "max"], "output_key": "{{.Key}}_5m"}},
    {"type": "alert", "config": {"level": "warning", "message": "{{.DeviceID}} 5 分钟最高温度超过 40", "condition": "agg_max > 40", "resolve_on_recover": true}}
  ]
}
```

窗口状态保存在 JetStream KV `IOT_AGG_STATE`（`rule_engine.aggregate_state.persist`，默认开启），网关重启后恢复；窗口配置变化时重建。

### 4.5 forward：转发

```json
{"type": "forward", "config": {"subject": "iot.processed.temperature"}}
```

把数据点（JSON，附带规则信息）发布到 NATS 主题，未配置 `subject` 时为 `iot.rules.forward.<设备>.<键>`。只支持 NATS；要写入 HTTP、MQTT、数据库等外部系统，在连接器上订阅这个主题（见 [NATS 消息总线](nats_architecture.md#3-连接器订阅)）。

### 4.6 write：写入设备

规则匹配时把值写入设备，例如温度超过 80 打开风扇。只能写入适配器中配置为 `writable: true` 的数据点（Modbus 见 [Modbus 适配器](modbus_adapter.md)）。规则引擎直接调用插件管理器写入，不经过 NATS，不需要开启 `gateway.commands`。

```json
{
  "type": "write",
  "config": {"device_id": "fan_1", "key": "on", "value": true, "reset_value": false, "throttle": "30s"}
}
```

| 配置 | 说明 | 默认 |
|---|---|---|
| `device_id` / `key` | 写入目标，可以用 `{{device_id}}`、`{{key}}` 表示触发规则的数据点 | 必填 |
| `adapter` | 多个适配器有同名的可写数据点时指定 | |
| `value` | 固定写入值 | 三选一 |
| `value_expression` | 按动作输入点计算写入值，如 `"value * 0.5"` | 三选一 |
| `value_from_point` | 写入动作输入点的值（例如 transform 换算后的值） | 三选一 |
| `reset_value` | 规则**不匹配**时写入的值 | 不写 |
| `on_change` | 只在要写入的值和上次已应答或可能已下发的值不同时才写 | `true` |
| `throttle` | 同一目标两次写入的最短间隔 | 不限制 |
| `timeout` | 单次写入超时 | `10s` |

- 写入在后台协程执行，不阻塞规则处理；同一目标的写入按顺序执行。动作结果只表示"已排队"，管理员可以在「设备管理 → 控制记录」按规则引擎来源查询应答和读回结果。包含写入动作的规则须由管理员创建、修改或启用。
- 确定未写入时，下次规则匹配可以再次尝试（受 `throttle` 限制）。应答缺失、结果未知时，默认的 `on_change: true` 会抑制同值的重复下发。`on_change` 的运行状态会在网关重启后重置，历史控制记录继续保留。
- `on_change` 只跟踪本规则写过的值：设备被人手动改过时，要等写入值变化（或关闭 `on_change`）才会再写。
- `reset_value` 在规则对数据点求值且不匹配时触发，条件里请限定 `device_id` 和 `key`。阈值附近来回波动时写入会来回切换，可以用 `throttle` 或先聚合再写入。

### 4.7 自定义动作

在规则引擎启动前注册：

```go
svc.RegisterActionHandler("my_action", &MyHandler{})              // 实现 rules.ActionHandler
rules.RegisterActionValidator("my_action", func(cfg map[string]interface{}) error { ... }) // 可选
```

### 4.8 动作的执行选项

```json
{"type": "forward", "config": {"subject": "iot.out"}, "timeout": "5s", "retry": 3}
```

| 选项 | 适用的动作 | 说明 |
|---|---|---|
| `timeout` | alert、forward、自定义动作 | 单次执行的超时（`"5s"` 或秒数）。超时后动作返回失败，处理器拿到的 context 被取消 |
| `retry` | forward、自定义动作 | 失败后重试的次数（0-10），间隔从 100ms 开始翻倍，最长 2s。重试会阻塞同一分片上后续数据的处理，次数不宜过多 |
| `async` | alert、forward、自定义动作 | 在后台执行，不阻塞后续动作；后台最多 64 个并发，超出时丢弃并计数。结果只记录在监控指标和日志中 |

- filter、transform、aggregate 决定后续动作的输入，write 自带超时、重试且本身在后台执行：配置 `async` 或 `retry` 时规则校验失败，`timeout` 不生效（前端表单默认给每个动作带 30s）。
- alert 不支持 `retry`：重新执行会重复发布告警，告警的 webhook/邮件/短信渠道本身是异步发送的。
- 网关停止时会等待正在执行的异步动作（最多 5 秒）。

## 5. 校验

规则加载、热加载和 Web 接口保存时都会用 `rules.ValidateRule` 校验：

- 条件：字段、操作符、正则、表达式语法；`lua` 条件被拒绝。
- 动作：未知的动作类型被拒绝；`alert`、`write` 在 rules 包中校验，`filter`、`transform`、`aggregate`、`forward` 的校验由 `actions` 包注册。

校验失败的规则在加载时跳过，日志中有"规则验证失败，已跳过"。

## 6. 配置

```yaml
rule_engine:
  enabled: true
  rules_dir: "./rules"
  subject: "iot.data.>"          # 订阅的数据主题
  hot_reload:
    enabled: true
    debounce_delay: "100ms"      # 同一文件的变更事件合并
    resync_interval: "30s"       # 定期按修改时间、大小核对规则文件，补上丢失的事件；"0" 关闭
    graceful_fallback: true      # 文件监控启动失败时继续运行
  worker_pool:
    max_workers: 16
    queue_size: 5000
    submit_timeout: "100ms"      # 队列满时等待多久后丢弃（计入丢弃数）
  aggregate_state:
    persist: true                # 聚合窗口状态保存到 JetStream KV
    save_interval: "30s"
  matched_events: all            # iot.rules.matched 事件：all / sampled / off
  matched_event_interval: "1s"   # sampled 模式下每条规则的发布间隔
  publish_rule_events: false     # 每次求值的 iot.rules.evaluated 等事件（数量 = 数据点数 × 候选规则数）
```

`IOT_GATEWAY_ENABLE_OPTIMIZED_AGGREGATE=true` 时使用分片的聚合实现（不支持状态持久化）。

## 7. 规则输出的主题

| 主题 | 内容 |
|---|---|
| `iot.alerts.triggered`、`iot.alerts.triggered.<level>` | 告警 |
| `iot.alerts.resolved` | 有状态告警的恢复事件 |
| `transformed.<设备>.<键>` | transform 结果 |
| `iot.rules.aggregate.<设备>.<键>` | 聚合结果（`forward: true`） |
| `iot.rules.forward.<设备>.<键>` | forward 默认主题 |
| `iot.rules.matched` | 规则命中事件（`matched_events`） |
| `iot.rules.evaluated`、`iot.rules.action_executed`、`iot.rules.executed` | 求值事件（`publish_rule_events`） |

主题中的设备 ID 和键会做可逆转义（`.`→`~2E`、`*`→`~2A`、`>`→`~3E`、空格→`~20`）。

## 8. Web 接口

| 接口 | 说明 |
|---|---|
| `GET /api/v1/rules` | 规则列表 |
| `GET /api/v1/rules/:id` | 规则详情 |
| `POST /api/v1/rules`、`PUT /api/v1/rules/:id`、`DELETE /api/v1/rules/:id` | 创建、修改、删除（operator） |
| `POST /api/v1/rules/:id/enable`、`/disable` | 启用、停用（operator） |

## 9. 调试

```bash
nats sub iot.rules.matched              # 规则命中
nats sub "iot.alerts.>"                 # 告警
nats sub "iot.rules.aggregate.>"        # 聚合结果
# 手工发送一个数据点（绕过适配器）
nats pub iot.data.sensor_1.temperature '{"device_id":"sensor_1","key":"temperature","value":45.5,"type":"float"}'
```

- 规则引擎的指标（处理数、丢弃数、命中数等）在网关的 `/metrics`。
- 规则没有生效时依次检查：规则是否 `enabled`、启动日志中是否有校验失败、条件中的字段名（每个数据点只有一个 `key`）、`rule_engine.subject` 是否覆盖了数据主题。
