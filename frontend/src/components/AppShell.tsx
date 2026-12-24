import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from 'react';
import {
  Clapperboard,
  Download,
  Eye,
  EyeOff,
  FlaskConical,
  FolderOpen,
  HeartPulse,
  Inbox,
  LayoutDashboard,
  Link2,
  ListChecks,
  LogOut,
  Moon,
  Palette,
  Plus,
  Search,
  Settings,
  ShieldCheck,
  Subtitles,
  Sun,
  Terminal,
  Users,
  Wrench,
  Zap,
  type LucideIcon,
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

type DockSpaceId = 'overview' | 'ingest' | 'media' | 'lookup' | 'maintain' | 'system';

interface SpaceSubItem {
  key: string;
  page: CanonicalNavPage;
  tab?: NavSubTab;
  label: string;
  icon: LucideIcon;
  testId: string;
  isActive: (page: CanonicalNavPage, subTab?: NavSubTab) => boolean;
}

interface DockSpaceDef {
  id: DockSpaceId;
  label: string;
  tip: string;
  icon: LucideIcon;
  defaultPage: CanonicalNavPage;
  defaultTab?: NavSubTab;
  pages: readonly SpaceSubItem[];
}

const DOCK_SPACES: readonly DockSpaceDef[] = [
  {
    id: 'overview',
    label: '概览',
    tip: '工作台概览',
    icon: LayoutDashboard,
    defaultPage: 'overview',
    pages: [
      {
        key: 'overview',
        page: 'overview',
        label: '概览',
        icon: LayoutDashboard,
        testId: 'nav-overview',
        isActive: (p) => p === 'overview',
      },
    ],
  },
  {
    id: 'ingest',
    label: '整理',
    tip: '入库与下载',
    icon: Zap,
    defaultPage: 'organize',
    defaultTab: 'run',
    pages: [
      {
        key: 'organize-run',
        page: 'organize',
        tab: 'run',
        label: '自动整理',
        icon: Zap,
        testId: 'nav-organize',
        isActive: (p, t) => p === 'organize' && t !== 'inbox',
      },
      {
        key: 'organize-inbox',
        page: 'organize',
        tab: 'inbox',
        label: '手动整理',
        icon: Inbox,
        testId: 'nav-manual-inbox',
        isActive: (p, t) => p === 'organize' && t === 'inbox',
      },
      {
        key: 'review',
        page: 'review',
        label: '待确认',
        icon: ListChecks,
        testId: 'nav-review',
        isActive: (p) => p === 'review',
      },
      {
        key: 'offline',
        page: 'offline',
        label: '离线下载',
        icon: Download,
        testId: 'nav-offline',
        isActive: (p) => p === 'offline',
      },
    ],
  },
  {
    id: 'media',
    label: '媒体库',
    tip: '媒体资产管理',
    icon: Clapperboard,
    defaultPage: 'library',
    pages: [
      {
        key: 'library',
        page: 'library',
        label: '媒体库',
        icon: Clapperboard,
        testId: 'nav-library',
        isActive: (p) => p === 'library',
      },
      {
        key: 'actors',
        page: 'actors',
        label: '演员管理',
        icon: Users,
        testId: 'nav-actors',
        isActive: (p) => p === 'actors',
      },
      {
        key: 'subtitles',
        page: 'subtitles',
        label: '字幕中心',
        icon: Subtitles,
        testId: 'nav-subtitles',
        isActive: (p) => p === 'subtitles',
      },
      {
        key: 'explorer',
        page: 'explorer',
        label: '云盘浏览',
        icon: FolderOpen,
        testId: 'nav-explorer',
        isActive: (p) => p === 'explorer',
      },
    ],
  },
  {
    id: 'lookup',
    label: '查番号',
    tip: '番号与 URL 刮削查询',
    icon: Search,
    defaultPage: 'scraper',
    defaultTab: 'search',
    pages: [
      {
        key: 'scraper',
        page: 'scraper',
        tab: 'search',
        label: '番号查询',
        icon: Search,
        testId: 'nav-scraper',
        isActive: (p) => p === 'scraper',
      },
    ],
  },
  {
    id: 'maintain',
    label: '维护',
    tip: '洗版、STRM 与规则',
    icon: Wrench,
    defaultPage: 'maintenance',
    pages: [
      {
        key: 'maintenance',
        page: 'maintenance',
        label: '补齐与洗版',
        icon: ShieldCheck,
        testId: 'nav-maintenance',
        isActive: (p) => p === 'maintenance',
      },
      {
        key: 'strm',
        page: 'strm',
        tab: 'sync',
        label: 'STRM 同步',
        icon: Link2,
        testId: 'nav-strm',
        isActive: (p) => p === 'strm',
      },
      {
        key: 'rules',
        page: 'rules',
        label: '规则与测试',
        icon: FlaskConical,
        testId: 'nav-rules',
        isActive: (p) => p === 'rules',
      },
    ],
  },
  {
    id: 'system',
    label: '设置',
    tip: '系统设置与运维日志',
    icon: Settings,
    defaultPage: 'settings',
    defaultTab: 'storage',
    pages: [
      {
        key: 'settings',
        page: 'settings',
        tab: 'storage',
        label: '系统设置',
        icon: Settings,
        testId: 'nav-settings',
        isActive: (p) => p === 'settings',
      },
      {
        key: 'ops',
        page: 'ops',
        label: '运维与日志',
        icon: Terminal,
        testId: 'nav-ops',
        isActive: (p) => p === 'ops',
      },
    ],
  },
];

function resolveSpaceForPage(
  page: CanonicalNavPage,
  subTab?: NavSubTab,
): DockSpaceDef {
  return (
    DOCK_SPACES.find((sp) =>
      sp.pages.some((p) => p.isActive(page, subTab)),
    ) ??
    DOCK_SPACES.find((sp) => sp.pages.some((p) => p.page === page)) ??
    DOCK_SPACES[0]!
  );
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
  const toast = useToast();
  const prism = usePrismState();
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const userMenuWrapRef = useRef<HTMLDivElement>(null);
  const userMenuTriggerRef = useRef<HTMLButtonElement>(null);
  const dockRef = useRef<HTMLElement>(null);

  const dark = appearance.resolvedScheme === 'dark';
  const activeSpace = resolveSpaceForPage(currentPage, currentSubTab);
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
  const versionText = formatDisplayVersion(versionInfo?.current?.version);
  const displayUsername = username?.trim() || 'admin';
  const userInitial = displayUsername.slice(0, 1).toUpperCase() || 'A';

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

  // 卡片指针追踪微高光（精细指针设备）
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

  // 磁吸 Dock 平滑抬升动效（精细指针设备 + 尊重减少动画）
  useEffect(() => {
    const dock = dockRef.current;
    if (
      !dock ||
      !window.matchMedia('(hover: hover) and (pointer: fine)').matches ||
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      return;
    }
    const onMove = (e: PointerEvent) => {
      const items = dock.querySelectorAll<HTMLElement>('.prism-dock-item');
      const range = 148;
      items.forEach((btn) => {
        const r = btn.getBoundingClientRect();
        const dist = Math.abs(e.clientX - (r.left + r.width / 2));
        const k = dist < range ? Math.cos((dist / range) * (Math.PI / 2)) : 0;
        const sc = 1 + k * (btn.classList.contains('is-active') ? 0.08 : 0.14);
        const lift = -k * 7;
        btn.style.transform = `translateY(${lift.toFixed(1)}px) scale(${sc.toFixed(3)})`;
      });
    };
    const onLeave = () => {
      dock.querySelectorAll<HTMLElement>('.prism-dock-item').forEach((b) => {
        b.style.transform = '';
      });
    };
    dock.addEventListener('pointermove', onMove);
    dock.addEventListener('pointerleave', onLeave);
    return () => {
      dock.removeEventListener('pointermove', onMove);
      dock.removeEventListener('pointerleave', onLeave);
    };
  }, []);

  // 关闭账号菜单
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

  const badgeForSubItem = (
    key: string,
  ): { count: number; warn?: boolean; live?: boolean; exact?: boolean } => {
    switch (key) {
      case 'organize-run':
        return { count: 0, live: isRunning };
      case 'review':
        return { count: pendingCount, warn: pendingCount > 0 };
      case 'offline':
        return { count: offlineActiveCount };
      case 'library':
        return { count: libraryTotalCount, exact: true };
      case 'maintenance':
        return { count: govAlertCount, warn: govAlertCount > 0 };
      case 'rules':
        return { count: learnCount };
      case 'ops':
        return { count: 0, warn: hasOpsError, live: !hasOpsError && isRunning };
      case 'settings':
        return { count: 0, warn: hasUpdate || hasCredentialAlert };
      default:
        return { count: 0 };
    }
  };

  const dockBadge = (spaceId: DockSpaceId): { text: string; live?: boolean; warn?: boolean } | null => {
    if (spaceId === 'ingest') {
      if (isRunning) return { text: '•', live: true };
      const sum = pendingCount + offlineActiveCount;
      if (sum > 0) return { text: sum > 99 ? '99+' : String(sum), warn: pendingCount > 0 };
    }
    if (spaceId === 'maintain' && govAlertCount > 0) {
      return { text: govAlertCount > 99 ? '99+' : String(govAlertCount), warn: true };
    }
    if (spaceId === 'system' && (hasOpsError || hasUpdate || hasCredentialAlert)) {
      return { text: '!', warn: true };
    }
    return null;
  };

  return (
    <>
      <PrismBackdrop
        dark={dark}
        ambientGlow={appearance.appearance.ambientGlow}
        customAccent={appearance.appearance.customAccent}
      />

      <div className="prism-app">
        <header className="prism-omni-bar">
          <button
            type="button"
            className="prism-brand-gem"
            onClick={() => onNavigate('overview')}
            aria-label="KuraKeep 概览"
            title={`KuraKeep ${versionText} · ${sseConnected ? '实时推送在线' : '定时轮询中'}`}
          >
            <span className="prism-gem-icon" aria-hidden="true">
              <BrandMark size={17} />
            </span>
            <strong className="prism-brand-title">KuraKeep</strong>
            <span className="prism-brand-ver">{versionText}</span>
            <span
              className={`prism-live-pulse${sseConnected ? '' : ' is-warn'}`}
              data-testid="rail-telemetry"
              aria-hidden="true"
            />
          </button>

          <button
            type="button"
            className="prism-omni-pill"
            data-testid="cmd-trigger"
            onClick={openPalette}
            aria-label="打开全局搜索与快捷命令"
          >
            <span className="prism-omni-pill-main">
              <Search size={15} aria-hidden="true" />
              <span className="trunc">搜索番号、影片、页面或设置项…</span>
            </span>
            <span className="prism-kbd-chip">{isMac ? '⌘K' : 'Ctrl K'}</span>
          </button>

          <div className="prism-omni-tools">
            <button
              type="button"
              className={`prism-stat-capsule${pendingCount > 0 ? ' is-warn-pill' : ''}`}
              onClick={() => onNavigate('review')}
              data-testid="nav-review-quick"
              title="查看待确认队列"
            >
              <span className="prism-stat-dot" style={{ background: 'var(--warn)' }} />
              <span>待确认 {pendingCount}</span>
            </button>
            <button
              type="button"
              className="prism-stat-capsule"
              onClick={() => onNavigate('offline')}
              data-testid="nav-offline-quick"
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
                title="有新版本可用"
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

        {activeSpace.pages.length > 1 ? (
          <nav className="prism-subnav-bar" aria-label={`${activeSpace.label}子功能导航`}>
            <div className="prism-seg-glass">
              {activeSpace.pages.map((item) => {
                const Icon = item.icon;
                const isActive = item.isActive(currentPage, currentSubTab);
                const b = badgeForSubItem(item.key);
                return (
                  <button
                    key={item.key}
                    type="button"
                    data-testid={item.testId}
                    className={`prism-seg-btn${isActive ? ' is-active' : ''}`}
                    aria-current={isActive ? 'page' : undefined}
                    onClick={() => onNavigate(item.page, item.tab)}
                  >
                    <Icon size={14} aria-hidden="true" />
                    <span>{item.label}</span>
                    {b.count > 0 ? (
                      <span
                        className={`prism-seg-badge${b.warn ? ' is-warn' : ''}`}
                        data-testid={`nav-badge-${item.page}`}
                      >
                        {b.exact
                          ? b.count.toLocaleString('en-US')
                          : b.count > 99
                            ? '99+'
                            : b.count}
                      </span>
                    ) : b.live ? (
                      <span className="prism-seg-dot is-live" aria-hidden="true" />
                    ) : b.warn ? (
                      <span className="prism-seg-dot is-warn" aria-hidden="true" />
                    ) : null}
                  </button>
                );
              })}
            </div>
          </nav>
        ) : null}

        <main className="prism-workspace workspace">{children}</main>
      </div>

      {/* 底部全幅悬浮磁吸 Dock（所有主空间带文字直达，无传统左侧栏） */}
      <div className="prism-dock-anchor">
        <nav
          ref={dockRef}
          className="prism-magic-dock"
          aria-label="主功能导航栏"
        >
          {DOCK_SPACES.map((sp) => {
            const Icon = sp.icon;
            const isActive = activeSpace.id === sp.id;
            const badge = dockBadge(sp.id);
            return (
              <button
                key={sp.id}
                type="button"
                data-testid={`dock-${sp.defaultPage}`}
                className={`prism-dock-item${isActive ? ' is-active' : ''}`}
                aria-current={isActive ? 'page' : undefined}
                aria-label={sp.tip}
                title={sp.tip}
                onClick={() => onNavigate(sp.defaultPage, sp.defaultTab)}
              >
                <Icon aria-hidden="true" />
                <span className="prism-dock-lbl">{sp.label}</span>
                {badge ? (
                  <span
                    className={`prism-dock-badge${
                      badge.live ? ' is-live' : badge.warn ? ' is-warn' : ''
                    }`}
                  >
                    {badge.text}
                  </span>
                ) : null}
              </button>
            );
          })}
          <span className="prism-dock-sep" aria-hidden="true" />
          {onOpenAddOffline ? (
            <button
              type="button"
              className="prism-dock-item is-icon-only prism-dock-extra-add"
              data-testid="global-add-offline"
              aria-label="新建离线下载"
              title="新建离线下载"
              onClick={onOpenAddOffline}
            >
              <Plus aria-hidden="true" />
              <span className="prism-dock-tip">新建离线</span>
            </button>
          ) : null}
          <button
            type="button"
            className="prism-dock-item is-icon-only"
            aria-label="全局搜索"
            title={`全局搜索 (${isMac ? '⌘K' : 'Ctrl K'})`}
            onClick={openPalette}
          >
            <Search aria-hidden="true" />
            <span className="prism-dock-tip">搜索 {isMac ? '⌘K' : 'Ctrl K'}</span>
          </button>
        </nav>
      </div>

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
