import api from './api';
import type { WritablePoint } from '../utils/control';

export type DeviceIdentity = Pick<WritablePoint, 'adapter' | 'device_id'>;
export type DeviceStatus = 'reporting' | 'unseen' | 'stale' | 'stopped';
export type CommandStatus = 'pending' | 'acknowledged' | 'verified' | 'mismatch' | 'unknown' | 'failed';

export interface DeviceMetadata {
  name: string;
  location: string;
  group: string;
  notes: string;
}

export interface DeviceProfile extends DeviceMetadata {
  grants: { user_id: string; keys?: string[] }[];
  revision: number;
}

export interface DevicePoint extends Omit<WritablePoint, keyof DeviceIdentity | 'data_type'> {
  data_type: string;
  writable: boolean;
  can_write: boolean;
  stale: boolean;
  sample?: { value: unknown; timestamp: string; received_at: string; quality: number };
}

export interface DeviceSimulator {
  protocol: 'modbus' | 'mqtt' | 'http';
  address: string;
  adapter: string;
  running: boolean;
  started_at?: string;
  error?: string;
  adapter_ready: boolean;
  adapter_running: boolean;
  adapter_owned: boolean;
}

export interface DeviceSummary extends DeviceIdentity {
  revision: number;
  registered: boolean;
  protocol: string;
  simulated: boolean;
  status: DeviceStatus;
  last_seen?: string;
  point_count: number;
  writable_count: number;
  metadata: DeviceMetadata;
}

export interface DeviceDetail extends DeviceSummary {
  points?: DevicePoint[];
}

export interface ControlRecord extends DeviceIdentity {
  id: number;
  command_id?: string;
  key: string;
  value: unknown;
  value_text?: string;
  started_at: string;
  completed_at?: string;
  actor: { source: string; username?: string; rule_name?: string; rule_id?: string };
  status: CommandStatus;
  read_value?: unknown;
  read_at?: string;
  detail?: string;
  error?: string;
}

export const controlService = {
  async simulators(signal: AbortSignal) {
    const res = await api.get<{ data: DeviceSimulator[] }>('/devices/simulators', { signal });
    return res.data.data;
  },

  async changeSimulator(protocol: DeviceSimulator['protocol'], action: 'start' | 'stop', startAdapter: boolean) {
    const res = await api.post<{ data: DeviceSimulator[] }>(`/devices/simulators/${protocol}/${action}`, { start_adapter: startAdapter });
    return res.data.data;
  },

  async deviceAdapters(signal: AbortSignal) {
    const res = await api.get<{ data: { name: string; protocol: string }[] }>('/devices/adapters', { signal });
    return res.data.data;
  },

  async addDevice(values: DeviceIdentity & DeviceMetadata) {
    const res = await api.post<{ data: DeviceDetail }>('/devices', values);
    return res.data.data;
  },

  async deleteDevice(id: DeviceIdentity, revision: number) {
    await api.delete('/devices', { params: { ...id, revision } });
  },

  async listDevices(params: { search?: string; status?: DeviceStatus; protocol?: string; page: number; page_size: number }, signal: AbortSignal) {
    const res = await api.get<{ data: { items: DeviceSummary[]; total: number; metadata_available: boolean } }>('/devices', { params, signal });
    return res.data.data;
  },

  async device(id: DeviceIdentity, signal?: AbortSignal) {
    const res = await api.get<{ data: DeviceDetail }>('/devices/detail', { params: id, signal });
    return res.data.data;
  },

  async profile(id: DeviceIdentity, signal: AbortSignal) {
    const res = await api.get<{ data: DeviceProfile }>('/devices/profile', { params: id, signal });
    return res.data.data;
  },

  async saveProfile(id: DeviceIdentity, profile: DeviceProfile) {
    const res = await api.put<{ data: DeviceProfile }>('/devices/profile', profile, { params: id });
    return res.data.data;
  },

  async operators(signal: AbortSignal) {
    const res = await api.get<{ data: { id: string; username: string }[] }>('/devices/operators', { signal });
    return res.data.data;
  },

  async records(params: Partial<DeviceIdentity> & { source?: string; from?: string; to?: string; page: number; page_size: number }, signal: AbortSignal) {
    const res = await api.get<{ data: { items: ControlRecord[]; has_more: boolean } }>('/control/records', { params, signal });
    return res.data.data;
  },

  async write(p: DeviceIdentity & { key: string }, value: boolean | number | string) {
    const commandID = Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');
    const res = await api.post<{ data: ControlRecord }>('/control/write', {
      adapter: p.adapter, device_id: p.device_id, key: p.key, value,
      command_id: commandID, expires_at: new Date(Date.now() + 60_000).toISOString(),
    });
    return res.data.data;
  },
};
