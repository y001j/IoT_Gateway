import { useEffect, useRef, useState } from 'react';
import { Button, Drawer, Dropdown } from 'antd';
import {
  AlertOutlined,
  ApartmentOutlined,
  ControlOutlined,
  DashboardOutlined,
  DeploymentUnitOutlined,
  DownOutlined,
  CloudUploadOutlined,
  SafetyCertificateOutlined,
  LineChartOutlined,
  LogoutOutlined,
  MenuOutlined,
  MonitorOutlined,
  SettingOutlined,
  UserOutlined,
} from '@ant-design/icons';
import { Link, NavLink, Outlet, useLocation } from 'react-router-dom';
import { authService } from '../../services/authService';
import { useAuthStore } from '../../store/authStore';
import { useLicenseAvailable } from '../../hooks/useLicenseAvailable';
import { useUpgradeAvailable } from '../../hooks/useUpgradeAvailable';

const licenseItem = { to: '/license', label: '授权', icon: SafetyCertificateOutlined };
const upgradeItem = { to: '/upgrade', label: '升级', icon: CloudUploadOutlined };

const baseGroups = [
  {
    label: '运行监控',
    items: [
      { to: '/', label: '仪表盘', icon: DashboardOutlined },
      { to: '/monitoring', label: '连接监控', icon: MonitorOutlined },
      { to: '/alerts', label: '告警管理', icon: AlertOutlined },
      { to: '/history', label: '历史数据', icon: LineChartOutlined },
    ],
  },
  {
    label: '网关配置',
    items: [
      { to: '/plugins', label: '插件管理', icon: DeploymentUnitOutlined },
      { to: '/rules', label: '规则管理', icon: ApartmentOutlined },
      { to: '/control', label: '设备管理', icon: ControlOutlined },
      { to: '/system', label: '系统设置', icon: SettingOutlined },
    ],
  },
];

// 授权页、升级页只在商业版（有对应接口）且是管理员时出现在“网关配置”里
function withExtensions(license: boolean, upgrade: boolean) {
  const extra = [...(license ? [licenseItem] : []), ...(upgrade ? [upgradeItem] : [])];
  if (extra.length === 0) return baseGroups;
  return baseGroups.map((g) => (g.label === '网关配置' ? { ...g, items: [...g.items, ...extra] } : g));
}

function Navigation({ onNavigate, groups }: { onNavigate?: () => void; groups: typeof baseGroups }) {
  return (
    <nav className="console-nav" aria-label="主导航">
      {groups.map((group) => (
        <section key={group.label} aria-label={group.label}>
          <div className="console-nav-label">{group.label}</div>
          {group.items.map(({ to, label, icon: Icon }) => (
            <NavLink key={to} to={to} end={to === '/'} onClick={onNavigate}>
              <Icon aria-hidden />
              <span>{label}</span>
            </NavLink>
          ))}
        </section>
      ))}
    </nav>
  );
}

export default function MainLayout() {
  const [menuOpen, setMenuOpen] = useState(false);
  const menuButton = useRef<HTMLButtonElement>(null);
  const { pathname } = useLocation();
  const user = useAuthStore((state) => state.user);
  const isAdmin = user?.role === 'admin';
  const licenseAvailable = useLicenseAvailable(isAdmin);
  const upgradeAvailable = useUpgradeAvailable(isAdmin);
  const groups = withExtensions(licenseAvailable, upgradeAvailable);
  const active = groups.flatMap((group) => group.items).find(({ to }) => to === pathname);
  const pageTitle = active?.label ?? '仪表盘';

  useEffect(() => {
    const desktop = window.matchMedia('(min-width: 960px)');
    const closeOnDesktop = (event: MediaQueryListEvent) => {
      if (event.matches) setMenuOpen(false);
    };
    desktop.addEventListener('change', closeOnDesktop);
    return () => desktop.removeEventListener('change', closeOnDesktop);
  }, []);

  useEffect(() => {
    window.scrollTo(0, 0);
  }, [pathname]);

  return (
    <div className="console-shell">
      <a href="#main-content" className="console-skip">跳到主要内容</a>
      <aside className="console-sidebar">
        <Link className="console-brand" to="/">
          <img src="/logo-mark.svg" alt="" width={36} height={36} />
          <span><strong>麦恩数驿</strong><small>Maien Relay</small></span>
        </Link>
        <Navigation groups={groups} />
      </aside>
      <div className="console-main">
        <header className="console-topbar">
          <div className="console-topbar-context">
            <Button
              ref={menuButton}
              className="console-menu-toggle"
              type="text"
              icon={<MenuOutlined />}
              aria-label="打开主导航"
              aria-expanded={menuOpen}
              onClick={() => setMenuOpen(true)}
            />
            <span className="console-workspace">网关控制台</span>
            <span className="console-crumb-separator" aria-hidden>/</span>
            <span className="console-current">{pageTitle}</span>
          </div>
          <Dropdown
            trigger={['click']}
            placement="bottomRight"
            menu={{
              items: [{ key: 'logout', icon: <LogoutOutlined />, label: '退出登录', onClick: () => void authService.logout() }],
            }}
          >
            <Button type="text" className="console-account" aria-label="账户菜单" icon={<UserOutlined />}>
              <span className="console-account-name">{user?.username ?? '账户'}</span>
              <DownOutlined className="console-account-chevron" />
            </Button>
          </Dropdown>
        </header>
        <main id="main-content" className="console-content" tabIndex={-1}>
          <Outlet />
        </main>
      </div>
      <Drawer title="麦恩数驿" placement="left" width={288} open={menuOpen}
        onClose={() => setMenuOpen(false)} className="console-drawer"
        afterOpenChange={(open) => {
          if (!open) {
            requestAnimationFrame(() => {
              if (menuButton.current?.offsetWidth) menuButton.current.focus({ preventScroll: true });
            });
          }
        }}>
        <Navigation groups={groups} onNavigate={() => setMenuOpen(false)} />
      </Drawer>
    </div>
  );
}
