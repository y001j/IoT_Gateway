import { useEffect, useId, useState } from 'react';
import { Alert, App, Button, Descriptions, Drawer, Empty, Grid, Input, Modal, Pagination, Select, Space, Spin, Table, Tag, Typography } from 'antd';
import { DeleteOutlined, EditOutlined, ReloadOutlined, SendOutlined } from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import { controlService, type CommandStatus, type ControlRecord, type DeviceDetail, type DeviceIdentity, type DevicePoint } from '../../services/controlService';
import { asHttpError, errorMessage } from '../../utils/errors';
import { formatPointValue } from '../../utils/history';
import { describeValue, formatRange, parseWriteValue } from '../../utils/control';
import { commandStates, deviceId, deviceStates, localTime, protocolLabels } from './deviceDisplay';
import DeviceProfileModal from './DeviceProfileModal';

const pointTypes: Record<string, string> = { bool: '开关', int: '整数', float: '数值', string: '文本' };

interface Props {
  target: DeviceIdentity;
  isAdmin: boolean;
  canControl: boolean;
  onClose: () => void;
  onChanged: () => void;
  onRecords: (id: DeviceIdentity) => void;
}

function displayValue(value: unknown, name: string) {
  if (typeof value === 'boolean') return value ? '开（true）' : '关（false）';
  return value === '' ? '（空字符串）' : formatPointValue(value, name) || '—';
}

function TargetValue({ point, id, onClose, onComplete }: {
  point: DevicePoint;
  id: DeviceIdentity;
  onClose: () => void;
  onComplete: (outcome: { status: CommandStatus; record?: ControlRecord; error?: string }) => void;
}) {
  const [value, setValue] = useState<string | boolean>();
  const [sending, setSending] = useState(false);
  const parsed = parseWriteValue(point, value);
  const send = async () => {
    if (!parsed.ok || sending) return;
    setSending(true);
    try {
      const record = await controlService.write({ ...id, key: point.key }, parsed.value);
      onComplete({ record, status: record.status });
    } catch (err) {
      const response = asHttpError(err).response;
      const record = response?.data?.data as ControlRecord | undefined;
      onComplete({ record, status: record?.status ?? (response?.status && response.status < 500 ? 'failed' : 'unknown'), error: errorMessage(err, '命令提交失败') });
    }
  };

  return (
    <Modal open title="确认写入设备" onCancel={onClose} closable={!sending} keyboard={!sending} maskClosable={false}
      okText="确认下发" cancelText="取消" onOk={() => void send()} confirmLoading={sending}
      okButtonProps={{ disabled: !parsed.ok }} cancelButtonProps={{ disabled: sending }}>
      <Alert showIcon type="warning" message="下发命令会改变设备状态，请核对目标和值。" />
      <Descriptions size="small" column={1} className="device-message" items={[
        { label: '适配器实例', children: id.adapter },
        { label: '设备 ID', children: id.device_id },
        { label: '点位', children: point.key },
        { label: '最近采集', children: point.sample ? `${displayValue(point.sample.value, point.key)} · ${localTime(point.sample.timestamp)}${point.stale ? '（已过期）' : ''}` : '暂无数据' },
      ]} />
      <label className="device-input-label" htmlFor="command-target-value">目标值 {formatRange(point) && `（${formatRange(point)}）`}</label>
      {point.data_type === 'bool'
        ? <Select id="command-target-value" style={{ width: '100%' }} placeholder="选择开或关" disabled={sending}
            options={[{ value: 'on', label: '开' }, { value: 'off', label: '关' }]}
            onChange={(v: string) => setValue(v === 'on')} />
        : <Input id="command-target-value" disabled={sending} value={typeof value === 'string' ? value : ''}
            onChange={(e) => setValue(e.target.value)} inputMode={point.data_type === 'int' ? 'numeric' : point.data_type === 'float' ? 'decimal' : 'text'} />}
      {value !== undefined && <Typography.Paragraph className="device-message" type={parsed.ok ? 'secondary' : 'danger'}>
        {parsed.ok ? `将写入 ${describeValue(point, parsed.value)}` : 'error' in parsed ? parsed.error : ''}
      </Typography.Paragraph>}
    </Modal>
  );
}

