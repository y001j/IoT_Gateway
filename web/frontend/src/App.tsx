import React, { useEffect, Suspense, useState } from 'react';
import { BrowserRouter as Router, Routes, Route } from 'react-router-dom';
import { ConfigProvider, Spin, App as AntdApp } from 'antd';
import zhCN from 'antd/locale/zh_CN';
import { useAuthStore } from './store/authStore';
import ProtectedRoute from './components/router/ProtectedRoute';
import MainLayout from './components/layout/MainLayout';

// 使用React.lazy进行路由级别的代码分割
const Login = React.lazy(() => import('./pages/Login'));
const Dashboard = React.lazy(() => import('./pages/Dashboard'));
const PluginsPage = React.lazy(() => import('./pages/PluginsPage'));
const RulesPage = React.lazy(() => import('./pages/RulesPage'));
const SystemPage = React.lazy(() => import('./pages/SystemPage'));
const AlertsPage = React.lazy(() => import('./pages/AlertsPage').then(module => ({ default: module.AlertsPage })));
const MonitoringPage = React.lazy(() => import('./pages/MonitoringPage'));
const HistoryPage = React.lazy(() => import('./pages/HistoryPage'));
const ControlPage = React.lazy(() => import('./pages/ControlPage'));
const LicensePage = React.lazy(() => import('./pages/LicensePage'));
const UpgradePage = React.lazy(() => import('./pages/UpgradePage'));

import './App.css';

// 全局加载组件
const PageLoader = () => (
  <div style={{ 
    display: 'flex', 
    flexDirection: 'column',
    justifyContent: 'center', 
    alignItems: 'center', 
    height: '200px' 
  }}>
    <Spin size="large" />
    <div style={{ marginTop: '12px', color: '#666' }}>页面加载中...</div>
  </div>
);

// 应用初始化加载组件
const AppLoader = () => (
  <div style={{ 
    display: 'flex', 
    flexDirection: 'column',
    justifyContent: 'center', 
    alignItems: 'center', 
    height: '100vh',
    background: '#f0f2f5'
  }}>
    <Spin size="large" />
    <div style={{ marginTop: '16px', color: '#666', fontSize: '16px' }}>
      正在初始化应用...
    </div>
    <div style={{ marginTop: '8px', color: '#999', fontSize: '14px' }}>
      正在验证登录状态...
    </div>
  </div>
);

function App() {
  const { initialize, isInitialized } = useAuthStore();
  const [initError, setInitError] = useState<string | null>(null);

  useEffect(() => {
    const initAuth = async () => {
      try {
        console.log('🚀 开始初始化认证状态...');
        await initialize();
        console.log('✅ 认证状态初始化完成');
      } catch (error) {
        console.error('❌ 认证初始化失败:', error);
        setInitError('认证初始化失败，请刷新页面重试');
      }
    };

    initAuth();
  }, [initialize]);

  // 如果还在初始化中，显示加载页面
  if (!isInitialized) {
    if (initError) {
      return (
        <div style={{ 
          display: 'flex', 
          flexDirection: 'column',
          justifyContent: 'center', 
          alignItems: 'center', 
          height: '100vh',
          background: '#f0f2f5'
        }}>
          <div style={{ color: '#ff4d4f', marginBottom: '16px' }}>
            {initError}
          </div>
          <button 
            onClick={() => window.location.reload()} 
            style={{ padding: '8px 16px', cursor: 'pointer' }}
          >
            刷新页面
          </button>
        </div>
      );
    }
    return <AppLoader />;
  }

  return (
    <ConfigProvider 
      locale={zhCN}
      button={{ autoInsertSpace: false }}
      theme={{
        token: {
          colorPrimary: '#1554d1',
          colorInfo: '#1554d1',
          colorLink: '#1554d1',
          colorSuccess: '#147d62',
          colorText: '#15283e',
          colorTextSecondary: '#526479',
          colorBgLayout: '#f1f5f9',
          colorBorder: '#d4dfea',
          fontFamily: '"Aptos", "PingFang SC", "Microsoft YaHei", system-ui, sans-serif',
          borderRadius: 8,
          borderRadiusLG: 12,
          controlHeight: 36,
        },
        components: {
          Card: { headerFontSize: 15, headerHeight: 54, bodyPadding: 20, bodyPaddingSM: 14 },
          Table: { headerBg: '#f3f6fa', headerColor: '#41566d', rowHoverBg: '#edf4ff' },
          Tabs: { horizontalItemGutter: 22 },
          Button: { primaryShadow: 'none', defaultShadow: 'none' },
        },
      }}
    >
      <AntdApp>
        <Router>
          <Suspense fallback={<PageLoader />}>
            <Routes>
              <Route path="/login" element={<Login />} />
              <Route 
                path="/"
                element={
                  <ProtectedRoute>
                    <MainLayout />
                  </ProtectedRoute>
                }
              >
                <Route index element={
                  <Suspense fallback={<PageLoader />}>
                    <Dashboard />
                  </Suspense>
                } />
                <Route path="plugins" element={
                  <Suspense fallback={<PageLoader />}>
                    <PluginsPage />
                  </Suspense>
                } />
                <Route path="rules" element={
                  <Suspense fallback={<PageLoader />}>
                    <RulesPage />
                  </Suspense>
                } />
                <Route path="alerts" element={
                  <Suspense fallback={<PageLoader />}>
                    <AlertsPage />
                  </Suspense>
                } />
                <Route path="monitoring" element={
                  <Suspense fallback={<PageLoader />}>
                    <MonitoringPage />
                  </Suspense>
                } />
                <Route path="history" element={
                  <Suspense fallback={<PageLoader />}>
                    <HistoryPage />
                  </Suspense>
                } />
                <Route path="control" element={
                  <Suspense fallback={<PageLoader />}>
                    <ControlPage />
                  </Suspense>
                } />
                <Route path="license" element={
                  <Suspense fallback={<PageLoader />}>
                    <LicensePage />
                  </Suspense>
                } />
                <Route path="upgrade" element={
                  <Suspense fallback={<PageLoader />}>
                    <UpgradePage />
                  </Suspense>
                } />
                <Route path="system" element={
                  <Suspense fallback={<PageLoader />}>
                    <SystemPage />
                  </Suspense>
                } />
              </Route>
            </Routes>
          </Suspense>
        </Router>
      </AntdApp>
    </ConfigProvider>
  );
}

export default App; 