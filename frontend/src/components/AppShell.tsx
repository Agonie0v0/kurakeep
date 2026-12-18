import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import {
  ChevronDown,
  ChevronRight,
  Eye,
  EyeOff,
  HeartPulse,
  LogOut,
  Moon,
  PanelLeft,
  Palette,
  Plus,
  Search,
  Settings,
  ShieldCheck,
  Sun,
} from 'lucide-react';
import { formatDisplayVersion } from '../lib/format';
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
  getSectionTabLabel,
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

const isMac =
  typeof navigator !== 'undefined' &&
  /Mac|iPhone|iPad/i.test(navigator.platform || navigator.userAgent || '');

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
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const userMenuWrapRef = useRef<HTMLDivElement>(null);
  const userMenuTriggerRef = useRef<HTMLButtonElement>(null);
  const [collapsed, setCollapsed] = useState(() => {
    try { return localStorage.getItem('kurakeep.rail') === 'collapsed'; }
    catch { return false; }
  });
  const dark = appearance.resolvedScheme === 'dark';
  const privacyMode = appearance.appearance.privacyMode;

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

  const openPalette = useCallback(() => {
    setPaletteOpen(true);
    onOpenCommandPalette?.();
  }, [onOpenCommandPalette]);
  const closePalette = useCallback(() => setPaletteOpen(false), []);

  const isRunning = Boolean(status?.running);
  const hasOpsError = Boolean(status?.last_error);
  const hasUpdate = Boolean(updateCheck?.update_available);
  const hasSettingsAlert = Boolean(
    hasUpdate || defaultPassword || defaultCredentials,
  );

  const sectionMeta = SECTION_META[currentPage] ?? SECTION_META.overview;
  const groupLabel = getSectionGroupLabel(currentPage);
  const subTabLabel = getSectionTabLabel(currentPage, currentSubTab);
  const versionText = formatDisplayVersion(versionInfo?.current?.version);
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
      title: '隐私模式（隐藏封面）',
      keywords: '遮罩 海报 剧照 演员头像',
      hint: privacyMode ? '已开启' : undefined,
      run: () => appearance.setPrivacyMode(!privacyMode),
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
    paletteOpen,
    currentPage,
    currentSubTab,
    onLogout,
    onNavigate,
    privacyMode,
  ]);

  const breadcrumbContent = (
    <>
      {currentPage !== 'overview' && (
        <>
          <span className="topbar-crumb-group">{groupLabel}</span>
          <ChevronRight className="topbar-crumb-sep" aria-hidden="true" />
        </>
      )}
      <span className={subTabLabel ? 'topbar-crumb-group' : 'topbar-crumb-cur'}>
        {sectionMeta.name}
      </span>
      {subTabLabel ? (
        <>
          <ChevronRight className="topbar-crumb-sep" aria-hidden="true" />
          <span className="topbar-crumb-cur">{subTabLabel}</span>
        </>
      ) : null}
    </>
  );

  const displayUsername = username?.trim() || 'admin';
  const userInitial = displayUsername.slice(0, 1).toUpperCase() || 'A';

  return (
    <div className={`app${collapsed ? ' rail-collapsed' : ''}`}>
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

        <button className="rail-foot" data-testid="rail-telemetry" onClick={() => onNavigate('ops', 'health')} title="查看系统体检">
          <span className={`dot ${sseConnected ? 'ok' : 'warn'}`} />
          <span>{sseConnected ? '实时更新' : '定时更新'}</span>
          <span className="brand-ver">{versionText}</span>
        </button>
      </aside>

      <div className="main">
        <header className="topbar">
          <nav className="topbar-crumb" aria-label="当前位置">
            <button
              className="topbar-icon rail-toggle"
              aria-label={collapsed ? '展开侧栏' : '收起侧栏'}
              aria-expanded={!collapsed}
              onClick={() => {
                setCollapsed(!collapsed);
                try { localStorage.setItem('kurakeep.rail', collapsed ? 'expanded' : 'collapsed'); }
                catch { /* The toggle still works without browser storage. */ }
              }}
            ><PanelLeft /></button>
            <span className="mobile-brand brand-mark"><BrandMark /></span>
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
                <span className="trunc">搜索页面、影片或操作</span>
              </span>
              <span className="kbd">{isMac ? '⌘ K' : 'Ctrl K'}</span>
            </button>
            {onOpenAddOffline ? (
              <button
                type="button"
                className="btn topbar-add-offline"
                data-testid="global-add-offline"
                aria-label="新建离线任务"
                onClick={onOpenAddOffline}
              >
                <Plus size={14} aria-hidden="true" />
                <span className="btn-label">新建离线任务</span>
              </button>
            ) : null}
            {topbarActions}
            {hasUpdate && onOpenUpdate ? (
              <button
                type="button"
                className="btn btn-sm topbar-update"
                onClick={onOpenUpdate}
                title="有新版本可用"
              >
                <span className="badge b-accent">新版本</span>
              </button>
            ) : null}
            <button
              className="topbar-icon"
              aria-label={dark ? '切换到浅色' : '切换到深色'}
              title={dark ? '切换到浅色' : '切换到深色'}
              onClick={() => appearance.setMode(dark ? 'light' : 'dark')}
            >{dark ? <Sun /> : <Moon />}</button>
            <button
              type="button"
              className={`topbar-icon topbar-privacy-btn${privacyMode ? ' is-active' : ''}`}
              data-testid="topbar-privacy-toggle"
              aria-pressed={privacyMode}
              aria-label="隐私模式：隐藏全站封面"
              title="隐私模式：隐藏全站封面"
              onClick={() => appearance.setPrivacyMode(!privacyMode)}
            >
              {privacyMode ? (
                <EyeOff size={15} aria-hidden="true" />
              ) : (
                <Eye size={15} aria-hidden="true" />
              )}
            </button>
            <div className="topbar-user-wrap" ref={userMenuWrapRef}>
              <button
                ref={userMenuTriggerRef}
                type="button"
                className="topbar-user-pill"
                onClick={() => setUserMenuOpen((prev) => !prev)}
                aria-haspopup="menu"
                aria-expanded={userMenuOpen}
                aria-label={`当前账号 ${displayUsername}，打开账号菜单`}
                title={`当前账号：${displayUsername}`}
                data-testid="topbar-user-pill"
              >
                <span className="topbar-user-avatar" aria-hidden="true">
                  {userInitial}
                </span>
                <span className="topbar-user-name">{displayUsername}</span>
                {defaultCredentials || defaultPassword ? (
                  <span
                    className="topbar-user-dot"
                    title="建议修改默认登录凭据"
                    aria-hidden="true"
                  />
                ) : null}
                <ChevronDown
                  size={14}
                  className={`topbar-user-chevron${userMenuOpen ? ' is-open' : ''}`}
                  aria-hidden="true"
                />
              </button>

              {userMenuOpen ? (
                <div
                  className="pop topbar-user-menu"
                  role="menu"
                  aria-label="账号菜单"
                >
                  <div className="topbar-user-menu-head">
                    <span className="topbar-user-menu-name">
                      {displayUsername}
                    </span>
                    {defaultCredentials || defaultPassword ? (
                      <span className="topbar-user-menu-warn">
                        默认密码，建议修改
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
                      onNavigate('settings', 'system');
                    }}
                  >
                    <ShieldCheck size={15} aria-hidden="true" />
                    <span>账号与安全</span>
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
                    <span>体检与备份</span>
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

        <main className="workspace">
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
        onLibrarySearch={onLibrarySearch}
        items={items}
        placeholder="搜索页面、影片或操作"
      />
    </div>
  );
}
