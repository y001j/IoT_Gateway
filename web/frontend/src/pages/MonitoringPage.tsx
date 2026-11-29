import { PageHeader } from '../components/layout/PageHeader';
import React, { useCallback, useEffect, useState } from 'react';
import {
  Alert, Badge, Button, Card, Col, Divider, Modal, Progress, Row, Space, Spin, Statistic, Table, Tabs, Tag, Tooltip, Typography, message,
} from 'antd';
import {
  ApiOutlined, BugOutlined, CheckCircleOutlined, CloseCircleOutlined, DatabaseOutlined, LineChartOutlined,
  MonitorOutlined, ReloadOutlined, RestOutlined, ThunderboltOutlined, WarningOutlined,
} from '@ant-design/icons';
import { monitoringService } from '../services/monitoringService';
import { systemService } from '../services/systemService';
import { useAuthStore } from '../store/authStore';
import DataFlowChart from '../components/charts/DataFlowChart';
import RealTimeMetrics from '../components/metrics/RealTimeMetrics';
import SystemMetricsChart from '../components/charts/SystemMetricsChart';
import type { AdapterDiagnostics, AdapterStatus, ConnectionOverview, SinkStatus } from '../types/monitoring';
import type { HealthCheck, SystemStatus } from '../types/system';
import { asHttpError } from '../utils/errors';
import { formatUptime } from '../utils/format';
import { componentName, healthColor, healthText } from '../utils/health';

const { Text } = Typography;

const REFRESH_MS = 10000;

const renderHealth = (health: string, record: { health_message: string }) => (
  <Tooltip title={record.health_message}>
    <Tag color={healthColor(health)}>{healthText(health)}</Tag>
  </Tooltip>
);

const getSystemHealthIcon = (health: string) => {
  switch (health) {
    case 'healthy':
      return <CheckCircleOutlined style={{ color: '#52c41a' }} />;
    case 'degraded':
      return <WarningOutlined style={{ color: '#faad14' }} />;
    case 'unhealthy':
      return <CloseCircleOutlined style={{ color: '#f5222d' }} />;
    default:
      return <MonitorOutlined style={{ color: '#d9d9d9' }} />;
  }
};

