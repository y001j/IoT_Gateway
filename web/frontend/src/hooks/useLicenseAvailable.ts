import { useEffect, useState } from 'react';
import { licenseService } from '../services/licenseService';

/** 商业版才有授权接口；只有管理员需要看到授权页。开源版（404）或请求失败时返回 false */
export function useLicenseAvailable(isAdmin: boolean): boolean {
  const [available, setAvailable] = useState(false);
  useEffect(() => {
    if (!isAdmin) {
      setAvailable(false);
      return;
    }
    const controller = new AbortController();
    licenseService.status(controller.signal).then(
      (status) => setAvailable(status !== null),
      () => setAvailable(false),
    );
    return () => controller.abort();
  }, [isAdmin]);
  return available;
}
