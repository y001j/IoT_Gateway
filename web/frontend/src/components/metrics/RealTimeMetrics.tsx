import React, { useState, useEffect, useCallback } from 'react';
import {
  Card,
  Row,
  Col,
  Statistic,
  Progress,
  Typography,
  Space,
  Button,
  Spin,
  Alert,
  Badge,
  Tag,
} from 'antd';
import {
  ReloadOutlined,
  ClockCircleOutlined,
  HddOutlined,
  ThunderboltOutlined,
  DatabaseOutlined,
  ApiOutlined,
  BugOutlined,
  LineChartOutlined,
  CheckCircleOutlined,
  WarningOutlined,
  CloseCircleOutlined,
  CloudServerOutlined,
} from '@ant-design/icons';
import { lightweightMetricsService, type LightweightMetrics } from '../../services/lightweightMetricsService';

import { asHttpError } from '../../utils/errors';
import { resourceUsage } from '../../utils/systemMetrics';
import { healthColor, healthText } from '../../utils/health';

/** 指标卡片 */
interface MetricCard {
  title: string;
  value: number | string;
  icon?: React.ReactNode;
  color?: string;
  valueRender?: (value: React.ReactNode) => React.ReactNode;
  extra?: React.ReactNode;
  suffix?: string;
  precision?: number;
}
const { Title, Text } = Typography;

interface RealTimeMetricsProps {
  autoRefresh?: boolean;
  refreshInterval?: number;
}

