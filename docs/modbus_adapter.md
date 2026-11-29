# Modbus 适配器

内置适配器（`type: modbus`，代码在 `internal/southbound/modbus/`），支持 Modbus TCP 和 Modbus RTU（RS-485/RS-232 串口）。

## 本地试用（没有真实设备）

仓库带了一个 Modbus TCP 模拟器，模拟一台冷水机组（从站 1）和一台电表（从站 2），寄存器布局见 `cmd/tools/modbus-sim/main.go` 开头的注释：

```bash
go run ./cmd/tools/modbus-sim          # 监听 127.0.0.1:1502
```

`config.yaml` 中的 `modbus_demo` 实例连接这个模拟器，默认 `enabled: false`。启动网关后在“插件管理”页面找到 `modbus_demo`，点“启动”；数据点在“设备控制”页面可以写入（温度设定、压缩机频率、远程模式、水泵启停）。

> 插件页面只列出 `config.yaml` 中配置的实例，没有配置 Modbus 实例时页面上看不到它。

## 最简配置（单台设备）

```yaml
southbound:
  adapters:
    - name: plc1
      type: modbus
      config:
        protocol: tcp          # tcp（默认）或 rtu
        host: 192.168.1.100
        port: 502
        slave_id: 1
        interval: 5s           # 采集周期
        timeout: 3s            # 单次请求超时
        registers:
          - { address: 0, type: holding_register, data_type: float32, device_id: plc1, key: temperature }
          - { address: 2, type: holding_register, data_type: int16, scale: 0.1, device_id: plc1, key: pressure }
          - { address: 0, type: coil, device_id: plc1, key: running }
```

## 一条总线上的多台从站

同一个串口只能打开一次，所以一条 RS-485 总线上的多台设备必须配置在**同一个**适配器实例里，用 `slaves` 列出各台从站。适配器共用一个连接，按从站逐台采集。Modbus TCP 网关（串口服务器）后面接多台设备时，写法相同，`slave_id` 就是请求里的 Unit ID。

```yaml
    - name: rs485_bus1
      type: modbus
      config:
        protocol: rtu
        serial_port: /dev/ttyUSB0
        baud_rate: 9600
        parity: N              # N / E / O
        interval: 2s
        timeout: 500ms         # 总线上建议设短一些，掉线的从站每次最多占用这么长时间
        slave_fail_threshold: 3
        slave_max_backoff: 60s
        slaves:
          - slave_id: 1
            device_id: meter_1           # 该从站寄存器默认的设备 ID
            byte_order: CDAB             # 该从站默认字节序
            registers:
              - { address: 0,   type: holding_register, data_type: float32, key: voltage }
              - { address: 2,   type: holding_register, data_type: float32, key: current }
              - { address: 100, type: holding_register, data_type: uint32, key: energy, interval: 1m }
              - { address: 200, type: holding_register, bit: 0, key: alarm_overvoltage }
              - { address: 200, type: holding_register, bit: 1, key: alarm_overcurrent }
              - { address: 300, type: holding_register, data_type: string, length: 8, key: model, interval: 1h }
          - slave_id: 2
            device_id: meter_2
            interval: 10s                # 该从站的默认采集周期
            registers:
              - { address: 0, type: input_register, data_type: int16, scale: 0.1, key: temperature }
```

顶层的 `slave_id` + `registers` 写法仍然有效，相当于一个从站，也可以和 `slaves` 一起使用。

## 配置项

### 适配器

