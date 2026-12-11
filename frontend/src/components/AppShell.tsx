import { useCallback, useMemo, useState, type ReactNode } from 'react';
import { ChevronRight, LogOut, Plus, Search } from 'lucide-react';
import { formatDisplayVersion, phaseLabel } from '../lib/format';
import { THEME_PRESETS, type AppearanceController } from '../lib/theme';
import type {
  CanonicalNavPage,
  NavPage,
  NavSubTab,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
} from '../types/api';
import { BrandMark } from './BrandMark';
import { CommandPalette, type CommandItem } from './CommandPalette';
import {
  NAV_SECTIONS,
  Navigation,
  SECTION_META,
  getSectionGroupLabel,
} from './Navigation';

export interface AppShellProps {
  currentPage: CanonicalNavPage;
  currentSubTab?: NavSubTab;
  onNavigate: (page: NavPage, subTab?: string) => void;
  status: SystemStatus | null;
  /** 「离线任务」活跃任务角标数字 */
  offlineActiveCount?: number;
  /** 「待确认」角标数字 */
  pendingCount: number;
  /** 「媒体库」总入库数角标 */
  libraryTotalCount?: number;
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
  libraryTotalCount = 0,
  dupCount = 0,
  deadlinkCount = 0,
  embyPendingCount = 0,
  learnCount = 0,
  sseConnected = false,
  username,
  defaultPassword = false,
  defaultCredentials = false,
  appearance,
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

  const storageName = backendLabel(status?.backend);
  const stateLabel = !status
    ? '连接中'
    : isRunning
      ? `整理中${progressText}`
      : hasOpsError
        ? `${storageName} · 异常`
        : status.configured
          ? `${storageName} · 在线`
          : `${storageName} · 待配置`;
  const statusTone: 'live' | 'ok' | 'warn' | 'danger' | 'neutral' = !status
    ? 'neutral'
    : hasOpsError
      ? 'danger'
      : isRunning
        ? 'live'
        : status.configured
          ? 'ok'
          : 'warn';
  const statusTitle = isRunning
    ? `整理中${progressText} · ${phaseLabel(status?.phase ?? '')}`
    : hasOpsError
      ? '最近异常 · 点击查看系统体检'
      : '点击查看系统体检与连通状态';

  const scheduleText = isRunning
    ? status?.phase && status.phase !== 'idle'
      ? phaseLabel(status.phase)
      : '整理中'
    : !status
      ? '—'
      : status.scheduler_enabled
        ? '定时巡检'
        : '手动触发';

  const modeText = hasOpsError
    ? '需体检'
    : !status
      ? '—'
      : status.dry_run
        ? '试运行'
        : '正式入库';
  const modeTone: 'default' | 'warn' | 'danger' = hasOpsError
    ? 'danger'
    : status?.dry_run
      ? 'warn'
      : 'default';

  const hasUpdate = Boolean(updateCheck?.update_available);
  const hasSettingsAlert = Boolean(
    hasUpdate || defaultPassword || defaultCredentials,
  );

  const sectionMeta = SECTION_META[currentPage] ?? SECTION_META.overview;
  const groupLabel = getSectionGroupLabel(currentPage);
  const versionText = formatDisplayVersion(versionInfo?.current?.version);
  const opsUsed = status?.ops_used ?? 0;
  const maxOps = status?.max_ops ?? 0;
  const opsRatio = maxOps > 0 ? (opsUsed / maxOps) * 100 : 0;
  const opsPct = Math.min(100, Math.round(opsRatio));
  const quotaTone: 'normal' | 'warn' | 'danger' =
    opsRatio >= 90 ? 'danger' : opsRatio >= 70 ? 'warn' : 'normal';
  const opsText = maxOps > 0 ? `${opsUsed} / ${maxOps}` : `${opsUsed} / —`;