export default function DeviceDetails({ target, isAdmin, canControl, onClose, onChanged, onRecords }: Props) {
  const { message } = App.useApp();
  const screens = Grid.useBreakpoint();
  const titleId = useId();
  const [device, setDevice] = useState<DeviceDetail>();
  const [error, setError] = useState('');
  const [revision, setRevision] = useState(0);
  const [editing, setEditing] = useState(false);
  const [deleteVersion, setDeleteVersion] = useState<number>();
  const [deleting, setDeleting] = useState(false);
  const [deleteError, setDeleteError] = useState('');
  const [writePoint, setWritePoint] = useState<DevicePoint>();
  const [outcome, setOutcome] = useState<{ status: CommandStatus; record?: ControlRecord; error?: string }>();
  const { adapter, device_id } = target;

  useEffect(() => {
    const abort = new AbortController();
    let timer: number;
    const load = async () => {
      try {
        const result = await controlService.device({ adapter, device_id }, abort.signal);
        if (!abort.signal.aborted) {
          setDevice(result);
          setError('');
        }
      } catch (err) {
        if (!abort.signal.aborted) setError(errorMessage(err, '读取设备详情失败'));
      } finally {
        if (!abort.signal.aborted) timer = window.setTimeout(() => void load(), 5000);
      }
    };
    void load();
    return () => { abort.abort(); window.clearTimeout(timer); };
  }, [adapter, device_id, revision]);

  const remove = async () => {
    if (deleteVersion === undefined || deleting) return;
    setDeleting(true);
    setDeleteError('');
    try {
      await controlService.deleteDevice(target, deleteVersion);
      message.success('设备已删除');
      onChanged();
      onClose();
    } catch (err) {
      setDeleteError(errorMessage(err, '删除设备失败'));
      setRevision((v) => v + 1);
    } finally {
      setDeleting(false);
    }
  };

  const pointQuality = (p: DevicePoint) => <>
    {p.sample?.quality !== undefined && p.sample.quality !== 0 && <Tag color="warning">质量码 {p.sample.quality}</Tag>}
    {p.sample && p.stale && <Tag color="warning">数据已过期</Tag>}
  </>;
  const pointOperation = (p: DevicePoint) => {
    if (!p.writable) return <Typography.Text type="secondary">只读</Typography.Text>;
    if (!p.can_write) return <Typography.Text type="secondary">{device?.status === 'stopped' ? '已停止' : '无写入权限'}</Typography.Text>;
    return <Button size="small" icon={<SendOutlined aria-hidden />} disabled={Boolean(error)} onClick={() => setWritePoint(p)}>写入</Button>;
  };
  const columns: ColumnsType<DevicePoint> = [
    { title: '数据点', dataIndex: 'key', width: 170, render: (key: string, p) => <Space size={0} direction="vertical">
      <strong>{key}</strong>
      {p.description && <Typography.Text type="secondary">{p.description}</Typography.Text>}
      <Typography.Text type="secondary">{pointTypes[p.data_type] ?? p.data_type}</Typography.Text>
    </Space> },
    { title: '最近值', width: 135, render: (_, p) => <span className="device-value">{p.sample ? displayValue(p.sample.value, p.key) : '—'}</span> },
    { title: '采集时间', width: 195, render: (_, p) => <Space size={2} direction="vertical">
      <span>{localTime(p.sample?.timestamp)}</span>
      {pointQuality(p)}
    </Space> },
    { title: '操作', width: 128, render: (_, p) => pointOperation(p) },
  ];
  const result = outcome?.record;
  const points = device?.points ?? [];
  const [pointPage, setPointPage] = useState(1);
  const shownPointPage = Math.min(pointPage, Math.max(1, Math.ceil(points.length / 12)));

  return (
    <Drawer open width="min(760px, 100vw)" aria-labelledby={titleId}
      title={<span id={titleId}>{device?.metadata.name || device_id}</span>} onClose={writePoint || editing || deleteVersion !== undefined ? undefined : onClose}
      extra={<Button aria-label="刷新设备详情" icon={<ReloadOutlined />} onClick={() => setRevision((v) => v + 1)} />}>
      {error && <Alert showIcon type="error" className="device-message" message={error} />}
      {!device && !error && <Spin />}
      {device && <>
        <div className="device-detail-bar">
          {device.simulated && <Tag color="geekblue">模拟设备</Tag>}
          <Tag color={deviceStates[device.status].color}>{deviceStates[device.status].label}</Tag>
          <Typography.Text type="secondary">{protocolLabels[device.protocol] ?? device.protocol}</Typography.Text>
          {canControl && <Button onClick={() => onRecords(target)}>查看控制记录</Button>}
          {isAdmin && <>
            <Button icon={<EditOutlined aria-hidden />} disabled={Boolean(error)} onClick={() => setEditing(true)}>编辑设备</Button>
            <Button danger icon={<DeleteOutlined aria-hidden />} disabled={Boolean(error)}
              onClick={() => { setDeleteError(''); setDeleteVersion(device.revision); }}>删除设备</Button>
          </>}
        </div>
        <Descriptions size="small" className="device-description" column={{ xs: 1, sm: 2 }} items={[
          { label: '适配器实例', children: device.adapter },
          { label: '设备 ID', children: device.device_id },
          { label: '位置', children: device.metadata.location || '—' },
          { label: '分组', children: device.metadata.group || '—' },
          ...(device.metadata.notes ? [{ label: '备注', span: 2, children: device.metadata.notes }] : []),
        ]} />
        {outcome && <Alert showIcon closable onClose={() => setOutcome(undefined)} className="device-message"
          type={outcome.status === 'verified' ? 'success' : outcome.status === 'failed' ? 'error' : outcome.status === 'acknowledged' ? 'info' : 'warning'}
          message={`${commandStates[outcome.status].label}${result?.id ? ` · 记录 #${result.id}` : ''}`}
          description={<Space size={2} direction="vertical">
            {result?.read_at && <span>读回 {String(result.read_value)} · {localTime(result.read_at)}</span>}
            {(outcome.error || result?.detail) && <span>{[outcome.error, result?.detail].filter(Boolean).join('。')}</span>}
            {outcome.status === 'unknown' && <span>先检查设备的最新值和控制记录，再决定是否重新下发。</span>}
          </Space>} />}
        {screens.sm === false ? (
          points.length ? <>
            <ul className="device-inventory">
              {points.slice((shownPointPage - 1) * 12, shownPointPage * 12).map((p) => (
                <li className="device-point-mobile" key={p.key}>
                  <div className="device-point-heading"><strong>{p.key}</strong>{pointOperation(p)}</div>
                  {p.description && <Typography.Text type="secondary">{p.description}</Typography.Text>}
                  <span className="device-value">{p.sample ? displayValue(p.sample.value, p.key) : '—'}</span>
                  <Typography.Text type="secondary">{pointTypes[p.data_type] ?? p.data_type} · {localTime(p.sample?.timestamp)}</Typography.Text>
                  <div>{pointQuality(p)}</div>
                </li>
              ))}
            </ul>
            {points.length > 12 && <Pagination current={shownPointPage} total={points.length} pageSize={12} size="small"
              showSizeChanger={false} onChange={setPointPage} />}
          </> : <Empty description="暂无采集点位" />
        ) : <Table rowKey="key" size="small" scroll={{ x: 628 }} columns={columns} dataSource={points}
          pagination={{ pageSize: 12, hideOnSinglePage: true }} locale={{ emptyText: <Empty description="暂无采集点位" /> }} />}
      </>}
      {deleteVersion !== undefined && <Modal open title="删除设备" maskClosable={false} closable={!deleting}
        keyboard={!deleting} onCancel={() => setDeleteVersion(undefined)} cancelButtonProps={{ disabled: deleting }}
        okText="删除" cancelText="取消" okButtonProps={{ danger: true, disabled: !!deleteError }}
        confirmLoading={deleting} onOk={() => void remove()}>
        <Typography.Paragraph strong>{device?.metadata.name || device_id} · {adapter} / {device_id}</Typography.Paragraph>
        <Typography.Paragraph>设备将从清单移除，名称、备注和控制授权会被清除。采集配置及历史记录会保留。</Typography.Paragraph>
        {deleteError && <Alert showIcon className="device-message" type="error" message={deleteError} />}
      </Modal>}
      {editing && device && <DeviceProfileModal key={deviceId(device)} device={device} onClose={() => setEditing(false)}
        onSaved={() => { setEditing(false); setRevision((v) => v + 1); onChanged(); }} />}
      {writePoint && <TargetValue key={writePoint.key} id={target} point={writePoint} onClose={() => setWritePoint(undefined)}
        onComplete={(result) => { setOutcome(result); setWritePoint(undefined); setRevision((v) => v + 1); onChanged(); }} />}
    </Drawer>
  );
}