| 配置 | 说明 | 默认 |
|---|---|---|
| `protocol` | `tcp` 或 `rtu` | `tcp` |
| `host` / `port` | TCP 地址 | 端口 502 |
| `serial_port`、`baud_rate`、`data_bits`、`parity`、`stop_bits` | 串口参数 | 9600、8、N、1 |
| `slave_id` | 顶层 `registers` 所属的从站 | 1 |
| `interval` | 采集周期 | 5s |
| `timeout` | 单次请求超时 | 3s |
| `byte_order` | 默认字节序：`ABCD`（大端）/ `CDAB`（字交换）/ `BADC`（字节交换）/ `DCBA`（小端） | `ABCD` |
| `disable_merge` / `max_read_gap` | 合并读取：同一从站、同一周期、同类型且地址间隔不超过 `max_read_gap` 的寄存器合并为一次请求 | 开启 / 10 |
| `reconnect_max_backoff` | 连接断开后重连的最长退避时间 | 60s |
| `slave_fail_threshold` | 从站连续无响应多少次后暂停采集 | 3 |
| `slave_max_backoff` | 从站暂停时长的上限（从 `interval` 开始翻倍） | 60s |

### 从站（`slaves[]`）

| 配置 | 说明 |
|---|---|
| `slave_id` | 从站地址（0-247） |
| `device_id` | 寄存器默认的设备 ID |
| `interval` | 寄存器默认的采集周期 |
| `byte_order` | 寄存器默认的字节序 |
| `registers` | 寄存器列表，至少一个 |

### 寄存器

| 配置 | 说明 |
|---|---|
| `address` | 寄存器地址（协议地址，从 0 开始；手册中的 40001 对应 `holding_register` 地址 0） |
| `type` | `coil` / `discrete_input` / `input_register` / `holding_register` |
| `data_type` | `uint16`（默认）、`int16`、`uint32`、`int32`、`float32`、`uint64`、`int64`、`float64`、`string` |
| `device_id` / `key` | 输出数据点的设备 ID 和键。`device_id` 可以继承从站的配置 |
| `scale` / `offset` | 线性换算 `value*scale + offset`。配置了换算的整数输出为浮点数 |
| `byte_order` | 覆盖从站和适配器的字节序 |
| `bit` | 只取某一位（0 为最低位），输出布尔值。位号按字节序换算后的整数计算：`uint16` 为 0-15，`uint32` 为 0-31。同一个寄存器的多个位可以分别配置，只会读取一次 |
| `length` | `data_type: string` 时占用的寄存器数量（每个寄存器 2 个字符）。去掉末尾的 `\0` 和空格；字节序为 `BADC`/`DCBA` 时交换每个寄存器内的两个字节 |
| `interval` | 该寄存器的采集周期，覆盖从站和适配器的配置 |

输出的数据点带标签 `source=modbus`、`mode`、`slave_id`、`address`、`type`。

## 采集周期

不同周期的寄存器分开组成请求，每组按自己的周期到期采集，同一时刻到期的分组按从站顺序连续读取。来不及采集的周期直接跳过，不会补采。

## 故障隔离

读取错误分为三类：

- **从站无响应**：超时、CRC 错误、帧错位，或网关返回异常码 0x0A/0x0B（目标路径不可用 / 目标设备无响应）。这类错误只影响这台从站：本轮跳过它剩下的请求，并重建底层连接，丢掉迟到的响应（否则后面的请求会读到错位的帧）。连续失败 `slave_fail_threshold` 次后暂停采集这台从站，暂停时长从 `interval` 开始翻倍，最长 `slave_max_backoff`，到期后重试一次。恢复响应后立即回到正常周期。
- **从站返回异常码**（地址不存在、功能码不支持等）：说明从站在线，是寄存器配置的问题。只记录错误，不影响从站状态。
- **连接断开**（连接被拒绝或重置、串口不存在）：断开后按退避时间重连。一轮采集中所有尝试的从站都无响应时，也会重建连接。

适配器的健康状态：全部正常为 `healthy`；部分从站离线为 `degraded`，消息中列出离线的从站；全部离线或连接断开为 `unhealthy`。

## 写入（反向控制）

只有配置了 `writable: true` 的**线圈**和**保持寄存器**可以写入，输入寄存器和离散输入不能写。写入按 `device_id` + `key` 寻址，和采集到的数据点一致。

