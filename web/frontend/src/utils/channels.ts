// 通知渠道和通知记录的转换。后端字段是 snake_case（created_at、min_level），
// 以前前端按 createdAt 读取，渠道列表的创建时间显示为"无效时间"

export type ChannelType = 'email' | 'webhook' | 'sms' | 'slack' | 'dingtalk';

export interface Channel {
  id: string;
  name: string;
  type: ChannelType;
  enabled: boolean;
  config: Record<string, unknown>;
  minLevel: string; // 空字符串：不自动通知
  notifyResolved: boolean;
  createdAt: Date;
  updatedAt: Date;
}

type Raw = Record<string, unknown>;

export function normalizeChannel(raw: Raw | null | undefined): Channel {
  const r = raw || {};
  const date = (v: unknown) => new Date(typeof v === 'string' || typeof v === 'number' ? v : 0);
  return {
    id: String(r.id ?? ''),
    name: String(r.name ?? ''),
    type: String(r.type ?? 'webhook') as ChannelType,
    enabled: r.enabled === true,
    config: (r.config && typeof r.config === 'object' ? r.config : {}) as Record<string, unknown>,
    minLevel: String(r.min_level ?? r.minLevel ?? ''),
    notifyResolved: (r.notify_resolved ?? r.notifyResolved) === true,
    createdAt: date(r.created_at ?? r.createdAt),
    updatedAt: date(r.updated_at ?? r.updatedAt),
  };
}

export interface ChannelFormValues {
  name: string;
  type: string;
  enabled: boolean;
  minLevel?: string;
  notifyResolved?: boolean;
  config: string; // JSON 文本
}

export interface ChannelRequest {
  name: string;
  type: string;
  enabled: boolean;
  config: Record<string, unknown>;
  min_level: string;
  notify_resolved: boolean;
}

/** 表单值转换为请求体；配置 JSON 无效时抛出错误 */
export function channelRequest(v: ChannelFormValues): ChannelRequest {
  let config: unknown;
  try {
    config = v.config?.trim() ? JSON.parse(v.config) : {};
  } catch {
    throw new Error('渠道配置不是有效的 JSON');
  }
  if (!config || typeof config !== 'object' || Array.isArray(config)) {
    throw new Error('渠道配置必须是 JSON 对象');
  }
  return {
    name: v.name.trim(),
    type: v.type,
    enabled: v.enabled,
    config: config as Record<string, unknown>,
    min_level: v.minLevel || '',
    notify_resolved: v.notifyResolved === true,
  };
}

/** 各类型渠道的配置示例（填入表单的配置框） */
export function channelConfigTemplate(type: string): string {
  const t: Record<string, unknown> = {
    email: { smtp_host: 'smtp.example.com', smtp_port: 465, username: 'alert@example.com', password: '', from: 'alert@example.com', to: ['ops@example.com'] },
    webhook: { url: 'https://example.com/hooks/iot', method: 'POST', headers: { Authorization: 'Bearer <token>' } },
    sms: { service_url: 'https://sms-gateway.example.com/send', api_key: '', api_secret: '', phone_numbers: ['13800000000'] },
    slack: { webhook_url: 'https://hooks.slack.com/services/...' },
    dingtalk: { webhook_url: 'https://oapi.dingtalk.com/robot/send?access_token=...' },
  };
  return JSON.stringify(t[type] ?? {}, null, 2);
}

export const LEVEL_LABELS: Record<string, string> = { info: '信息', warning: '警告', error: '错误', critical: '严重' };

/** 自动通知级别的显示文本 */
export function minLevelText(level: string): string {
  if (!level) return '不自动通知';
  return `${LEVEL_LABELS[level] ?? level} 及以上`;
}

export interface NotificationRecord {
  channelId: string;
  channelName: string;
  event: string;
  success: boolean;
  error: string;
  sentAt: Date;
}

/** 告警 data.notifications 中的投递记录 */
export function notificationRecords(data: Record<string, unknown> | null | undefined): NotificationRecord[] {
  const list = data?.notifications;
  if (!Array.isArray(list)) return [];
  return list.map((x) => {
    const r = (x || {}) as Raw;
    return {
      channelId: String(r.channel_id ?? ''),
      channelName: String(r.channel_name ?? r.channel_id ?? ''),
      event: String(r.event ?? ''),
      success: r.success === true,
      error: String(r.error ?? ''),
      sentAt: new Date(String(r.sent_at ?? 0)),
    };
  });
}
