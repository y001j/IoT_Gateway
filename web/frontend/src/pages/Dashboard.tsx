import React, { useState, useEffect, useCallback, useMemo, useRef } from 'react';
import {
  Card,
  Row,
  Col,
  Typography,
  Tag,
  Button,
  Space,
  Badge,
  Statistic,
  Progress,
  
  List,
  Alert as AntAlert,
  Tabs
} from 'antd';
import {
  ReloadOutlined,
  CheckCircleOutlined,
  CloseCircleOutlined,
  MonitorOutlined,
  ApiOutlined,
  ThunderboltOutlined,
  WarningOutlined,
  DashboardOutlined,
  DatabaseOutlined,
  LineChartOutlined,
} from '@ant-design/icons';
import { pluginService } from '../services/pluginService';
import { alertService } from '../services/alertService';
import { SystemMonitorChart } from '../components/charts/SystemMonitorChart';
import { IoTDataChart } from '../components/charts/IoTDataChart';
import { useRealTimeData } from '../hooks/useRealTimeData';
import { lightweightMetricsService, type LightweightMetrics } from '../services/lightweightMetricsService';
import { clampPercent, formatUpdatedAt, resourceUsage, percentFormat } from '../utils/systemMetrics';
import type { Plugin } from '../types/plugin';
import type { Alert } from '../types/alert';
import { Link } from 'react-router-dom';
import { PageHeader } from '../components/layout/PageHeader';

const { Text } = Typography;

interface SystemStats {
  uptime: string;
  activeDevices: number;
  dataPoints: number;
  errorRate: number;
  cpuUsage: number;
  memoryUsage: number;
}


