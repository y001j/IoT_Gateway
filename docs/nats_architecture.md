# NATS 消息总线

网关内部用 NATS 连接采集管道、规则引擎、Web 服务和连接器。默认启动内嵌的 NATS 服务器（含 JetStream），也可以连接外部 NATS：

```yaml
gateway:
  nats_url: "embedded"            # 或 "nats://nats-server:4222"
```

内嵌模式下 4222 端口已有 NATS 时网关直接连接它；端口被其他程序占用时改用 14222。JetStream 数据在 `storage.store_dir`（默认 `./data/jetstream`）。

## 1. 数据流

```
适配器 ─► 插件管理器管道 ─┬─► 连接器分发队列（原始数据不经 NATS，直接投递）
                          ├─► iot.data.<设备>.<键> ─► 规则引擎 ─► 规则输出主题（见下表）
                          └─► 本地暂存 IOT_RAW（storage.enabled）
规则输出 / 告警 ─► 订阅了这些主题的连接器（subscriptions）、Web 服务（WebSocket 推送、告警管理）
```

## 2. 主题

| 主题 | 发布者 | 内容 |
|---|---|---|
| `iot.data.<设备>.<键>` | 插件管理器 | 采集到的数据点（JSON） |
| `transformed.<设备>.<键>` | transform 动作 | 转换结果（`publish_subject` 可改） |
| `iot.rules.aggregate.<设备>.<键>` | aggregate 动作（`forward: true`） | 聚合结果 |
| `iot.rules.forward.<设备>.<键>` | forward 动作（未配置 `subject` 时） | 转发的数据点 |
| `iot.rules.matched` | 规则引擎 | 规则命中事件（`rule_engine.matched_events`） |
| `iot.rules.evaluated`、`iot.rules.action_executed`、`iot.rules.executed` | 规则引擎 | 求值事件（`rule_engine.publish_rule_events`，默认关闭） |
| `iot.alerts.triggered`、`iot.alerts.triggered.<level>` | alert 动作、本地暂存的积压告警 | 告警 |
| `iot.alerts.resolved` | alert 动作（`resolve_on_recover`） | 告警恢复 |
| `iot.frontend.alerts` | Web 告警服务 | 告警的创建/更新/解决/删除，经 WebSocket 推送给浏览器 |
| `iot.cmd.write.<设备>.<键>` | 外部客户端 | 写入命令（请求/响应，`gateway.commands.enabled`，默认关闭） |
| `iot.rollup.>` | 本地暂存 | 汇总层数据（`storage.rollup.enabled`） |

JetStream 中的流和 KV：`IOT_RAW`（原始数据暂存）、`IOT_ROLLUP`（汇总层）、`IOT_AGG_STATE`（聚合窗口状态）。

**主题必须用 `model.DataSubject` / `model.RuleOutputSubject` / `model.EncodeSubjectToken` 构造**：设备 ID 和键中的 `.`、`*`、`>`、空格会被可逆转义（`.`→`~2E`、`*`→`~2A`、`>`→`~3E`、空格→`~20`），避免主题层级错乱。

**环路保护**：规则引擎发布的输出都带 `Iot-Origin: rule-engine` 消息头，规则引擎订阅数据时忽略这类消息，即使把结果转发回 `iot.data.*` 也不会形成环路。

数据点的 JSON 格式：

```jsonc
{
  "device_id": "sensor_1",
  "key": "temperature",
  "value": 25.3,                 // 数值、布尔、字符串或复合数据对象
  "type": "float",               // int/float/bool/string/location/vector3d/color/vector/array/matrix/timeseries
  "timestamp": "2026-11-28T10:00:00Z",
  "quality": 0,                  // 0 为正常
  "tags": {"unit": "C"}
}
```

## 3. 连接器订阅

任何连接器都可以选择接收哪些数据：

```yaml
northbound:
  sinks:
    - name: influx_main
      type: influxdb
      params: { ... }
      # 默认只有 iot.data.>（原始采集数据，由管道直接分发，支持断网续传，mqtt、influxdb 默认开启）
      subscriptions:
        - "iot.data.>"
        - "iot.rules.aggregate.>"                        # 聚合结果（data_type 自动为 rule）
        - "transformed.>"                                # transform 输出
        - { subject: "iot.alerts.>", data_type: alert }
      # 可选：按设备 ID、数据键过滤（通配符同 path.Match），对所有来源生效
      filter:
        devices: ["temp_sensor_*"]
        keys: ["temperature", "temperature_f"]
```

