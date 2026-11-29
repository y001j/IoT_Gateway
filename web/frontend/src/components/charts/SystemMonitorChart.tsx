import React, { useMemo, useState, useEffect, useCallback } from 'react';
import { Row, Col, Card, Statistic, Progress } from 'antd';
import { RealTimeChart, ChartSeries } from './RealTimeChart';
import { useRealTimeData } from '../../hooks/useRealTimeData';
import { lightweightMetricsService, type LightweightMetrics } from '../../services/lightweightMetricsService';
import { formatUpdatedAt, resourceUsage, percentFormat } from '../../utils/systemMetrics';

/** 历史曲线的数据点 */
interface MetricsHistoryPoint {
  timestamp: Date;
  cpu: number;
  memory: number;
  disk: number;
}

export interface SystemMonitorChartProps {
  height?: number;
  showDetailedCharts?: boolean;
}

const HISTORY_SIZE = 50;
const REFRESH_MS = 10000;

const formatBytes = (bytes: number) => {
  if (!bytes || bytes <= 0) return '0 B';
  const k = 1024;
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.min(sizes.length - 1, Math.floor(Math.log(bytes) / Math.log(k)));
  return Math.round((bytes / Math.pow(k, i)) * 100) / 100 + ' ' + sizes[i];
};

/**
 * 系统监控：数据全部来自网关的 /metrics（整机 CPU、内存、磁盘，网络不含回环接口）。
 * 以前同时请求 /metrics 和 /api/v1/system/metrics 再拼接，磁盘容量写死为 0，
 * "最后更新"显示的是页面渲染时间
 */
