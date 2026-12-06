# Maien Relay (麦恩数驿)

<div align="center">

![Maien Relay Logo](web/frontend/public/logo.svg)

**An IoT data gateway built on NATS for collecting, processing and forwarding device data, with a web console**

[![Go Version](https://img.shields.io/badge/Go-1.24+-blue.svg)](https://golang.org)
[![React Version](https://img.shields.io/badge/React-18+-blue.svg)](https://reactjs.org)
[![License](https://img.shields.io/badge/License-AGPL--3.0%20%2F%20Commercial-blue.svg)](LICENSING.md)

**📖 Language Versions**: [🇨🇳 中文](README.md) | [🇺🇸 English](README_EN.md)

[Features](#features) • [Quick Start](#quick-start) • [Deployment](#deployment) • [Documentation](#documentation) • [Development](#development)

</div>

## Overview

Maien Relay is an edge data gateway written in Go. It collects data from Modbus, MQTT, HTTP and other sources, processes it with a rule engine (filter, transform, aggregate, alert, control devices), and writes the results to InfluxDB, Redis, MQTT and other targets. NATS (embedded by default, with JetStream) is used as the internal message bus, so the gateway runs as a single binary and can be cross-compiled for ARM devices.

The detailed documentation under `docs/` is written in Chinese.

## Features

### Data collection (southbound adapters)
- **Modbus TCP/RTU**: multiple slaves on one bus, bit fields, strings, per-register poll intervals, per-slave fault isolation, writes (control)
- **MQTT subscription** and **HTTP polling**, with scalar and composite data such as GPS, vectors, colors, and arrays
- **Embedded MQTT**: devices can publish directly to the gateway (`gateway.mqtt.enabled`)
- **External plugins**: other protocols as separate processes via the ISP protocol

### Processing (rule engine)
- Conditions: field comparisons, regex, AND/OR/NOT, expressions (math, string, time and vector functions)
- Actions: alert (throttle, duration, auto-resolve), transform, filter, aggregate (26 functions, time/count windows, persisted state), forward, **write to device**; per-action timeout, retry and async execution
- Rule files are hot-reloaded and validated on save; a rule index narrows candidate rules by device and key

### Output (northbound sinks)
- InfluxDB, Redis, MQTT, NATS JetStream, WebSocket, console
- Each sink has its own dispatch queue, so a slow sink does not affect the others
- Sinks can subscribe to rule results and alerts, and filter by device and key
- **Store and forward**: data is written to local JetStream first and replayed in order when the target comes back

### Web console
- Dashboard, connection monitoring, plugin management (start/stop, edit configuration online), rule management (form editor), alerts, history query and CSV export, device control
- Alerts persisted in SQLite, automatic notifications by level to email, SMS, DingTalk, Slack and webhooks, with a delivery record for each notification
- JWT authentication, roles (viewer / operator / admin), login lockout

## Installation statistics

**The gateway reports hardware and deployment summaries to the project maintainers** (version, architecture, CPU, memory, enabled connector types, a hash of a hardware identifier, **local IP addresses and your public source IP**) at `iot.maienzx.com`: first about one minute after startup, then daily. It never sends configuration, credentials or measurement data.

This is built-in behaviour with no off switch. Run `gateway -telemetry-show` to see the payload. Details: [docs/telemetry.md](docs/telemetry.md) (Chinese).

## Quick Start

Requires Go 1.24+ and Node.js 20.19+ or 22.12+. No separate NATS installation is needed.

```bash
git clone https://github.com/y001j/IoT_Gateway.git
cd IoT_Gateway

# Start the gateway
go run ./cmd/gateway -config config.yaml

# In another terminal, start the web console (dev mode, proxies /api to 8081)
cd web/frontend && npm install && npm run dev
```

Open http://localhost:3000 and log in as `admin`. The initial password comes from the `IOT_GATEWAY_ADMIN_PASSWORD` environment variable; if it is not set, a random password is generated and written to `data/initial_admin_password`.

| Port | Purpose |
|---|---|
| 8080 | `/health`, `/metrics` (`?format=text` for Prometheus), `/info`, `/storage` |
| 8081 | Web API `/api/v1/...`, WebSocket `/api/v1/ws/realtime` |
| 4222 | Embedded NATS (falls back to 14222 if the port is taken) |
| 1883 | Embedded MQTT (`gateway.mqtt.enabled`, off by default) |

## Configuration

Everything is in one `config.yaml`; the file in the repository root is a complete example:

```yaml
gateway:
  name: "IoT Gateway"
  log_level: "info"
  http_port: 8080
  nats_url: "embedded"           # or an external NATS: "nats://host:4222"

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

Changes to the configuration file take effect after a restart; adapter and sink configurations can be edited online on the plugin page.

A rule (JSON files in `rules/`, loaded automatically when saved):

```json
{
  "id": "temperature_alert",
  "name": "High temperature",
  "enabled": true,
  "conditions": {
    "and": [
      {"field": "key", "operator": "eq", "value": "temperature"},
      {"field": "value", "operator": "gt", "value": 40}
    ]
  },
  "actions": [
    {"type": "alert", "config": {"level": "warning", "message": "Device {{.DeviceID}} temperature too high: {{.Value}}°C", "throttle": "5m"}}
  ]
}
```

## Architecture

### Ingestion, rules and output

```mermaid
flowchart TB
    Edge["Field devices and sources<br/>Modbus, MQTT, HTTP"] --> Adapter["Southbound adapters<br/>Built-in or ISP sidecar"]
    Adapter -->|model.Point| Pipeline["Plugin manager<br/>Batched ingestion pipeline"]
    Pipeline -->|Direct raw batches| Direct["Direct dispatch queue<br/>One per sink"]
    Pipeline --> Bus["NATS message bus<br/>Raw data iot.data.*.*"]
    Bus -->|rule_engine.enabled| Engine["Rule engine<br/>Filter, transform, aggregate, forward, alert"]
    Bus -->|storage.enabled| Raw[("JetStream raw stream<br/>IOT_RAW")]
    Raw -->|storage.rollup.enabled| Rollup[("JetStream rollup stream<br/>IOT_ROLLUP")]
    Raw -->|buffer.enabled| Runner["Durable consumer SinkRunner<br/>Store and forward"]

    Engine -->|Publish| Events["Same NATS bus<br/>Rule output and alert subjects"]
    Events -->|subscriptions| Sub["Subscription dispatch queue"]
    Direct --> Sink["Northbound sinks"]
    Runner --> Sink
    Sub --> Sink
    Sink --> Dest["Output destinations<br/>InfluxDB, Redis, MQTT, JetStream and others"]

    classDef pipeline fill:#e8f1ff,stroke:#3b6ca5,color:#142946
    classDef storage fill:#e9f6ef,stroke:#3a795a,color:#163a2b
    classDef output fill:#fff3e2,stroke:#946123,color:#452d13
    classDef edge fill:#eef2f6,stroke:#657991,color:#233449
    class Pipeline,Bus,Engine,Events pipeline
    class Raw,Rollup,Runner storage
    class Direct,Sub,Sink,Dest output
    class Edge,Adapter edge
```

### Web console, alerts and device control

```mermaid
flowchart TB
    Browser["Browser<br/>React management console"] <-->|REST API / WebSocket| Web["Embedded Gin web service<br/>API, live updates, alert management"]
    Bus["NATS message bus"] -->|Live data and alert events| Web
    History[("JetStream<br/>IOT_RAW / IOT_ROLLUP")] -->|History results| Web
    Web --> DB[("SQLite<br/>Users, sessions, alerts and notifications")]
    Web --> Notify["Notification channels<br/>Email, SMS, webhooks"]

    Engine["Rule engine"] -.->|write| Writer["Plugin manager<br/>Device write routing"]
    Web -.->|Device control| Writer
    Writer -.-> Device["Writable southbound adapter<br/>Writes to field devices"]

    classDef pipeline fill:#e8f1ff,stroke:#3b6ca5,color:#142946
    classDef storage fill:#e9f6ef,stroke:#3a795a,color:#163a2b
    classDef management fill:#f2edff,stroke:#7753a2,color:#35214f
    classDef edge fill:#eef2f6,stroke:#657991,color:#233449
    class Bus,Engine pipeline
    class DB,History storage
    class Browser,Web,Notify,Writer management
    class Device edge
```

- **Raw output:** Raw batches take the direct dispatch path by default. When local storage is available and a sink is buffered (`mqtt` and `influxdb` by default; other types need `buffer.enabled: true`), its `SinkRunner` reads raw batches from `IOT_RAW` and resumes delivery after an outage. Subscribed rule outputs and alerts have a separate queue.
- **Bus and storage:** An embedded or external NATS instance carries raw data, rule outputs, and alerts. The embedded MQTT listener is configurable. The default aggregation engine can persist window state in the JetStream KV bucket `IOT_AGG_STATE`.
- **Web and control:** The static frontend is hosted separately and uses the gateway's REST API and WebSocket. The alert service deduplicates alerts and pushes changes to the browser via `iot.frontend.alerts`. Web controls, rule `write` actions, and the optional NATS request subject `iot.cmd.write.<device>.<key>` share device write routing. Dashed arrows show the write path.

To send rule results or alerts to a sink, configure `subscriptions` on it (for example `["iot.rules.aggregate.>", {subject: "iot.alerts.>", data_type: alert}]`) and optionally a `filter` by device and key.

## Deployment

### Download

[Releases](https://github.com/y001j/IoT_Gateway/releases) provide gateway binaries for Linux (amd64, arm64), macOS and Windows, plus a Linux ARM64 package with the web UI and a configuration template. The single binaries do not include the web UI or `config.yaml`; take those from the source of the same version.

### Build

```bash
go build -o bin/gateway ./cmd/gateway
./bin/gateway -config config.yaml

# ARM (output in bin/arm/)
./build-arm.sh
```

### Serving the web console

The gateway process only serves the API; it does not host the frontend. Build the frontend and serve it with Nginx (or any web server), proxying the API to the gateway:

```bash
cd web/frontend && npm install && npm run build   # output in web/frontend/dist
```

```nginx
server {
    listen 80;
    root /opt/iot-gateway/web/frontend/dist;

    location / {
        try_files $uri /index.html;            # single-page app
    }
    location ~ ^/(api|health|metrics) {
        proxy_pass http://127.0.0.1:8081;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;     # WebSocket (/api/v1/ws/realtime)
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
    }
}
```

No CORS configuration is needed when the frontend and the API share an origin; otherwise list the frontend origin in `web_ui.cors.allowed_origins`.

### Docker

```bash
docker build -t iot-gateway .
docker run -d --name iot-gateway -p 8080:8080 -p 8081:8081 \
  -v $(pwd)/config.yaml:/app/config.yaml -v $(pwd)/data:/app/data \
  -e IOT_GATEWAY_ADMIN_PASSWORD='choose-a-strong-password' iot-gateway
```

The image contains the frontend build in `/app/web/frontend/dist`, which still needs a web server. `docker-compose.yml` adds NATS, InfluxDB, Redis, Mosquitto and Grafana for local testing (set `gateway.nats_url` to `nats://nats-server:4222` to use its NATS).

### Security

- Change the admin password after the first login. If no JWT secret is configured, one is generated and stored in `data/.jwt_secret`.
- Write operations require the operator role; system configuration, notification channels and plugin configuration are admin-only.
- Configure a username and password when exposing the embedded MQTT. `gateway.commands` (NATS write commands) has no authentication; enable it only when NATS access is restricted.

## Documentation

| Document (Chinese) | Contents |
|---|---|
| [Quick start](docs/quick_start.md) | Start, log in, first rule |
| [Rule engine](docs/rule_engine.md) | Conditions, actions, configuration |
| [Rule examples](docs/rule_examples.md) | Rules for common scenarios |
| [Aggregation functions](docs/aggregation_functions.md) | The 26 aggregation functions |
| [Composite data types](docs/complex_data_types.md) | GPS, vectors, colors, arrays |
| [Alerts and notifications](docs/alerts.md) | How alerts are raised, merged and resolved |
| [Modbus adapter](docs/modbus_adapter.md) | Collection, writes, local simulator |
| [NATS message bus](docs/nats_architecture.md) | Subjects, sink subscriptions, embedded MQTT |
| [Local storage](docs/design_local_storage.md) | Store and forward, history queries |
| [Plugin manager](docs/plugin_manager.md) | Instances, built-in plugins, pipeline |
| [ISP protocol](docs/isp_architecture.md) | External plugins |
| [Core runtime](docs/core_runtime.md) | Startup, operations endpoints, configuration sections |
| [Hot reload](docs/HOT_RELOAD_CONFIGURATION.md) | Watching rule files and the configuration file |
| [ARM deployment](docs/arm_deployment.md) | Cross-compiling, deploying, tuning |

## Development

```bash
go vet ./...
gofmt -s -l .                      # must print nothing in CI
go test -race ./...                # all unit tests (no external services needed)
cd web/frontend && npm test && npm run lint && npx tsc --noEmit --skipLibCheck
```

- **New southbound adapter**: implement `southbound.Adapter` (`Init(json.RawMessage)`, `Start(ctx, chan<- model.Point)`, `Stop()`) in `internal/southbound/<name>`, call `southbound.Register("<type>", factory)` in `init()`, and add a blank import in `pkg/gateway/builtin.go`. Implement `southbound.Writer` to support writes.
- **New northbound sink**: implement `northbound.Sink` in `internal/northbound/<name>` and register it the same way; implement `northbound.BatchWriter` to support store and forward.
- **New rule action**: implement `rules.ActionHandler` and call `svc.RegisterActionHandler("<type>", handler)` before the rule engine starts; optionally register a config validator with `rules.RegisterActionValidator`.
- Benchmark: `go run ./cmd/tools/benchmark -duration 20s -rules 10`; multi-protocol southbound simulator: `go run ./cmd/tools/southbound-sim` using the [example adapter configuration](configs/examples/southbound-sim.yaml).

See [CONTRIBUTING.md](CONTRIBUTING.md) for the contribution workflow.

## License

Dual-licensed: [AGPL-3.0](LICENSE) or a commercial license, see [LICENSING.md](LICENSING.md). Versions released before the switch to AGPL-3.0 remain under MIT.

## Acknowledgements

[NATS](https://nats.io/) · [Gin](https://gin-gonic.com/) · [Ant Design](https://ant.design/) · [goburrow/modbus](https://github.com/goburrow/modbus) · [InfluxDB](https://www.influxdata.com/)

---

## Screenshots

### Dashboard
![Dashboard](docs/screen/dashboard-overview.png)

### System monitoring
![System monitoring](docs/screen/system-monitoring.png)

### Connection monitoring overview
![Connection monitoring overview](docs/screen/network-status.png)

### Adapter monitoring
![Adapter monitoring](docs/screen/connection-monitoring.png)

### Data flow monitoring
![Data flow monitoring](docs/screen/device-data-statistics.png)

### Alerts
![Alerts](docs/screen/alert-management.png)

### History
![History](docs/screen/history-data.png)

### Plugin management
![Plugin management](docs/screen/plugin-management.png)

### Rule management
![Rule management](docs/screen/rule-engine-management.png)

### Device management
![Device management](docs/screen/device-control.png)

### System settings
![System settings](docs/screen/system-settings.png)
