import { useCallback, useEffect, useState } from 'react';
import { Alert, Badge, Button, Form, Input } from 'antd';
import { LockOutlined, ReloadOutlined, UserOutlined } from '@ant-design/icons';
import { Navigate } from 'react-router-dom';
import { authService } from '../services/authService';
import { useAuthStore } from '../store/authStore';
import { asHttpError } from '../utils/errors';

interface LoginCredentials {
  username: string;
  password: string;
}

export default function Login() {
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [backendStatus, setBackendStatus] = useState<'checking' | 'online' | 'offline'>('checking');
  const isAuthenticated = useAuthStore((state) => state.isAuthenticated);

  const checkBackend = useCallback(async () => {
    setBackendStatus('checking');
    try {
      const response = await fetch('/health', { cache: 'no-store', signal: AbortSignal.timeout(5000) });
      const health = await response.json() as { status?: string };
      const isGatewayResponse = (response.ok || response.status === 503) &&
        ['ok', 'healthy', 'degraded', 'unhealthy'].includes(health.status ?? '');
      setBackendStatus(isGatewayResponse ? 'online' : 'offline');
    } catch {
      setBackendStatus('offline');
    }
  }, []);

  useEffect(() => {
    void checkBackend();
  }, [checkBackend]);

  const onFinish = async (values: LoginCredentials) => {
    setLoading(true);
    setError(null);
    try {
      await authService.login(values);
      if (!useAuthStore.getState().isAuthenticated) setError('登录状态未建立，请重试。');
    } catch (cause) {
      const err = asHttpError(cause);
      if (err.response?.status === 401) {
        setError('用户名或密码错误。');
      } else if (!err.response || [502, 503, 504].includes(err.response.status)) {
        setError('无法连接网关，请检查服务后重试。');
        void checkBackend();
      } else {
        setError(err.response.data?.message || '登录失败，请重试。');
      }
    } finally {
      setLoading(false);
    }
  };

  if (isAuthenticated) return <Navigate to="/" replace />;

  return (
    <main className="login-page">
      <section className="login-shell" aria-label="麦恩数驿登录">
        <div className="login-brand-panel">
          <div className="login-brand">
            <img src="/logo-mark.svg" alt="" width={54} height={54} />
            <div><strong>麦恩数驿</strong><span>Maien Relay</span></div>
          </div>
          <div className="login-signal-lines" aria-hidden="true"><span /><span /><span /><span /></div>
          <p>物联网数据网关</p>
        </div>
        <div className="login-form-panel">
          <h1>登录网关</h1>
          <div className="login-endpoint">
            <Badge status={backendStatus === 'online' ? 'success' : backendStatus === 'offline' ? 'error' : 'processing'}
              text={backendStatus === 'online' ? '网关可访问' : backendStatus === 'offline' ? '网关暂不可访问' : '正在检查网关'} />
            {backendStatus === 'offline' && (
              <Button type="text" size="small" icon={<ReloadOutlined />} onClick={() => void checkBackend()}>重试</Button>
            )}
          </div>
          {error && <Alert className="login-alert" message={error} type="error" showIcon />}
          <Form name="login" layout="vertical" initialValues={{ username: 'admin' }}
            onFinish={onFinish} size="large" requiredMark={false}>
            <Form.Item name="username" label="用户名" rules={[{ required: true, message: '请输入用户名' }]}>
              <Input prefix={<UserOutlined />} autoComplete="username" />
            </Form.Item>
            <Form.Item name="password" label="密码" rules={[{ required: true, message: '请输入密码' }]}>
              <Input.Password prefix={<LockOutlined />} autoComplete="current-password" />
            </Form.Item>
            <Button type="primary" htmlType="submit" loading={loading} block>登录</Button>
          </Form>
        </div>
      </section>
    </main>
  );
}
