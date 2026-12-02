import type { CommandStatus, DeviceIdentity, DeviceStatus } from '../../services/controlService';

export const deviceStates: Record<DeviceStatus, { label: string; color: string }> = {
  reporting: { label: '近期有数据', color: 'success' },
  unseen: { label: '等待采集', color: 'processing' },
  stale: { label: '数据已过期', color: 'warning' },
  stopped: { label: '适配器已停止', color: 'default' },
};

export const commandStates: Record<CommandStatus, { label: string; color: string }> = {
  pending: { label: '结果待确认', color: 'processing' },
  acknowledged: { label: '设备已应答', color: 'blue' },
  verified: { label: '读回一致', color: 'success' },
  mismatch: { label: '读回不一致', color: 'warning' },
  unknown: { label: '结果未知', color: 'warning' },
  failed: { label: '写入失败', color: 'error' },
};

export const sources: Record<string, string> = { web: 'Web', rule: '规则引擎', nats: 'NATS', internal: '内部调用' };
export const protocolLabels: Record<string, string> = { modbus: 'Modbus', mqtt_sub: 'MQTT', http: 'HTTP', opcua: 'OPC UA' };

export function deviceId(device: DeviceIdentity) {
  return JSON.stringify([device.adapter, device.device_id]);
}

const clock = new Intl.DateTimeFormat('zh-CN', {
  dateStyle: 'short',
  timeStyle: 'medium',
  hour12: false,
});

export function localTime(v?: string) {
  const date = v ? new Date(v) : undefined;
  return date && Number.isFinite(date.getTime()) ? clock.format(date) : '—';
}