const RealTimeMetrics: React.FC<RealTimeMetricsProps> = ({
  autoRefresh = true,
  refreshInterval = 5000,
}) => {
  const [metrics, setMetrics] = useState<LightweightMetrics | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [lastUpdated, setLastUpdated] = useState<Date | null>(null);
  const [isOnline, setIsOnline] = useState(true);

  const fetchMetrics = useCallback(async () => {
    try {
      setError(null);
      const data = await lightweightMetricsService.getLightweightMetrics();
      setMetrics(data);
      setLastUpdated(new Date());
      setIsOnline(true);
    } catch (caught) {
      const err = asHttpError(caught);
      setError(err.message || '获取指标失败');
      setIsOnline(false);
      console.error('Failed to fetch metrics:', err);
    } finally {
      setLoading(false);
    }
  }, []);

  const handleRefresh = () => {
    setLoading(true);
    fetchMetrics();
  };

  useEffect(() => {
    fetchMetrics();
  }, [fetchMetrics]);

  useEffect(() => {
    if (!autoRefresh) return;

    const interval = setInterval(fetchMetrics, refreshInterval);
    return () => clearInterval(interval);
  }, [autoRefresh, refreshInterval, fetchMetrics]);

  const getHealthIcon = (status: string) => {
    switch (status) {
      case 'running':
      case 'healthy':
        return <CheckCircleOutlined style={{ color: '#52c41a' }} />;
      case 'degraded':
        return <WarningOutlined style={{ color: '#faad14' }} />;
      case 'error':
      case 'unhealthy':
        return <CloseCircleOutlined style={{ color: '#f5222d' }} />;
      default:
        return <CloudServerOutlined style={{ color: '#d9d9d9' }} />;
    }
  };

  if (loading && !metrics) {
    return (
      <Card>
        <div style={{ textAlign: 'center', padding: '40px 0' }}>
          <Spin size="large" />
          <div style={{ marginTop: 16 }}>
            <Text>加载实时指标中...</Text>
          </div>
        </div>
      </Card>
    );
  }

  if (error && !metrics) {
    return (
      <Card>
        <Alert
          message="无法获取实时指标"
          description={error}
          type="error"
          showIcon
          action={
            <Button size="small" onClick={handleRefresh} loading={loading}>
              重试
            </Button>
          }
        />
      </Card>
    );
  }

  if (!metrics) {
    return null;
  }

  // 整机内存使用率，与仪表盘一致。以前用"进程分配内存 / Go 堆内存"，反映的不是内存紧张程度
  const usage = resourceUsage(metrics.system);
  const memoryPercent = usage?.memory ?? 0;
  const hasMemorySample = (usage?.memoryTotal ?? 0) > 0;
  const memoryColor = memoryPercent > 85 ? '#f5222d' : '#52c41a';

  const systemCards = [
    {
      title: '系统运行时间',
      value: lightweightMetricsService.formatUptime(metrics.system.uptime_seconds),
      icon: <ClockCircleOutlined />,
      color: '#1890ff',
    },
    {
      title: '内存使用率（整机）',
      value: hasMemorySample ? `${memoryPercent.toFixed(1)}%` : '—',
      icon: <HddOutlined />,
      color: memoryColor,
      extra: (
        <>
          {hasMemorySample && <Progress percent={memoryPercent} size="small" strokeColor={memoryColor} showInfo={false} />}
          <Text type="secondary" style={{ fontSize: 12 }}>
            {usage && usage.memoryTotal > 0
              ? `${lightweightMetricsService.formatBytes(usage.memoryUsed)} / ${lightweightMetricsService.formatBytes(usage.memoryTotal)}`
              : '容量未知'}
          </Text>
        </>
      ),
    },
    {
      title: 'CPU使用率',
      value: `${metrics.system.cpu_usage_percent.toFixed(1)}%`,
      icon: <ThunderboltOutlined />,
      color: metrics.system.cpu_usage_percent > 80 ? '#f5222d' : '#52c41a',
      extra: (
        <Progress
          percent={metrics.system.cpu_usage_percent}
          size="small"
          strokeColor={metrics.system.cpu_usage_percent > 80 ? '#f5222d' : '#52c41a'}
          showInfo={false}
        />
      ),
    },
    {
      title: 'Goroutines',
      value: metrics.system.goroutine_count,
      icon: <ApiOutlined />,
      color: '#722ed1',
    },
  ];

  const gatewayCards = [
    {
      title: '网关状态',
      value: metrics.gateway.status,
      icon: getHealthIcon(metrics.gateway.status),
      color: undefined,
      // valueRender 的参数是已渲染的节点，转成字符串会得到 [object Object]
      valueRender: () => (
        <Tag color={healthColor(metrics.gateway.status)}>{healthText(metrics.gateway.status)}</Tag>
      ),
    },
    {
      title: '活跃适配器',
      value: `${metrics.gateway.running_adapters}/${metrics.gateway.total_adapters}`,
      icon: <DatabaseOutlined />,
      color: '#1890ff',
      extra: (
        <Progress
          percent={metrics.gateway.total_adapters > 0 ? (metrics.gateway.running_adapters / metrics.gateway.total_adapters) * 100 : 0}
          size="small"
          strokeColor="#1890ff"
          showInfo={false}
        />
      ),
    },
    {
      title: '活跃连接器',
      value: `${metrics.gateway.running_sinks}/${metrics.gateway.total_sinks}`,
      icon: <ThunderboltOutlined />,
      color: '#52c41a',
      extra: (
        <Progress
          percent={metrics.gateway.total_sinks > 0 ? (metrics.gateway.running_sinks / metrics.gateway.total_sinks) * 100 : 0}
          size="small"
          strokeColor="#52c41a"
          showInfo={false}
        />
      ),
    },
    {
      title: 'NATS连接',
      value: metrics.gateway.nats_connected ? '已连接' : '未连接',
      icon: <ApiOutlined />,
      color: metrics.gateway.nats_connected ? '#52c41a' : '#f5222d',
      valueRender: () => (
        <Badge
          status={metrics.gateway.nats_connected ? 'success' : 'error'}
          text={metrics.gateway.nats_connected ? '已连接' : '未连接'}
        />
      ),
    },
  ];

  const dataCards = [
    {
      title: '数据点/秒',
      value: metrics.data.data_points_per_second.toFixed(1),
      icon: <LineChartOutlined />,
      color: '#722ed1',
    },
    {
      title: 'NATS 消息体/秒',
      value: lightweightMetricsService.formatBytes(metrics.data.bytes_per_second),
      icon: <DatabaseOutlined />,
      color: '#13c2c2',
    },
    {
      title: '连接器队列（批次）',
      value: metrics.data.data_queue_length,
      icon: <ClockCircleOutlined />,
      color: metrics.data.data_queue_length > 100 ? '#faad14' : '#52c41a',
    },
    {
      title: '错误/秒',
      value: metrics.errors.errors_per_second.toFixed(2),
      icon: <BugOutlined />,
      color: metrics.errors.errors_per_second > 0 ? '#f5222d' : '#52c41a',
    },
  ];

  const ruleCards = [
    {
      title: '引擎状态',
      value: healthText(metrics.rules.rule_engine_status),
      icon: <CheckCircleOutlined />,
      color: metrics.rules.rule_engine_status === 'running' ? '#52c41a' : '#999',
    },
    {
      title: '启用规则',
      value: `${metrics.rules.enabled_rules}/${metrics.rules.total_rules}`,
      icon: <ApiOutlined />,
      color: '#1890ff',
    },
    {
      title: '规则匹配',
      value: lightweightMetricsService.formatNumber(metrics.rules.rules_matched),
      icon: <CheckCircleOutlined />,
      color: '#52c41a',
    },
    {
      title: '动作执行',
      value: lightweightMetricsService.formatNumber(metrics.rules.actions_executed),
      icon: <ThunderboltOutlined />,
      color: '#722ed1',
    },
    {
      title: '执行成功率',
      value: metrics.rules.actions_executed > 0 
        ? `${((metrics.rules.actions_succeeded / metrics.rules.actions_executed) * 100).toFixed(1)}%`
        : '0%',
      icon: <CheckCircleOutlined />,
      color: '#52c41a',
    },
  ];

  const renderMetricCard = (card: MetricCard) => (
    <Card size="small" key={card.title}>
      <Statistic
        title={card.title}
        value={card.value}
        prefix={card.icon}
        valueStyle={{ color: card.color }}
        valueRender={card.valueRender}
      />
      {card.extra && <div style={{ marginTop: 8 }}>{card.extra}</div>}
    </Card>
  );

  const renderSection = (title: string, cards: MetricCard[], icon: React.ReactNode) => (
    <Card 
      title={
        <Space>
          {icon}
          <span>{title}</span>
        </Space>
      }
      size="small"
      style={{ marginBottom: 16 }}
    >
      <Row gutter={[16, 16]}>
        {cards.map((card, index) => (
          <Col xs={24} sm={12} lg={6} key={index}>
            {renderMetricCard(card)}
          </Col>
        ))}
      </Row>
    </Card>
  );

  return (
    <div>
      {/* 头部信息 */}
      <Card size="small" style={{ marginBottom: 16 }}>
        <Row justify="space-between" align="middle">
          <Col>
            <Space>
              <Title level={4} style={{ margin: 0 }}>
                <LineChartOutlined /> 实时系统指标
              </Title>
              <Badge
                status={isOnline ? 'success' : 'error'}
                text={isOnline ? '在线' : '离线'}
              />
            </Space>
          </Col>
          <Col>
            <Space>
              {lastUpdated && (
                <Text type="secondary">
                  更新时间: {lastUpdated.toLocaleTimeString()}
                </Text>
              )}
              <Button
                icon={<ReloadOutlined />}
                onClick={handleRefresh}
                loading={loading}
                size="small"
              >
                刷新
              </Button>
            </Space>
          </Col>
        </Row>
      </Card>

      {/* 错误提示 */}
      {error && (
        <Alert
          message="数据更新失败"
          description={error}
          type="warning"
          showIcon
          closable
          style={{ marginBottom: 16 }}
        />
      )}

      {/* 系统指标 */}
      {renderSection('系统资源', systemCards, <HddOutlined />)}

      {/* 网关指标 */}
      {renderSection('网关状态', gatewayCards, <CloudServerOutlined />)}

      {/* 数据处理指标 */}
      {renderSection('数据处理', dataCards, <LineChartOutlined />)}

      {/* 规则引擎指标 */}
      {renderSection('规则引擎', ruleCards, <ThunderboltOutlined />)}

      {/* 详细信息 */}
      <Card
        title={
          <Space>
            <BugOutlined />
            <span>详细信息</span>
          </Space>
        }
        size="small"
      >
        <Row gutter={[16, 16]}>
          <Col xs={24} lg={12}>
            <Card size="small" title="系统信息">
              <Space direction="vertical" style={{ width: '100%' }}>
                <div>
                  <Text strong>版本: </Text>
                  <Text>{metrics.system.version}</Text>
                </div>
                <div>
                  <Text strong>Go版本: </Text>
                  <Text>{metrics.system.go_version}</Text>
                </div>
                <div>
                  <Text strong>网关进程内存（Go 堆在用）: </Text>
                  <Text>{lightweightMetricsService.formatBytes(metrics.system.heap_in_use_bytes)}</Text>
                </div>
                <div>
                  <Text strong>配置文件: </Text>
                  <Text code>{metrics.gateway.config_file}</Text>
                </div>
                <div>
                  <Text strong>插件目录: </Text>
                  <Text code>{metrics.gateway.plugins_directory}</Text>
                </div>
              </Space>
            </Card>
          </Col>
          <Col xs={24} lg={12}>
            <Card size="small" title="错误统计（运行中实例合计）">
              <Space direction="vertical" style={{ width: '100%' }}>
                <div>
                  <Text strong>总错误数: </Text>
                  <Text type={metrics.errors.total_errors > 0 ? 'danger' : undefined}>
                    {lightweightMetricsService.formatNumber(metrics.errors.total_errors, 0)}
                  </Text>
                </div>
                <div>
                  <Text strong>错误/秒: </Text>
                  <Text>{metrics.errors.errors_per_second.toFixed(2)}</Text>
                </div>
              </Space>
            </Card>
          </Col>
        </Row>
      </Card>
    </div>
  );
};

export default RealTimeMetrics;