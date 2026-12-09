import { useCallback, useMemo, useState, type ReactNode } from 'react';
import { Clapperboard, LogOut, Search } from 'lucide-react';
import { phaseLabel } from '../lib/format';
import { THEME_PRESETS, type AppearanceController } from '../lib/theme';
import type {
  NavPage,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
} from '../types/api';
import { CommandPalette, type CommandItem } from './CommandPalette';
import { NAV_ITEMS, Navigation } from './Navigation';
import { ThemePicker } from './ThemePicker';

export interface AppShellProps {
  currentPage: NavPage;
  onNavigate: (page: NavPage) => void;
  status: SystemStatus | null;
  /** 「待整理」角标数字 */
  pendingCount: number;
  sseConnected?: boolean;
  defaultPassword?: boolean;
  appearance: AppearanceController;
  /** 主题弹层里「更多外观设置」的跳转（缺省跳到设置页） */
  onOpenAppearance?: () => void;
  onLogout: () => Promise<void> | void;
  versionInfo?: SystemVersionInfo | null;
  updateCheck?: UpdateCheckResponse | null;
  onOpenUpdate?: () => void;
  /**
   * 命令面板（Ctrl/⌘+K）被打开时的通知，可在此懒加载影片索引等。
   * 面板的开关状态由 AppShell 内部维护，无需外部受控。
   */
  onOpenCommandPalette?: () => void;
  /** 额外的命令条目（影片 / 动作），排在内置「页面跳转」之后、「主题/退出」之前 */
  commandItems?: readonly CommandItem[];
  /** 顶栏右侧、主题按钮左侧的页面级操作 */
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
  onNavigate,
  status,
  pendingCount,
  sseConnected = false,
  defaultPassword = false,
  appearance,
  onOpenAppearance,
  onLogout,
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
      ? '最近异常 · 点击查看日志与体检'
      : '点击查看日志与体检';

  const hasUpdate = Boolean(updateCheck?.update_available);
  const hasSettingsAlert = Boolean(hasUpdate || defaultPassword);
  const openMoreAppearance = onOpenAppearance ?? (() => onNavigate('settings'));

  const items = useMemo<CommandItem[]>(() => {
    const pages: CommandItem[] = NAV_ITEMS.map((item) => ({
      id: `page:${item.id}`,
      group: '跳转',
      title: item.name,
      run: () => onNavigate(item.id),
    }));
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

  return (
    <div className="app">
      <aside className="rail" aria-label="主导航栏">
        <button
          type="button"
          className="brand"
          onClick={() => onNavigate('overview')}
          aria-label="KuraKeep 概览"
        >
          <span className="brand-mark" aria-hidden="true">
            <Clapperboard />
          </span>
          <span className="brand-name">KuraKeep</span>
        </button>

        <Navigation
          variant="rail"
          active={currentPage}
          change={onNavigate}
          pendingCount={pendingCount}
          hasUpdate={hasUpdate}
          hasSettingsAlert={hasSettingsAlert}
          isRunning={isRunning}
        />

        <div className="rail-foot">
          <button
            type="button"
            className="rail-status"
            onClick={() => onNavigate('activity')}
            title={statusTitle}
          >
            <span
              className={`dot${statusTone !== 'neutral' ? ` ${statusTone}` : ''}${isRunning ? ' live' : ''}`}
              aria-hidden="true"
            />
            <span>
              {backendLabel(status?.backend)} {stateLabel} ·{' '}
              {sseConnected ? '实时连接' : '轮询同步'}
            </span>
          </button>
        </div>
      </aside>

      <div className="main">
        <header className="topbar">
          <button
            type="button"
            className="cmd"
            onClick={openPalette}
            aria-label="打开命令面板"
          >
            <span>
              <Search aria-hidden="true" />
              <span className="trunc">搜索影片、番号、云盘文件或命令</span>
            </span>
            <span className="kbd">{isMac ? '⌘ K' : 'Ctrl K'}</span>
          </button>
          <div className="top-right">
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

        <main className="workspace">{children}</main>
      </div>

      <Navigation
        variant="dock"
        active={currentPage}
        change={onNavigate}
        pendingCount={pendingCount}
        hasUpdate={hasUpdate}
        hasSettingsAlert={hasSettingsAlert}
        isRunning={isRunning}
      />

      <CommandPalette
        open={paletteOpen}
        onClose={closePalette}
        onOpen={openPalette}
        items={items}
      />
    </div>
  );
}
