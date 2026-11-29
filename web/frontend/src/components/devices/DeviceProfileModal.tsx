import { useEffect, useState } from 'react';
import { Alert, App, Button, Form, Modal, Select, Space, Spin, Typography } from 'antd';
import { DeleteOutlined, PlusOutlined } from '@ant-design/icons';
import { controlService, type DeviceDetail, type DeviceProfile } from '../../services/controlService';
import { errorMessage } from '../../utils/errors';
import DeviceMetadataFields from './DeviceMetadataFields';

export default function DeviceProfileModal({ device, onClose, onSaved }: { device: DeviceDetail; onClose: () => void; onSaved: () => void }) {
  const { message } = App.useApp();
  const [form] = Form.useForm<DeviceProfile>();
  const [loaded, setLoaded] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [revision, setRevision] = useState(0);
  const [reload, setReload] = useState(0);
  const [users, setUsers] = useState<{ id: string; username: string }[]>([]);
  const { adapter, device_id } = device;

  useEffect(() => {
    const abort = new AbortController();
    const id = { adapter, device_id };
    Promise.all([controlService.profile(id, abort.signal), controlService.operators(abort.signal)])
      .then(([profile, operators]) => {
        if (abort.signal.aborted) return;
        form.setFieldsValue({ ...profile, grants: profile.grants.map((g) => ({ ...g, keys: g.keys ?? [] })) });
        setRevision(profile.revision);
        setUsers(operators);
        setLoaded(true);
      })
      .catch((err: unknown) => {
        if (abort.signal.aborted) return;
        setError(errorMessage(err, '加载设备台账失败'));
      });
    return () => abort.abort();
  }, [adapter, device_id, form, reload]);

  const pointOptions = (device.points ?? []).filter((p) => p.writable).map((p) => ({ label: p.key, value: p.key }));
  const save = async (values: DeviceProfile) => {
    setSaving(true);
    setError('');
    try {
      await controlService.saveProfile({ adapter, device_id }, { ...values, revision, grants: values.grants ?? [] });
      message.success('设备已更新');
      onSaved();
    } catch (err) {
      setError(errorMessage(err, '保存设备台账失败'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal
      title="编辑设备"
      open
      width={660}
      onCancel={onClose}
      closable={!saving}
      keyboard={!saving}
      maskClosable={false}
      okText="保存"
      cancelText="取消"
      okButtonProps={{ disabled: !loaded }}
      cancelButtonProps={{ disabled: saving }}
      confirmLoading={saving}
      onOk={() => form.submit()}
    >
      <Typography.Text type="secondary">{adapter} / {device_id}</Typography.Text>
      {error && <Alert className="device-message" showIcon type="error" message={error}
        action={<Button size="small" onClick={() => { setError(''); setLoaded(false); setReload((v) => v + 1); }}>重新加载</Button>} />}
      {!loaded && !error && <Spin />}
      <Form form={form} layout="vertical" onFinish={(v) => void save(v)} style={{ display: loaded ? undefined : 'none', marginTop: 12 }}>
        <DeviceMetadataFields />
        <Typography.Title level={5}>控制授权</Typography.Title>
        <Typography.Paragraph type="secondary">
          操作员和平台控制账号需要授权才能下发命令。授权时留空点位表示允许控制整台设备的可写点位。
        </Typography.Paragraph>
        <Form.List name="grants">
          {(fields, { add, remove }) => (
            <Space direction="vertical" style={{ width: '100%' }}>
              {fields.map((field) => (
                <div className="device-grant" key={field.key}>
                  <Form.Item name={[field.name, 'user_id']} label="授权账号" rules={[{ required: true, message: '请选择账号' }]}>
                    <Select showSearch optionFilterProp="label"
                      options={users.map((u) => ({ value: u.id, label: u.username }))} />
                  </Form.Item>
                  <Form.Item name={[field.name, 'keys']} label="可控制点位">
                    <Select mode="multiple" options={pointOptions} placeholder="整台设备" />
                  </Form.Item>
                  <Button aria-label="移除授权" danger icon={<DeleteOutlined />} onClick={() => remove(field.name)} />
                </div>
              ))}
              <Button icon={<PlusOutlined />} disabled={!users.length || !pointOptions.length} onClick={() => add({ keys: [] })}>添加授权</Button>
              {!users.length && <Typography.Text type="secondary">当前没有操作员或平台控制账号。</Typography.Text>}
            </Space>
          )}
        </Form.List>
      </Form>
    </Modal>
  );
}
