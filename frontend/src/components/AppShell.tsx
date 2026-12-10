import { useCallback, useMemo, useState, type ReactNode } from 'react';
import { Clapperboard, LogOut, Plus, Search, User } from 'lucide-react';
import { phaseLabel } from '../lib/format';
import { THEME_PRESETS, type AppearanceController } from '../lib/theme';
import type {
  CanonicalNavPage,
  NavPage,
  NavSubTab,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
} from '../types/api';
import { CommandPalette, type CommandItem } from './CommandPalette';
import {
  NAV_SECTIONS,
  Navigation,
  SECTION_META,
  getSectionTabLabel,
} from './Navigation';
import { ThemePicker } from './ThemePicker';

export interface AppShellProps {
  currentPage: CanonicalNavPage;
  currentSubTab?: NavSubTab;
  onNavigate: (page: NavPage, subTab?: string) => void;
  status: SystemStatus | null;
  /** 「离线下载」活跃任务角标数字 */
  offlineActiveCount?: number;
  /** 「待整理 / 待确认」角标数字 */
  pendingCount: number;
  dupCount?: number;
  deadlinkCount?: number;
  embyPendingCount?: number;
  learnCount?: number;
  sseConnected?: boolean;
  username?: string;
  defaultPassword?: boolean;
  defaultCredentials?: boolean;
  appearance: AppearanceController;
  onOpenAppearance?: () => void;
  onOpenAddOffline?: () => void;
  onLogout: () => Promise<void> | void;
  versionInfo?: SystemVersionInfo | null;
  updateCheck?: UpdateCheckResponse | null;
  onOpenUpdate?: () => void;
  onOpenCommandPalette?: () => void;
  commandItems?: readonly CommandItem[];
  topbarActions?: ReactNode;
  children: ReactNode;
}

const isMac =
  typeof navigator !== 'undefined' &&
  /Mac|iPhone|iPad/i.test(navigator.platform || navigator.userAgent || '');

function backendLabel(backend?: string): string {
  if (!backend) return '存储';
  if (backend === 'cd2') return 'CD2';
  return backend.toUpperCase();
}

