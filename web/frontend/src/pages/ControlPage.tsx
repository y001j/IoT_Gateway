import { useEffect, useState } from 'react';
import { Alert, App, Button, Card, Empty, Input, Pagination, Select, Tabs, Tag, Typography } from 'antd';
import { PlusOutlined, ReloadOutlined, RightOutlined } from '@ant-design/icons';
import { PageHeader } from '../components/layout/PageHeader';
import AddDeviceModal from '../components/devices/AddDeviceModal';
import ControlRecords from '../components/devices/ControlRecords';
import DeviceSimulators from '../components/devices/DeviceSimulators';
import DeviceDetails from '../components/devices/DeviceDetails';
import { deviceId, deviceStates, localTime, protocolLabels } from '../components/devices/deviceDisplay';
import { controlService, type DeviceIdentity, type DeviceStatus, type DeviceSummary } from '../services/controlService';
import { useAuthStore } from '../store/authStore';
import { canWrite } from '../utils/control';
import { errorMessage } from '../utils/errors';
import './DevicePage.css';

const PAGE_SIZE = 20;

export default function ControlPage() {
  const { message } = App.useApp();
  const [adding, setAdding] = useState(false);
  const role = useAuthStore((s) => s.user?.role);
  const isAdmin = role === 'admin' || role === 'administrator';
  const canControl = canWrite(role);
  const [tab, setTab] = useState('inventory');
  const [search, setSearch] = useState('');
  const [status, setStatus] = useState<DeviceStatus>();
  const [protocol, setProtocol] = useState<string>();
  const [target, setTarget] = useState<DeviceIdentity>();
  const [recordTarget, setRecordTarget] = useState<DeviceIdentity>();
  const [devices, setDevices] = useState<DeviceSummary[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [unavailable, setUnavailable] = useState(false);
  const [revision, setRevision] = useState(0);

  useEffect(() => {
    if (tab !== 'inventory') return;
    const abort = new AbortController();
    let timer: number;
    setLoading(true);
    const load = async () => {
      try {
        const data = await controlService.listDevices({ search, status, protocol, page, page_size: PAGE_SIZE }, abort.signal);
        if (abort.signal.aborted) return;
        setDevices(data.items);
        setTotal(data.total);
        if (page > 1 && (page - 1) * PAGE_SIZE >= data.total) setPage(Math.max(1, Math.ceil(data.total / PAGE_SIZE)));
        setUnavailable(!data.metadata_available);
        setError('');
      } catch (err) {
        if (!abort.signal.aborted) setError(errorMessage(err, '加载设备列表失败'));
      } finally {
        if (!abort.signal.aborted) {
          setLoading(false);
          timer = window.setTimeout(() => void load(), 10000);
        }
      }
    };
    void load();
    return () => { abort.abort(); window.clearTimeout(timer); };
  }, [tab, search, status, protocol, page, revision]);

  const refresh = () => setRevision((v) => v + 1);

  const inventory = (
    <Card size="small" loading={loading && !devices.length}>
      <div className="device-filters">
        <Input.Search aria-label="搜索设备" placeholder="搜索名称、设备 ID、实例或位置" allowClear
          onSearch={(v) => { setSearch(v.trim()); setPage(1); }} />
        <Select allowClear value={protocol} placeholder="全部协议" aria-label="按协议筛选"
          options={Object.entries(protocolLabels).map(([value, label]) => ({ value, label }))}
          onChange={(v) => { setProtocol(v); setPage(1); }} />
        <Select allowClear value={status} placeholder="全部状态" aria-label="按设备状态筛选"
          options={Object.entries(deviceStates).map(([value, s]) => ({ value, label: s.label }))}
          onChange={(v) => { setStatus(v); setPage(1); }} />
        <Button icon={<ReloadOutlined />} onClick={refresh} loading={loading}>刷新</Button>
      </div>
      {error && <Alert showIcon type="error" className="device-message" message={error} />}
      {unavailable && <Alert showIcon type="warning" className="device-message" message="设备台账暂不可用，仍可查看采集数据。" />}
      {!error && !devices.length && <Empty description={search || status || protocol ? '没有符合筛选条件的设备' : '暂无设备。配置南向适配器或等待采集数据。'} />}
      <ul className="device-inventory">
        {devices.map((d) => (
          <li key={deviceId(d)}>
            <button type="button" className="device-row" onClick={() => setTarget({ adapter: d.adapter, device_id: d.device_id })}>
              <span className="device-name">
                <strong>{d.metadata.name || d.device_id}</strong>
                {d.simulated && <Tag color="geekblue" className="device-simulation-tag">模拟设备</Tag>}
                <small>{d.adapter} / {d.device_id}</small>
                {(d.metadata.location || d.metadata.group) && <small>{[d.metadata.location, d.metadata.group].filter(Boolean).join(' · ')}</small>}
              </span>
              <span className="device-state"><Tag color={deviceStates[d.status].color}>{deviceStates[d.status].label}</Tag>
                <small>{protocolLabels[d.protocol] || d.protocol}</small></span>
              <span className="device-time"><small>最近采集</small>{localTime(d.last_seen)}</span>
              <span className="device-count">{d.point_count} 个点位<small>{d.writable_count} 个可写</small></span>
              <RightOutlined aria-hidden className="device-chevron" />
            </button>
          </li>
        ))}
      </ul>
      {total > 0 && <div className="device-pagination"><Pagination current={page} pageSize={PAGE_SIZE} total={total} showSizeChanger={false}
        showTotal={(n) => `共 ${n} 台设备`} onChange={setPage} responsive /></div>}
    </Card>
  );

  return (
    <section className="device-page">
      <PageHeader title="设备管理" description="管理设备，查看采集状态、点位和控制结果"
        actions={isAdmin && tab === 'inventory' && <Button type="primary" icon={<PlusOutlined aria-hidden />}
          disabled={unavailable} onClick={() => setAdding(true)}>新增设备</Button>} />
      {canControl ? <Tabs activeKey={tab} onChange={(key) => { setTab(key); setRecordTarget(undefined); }} items={[
        { key: 'inventory', label: '设备列表', children: inventory },
        ...(isAdmin ? [{ key: 'simulators', label: '设备模拟器', children: tab === 'simulators' && <DeviceSimulators /> }] : []),
        { key: 'records', label: '控制记录', children: tab === 'records' && <>
          {recordTarget && <div className="device-detail-bar">
            <Typography.Text>{recordTarget.adapter} / {recordTarget.device_id}</Typography.Text>
            <Button type="link" onClick={() => setRecordTarget(undefined)}>查看全部设备的记录</Button>
          </div>}
          <ControlRecords key={recordTarget ? deviceId(recordTarget) : 'all'} target={recordTarget} isAdmin={isAdmin} />
        </> },
      ]} /> : inventory}
      {adding && <AddDeviceModal onClose={() => setAdding(false)} onAdded={(d) => {
        setAdding(false);
        setTarget({ adapter: d.adapter, device_id: d.device_id });
        refresh();
        message.success('设备已添加');
      }} />}
      {target && <DeviceDetails key={deviceId(target)} target={target} canControl={canControl} isAdmin={isAdmin}
        onClose={() => setTarget(undefined)} onChanged={refresh}
        onRecords={(id) => { setRecordTarget(id); setTab('records'); setTarget(undefined); }} />}
    </section>
  );
}
