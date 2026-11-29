import { BaseResponse } from './common';

// 适配器状态信息
export interface AdapterStatus {
  name: string;
  type: string;
  status: 'running' | 'stopped' | 'error';
  health: 'healthy' | 'degraded' | 'unhealthy' | 'unknown';
  health_message: string;
  start_time?: string;
  last_data_time?: string;
  connection_uptime: number;
  data_points_count: number;
  errors_count: number;
  last_error: string;
  response_time_ms: number;
}

// 连接器状态信息
export interface SinkStatus {
  name: string;
  type: string;
  status: 'running' | 'stopped' | 'error';
  health: 'healthy' | 'degraded' | 'unhealthy' | 'unknown';
  health_message: string;
  start_time?: string;
  last_publish_time?: string;
  connection_uptime: number;
  messages_published: number;
  errors_count: number;
  last_error: string;
  response_time_ms: number;
}

// 连接概览信息
export interface ConnectionOverview {
  total_adapters: number;
  running_adapters: number;
  healthy_adapters: number;
  total_sinks: number;
  running_sinks: number;
  healthy_sinks: number;
  total_data_points_per_sec: number;
  total_errors_per_sec: number;
  active_connections: number;
  system_health: 'healthy' | 'degraded' | 'unhealthy' | 'stopped' | 'unknown';
  top_adapters_by_traffic: DataFlowMetrics[];
}

// 数据流指标
export interface DataFlowMetrics {
  adapter_name: string;
  device_id: string;
  key: string;
  data_points_per_sec: number;
  bytes_per_sec: number;
  latency_ms: number;
  error_rate: number;
  last_value: unknown; // 实际数据值
  last_timestamp: string; // 时间戳字符串
}

// 适配器诊断信息
export interface AdapterDiagnostics {
  adapter_name: string;
  health_checks: HealthCheckResult[];
  recommendations: string[];
}

// 健康检查结果
export interface HealthCheckResult {
  check_name: string;
  status: 'pass' | 'warn' | 'fail';
  message: string;
  timestamp: string;
}

// API响应类型
export interface AdapterStatusResponse extends BaseResponse {
  data: {
    adapters: AdapterStatus[];
    sinks: SinkStatus[];
    overview: ConnectionOverview;
  };
}

export interface DataFlowMetricsResponse extends BaseResponse {
  data: {
    metrics: DataFlowMetrics[];
    time_range: string;
    granularity: string;
    total_points: number;
    total_series?: number;
  };
}

export interface AdapterDiagnosticsResponse extends BaseResponse {
  data: AdapterDiagnostics;
}
