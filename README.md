# 麦恩数驿 (Maien Relay) - 物联网数据网关

<div align="center">

![麦恩数驿 Logo](web/frontend/public/logo.svg)

**基于 NATS 的物联网数据采集、处理和转发网关，带 Web 管理界面**

[![Go Version](https://img.shields.io/badge/Go-1.24+-blue.svg)](https://golang.org)
[![React Version](https://img.shields.io/badge/React-18+-blue.svg)](https://reactjs.org)
[![License](https://img.shields.io/badge/License-AGPL--3.0%20%2F%20Commercial-blue.svg)](LICENSING.md)

**📖 语言版本 | Language Versions**:
[🇨🇳 中文](README.md) | [🇺🇸 English](README_EN.md)

[功能](#功能) • [快速开始](#快速开始) • [部署](#部署) • [文档](#文档) • [开发](#开发)

</div>

## 项目简介

**麦恩数驿**（Maien Relay）是用 Go 编写的边缘数据网关：从 Modbus、MQTT、HTTP 等设备采集数据，经规则引擎过滤、转换、聚合、告警或联动控制后，写入 InfluxDB、Redis、MQTT 等目标系统。内部以 NATS（默认内嵌，含 JetStream）为消息总线，单个二进制即可运行，支持交叉编译到 ARM 设备。

## 功能

### 数据采集（南向适配器）
- **Modbus TCP/RTU**：一条总线多从站、按位读取、字符串、不同采集周期、单台设备故障隔离、写入（反向控制）
- **MQTT 订阅**、**HTTP 轮询**，支持数值、GPS、向量、颜色、数组等数据类型
- **内嵌 MQTT**：设备可以直接向网关上报（`gateway.mqtt.enabled`）
- **外部插件**：通过 ISP 协议以独立进程接入其他协议

### 数据处理（规则引擎）
- 条件：字段比较、正则、AND/OR/NOT 组合、表达式（数学/字符串/时间/向量函数）
- 动作：告警（节流、持续时间、自动恢复）、转换、过滤、聚合（26 种函数，时间/计数窗口，状态持久化）、转发、**写入设备**；动作可配置超时、重试、异步执行
- 规则文件热加载，保存时校验；规则索引按设备、数据键筛选候选规则

### 数据输出（北向连接器）
- InfluxDB、Redis、MQTT、NATS JetStream、WebSocket、控制台
- 每个连接器独立的分发队列，慢连接器不影响其他连接器
- 可订阅规则结果和告警、按设备和数据键过滤
- **断网续传**：数据先写入本地 JetStream，目标恢复后按原顺序补发

### 管理界面
- 仪表盘、连接监控、插件管理（启停、在线修改配置）、规则管理（表单编辑）、告警管理、历史数据查询与导出、设备管理与控制记录
- 告警持久化（SQLite），按级别自动通知到邮件、短信、钉钉、Slack、Webhook，记录每次投递结果
- 用户认证（JWT）、角色（viewer / operator / admin）、登录失败锁定

## 安装统计

**网关会向项目维护者上报硬件和部署概况**（版本、架构、CPU、内存、启用的连接器类型、硬件指纹哈希、**本机内网 IP 和公网来源 IP**），发送到 `iot.maienzx.com`，启动约 1 分钟后首次发送，之后每天一次。不含配置内容、口令和测点数据。

这是内置行为，没有关闭开关。完整字段和说明见 [docs/telemetry.md](docs/telemetry.md)，`gateway -telemetry-show` 可查看将发送的内容。

## 快速开始

需要 Go 1.24+、Node.js 20.19+ 或 22.12+，不需要单独安装 NATS。

```bash
git clone https://github.com/y001j/IoT_Gateway.git
cd IoT_Gateway

# 启动网关
go run ./cmd/gateway -config config.yaml

# 另开一个终端，启动管理界面（开发模式，/api 代理到 8081）
cd web/frontend && npm install && npm run dev
```

打开 http://localhost:3000 登录。管理员账号为 `admin`，初始密码取环境变量 `IOT_GATEWAY_ADMIN_PASSWORD`，未设置时随机生成并写入 `data/initial_admin_password`。

| 端口 | 用途 |
|---|---|
| 8080 | `/health`、`/metrics`（`?format=text` 为 Prometheus 格式）、`/info`、`/storage` |
| 8081 | Web API `/api/v1/...`、WebSocket `/api/v1/ws/realtime` |
| 4222 | 内嵌 NATS（被占用时改用 14222） |
| 1883 | 内嵌 MQTT（`gateway.mqtt.enabled`，默认关闭） |

采集数据需要启用实际设备的适配器，也可使用 [独立南向模拟器](docs/quick_start.md#用多协议模拟器接入南向数据)。详细步骤见 [快速入门](docs/quick_start.md)。

## 配置

单个 `config.yaml`，示例：

```yaml
gateway:
  name: "IoT Gateway"
  log_level: "info"
  http_port: 8080
  nats_url: "embedded"           # 或外部 NATS："nats://host:4222"

southbound:
  adapters:
    - name: "plc_line1"
      type: "modbus"
      config:
        host: "192.168.1.100"
        port: 502
        slave_id: 1
        interval: "2s"
        registers:
          - { address: 0, type: "holding_register", data_type: "float32", device_id: "plc_line1", key: "temperature" }

northbound:
  sinks:
    - name: "influx"
      type: "influxdb"
      params:
        url: "http://localhost:8086"
        org: "my-org"
        bucket: "iot"
        token: "..."

rule_engine:
  enabled: true
  rules_dir: "./rules"

web_ui:
  enabled: true
  port: 8081
```

各配置段的说明：[核心运行时](docs/core_runtime.md#4-配置)。仓库根目录的 `config.yaml` 是完整的示例。修改配置文件后需要重启网关；适配器和连接器的配置可以在 Web 插件页面在线修改。

规则示例（`rules/` 目录下的 JSON 文件，保存后自动加载）：

```json
{
  "id": "temperature_alert",
  "name": "温度告警",
  "enabled": true,
  "conditions": {
    "and": [
      {"field": "key", "operator": "eq", "value": "temperature"},
      {"field": "value", "operator": "gt", "value": 40}
    ]
  },
  "actions": [
    {"type": "alert", "config": {"level": "warning", "message": "设备 {{.DeviceID}} 温度过高: {{.Value}}°C", "throttle": "5m"}}
  ]
}
```

## 架构

### 采集、规则与输出

```mermaid
flowchart TB
    Edge["现场设备 / 数据源<br/>Modbus、MQTT、HTTP"] --> Adapter["南向适配器<br/>内置适配器或 ISP sidecar"]
    Adapter -->|model.Point| Pipeline["插件管理器<br/>采集管道组批"]
    Pipeline -->|原始批次直投| Direct["直通分发队列<br/>每个连接器独立"]
    Pipeline --> Bus["NATS 消息总线<br/>原始数据 iot.data.*.*"]
    Bus -->|rule_engine.enabled| Engine["规则引擎<br/>筛选、转换、聚合、转发、告警"]
    Bus -->|storage.enabled| Raw[("JetStream 原始流<br/>IOT_RAW")]
    Raw -->|storage.rollup.enabled| Rollup[("JetStream 汇总流<br/>IOT_ROLLUP")]
    Raw -->|buffer.enabled| Runner["持久消费者 SinkRunner<br/>断网续传"]

    Engine -->|发布| Events["同一 NATS 总线<br/>规则输出 / 告警主题"]
    Events -->|subscriptions| Sub["主题订阅分发队列"]
    Direct --> Sink["北向连接器"]
    Runner --> Sink
    Sub --> Sink
    Sink --> Dest["输出目标<br/>InfluxDB、Redis、MQTT、JetStream 等"]

    classDef pipeline fill:#e8f1ff,stroke:#3b6ca5,color:#142946
    classDef storage fill:#e9f6ef,stroke:#3a795a,color:#163a2b
    classDef output fill:#fff3e2,stroke:#946123,color:#452d13
    classDef edge fill:#eef2f6,stroke:#657991,color:#233449
    class Pipeline,Bus,Engine,Events pipeline
    class Raw,Rollup,Runner storage
    class Direct,Sub,Sink,Dest output
    class Edge,Adapter edge
```

### 管理界面、告警与设备控制

```mermaid
flowchart TB
    Browser["浏览器<br/>React 管理界面"] <-->|REST API / WebSocket| Web["网关内嵌 Web 服务<br/>Gin API、实时推送、告警管理"]
    Bus["NATS 消息总线"] -->|实时数据 / 告警事件| Web
    History[("JetStream<br/>IOT_RAW / IOT_ROLLUP")] -->|历史数据| Web
    Web --> DB[("SQLite<br/>用户、会话、告警与通知配置")]
    Web --> Notify["通知渠道<br/>邮件、短信、Webhook"]

    Engine["规则引擎"] -.->|write| Writer["插件管理器<br/>设备写入路由"]
    Web -.->|设备控制| Writer
    Writer -.-> Device["支持写入的南向适配器<br/>写入现场设备"]

    classDef pipeline fill:#e8f1ff,stroke:#3b6ca5,color:#142946
    classDef storage fill:#e9f6ef,stroke:#3a795a,color:#163a2b
    classDef management fill:#f2edff,stroke:#7753a2,color:#35214f
    classDef edge fill:#eef2f6,stroke:#657991,color:#233449
    class Bus,Engine pipeline
    class DB,History storage
    class Browser,Web,Notify,Writer management
    class Device edge
```

- **原始数据输出**：默认直接进入各连接器的独立队列。本地暂存可用且连接器启用缓冲时（`mqtt`、`influxdb` 默认启用，其他类型设置 `buffer.enabled: true`），该连接器改由 `SinkRunner` 从 `IOT_RAW` 读取原始批次并补发。主题订阅的规则结果和告警走独立队列。
- **消息总线与暂存**：NATS 可内嵌或外接。同一总线同时承载采集数据、规则输出和告警。内嵌 MQTT 按配置启用；默认聚合实现可把窗口状态保存到 JetStream KV `IOT_AGG_STATE`。
- **Web 与设备控制**：静态前端独立托管，网关提供 REST API 和 WebSocket。告警服务合并重复告警，将告警变更经 `iot.frontend.alerts` 推送给浏览器。Web 控制、规则 `write` 动作和可选的 NATS 请求主题 `iot.cmd.write.<设备>.<键>` 共用设备写入路由。图中的虚线表示写入路径。

| 模块 | 目录 | 文档 |
|---|---|---|
| 核心运行时 | `internal/core` | [核心运行时](docs/core_runtime.md) |
| 插件管理器 | `internal/plugin` | [插件管理器](docs/plugin_manager.md) |
| 南向适配器 | `pkg/southbound`（接口）、`internal/southbound/`（内置适配器） | [Modbus 适配器](docs/modbus_adapter.md) |
| 北向连接器 | `pkg/northbound`（接口）、`internal/northbound/`（内置连接器） | [插件管理器](docs/plugin_manager.md#1-实例和插件类型) |
| 规则引擎 | `internal/rules` | [规则引擎](docs/rule_engine.md) |
| 本地暂存 | `internal/storage` | [本地暂存](docs/design_local_storage.md) |
| Web 服务 | `internal/web` | |
| 消息总线 | — | [NATS 消息总线](docs/nats_architecture.md) |

要把规则结果或告警写入某个连接器，在连接器上配置 `subscriptions`（例如 `["iot.rules.aggregate.>", {subject: "iot.alerts.>", data_type: alert}]`），并可用 `filter` 按设备和数据键筛选，见 [NATS 消息总线](docs/nats_architecture.md#3-连接器订阅)。

## 部署

### 下载

[Releases](https://github.com/y001j/IoT_Gateway/releases) 提供 Linux（amd64、arm64）、macOS、Windows 的网关可执行文件，以及含 Web 前端和配置模板的 Linux ARM64 安装包。单个可执行文件不含前端和 `config.yaml`，从对应版本的源码获取。

### 编译

```bash
go build -o bin/gateway ./cmd/gateway
./bin/gateway -config config.yaml

# ARM（输出到 bin/arm/）
./build-arm.sh
```

ARM 设备的部署和调优见 [ARM 部署](docs/arm_deployment.md)。

### 部署管理界面

网关进程只提供 API，不托管前端页面。构建前端后交给 Nginx 等 Web 服务器，并把 API 反向代理到网关：

```bash
cd web/frontend && npm install && npm run build   # 输出 web/frontend/dist
```

```nginx
server {
    listen 80;
    root /opt/iot-gateway/web/frontend/dist;

    location / {
        try_files $uri /index.html;            # 单页应用
    }
    location ~ ^/(api|health|metrics) {
        proxy_pass http://127.0.0.1:8081;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;     # WebSocket（/api/v1/ws/realtime）
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
    }
}
```

前端和 API 同源时不需要配置 CORS；跨域访问时在 `web_ui.cors.allowed_origins` 中列出前端地址。

### Docker

```bash
docker build -t iot-gateway .
docker run -d --name iot-gateway -p 8080:8080 -p 8081:8081 \
  -v $(pwd)/config.yaml:/app/config.yaml -v $(pwd)/data:/app/data \
  -e IOT_GATEWAY_ADMIN_PASSWORD='请设置强密码' iot-gateway
```

镜像中包含前端构建产物 `/app/web/frontend/dist`，同样需要 Nginx 等托管。`docker-compose.yml` 额外提供 NATS、InfluxDB、Redis、Mosquitto、Grafana 用于本地联调（使用其中的 NATS 时把 `gateway.nats_url` 改为 `nats://nats-server:4222`）。

### 安全

- 首次登录后修改管理员密码；JWT 密钥未配置时自动生成并保存在 `data/.jwt_secret`。
- 写操作需要 operator 角色，系统配置、通知渠道、插件配置仅限 admin。
- 内嵌 MQTT 对外开放时配置用户名密码；`gateway.commands`（NATS 写入命令）没有鉴权，只在 NATS 已做访问控制时开启。

## 文档

| 文档 | 内容 |
|---|---|
| [快速入门](docs/quick_start.md) | 启动、登录、第一条规则 |
| [规则引擎](docs/rule_engine.md) | 条件、动作、配置 |
| [规则示例](docs/rule_examples.md) | 常见场景的规则写法 |
| [聚合函数](docs/aggregation_functions.md) | 26 种聚合函数 |
| [复合数据类型](docs/complex_data_types.md) | GPS、向量、颜色、数组等 |
| [告警与通知](docs/alerts.md) | 告警的产生、合并、自动解决、通知渠道 |
| [Modbus 适配器](docs/modbus_adapter.md) | 采集配置、写入、本地模拟器 |
| [NATS 消息总线](docs/nats_architecture.md) | 主题、连接器订阅、内嵌 MQTT |
| [本地暂存](docs/design_local_storage.md) | 断网续传、历史数据查询 |
| [插件管理器](docs/plugin_manager.md) | 实例、内置插件、数据管道 |
| [ISP 协议](docs/isp_architecture.md) | 外部插件 |
| [核心运行时](docs/core_runtime.md) | 启动流程、运维接口、配置段 |
| [热加载](docs/HOT_RELOAD_CONFIGURATION.md) | 规则文件和配置文件的监控 |
| [ARM 部署](docs/arm_deployment.md) | 交叉编译、设备部署、调优 |

## 开发

```bash
go vet ./...
gofmt -s -l .                      # CI 要求输出为空
go test -race ./...                # 全部单元测试（不依赖外部服务）
cd web/frontend && npm test && npm run lint && npx tsc --noEmit --skipLibCheck
```

- **新增南向适配器**：在 `internal/southbound/<名称>` 中实现 `southbound.Adapter`（`Init(json.RawMessage)`、`Start(ctx, chan<- model.Point)`、`Stop()`），在 `init()` 中调用 `southbound.Register("<类型>", 工厂函数)`，并在 `pkg/gateway/builtin.go` 中添加空白导入。需要支持写入时再实现 `southbound.Writer`。
- **新增北向连接器**：同样在 `internal/northbound/<名称>` 中实现 `northbound.Sink` 并注册；支持断网续传时实现 `northbound.BatchWriter`。
- **新增规则动作**：实现 `rules.ActionHandler`，在规则引擎启动前调用 `svc.RegisterActionHandler("<类型>", handler)`，可选用 `rules.RegisterActionValidator` 注册配置校验。
- 压测：`go run ./cmd/tools/benchmark -duration 20s -rules 10`；[多协议南向模拟器](docs/quick_start.md#用多协议模拟器接入南向数据)：`go run ./cmd/tools/southbound-sim`。

贡献流程见 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 许可证

本项目采用双重授权：[AGPL-3.0](LICENSE)，或另行取得商业授权。说明见 [LICENSING.md](LICENSING.md)。“麦恩”“麦恩数驿”“Maien”等名称和标志不在授权范围内，见 [TRADEMARKS.md](TRADEMARKS.md)。改用 AGPL-3.0 之前发布的版本仍按 MIT 授权。

## 致谢

[NATS](https://nats.io/) · [Gin](https://gin-gonic.com/) · [Ant Design](https://ant.design/) · [goburrow/modbus](https://github.com/goburrow/modbus) · [InfluxDB](https://www.influxdata.com/)

---

## 界面截图

### 仪表盘
![仪表盘](docs/screen/dashboard-overview.png)

### 系统监控
![系统监控](docs/screen/system-monitoring.png)

### 连接监控概览
![连接监控概览](docs/screen/network-status.png)

### 适配器监控
![适配器监控](docs/screen/connection-monitoring.png)

### 数据流监控
![数据流监控](docs/screen/device-data-statistics.png)

### 告警管理
![告警管理](docs/screen/alert-management.png)

### 历史数据
![历史数据](docs/screen/history-data.png)

### 插件管理
![插件管理](docs/screen/plugin-management.png)

### 规则管理
![规则管理](docs/screen/rule-engine-management.png)

### 设备管理
![设备管理](docs/screen/device-control.png)

### 系统设置
![系统设置](docs/screen/system-settings.png)
