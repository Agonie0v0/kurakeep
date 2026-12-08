import { useCallback, useState, type ReactNode } from 'react';
import {
  Clapperboard,
  LogOut,
  PanelLeftClose,
  PanelLeftOpen,
  SlidersHorizontal,
} from 'lucide-react';
import { useMediaQuery } from '../hooks/useMediaQuery';
import { phaseLabel } from '../lib/format';
import type { AppearanceController } from '../lib/theme';
import type {
  NavPage,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
} from '../types/api';
import { Navigation } from './Navigation';
import { ThemePicker } from './ThemePicker';

const RAIL_COLLAPSED_KEY = 'kurakeep-rail-collapsed';

function readInitialRailCollapsed(): boolean {
  try {
    return globalThis.localStorage?.getItem(RAIL_COLLAPSED_KEY) === 'true';
  } catch {
    return false;
  }
}

export interface AppShellProps {
  currentPage: NavPage;
  onNavigate: (page: NavPage) => void;
  status: SystemStatus | null;
  pendingCount: number;
  sseConnected?: boolean;
  defaultPassword?: boolean;
  appearance: AppearanceController;
  onOpenAppearance?: () => void;
  onLogout: () => Promise<void> | void;
  versionInfo?: SystemVersionInfo | null;
  updateCheck?: UpdateCheckResponse | null;
  onOpenUpdate?: () => void;
  children: ReactNode;
}

