import React, { useCallback, useEffect, useRef, useState } from 'react';
import { formatValue } from '../../utils/format';
import { formatPointValue } from '../../utils/history';
import { Alert, Button, Card, Col, Empty, Row, Space, Statistic, Table, Tag, Tooltip, Typography } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import ReactECharts from 'echarts-for-react';
import { monitoringService } from '../../services/monitoringService';
import type { DataFlowMetrics } from '../../types/monitoring';
import { appendFlowTotal, flowSummary, rateByDevice, seriesKey, type FlowTotal } from '../../utils/dataFlow';
import { asHttpError } from '../../utils/errors';

const { Text } = Typography;

interface DataFlowChartProps {
  height?: number;
  refreshInterval?: number;
}

const MAX_SAMPLES = 100;
/** 速率按最近 1 分钟计算 */
const WINDOW = '1m';

const lineOption = (title: string, unit: string, color: string, data: [number, number | null][]) => ({
  title: { text: title, left: 'center', textStyle: { fontSize: 14 } },
  tooltip: { trigger: 'axis', valueFormatter: (v: unknown) => formatPointValue(v) },
  grid: { left: 60, right: 20, top: 50, bottom: 30 },
  xAxis: { type: 'time' },
  yAxis: { type: 'value', name: unit },
  series: [{ name: title, type: 'line', smooth: true, showSymbol: false, areaStyle: { opacity: 0.3 }, itemStyle: { color }, data }],
});

/** 数据流监控：全部是页面打开后实际采到的数据 */
const DataFlowChart: React.FC<DataFlowChartProps> = ({ height = 400, refreshInterval = 3000 }) => {
  const [metrics, setMetrics] = useState<DataFlowMetrics[]>([]);
  const [totalSeries, setTotalSeries] = useState(0);
  const [history, setHistory] = useState<FlowTotal[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const pending = useRef(false);

  const load = useCallback(async () => {
    if (pending.current) return;
    pending.current = true;
    try {
      const data = await monitoringService.getDataFlowMetrics({ time_range: WINDOW, limit: 1000 });
      const list = data.metrics ?? [];
      setMetrics(list);
      setTotalSeries(data.total_series ?? list.length);
      setHistory((prev) => appendFlowTotal(prev, list, MAX_SAMPLES));
      setError(null);
    } catch (caught) {
      setError(asHttpError(caught).message || '获取数据流指标失败');
    } finally {
      pending.current = false;
    }
  }, []);

  useEffect(() => {
    load();
    const timer = setInterval(load, refreshInterval);
    return () => clearInterval(timer);
  }, [load, refreshInterval]);

  const refresh = async () => {
    setLoading(true);
    await load();
    setLoading(false);
  };

  const summary = flowSummary(metrics);
  const devices = rateByDevice(metrics);

  const columns = [
    { title: '来源类型', dataIndex: 'adapter_name', key: 'adapter_name', render: (v: string) => v || '-' },
    { title: '设备ID', dataIndex: 'device_id', key: 'device_id', render: (v: string) => <Tag color="blue">{v}</Tag> },
    { title: '数据键', dataIndex: 'key', key: 'key', render: (v: string) => <Text code>{v}</Text> },
    { title: '点/秒', dataIndex: 'data_points_per_sec', key: 'rate', render: (v: number) => v.toFixed(2) },
    { title: '字节/秒', dataIndex: 'bytes_per_sec', key: 'bytes', render: (v: number) => monitoringService.formatBytes(Math.round(v)) },
    { title: '采集延迟', dataIndex: 'latency_ms', key: 'latency', render: (v: number) => (v > 0 ? monitoringService.formatLatency(v) : '-') },
    {
      title: '最新值',
      dataIndex: 'last_value',
      key: 'last_value',
      render: (value: unknown, record: DataFlowMetrics) => {
        // 0 和 false 是有效的值
        if (value === null || value === undefined) return <Text type="secondary">-</Text>;
        const text = formatValue(value, record.key);
        return (
          <Tooltip title={`时间: ${new Date(record.last_timestamp).toLocaleString()}`}>
            <Text code style={{ fontSize: 12 }}>{text.length > 60 ? `${text.slice(0, 60)}…` : text}</Text>
          </Tooltip>
        );
      },
    },
  ];

  return (
    <div>
      <Card size="small" style={{ marginBottom: 16 }}>
        <Space>
          <Button icon={<ReloadOutlined />} onClick={refresh} loading={loading}>刷新</Button>
          <Text type="secondary">速率按最近 1 分钟计算；曲线从打开页面起记录，每 {refreshInterval / 1000} 秒一个点</Text>
        </Space>
      </Card>

      {error && <Alert message="数据加载失败" description={error} type="error" showIcon style={{ marginBottom: 16 }} />}

      {totalSeries > metrics.length && (
        <Alert type="info" showIcon message={`共 ${totalSeries} 条序列，以下统计和图表基于速率最高的 ${metrics.length} 条`}
          style={{ marginBottom: 16 }} />
      )}

      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        <Col xs={12} sm={6}>
          <Card size="small"><Statistic title="总速率" value={summary.totalRate} precision={1} suffix="点/秒" /></Card>
        </Col>
        <Col xs={12} sm={6}>
          <Card size="small"><Statistic title="平均采集延迟" value={summary.avgLatencyMs > 0 ? summary.avgLatencyMs : '—'} precision={1} suffix={summary.avgLatencyMs > 0 ? 'ms' : undefined} /></Card>
        </Col>
        <Col xs={12} sm={6}>
          <Card size="small"><Statistic title="设备数" value={summary.devices} /></Card>
        </Col>
        <Col xs={12} sm={6}>
          <Card size="small"><Statistic title="窗口内序列" value={summary.totalSeries} /></Card>
        </Col>
      </Row>

      {history.length === 0 ? (
        !error && <Card><Empty description="等待数据流采样" /></Card>
      ) : (
        <>
          <Row gutter={[16, 16]}>
            <Col xs={24} lg={12}>
              <Card size="small">
                <ReactECharts style={{ height: height / 2 }} notMerge
                  option={lineOption('数据吞吐量', '点/秒', '#0066FF', history.map((p) => [p.timestamp, Math.round(p.rate * 100) / 100]))} />
              </Card>
            </Col>
            <Col xs={24} lg={12}>
              <Card size="small">
                <ReactECharts style={{ height: height / 2 }} notMerge
                  option={lineOption('平均采集延迟', '毫秒', '#52c41a', history.map((p) => [p.timestamp, p.latencyMs === null ? null : Math.round(p.latencyMs * 100) / 100]))} />
              </Card>
            </Col>
            <Col span={24}>
              <Card size="small">
                <ReactECharts style={{ height: height / 1.5 }} notMerge option={{
                  title: { text: '各设备速率（点/秒）', left: 'center', textStyle: { fontSize: 14 } },
                  tooltip: { trigger: 'item', formatter: '{b}: {c} 点/秒 ({d}%)' },
                  legend: { type: 'scroll', bottom: 0 },
                  series: [{ type: 'pie', radius: ['40%', '65%'], center: ['50%', '47%'], label: { show: false }, data: devices }],
                }} />
              </Card>
            </Col>
          </Row>
          <Card title="数据流详情" size="small" style={{ marginTop: 16 }}>
            <Table
              columns={columns}
              dataSource={metrics}
              rowKey={(r) => seriesKey(r.device_id, r.key)}
              pagination={{ pageSize: 10 }}
              scroll={{ x: 900 }}
            />
          </Card>
        </>
      )}
    </div>
  );
};

export default DataFlowChart;
