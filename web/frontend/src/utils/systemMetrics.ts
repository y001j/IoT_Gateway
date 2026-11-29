// 从 /metrics 提取系统资源使用情况。首页"系统资源"和"系统监控"共用，保证两处显示一致

export interface MetricsSystemLike {
  cpu_usage_percent?: number;
  disk_usage_percent?: number;
  system_memory_percent?: number;
  system_memory_used_bytes?: number;
  system_memory_total_bytes?: number;
  disk_used_bytes?: number;
  disk_total_bytes?: number;
  network_in_bytes?: number;
  network_out_bytes?: number;
  network_in_bytes_per_sec?: number;
  network_out_bytes_per_sec?: number;
}

export interface ResourceUsage {
  cpu: number; // %
  memory: number; // 整机内存使用率 %
  memoryUsed: number; // bytes
  memoryTotal: number;
  disk: number;
  diskUsed: number;
  diskTotal: number;
  netIn: number; // 累计字节（不含回环接口）
  netOut: number;
  netInRate: number; // 字节/秒
  netOutRate: number;
}

const num = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : 0);

/**
 * 以前首页用"进程堆内存字节数 / 1GB × 10"当作内存使用率（结果几乎总是 0，再退回别的数据源），
 * 现在统一使用后端采集的整机内存使用率 system_memory_percent。
 */
export function resourceUsage(system: MetricsSystemLike | null | undefined): ResourceUsage | null {
  if (!system) return null;
  let memory = num(system.system_memory_percent);
  const used = num(system.system_memory_used_bytes);
  const total = num(system.system_memory_total_bytes);
  if (memory === 0 && total > 0) memory = (used / total) * 100;
  return {
    cpu: clampPercent(num(system.cpu_usage_percent)),
    memory: clampPercent(memory),
    memoryUsed: used,
    memoryTotal: total,
    disk: clampPercent(num(system.disk_usage_percent)),
    diskUsed: num(system.disk_used_bytes),
    diskTotal: num(system.disk_total_bytes),
    netIn: num(system.network_in_bytes),
    netOut: num(system.network_out_bytes),
    netInRate: Math.max(0, num(system.network_in_bytes_per_sec)),
    netOutRate: Math.max(0, num(system.network_out_bytes_per_sec)),
  };
}

export function clampPercent(v: number): number {
  if (!Number.isFinite(v) || v < 0) return 0;
  return v > 100 ? 100 : v;
}

/**
 * 进度条的文字格式。antd Progress 在 status="exception" 且没有 format 时用 ✕ 图标代替百分比，
 * 使用率超过阈值（例如 CPU > 80%）时数字就看不到了；所有带 exception 状态的使用率进度条都要传它
 */
export const percentFormat = (percent?: number): string => `${Math.round(percent ?? 0)}%`;

/** 进度条颜色阈值：超过 threshold 显示为异常 */
export function usageStatus(percent: number, threshold: number): 'exception' | 'normal' {
  return percent > threshold ? 'exception' : 'normal';
}

/** 数据更新时间的显示（后端 last_updated）；无效时返回 "-" */
export function formatUpdatedAt(v: string | number | Date | null | undefined): string {
  if (v === null || v === undefined || v === '') return '-';
  const d = v instanceof Date ? v : new Date(v);
  if (isNaN(d.getTime()) || d.getFullYear() < 2000) return '-';
  return d.toLocaleTimeString('zh-CN', { hour12: false });
}
