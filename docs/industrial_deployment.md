# 工业网关部署与现场验收

这套交付文件适用于使用 systemd 的 Linux 设备。它把网关和前端作为同一个签名版本发布，配置与运行数据独立保存。

| 路径 | 内容 |
|---|---|
| `/opt/maien-gateway/current` | 当前发布版本的网关和管理界面 |
| `/opt/maien-gateway/release.pub` | 设备信任的升级公钥 |
| `/etc/maien-gateway` | 生产配置和规则 |
| `/var/lib/maien-gateway` | JetStream、用户库、设备台账、控制记录和设备 ID |

## 1. 制作签名包并安装

> Releases 页面的 `maien-gateway-<版本>-linux-arm64.tar.gz` **不能**用于 `install.sh`：它没有签名和 `release.json`，目录结构也不同，只适合手动部署。用本节的安装和升级工具时，需按下面的步骤自行制作签名包。

构建机需要 Go、Node.js 和 OpenSSL。签名私钥保存在构建侧。

```bash
deploy/industrial/build-release.sh 1.0.0 linux-arm64 /secure/release-private.pem
```

同时支持 `linux-armv7` 和 `linux-amd64`。将生成的包、对应的 `.sig`、受信公钥和 `deploy/industrial` 安装工具复制到设备，由现场管理员执行：

```bash
sudo ./install.sh maien-gateway-1.0.0-linux-arm64.tar.gz maien-gateway-1.0.0-linux-arm64.tar.gz.sig /secure/release.pub
```

设备需要 systemd、Python 3.9+、OpenSSL 和 `iproute2`。安装器建立专用的 `maien-gateway` 账号，有 `dialout` 组时加入该组。生产配置使用只监听回环地址的 API、本机独立 NATS 和本地暂存。首次密码文件位于 `/var/lib/maien-gateway/initial_admin_password`。

在接入浏览器前，使用 [HTTPS 站点模板](../deploy/industrial/maien-gateway.nginx.conf) 为设备配置域名和证书，把前端和 API 放在同一 HTTPS 来源。将设备证书和私钥放在仅管理员可改的 `/etc/ssl/maien-gateway`。实际网络配置由设备操作系统管理。

```bash
sudo maien-gatewayctl commission --host 192.0.2.10 --port 502
curl --fail http://127.0.0.1:8081/ready
```

`commission` 列出网口、串口和 TCP 连通性。将示例 IP 换成现场设备地址。RS-485 优先使用稳定的 `/dev/serial/by-id/` 路径。串口参数、设备地址和点位在插件管理中配置。生产模板未预置自动运行的示例适配器、规则或模拟器。

## 2. 就绪检查与恢复

systemd 在进程退出或采集管道心跳超时后重启服务。管道空闲时也发出心跳，现场设备暂时离线时可通过健康探针观察。默认 `/ready` 检查本地暂存、管道和启用的适配器是否运行。

若发布后必须等某台关键设备上报再认定就绪，可在生产配置中加入：

```yaml
gateway:
  readiness_probes:
    - adapter: line_1
      max_age: 30s
```

探针检查实例最后成功采集时间。将阈值设为大于正常采集周期的时间。单个设备离线不会触发全网关看门狗重启。本地暂存默认开启，`mqtt`、`influxdb` 连接器默认断网续传（`buffer.enabled: false` 关闭），`redis` 等其他类型需设置 `buffer.enabled: true`；容量按现场采样量和最长离线时间配置。

## 3. 北向平台控制

管理员通过 `POST /api/v1/system/control-accounts` 创建独立账号，字段为 `username`、`email`、`password`。在设备详情的「编辑设备 → 控制授权」分配整台设备或指定点位。账号只能登录、修改自身资料或密码、查看自己的控制记录和下发授权命令。管理员可通过 `DELETE /api/v1/system/control-accounts/:id` 撤销账号和会话。

生产 Web 写入与启用后的 NATS 命令要求发送 `adapter`、`command_id` 和 RFC3339 格式的 `expires_at`。时钟应及时同步，命令有效期最长 5 分钟。

```jsonc
{
  "adapter": "line_1",
  "device_id": "chiller_1",
  "key": "setpoint",
  "value": 12.5,
  "command_id": "order_01",
  "expires_at": "2026-11-29T13:30:00Z"
}
```

发送时将示例时间替换为实际截止时间。命令在设备通信前持久化占用 ID。重试使用完全相同的 ID、目标、值和截止时间，可取回已保存的结果。重用 ID 提交不同请求返回 409，新到达且已经过期的命令返回 410。已接收的命令若仍待确认，先查控制记录并核对设备。进程崩溃时已有待确认记录的命令保持去重，网关不会重新下发。去重记录至少保留至截止时间后 24 小时。

生产模板默认关闭 NATS 下行。若需要启用，应先在具有身份认证和主题 ACL 的 NATS 部署上为平台账号授予有限的命令主题。平台控制账号及其点位授权适用于 HTTPS 接口。设备自身的保护和联锁仍由 PLC 或设备执行。

## 4. 升级、回退与备份