  const items = useMemo<CommandItem[]>(() => {
    const pages: CommandItem[] = [];
    for (const sec of NAV_SECTIONS) {
      const secGroup = getSectionGroupLabel(sec.id);
      pages.push({
        id: `section:${sec.id}`,
        group: secGroup,
        title: sec.name,
        subtitle: sec.tabs
          ? sec.tabs.map((t) => t.label).join(' · ')
          : sec.keywords || undefined,
        hint: sec.id === currentPage && !currentSubTab ? '当前' : undefined,
        run: () => onNavigate(sec.id),
      });
      if (sec.tabs) {
        for (const tab of sec.tabs) {
          pages.push({
            id: `tab:${sec.id}:${tab.id}`,
            group: sec.name,
            title: `${sec.name} · ${tab.label}`,
            subtitle: tab.keywords || undefined,
            hint:
              sec.id === currentPage && tab.id === currentSubTab
                ? '当前'
                : undefined,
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
  }, [appearance, commandItems, currentPage, currentSubTab, onLogout, onNavigate]);

  const breadcrumbContent = (
    <>
      <span className="topbar-crumb-group">{groupLabel}</span>
      <span className="topbar-crumb-sep" aria-hidden="true">
        /
      </span>
      <span className="topbar-crumb-cur">{sectionMeta.name}</span>
    </>
  );

  const userInitial = username?.trim().slice(0, 1).toUpperCase() || 'A';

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
              <BrandMark size={18} />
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
          libraryTotalCount={libraryTotalCount}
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
            data-tone={statusTone}
            onClick={() => onNavigate('health')}
            title={statusTitle}
          >
            <span className="rail-telemetry-top">
              <span className="rail-telemetry-status">
                <span
                  className={`dot${
                    statusTone === 'live'
                      ? ' live'
                      : statusTone !== 'neutral'
                        ? ` ${statusTone}`
                        : ''
                  }`}
                  aria-hidden="true"
                />
                <span className="trunc">{stateLabel}</span>
              </span>
              <span className="rail-telemetry-meta">
                <span className={`rail-telemetry-pill${sseConnected ? ' is-live' : ''}`}>
                  {sseConnected ? (
                    <span className="rail-live-dot" aria-hidden="true" />
                  ) : null}
                  <span>{sseConnected ? '实时' : '轮询'}</span>
                </span>
                <ChevronRight
                  size={13}
                  className="rail-telemetry-arrow"
                  aria-hidden="true"
                />
              </span>
            </span>

            <span className="rail-telemetry-grid">
              <span className="rail-telemetry-cell">
                <span className="rail-telemetry-cell-label">调度</span>
                <span className="rail-telemetry-cell-val trunc">{scheduleText}</span>
              </span>
              <span className="rail-telemetry-cell">
                <span className="rail-telemetry-cell-label">模式</span>
                <span
                  className={`rail-telemetry-cell-val trunc${modeTone !== 'default' ? ` is-${modeTone}` : ''}`}
                >
                  {modeText}
                </span>
              </span>
            </span>

            <span className="rail-telemetry-quota">
              <span className="rail-telemetry-row">
                <span className="rail-telemetry-sub">风控配额</span>
                <span className="rail-telemetry-val tnum">{opsText}</span>
              </span>
              <span
                className="rail-slim-bar"
                role="progressbar"
                aria-valuenow={opsPct}
                aria-valuemin={0}
                aria-valuemax={100}
                aria-label="风控配额占比"
              >
                <span
                  className={`rail-slim-bar-fill${quotaTone !== 'normal' ? ` is-${quotaTone}` : ''}`}
                  style={{ width: `${opsPct}%` }}
                />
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
              data-testid="cmd-trigger"
              onClick={openPalette}
              aria-label="打开全局命令面板"
            >
              <span>
                <Search aria-hidden="true" />
                <span className="trunc">搜索视图、番号、动作…</span>
              </span>
              <span className="kbd">{isMac ? '⌘ K' : 'Ctrl K'}</span>
            </button>
            {onOpenAddOffline ? (
              <button
                type="button"
                className="btn btn-primary topbar-add-offline"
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
            {username ? (
              <button
                type="button"
                className="btn btn-pill topbar-user-pill"
                onClick={() => onNavigate('settings', 'system')}
                aria-label={`当前账号 ${username}，点击进入安全与账号设置`}
                title={`当前账号：${username}（点击修改账号与密码）`}
                data-testid="topbar-user-pill"
              >
                <span className="topbar-user-avatar" aria-hidden="true">
                  {userInitial}
                </span>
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
        libraryTotalCount={libraryTotalCount}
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
        placeholder="搜索板块、番号、演员或操作（如 查重 / 重命名 / 死链 / 备份）"
      />
    </div>
  );
}