export function AppShell({
  currentPage,
  onNavigate,
  status,
  pendingCount,
  sseConnected = false,
  defaultPassword = false,
  appearance,
  onOpenAppearance,
  onLogout,
  updateCheck,
  children,
}: AppShellProps) {
  const isDesktop = useMediaQuery('(min-width: 1024px)');
  const [collapsed, setCollapsed] = useState<boolean>(readInitialRailCollapsed);

  const toggleCollapsed = useCallback(() => {
    setCollapsed((prev) => {
      const next = !prev;
      try {
        globalThis.localStorage?.setItem(RAIL_COLLAPSED_KEY, String(next));
      } catch {
        /* Storage may be unavailable. */
      }
      return next;
    });
  }, []);

  const isRunning = Boolean(status?.running);
  const progressText =
    isRunning && status && status.total > 0
      ? ` ${status.processed}/${status.total}`
      : '';

  const engineDotClass = isRunning
    ? 'is-running'
    : status?.last_error
      ? 'is-error'
      : status?.configured
        ? 'is-ready'
        : 'is-warn';

  const statusLabel = isRunning
    ? `运行${progressText}`
    : status?.last_error
      ? '异常'
      : status?.configured
        ? '就绪'
        : '待配置';

  const backendTag = status?.backend ? status.backend.toUpperCase() : '';

  const statusTooltip = isRunning
    ? `运行中${progressText} · ${phaseLabel(status?.phase ?? '')}`
    : status?.last_error
      ? '最近异常 · 点击查看日志'
      : status?.configured
        ? `就绪 · ${sseConnected ? 'SSE 已连接' : '轮询中'}`
        : '待配置 · 点击查看日志';

  const hasUpdate = Boolean(updateCheck?.update_available);
  const hasSettingsAlert = Boolean(hasUpdate || defaultPassword);
  const openMoreAppearance = onOpenAppearance ?? (() => onNavigate('settings'));

  return (
    <>
      <div className="ambient-backdrop" aria-hidden="true" />
      <div className={`app ${isDesktop ? 'is-desktop' : 'is-mobile'}`}>
        {isDesktop ? (
          <>
            <aside
              className={`app-rail${collapsed ? ' is-collapsed' : ''}`}
              aria-label="主导航栏"
            >
              <div className="app-rail-head">
                <button
                  type="button"
                  className="brand"
                  onClick={() => onNavigate('inbox')}
                  aria-label="KuraKeep"
                  title="KuraKeep"
                >
                  <span className="brand-mark" aria-hidden="true">
                    <Clapperboard />
                  </span>
                  {!collapsed ? (
                    <span className="brand-name">KuraKeep</span>
                  ) : null}
                </button>

                <button
                  type="button"
                  className="icon-button rail-collapse-btn"
                  onClick={toggleCollapsed}
                  aria-label="折叠侧栏"
                  aria-expanded={!collapsed}
                  title={collapsed ? '展开侧栏' : '折叠侧栏'}
                >
                  {collapsed ? (
                    <PanelLeftOpen aria-hidden="true" />
                  ) : (
                    <PanelLeftClose aria-hidden="true" />
                  )}
                </button>
              </div>

              <div className="app-rail-nav">
                <Navigation
                  variant="rail"
                  collapsed={collapsed}
                  active={currentPage}
                  change={onNavigate}
                  pendingCount={pendingCount}
                  hasUpdate={hasUpdate}
                  hasSettingsAlert={hasSettingsAlert}
                  isRunning={isRunning}
                />
              </div>

              <div className="app-rail-foot">
                <button
                  type="button"
                  className="engine-status-card"
                  onClick={() => onNavigate('logs')}
                  aria-label={statusTooltip}
                  title={statusTooltip}
                >
                  <span
                    className={`engine-status-dot ${engineDotClass}`}
                    aria-hidden="true"
                  />
                  {!collapsed ? (
                    <div className="engine-status-stack">
                      <div className="engine-status-row">
                        <span className="engine-status-text">{statusLabel}</span>
                        {backendTag ? (
                          <span className="engine-status-meta">{backendTag}</span>
                        ) : null}
                      </div>
                      <div className="engine-status-sub tabular-nums">
                        {pendingCount > 0
                          ? `待整理 ${pendingCount}`
                          : sseConnected
                            ? 'SSE 在线'
                            : '轮询同步'}
                      </div>
                    </div>
                  ) : null}
                </button>

                <div className="app-rail-actions">
                  <ThemePicker
                    controller={appearance}
                    openMore={openMoreAppearance}
                  />

                  <button
                    type="button"
                    className="icon-button nav-order-toggle"
                    aria-label="调整导航顺序"
                    title="调整导航顺序"
                    popoverTarget="navigation-order"
                  >
                    <SlidersHorizontal aria-hidden="true" />
                  </button>

                  <button
                    type="button"
                    className="icon-button logout"
                    aria-label="退出登录"
                    title="退出登录"
                    onClick={() => void onLogout()}
                  >
                    <LogOut aria-hidden="true" />
                  </button>
                </div>
              </div>
            </aside>

            <main className="workspace">{children}</main>
          </>
        ) : (
          <>
            <header className="app-mobile-bar">
              <button
                type="button"
                className="brand"
                onClick={() => onNavigate('inbox')}
                aria-label="KuraKeep"
              >
                <span className="brand-mark" aria-hidden="true">
                  <Clapperboard />
                </span>
                <span className="brand-name">KuraKeep</span>
              </button>

              <div className="app-mobile-actions">
                <button
                  type="button"
                  className="engine-status-pill"
                  onClick={() => onNavigate('logs')}
                  aria-label={statusTooltip}
                  title={statusTooltip}
                >
                  <span
                    className={`engine-status-dot ${engineDotClass}`}
                    aria-hidden="true"
                  />
                  <span className="engine-status-text">{statusLabel}</span>
                  {backendTag ? (
                    <span className="engine-status-meta">{backendTag}</span>
                  ) : null}
                </button>

                <ThemePicker
                  controller={appearance}
                  openMore={openMoreAppearance}
                />

                <button
                  type="button"
                  className="icon-button nav-order-toggle"
                  aria-label="调整导航顺序"
                  title="调整导航顺序"
                  popoverTarget="navigation-order"
                >
                  <SlidersHorizontal aria-hidden="true" />
                </button>

                <button
                  type="button"
                  className="icon-button logout"
                  aria-label="退出登录"
                  title="退出登录"
                  onClick={() => void onLogout()}
                >
                  <LogOut aria-hidden="true" />
                </button>
              </div>
            </header>

            <main className="workspace">{children}</main>

            <div className="app-bottom-dock">
              <Navigation
                variant="dock"
                active={currentPage}
                change={onNavigate}
                pendingCount={pendingCount}
                hasUpdate={hasUpdate}
                hasSettingsAlert={hasSettingsAlert}
                isRunning={isRunning}
              />
            </div>
          </>
        )}
      </div>
    </>
  );
}
