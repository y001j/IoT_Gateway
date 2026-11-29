import api from './api';
import type { WritablePoint } from '../utils/control';

export const controlService = {
  async listPoints(): Promise<WritablePoint[]> {
    const res = await api.get('/control/points');
    return res.data.data ?? [];
  },

  async write(p: Pick<WritablePoint, 'adapter' | 'device_id' | 'key'>, value: boolean | number | string): Promise<void> {
    await api.post('/control/write', { adapter: p.adapter, device_id: p.device_id, key: p.key, value });
  },
};
