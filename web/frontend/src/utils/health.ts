// 健康状态的显示文字和颜色（网关组件、插件实例、诊断检查项共用）

const HEALTH: Record<string, { text: string; color: string }> = {
  healthy: { text: '健康', color: 'success' },
  degraded: { text: '降级', color: 'warning' },
  unhealthy: { text: '异常', color: 'error' },
  stopped: { text: '已停止', color: 'default' },
  unknown: { text: '未知', color: 'default' },
  pass: { text: '通过', color: 'success' },
  warn: { text: '注意', color: 'warning' },
  fail: { text: '未通过', color: 'error' },
  running: { text: '运行中', color: 'success' },
  disabled: { text: '未启用', color: 'default' },
};

const COMPONENTS: Record<string, string> = {
  nats: 'NATS',
  mqtt: '内嵌 MQTT',
  runtime: '运行时',
  plugins: '插件',
  sinks: '连接器队列',
  storage: '本地暂存',
  rule_engine: '规则引擎',
};

export const healthText = (status: string) => HEALTH[status]?.text ?? (status || '未知');
export const healthColor = (status: string) => HEALTH[status]?.color ?? 'default';
export const componentName = (name: string) => COMPONENTS[name] ?? name;
