import { useCallback, useEffect, useRef, useState } from 'react';
import { Alert, App, Button, Card, Descriptions, Popconfirm, Progress, Space, Table, Tag, Typography } from 'antd';
import { DeleteOutlined, ReloadOutlined, RollbackOutlined, UploadOutlined } from '@ant-design/icons';
import { PageHeader } from '../components/layout/PageHeader';
import { upgradeService } from '../services/upgradeService';
import { errorMessage } from '../utils/errors';
import { applyOutcome, checkUploadFiles, formatSize, kindLabel, phaseLabel, type UpgradeStatus } from '../utils/upgrade';

const time = (iso?: string) => (iso ? new Date(iso).toLocaleString('zh-CN') : '—');
const unixTime = (s: number) => (s > 0 ? new Date(s * 1000).toLocaleString('zh-CN') : '—');

interface Applying {
  kind: 'upgrade' | 'rollback';
  version: string;
  /** 提交申请前上一次结果的完成时间 */
  after: number;
  startedAt: number;
}

const POLL_MS = 3000;
// 升级包安装、重启和健康检查通常几分钟内完成；超过这个时间不再等待，让用户自己查看
const GIVE_UP_MS = 15 * 60 * 1000;

export default function UpgradePage() {
  const { message, modal } = App.useApp();
  const [status, setStatus] = useState<UpgradeStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [bundle, setBundle] = useState<File | null>(null);
  const [signature, setSignature] = useState<File | null>(null);
  const [fileError, setFileError] = useState('');
  const [uploading, setUploading] = useState(false);
  const [progress, setProgress] = useState(0);
  const [busy, setBusy] = useState(false);
  const [applying, setApplying] = useState<Applying | null>(null);
  const [gatewayDown, setGatewayDown] = useState(false);
  const [notice, setNotice] = useState<{ type: 'success' | 'error' | 'warning'; text: string } | null>(null);
  const bundleInput = useRef<HTMLInputElement>(null);
  const sigInput = useRef<HTMLInputElement>(null);

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    try {
      setStatus(await upgradeService.status(signal));
    } catch (caught) {
      if (!signal?.aborted) message.error('获取升级状态失败：' + errorMessage(caught));
    } finally {
      setLoading(false);
    }
  }, [message]);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  // 升级时网关会重启，接口短暂不可达：持续轮询，直到版本变化或 status.json 报告失败
  useEffect(() => {
    if (!applying) return;
    let stopped = false;
    const tick = async () => {
      try {
        const next = await upgradeService.status();
        if (stopped || !next) return;
        setGatewayDown(false);
        setStatus(next);
        const outcome = applyOutcome(next, applying.kind, applying.version, applying.after);
        if (outcome.state === 'waiting') {
          if (Date.now() - applying.startedAt > GIVE_UP_MS) {
            setApplying(null);
            setNotice({ type: 'warning', text: '等待超时：请在设备上查看 maien-gatewayctl 的输出和 status.json' });
          }
          return;
        }
        setApplying(null);
        setNotice({ type: outcome.state === 'succeeded' ? 'success' : 'error', text: outcome.message });
      } catch {
        if (!stopped) setGatewayDown(true);
      }
    };
    const timer = window.setInterval(() => void tick(), POLL_MS);
    return () => {
      stopped = true;
      window.clearInterval(timer);
    };
  }, [applying]);

  const pick = (which: 'bundle' | 'signature', file: File | null) => {
    const nextBundle = which === 'bundle' ? file : bundle;
    const nextSig = which === 'signature' ? file : signature;
    if (which === 'bundle') setBundle(file);
    else setSignature(file);
    setFileError(nextBundle && nextSig ? checkUploadFiles(nextBundle, nextSig) : '');
  };

  const doUpload = async () => {
    const problem = checkUploadFiles(bundle, signature);
    if (problem || !bundle || !signature) {
      setFileError(problem);
      return;
    }
    setFileError('');
    setUploading(true);
    setProgress(0);
    setNotice(null);
    try {
      const staged = await upgradeService.upload(bundle, signature, setProgress);
      message.success(`升级包已通过校验：${staged?.version ?? ''}`);
      setBundle(null);
      setSignature(null);
      if (bundleInput.current) bundleInput.current.value = '';
      if (sigInput.current) sigInput.current.value = '';
      await load();
    } catch (caught) {
      setFileError(errorMessage(caught, '上传失败'));
    } finally {
      setUploading(false);
    }
  };

  const discard = async () => {
    setBusy(true);
    try {
      await upgradeService.discard();
      message.success('已丢弃待安装的升级包');
      await load();
    } catch (caught) {
      message.error('丢弃失败：' + errorMessage(caught));
    } finally {
      setBusy(false);
    }
  };

  const submit = async (kind: 'upgrade' | 'rollback', version: string) => {
    setBusy(true);
    setNotice(null);
    const after = status?.last?.finishedAt ?? 0;
    try {
      if (kind === 'upgrade') await upgradeService.apply(version);
      else await upgradeService.rollback(version);
      setApplying({ kind, version, after, startedAt: Date.now() });
    } catch (caught) {
      message.error(`${kind === 'upgrade' ? '升级' : '回退'}申请失败：` + errorMessage(caught));
      await load();
    } finally {
      setBusy(false);
    }
  };

  const confirmApply = () => {
    if (!status?.staged) return;
    const version = status.staged.version;
    modal.confirm({
      title: `升级到 ${version}？`,
      content: '网关会重启，采集会中断数十秒。新版本启动失败时会自动回到当前版本。请确认已做好备份。',
      okText: '开始升级',
      cancelText: '取消',
      onOk: () => submit('upgrade', version),
    });
  };

  const canOperate = !!status?.supported && !!status.licensed && !status.pending && !applying;
  const staged = status?.staged;

  return (
    <div>
      <PageHeader title="升级" description="上传签名升级包，由网关验签后安装、重启并检查；失败自动回退"
        actions={<Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>刷新</Button>} />

      <Space direction="vertical" size="large" style={{ width: '100%' }}>
        {notice && <Alert type={notice.type} showIcon closable message={notice.text} onClose={() => setNotice(null)} />}
        {applying && (
          <Alert type="info" showIcon
            message={`正在${kindLabel(applying.kind)}到 ${applying.version}…`}
            description={gatewayDown ? '网关正在重启，连接暂时中断，页面会自动重试，请不要关闭。' : '申请已提交，等待系统服务处理。'} />
        )}
        {status && !status.supported && <Alert type="warning" showIcon message="当前部署不支持在线升级" description={status.reason} />}
        {status && !status.licensed && <Alert type="warning" showIcon message="授权不允许使用在线升级" description={status.licenseReason || '请在授权页导入包含 upgrade 功能的授权。'} />}

        <Card title="当前版本" loading={loading && !status}>
          <Descriptions column={{ xs: 1, md: 2 }} size="small">
            <Descriptions.Item label="运行版本"><Tag color="blue">{status?.currentVersion || '—'}</Tag></Descriptions.Item>
            <Descriptions.Item label="目标架构">{status?.target || '—'}</Descriptions.Item>
            <Descriptions.Item label="上次操作" span={2}>
              {status?.last ? (
                <span>
                  {kindLabel(status.last.kind)} {status.last.version}{' '}
                  <Tag color={status.last.phase === 'succeeded' ? 'success' : status.last.phase === 'failed' ? 'error' : 'processing'}>{phaseLabel(status.last.phase)}</Tag>
                  {status.last.finishedAt > 0 && <Typography.Text type="secondary">{unixTime(status.last.finishedAt)}</Typography.Text>}
                  {status.last.message && <div><Typography.Text type="secondary">{status.last.message}</Typography.Text></div>}
                </span>
              ) : '—'}
            </Descriptions.Item>
          </Descriptions>
        </Card>

        <Card title="上传升级包">
          <Typography.Paragraph type="secondary">
            选择升级包（.tar.gz）和对应的签名文件（.sig）。网关会用设备上的升级公钥验签，并核对版本和 CPU 架构，通过后才会成为待安装包。
          </Typography.Paragraph>
          <Space direction="vertical" size="small">
            <label>升级包：<input ref={bundleInput} type="file" accept=".gz,.tgz" aria-label="升级包" disabled={!canOperate || uploading}
              onChange={(e) => pick('bundle', e.target.files?.[0] ?? null)} /></label>
            <label>签名文件：<input ref={sigInput} type="file" accept=".sig" aria-label="签名文件" disabled={!canOperate || uploading}
              onChange={(e) => pick('signature', e.target.files?.[0] ?? null)} /></label>
          </Space>
          {fileError && <div><Typography.Text type="danger" role="alert">{fileError}</Typography.Text></div>}
          {uploading && <Progress percent={progress} style={{ maxWidth: 480 }} />}
          <div style={{ marginTop: 12 }}>
            <Button type="primary" icon={<UploadOutlined />} loading={uploading} disabled={!canOperate || !bundle || !signature} onClick={() => void doUpload()}>上传并校验</Button>
          </div>
        </Card>

        {staged && (
          <Card title="待安装的升级包">
            <Descriptions column={{ xs: 1, md: 2 }} size="small">
              <Descriptions.Item label="版本"><Tag color="green">{staged.version}</Tag></Descriptions.Item>
              <Descriptions.Item label="架构">{staged.target}</Descriptions.Item>
              <Descriptions.Item label="大小">{formatSize(staged.size)}</Descriptions.Item>
              <Descriptions.Item label="上传">{time(staged.uploadedAt)}{staged.uploadedBy ? `（${staged.uploadedBy}）` : ''}</Descriptions.Item>
              <Descriptions.Item label="SHA-256" span={2}><Typography.Text code style={{ wordBreak: 'break-all' }}>{staged.sha256}</Typography.Text></Descriptions.Item>
            </Descriptions>
            <Space style={{ marginTop: 12 }}>
              <Button type="primary" disabled={!canOperate} loading={busy} onClick={confirmApply}>安装并重启</Button>
              <Button icon={<DeleteOutlined />} disabled={!canOperate} loading={busy} onClick={() => void discard()}>丢弃</Button>
            </Space>
          </Card>
        )}

        <Card title="已安装的版本">
          <Table size="small" pagination={false} rowKey="version" locale={{ emptyText: '没有可回退的版本' }}
            dataSource={(status?.releases ?? []).map((version) => ({ version }))}
            columns={[
              { title: '版本', dataIndex: 'version', render: (v: string) => <>{v}{v === status?.currentVersion && <Tag color="blue" style={{ marginLeft: 8 }}>运行中</Tag>}</> },
              {
                title: '操作', key: 'action', width: 120,
                render: (_: unknown, row: { version: string }) => row.version === status?.currentVersion ? null : (
                  <Popconfirm title={`回退到 ${row.version}？`} description="网关会重启，采集会中断数十秒。" okText="回退" cancelText="取消" disabled={!canOperate}
                    onConfirm={() => void submit('rollback', row.version)}>
                    <Button size="small" icon={<RollbackOutlined />} disabled={!canOperate}>回退</Button>
                  </Popconfirm>
                ),
              },
            ]} />
        </Card>
      </Space>
    </div>
  );
}
