import { PageHeader } from '../components/layout/PageHeader';
import React, { useState, useEffect, useCallback, useRef, useMemo } from 'react';
import {
  Table,
  Card,
  Button,
  Tag,
  Input,
  Select,

  Modal,
  Form,
  Typography,
  message,
  Popconfirm,
  Tooltip,
  Tabs,
  Row,
  Col,
  Space,
  Badge,
  Divider,
  Switch
} from 'antd';
import {
  AlertOutlined,
  PlusOutlined,
  ReloadOutlined,
  CheckCircleOutlined,
  ExclamationCircleOutlined,
  CloseCircleOutlined,
  BellOutlined,
  SettingOutlined
} from '@ant-design/icons';
import { alertService } from '../services/alertService';
import { useRealTimeData } from '../hooks/useRealTimeData';
import { useSmartCache } from '../hooks/useSmartCache';
import { RealTimeAlertNotification } from '../components/alerts/RealTimeAlertNotification';
import { AlertStatsDashboard } from '../components/alerts/AlertStatsDashboard';
import { useAuthStore } from '../store/authStore';
import type { 
  Alert,
  AlertRule,
  AlertCreateRequest,
  AlertRuleCreateRequest,
  NotificationChannel,
  AlertListRequest
} from '../types/alert';

import { asHttpError, errorMessage } from '../utils/errors';
import { alertTarget } from '../utils/alertStats';
import { formatValue, roundReplacer } from '../utils/format';
import { channelConfigTemplate, channelRequest, minLevelText, notificationRecords, LEVEL_LABELS, type ChannelFormValues } from '../utils/channels';
// Constants that were imported as types
const ALERT_LEVELS = [
  { value: 'info', label: '信息', color: 'blue' },
  { value: 'warning', label: '警告', color: 'orange' },
  { value: 'error', label: '错误', color: 'red' },
  { value: 'critical', label: '严重', color: 'purple' }
];

const ALERT_STATUSES = [
  { value: 'active', label: '活跃', color: 'red' },
  { value: 'acknowledged', label: '已确认', color: 'orange' },
  { value: 'resolved', label: '已解决', color: 'green' }
];

const NOTIFICATION_CHANNEL_TYPES = [
  { value: 'email', label: '邮件', icon: <BellOutlined /> },
  { value: 'webhook', label: 'Webhook', icon: <BellOutlined /> },
  { value: 'sms', label: '短信', icon: <BellOutlined /> },
  { value: 'slack', label: 'Slack', icon: <BellOutlined /> },
  { value: 'dingtalk', label: '钉钉', icon: <BellOutlined /> }
];

const { Text } = Typography;
const { Option } = Select;

