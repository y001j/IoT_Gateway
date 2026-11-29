import api from './api';
import type {
  AdapterStatusResponse,
  DataFlowMetricsResponse,
  AdapterDiagnosticsResponse,
  AdapterDiagnostics,
} from '../types/monitoring';
import type { BaseResponse } from '../types/common';

class MonitoringService {
  private baseUrl = '/monitoring';

  /**
   * 适配器和连接器实例的状态（健康状态和指标来自插件实例本身）。
   * 以前用插件列表接口拼装：健康状态按"运行/停止"推测，运行时间直接请求 8080 端口（跨域被拦截）
   */
  async getStatus(): Promise<AdapterStatusResponse['data']> {
    const response = await api.get<AdapterStatusResponse>(`${this.baseUrl}/adapters/status`);
    return response.data.data;
  }

  /**
   * 获取数据流指标
   */
  async getDataFlowMetrics(params?: {
    time_range?: string;
    limit?: number;
  }): Promise<DataFlowMetricsResponse['data']> {
    const searchParams = new URLSearchParams();
    if (params?.time_range) {
      searchParams.append('time_range', params.time_range);
    }
    if (params?.limit) {
      searchParams.append('limit', params.limit.toString());
    }

    const url = `${this.baseUrl}/adapters/data-flow${searchParams.toString() ? `?${searchParams.toString()}` : ''}`;
    const response = await api.get<DataFlowMetricsResponse>(url);
    return response.data.data;
  }

  /**
   * 获取适配器诊断信息
   */
  async getAdapterDiagnostics(adapterName: string): Promise<AdapterDiagnostics> {
    const response = await api.get<AdapterDiagnosticsResponse>(
      `${this.baseUrl}/adapters/${encodeURIComponent(adapterName)}/diagnostics`
    );
    return response.data.data;
  }

  /**
   * 重启适配器
   */
  async restartAdapter(adapterName: string): Promise<void> {
    await api.post<BaseResponse>(
      `${this.baseUrl}/adapters/${encodeURIComponent(adapterName)}/restart`
    );
  }

  /**
   * 格式化运行时间
   */
  formatUptime(seconds: number): string {
    if (seconds < 60) {
      return `${Math.floor(seconds)}秒`;
    } else if (seconds < 3600) {
      const minutes = Math.floor(seconds / 60);
      return `${minutes}分钟`;
    } else if (seconds < 86400) {
      const hours = Math.floor(seconds / 3600);
      const minutes = Math.floor((seconds % 3600) / 60);
      return `${hours}小时${minutes}分钟`;
    } else {
      const days = Math.floor(seconds / 86400);
      const hours = Math.floor((seconds % 86400) / 3600);
      return `${days}天${hours}小时`;
    }
  }

  /**
   * 格式化数据大小
   */
  formatBytes(bytes: number): string {
    if (bytes === 0) return '0 B';

    const k = 1024;
    const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.floor(Math.log(bytes) / Math.log(k));

    return `${parseFloat((bytes / Math.pow(k, i)).toFixed(1))} ${sizes[i]}`;
  }

  /**
   * 格式化数字显示
   */
  formatNumber(num: number, decimals: number = 1): string {
    if (num >= 1000000) {
      return `${(num / 1000000).toFixed(decimals)}M`;
    } else if (num >= 1000) {
      return `${(num / 1000).toFixed(decimals)}K`;
    } else {
      return num.toFixed(decimals);
    }
  }

  /**
   * 格式化延迟时间
   */
  formatLatency(ms: number): string {
    if (ms < 1) {
      return `${(ms * 1000).toFixed(0)}μs`;
    } else if (ms < 1000) {
      return `${ms.toFixed(1)}ms`;
    } else {
      return `${(ms / 1000).toFixed(2)}s`;
    }
  }

  /**
   * 获取状态颜色
   */
  getStatusColor(status: string): 'success' | 'default' | 'error' | 'processing' | 'warning' {
    switch (status) {
      case 'running':
        return 'success';
      case 'stopped':
        return 'default';
      case 'error':
        return 'error';
      default:
        return 'default';
    }
  }

  /**
   * 获取状态文本
   */
  getStatusText(status: string): string {
    switch (status) {
      case 'running':
        return '运行中';
      case 'stopped':
        return '已停止';
      case 'error':
        return '错误';
      default:
        return '未知';
    }
  }

  /**
   * 获取适配器图标
   */
  getAdapterIcon(type: string): string {
    switch (type.toLowerCase()) {
      case 'modbus':
        return '🔌';
      case 'mqtt':
        return '📡';
      case 'http':
        return '🌐';
      default:
        return '📱';
    }
  }

  /**
   * 获取连接器图标
   */
  getSinkIcon(type: string): string {
    switch (type.toLowerCase()) {
      case 'mqtt':
        return '📡';
      case 'influxdb':
        return '📊';
      case 'redis':
        return '🔄';
      case 'console':
        return '💻';
      case 'websocket':
        return '🔗';
      case 'jetstream':
        return '🚀';
      default:
        return '📤';
    }
  }
}

export const monitoringService = new MonitoringService();