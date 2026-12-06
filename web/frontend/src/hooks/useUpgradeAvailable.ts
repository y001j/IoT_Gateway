import { useEffect, useState } from 'react';
import { upgradeService } from '../services/upgradeService';

/** 商业版才有升级接口；只有管理员需要看到升级页。开源版（404）或请求失败时返回 false */
export function useUpgradeAvailable(isAdmin: boolean): boolean {
  const [available, setAvailable] = useState(false);
  useEffect(() => {
    if (!isAdmin) {
      setAvailable(false);
      return;
    }
    const controller = new AbortController();
    upgradeService.status(controller.signal).then(
      (status) => setAvailable(status !== null),
      () => setAvailable(false),
    );
    return () => controller.abort();
  }, [isAdmin]);
  return available;
}