export const SystemMonitorChart: React.FC<SystemMonitorChartProps> = ({
  height = 300,
  showDetailedCharts = true,
}) => {
  const { isConnected } = useRealTimeData();
  const [metricsData, setMetricsData] = useState<LightweightMetrics | null>(null);
  const [history, setHistory] = useState<MetricsHistoryPoint[]>([]);
  const [error, setError] = useState<string | null>(null);

  const fetchMetrics = useCallback(async () => {
    try {
      const metrics = await lightweightMetricsService.getLightweightMetrics();
      setMetricsData(metrics);
      setError(null);
      const usage = resourceUsage(metrics.system);
      if (usage) {
        const ts = new Date(metrics.last_updated);
        const point = { timestamp: isNaN(ts.getTime()) ? new Date() : ts, cpu: usage.cpu, memory: usage.memory, disk: usage.disk };
        setHistory((prev) => {
          // 后端指标按固定间隔更新，同一时间戳不重复记录
          if (prev.length > 0 && prev[prev.length - 1].timestamp.getTime() === point.timestamp.getTime()) return prev;
          return [...prev, point].slice(-HISTORY_SIZE);
        });
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : '获取指标失败');
    }
  }, []);

  useEffect(() => {
    fetchMetrics();
    const interval = setInterval(fetchMetrics, REFRESH_MS);
    return () => clearInterval(interval);
  }, [fetchMetrics]);

  const usage = useMemo(() => resourceUsage(metricsData?.system), [metricsData]);
  const sys = metricsData?.system;
  const heapPercent = sys && sys.heap_size_bytes > 0 ? (sys.heap_in_use_bytes / sys.heap_size_bytes) * 100 : 0;

  const series = useCallback((name: string, field: 'cpu' | 'memory' | 'disk', color: string, type: 'area' | 'line'): ChartSeries => ({
    name,
    data: history.map((h) => ({ timestamp: h.timestamp, value: h[field] })),
    color,
    type,
  }), [history]);

  const combinedChartSeries = useMemo(() => [
    series('CPU', 'cpu', '#1890ff', 'line'),
    series('内存', 'memory', '#52c41a', 'line'),
    series('磁盘', 'disk', '#faad14', 'line'),
  ], [series]);
  const cpuChartSeries = useMemo(() => [series('CPU 使用率', 'cpu', '#1890ff', 'area')], [series]);
  const memoryChartSeries = useMemo(() => [series('内存使用率', 'memory', '#52c41a', 'area')], [series]);
  const diskChartSeries = useMemo(() => [series('磁盘使用率', 'disk', '#faad14', 'area')], [series]);

  const status = metricsData?.gateway?.status || '--';
  const loading = !metricsData && !error;

  return (
    <div>
      {/* 系统状态概览 */}
      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        <Col xs={24} sm={8}>
          <Card size="small">
            <Statistic
              title="实时推送"
              value={isConnected ? '已连接' : '未连接'}
              valueStyle={{ color: isConnected ? '#52c41a' : '#f5222d', fontSize: '16px' }}
            />
          </Card>
        </Col>
        <Col xs={24} sm={8}>
          <Card size="small">
            <Statistic
              title="最后更新"
              value={error ? '获取失败' : formatUpdatedAt(metricsData?.last_updated)}
              valueStyle={{ fontSize: '16px', color: error ? '#f5222d' : undefined }}
            />
          </Card>
        </Col>
        <Col xs={24} sm={8}>
          <Card size="small">
            <Statistic
              title="网关状态"
              value={status}
              valueStyle={{ color: status === 'running' ? '#52c41a' : '#faad14', fontSize: '16px' }}
            />
          </Card>
        </Col>
      </Row>

      {/* 当前系统指标 */}
      {usage && (
        <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
          <Col xs={24} md={8}>
            <Card title="CPU 使用率（整机）" size="small">
              <Progress
                type="circle"
                percent={Math.round(usage.cpu)}
                status={usage.cpu > 80 ? 'exception' : 'active'}
                format={percentFormat}
                strokeColor={usage.cpu > 80 ? '#ff4d4f' : '#1890ff'}
                size={80}
              />
            </Card>
          </Col>
          <Col xs={24} md={8}>
            <Card title="内存使用率（整机）" size="small">
              <Progress
                type="circle"
                percent={Math.round(usage.memory)}
                status={usage.memory > 85 ? 'exception' : 'active'}
                format={percentFormat}
                strokeColor={usage.memory > 85 ? '#ff4d4f' : '#52c41a'}
                size={80}
              />
              <div style={{ textAlign: 'center', marginTop: 8, fontSize: '12px', color: '#666' }}>
                {usage.memoryTotal > 0 ? `${formatBytes(usage.memoryUsed)} / ${formatBytes(usage.memoryTotal)}` : '容量未知'}
              </div>
            </Card>
          </Col>
          <Col xs={24} md={8}>
            <Card title="磁盘使用率（数据目录）" size="small">
              <Progress
                type="circle"
                percent={Math.round(usage.disk)}
                status={usage.disk > 90 ? 'exception' : 'active'}
                format={percentFormat}
                strokeColor={usage.disk > 90 ? '#ff4d4f' : '#faad14'}
                size={80}
              />
              <div style={{ textAlign: 'center', marginTop: 8, fontSize: '12px', color: '#666' }}>
                {usage.diskTotal > 0 ? `${formatBytes(usage.diskUsed)} / ${formatBytes(usage.diskTotal)}` : '容量未知'}
              </div>
            </Card>
          </Col>
        </Row>
      )}

      {/* 实时图表 */}
      {showDetailedCharts && (
        <Row gutter={[16, 16]}>
          <Col xs={24}>
            <RealTimeChart title="系统资源使用趋势" series={combinedChartSeries} height={height}
              yAxisLabel="使用率 (%)" maxDataPoints={HISTORY_SIZE} loading={loading} />
          </Col>
          <Col xs={24} lg={8}>
            <RealTimeChart title="CPU 使用率" series={cpuChartSeries} height={height - 50}
              yAxisLabel="使用率 (%)" maxDataPoints={30} loading={loading} />
          </Col>
          <Col xs={24} lg={8}>
            <RealTimeChart title="内存使用率" series={memoryChartSeries} height={height - 50}
              yAxisLabel="使用率 (%)" maxDataPoints={30} loading={loading} />
          </Col>
          <Col xs={24} lg={8}>
            <RealTimeChart title="磁盘使用率" series={diskChartSeries} height={height - 50}
              yAxisLabel="使用率 (%)" maxDataPoints={30} loading={loading} />
          </Col>
        </Row>
      )}

      {/* 网关进程与网络 */}
      {sys && usage && (
        <Row gutter={[16, 16]} style={{ marginTop: 16 }}>
          <Col xs={24} md={8}>
            <Card title="Go 堆内存" size="small"
              extra={<span style={{ fontSize: 12, color: '#999' }}>在用 / 已向系统申请</span>}>
              <Progress
                type="circle"
                percent={Math.round(heapPercent)}
                strokeColor="#722ed1"
                size={80}
              />
              <div style={{ textAlign: 'center', marginTop: 8, fontSize: '12px', color: '#666' }}>
                {formatBytes(sys.heap_in_use_bytes)} / {formatBytes(sys.heap_size_bytes)}
              </div>
            </Card>
          </Col>
          <Col xs={24} md={16}>
            <Card title="网络（不含本机回环）与网关进程" size="small">
              <Row gutter={[16, 16]}>
                <Col xs={12} lg={4}>
                  <Statistic title="接收（累计）" value={formatBytes(usage.netIn)} valueStyle={{ fontSize: '12px' }} />
                </Col>
                <Col xs={12} lg={4}>
                  <Statistic title="发送（累计）" value={formatBytes(usage.netOut)} valueStyle={{ fontSize: '12px' }} />
                </Col>
                <Col xs={12} lg={4}>
                  <Statistic title="接收速率" value={`${formatBytes(usage.netInRate)}/s`} valueStyle={{ fontSize: '12px', color: '#1890ff' }} />
                </Col>
                <Col xs={12} lg={4}>
                  <Statistic title="发送速率" value={`${formatBytes(usage.netOutRate)}/s`} valueStyle={{ fontSize: '12px', color: '#1890ff' }} />
                </Col>
                <Col xs={12} lg={4}>
                  <Statistic title="Goroutines" value={sys.goroutine_count || 0} valueStyle={{ fontSize: '14px' }} />
                </Col>
                <Col xs={12} lg={4}>
                  <Statistic title="最近 GC 暂停" value={`${(sys.gc_pause_ms || 0).toFixed(2)}ms`}
                    valueStyle={{ fontSize: '14px', color: sys.gc_pause_ms > 10 ? '#faad14' : undefined }} />
                </Col>
              </Row>
              <div style={{ marginTop: 8, fontSize: 12, color: '#999' }}>累计流量是开机以来各网卡的计数</div>
            </Card>
          </Col>
        </Row>
      )}

      {/* 版本信息 */}
      {sys && (
        <Row gutter={[16, 16]} style={{ marginTop: 16 }}>
          <Col xs={24} sm={12} lg={6}>
            <Card size="small"><Statistic title="网关版本" value={sys.version || '--'} valueStyle={{ fontSize: '14px' }} /></Card>
          </Col>
          <Col xs={24} sm={12} lg={6}>
            <Card size="small"><Statistic title="Go 版本" value={sys.go_version || '--'} valueStyle={{ fontSize: '14px' }} /></Card>
          </Col>
          <Col xs={24} sm={12} lg={6}>
            <Card size="small"><Statistic title="堆内存（在用）" value={formatBytes(sys.heap_in_use_bytes)} valueStyle={{ fontSize: '14px' }} /></Card>
          </Col>
          <Col xs={24} sm={12} lg={6}>
            <Card size="small">
              <Statistic title="运行时间" value={lightweightMetricsService.formatUptime(sys.uptime_seconds)} valueStyle={{ fontSize: '14px' }} />
            </Card>
          </Col>
        </Row>
      )}
    </div>
  );
};
