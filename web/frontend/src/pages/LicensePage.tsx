import { useCallback, useEffect, useState } from 'react';
import { Alert, App, Button, Card, Descriptions, Input, Popconfirm, Space, Tag, Typography } from 'antd';
import { CopyOutlined, DeleteOutlined, ReloadOutlined, UploadOutlined } from '@ant-design/icons';
import { PageHeader } from '../components/layout/PageHeader';
import { licenseService } from '../services/licenseService';
import { errorMessage } from '../utils/errors';
import { cleanLicenseInput, daysUntilExpiry, featureLabel, sourceLabel, type LicenseResult, type LicenseStatus } from '../utils/license';

const date = (iso?: string) => (iso ? new Date(iso).toLocaleDateString('zh-CN') : '—');

export default function LicensePage() {
  const { message } = App.useApp();
  const [status, setStatus] = useState<LicenseStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [input, setInput] = useState('');
  const [inputError, setInputError] = useState('');
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<LicenseResult | null>(null);

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    try {
      setStatus(await licenseService.status(signal));
    } catch (caught) {
      if (!signal?.aborted) message.error('获取授权状态失败：' + errorMessage(caught));
    } finally {
      setLoading(false);
    }
  }, [message]);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const copyMachineCode = async () => {
    if (!status?.machineCode) return;
    try {
      await navigator.clipboard.writeText(status.machineCode);
      message.success('机器码已复制');
    } catch {
      message.error('复制失败，请手动选择机器码');
    }
  };

  const doImport = async () => {
    const cleaned = cleanLicenseInput(input);
    if (cleaned.ok === false) {
      setInputError(cleaned.error);
      return;
    }
    setInputError('');
    setBusy(true);
    try {
      const res = await licenseService.importLicense(cleaned.token);
      setResult(res);
      setStatus(res.status);
      setInput('');
      if (res.effective) message.success('授权已导入并生效');
      else message.warning('授权已保存，但当前未生效');
    } catch (caught) {
      setInputError(errorMessage(caught, '导入失败'));
    } finally {
      setBusy(false);
    }
  };

  const doRemove = async () => {
    setBusy(true);
    try {
      const res = await licenseService.remove();
      setResult(res);
      setStatus(res.status);
      message.success('授权已移除');
    } catch (caught) {
      message.error('移除失败：' + errorMessage(caught));
    } finally {
      setBusy(false);
    }
  };

  const days = daysUntilExpiry(status?.expiresAt);
  const expiringSoon = status?.licensed && days !== undefined && days <= 30;

  return (
    <div>
      <PageHeader title="授权" description="查看商业授权状态，导入授权码（导入后立即生效，不需要重启）"
        actions={<Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>刷新</Button>} />

      <Space direction="vertical" size="large" style={{ width: '100%' }}>
        {status?.error && <Alert type="error" showIcon message="授权无法使用" description={status.error} />}
        {expiringSoon && <Alert type="warning" showIcon message={days !== undefined && days < 0 ? '授权已到期' : `授权将在 ${days} 天后到期`} description="到期后商业功能会自动停用，请联系发行方续期。" />}
        {status?.overridden && (
          <Alert type="info" showIcon message="当前授权来自环境变量或配置文件"
            description={`来源：${sourceLabel(status.source)}。它的优先级高于在这里导入的授权码：导入的授权码会保存，但要移除该来源并重启网关后才会使用。`} />
        )}

        <Card title="当前授权" loading={loading && !status}>
          <Descriptions column={{ xs: 1, md: 2 }} size="small">
            <Descriptions.Item label="状态">
              {status?.licensed ? <Tag color="success">商业版</Tag> : <Tag>社区版（未授权）</Tag>}
            </Descriptions.Item>
            <Descriptions.Item label="客户">{status?.customer || '—'}</Descriptions.Item>
            <Descriptions.Item label="授权编号">{status?.id || '—'}</Descriptions.Item>
            <Descriptions.Item label="有效期">
              {status?.id ? `${date(status.issuedAt)} 至 ${status.expiresAt ? date(status.expiresAt) : '永久'}` : '—'}
            </Descriptions.Item>
            <Descriptions.Item label="包含功能">
              {status?.features.length ? status.features.map((f) => <Tag key={f}>{featureLabel(f)}</Tag>) : '—'}
            </Descriptions.Item>
            <Descriptions.Item label="绑定机器">{status?.id ? (status.machineBound ? '是' : '否') : '—'}</Descriptions.Item>
            <Descriptions.Item label="授权来源">{status?.source ? sourceLabel(status.source) : '—'}</Descriptions.Item>
            <Descriptions.Item label="授权文件">{status?.file || '—'}</Descriptions.Item>
          </Descriptions>
          {status?.id && !status.overridden && (
            <Popconfirm title="移除授权？" description="商业功能会自动停用。" okText="移除" cancelText="取消" okButtonProps={{ danger: true }} onConfirm={() => void doRemove()}>
              <Button danger icon={<DeleteOutlined />} loading={busy} style={{ marginTop: 12 }}>移除授权</Button>
            </Popconfirm>
          )}
        </Card>

        <Card title="本机机器码">
          <Typography.Paragraph type="secondary">申请绑定机器的授权时，把机器码提供给发行方。</Typography.Paragraph>
          <Space>
            <Typography.Text code copyable={false} style={{ fontSize: 16 }}>{status?.machineCode || '无法获取'}</Typography.Text>
            <Button icon={<CopyOutlined />} disabled={!status?.machineCode} onClick={() => void copyMachineCode()}>复制</Button>
          </Space>
        </Card>

        <Card title="导入授权码">
          <Input.TextArea rows={4} value={input} placeholder="粘贴授权码（MAIEN1.…）；换行和空格会被忽略" aria-label="授权码"
            status={inputError ? 'error' : undefined} onChange={(e) => { setInput(e.target.value); setInputError(''); }} />
          {inputError && <Typography.Text type="danger" role="alert">{inputError}</Typography.Text>}
          <div style={{ marginTop: 12 }}>
            <Button type="primary" icon={<UploadOutlined />} loading={busy} onClick={() => void doImport()}>导入</Button>
          </div>
          {result && result.notes.length > 0 && (
            <Alert style={{ marginTop: 12 }} type={result.effective ? 'success' : 'warning'} showIcon
              message={result.replaced ? `已替换授权 ${result.replaced}` : '导入完成'}
              description={<ul style={{ margin: 0, paddingLeft: 18 }}>{result.notes.map((n) => <li key={n}>{n}</li>)}</ul>} />
          )}
        </Card>
      </Space>
    </div>
  );
}