const MonitoringPage: React.FC = () => {
  const [loading, setLoading] = useState(true);
  const [adapters, setAdapters] = useState<AdapterStatus[]>([]);
  const [sinks, setSinks] = useState<SinkStatus[]>([]);
  const [overview, setOverview] = useState<ConnectionOverview | null>(null);
  const [selectedAdapter, setSelectedAdapter] = useState<string | null>(null);
  const [diagnostics, setDiagnostics] = useState<AdapterDiagnostics | null>(null);
  const [diagnosticsVisible, setDiagnosticsVisible] = useState(false);
  const [activeTab, setActiveTab] = useState('overview');
  const [systemStatus, setSystemStatus] = useState<SystemStatus | null>(null);
  const [systemHealth, setSystemHealth] = useState<HealthCheck | null>(null);
  const [statusError, setStatusError] = useState<string | null>(null);
  const { isAuthenticated, isInitialized, user } = useAuthStore();

  const loadData = useCallback(async () => {
    const [status, system, health] = await Promise.allSettled([
      monitoringService.getStatus(),
      systemService.getStatus(),
      systemService.getHealth(),
    ]);
    if (status.status === 'fulfilled') {
      setAdapters(status.value.adapters ?? []);
      setSinks(status.value.sinks ?? []);
      setOverview(status.value.overview);
      setStatusError(null);
    } else {
      setStatusError(asHttpError(status.reason).message);
    }
    setSystemStatus(system.status === 'fulfilled' ? system.value : null);
    setSystemHealth(health.status === 'fulfilled' ? health.value : null);
    setLoading(false);
  }, []);

  // 认证完成后加载，并定时刷新
  useEffect(() => {
    if (!isInitialized || !isAuthenticated) return;
    loadData();
    const timer = setInterval(() => loadData(), REFRESH_MS);
    return () => clearInterval(timer);
  }, [isInitialized, isAuthenticated, loadData]);

  const refreshData = async () => {
    setLoading(true);
    await loadData();
  };

  const restartAdapter = (adapterName: string) => {
    Modal.confirm({
      title: '确认重启',
      content: `确定要重启适配器 "${adapterName}" 吗？`,
      onOk: async () => {
        try {
          await monitoringService.restartAdapter(adapterName);
          message.success('已重启');
          await loadData();
        } catch (caught) {
          message.error('重启失败: ' + asHttpError(caught).message);
        }
      },
    });
  };

  const viewDiagnostics = async (adapterName: string) => {
    try {
      const result = await monitoringService.getAdapterDiagnostics(adapterName);
      setSelectedAdapter(adapterName);
      setDiagnostics(result);
      setDiagnosticsVisible(true);
    } catch (caught) {
      message.error('获取诊断信息失败: ' + asHttpError(caught).message);
    }
  };

  // 适配器表格列定义
  const adapterColumns = [
    {
      title: '名称',
      dataIndex: 'name',
      key: 'name',
      render: (name: string, record: AdapterStatus) => (
        <Space>
          <span style={{ fontSize: '16px' }}>
            {monitoringService.getAdapterIcon(record.type)}
          </span>
          <Text strong>{name}</Text>
        </Space>
      ),
    },
    {
      title: '类型',
      dataIndex: 'type',
      key: 'type',
      render: (type: string) => <Tag>{type}</Tag>,
    },
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      render: (status: string) => (
        <Badge
          status={monitoringService.getStatusColor(status)}
          text={monitoringService.getStatusText(status)}
        />
      ),
    },
    {
      title: '健康状态',
      dataIndex: 'health',
      key: 'health',
      render: (health: string, record: AdapterStatus) => renderHealth(health, record),
    },
    {
      title: '运行时间',
      dataIndex: 'connection_uptime',
      key: 'connection_uptime',
      render: (uptime: number, record: AdapterStatus | SinkStatus) =>
        record.start_time ? monitoringService.formatUptime(uptime) : '—',
    },
    {
      title: '数据点',
      dataIndex: 'data_points_count',
      key: 'data_points_count',
      render: (count: number) => monitoringService.formatNumber(count, count >= 1000 ? 1 : 0),
    },
    {
      title: '错误数',
      dataIndex: 'errors_count',
      key: 'errors_count',
      render: (count: number, record: AdapterStatus) => (
        <Tooltip title={record.last_error}>
          <Text type={count > 0 ? 'danger' : 'secondary'}>{count}</Text>
        </Tooltip>
      ),
    },
    {
      title: '响应时间',
      dataIndex: 'response_time_ms',
      key: 'response_time_ms',
      render: (time: number) => (time > 0 ? monitoringService.formatLatency(time) : '-'),
    },
    {
      title: '操作',
      key: 'actions',
      render: (_: unknown, record: AdapterStatus) => (
        <Space size="small">
          <Tooltip title="诊断">
            <Button
              size="small"
              icon={<BugOutlined />}
              onClick={() => viewDiagnostics(record.name)}
            />
          </Tooltip>
          {user?.role === 'admin' && (
            <Tooltip title="重启">
              <Button
                size="small"
                icon={<RestOutlined />}
                onClick={() => restartAdapter(record.name)}
                disabled={record.status === 'stopped'}
                danger
              />
            </Tooltip>
          )}
        </Space>
      ),
    },
  ];

  // 连接器表格列定义
  const sinkColumns = [
    {
      title: '名称',
      dataIndex: 'name',
      key: 'name',
      render: (name: string, record: SinkStatus) => (
        <Space>
          <span style={{ fontSize: '16px' }}>
            {monitoringService.getSinkIcon(record.type)}
          </span>
          <Text strong>{name}</Text>
        </Space>
      ),
    },
    {
      title: '类型',
      dataIndex: 'type',
      key: 'type',
      render: (type: string) => <Tag>{type}</Tag>,
    },
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      render: (status: string) => (
        <Badge
          status={monitoringService.getStatusColor(status)}
          text={monitoringService.getStatusText(status)}
        />
      ),
    },
    {
      title: '健康状态',
      dataIndex: 'health',
      key: 'health',
      render: (health: string, record: SinkStatus) => renderHealth(health, record),
    },
    {
      title: '运行时间',
      dataIndex: 'connection_uptime',
      key: 'connection_uptime',
      render: (uptime: number, record: AdapterStatus | SinkStatus) =>
        record.start_time ? monitoringService.formatUptime(uptime) : '—',
    },
    {
      title: '发布次数',
      dataIndex: 'messages_published',
      key: 'messages_published',
      render: (count: number) => monitoringService.formatNumber(count, count >= 1000 ? 1 : 0),
    },
    {
      title: '错误数',
      dataIndex: 'errors_count',
      key: 'errors_count',
      render: (count: number) => (
        <Text type={count > 0 ? 'danger' : 'secondary'}>{count}</Text>
      ),
    },
    {
      title: '发布调用耗时',
      dataIndex: 'response_time_ms',
      key: 'response_time_ms',
      render: (time: number) => (time > 0 ? monitoringService.formatLatency(time) : '-'),
    },
  ];

  const instanceCard = (title: string, icon: React.ReactNode, total: number, running: number, healthy: number) => (
    <Col xs={24} lg={12}>
      <Card title={title} size="small">
        <Row gutter={16}>
          <Col span={8}><Statistic title="已启用" value={total} prefix={icon} /></Col>
          <Col span={8}><Statistic title="运行中" value={running} valueStyle={{ color: '#1890ff' }} /></Col>
          <Col span={8}><Statistic title="健康" value={healthy} valueStyle={{ color: '#52c41a' }} /></Col>
        </Row>
        <Divider />
        <Progress
          percent={total > 0 ? (healthy / total) * 100 : 0}
          strokeColor="#52c41a"
          format={() => `${healthy}/${total} 健康`}
        />
      </Card>
    </Col>
  );

  const errorTab = (list: { health: string }[]) => {
    const n = list.filter((i) => i.health === 'unhealthy').length;
    return n > 0 ? <Badge count={n} style={{ marginLeft: 8 }} /> : null;
  };

  const tabItems = [
    {
      key: 'overview',
      label: <span><MonitorOutlined />系统概览</span>,
      children: (
        <div>
          {overview && (
            <Row gutter={[24, 24]} style={{ marginBottom: 16 }}>
              <Col xs={24} sm={12}>
                <Card>
                  <Statistic
                    title="插件健康"
                    value={healthText(overview.system_health)}
                    prefix={getSystemHealthIcon(overview.system_health)}
                  />
                </Card>
              </Col>
              <Col xs={24} sm={12}>
                <Card>
                  <Statistic
                    title="运行中实例"
                    value={overview.active_connections}
                    prefix={<ApiOutlined />}
                    suffix={`/ ${overview.total_adapters + overview.total_sinks}`}
                    valueStyle={{ color: '#1890ff' }}
                  />
                </Card>
              </Col>
            </Row>
          )}
          {overview && (
            <Row gutter={[24, 24]} style={{ marginBottom: 16 }}>
              {instanceCard('适配器状态', <DatabaseOutlined />, overview.total_adapters, overview.running_adapters, overview.healthy_adapters)}
              {instanceCard('连接器状态', <ThunderboltOutlined />, overview.total_sinks, overview.running_sinks, overview.healthy_sinks)}
            </Row>
          )}
          <RealTimeMetrics autoRefresh={activeTab === 'overview'} refreshInterval={5000} />
        </div>
      ),
    },
    {
      key: 'adapters',
      label: <span><DatabaseOutlined />适配器监控{errorTab(adapters)}</span>,
      children: (
        <Card>
          <Table columns={adapterColumns} dataSource={adapters} rowKey="name" loading={loading}
            pagination={{ pageSize: 10 }} scroll={{ x: 1200 }} />
        </Card>
      ),
    },
    {
      key: 'sinks',
      label: <span><ThunderboltOutlined />连接器监控{errorTab(sinks)}</span>,
      children: (
        <Card>
          <Table columns={sinkColumns} dataSource={sinks} rowKey="name" loading={loading}
            pagination={{ pageSize: 10 }} scroll={{ x: 1000 }} />
        </Card>
      ),
    },
    {
      key: 'metrics',
      label: <span><LineChartOutlined />系统指标</span>,
      children: (
        <div>
          <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
            <Col xs={24} lg={8}>
              <Card title="系统基本信息" size="small" style={{ height: '100%' }}>
                {systemStatus ? (
                  <div>
                    <p><strong>状态:</strong> <Tag color={healthColor(systemStatus.status)}>{healthText(systemStatus.status)}</Tag></p>
                    <p><strong>版本:</strong> {systemStatus.version}</p>
                    <p><strong>运行时间:</strong> {formatUptime((Date.now() - new Date(systemStatus.start_time).getTime()) / 1000)}</p>
                    <p><strong>启动时间:</strong> {new Date(systemStatus.start_time).toLocaleString()}</p>
                  </div>
                ) : (
                  <Text type="secondary">暂时无法获取</Text>
                )}
              </Card>
            </Col>
            <Col xs={24} lg={16}>
              <Card title="系统健康检查" size="small" style={{ height: '100%' }}>
                {systemHealth ? (
                  <div>
                    <p>
                      <strong>整体状态:</strong> <Tag color={healthColor(systemHealth.status)}>{healthText(systemHealth.status)}</Tag>
                      <Text type="secondary">检查时间: {systemHealth.timestamp ? new Date(systemHealth.timestamp).toLocaleString() : '-'}</Text>
                    </p>
                    {systemHealth.checks?.map((check) => (
                      <p key={check.name}>
                        <Tag color={healthColor(check.status)}>{componentName(check.name)}: {healthText(check.status)}</Tag>
                        <Text type="secondary">{check.message}</Text>
                      </p>
                    ))}
                  </div>
                ) : (
                  <Text type="secondary">暂时无法获取</Text>
                )}
              </Card>
            </Col>
          </Row>
          <SystemMetricsChart height={400} autoRefresh={activeTab === 'metrics'} refreshInterval={5000} />
        </div>
      ),
    },
    {
      key: 'dataflow',
      label: <span><LineChartOutlined />数据流监控</span>,
      // 离开标签页时卸载，停止轮询（后端无人查询 5 分钟后停止统计）
      children: activeTab === 'dataflow' ? <DataFlowChart height={400} refreshInterval={3000} /> : null,
    },
  ];

  if (loading && !overview) {
    return (
      <div style={{ textAlign: 'center', padding: '50px' }}>
        <Spin size="large" tip="加载监控数据中..." />
      </div>
    );
  }

  return (
    <div>
      <PageHeader title="连接监控" description={`适配器和连接器状态每 ${REFRESH_MS / 1000} 秒刷新`}
        actions={<Button icon={<ReloadOutlined />} onClick={refreshData} loading={loading}>刷新数据</Button>} />

      {statusError && (
        <Alert type="warning" showIcon message="插件状态更新失败" description={statusError}
          style={{ marginBottom: 16 }} />
      )}
      <Tabs activeKey={activeTab} onChange={setActiveTab} items={tabItems} size="large" />

      <Modal
        title={`适配器诊断 - ${selectedAdapter}`}
        open={diagnosticsVisible}
        onCancel={() => setDiagnosticsVisible(false)}
        footer={[<Button key="close" onClick={() => setDiagnosticsVisible(false)}>关闭</Button>]}
        width={800}
      >
        {diagnostics ? (
          <div>
            <Card title="检查结果" size="small" style={{ marginBottom: 16 }}>
              {diagnostics.health_checks.map((check) => (
                <p key={check.check_name}>
                  <Tag color={healthColor(check.status)}>{check.check_name}: {healthText(check.status)}</Tag>
                  <Text>{check.message}</Text>
                </p>
              ))}
            </Card>
            {diagnostics.recommendations.length > 0 && (
              <Card title="处理建议" size="small">
                <ul style={{ paddingLeft: 20 }}>
                  {diagnostics.recommendations.map((r) => <li key={r}>{r}</li>)}
                </ul>
              </Card>
            )}
          </div>
        ) : (
          <Spin />
        )}
      </Modal>
    </div>
  );
};

export default MonitoringPage;
