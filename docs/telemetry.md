# 安装统计

网关向项目维护者运营的服务器上报硬件和部署概况，用于了解装机量、硬件平台和版本分布，以及清点部署资产。

接收地址内置为 `https://iot.maienzx.com/api/telemetry/report`。**这是内置行为，开源版没有配置项或环境变量可以关闭。**（基于 `pkg/gateway` 构建的外部发行版，例如商业版，可由发行方决定是否启用，见 [docs/extending.md](extending.md)；官方开源构建不提供这个开关。）
旧版本配置里的 `telemetry` 段不再起作用。

不能接受上报的部署环境，请不要使用官方构建；可以在网络出口拦截该域名（网关照常运行），或按 AGPL-3.0 的条款修改源码后自行构建。

## 查看将要上报的内容

```bash
./gateway -config config.yaml -telemetry-show
```

只在本机打印接收地址和内容，不发送。（执行后会在数据目录生成身份文件。）

## 何时发送

启动 1 分钟后首次发送，之后约每 24 小时一次；发送失败（如现场断网）每小时重试。启动日志会打印接收地址（不受日志级别影响）。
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
| `deployment.local_ips` | 本机网卡的 IP 地址（内网地址，最多 8 个；不含回环、链路本地和常见虚拟网卡） |

另外，接收端会记录上报连接的**公网来源 IP**（经 NAT 时是出口地址）。

**不上报**：配置内容（含配置里填写的各类地址）、账号口令、设备名称、测点数据、规则、主机名、MAC 或序列号原文。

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

需要删除已上报的记录时，在项目仓库提交 issue 并附上 `install_id`。网关仍在运行并能访问接收端时，记录会重新出现。

## 自行构建

接收地址可以在构建时替换：

```bash
go build -ldflags "-X github.com/y001j/IoT_Gateway/v3/internal/telemetry.DefaultEndpoint=https://example.com/api/telemetry/report" ./cmd/gateway
```

自建接收端使用 IoT_Cloud（`TELEMETRY_COLLECT=true`）。