```bash
sudo maien-gatewayctl backup /var/backups/maien-before-upgrade.tar.gz
sudo maien-gatewayctl upgrade /staging/release.tar.gz /staging/release.tar.gz.sig
sudo maien-gatewayctl rollback 1.0.0
sudo maien-gatewayctl restore /var/backups/maien-before-upgrade.tar.gz --confirm
```

升级也接受 HTTPS 包和签名地址。工具先校验签名和 CPU 架构，再激活版本，检查目标版本的 `/ready`。升级失败时切回前一版本。断电留下未完成的事务时，启动前恢复前一软件版本或恢复操作前的目录。软件回退保留独立配置、规则和运行数据，跨版本数据结构变更须保持向后兼容。

### 通过管理界面提交升级（需要管理界面提供上传功能的发行版）

网关以普通账号运行，系统目录只读，不能自己安装版本。支持上传升级包的发行版（商业版）只做三件事：把包放进数据目录 `/var/lib/maien-gateway/upgrade/incoming/`，预先核对签名和架构，写一个申请文件 `request.json`。`maien-upgrade.path` 发现申请后启动 `maien-upgrade.service`，由 root 运行 `maien-gatewayctl apply-request`，执行的就是上面命令行的 `upgrade` / `rollback`：同样的签名校验、试运行、失败自动回退。结果写入 `/var/lib/maien-gateway/upgrade/status.json`，管理界面读取它显示。

- 申请目录归网关账号所有，因此 `apply-request` 把里面的一切都当作不可信输入：只读固定文件名，不跟随符号链接，文件必须是网关账号拥有的普通文件并限制大小，先复制到只有 root 能写的目录再校验。包是否可信只取决于 `/opt/maien-gateway/release.pub` 的签名。
- 升级过程中网关会重启，管理界面会短暂断开，之后读取 `status.json` 的 `phase`（`applying`、`succeeded`、`failed`；失败时 `reverted` 表示已回到原版本）。
- 新安装的设备由 `install.sh` 一并安装这两个单元。**已经部署的设备**需要把新版 `gatewayctl.py` 复制为 `/usr/local/sbin/maien-gatewayctl`，把 `maien-upgrade.path`、`maien-upgrade.service` 复制到 `/etc/systemd/system/`，再执行 `systemctl daemon-reload && systemctl enable --now maien-upgrade.path`。
- 管理界面里能申请的回退，范围与命令行 `rollback` 相同（任何已安装的版本）。

备份会短暂停机，从同一时点获取配置、SQLite 和 JetStream，并生成 `.mac` 完整性文件。备份包含设备凭据和控制历史，两个文件应一同保管。当前恢复流程要求同一设备身份和本机备份密钥。恢复会注销现有会话，并暂停设备写入约 5 分钟，以等待恢复前仍有效的命令过期；恢复前应评估将被覆盖的数据。

## 5. 诊断和批量运维

管理员可在「系统设置 → 导出诊断」下载 JSON。设备本机也可执行 `maien-gatewayctl diagnostics`，查看健康、积压、磁盘容量和近期日志的时间与等级。导出采用字段白名单，包含版本、组件状态、采集计数和队列状态，省略配置、原始日志和错误文本。

每台网关有独立持久化设备 ID。准备好接收端和每台设备的 mTLS 凭据后，在设备上创建管理员专用的 `/etc/maien-fleet/heartbeat.env`：

```ini
MAIEN_HEARTBEAT_URL=https://fleet.example.lan/v1/heartbeat
MAIEN_HEARTBEAT_CA=/etc/maien-fleet/ca.pem
MAIEN_HEARTBEAT_CERT=/etc/maien-fleet/device.pem
MAIEN_HEARTBEAT_KEY=/etc/maien-fleet/device-key.pem
```

启用 `maien-heartbeat.timer` 后，网关报告设备 ID、当前版本和就绪状态。接收端应校验证书与设备 ID 的绑定。升级控制端可用 `deploy/industrial/fleet_rollout.py` 读取已配置 SSH 的设备清单，先用 `--dry-run` 检查，再按批升级。失败时停止后续批次；每台网关独立验签和回退。

## 6. 目标硬件验收

| 场景 | 检查项目 |
|---|---|
| 冷启动和进程卡死 | 首次上电完成初始化；暂停网关进程，验证 systemd 检测心跳超时、重启和恢复采集 |
| 掉电 | 采集并补发期间断电，多次恢复，记录实际可恢复点、丢失窗口和磁盘一致性 |
| 断网及磁盘空间不足 | 暂停北向连接，检查积压、告警和有序补发；用独立测试卷验证耗尽空间时的行为 |
| RS-485 | 核对串口、从站地址、寄存器地图、字节序和缩放；在允许写入的测试点验证读回 |
| 升级与恢复 | 测试签名错误、错误架构、候选版本无法就绪、升级中断电和同机状态恢复 |
| 长时间运行 | 用目标设备、规则量和采样率运行，记录 CPU、内存、磁盘写入、采集延迟和丢点 |

这些验收依赖实际硬件、存储介质和现场总线。模拟器与软件测试单独验证接口、重试、签名和故障分支。
