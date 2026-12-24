import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
import {
  ChevronRight,
  Clapperboard,
  Eye,
  EyeOff,
  HeartPulse,
  LayoutDashboard,
  LogOut,
  Menu,
  Moon,
  MoreHorizontal,
  Palette,
  PanelLeftClose,
  PanelLeftOpen,
  Plus,
  Search,
  Settings,
  ShieldCheck,
  Sun,
  X,
  Zap,
} from 'lucide-react';
import { formatDisplayVersion } from '../lib/format';
import {
  PRIVACY_LEVEL_META,
  runThemeIrisTransition,
  usePrismState,
} from '../lib/prism-bus';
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
  SIDEBAR_GROUPS,
  getSectionGroupLabel,
} from './Navigation';
import { PrismBackdrop } from './PrismBackdrop';
import { useToast } from './Toast';

export interface AppShellProps {
  currentPage: CanonicalNavPage;
  currentSubTab?: NavSubTab;
  onNavigate: (page: NavPage, subTab?: string) => void;
  status: SystemStatus | null;
  offlineActiveCount?: number;
  pendingCount: number;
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
  onOpenAddOffline?: () => void;
  onLogout: () => Promise<void> | void;
  versionInfo?: SystemVersionInfo | null;
  updateCheck?: UpdateCheckResponse | null;
  onOpenUpdate?: () => void;
  onOpenCommandPalette?: () => void;
  onLibrarySearch: (query: string) => void;
  commandItems?: readonly CommandItem[];
  topbarActions?: ReactNode;
  children: ReactNode;
}

const SIDEBAR_COLLAPSE_KEY = 'kurakeep.sidebar.collapsed.v1';

const isMac =
  typeof navigator !== 'undefined' &&
  /Mac|iPhone|iPad/i.test(navigator.platform || navigator.userAgent || '');

function readCollapsedState(): boolean {
  try {
    return globalThis.localStorage?.getItem(SIDEBAR_COLLAPSE_KEY) === '1';
  } catch {
    return false;
  }
}

