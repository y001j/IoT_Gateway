import api from './api';
import { asHttpError } from '../utils/errors';
import { normalizeUpgradeStatus, normalizeStaged, type StagedPackage, type UpgradeStatus } from '../utils/upgrade';

// 升级接口只在商业版存在：开源版返回 404，此时 status() 返回 null，页面和菜单据此隐藏
export const upgradeService = {
  async status(signal?: AbortSignal): Promise<UpgradeStatus | null> {
    try {
      const res = await api.get<{ data: unknown }>('/ext/upgrade', { signal });
      return normalizeUpgradeStatus(res.data?.data);
    } catch (caught) {
      if (asHttpError(caught).response?.status === 404) return null;
      throw caught;
    }
  },

  /** 上传升级包和签名。包可达数十 MiB，不使用默认的 30 秒超时 */
  async upload(bundle: File, signature: File, onProgress?: (percent: number) => void): Promise<StagedPackage | undefined> {
    const form = new FormData();
    form.append('bundle', bundle);
    form.append('signature', signature);
    const res = await api.post<{ data: unknown }>('/ext/upgrade/package', form, {
      timeout: 0,
      onUploadProgress: (e) => {
        if (onProgress && e.total) onProgress(Math.round((e.loaded / e.total) * 100));
      },
    });
    return normalizeStaged(res.data?.data);
  },

  async discard(): Promise<void> {
    await api.delete('/ext/upgrade/package');
  },

  async apply(version: string): Promise<void> {
    await api.post('/ext/upgrade/apply', { version });
  },

  async rollback(version: string): Promise<void> {
    await api.post('/ext/upgrade/rollback', { version });
  },
};