export function AppShell({
  currentPage,
  currentSubTab,
  onNavigate,
  status,
  offlineActiveCount = 0,
  pendingCount,
  dupCount = 0,
  deadlinkCount = 0,
  embyPendingCount = 0,
  learnCount = 0,
  sseConnected = false,
  username,
  defaultPassword = false,
  defaultCredentials = false,
  appearance,
  onOpenAppearance,
  onOpenAddOffline,
  onLogout,
  versionInfo,
  updateCheck,
  onOpenUpdate,
  onOpenCommandPalette,
  commandItems,
  topbarActions,
  children,
}: AppShellProps) {
  const [paletteOpen, setPaletteOpen] = useState(false);

  const openPalette = useCallback(() => {
    setPaletteOpen(true);
    onOpenCommandPalette?.();
  }, [onOpenCommandPalette]);
  const closePalette = useCallback(() => setPaletteOpen(false), []);

  const isRunning = Boolean(status?.running);
  const hasOpsError = Boolean(status?.last_error);
  const progressText =
    isRunning && status && status.total > 0
      ? ` ${status.processed}/${status.total}`
      : '';

  const stateLabel = !status
    ? '连接中'
    : isRunning
      ? `运行${progressText}`
      : status.last_error
        ? '异常'
        : status.configured
          ? '在线'
          : '待配置';
  const statusTone: 'ok' | 'warn' | 'danger' | 'neutral' = !status
    ? 'neutral'
    : status.last_error
      ? 'danger'
      : status.configured
        ? 'ok'
        : 'warn';
  const statusTitle = isRunning
    ? `运行中${progressText} · ${phaseLabel(status?.phase ?? '')}`
    : status?.last_error
      ? '最近异常 · 点击查看系统体检'
      : '点击查看系统体检与连通状态';

  const hasUpdate = Boolean(updateCheck?.update_available);
  const hasSettingsAlert = Boolean(
    hasUpdate || defaultPassword || defaultCredentials,
  );
  const openMoreAppearance =
    onOpenAppearance ?? (() => onNavigate('settings', 'system'));

  const sectionMeta = SECTION_META[currentPage] ?? SECTION_META.overview;
  const tabLabel = getSectionTabLabel(currentPage, currentSubTab);
  const versionText = versionInfo?.current?.version || 'v1.0.1';

  const items = useMemo<CommandItem[]>(() => {
    const pages: CommandItem[] = [];
    for (const sec of NAV_SECTIONS) {
      pages.push({
        id: `section:${sec.id}`,
        group: '板块',
        title: sec.name,
        subtitle: sec.tabs
          ? sec.tabs.map((t) => t.label).join(' · ')
          : sec.keywords || undefined,
        run: () => onNavigate(sec.id),
      });
      if (sec.tabs) {
        for (const tab of sec.tabs) {
          pages.push({
            id: `tab:${sec.id}:${tab.id}`,
            group: sec.name,
            title: `${sec.name} · ${tab.label}`,
            subtitle: tab.keywords || undefined,
            run: () => onNavigate(sec.id, tab.id),
          });
        }
      }
    }
    const themes: CommandItem[] = THEME_PRESETS.map((preset) => ({
      id: `theme:${preset.id}`,
      group: '主题',
      title: `切换主题：${preset.name}`,
      subtitle: preset.subtitle,
      run: () => appearance.selectPreset(preset.id),
    }));
    const logout: CommandItem = {
      id: 'action:logout',
      group: '操作',
      title: '退出登录',
      run: () => void onLogout(),
    };
    return [...pages, ...(commandItems ?? []), ...themes, logout];
  }, [appearance, commandItems, onLogout, onNavigate]);

  const breadcrumbContent = tabLabel ? (
    <>
      <span>{sectionMeta.name}</span>
      <span className="topbar-crumb-sep" aria-hidden="true">
        /
      </span>
      <span className="topbar-crumb-cur">{tabLabel}</span>
    </>
  ) : (
    <span className="topbar-crumb-cur">{sectionMeta.name}</span>
  );

  return (
    <div className="app">
      <aside className="rail" aria-label="主导航栏">
        <div className="rail-head">
          <button
            type="button"
            className="brand"
            onClick={() => onNavigate('overview')}
            aria-label="KuraKeep 概览"
          >
            <span className="brand-mark" aria-hidden="true">
              <Clapperboard />
            </span>
            <span className="brand-copy">
              <span className="brand-name">KuraKeep</span>
              <span className="brand-ver">{versionText}</span>
            </span>
          </button>
        </div>

        <Navigation
          variant="rail"
          active={currentPage}
          change={(next) => onNavigate(next)}
          offlineActiveCount={offlineActiveCount}
          pendingCount={pendingCount}
          dupCount={dupCount}
          deadlinkCount={deadlinkCount}
          embyPendingCount={embyPendingCount}
          learnCount={learnCount}
          hasUpdate={hasUpdate}
          hasSettingsAlert={hasSettingsAlert}
          hasOpsError={hasOpsError}
          isRunning={isRunning}
        />

        <div className="rail-foot">
          <button
            type="button"
            className="rail-status"
            data-testid="rail-telemetry"
            onClick={() => onNavigate('ops', 'health')}
            title={statusTitle}
          >
            <span
              className={`dot${statusTone !== 'neutral' ? ` ${statusTone}` : ''}${isRunning ? ' live' : ''}`}
              aria-hidden="true"
            />
            <span className="rail-telemetry-copy">
              <span className="rail-telemetry-main">
                {backendLabel(status?.backend)} · {stateLabel}
              </span>
              <span className="rail-telemetry-sub tnum">
                {sseConnected ? '实时' : '轮询'}
                {status && status.max_ops > 0
                  ? ` · ${status.ops_used}/${status.max_ops}`
                  : ''}
              </span>
            </span>
          </button>
        </div>
      </aside>

      <div className="main">
        <header className="topbar">
          <nav className="topbar-crumb" aria-label="当前位置">
            {breadcrumbContent}
          </nav>

          <div className="top-right">
            <button
              type="button"
              className="cmd"
              onClick={openPalette}
              aria-label="打开命令面板"
            >
              <span>
                <Search aria-hidden="true" />
                <span className="trunc">搜索页面、影片或命令…</span>
              </span>
              <span className="kbd">{isMac ? '⌘ K' : 'Ctrl K'}</span>
            </button>
            {onOpenAddOffline ? (
              <button
                type="button"
                className="btn btn-primary btn-sm topbar-add-offline"
                data-testid="global-add-offline"
                aria-label="离线任务"
                onClick={onOpenAddOffline}
              >
                <Plus size={14} aria-hidden="true" />
                <span className="btn-label">离线任务</span>
              </button>
            ) : null}
            {topbarActions}
            {hasUpdate && onOpenUpdate ? (
              <button
                type="button"
                className="btn btn-sm"
                onClick={onOpenUpdate}
                title="有新版本可用"
              >
                <span className="badge b-accent">新版本</span>
              </button>
            ) : null}
            <ThemePicker controller={appearance} openMore={openMoreAppearance} />
            {username ? (
              <button
                type="button"
                className="btn btn-pill topbar-user-pill"
                onClick={() => onNavigate('settings', 'system')}
                aria-label={`当前账号 ${username}，点击进入安全与账号设置`}
                title={`当前账号：${username}（点击修改账号与密码）`}
                data-testid="topbar-user-pill"
              >
                <User size={14} aria-hidden="true" />
                <span className="topbar-user-name">{username}</span>
                {defaultCredentials || defaultPassword ? (
                  <span
                    className="topbar-user-dot"
                    title="建议修改默认登录凭据"
                    aria-hidden="true"
                  />
                ) : null}
              </button>
            ) : null}
            <button
              type="button"
              className="btn btn-ghost btn-icon"
              aria-label="退出登录"
              title="退出登录"
              onClick={() => void onLogout()}
            >
              <LogOut aria-hidden="true" />
            </button>
          </div>
        </header>

        <main className="workspace">
          <div className="mobile-crumb-bar" aria-label="当前位置">
            {breadcrumbContent}
          </div>
          {children}
        </main>
      </div>

      <Navigation
        variant="dock"
        active={currentPage}
        change={(next) => onNavigate(next)}
        offlineActiveCount={offlineActiveCount}
        pendingCount={pendingCount}
        dupCount={dupCount}
        deadlinkCount={deadlinkCount}
        embyPendingCount={embyPendingCount}
        learnCount={learnCount}
        hasUpdate={hasUpdate}
        hasSettingsAlert={hasSettingsAlert}
        hasOpsError={hasOpsError}
        isRunning={isRunning}
      />

      <CommandPalette
        open={paletteOpen}
        onClose={closePalette}
        onOpen={openPalette}
        items={items}
        placeholder="搜索全部板块与子页、番号、演员或操作（如 查重 / 回洗 / 死链 / 备份）"
      />
    </div>
  );
}
