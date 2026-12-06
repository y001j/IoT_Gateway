import api from './api';
import { asHttpError } from '../utils/errors';
import { normalizeLicenseResult, normalizeLicenseStatus, type LicenseResult, type LicenseStatus } from '../utils/license';

// 授权接口只在商业版存在：开源版返回 404，此时 status() 返回 null，页面和菜单据此隐藏
export const licenseService = {
  async status(signal?: AbortSignal): Promise<LicenseStatus | null> {
    try {
      const res = await api.get<{ data: unknown }>('/ext/license', { signal });
      return normalizeLicenseStatus(res.data?.data);
    } catch (caught) {
      if (asHttpError(caught).response?.status === 404) return null;
      throw caught;
    }
  },

  async importLicense(token: string): Promise<LicenseResult> {
    const res = await api.post<{ data: unknown }>('/ext/license', { license: token });
    return normalizeLicenseResult(res.data?.data);
  },

  async remove(): Promise<LicenseResult> {
    const res = await api.delete<{ data: unknown }>('/ext/license');
    return normalizeLicenseResult(res.data?.data);
  },
};
