import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Alert, App, Button, Card, Empty, Input, InputNumber, Popconfirm, Select, Space, Switch, Table, Tag, Tooltip, Typography } from 'antd';
import { ReloadOutlined, SendOutlined } from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import { controlService } from '../services/controlService';
import { dataService } from '../services/dataService';
import { useAuthStore } from '../store/authStore';
import { errorMessage } from '../utils/errors';
import { formatPointValue } from '../utils/history';
import { canWrite, describeValue, formatRange, parseWriteValue, pointId, type WritablePoint } from '../utils/control';

const { Text } = Typography;

const TYPE_LABELS: Record<string, string> = { bool: '开关', int: '整数', float: '数值', string: '字符串' };

type InputValue = boolean | number | string | null | undefined;

const ControlPage: React.FC = () => {
  const { message } = App.useApp();
  const writable = useAuthStore((s) => canWrite(s.user?.role));

  const [points, setPoints] = useState<WritablePoint[]>([]);
  const [loading, setLoading] = useState(false);
  const [inputs, setInputs] = useState<Record<string, InputValue>>({});
  const [writing, setWriting] = useState<string>();
  const [current, setCurrent] = useState<Record<string, string>>({}); // device/key → 最新值（需要开启本地暂存）
  const [device, setDevice] = useState<string>();

  const loadCurrent = useCallback(async (list: WritablePoint[]) => {
    const devices = [...new Set(list.map((p) => p.device_id))];
    const next: Record<string, string> = {};
    await Promise.all(
      devices.map(async (d) => {
        try {
          for (const lp of await dataService.latest(d)) next[`${lp.device_id}\u001f${lp.key}`] = formatPointValue(lp.value);
        } catch {
          // 本地暂存未开启时没有最新值，忽略
        }
      }),
    );
    setCurrent(next);
  }, []);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const list = await controlService.listPoints();
      setPoints(list);
      await loadCurrent(list);
    } catch (err) {
      message.error(errorMessage(err, '加载可写数据点失败'));
    } finally {
      setLoading(false);
    }
  }, [loadCurrent, message]);

  useEffect(() => {
    void load();
  }, [load]);

  const doWrite = useCallback(
    async (p: WritablePoint, value: boolean | number | string) => {
      const id = pointId(p);
      setWriting(id);
      try {
        await controlService.write(p, value);
        message.success(`已写入 ${p.device_id} / ${p.key} = ${describeValue(p, value)}`);
        // 适配器写入后会立即重新采集，稍后刷新最新值
        setTimeout(() => void loadCurrent(points), 800);
      } catch (err) {
        message.error(errorMessage(err, '写入失败'));
      } finally {
        setWriting(undefined);
      }
    },
    [loadCurrent, message, points],
  );

  const devices = useMemo(() => [...new Set(points.map((p) => p.device_id))].sort(), [points]);
  const shown = useMemo(() => (device ? points.filter((p) => p.device_id === device) : points), [points, device]);

  const columns: ColumnsType<WritablePoint> = [
    { title: '设备', dataIndex: 'device_id', width: 160 },
    {
      title: '数据点',
      dataIndex: 'key',
      width: 200,
      render: (key: string, p) => (
        <Space direction="vertical" size={0}>
          <Text strong>{key}</Text>
          {p.description && <Text type="secondary" style={{ fontSize: 12 }}>{p.description}</Text>}
        </Space>
      ),
    },
    { title: '类型', dataIndex: 'data_type', width: 80, render: (t: string) => <Tag>{TYPE_LABELS[t] ?? t}</Tag> },
    { title: '范围', width: 120, render: (_, p) => formatRange(p) || <Text type="secondary">-</Text> },
    {
      title: '当前值',
      width: 120,
      render: (_, p) => current[`${p.device_id}\u001f${p.key}`] ?? <Text type="secondary">-</Text>,
    },
    {
      title: '写入',
      render: (_, p) => {
        const id = pointId(p);
        const value = inputs[id];
        const setValue = (v: InputValue) => setInputs((s) => ({ ...s, [id]: v }));
        const parsed = parseWriteValue(p, p.data_type === 'bool' ? (value ?? false) : value);
        let editor: React.ReactNode;
        switch (p.data_type) {
          case 'bool':
            editor = <Switch checkedChildren="开" unCheckedChildren="关" checked={value === true} onChange={setValue} disabled={!writable} />;
            break;
          case 'string':
            editor = <Input style={{ width: 200 }} value={value as string | undefined} onChange={(e) => setValue(e.target.value)} disabled={!writable} />;
            break;
          default:
            editor = (
              <InputNumber
                style={{ width: 160 }}
                value={value as number | null | undefined}
                min={p.min}
                max={p.max}
                precision={p.data_type === 'int' ? 0 : undefined}
                onChange={setValue}
                disabled={!writable}
              />
            );
        }
        return (
          <Space>
            {editor}
            <Popconfirm
              title="确认写入设备"
              description={parsed.ok ? `${p.device_id} / ${p.key} = ${describeValue(p, parsed.value)}` : undefined}
              disabled={!writable || !parsed.ok}
              onConfirm={() => parsed.ok && doWrite(p, parsed.value)}
              okText="写入"
              cancelText="取消"
            >
              <Tooltip title={!writable ? '需要操作员权限' : 'error' in parsed ? parsed.error : undefined}>
                <Button type="primary" icon={<SendOutlined />} loading={writing === id} disabled={!writable || !parsed.ok}>
                  写入
                </Button>
              </Tooltip>
            </Popconfirm>
          </Space>
        );
      },
    },
    { title: '适配器', dataIndex: 'adapter', width: 140, render: (a: string) => <Text type="secondary">{a}</Text> },
  ];

  return (
    <Card
      title="设备控制"
      extra={
        <Space>
          <Select allowClear placeholder="全部设备" style={{ width: 200 }} value={device} onChange={setDevice}
            options={devices.map((d) => ({ value: d, label: d }))} />
          <Button icon={<ReloadOutlined />} onClick={() => void load()} loading={loading}>刷新</Button>
        </Space>
      }
    >
      <Space direction="vertical" style={{ width: '100%' }}>
        <Alert
          type="warning"
          showIcon
          message="写入会直接改变现场设备的状态，请确认后再操作。每次写入都会记录操作人和写入值。"
        />
        {!writable && <Alert type="info" showIcon message="当前账号只能查看，写入需要操作员（operator）或管理员权限。" />}
        <Table
          rowKey={(p) => pointId(p)}
          columns={columns}
          dataSource={shown}
          loading={loading}
          pagination={false}
          size="middle"
          locale={{
            emptyText: (
              <Empty description="没有可写的数据点。在适配器配置中给寄存器加上 writable: true 后才能写入。" />
            ),
          }}
        />
      </Space>
    </Card>
  );
};

export default ControlPage;
