# 告警与通知

## 1. 告警从哪里来

| 来源 | 说明 |
|---|---|
| 规则的 `alert` 动作 | 主要来源，配置见 [规则引擎](rule_engine.md#41-alert告警) |
| 本地暂存的积压/磁盘告警 | `storage.alerts`：缓冲连接器积压接近保留上限、数据目录所在磁盘快满时发出 |
| Web 界面或 `POST /api/v1/alerts` | 手动创建 |

规则引擎和本地暂存把告警发布到 NATS `iot.alerts.triggered`（以及 `iot.alerts.triggered.<level>`），Web 服务订阅后写入告警列表；外部系统也可以直接订阅这些主题（或通过内嵌 MQTT 订阅 `iot/alerts/#`）。

## 2. 规则告警的行为

```json
{
  "type": "alert",
  "config": {
    "level": "warning",
    "message": "{{.DeviceID}} 温度 {{.Value}}",
    "throttle": "5m",
    "for": "1m",
    "resolve_on_recover": true
  }
}
```

- **节流**（`throttle`）：同一规则/设备/数据点在间隔内只告警一次。
- **持续时间**（`for`）：条件持续成立这么久才告警。
- **自动恢复**（`resolve_on_recover`）：条件不再成立时发布 `iot.alerts.resolved`，Web 端把对应的告警标为已解决。
- 配置了 `for` 或 `resolve_on_recover` 时每次"异常 → 恢复"只告警一次；否则每次命中（节流之外）都告警。
- `condition` 可以对动作的输入再判断一次，常用于"聚合 → 告警"：`"condition": "agg_max > 40"`。

## 3. Web 端的告警管理

"告警管理"页面和 `/api/v1/alerts` 接口：

| 操作 | 接口 |
|---|---|
| 列表、详情、统计 | `GET /api/v1/alerts`、`GET /api/v1/alerts/:id`、`GET /api/v1/alerts/stats` |
| 确认、解决 | `POST /api/v1/alerts/:id/acknowledge`、`/resolve`（operator） |
| 创建、修改、删除 | `POST /api/v1/alerts`、`PUT`/`DELETE /api/v1/alerts/:id`（operator） |

- **合并**：同一规则/设备/数据点还没解决的告警合并为一条，累加次数（页面上显示 `×N`），描述和数值更新为最新一次，级别取较高的。合并的重复触发不会再次通知。
- **自动解决**：收到 `iot.alerts.resolved` 时解决对应的告警（只解决同一次触发产生的告警，迟到的恢复事件不会误解决之后的新告警）。
- **实时推送**：告警的创建、更新、解决、删除通过 WebSocket 推送，页面上的数量实时变化。
- **持久化**：使用 SQLite（`database.sqlite.path`，默认 `./data/auth.db`）时，告警、通知渠道、告警规则保存到数据库，网关重启后恢复（包括未解决告警的合并状态）。告警每秒批量写入一次，告警风暴时同一条告警的多次合并只写一次；网关停止时写入剩余的变更。SQLite 不可用、退回内存存储时不持久化。
- **容量**：最多保留 10000 条（启动时加载最近的 10000 条），超出时优先清理已解决的告警，被清理的告警同时从数据库删除。

## 4. 通知

### 4.1 Web 通知渠道

在"告警管理 → 通知渠道"中配置（仅管理员，`/api/v1/alerts/channels`）：

| 类型 | 配置（JSON） |
|---|---|
| `email` | `smtp_host`、`smtp_port`（465 使用 SSL，其他端口在服务器支持时使用 STARTTLS，可用 `tls: "ssl"/"starttls"/"none"` 指定）、`username`、`password`、`from`、`to`（或 `recipients`，数组或逗号分隔） |
| `webhook` | `url`、`method`（默认 POST）、`headers`；请求体为告警 JSON |
| `sms` | 短信网关：`service_url`、`api_key`、`api_secret`、`phone_numbers`；每个号码 POST 一次 `{"api_key","api_secret","phone_number","message"}` |
| `slack`、`dingtalk` | `webhook_url` |

每个渠道还有两个设置：

- **自动通知级别**（`min_level`）：达到该级别的新告警（所有来源：规则、本地暂存积压、系统、手动创建）自动发送到此渠道。选"不自动通知"时，只在规则告警的 `notify` 中指定此渠道时发送。
- **告警解决时通知**（`notify_resolved`）：告警解决时再发送一条"[已恢复]"通知。

规则告警用 `notify` 指定渠道（名称或 ID）：

```json
{"type": "alert", "config": {"level": "critical", "message": "{{.DeviceID}} 温度过高", "notify": ["值班邮件"], "resolve_on_recover": true}}
```

- 通知在后台发送（最多 8 个并发），每个渠道的结果（成功/失败、错误信息、时间）记录在告警上，在告警详情的"通知记录"中查看。
- "测试"按钮会向渠道实际发送一条测试通知，配置错误时返回具体的错误。
- 密码、密钥、令牌等字段在接口和页面上显示为 `******`；编辑时保持 `******` 不变即沿用原值。

### 4.2 规则引擎直接发送的渠道

规则 `alert` 动作上的 `channels` 由规则引擎直接发送，不经过 Web 服务（Web 服务没有启用时也能用）：

| 渠道 | 配置 |
|---|---|
| `console` | 打印到网关日志（默认） |
| `webhook` | `url`、`token`（Bearer）；POST 告警 JSON |
| `nats` | `subject`，发布告警 JSON |
| `email` | 同 Web 渠道的 email 配置，可选 `subject` 模板（`{{.Level}}`、`{{.RuleName}}`、`{{.DeviceID}}`、`{{.Message}}` 等） |
| `sms` | 同 Web 渠道的 sms 配置 |

```json
{
  "type": "alert",
  "config": {
    "level": "error",
    "message": "{{.DeviceID}} 压力异常",
    "channels": [
      "console",
      {"type": "email", "config": {"smtp_host": "smtp.example.com", "smtp_port": 465, "username": "alert@example.com", "password": "...", "from": "alert@example.com", "to": ["ops@example.com"]}}
    ]
  }
}
```

webhook、email、sms 在后台发送（最多 32 个并发），失败记录在日志中。渠道配置在保存规则时校验。一般推荐用 Web 通知渠道（集中配置、有投递记录），规则级渠道适合不启用 Web 服务的部署。

## 5. 限制

- Web 界面的"告警规则"（`/api/v1/alerts/rules`）只保存配置，不会被评估；产生告警请使用规则引擎的规则。
- 短信只支持通用的 HTTP 短信网关格式，接入阿里云、腾讯云等需要签名的服务时，需要一个转换网关或自行扩展 `internal/notify`。