```yaml
        slaves:
          - slave_id: 1
            device_id: chiller_1
            registers:
              - { address: 0,  type: coil, key: pump_on, writable: true, description: 冷却泵启停 }
              - { address: 10, type: holding_register, data_type: int16, scale: 0.1, key: setpoint,
                  writable: true, min: 5, max: 30, description: 出水温度设定（℃） }
              - { address: 20, type: holding_register, bit: 2, key: remote_mode, writable: true }
              - { address: 30, type: holding_register, data_type: float32, key: freq, writable: true, max: 50 }
```

| 配置 | 说明 |
|---|---|
| `writable` | 允许写入 |
| `min` / `max` | 允许写入的范围（换算后的工程值），超出范围直接拒绝，不会发给设备 |
| `write_multiple` | 单个 16 位保持寄存器也用功能码 16 写入（有些设备只支持 FC16）。默认 16 位寄存器用 FC06，32/64 位和字符串用 FC16 |
| `description` | 说明，显示在设备控制页面 |

写入时的转换：

- **数值**：按 `raw = (value - offset) / scale` 反向换算，再按 `data_type` 和字节序编码。没有换算的整数寄存器不接受小数；有换算时取最接近的整数。超出数据类型范围的值会被拒绝。64 位整数会精确写入。
- **线圈、按位（`bit`）**：接受 `true`/`false`、`0`/`1`、`"on"`/`"off"`。按位写入采用读-改-写：先读出寄存器，改动指定的位后写回，整个过程中总线不会插入其他请求。注意：设备在这期间自己修改了同一寄存器的其他位，改动会被覆盖。
- **字符串**：不超过 `length × 2` 字节，不足的部分补 `\0`。

写入和采集共用同一个连接，写入会等到当前这个采集请求完成后再发出。写入成功后，适配器会立刻重新采集该寄存器，不用等下一个采集周期。设备未连接时直接返回错误；写入时连接断开，适配器会按退避时间重连。

### 写入入口

**Web 界面 / HTTP 接口**：左侧菜单“设备控制”列出所有可写数据点，写入前需要确认。接口：

- `GET /api/v1/control/points`：可写数据点列表（登录即可查看）
- `POST /api/v1/control/write`：写入，需要 operator 或 admin 角色。请求体 `{"device_id": "chiller_1", "key": "setpoint", "value": 12.5}`；多个适配器有同名数据点时加上 `"adapter"`。错误码：404 数据点不可写，400 值无效，503 设备未连接，504 超时，502 设备返回错误或无响应

每次写入（无论成功失败）都会记录一条日志，字段 `audit=device_write`，包含用户、客户端 IP、设备、数据点、写入值和耗时。

**NATS 请求/响应**（默认关闭）：

```yaml
gateway:
  commands:
    enabled: true
    subject: iot.cmd.write   # 默认
    timeout: 10s             # 默认
```

向 `iot.cmd.write.<device>.<key>` 发送请求（设备 ID 和键按 `model.EncodeSubjectToken` 转义），请求体 `{"value": 12.5}`，可选 `"adapter"`；响应 `{"ok": true, "adapter": "..."}` 或 `{"ok": false, "error": "..."}`。同一订阅上的命令按顺序执行。

```bash
nats req iot.cmd.write.chiller_1.setpoint '{"value": 12.5}'
```

> **安全提示**：NATS 命令入口没有用户鉴权，能连接 NATS 的客户端都可以写设备；开启了内嵌 MQTT（`gateway.mqtt.enabled`）时，MQTT 客户端也可以通过主题 `iot/cmd/write/<device>/<key>` 写入。只在 NATS/MQTT 已经做了访问控制或只监听本机时开启。

**规则引擎**：规则的 `write` 动作（例如温度超过阈值时打开风扇，见 `docs/rule_engine.md`）。规则引擎直接调用插件管理器写入，不需要开启 NATS 命令入口。

## 尚未支持

- Modbus ASCII、RTU over TCP