function formatBadgeCount(n: number, exact = false): string {
  if (exact) return n.toLocaleString('en-US');
  return n > 99 ? '99+' : String(n);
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
  onLibrarySearch,
  commandItems,
  topbarActions,
  children,
}: AppShellProps) {
  const toast = useToast();
  const prism = usePrismState();
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const [sidebarCollapsed, setSidebarCollapsed] = useState<boolean>(readCollapsedState);
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const userMenuWrapRef = useRef<HTMLDivElement>(null);
  const userMenuTriggerRef = useRef<HTMLButtonElement>(null);

  const dark = appearance.resolvedScheme === 'dark';
  const privMeta = PRIVACY_LEVEL_META[prism.privacyLevel];
  const PrivIcon =
    prism.privacyLevel === 'strict'
      ? EyeOff
      : prism.privacyLevel === 'open'
        ? Eye
        : ShieldCheck;

  const isRunning = Boolean(status?.running);
  const hasOpsError = Boolean(status?.last_error);
  const hasUpdate = Boolean(updateCheck?.update_available);
  const hasCredentialAlert = Boolean(defaultPassword || defaultCredentials);
  const govAlertCount = dupCount + deadlinkCount + embyPendingCount;
  const showSettingsDot = hasUpdate || hasCredentialAlert;
  const versionText = formatDisplayVersion(versionInfo?.current?.version);
  const displayUsername = username?.trim() || 'admin';
  const userInitial = displayUsername.slice(0, 1).toUpperCase() || 'A';

  const currentNavMeta = useMemo(() => {
    for (const group of SIDEBAR_GROUPS) {
      for (const item of group.items) {
        if (item.isActive(currentPage, currentSubTab)) {
          return { groupLabel: group.label, itemLabel: item.label };
        }
      }
    }
    return {
      groupLabel: getSectionGroupLabel(currentPage),
      itemLabel:
        NAV_SECTIONS.find((s) => s.id === currentPage)?.name ?? '概览',
    };
  }, [currentPage, currentSubTab]);

  const toggleSidebarCollapsed = useCallback(() => {
    setSidebarCollapsed((prev) => {
      const next = !prev;
      try {
        globalThis.localStorage?.setItem(SIDEBAR_COLLAPSE_KEY, next ? '1' : '0');
      } catch {
        /* ignore */
      }
      return next;
    });
  }, []);

  // Shift+P 快速隐私遮罩快捷键
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement | null;
      const tag = target?.tagName;
      if (
        tag === 'INPUT' ||
        tag === 'TEXTAREA' ||
        tag === 'SELECT' ||
        target?.isContentEditable
      ) {
        return;
      }
      if (
        event.shiftKey &&
        !event.ctrlKey &&
        !event.metaKey &&
        !event.altKey &&
        event.key.toLowerCase() === 'p'
      ) {
        event.preventDefault();
        const next = prism.toggleBossKeyPrivacy();
        appearance.setPrivacyMode(next !== 'open');
        if (next === 'strict') {
          toast.warning('已开启始终遮罩，封面图已隐藏');
        } else {
          toast.success(`隐私遮罩已切换为：${PRIVACY_LEVEL_META[next].label}`);
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [appearance, prism, toast]);

  // 卡片指针追踪微高光（仅精细指针设备）
  useEffect(() => {
    if (!window.matchMedia('(hover: hover) and (pointer: fine)').matches) return;
    const onMove = (e: PointerEvent) => {
      const el = (e.target as HTMLElement | null)?.closest<HTMLElement>(
        '.crystal-lens',
      );
      if (!el) return;
      const r = el.getBoundingClientRect();
      el.style.setProperty('--mx', `${Math.round(e.clientX - r.left)}px`);
      el.style.setProperty('--my', `${Math.round(e.clientY - r.top)}px`);
    };
    document.addEventListener('pointermove', onMove, { passive: true });
    return () => document.removeEventListener('pointermove', onMove);
  }, []);

  // 关闭账号菜单与移动抽屉
  useEffect(() => {
    if (!userMenuOpen) return;
    const onPointerDown = (event: MouseEvent) => {
      const target = event.target as Node | null;
      if (!target || userMenuWrapRef.current?.contains(target)) return;
      setUserMenuOpen(false);
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setUserMenuOpen(false);
        userMenuTriggerRef.current?.focus({ preventScroll: true });
      }
    };
    document.addEventListener('mousedown', onPointerDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, [userMenuOpen]);

  useEffect(() => {
    if (!mobileNavOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setMobileNavOpen(false);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [mobileNavOpen]);

  const openPalette = useCallback(() => {
    setPaletteOpen(true);
    onOpenCommandPalette?.();
  }, [onOpenCommandPalette]);
  const closePalette = useCallback(() => setPaletteOpen(false), []);

  const handleCyclePrivacy = useCallback(() => {
    const next = prism.cyclePrivacyLevel();
    appearance.setPrivacyMode(next !== 'open');
    toast.success(`隐私遮罩：${PRIVACY_LEVEL_META[next].label}`);
  }, [appearance, prism, toast]);

  const handleToggleTheme = useCallback(
    (e: ReactMouseEvent<HTMLButtonElement>) => {
      runThemeIrisTransition(e.clientX, e.clientY, () => {
        appearance.setMode(dark ? 'light' : 'dark');
      });
    },
    [appearance, dark],
  );

  const items = useMemo<CommandItem[]>(() => {
    if (!paletteOpen) return [];
    const pages: CommandItem[] = [];
    for (const sec of NAV_SECTIONS) {
      const secGroup = getSectionGroupLabel(sec.id);
      pages.push({
        id: `section:${sec.id}`,
        group: secGroup,
        title: sec.name,
        keywords: sec.keywords,
        hint: sec.id === currentPage && !currentSubTab ? '当前' : undefined,
        run: () => onNavigate(sec.id),
      });
      if (sec.tabs) {
        for (const tab of sec.tabs) {
          pages.push({
            id: `tab:${sec.id}:${tab.id}`,
            group: sec.name,
            title: `${sec.name} · ${tab.label}`,
            keywords: tab.keywords,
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
      keywords: preset.subtitle,
      run: () => appearance.selectPreset(preset.id),
    }));
    const privacyCmd: CommandItem = {
      id: 'action:privacy',
      group: '外观',
      title: `切换隐私遮罩（当前：${privMeta.label}）`,
      keywords: '遮罩 模糊 隐藏 海报 Shift+P',
      hint: 'Shift+P',
      run: () => handleCyclePrivacy(),
    };
    const logout: CommandItem = {
      id: 'action:logout',
      group: '操作',
      title: '退出登录',
      run: () => void onLogout(),
    };
    return [...pages, ...(commandItems ?? []), privacyCmd, ...themes, logout];
  }, [
    appearance,
    commandItems,
    currentPage,
    currentSubTab,
    handleCyclePrivacy,
    onLogout,
    onNavigate,
    paletteOpen,
    privMeta.label,
  ]);

  const itemBadge = (
    key: string,
  ): { count: number; warn?: boolean; info?: boolean; exact?: boolean } => {
    switch (key) {
      case 'offline':
        return { count: offlineActiveCount, info: true };
      case 'review':
        return { count: pendingCount, warn: pendingCount > 0 };
      case 'library':
        return { count: libraryTotalCount, exact: true };
      case 'maintenance':
        return { count: govAlertCount, warn: govAlertCount > 0 };
      case 'rules':
        return { count: learnCount };
      default:
        return { count: 0 };
    }
  };

  const renderNavGroups = (collapsed: boolean, inMobileDrawer: boolean) => (
    <nav className="prism-side-nav" aria-label={inMobileDrawer ? '全部功能目录' : '主导航'}>
      {SIDEBAR_GROUPS.map((group) => (
        <div key={group.id} className="prism-side-group" role="group" aria-label={group.label}>
          {!collapsed ? (
            <div className="prism-side-group-label">{group.label}</div>
          ) : (
            <div className="prism-side-group-sep" aria-hidden="true" />
          )}
          {group.items.map((item) => {
            const Icon = item.icon;
            const isActive = item.isActive(currentPage, currentSubTab);
            const badge = itemBadge(item.key);
            const showRunDot = item.key === 'organize-run' && isRunning;
            const showOpsDot = item.key === 'ops' && (hasOpsError || isRunning);
            const showSetDot = item.key === 'settings' && showSettingsDot;

            return (
              <button
                key={item.key}
                type="button"
                data-testid={inMobileDrawer ? undefined : item.testId}
                title={item.label}
                aria-label={item.label}
                aria-current={isActive ? 'page' : undefined}
                className={`prism-side-item${isActive ? ' is-active' : ''}`}
                onClick={() => {
                  onNavigate(item.page, item.tab);
                  if (inMobileDrawer) setMobileNavOpen(false);
                }}
              >
                <span className="prism-side-item-main">
                  <Icon size={16} aria-hidden="true" />
                  {!collapsed ? <span className="prism-side-item-label">{item.label}</span> : null}
                </span>

                {!collapsed ? (
                  <span className="prism-side-item-tail">
                    {badge.count > 0 ? (
                      <span
                        className={`prism-side-badge${
                          badge.warn ? ' is-warn' : badge.info ? ' is-info' : ''
                        }`}
                        data-testid={inMobileDrawer ? undefined : `nav-badge-${item.page}`}
                      >
                        {formatBadgeCount(badge.count, badge.exact)}
                      </span>
                    ) : null}
                    {showRunDot ? (
                      <span className="prism-side-dot is-live" aria-label="整理运行中" />
                    ) : null}
                    {showOpsDot ? (
                      <span
                        className={`prism-side-dot${hasOpsError ? ' is-danger' : ' is-live'}`}
                        aria-label={hasOpsError ? '运行异常' : '任务运行中'}
                      />
                    ) : null}
                    {showSetDot ? (
                      <span className="prism-side-dot is-warn" aria-label="有设置提醒或可用更新" />
                    ) : null}
                  </span>
                ) : badge.count > 0 || showRunDot || showOpsDot || showSetDot ? (
                  <span
                    className={`prism-side-mini-dot${
                      showOpsDot && hasOpsError
                        ? ' is-danger'
                        : badge.warn || showSetDot
                          ? ' is-warn'
                          : ' is-live'
                    }`}
                    aria-hidden="true"
                  />
                ) : null}
              </button>
            );
          })}
        </div>
      ))}
    </nav>
  );

  const mobileDockItems = [
    {
      key: 'overview' as const,
      tab: undefined,
      label: '概览',
      icon: LayoutDashboard,
      isActive: currentPage === 'overview' && !mobileNavOpen,
    },
    {
      key: 'organize' as const,
      tab: 'run',
      label: '整理',
      icon: Zap,
      isActive: currentPage === 'organize' && !mobileNavOpen,
      badge: pendingCount,
      live: isRunning,
    },
    {
      key: 'library' as const,
      tab: undefined,
      label: '媒体库',
      icon: Clapperboard,
      isActive: currentPage === 'library' && !mobileNavOpen,
    },
    {
      key: 'scraper' as const,
      tab: 'search',
      label: '查番号',
      icon: Search,
      isActive: currentPage === 'scraper' && !mobileNavOpen,
    },
  ];

  const inMobileDock = mobileDockItems.some((m) => m.key === currentPage);

  return (
    <>
      <PrismBackdrop
        dark={dark}
        ambientGlow={appearance.appearance.ambientGlow}
        customAccent={appearance.appearance.customAccent}
      />

      <div className={`prism-app prism-shell${sidebarCollapsed ? ' is-collapsed' : ''}`}>
        {/* 桌面端可收起悬浮玻璃侧栏 */}
        <aside
          className={`prism-sidebar${sidebarCollapsed ? ' is-collapsed' : ''}`}
          aria-label="主侧边栏"
        >
          <div className="prism-side-head">
            <button
              type="button"
              className="prism-brand-btn"
              onClick={() => onNavigate('overview')}
              aria-label="返回概览"
              title={`KuraKeep ${versionText}`}
            >
              <span className="prism-gem-icon" aria-hidden="true">
                <BrandMark size={17} />
              </span>
              {!sidebarCollapsed ? (
                <span className="prism-brand-copy">
                  <strong>KuraKeep</strong>
                  <span className="prism-brand-ver">{versionText}</span>
                </span>
              ) : null}
            </button>

            <button
              type="button"
              className="prism-collapse-btn"
              onClick={toggleSidebarCollapsed}
              title={sidebarCollapsed ? '展开导航栏' : '收起导航栏'}
              aria-label={sidebarCollapsed ? '展开导航栏' : '收起导航栏'}
            >
              {sidebarCollapsed ? <PanelLeftOpen size={15} /> : <PanelLeftClose size={15} />}
            </button>
          </div>

          {renderNavGroups(sidebarCollapsed, false)}

          <div className="prism-side-foot">
            {onOpenAddOffline ? (
              <button
                type="button"
                className="prism-side-action"
                data-testid="global-add-offline"
                onClick={onOpenAddOffline}
                title="新建离线下载任务"
                aria-label="新建离线下载任务"
              >
                <Plus size={15} aria-hidden="true" />
                {!sidebarCollapsed ? <span>新建离线任务</span> : null}
              </button>
            ) : null}

            <div
              className="prism-side-status"
              data-testid="rail-telemetry"
              title={sseConnected ? '实时状态推送已连接' : '实时推送重连中，当前定时刷新'}
            >
              <span
                className={`prism-live-pulse${sseConnected ? '' : ' is-warn'}`}
                aria-hidden="true"
              />
              {!sidebarCollapsed ? (
                <span>{sseConnected ? '实时连接正常' : '定时轮询中'}</span>
              ) : null}
            </div>
          </div>
        </aside>

        {/* 右侧宽屏主工作区 */}
        <div className="prism-main-col">
          <header className="prism-topbar">
            <div className="prism-topbar-left">
              <button
                type="button"
                className="prism-mobile-menu-btn"
                onClick={() => setMobileNavOpen(true)}
                aria-label="打开功能菜单"
              >
                <Menu size={17} />
              </button>

              <div className="prism-crumb" aria-label="当前位置">
                <span className="prism-crumb-group">{currentNavMeta.groupLabel}</span>
                <ChevronRight size={13} className="prism-crumb-sep" aria-hidden="true" />
                <span className="prism-crumb-cur">{currentNavMeta.itemLabel}</span>
              </div>
            </div>

            <button
              type="button"
              className="prism-omni-pill"
              data-testid="cmd-trigger"
              onClick={openPalette}
              aria-label="打开全局搜索与快捷命令"
            >
              <span className="prism-omni-pill-main">
                <Search size={14} aria-hidden="true" />
                <span className="trunc">搜索番号、影片、页面或设置项…</span>
              </span>
              <span className="prism-kbd-chip">{isMac ? '⌘K' : 'Ctrl K'}</span>
            </button>

            <div className="prism-omni-tools">
              <button
                type="button"
                className={`prism-stat-capsule${pendingCount > 0 ? ' is-warn-pill' : ''}`}
                onClick={() => onNavigate('review')}
                title="查看待确认队列"
              >
                <span className="prism-stat-dot" style={{ background: 'var(--warn)' }} />
                <span>待确认 {pendingCount}</span>
              </button>

              <button
                type="button"
                className="prism-stat-capsule"
                onClick={() => onNavigate('offline')}
                title="查看离线下载任务"
              >
                <span className="prism-stat-dot" style={{ background: 'var(--accent)' }} />
                <span>离线 {offlineActiveCount}</span>
              </button>

              {topbarActions}

              {hasUpdate && onOpenUpdate ? (
                <button
                  type="button"
                  className="prism-stat-capsule"
                  onClick={onOpenUpdate}
                  title="发现新版本，点击查看"
                >
                  <span className="prism-stat-dot" style={{ background: 'var(--ok)' }} />
                  <span>有更新</span>
                </button>
              ) : null}

              <button
                type="button"
                className={`prism-stat-capsule is-priv${
                  prism.privacyLevel === 'strict' ? ' is-strict' : ''
                }`}
                data-testid="topbar-privacy-toggle"
                aria-pressed={prism.privacyLevel !== 'open'}
                title={privMeta.tip}
                aria-label={privMeta.tip}
                onClick={handleCyclePrivacy}
              >
                <PrivIcon size={14} aria-hidden="true" />
                <span>{privMeta.label}</span>
              </button>

              <button
                type="button"
                className="prism-glass-orb"
                aria-label={dark ? '切换到浅色模式' : '切换到深色模式'}
                title={dark ? '切换到浅色模式' : '切换到深色模式'}
                onClick={handleToggleTheme}
              >
                {dark ? <Sun size={15} /> : <Moon size={15} />}
              </button>

              <div className="topbar-user-wrap" ref={userMenuWrapRef}>
                <button
                  ref={userMenuTriggerRef}
                  type="button"
                  className="prism-glass-orb"
                  onClick={() => setUserMenuOpen((prev) => !prev)}
                  aria-haspopup="menu"
                  aria-expanded={userMenuOpen}
                  aria-label={`当前账号 ${displayUsername}，打开账号菜单`}
                  title={`当前账号：${displayUsername}`}
                  data-testid="topbar-user-pill"
                  style={{ position: 'relative', fontWeight: 700, fontSize: '12.5px' }}
                >
                  <span>{userInitial}</span>
                  {hasCredentialAlert ? (
                    <span
                      className="topbar-user-dot"
                      style={{ position: 'absolute', top: '4px', right: '4px' }}
                      aria-hidden="true"
                    />
                  ) : null}
                </button>

                {userMenuOpen ? (
                  <div className="pop topbar-user-menu" role="menu" aria-label="账号菜单">
                    <div className="topbar-user-menu-head">
                      <span className="topbar-user-menu-name">
                        {displayUsername} · {versionText}
                      </span>
                      {hasCredentialAlert ? (
                        <span className="topbar-user-menu-warn">
                          默认密码，建议尽快修改
                        </span>
                      ) : null}
                    </div>
                    <div className="topbar-user-menu-sep" role="separator" />
                    <button
                      type="button"
                      className="topbar-user-menu-item"
                      role="menuitem"
                      onClick={() => {
                        setUserMenuOpen(false);
                        onNavigate('settings', 'appearance');
                      }}
                    >
                      <Palette size={15} aria-hidden="true" />
                      <span>外观与主题</span>
                    </button>
                    <button
                      type="button"
                      className="topbar-user-menu-item"
                      role="menuitem"
                      onClick={() => {
                        setUserMenuOpen(false);
                        onNavigate('settings', 'security');
                      }}
                    >
                      <ShieldCheck size={15} aria-hidden="true" />
                      <span>账号与对外 API</span>
                    </button>
                    <button
                      type="button"
                      className="topbar-user-menu-item"
                      role="menuitem"
                      onClick={() => {
                        setUserMenuOpen(false);
                        onNavigate('settings', 'storage');
                      }}
                    >
                      <Settings size={15} aria-hidden="true" />
                      <span>系统设置</span>
                    </button>
                    <button
                      type="button"
                      className="topbar-user-menu-item"
                      role="menuitem"
                      onClick={() => {
                        setUserMenuOpen(false);
                        onNavigate('ops', 'health');
                      }}
                    >
                      <HeartPulse size={15} aria-hidden="true" />
                      <span>系统体检与备份</span>
                    </button>
                    <div className="topbar-user-menu-sep" role="separator" />
                    <button
                      type="button"
                      className="topbar-user-menu-item is-danger"
                      role="menuitem"
                      onClick={() => {
                        setUserMenuOpen(false);
                        void onLogout();
                      }}
                    >
                      <LogOut size={15} aria-hidden="true" />
                      <span>退出登录</span>
                    </button>
                  </div>
                ) : null}
              </div>
            </div>
          </header>

          <main className="prism-workspace workspace">{children}</main>
        </div>
      </div>

      {/* 移动端紧凑底栏（仅 < 1024px 显示） */}
      <nav className="prism-mobile-dock" aria-label="移动端主导航">
        {mobileDockItems.map(({ key, tab, label, icon: Icon, isActive, badge, live }) => (
          <button
            key={key}
            type="button"
            data-testid={`dock-${key}`}
            className={`prism-mobile-dock-btn${isActive ? ' is-active' : ''}`}
            aria-current={isActive ? 'page' : undefined}
            onClick={() => {
              setMobileNavOpen(false);
              onNavigate(key, tab);
            }}
          >
            <Icon size={18} aria-hidden="true" />
            <span>{label}</span>
            {badge && badge > 0 ? (
              <span className="prism-mobile-badge">{badge > 99 ? '99+' : badge}</span>
            ) : live ? (
              <span className="prism-mobile-dot" aria-hidden="true" />
            ) : null}
          </button>
        ))}
        <button
          type="button"
          data-testid="dock-more"
          className={`prism-mobile-dock-btn${!inMobileDock || mobileNavOpen ? ' is-active' : ''}`}
          aria-expanded={mobileNavOpen}
          onClick={() => setMobileNavOpen((v) => !v)}
        >
          <MoreHorizontal size={18} aria-hidden="true" />
          <span>全部</span>
          {govAlertCount > 0 || showSettingsDot || hasOpsError ? (
            <span className="prism-mobile-dot" aria-hidden="true" />
          ) : null}
        </button>
      </nav>

      {/* 移动端全功能抽屉 */}
      {mobileNavOpen
        ? createPortal(
            <div
              className="prism-mobile-drawer-mask"
              role="dialog"
              aria-modal="true"
              aria-label="全部功能导航"
              onClick={(e) => {
                if (e.target === e.currentTarget) setMobileNavOpen(false);
              }}
            >
              <div className="prism-mobile-drawer">
                <div className="prism-mobile-drawer-head">
                  <div className="prism-brand-btn" style={{ pointerEvents: 'none' }}>
                    <span className="prism-gem-icon" aria-hidden="true">
                      <BrandMark size={16} />
                    </span>
                    <span className="prism-brand-copy">
                      <strong>KuraKeep</strong>
                      <span className="prism-brand-ver">{versionText}</span>
                    </span>
                  </div>
                  <button
                    type="button"
                    className="prism-collapse-btn"
                    onClick={() => setMobileNavOpen(false)}
                    aria-label="关闭菜单"
                  >
                    <X size={16} />
                  </button>
                </div>
                <div className="prism-mobile-drawer-body">
                  {renderNavGroups(false, true)}
                </div>
                {onOpenAddOffline ? (
                  <div className="prism-mobile-drawer-foot">
                    <button
                      type="button"
                      className="prism-side-action"
                      onClick={() => {
                        setMobileNavOpen(false);
                        onOpenAddOffline();
                      }}
                    >
                      <Plus size={15} aria-hidden="true" />
                      <span>新建离线任务</span>
                    </button>
                  </div>
                ) : null}
              </div>
            </div>,
            document.body,
          )
        : null}

      <CommandPalette
        open={paletteOpen}
        onClose={closePalette}
        onOpen={openPalette}
        onLibrarySearch={onLibrarySearch}
        items={items}
        placeholder="搜索页面、番号、演员或设置项"
      />
    </>
  );
}