- 不包含 `iot.data.>` 时不接收原始数据（"采集 → 网关降采样 → 只上传结果"）。
- `iot.rules.>` 还包含 `iot.rules.matched`（每次规则命中一条，带原始数据点）。只要计算结果时请订阅具体的主题，例如 `["iot.rules.aggregate.>", "transformed.>"]`。
- 原始数据只能用 `iot.data.>` 加 `filter` 筛选；`iot.data.<设备>.>` 这类子主题会被拒绝，因为原始数据不经 NATS 订阅。
- 订阅到的数据有独立的分发队列（统计中显示为 `<名称> (订阅)`），与原始数据的队列互不影响；多个来源对同一连接器的写入串行执行。
- `buffer` 只对原始数据生效：规则结果不在 `IOT_RAW` 流中，断网期间不会补发。
- 配置无效时（例如订阅 `iot.data.d1.>`）跳过该连接器并记录错误。
- [连接器直接订阅示例](../configs/examples/sink_subscriptions.yaml)包括原始数据筛选、规则结果和告警。已有的 `nats_subscriber` + `target_sinks` 配置仍可加载。

## 4. 内嵌 MQTT

内嵌 NATS 服务器可以同时提供 MQTT 3.1.1 服务（nats-server 内置功能，支持 QoS 0/1/2、保留消息、持久会话，数据保存在 JetStream 中）：

```yaml
gateway:
  nats_url: "embedded"
  mqtt:
    enabled: true
    host: "127.0.0.1"   # 局域网设备连接时改为 0.0.0.0，并配置 username/password
    port: 1883
```

MQTT 主题与 NATS 主题互通：MQTT 的 `/` 对应 NATS 的 `.`，`+` 对应 `*`，`#` 对应 `>`。

| 用途 | 做法 |
|---|---|
| 外部系统订阅规则结果、告警 | MQTT 客户端订阅 `iot/rules/#`、`iot/alerts/#`，不需要配置连接器 |
| mqtt 连接器需要 broker | broker 指向 `tcp://localhost:1883` |
| 设备直接上报 | 发布到 `iot/data/<设备>/<键>`，载荷必须是上面的数据点 JSON（绕过适配器，直接进入规则引擎；不经过采集管道，因此不会分发给只接收原始数据的连接器） |

注意事项：

- 只在网关自己启动内嵌 NATS 时生效。4222 端口上已有 NATS 服务器（网关会连接它）或使用外部 NATS 时，MQTT 不会启动，`/health` 的 `mqtt` 组件会说明原因（degraded）。
- 启动前检查端口：端口被占用时跳过 MQTT，网关照常运行。
- 不支持 MQTT 5。需要 MQTT 5 或海量设备直连时，考虑独立的 broker。
- 对外开放（非回环地址）且没有配置用户名密码时，启动日志会给出警告。
- 开启 `gateway.commands.enabled` 后，MQTT 客户端也能通过 `iot/cmd/write/<设备>/<键>` 写设备。

## 5. 连接参数和可靠性

- 连接参数在 `internal/core/runtime.go` 的 `natsOptions()`：断线无限重连。
- 订阅者处理不过来时 NATS 会丢弃消息（slow consumer），网关记录次数并在 `/health` 中降级。规则引擎的订阅缓冲可以用 `rule_engine.pending_limit_msgs` / `pending_limit_bytes` 调整。
- 采集数据的持久化和断网续传由本地暂存提供（`storage.enabled`），见 [本地暂存](design_local_storage.md)。

## 6. 调试

```bash
nats sub "iot.data.>"                       # 采集数据
nats sub "iot.alerts.>"                     # 告警
nats sub "iot.rules.aggregate.>"            # 聚合结果
nats pub iot.data.sensor_1.temperature '{"device_id":"sensor_1","key":"temperature","value":25.5,"type":"float"}'
nats req iot.cmd.write.fan_1.on '{"value": true}'   # 需要 gateway.commands.enabled
```
