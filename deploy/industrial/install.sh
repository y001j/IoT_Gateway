#!/usr/bin/env bash
set -euo pipefail
if [[ $(id -u) != 0 || $# != 3 ]]; then
  echo "Usage: sudo install.sh SIGNED_BUNDLE SIGNATURE TRUSTED_PUBLIC_KEY" >&2
  exit 2
fi
src=$(cd "$(dirname "$0")" && pwd)
if ! getent group maien-gateway >/dev/null; then groupadd --system maien-gateway; fi
if ! id maien-gateway >/dev/null 2>&1; then
  useradd --system --gid maien-gateway --home-dir /var/lib/maien-gateway --shell /usr/sbin/nologin maien-gateway
fi
# USB/RS-485 串口通常由 dialout 组管理。
if getent group dialout >/dev/null; then usermod -aG dialout maien-gateway; fi
install -d -m 0755 /opt/maien-gateway
install -d -m 0750 -o maien-gateway -g maien-gateway /etc/maien-gateway /etc/maien-gateway/rules /var/lib/maien-gateway
install -d -m 0755 /usr/local/share/maien-gateway
install -m 0755 "$src/gatewayctl.py" /usr/local/sbin/maien-gatewayctl
install -m 0644 "$src/maien-gateway.service" "$src/maien-recover.service" "$src/maien-heartbeat.service" "$src/maien-heartbeat.timer" "$src/maien-upgrade.path" "$src/maien-upgrade.service" /etc/systemd/system/
install -m 0644 "$src/maien-gateway.nginx.conf" /usr/local/share/maien-gateway/
# 信任根独立于网关配置及持久化数据，网关服务账号不能改写。
if [[ -f /opt/maien-gateway/release.pub ]]; then
  cmp -s "$3" /opt/maien-gateway/release.pub || { echo "Provided public key differs from the installed key" >&2; exit 1; }
else
  install -m 0644 "$3" /opt/maien-gateway/release.pub
fi
if [[ ! -e /etc/maien-gateway/config.yaml ]]; then
  install -m 0600 -o maien-gateway -g maien-gateway "$src/config.yaml" /etc/maien-gateway/config.yaml
fi
systemctl daemon-reload
/usr/local/sbin/maien-gatewayctl upgrade "$1" "$2"
systemctl enable maien-gateway.service
systemctl enable --now maien-upgrade.path
