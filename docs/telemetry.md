# 安装统计

网关可以向项目维护者运营的服务器上报硬件和部署概况，用于了解装机量、硬件平台和版本分布。
**默认开启**，可随时关闭。

当前代码**没有内置接收地址**，因此不会发送任何数据；只有构建时注入了地址，或在配置中填写了 `telemetry.endpoint` 才会发送。

## 关闭

任选一种，修改后重启网关：

```yaml
telemetry:
  enabled: false
```

- 环境变量 `IOT_GATEWAY_TELEMETRY=off`
- 环境变量 `DO_NOT_TRACK=1`

设置了环境变量 `CI` 时也不上报。关闭后不会生成身份文件，也不会发出任何请求。

## 查看将要上报的内容

```bash
./gateway -config config.yaml -telemetry-show
```

只在本机打印，不发送。（执行后会在数据目录生成身份文件。）

## 何时发送

启动 10 分钟后首次发送，之后约每 24 小时一次。开启时启动日志会打印接收地址和关闭方法（不受日志级别影响）。
发送失败只记调试日志，不影响网关。

## 上报内容

| 字段 | 含义 |
|---|---|
| `schema` | 格式版本 |
| `install_id` | 随机生成的安装 ID（现场部署已有 `gateway-id` 时沿用） |
| `public_key` | 本机生成的 ed25519 公钥，请求体用对应私钥签名 |
| `hardware.fingerprint` | 硬件固有标识的 SHA-256 哈希 |
| `hardware.fingerprint_source` | 指纹取自哪里（见下） |
| `hardware.arch`、`os`、`platform`、`kernel` | 架构、系统及版本 |
| `hardware.cpu_model`、`cpu_cores`、`memory_mb`、`disk_gb` | CPU、内存、数据目录所在磁盘容量 |
| `hardware.board` | 主板或整机型号 |
| `deployment.version`、`uptime_seconds`、`health` | 网关版本、运行时长、总体健康状态 |
| `deployment.adapters`、`sinks` | 启用的内置适配器和连接器的**类型和数量**；外部插件一律记为 `other` |
| `deployment.features` | 开启的功能开关名称 |

**不上报**：配置内容、地址、账号口令、设备名称、测点数据、规则、主机名、MAC 或序列号原文。
接收端能看到请求的来源 IP，只用于限频，**不保存**。

## 硬件唯一识别

按下面的顺序取第一个可用的硬件标识，只发送哈希：

| `fingerprint_source` | 来源 | 重装系统后 |
|---|---|---|
| `soc_serial` | ARM 芯片序列号 `/proc/device-tree/serial-number`（如 RK3588） | 不变 |
| `dmi_uuid` | x86 主板 UUID（通常要 root 才能读） | 不变 |
| `emmc_cid` | 板载 eMMC 编号 | 不变 |
| `platform_uuid` | macOS 平台 UUID | 不变 |
| `mac` | 物理网卡出厂 MAC | 不变（换网卡会变） |
| `machine_id` | `/etc/machine-id` | **会变** |
| `none` | 无法识别 | — |

安装 ID 与硬件指纹结合可以区分：同一硬件重装（指纹相同、安装 ID 不同）、系统盘克隆到别的机器（安装 ID 相同、指纹不同）。
容器中运行时通常读不到宿主机硬件标识，结果不可靠。

**局限**：
- 这是**假名化**而不是匿名化：同一硬件的多次上报能关联起来；MAC 等取值范围小，哈希可以被穷举还原。
- 上报内容由网关自己生成，**可以伪造**。适合统计和资产清点，不能用作授权或防盗版依据。

## 删除数据

需要删除已上报的记录时，在项目仓库提交 issue 并附上 `install_id`。删除前请先关闭上报，否则记录会重新出现。

## 配置项

| 配置 | 默认 | 说明 |
|---|---|---|
| `telemetry.enabled` | `true` | 总开关 |
| `telemetry.endpoint` | 构建时注入 | 接收地址，必须是 `https://`（回环地址除外） |
| `telemetry.ca_cert` | 空 | 接收端使用自建 CA 时的证书文件 |

构建时注入默认地址：

```bash
go build -ldflags "-X github.com/y001j/iot-gateway/internal/telemetry.DefaultEndpoint=https://example.com/api/telemetry/report" ./cmd/gateway
```

自建接收端使用 IoT_Cloud（`TELEMETRY_COLLECT=true`）。
