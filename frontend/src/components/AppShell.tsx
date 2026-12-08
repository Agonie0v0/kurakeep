import { useState, type ReactNode } from 'react';
import {
  AlertTriangle,
  ArrowUpCircle,
  Clapperboard,
  Github,
  LogOut,
  SlidersHorizontal,
} from 'lucide-react';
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

const DISMISSED_UPDATE_KEY = 'kurakeep-dismissed-update';

function readDismissedUpdate(): string {
  try {
    return globalThis.localStorage?.getItem(DISMISSED_UPDATE_KEY) || '';
  } catch {
    return '';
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
  versionInfo,
  updateCheck,
  onOpenUpdate,
  children,
}: AppShellProps) {
  const [dismissedUpdateKey, setDismissedUpdateKey] = useState<string>(
    readDismissedUpdate,
  );

  const isRunning = Boolean(status?.running);
  const progressText =
    isRunning && status && status.total > 0
      ? `${status.processed}/${status.total}`
      : null;

  const updateKey =
    updateCheck?.latest_commit || updateCheck?.latest_version || '';
  const showUpdateBanner = Boolean(
    updateCheck?.update_available &&
      updateKey &&
      dismissedUpdateKey !== updateKey,
  );

  const engineDotClass = isRunning
    ? 'is-running'
    : status?.last_error
      ? 'is-error'
      : status?.configured
        ? 'is-ready'
        : 'is-warn';

  const engineLabel = isRunning
    ? `运行中${progressText ? ` ${progressText}` : ''}`
    : status?.last_error
      ? '最近异常'
      : status?.configured
        ? '就绪'
        : '待配置';

  const handleDismissUpdate = () => {
    if (!updateKey) return;
    setDismissedUpdateKey(updateKey);
    try {
      globalThis.localStorage?.setItem(DISMISSED_UPDATE_KEY, updateKey);
    } catch {
      /* Storage may be unavailable. */
    }
  };

  return (
    <>
      <div className="ambient-backdrop" aria-hidden="true" />
      <div className="app">
        <header className="sidebar">
          <button
            type="button"
            className="brand"
            onClick={() => onNavigate('inbox')}
            title="回到待整理工作台"
          >
            <span className="brand-mark" aria-hidden="true">
              <Clapperboard />
            </span>
            <span className="brand-name">KuraKeep</span>
            {versionInfo?.current.version ? (
              <span className="brand-badge">
                {versionInfo.current.version}
              </span>
            ) : null}
          </button>

          <div className="sidebar-capsules">
            <Navigation
              active={currentPage}
              change={onNavigate}
              pendingCount={pendingCount}
              hasUpdate={Boolean(updateCheck?.update_available)}
              isRunning={isRunning}
            />
          </div>

          <div className="sidebar-bottom">
            <button
              type="button"
              className="engine-status-pill"
              onClick={() => onNavigate('logs')}
              title={
                isRunning
                  ? `当前阶段：${phaseLabel(status?.phase ?? '')} · 点击查看运行日志`
                  : `${sseConnected ? 'SSE 实时通道已连接' : '轮询同步中'} · 点击查看运行日志`
              }
            >
              <span
                className={`engine-status-dot ${engineDotClass}`}
                aria-hidden="true"
              />
              <span>{engineLabel}</span>
              {status?.backend ? (
                <span className="engine-status-meta">
                  {status.backend.toUpperCase()}
                </span>
              ) : null}
            </button>

            <a
              className="icon-button project-link"
              href="https://github.com/Agonie0v0/kurakeep"
              target="_blank"
              rel="noopener noreferrer"
              aria-label="GitHub 项目地址（在新标签页打开）"
              title="GitHub 项目地址"
            >
              <Github aria-hidden="true" />
            </a>

            <ThemePicker
              controller={appearance}
              openMore={
                onOpenAppearance ?? (() => onNavigate('settings'))
              }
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

        <main className="workspace">
          {showUpdateBanner ? (
            <div className="update-banner" role="status">
              <div className="update-banner-text">
                <ArrowUpCircle aria-hidden="true" />
                <span>
                  发现新版本{' '}
                  <strong>
                    {updateCheck?.latest_version || updateCheck?.latest_short_commit}
                  </strong>
                  {updateCheck?.latest_message
                    ? ` · ${updateCheck.latest_message}`
                    : ''}
                </span>
              </div>
              <div className="update-banner-actions">
                <button
                  type="button"
                  className="secondary kk-btn-sm"
                  onClick={() => {
                    if (onOpenUpdate) {
                      onOpenUpdate();
                    } else {
                      onNavigate('settings');
                    }
                  }}
                >
                  前往查看更新
                </button>
                <button
                  type="button"
                  className="update-banner-dismiss"
                  onClick={handleDismissUpdate}
                >
                  忽略此版本
                </button>
              </div>
            </div>
          ) : null}

          {defaultPassword || (status && !status.configured && currentPage !== 'settings') ? (
            <div className="update-banner is-warn" role="status">
              <div className="update-banner-text">
                <AlertTriangle aria-hidden="true" />
                <span>
                  {defaultPassword
                    ? '安全提示：当前仍在使用默认管理员密码，建议尽快前往系统设置修改密码。'
                    : '配置提示：尚未完成存储凭据或收件箱/媒体库路径配置，整理引擎暂无法运行。'}
                </span>
              </div>
              {!(defaultPassword && currentPage === 'settings') ? (
                <div className="update-banner-actions">
                  <button
                    type="button"
                    className="secondary kk-btn-sm"
                    onClick={() => onNavigate('settings')}
                  >
                    前往系统设置
                  </button>
                </div>
              ) : null}
            </div>
          ) : null}

          {children}
        </main>
      </div>
    </>
  );
}