export const AlertsPage: React.FC = () => {
  const [activeTab, setActiveTab] = useState('alerts');
  const [loading, setLoading] = useState(false);
  const { isAuthenticated, isInitialized, initialize } = useAuthStore();
  
  // 告警列表状态
  const [alertFilters, setAlertFilters] = useState<AlertListRequest>({
    page: 1,
    pageSize: 20,
  });
  
  // 稳定的缓存key
  const alertsCacheKey = useMemo(() => 
    `alerts-${JSON.stringify(alertFilters)}`, 
    [alertFilters]
  );
  
  // 稳定的fetch函数
  const fetchAlerts = useCallback(() => {
    console.log('📡 AlertsPage: 调用 alertService.getAlerts, filters:', alertFilters);
    return alertService.getAlerts(alertFilters);
  }, [alertFilters]);
  
  // 使用智能缓存获取告警列表
  const {
    data: alertsData,
    loading: alertsLoading,
    error: alertsError,
    isStale: alertsStale,
    refresh: refreshAlerts,
  } = useSmartCache(
    alertsCacheKey,
    fetchAlerts,
    { ttl: 2 * 60 * 1000, staleWhileRevalidate: 30 * 1000 } // 2分钟TTL，30秒过期可用
  );
  
  // 稳定的fetch函数
  const fetchAlertRules = useCallback(() => alertService.getAlertRules(), []);
  const fetchNotificationChannels = useCallback(() => alertService.getNotificationChannels(), []);
  const fetchAlertStats = useCallback(() => alertService.getAlertStats(), []);

  // 使用智能缓存获取告警规则
  const {
    data: alertRules,
    loading: rulesLoading,
    refresh: refreshRules,
  } = useSmartCache(
    'alert-rules',
    fetchAlertRules,
    { ttl: 10 * 60 * 1000 } // 10分钟TTL
  );
  
  // 使用智能缓存获取通知渠道
  const {
    data: notificationChannels,
    loading: channelsLoading,
    refresh: refreshChannels,
  } = useSmartCache(
    'notification-channels',
    fetchNotificationChannels,
    { ttl: 10 * 60 * 1000 } // 10分钟TTL
  );
  
  // 从缓存数据中提取告警列表
  const alerts = alertsData?.alerts || [];
  const alertTotal = alertsData?.total || 0;
  
  // 确保数据不为null，并提供空数组作为默认值
  const safeAlertRules = Array.isArray(alertRules) ? alertRules : [];
  const safeNotificationChannels = Array.isArray(notificationChannels) ? notificationChannels : [];
  
  // 获取告警统计
  const {
    data: alertStats,
    loading: statsLoading,
    refresh: refreshStats,
  } = useSmartCache(
    'alert-stats',
    fetchAlertStats,
    { ttl: 1 * 60 * 1000 } // 1分钟TTL
  );
  
  // 弹窗状态
  const [createAlertModalVisible, setCreateAlertModalVisible] = useState(false);
  const [createRuleModalVisible, setCreateRuleModalVisible] = useState(false);
  const [createChannelModalVisible, setCreateChannelModalVisible] = useState(false);
  const [editingChannel, setEditingChannel] = useState<NotificationChannel | null>(null);
  const [alertDetailModalVisible, setAlertDetailModalVisible] = useState(false);
  const [selectedAlert, setSelectedAlert] = useState<Alert | null>(null);
  
  // 表单
  const [createAlertForm] = Form.useForm();
  const [createRuleForm] = Form.useForm();
  const [createChannelForm] = Form.useForm();
  
  // 实时数据
  const { data: realTimeData } = useRealTimeData();
  
  // 防抖定时器
  const refreshTimerRef = useRef<NodeJS.Timeout | null>(null);


  // 初始化认证状态
  useEffect(() => {
    console.log('🔍 AlertsPage 认证状态:', { isInitialized, isAuthenticated });
    if (!isInitialized) {
      console.log('🚀 AlertsPage 初始化认证状态...');
      initialize();
    }
  }, [isInitialized, initialize, isAuthenticated]);


  // 根据当前标签设置loading状态
  useEffect(() => {
    if (activeTab === 'alerts') {
      setLoading(alertsLoading);
    } else if (activeTab === 'rules') {
      setLoading(rulesLoading);
    } else if (activeTab === 'channels') {
      setLoading(channelsLoading);
    }
  }, [activeTab, alertsLoading, rulesLoading, channelsLoading]);

  // 核心数据加载状态检查 - 将在JSX中处理，不在此处提前返回

  // 防抖刷新函数
  // 节流而不是防抖：已有待执行的刷新时不重置计时器，否则告警持续不断（间隔小于 1 秒）时永远不会刷新
  const debouncedRefresh = useCallback(() => {
    if (refreshTimerRef.current) {
      return;
    }

    refreshTimerRef.current = setTimeout(() => {
      refreshTimerRef.current = null;
      if (activeTab === 'alerts') {
        refreshAlerts();
        refreshStats();
      }
    }, 1000); // 1秒防抖
  }, [activeTab, refreshAlerts, refreshStats]);

  // 处理实时告警数据
  const realtimeAlerts = realTimeData?.alerts;
  useEffect(() => {
    if (realtimeAlerts && realtimeAlerts.length > 0 && activeTab === 'alerts') {
      // 使用防抖刷新，避免频繁请求
      debouncedRefresh();
    }
  }, [realtimeAlerts, activeTab, debouncedRefresh]);

  // 清理定时器
  useEffect(() => {
    return () => {
      if (refreshTimerRef.current) {
        clearTimeout(refreshTimerRef.current);
      }
    };
  }, []);

  // 显示错误消息
  useEffect(() => {
    if (alertsError) {
      message.error('获取告警列表失败: ' + alertsError.message);
    }
  }, [alertsError]);

  // 调试日志
  useEffect(() => {
    console.log('AlertsPage 数据状态:', {
      isInitialized,
      isAuthenticated,
      alertsLoading,
      alertsError: alertsError?.message,
      alertsCount: alertsData?.alerts?.length || 0,
      rulesCount: alertRules?.length || 0,
      channelsCount: notificationChannels?.length || 0,
      activeTab
    });
  }, [isInitialized, isAuthenticated, alertsData, alertRules, notificationChannels, alertsLoading, alertsError, activeTab]);

  // 确认告警
  const handleAcknowledgeAlert = async (alertId: string) => {
    try {
      await alertService.acknowledgeAlert(alertId, '手动确认');
      message.success('告警确认成功');
      refreshAlerts();
      refreshStats();
    } catch (caught) {
      const error = asHttpError(caught);
      message.error('确认告警失败: ' + error.message);
    }
  };

  // 解决告警
  const handleResolveAlert = async (alertId: string) => {
    try {
      await alertService.resolveAlert(alertId, '手动解决');
      message.success('告警解决成功');
      refreshAlerts();
      refreshStats();
    } catch (caught) {
      const error = asHttpError(caught);
      message.error('解决告警失败: ' + error.message);
    }
  };

  // 删除告警
  const handleDeleteAlert = async (alertId: string) => {
    try {
      await alertService.deleteAlert(alertId);
      message.success('告警删除成功');
      refreshAlerts();
      refreshStats();
    } catch (caught) {
      const error = asHttpError(caught);
      message.error('删除告警失败: ' + error.message);
    }
  };

  // 创建告警
  const handleCreateAlert = async () => {
    try {
      const values = await createAlertForm.validateFields();
      const alertData: AlertCreateRequest = {
        title: values.title,
        description: values.description,
        level: values.level,
        source: values.source || 'manual',
        data: values.data ? JSON.parse(values.data) : {},
      };
      
      await alertService.createAlert(alertData);
      message.success('告警创建成功');
      setCreateAlertModalVisible(false);
      createAlertForm.resetFields();
      refreshAlerts();
      refreshStats();
    } catch (caught) {
      const error = asHttpError(caught);
      message.error('创建告警失败: ' + error.message);
    }
  };

  // 创建告警规则
  const handleCreateAlertRule = async () => {
    try {
      const values = await createRuleForm.validateFields();
      const ruleData: AlertRuleCreateRequest = {
        name: values.name,
        description: values.description,
        enabled: values.enabled,
        level: values.level,
        condition: {
          type: values.conditionType,
          field: values.field,
          operator: values.operator,
          value: values.value,
        },
        notificationChannels: values.notificationChannels || [],
      };
      
      await alertService.createAlertRule(ruleData);
      message.success('告警规则创建成功');
      setCreateRuleModalVisible(false);
      createRuleForm.resetFields();
      refreshRules();
    } catch (caught) {
      const error = asHttpError(caught);
      message.error('创建告警规则失败: ' + error.message);
    }
  };

  // 打开新建/编辑通知渠道弹窗
  const openChannelModal = (channel: NotificationChannel | null) => {
    setEditingChannel(channel);
    createChannelForm.resetFields();
    if (channel) {
      createChannelForm.setFieldsValue({
        name: channel.name,
        type: channel.type,
        enabled: channel.enabled,
        minLevel: channel.minLevel,
        notifyResolved: channel.notifyResolved,
        config: JSON.stringify(channel.config, null, 2),
      });
    } else {
      createChannelForm.setFieldsValue({ type: 'webhook', enabled: true, minLevel: '', notifyResolved: false, config: channelConfigTemplate('webhook') });
    }
    setCreateChannelModalVisible(true);
  };

  // 新建时切换类型：配置框还是模板（或空）时换成新类型的模板
  const handleChannelTypeChange = (type: string) => {
    if (editingChannel) return;
    const current = String(createChannelForm.getFieldValue('config') ?? '').trim();
    const isTemplate = !current || ['email', 'webhook', 'sms', 'slack', 'dingtalk'].some((t) => channelConfigTemplate(t) === current);
    if (isTemplate) createChannelForm.setFieldsValue({ config: channelConfigTemplate(type) });
  };

  // 保存通知渠道（新建或编辑）
  const handleCreateNotificationChannel = async () => {
    let values: ChannelFormValues;
    try {
      values = await createChannelForm.validateFields();
    } catch {
      return; // 表单校验提示已显示
    }
    try {
      const req = channelRequest(values);
      if (editingChannel) {
        await alertService.updateNotificationChannel(editingChannel.id, req);
        message.success('通知渠道已更新');
      } else {
        await alertService.createNotificationChannel(req);
        message.success('通知渠道创建成功');
      }
      setCreateChannelModalVisible(false);
      setEditingChannel(null);
      createChannelForm.resetFields();
      refreshChannels();
    } catch (caught) {
      message.error('保存通知渠道失败: ' + errorMessage(caught));
    }
  };

  // 删除通知渠道
  const handleDeleteChannel = async (channelId: string) => {
    try {
      await alertService.deleteNotificationChannel(channelId);
      message.success('通知渠道已删除');
      refreshChannels();
    } catch (caught) {
      message.error('删除通知渠道失败: ' + errorMessage(caught));
    }
  };

  // 测试通知渠道
  const handleTestChannel = async (channelId: string) => {
    try {
      await alertService.testNotificationChannel(channelId);
      message.success('测试通知发送成功');
    } catch (caught) {
      message.error('测试通知失败: ' + errorMessage(caught));
    }
  };

  // 显示告警详情
  const handleShowAlertDetail = (alert: Alert) => {
    setSelectedAlert(alert);
    setAlertDetailModalVisible(true);
  };

  // 告警表格列
  const alertColumns = [
    {
      title: '标题',
      dataIndex: 'title',
      key: 'title',
      render: (title: string, record: Alert) => (
        <Button
          type="link"
          style={{ padding: 0, height: 'auto', fontWeight: 'normal', whiteSpace: 'normal', textAlign: 'left', wordBreak: 'break-word' }}
          onClick={() => handleShowAlertDetail(record)}
        >
          {title}
          {(record.occurrences ?? 0) > 1 && (
            <Tooltip title={`未解决期间重复触发 ${record.occurrences} 次${record.last_occurred_at ? `，最近一次 ${new Date(record.last_occurred_at).toLocaleString()}` : ''}`}>
              <Tag style={{ marginLeft: 8 }}>×{record.occurrences}</Tag>
            </Tooltip>
          )}
        </Button>
      ),
    },
    {
      title: '级别',
      dataIndex: 'level',
      key: 'level',
      width: 80,
      render: (level: string) => (
        <Tag color={alertService.getAlertLevelColor(level)}>
          {alertService.getAlertLevelText(level)}
        </Tag>
      ),
    },
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      width: 100,
      render: (status: string) => (
        <Tag 
          color={alertService.getAlertStatusColor(status)}
          icon={
            status === 'active' ? <ExclamationCircleOutlined /> :
            status === 'acknowledged' ? <CheckCircleOutlined /> :
            <CloseCircleOutlined />
          }
        >
          {alertService.getAlertStatusText(status)}
        </Tag>
      ),
    },
    {
      title: '来源',
      dataIndex: 'source',
      key: 'source',
      width: 120,
      render: (source: string, record: Alert) => (
        <div>
          <div>{source}</div>
          {record.rule_name && (
            <div style={{ fontSize: '12px', color: '#666' }}>
              规则: {record.rule_name}
            </div>
          )}
        </div>
      ),
    },
    {
      title: '设备/键值',
      key: 'device_key',
      width: 150,
      render: (_: unknown, record: Alert) => {
        const target = alertTarget(record);
        return (
        <div>
          {target.device_id && (
            <div style={{ fontSize: '12px', color: '#666' }}>
              设备: {target.device_id}
            </div>
          )}
          {target.key && (
            <div style={{ fontSize: '12px', color: '#666' }}>
              键: {target.key}
            </div>
          )}
          {target.value !== undefined && (
            <div style={{ fontSize: '12px', color: '#666' }}>
              值: {formatValue(target.value, target.key)}
            </div>
          )}
        </div>
        );
      },
    },
    {
      title: '创建时间',
      dataIndex: 'createdAt',
      key: 'createdAt',
      width: 160,
      render: (time: Date | string) => {
        try {
          const date = time instanceof Date ? time : new Date(time);
          return isNaN(date.getTime()) ? '无效时间' : date.toLocaleString('zh-CN');
        } catch {
          return '无效时间';
        }
      },
    },
    {
      title: '操作',
      key: 'actions',
      width: 200,
      render: (_: unknown, record: Alert) => (
        <Space size="small">
          {record.status === 'active' && (
            <Tooltip title="确认告警">
              <Button
                size="small"
                icon={<CheckCircleOutlined />}
                onClick={() => handleAcknowledgeAlert(record.id)}
              >
                确认
              </Button>
            </Tooltip>
          )}
          {(record.status === 'active' || record.status === 'acknowledged') && (
            <Tooltip title="解决告警">
              <Button
                size="small"
                type="primary"
                icon={<CloseCircleOutlined />}
                onClick={() => handleResolveAlert(record.id)}
              >
                解决
              </Button>
            </Tooltip>
          )}
          <Popconfirm
            title="确定要删除这个告警吗？"
            onConfirm={() => handleDeleteAlert(record.id)}
          >
            <Button size="small" danger>
              删除
            </Button>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  // 告警规则表格列
  const ruleColumns = [
    {
      title: '名称',
      dataIndex: 'name',
      key: 'name',
    },
    {
      title: '级别',
      dataIndex: 'level',
      key: 'level',
      width: 80,
      render: (level: string) => (
        <Tag color={alertService.getAlertLevelColor(level)}>
          {alertService.getAlertLevelText(level)}
        </Tag>
      ),
    },
    {
      title: '状态',
      dataIndex: 'enabled',
      key: 'enabled',
      width: 80,
      render: (enabled: boolean) => (
        <Badge status={enabled ? 'success' : 'default'} text={enabled ? '启用' : '禁用'} />
      ),
    },
    {
      title: '条件',
      key: 'condition',
      render: (_: unknown, record: AlertRule) => (
        <Text code>
          {record.condition.field} {record.condition.operator} {record.condition.value}
        </Text>
      ),
    },
    {
      title: '通知渠道',
      dataIndex: 'notificationChannels',
      key: 'notificationChannels',
      render: (channels: string[]) => (
        <span>{channels?.length || 0} 个渠道</span>
      ),
    },
    {
      title: '操作',
      key: 'actions',
      width: 150,
      render: (_: unknown) => (
        <Space size="small">
          <Button size="small">测试</Button>
          <Button size="small">编辑</Button>
          <Button size="small" danger>删除</Button>
        </Space>
      ),
    },
  ];

  // 通知渠道表格列
  const channelColumns = [
    {
      title: '名称',
      dataIndex: 'name',
      key: 'name',
    },
    {
      title: '类型',
      dataIndex: 'type',
      key: 'type',
      width: 100,
      render: (type: string) => {
        const channelType = NOTIFICATION_CHANNEL_TYPES.find(t => t.value === type);
        return (
          <span>
            {channelType?.icon} {channelType?.label || type}
          </span>
        );
      },
    },
    {
      title: '状态',
      dataIndex: 'enabled',
      key: 'enabled',
      width: 80,
      render: (enabled: boolean) => (
        <Badge status={enabled ? 'success' : 'default'} text={enabled ? '启用' : '禁用'} />
      ),
    },
    {
      title: '自动通知',
      dataIndex: 'minLevel',
      key: 'minLevel',
      width: 130,
      render: (level: string) => <Text type={level ? undefined : 'secondary'}>{minLevelText(level)}</Text>,
    },
    {
      title: '恢复通知',
      dataIndex: 'notifyResolved',
      key: 'notifyResolved',
      width: 90,
      render: (v: boolean) => (v ? '是' : '否'),
    },
    {
      title: '创建时间',
      dataIndex: 'createdAt',
      key: 'createdAt',
      width: 160,
      render: (time: Date | string) => {
        const date = time instanceof Date ? time : new Date(time);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString('zh-CN');
      },
    },
    {
      title: '操作',
      key: 'actions',
      width: 200,
      render: (_: unknown, record: NotificationChannel) => (
        <Space size="small">
          <Button 
            size="small" 
            icon={<BellOutlined />}
            onClick={() => handleTestChannel(record.id)}
          >
            测试
          </Button>
          <Button size="small" onClick={() => openChannelModal(record)}>编辑</Button>
          <Popconfirm title="删除这个通知渠道？" onConfirm={() => handleDeleteChannel(record.id)} okText="删除" cancelText="取消">
            <Button size="small" danger>删除</Button>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  const tabItems = [
    {
      key: 'alerts',
      label: (
        <span>
          <AlertOutlined />
          告警列表
          {alerts.filter(a => a.status === 'active').length > 0 && (
            <Badge count={alerts.filter(a => a.status === 'active').length} style={{ marginLeft: 8 }} />
          )}
        </span>
      ),
      children: (
        <div>
          {/* 告警统计仪表板 */}
          <AlertStatsDashboard stats={alertStats} loading={statsLoading && !alertStats} />
          
          {/* 过滤器 */}
          <Card size="small" style={{ marginBottom: 16 }}>
            <Row gutter={[12, 12]}>
              <Col xs={24} sm={12} xl={4}>
                <Select style={{ width: '100%' }}
                  placeholder="告警级别"
                  allowClear
                  value={alertFilters.level}
                  onChange={(value) => setAlertFilters({ ...alertFilters, level: value, page: 1 })}
                >
                  {ALERT_LEVELS.map(level => (
                    <Option key={level.value} value={level.value}>
                      <Tag color={level.color}>{level.label}</Tag>
                    </Option>
                  ))}
                </Select>
              </Col>
              <Col xs={24} sm={12} xl={4}>
                <Select style={{ width: '100%' }}
                  placeholder="告警状态"
                  allowClear
                  value={alertFilters.status}
                  onChange={(value) => setAlertFilters({ ...alertFilters, status: value, page: 1 })}
                >
                  {ALERT_STATUSES.map(status => (
                    <Option key={status.value} value={status.value}>
                      <Tag color={status.color}>{status.label}</Tag>
                    </Option>
                  ))}
                </Select>
              </Col>
              <Col xs={24} sm={12} xl={4}>
                <Input
                  placeholder="来源筛选"
                  allowClear
                  value={alertFilters.source}
                  onChange={(e) => setAlertFilters({ ...alertFilters, source: e.target.value, page: 1 })}
                />
              </Col>
              <Col xs={24} sm={12} xl={6}>
                <Input.Search
                  placeholder="搜索告警"
                  allowClear
                  value={alertFilters.search}
                  onChange={(e) => setAlertFilters({ ...alertFilters, search: e.target.value, page: 1 })}
                  onSearch={() => refreshAlerts()}
                />
              </Col>
              <Col xs={24} sm={12} xl={6}>
                <Space wrap>
                  <Button 
                    icon={<ReloadOutlined />} 
                    onClick={refreshAlerts}
                    loading={alertsLoading}
                    type={alertsStale ? 'primary' : 'default'}
                  >
                    {alertsStale ? '数据过期，点击刷新' : '刷新'}
                  </Button>
                  <Button 
                    type="primary" 
                    icon={<PlusOutlined />}
                    onClick={() => setCreateAlertModalVisible(true)}
                  >
                    手动创建告警
                  </Button>
                </Space>
              </Col>
            </Row>
          </Card>

          {/* 告警表格 */}
          <Card>
            <Table
              columns={alertColumns}
              scroll={{ x: 960 }}
              dataSource={alerts}
              rowKey="id"
              loading={loading}
              pagination={{
                current: alertFilters.page,
                pageSize: alertFilters.pageSize,
                total: alertTotal,
                onChange: (page, pageSize) => setAlertFilters({ ...alertFilters, page, pageSize }),
                showSizeChanger: true,
                showQuickJumper: true,
                showTotal: (total, range) => `第 ${range[0]}-${range[1]} 条，共 ${total} 条`,
              }}
            />
          </Card>
        </div>
      ),
    },
    {
      key: 'rules',
      label: (
        <span>
          <SettingOutlined />
          告警规则
        </span>
      ),
      children: (
        <Card>
          <div style={{ marginBottom: 16 }}>
            <Space>
              <Button icon={<ReloadOutlined />} onClick={refreshRules}>
                刷新
              </Button>
              <Button 
                type="primary" 
                icon={<PlusOutlined />}
                onClick={() => setCreateRuleModalVisible(true)}
              >
                创建规则
              </Button>
            </Space>
          </div>
          
          <Table
            columns={ruleColumns}
            scroll={{ x: 960 }}
            dataSource={safeAlertRules}
            rowKey="id"
            loading={loading}
            pagination={{ pageSize: 10 }}
          />
        </Card>
      ),
    },
    {
      key: 'channels',
      label: (
        <span>
          <BellOutlined />
          通知渠道
        </span>
      ),
      children: (
        <Card>
          <div style={{ marginBottom: 16 }}>
            <Space>
              <Button icon={<ReloadOutlined />} onClick={refreshChannels}>
                刷新
              </Button>
              <Button 
                type="primary" 
                icon={<PlusOutlined />}
                onClick={() => openChannelModal(null)}
              >
                创建渠道
              </Button>
            </Space>
          </div>
          
          <Table
            columns={channelColumns}
            scroll={{ x: 960 }}
            dataSource={safeNotificationChannels}
            rowKey="id"
            loading={loading}
            pagination={{ pageSize: 10 }}
          />
        </Card>
      ),
    },
  ];

  // 如果认证状态未初始化，显示加载状态
  if (!isInitialized) {
    return <div style={{ padding: '20px', textAlign: 'center' }}>初始化中...</div>;
  }

  // 如果未认证，显示登录提示
  if (!isAuthenticated) {
    return (
      <div style={{ padding: '20px', textAlign: 'center' }}>
        <p>请先登录系统</p>
        <Button type="primary" onClick={() => window.location.href = '/login'}>
          去登录
        </Button>
      </div>
    );
  }

  // 调试：打印当前状态
  console.log('🎯 AlertsPage 渲染状态:', {
    isInitialized,
    isAuthenticated,
    alertsLoading,
    hasAlertsData: !!alertsData,
    alertsError: alertsError?.message
  });

  // 如果初次加载且没有缓存数据，显示加载状态
  if (alertsLoading && !alertsData && !alertsError) {
    console.log('⏳ AlertsPage: 显示加载中状态');
    return <div style={{ padding: '20px', textAlign: 'center' }}>加载中...</div>;
  }

  // 如果有错误且没有缓存数据，显示错误状态
  if (alertsError && !alertsData) {
    const isAuthError = alertsError.message.includes('401') || 
                       alertsError.message.includes('unauthorized') ||
                       alertsError.message.includes('未提供认证令牌');
    
    return (
      <div style={{ padding: '20px', textAlign: 'center' }}>
        <p>加载失败: {alertsError.message}</p>
        {isAuthError ? (
          <div>
            <p>请先登录系统</p>
            <Button type="primary" onClick={() => window.location.href = '/login'}>
              去登录
            </Button>
          </div>
        ) : (
          <Button onClick={() => window.location.reload()}>重新加载</Button>
        )}
      </div>
    );
  }



  const selectedTarget = selectedAlert ? alertTarget(selectedAlert) : {};

  return (
    <div>
      {/* 实时告警通知 */}
      <RealTimeAlertNotification enabled={true} position="topRight" />
      
      
      <PageHeader title="告警管理" description="查看告警并配置规则和通知渠道" />

      <Tabs
        activeKey={activeTab}
        onChange={setActiveTab}
        items={tabItems}
      />

      {/* 创建告警弹窗 */}
      <Modal
        title="创建告警"
        open={createAlertModalVisible}
        onOk={handleCreateAlert}
        onCancel={() => setCreateAlertModalVisible(false)}
        width={600}
      >
        <Form form={createAlertForm} layout="vertical">
          <Form.Item name="title" label="告警标题" rules={[{ required: true }]}>
            <Input placeholder="请输入告警标题" />
          </Form.Item>
          <Form.Item name="description" label="告警描述" rules={[{ required: true }]}>
            <Input.TextArea rows={3} placeholder="请输入告警描述" />
          </Form.Item>
          <Row gutter={16}>
            <Col xs={24} sm={12}>
              <Form.Item name="level" label="告警级别" rules={[{ required: true }]}>
                <Select placeholder="选择告警级别">
                  {ALERT_LEVELS.map(level => (
                    <Option key={level.value} value={level.value}>
                      <Tag color={level.color}>{level.label}</Tag>
                    </Option>
                  ))}
                </Select>
              </Form.Item>
            </Col>
            <Col xs={24} sm={12}>
              <Form.Item name="source" label="告警来源">
                <Input placeholder="请输入告警来源" />
              </Form.Item>
            </Col>
          </Row>
          <Form.Item name="data" label="附加数据">
            <Input.TextArea 
              rows={3} 
              placeholder="请输入JSON格式的附加数据（可选）" 
            />
          </Form.Item>
        </Form>
      </Modal>

      {/* 创建告警规则弹窗 */}
      <Modal
        title="创建告警规则"
        open={createRuleModalVisible}
        onOk={handleCreateAlertRule}
        onCancel={() => setCreateRuleModalVisible(false)}
        width={700}
      >
        <Form form={createRuleForm} layout="vertical">
          <Form.Item name="name" label="规则名称" rules={[{ required: true }]}>
            <Input placeholder="请输入规则名称" />
          </Form.Item>
          <Form.Item name="description" label="规则描述">
            <Input.TextArea rows={2} placeholder="请输入规则描述" />
          </Form.Item>
          <Row gutter={16}>
            <Col xs={24} sm={12}>
              <Form.Item name="level" label="告警级别" rules={[{ required: true }]}>
                <Select placeholder="选择告警级别">
                  {ALERT_LEVELS.map(level => (
                    <Option key={level.value} value={level.value}>
                      <Tag color={level.color}>{level.label}</Tag>
                    </Option>
                  ))}
                </Select>
              </Form.Item>
            </Col>
            <Col xs={24} sm={12}>
              <Form.Item name="enabled" label="启用状态" initialValue={true}>
                <Select>
                  <Option value={true}>启用</Option>
                  <Option value={false}>禁用</Option>
                </Select>
              </Form.Item>
            </Col>
          </Row>
          <Divider>告警条件</Divider>
          <Row gutter={16}>
            <Col xs={24} sm={8}>
              <Form.Item name="field" label="字段名" rules={[{ required: true }]}>
                <Input placeholder="如: temperature" />
              </Form.Item>
            </Col>
            <Col xs={24} sm={8}>
              <Form.Item name="operator" label="操作符" rules={[{ required: true }]}>
                <Select placeholder="选择操作符">
                  <Option value="gt">大于 (&gt;)</Option>
                  <Option value="lt">小于 (&lt;)</Option>
                  <Option value="eq">等于 (=)</Option>
                  <Option value="gte">大于等于 (≥)</Option>
                  <Option value="lte">小于等于 (≤)</Option>
                </Select>
              </Form.Item>
            </Col>
            <Col xs={24} sm={8}>
              <Form.Item name="value" label="阈值" rules={[{ required: true }]}>
                <Input placeholder="如: 80" />
              </Form.Item>
            </Col>
          </Row>
          <Form.Item name="notificationChannels" label="通知渠道">
            <Select mode="multiple" placeholder="选择通知渠道（可选）">
              {safeNotificationChannels.map(channel => (
                <Option key={channel.id} value={channel.id}>
                  {channel.name}
                </Option>
              ))}
            </Select>
          </Form.Item>
        </Form>
      </Modal>

      {/* 创建通知渠道弹窗 */}
      <Modal
        title={editingChannel ? '编辑通知渠道' : '创建通知渠道'}
        open={createChannelModalVisible}
        onOk={handleCreateNotificationChannel}
        onCancel={() => { setCreateChannelModalVisible(false); setEditingChannel(null); }}
        width={600}
      >
        <Form form={createChannelForm} layout="vertical">
          <Form.Item name="name" label="渠道名称" rules={[{ required: true }]}>
            <Input placeholder="请输入渠道名称" />
          </Form.Item>
          <Row gutter={16}>
            <Col xs={24} sm={12}>
              <Form.Item name="type" label="渠道类型" rules={[{ required: true }]}>
                <Select placeholder="选择渠道类型" onChange={handleChannelTypeChange}>
                  {NOTIFICATION_CHANNEL_TYPES.map(type => (
                    <Option key={type.value} value={type.value}>
                      {type.icon} {type.label}
                    </Option>
                  ))}
                </Select>
              </Form.Item>
            </Col>
            <Col xs={24} sm={12}>
              <Form.Item name="enabled" label="启用状态" initialValue={true}>
                <Select>
                  <Option value={true}>启用</Option>
                  <Option value={false}>禁用</Option>
                </Select>
              </Form.Item>
            </Col>
          </Row>
          <Row gutter={16}>
            <Col xs={24} sm={12}>
              <Form.Item name="minLevel" label="自动通知" initialValue=""
                tooltip="达到该级别的新告警自动发送到此渠道；选择不自动通知时，只在规则告警的 notify 中指定此渠道时发送">
                <Select>
                  <Option value="">不自动通知</Option>
                  {Object.entries(LEVEL_LABELS).map(([v, label]) => (
                    <Option key={v} value={v}>{label} 及以上</Option>
                  ))}
                </Select>
              </Form.Item>
            </Col>
            <Col xs={24} sm={12}>
              <Form.Item name="notifyResolved" label="告警解决时通知" valuePropName="checked" initialValue={false}>
                <Switch />
              </Form.Item>
            </Col>
          </Row>
          <Form.Item name="config" label="渠道配置（JSON）" rules={[{ required: true }]}
            extra={editingChannel ? '密码等敏感字段显示为 ******，保持不变即沿用原值' : '已按渠道类型填入示例，请修改为实际配置'}>
            <Input.TextArea rows={8} style={{ fontFamily: 'monospace' }} />
          </Form.Item>
        </Form>
      </Modal>

      {/* 告警详情弹窗 */}
      <Modal
        title="告警详情"
        open={alertDetailModalVisible}
        onCancel={() => setAlertDetailModalVisible(false)}
        width={700}
        footer={[
          <Button key="close" onClick={() => setAlertDetailModalVisible(false)}>
            关闭
          </Button>,
          selectedAlert?.status === 'active' && (
            <Button 
              key="acknowledge" 
              type="default"
              icon={<CheckCircleOutlined />}
              onClick={() => {
                if (selectedAlert) {
                  handleAcknowledgeAlert(selectedAlert.id);
                  setAlertDetailModalVisible(false);
                }
              }}
            >
              确认告警
            </Button>
          ),
          (selectedAlert?.status === 'active' || selectedAlert?.status === 'acknowledged') && (
            <Button 
              key="resolve" 
              type="primary"
              icon={<CloseCircleOutlined />}
              onClick={() => {
                if (selectedAlert) {
                  handleResolveAlert(selectedAlert.id);
                  setAlertDetailModalVisible(false);
                }
              }}
            >
              解决告警
            </Button>
          ),
        ]}
      >
        {selectedAlert && (
          <div>
            {/* 基本信息 */}
            <Card size="small" title="基本信息" style={{ marginBottom: 16 }}>
              <Row gutter={16}>
                <Col xs={24} sm={12}>
                  <Text strong>告警ID: </Text>
                  <Text code>{selectedAlert.id}</Text>
                </Col>
                <Col xs={24} sm={12}>
                  <Text strong>状态: </Text>
                  <Tag 
                    color={alertService.getAlertStatusColor(selectedAlert.status)}
                    icon={
                      selectedAlert.status === 'active' ? <ExclamationCircleOutlined /> :
                      selectedAlert.status === 'acknowledged' ? <CheckCircleOutlined /> :
                      <CloseCircleOutlined />
                    }
                  >
                    {alertService.getAlertStatusText(selectedAlert.status)}
                  </Tag>
                </Col>
              </Row>
              <Row gutter={16} style={{ marginTop: 8 }}>
                <Col xs={24} sm={12}>
                  <Text strong>级别: </Text>
                  <Tag color={alertService.getAlertLevelColor(selectedAlert.level)}>
                    {alertService.getAlertLevelText(selectedAlert.level)}
                  </Tag>
                </Col>
                <Col xs={24} sm={12}>
                  <Text strong>来源: </Text>
                  <Text>{selectedAlert.source}</Text>
                </Col>
              </Row>
              {selectedAlert.rule_name && (
                <Row gutter={16} style={{ marginTop: 8 }}>
                  <Col span={24}>
                    <Text strong>触发规则: </Text>
                    <Text>{selectedAlert.rule_name}</Text>
                  </Col>
                </Row>
              )}
            </Card>

            {/* 告警内容 */}
            <Card size="small" title="告警内容" style={{ marginBottom: 16 }}>
              <div style={{ marginBottom: 12 }}>
                <Text strong>标题: </Text>
                <Text>{selectedAlert.title}</Text>
              </div>
              <div style={{ marginBottom: 12 }}>
                <Text strong>描述: </Text>
                <div style={{ 
                  marginTop: 4, 
                  padding: 12, 
                  backgroundColor: '#f5f5f5', 
                  borderRadius: 4,
                  whiteSpace: 'pre-wrap',
                  wordBreak: 'break-word'
                }}>
                  {selectedAlert.description}
                </div>
              </div>
            </Card>

            {/* 设备信息 */}
            {(selectedTarget.device_id || selectedTarget.key || selectedTarget.value !== undefined) && (
              <Card size="small" title="设备信息" style={{ marginBottom: 16 }}>
                <Row gutter={16}>
                  {selectedTarget.device_id && (
                    <Col xs={24} sm={8}>
                      <Text strong>设备ID: </Text>
                      <Text code>{selectedTarget.device_id}</Text>
                    </Col>
                  )}
                  {selectedTarget.key && (
                    <Col xs={24} sm={8}>
                      <Text strong>数据键: </Text>
                      <Text code>{selectedTarget.key}</Text>
                    </Col>
                  )}
                  {selectedTarget.value !== undefined && (
                    <Col xs={24} sm={8}>
                      <Text strong>触发值: </Text>
                      <Text code>{formatValue(selectedTarget.value, selectedTarget.key)}</Text>
                    </Col>
                  )}
                </Row>
                {selectedAlert.tags && Object.keys(selectedAlert.tags).length > 0 && (
                  <div style={{ marginTop: 12 }}>
                    <Text strong>标签信息: </Text>
                    <div style={{ marginTop: 4 }}>
                      {Object.entries(selectedAlert.tags).map(([key, value]) => (
                        <Tag key={key} style={{ marginBottom: 4 }}>
                          {key}: {value}
                        </Tag>
                      ))}
                    </div>
                  </div>
                )}
              </Card>
            )}

            {/* 时间信息 */}
            <Card size="small" title="时间信息" style={{ marginBottom: 16 }}>
              <Row gutter={16}>
                <Col xs={24} sm={12}>
                  <Text strong>创建时间: </Text>
                  <br />
                  <Text>{new Date(selectedAlert.createdAt).toLocaleString('zh-CN')}</Text>
                </Col>
                <Col xs={24} sm={12}>
                  <Text strong>更新时间: </Text>
                  <br />
                  <Text>{new Date(selectedAlert.updatedAt).toLocaleString('zh-CN')}</Text>
                </Col>
              </Row>
              {selectedAlert.acknowledgedAt && (
                <Row gutter={16} style={{ marginTop: 8 }}>
                  <Col xs={24} sm={12}>
                    <Text strong>确认时间: </Text>
                    <br />
                    <Text>{new Date(selectedAlert.acknowledgedAt).toLocaleString('zh-CN')}</Text>
                  </Col>
                  <Col xs={24} sm={12}>
                    <Text strong>确认人: </Text>
                    <br />
                    <Text>{selectedAlert.acknowledgedBy || '未知'}</Text>
                  </Col>
                </Row>
              )}
              {selectedAlert.resolvedAt && (
                <Row gutter={16} style={{ marginTop: 8 }}>
                  <Col xs={24} sm={12}>
                    <Text strong>解决时间: </Text>
                    <br />
                    <Text>{new Date(selectedAlert.resolvedAt).toLocaleString('zh-CN')}</Text>
                  </Col>
                  <Col xs={24} sm={12}>
                    <Text strong>解决人: </Text>
                    <br />
                    <Text>{selectedAlert.resolvedBy || '未知'}</Text>
                  </Col>
                </Row>
              )}
            </Card>

            {/* 通知记录 */}
            {notificationRecords(selectedAlert.data).length > 0 && (
              <Card size="small" title="通知记录" style={{ marginBottom: 16 }}>
                {notificationRecords(selectedAlert.data).map((r, i) => (
                  <div key={i} style={{ marginBottom: 4 }}>
                    <Tag color={r.success ? 'success' : 'error'}>{r.success ? '成功' : '失败'}</Tag>
                    <Text>{r.channelName}</Text>
                    <Text type="secondary" style={{ marginLeft: 8 }}>
                      {r.event === 'resolved' ? '解决通知' : '告警通知'} · {isNaN(r.sentAt.getTime()) ? '' : r.sentAt.toLocaleString('zh-CN')}
                    </Text>
                    {r.error && <div><Text type="danger" style={{ fontSize: 12 }}>{r.error}</Text></div>}
                  </div>
                ))}
              </Card>
            )}

            {/* 附加数据 */}
            {selectedAlert.data && Object.keys(selectedAlert.data).length > 0 && (
              <Card size="small" title="附加数据">
                <pre style={{ 
                  backgroundColor: '#f5f5f5', 
                  padding: 12, 
                  borderRadius: 4,
                  fontSize: '12px',
                  overflow: 'auto',
                  maxHeight: '200px'
                }}>
                  {JSON.stringify(selectedAlert.data, roundReplacer, 2)}
                </pre>
              </Card>
            )}
          </div>
        )}
      </Modal>
    </div>
  );
};