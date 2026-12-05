import type { AlertStats, AlertTrend } from '../types/alert';

/** 后端返回的告警统计（字段为 snake_case；兼容 camelCase） */
export interface ApiAlertStats {
  total?: number;
  active?: number;
  acknowledged?: number;
  resolved?: number;
  by_level?: Record<string, number> | null;
  by_source?: Record<string, number> | null;
  recent_trends?: Array<{ date: string; count: number }> | null;
  byLevel?: Record<string, number> | null;
  bySource?: Record<string, number> | null;
  recentTrends?: Array<{ date: string; count: number }> | null;
}

/** 把后端告警统计转换为前端格式。后端字段是 by_level/by_source，以前直接按 byLevel 读取，级别和来源统计始终为空 */
export function normalizeAlertStats(raw: ApiAlertStats | null | undefined): AlertStats {
  const s = raw || {};
  const trends = s.recent_trends || s.recentTrends || [];
  return {
    total: s.total || 0,
    active: s.active || 0,
    acknowledged: s.acknowledged || 0,
    resolved: s.resolved || 0,
    byLevel: { ...(s.by_level || s.byLevel || {}) },
    bySource: { ...(s.by_source || s.bySource || {}) },
    recentTrends: trends.map((t): AlertTrend => ({ date: new Date(t.date), count: t.count || 0 })),
  };
}

export interface AlertTargetSource {
  device_id?: string;
  key?: string;
  value?: unknown;
  data?: Record<string, unknown>;
}

// 规则引擎告警的设备、数据键和值放在 data 中，顶层字段为空
export function alertTarget(alert: AlertTargetSource): { device_id?: string; key?: string; value?: unknown } {
  const text = (v: unknown) => (typeof v === 'string' && v !== '' ? v : undefined);
  return {
    device_id: text(alert.device_id) ?? text(alert.data?.device_id),
    key: text(alert.key) ?? text(alert.data?.key),
    value: alert.value ?? alert.data?.value,
  };
}