const Dashboard: React.FC = () => {
  
  const [plugins, setPlugins] = useState<Plugin[]>([]);
  const [stats, setStats] = useState<SystemStats>({
    uptime: '0h 0m',
    activeDevices: 0,
    dataPoints: 0,
    errorRate: 0,
    cpuUsage: 0,
    memoryUsage: 0
  });
  const [loading, setLoading] = useState(true);
  const [recentAlerts, setRecentAlerts] = useState<Alert[]>([]);
  const [metricsData, setMetricsData] = useState<LightweightMetrics | null>(null);
  
  // 防抖和缓存相关
  const metricsIntervalRef = useRef<NodeJS.Timeout | null>(null);
  const lastUpdateTime = useRef<string>('');
  const isFirstLoad = useRef(true);
  
  // 使用实时数据Hook
  const { data: realtimeData, isConnected, connectionState, reconnect } = useRealTimeData();


  const fetchPlugins = useCallback(async () => {
    try {
      const response = await pluginService.getPlugins({ page: 1, page_size: 50 });
      setPlugins(response.data || []);
    } catch (error) {
      console.error('❌ 获取插件列表失败:', error);
    }
  }, []);

  const fetchLightweightMetrics = useCallback(async () => {
    try {
      const data = await lightweightMetricsService.getLightweightMetrics();
      
      // 检查数据是否真的有变化，避免无意义的状态更新
      const newUpdateTime = data.last_updated;
      if (newUpdateTime !== lastUpdateTime.current || isFirstLoad.current) {
        setMetricsData(data);
        lastUpdateTime.current = newUpdateTime;
      }
      
      if (isFirstLoad.current) {
        isFirstLoad.current = false;
      }
    } catch (error) {
      console.error('❌ Dashboard获取轻量级指标失败:', error);
    }
  }, []);

  const fetchStats = useCallback(async () => {
    // 从实时数据更新统计信息
    if (realtimeData?.systemStatus) {
      
      const systemStatus = realtimeData.systemStatus;
      let uptime = '0h 0m';
      
      // 处理uptime - 后端返回的可能是字符串格式
      if (systemStatus.uptime) {
        if (typeof systemStatus.uptime === 'string') {
          // 如果是字符串格式（如"2h30m15.5s"），直接使用
          uptime = systemStatus.uptime;
        } else if (typeof systemStatus.uptime === 'number') {
          // 如果是数字（秒数），转换为可读格式
          const uptimeSeconds = systemStatus.uptime;
          const days = Math.floor(uptimeSeconds / 86400);
          const hours = Math.floor((uptimeSeconds % 86400) / 3600);
          const minutes = Math.floor((uptimeSeconds % 3600) / 60);
          uptime = `${days}天 ${hours}小时 ${minutes}分钟`;
        }
      }

      setStats(prevStats => {
        const newStats = {
          uptime: uptime,
          activeDevices: Number(systemStatus.active_connections ?? systemStatus.active_plugins ?? 0),
          dataPoints: realtimeData.iotData?.length || 0,
          errorRate: Number(systemStatus.error_rate ?? 0),
          cpuUsage: systemStatus.cpu_usage || 0,
          memoryUsage: systemStatus.memory_usage || 0
        };
        
        // 只有数据真正改变时才更新状态
        if (JSON.stringify(prevStats) !== JSON.stringify(newStats)) {
          return newStats;
        }
        return prevStats;
      });
    } else {
      // 如果没有实时数据，尝试从API获取基本统计
      try {
        // 这里可以调用API获取系统状态
      } catch (error) {
        console.error('获取系统统计失败:', error);
      }
    }
  }, [realtimeData?.systemStatus, realtimeData?.iotData]);

  // 获取告警数据
  const fetchAlerts = useCallback(async () => {
    try {
      const alertsResponse = await alertService.getAlerts({ page: 1, pageSize: 5 });
      setRecentAlerts(alertsResponse.alerts);
    } catch (error) {
      console.error('❌ 获取告警数据失败:', error);
    }
  }, []);

  // 初始化数据加载：只在挂载时执行一次。fetchStats 随实时数据变化，
  // 通过 ref 调用最新的加载函数，避免每条实时消息都触发整页重新加载
  const loadersRef = useRef({ fetchPlugins, fetchStats, fetchAlerts, fetchLightweightMetrics });
  loadersRef.current = { fetchPlugins, fetchStats, fetchAlerts, fetchLightweightMetrics };
  useEffect(() => {
    const loaders = loadersRef.current;
    const loadData = async () => {
      setLoading(true);
      await Promise.all([
        loaders.fetchPlugins(),
        loaders.fetchStats(),
        loaders.fetchAlerts(),
        loaders.fetchLightweightMetrics()
      ]);
      setLoading(false);
    };

    loadData();
  }, []);

  // 监听实时数据变化 - 使用防抖
  useEffect(() => {
    if (realtimeData?.systemStatus || realtimeData?.iotData) {
      fetchStats();
    }
  }, [fetchStats, realtimeData?.systemStatus, realtimeData?.iotData]);

  // 定期更新轻量级指标 - 优化版本，避免频繁创建定时器
  useEffect(() => {
    // 清理之前的定时器
    if (metricsIntervalRef.current) {
      clearInterval(metricsIntervalRef.current);
    }

    // 创建新的定时器，但不显示loading状态
    metricsIntervalRef.current = setInterval(() => {
      fetchLightweightMetrics();
    }, 8000); // 增加到8秒，减少更新频率

    return () => {
      if (metricsIntervalRef.current) {
        clearInterval(metricsIntervalRef.current);
        metricsIntervalRef.current = null;
      }
    };
  }, [fetchLightweightMetrics]);

  const getAlertIcon = (level: string) => {
    switch (level) {
      case 'critical':
      case 'error':
        return <CloseCircleOutlined style={{ color: '#f5222d' }} />;
      case 'warning':
        return <WarningOutlined style={{ color: '#faad14' }} />;
      default:
        return <CheckCircleOutlined style={{ color: '#52c41a' }} />;
    }
  };

  const getAlertColor = (level: string) => {
    switch (level) {
      case 'critical':
      case 'error':
        return 'error';
      case 'warning':
        return 'warning';
      default:
        return 'info';
    }
  };

  const refreshData = useCallback(async () => {
    setLoading(true);
    await Promise.all([
      fetchPlugins(), 
      fetchStats(), 
      fetchAlerts(),
      fetchLightweightMetrics()
    ]);
    if (!isConnected) {
      await reconnect();
    }
    setLoading(false);
  }, [fetchPlugins, fetchStats, fetchAlerts, fetchLightweightMetrics, isConnected, reconnect]);

  const testWebSocketConnection = useCallback(async () => {
    
    try {
      // 测试API连接
      const response = await fetch('/api/v1/system/status');
      await response.json();
    } catch (error) {
      console.error('❌ API连接失败:', error);
    }
    
    // 手动重连WebSocket
    reconnect();
  }, [reconnect]);

  // 在组件加载时测试连接
  useEffect(() => {
    const timer = setTimeout(() => {
      if (!isConnected) {
        testWebSocketConnection();
      }
    }, 5000); // 5秒后如果还没连接就测试

    return () => clearTimeout(timer);
  }, [isConnected, testWebSocketConnection]);

  // 使用useMemo缓存计算结果，避免每次渲染都重新计算
  const formattedMetrics = useMemo(() => {
    if (!metricsData) return null;
    
    return {
      uptime: lightweightMetricsService.formatUptime(metricsData.system.uptime_seconds),
      activeAdapters: `${metricsData.gateway.running_adapters}/${metricsData.gateway.total_adapters}`,
      activeSinks: `${metricsData.gateway.running_sinks}/${metricsData.gateway.total_sinks}`,
      dataPointsPerSecond: metricsData.data.data_points_per_second.toFixed(1),
      rulesEnabled: `${metricsData.rules.enabled_rules}/${metricsData.rules.total_rules}`,
      rulesMatched: lightweightMetricsService.formatNumber(metricsData.rules.rules_matched),
      actionsExecuted: lightweightMetricsService.formatNumber(metricsData.rules.actions_executed),
      successRate: metricsData.rules.actions_executed > 0 
        ? `${((metricsData.rules.actions_succeeded / metricsData.rules.actions_executed) * 100).toFixed(1)}%`
        : '—',
      // 以前内存使用率用"进程堆内存字节数 / 1GB × 10"计算（几乎总是 0），现在用整机内存使用率
      resources: resourceUsage(metricsData.system),
      updatedAt: formatUpdatedAt(metricsData.last_updated),
    };
  }, [metricsData]);

  // 缓存当前时间字符串，避免每秒都重新计算
  // 资源数据：/metrics 优先，WebSocket 推送的系统状态作为备选；百分比和颜色阈值使用同一份数据
  const cpuPercent = formattedMetrics?.resources ? formattedMetrics.resources.cpu : clampPercent(stats.cpuUsage);
  const memoryPercent = formattedMetrics?.resources ? formattedMetrics.resources.memory : clampPercent(stats.memoryUsage);
  // "最后更新"是数据实际刷新的时间（以前是页面首次渲染的时间，之后不再变化）
  const currentTime = formattedMetrics?.updatedAt ?? '-';

  const tabItems = useMemo(() => [
    {
      key: 'overview',
      label: (
        <span>
          <DashboardOutlined />
          系统概览
        </span>
      ),
      children: (
        <Row gutter={[12, 12]}>
          <Col span={24}>
            <section className="gateway-flow" aria-label="网关数据路径">
              <div className="gateway-flow-heading">
                <div>
                  <h2>网关数据路径</h2>
                  <p>从设备采集到数据输出</p>
                </div>
                <div className="gateway-throughput">
                  <strong>{formattedMetrics?.dataPointsPerSecond ?? '—'}</strong>
                  <span>数据点 / 秒</span>
                </div>
              </div>
              <div className="gateway-flow-steps">
                <Link to="/plugins">
                  <DatabaseOutlined />
                  <span>采集适配器</span>
                  <strong>{formattedMetrics?.activeAdapters ?? '—'}</strong>
                </Link>
                <Link to="/rules">
                  <ThunderboltOutlined />
                  <span>启用规则</span>
                  <strong>{formattedMetrics?.rulesEnabled ?? '—'}</strong>
                </Link>
                <Link to="/monitoring">
                  <ApiOutlined />
                  <span>运行中连接器</span>
                  <strong>{formattedMetrics?.activeSinks ?? '—'}</strong>
                </Link>
              </div>
            </section>
          </Col>
          <Col span={24}>
            <div className="gateway-summary">
              <Statistic title="网关运行时间" value={formattedMetrics?.uptime ?? '—'} />
              <Statistic title="规则匹配次数" value={formattedMetrics?.rulesMatched ?? '—'} />
              <Statistic title="动作执行次数" value={formattedMetrics?.actionsExecuted ?? '—'} />
              <Statistic title="动作成功率" value={formattedMetrics?.successRate ?? '—'} />
            </div>
          </Col>

          {/* 系统资源使用 - 紧凑布局 */}
          <Col xs={24} lg={12}>
            <Card className="dashboard-panel"
              title="系统资源" 
              size="small"
              extra={<Text type="secondary">{currentTime === '-' ? '' : `更新于 ${currentTime}`}</Text>}
            >
              <Row gutter={[8, 8]}>
                <Col xs={24} sm={12}>
                  <div style={{ marginBottom: 8 }}>
                    <Text style={{ fontSize: '12px' }}>CPU 使用率</Text>
                    <Progress
                      size="small"
                      percent={Math.round(cpuPercent)}
                      status={cpuPercent > 80 ? 'exception' : 'active'}
                      format={percentFormat}
                      strokeColor={cpuPercent > 80 ? '#f5222d' : '#1890ff'}
                      showInfo={true}
                    />
                  </div>
                </Col>
                <Col xs={24} sm={12}>
                  <div style={{ marginBottom: 8 }}>
                    <Text style={{ fontSize: '12px' }}>内存使用率</Text>
                    <Progress
                      size="small"
                      percent={Math.round(memoryPercent)}
                      status={memoryPercent > 85 ? 'exception' : 'active'}
                      format={percentFormat}
                      strokeColor={memoryPercent > 85 ? '#f5222d' : '#52c41a'}
                      showInfo={true}
                    />
                  </div>
                </Col>
              </Row>
            </Card>
          </Col>

          {/* 最近告警 - 紧凑布局 */}
          <Col xs={24} lg={12}>
            <Card className="dashboard-panel"
              title="最近告警" 
              size="small"
              extra={<Link to="/alerts">查看告警</Link>}
            >
              <List
                size="small"
                dataSource={recentAlerts.slice(0, 3)}
                renderItem={(alert) => (
                  <List.Item style={{ padding: '8px 0' }}>
                    <List.Item.Meta
                      avatar={getAlertIcon(alert.level)}
                      title={
                        <Space wrap>
                          <Tag color={getAlertColor(alert.level)}>{alert.level.toUpperCase()}</Tag>
                          <Text style={{ fontSize: '13px' }}>{alert.title || alert.description}</Text>
                        </Space>
                      }
                      description={
                        <Space wrap style={{ fontSize: '12px' }}>
                          <Text type="secondary">{alert.source}</Text>
                          <Text type="secondary">•</Text>
                          <Text type="secondary">{new Date(alert.createdAt).toLocaleString()}</Text>
                        </Space>
                      }
                    />
                  </List.Item>
                )}
              />
            </Card>
          </Col>

          {/* 插件状态 - 分组显示 */}
          <Col xs={24}>
            <Card title="插件状态" size="small" loading={loading}>
              {(() => {
                const adapterPlugins = plugins.filter(p => p.type === 'adapter').sort((a, b) => a.name.localeCompare(b.name));
                const sinkPlugins = plugins.filter(p => p.type === 'sink').sort((a, b) => a.name.localeCompare(b.name));
                
                return (
                  <>
                    {/* Adapter 插件组 */}
                    {adapterPlugins.length > 0 && (
                      <div style={{ marginBottom: 16 }}>
                        <Text strong style={{ fontSize: '14px', color: '#1890ff' }}>
                          数据适配器 (Adapters) - {adapterPlugins.filter(p => p.status === 'running').length}/{adapterPlugins.length}
                        </Text>
                        <Row gutter={[8, 8]} style={{ marginTop: 8 }}>
                          {adapterPlugins.slice(0, 8).map((plugin, index) => (
                            <Col xs={24} sm={12} md={8} lg={6} xl={4} key={`adapter-${plugin.id || index}`}>
                              <div style={{ 
                                border: '1px solid #e6f7ff', 
                                borderRadius: '6px', 
                                padding: '8px',
                                backgroundColor: plugin.status === 'running' ? '#e6f7ff' : '#fff2f0',
                                minHeight: '50px'
                              }}>
                                <div style={{ display: 'flex', alignItems: 'center', marginBottom: '4px' }}>
                                  <Badge
                                    status={plugin.status === 'running' ? 'success' : 'error'}
                                    text={<Text style={{ fontSize: '12px', fontWeight: 500 }}>{plugin.name}</Text>}
                                  />
                                </div>
                                <Text type="secondary" style={{ fontSize: '11px' }}>
                                  {plugin.type} • v{plugin.version}
                                </Text>
                              </div>
                            </Col>
                          ))}
                        </Row>
                      </div>
                    )}

                    {/* Sink 插件组 */}
                    {sinkPlugins.length > 0 && (
                      <div>
                        <Text strong style={{ fontSize: '14px', color: '#52c41a' }}>
                          数据输出 (Sinks) - {sinkPlugins.filter(p => p.status === 'running').length}/{sinkPlugins.length}
                        </Text>
                        <Row gutter={[8, 8]} style={{ marginTop: 8 }}>
                          {sinkPlugins.slice(0, 8).map((plugin, index) => (
                            <Col xs={24} sm={12} md={8} lg={6} xl={4} key={`sink-${plugin.id || index}`}>
                              <div style={{ 
                                border: '1px solid #f6ffed', 
                                borderRadius: '6px', 
                                padding: '8px',
                                backgroundColor: plugin.status === 'running' ? '#f6ffed' : '#fff2f0',
                                minHeight: '50px'
                              }}>
                                <div style={{ display: 'flex', alignItems: 'center', marginBottom: '4px' }}>
                                  <Badge
                                    status={plugin.status === 'running' ? 'success' : 'error'}
                                    text={<Text style={{ fontSize: '12px', fontWeight: 500 }}>{plugin.name}</Text>}
                                  />
                                </div>
                                <Text type="secondary" style={{ fontSize: '11px' }}>
                                  {plugin.type} • v{plugin.version}
                                </Text>
                              </div>
                            </Col>
                          ))}
                        </Row>
                      </div>
                    )}

                    {/* 如果没有插件数据 */}
                    {plugins.length === 0 && (
                      <div style={{ textAlign: 'center', padding: '20px', color: '#999' }}>
                        暂无插件数据
                      </div>
                    )}
                  </>
                );
              })()}
            </Card>
          </Col>
        </Row>
      )
    },
    {
      key: 'monitoring',
      label: (
        <span>
          <MonitorOutlined />
          系统监控
        </span>
      ),
      children: <SystemMonitorChart height={280} showDetailedCharts={true} />
    },
    {
      key: 'iot-data',
      label: (
        <span>
          <LineChartOutlined />
          数据流监控
        </span>
      ),
      children: <IoTDataChart 
        height={280} 
        showRawData={true} 
        maxChartPoints={100} 
        enableCompositeDataViewer={true}
        autoRefresh={true}
        refreshInterval={3000}
      />
    }
  ], [formattedMetrics, currentTime, cpuPercent, memoryPercent, plugins, loading, recentAlerts]);

  return (
    <div className="dashboard-page">
      <PageHeader title="仪表盘" description="查看网关运行状态、系统资源和近期告警"
        actions={
          <>
            <Badge status={isConnected ? 'success' : 'default'} text={isConnected ? '实时连接正常' : '实时连接未建立'} />
            <Button icon={<ReloadOutlined />} onClick={refreshData} loading={loading}>刷新</Button>
          </>
        }
      />
      {!isConnected && connectionState !== 'CONNECTING' && (
        <AntAlert className="dashboard-connection-alert" message="实时连接未建立"
          description="实时数据暂停更新。可以重连，或手动刷新当前数据。"
          type="warning" showIcon action={<Button size="small" onClick={() => void reconnect()}>重连</Button>} />
      )}

      <Tabs 
        defaultActiveKey="overview" 
        items={tabItems}
        size="small"
        style={{ marginTop: 8 }}
      />
    </div>
  );
};

export default Dashboard;