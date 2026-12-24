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
  ChevronDown,
  Clapperboard,
  Download,
  Eye,
  EyeOff,
  FlaskConical,
  FolderOpen,
  HeartPulse,
  Home,
  Link2,
  ListChecks,
  LogOut,
  Moon,
  Palette,
  Plus,
  Radar,
  Search,
  Settings,
  ShieldCheck,
  Subtitles,
  Sun,
  Terminal,
  Users,
  Workflow,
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

type DockSpaceId = 'home' | 'pipeline' | 'vault' | 'scraper' | 'tools' | 'system';

interface SpaceSubItem {
  page: CanonicalNavPage;
  label: string;
  icon: LucideIcon;
}

interface DockSpaceDef {
  id: DockSpaceId;
  label: string;
  tip: string;
  icon: LucideIcon;
  defaultPage: CanonicalNavPage;
  pages: readonly SpaceSubItem[];
}

const DOCK_SPACES: readonly DockSpaceDef[] = [
  {
    id: 'home',
    label: '剧场',
    tip: '光学剧场',
    icon: Home,
    defaultPage: 'overview',
    pages: [{ page: 'overview', label: '光学剧场', icon: Home }],
  },
  {
    id: 'pipeline',
    label: '流水线',
    tip: '整理流水线',
    icon: Workflow,
    defaultPage: 'organize',
    pages: [
      { page: 'organize', label: '整理中心', icon: Zap },
      { page: 'review', label: '待确认审片室', icon: ListChecks },
      { page: 'offline', label: '离线下载', icon: Download },
    ],
  },
  {
    id: 'vault',
    label: '媒体库',
    tip: '全息媒体库',
    icon: Clapperboard,
    defaultPage: 'library',
    pages: [
      { page: 'library', label: '全息媒体库', icon: Clapperboard },
      { page: 'actors', label: '演员星图', icon: Users },
      { page: 'subtitles', label: '字幕中心', icon: Subtitles },
    ],
  },
  {
    id: 'scraper',
    label: '刮削台',
    tip: '多源刮削台',
    icon: Radar,
    defaultPage: 'scraper',
    pages: [{ page: 'scraper', label: '多源刮削中心', icon: Radar }],
  },
  {
    id: 'tools',
    label: '工具',
    tip: '洗版与工具',
    icon: FlaskConical,
    defaultPage: 'maintenance',
    pages: [
      { page: 'maintenance', label: '补齐与洗版', icon: ShieldCheck },
      { page: 'strm', label: 'STRM & 302', icon: Link2 },
      { page: 'explorer', label: '云盘浏览', icon: FolderOpen },
      { page: 'rules', label: '规则实验室', icon: FlaskConical },
    ],
  },
  {
    id: 'system',
    label: '系统',
    tip: '系统与运维',
    icon: Palette,
    defaultPage: 'settings',
    pages: [
      { page: 'settings', label: '系统与主题', icon: Settings },
      { page: 'ops', label: '运维与日志', icon: Terminal },
    ],
  },
];

function resolveSpaceForPage(page: CanonicalNavPage): DockSpaceDef {
  return (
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
  const activeSpace = resolveSpaceForPage(currentPage);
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
  const govAlertCount = dupCount + deadlinkCount + embyPendingCount;
  const versionText = formatDisplayVersion(versionInfo?.current?.version);
  const displayUsername = username?.trim() || 'admin';
  const userInitial = displayUsername.slice(0, 1).toUpperCase() || 'A';

  // Shift+P 0ms Boss Key Privacy Toggle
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
          toast.warning('Boss Key 触发：全站封面已隐身锁死');
        } else {
          toast.success(`已恢复隐私模式：${PRIVACY_LEVEL_META[next].label}`);
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [appearance, prism, toast]);

  // Pointer-tracking iridescent highlight on .crystal-lens cards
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

  // Cosine-Wave Magnetic Dock Magnification (fine pointers only)
  useEffect(() => {
    const dock = dockRef.current;
    if (!dock || !window.matchMedia('(hover: hover) and (pointer: fine)').matches) {
      return;
    }
    const onMove = (e: PointerEvent) => {
      const items = dock.querySelectorAll<HTMLElement>('.prism-dock-item');
      const range = 118;
      items.forEach((btn) => {
        const r = btn.getBoundingClientRect();
        const dist = Math.abs(e.clientX - (r.left + r.width / 2));
        const k = dist < range ? Math.cos((dist / range) * (Math.PI / 2)) : 0;
        const sc = 1 + k * (btn.classList.contains('is-active') ? 0.14 : 0.34);
        const lift = -k * 9;
        btn.style.transform = `translateY(${lift.toFixed(1)}px) scale(${sc.toFixed(3)})`;
      });
    };
    const onLeave = () => {
      dock
        .querySelectorAll<HTMLElement>('.prism-dock-item')
        .forEach((b) => {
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

  // Close user menu on outside click / Escape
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
    toast.success(`隐私模式：${PRIVACY_LEVEL_META[next].label}`);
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
      title: `切换三级隐私面纱（当前：${privMeta.label}）`,
      keywords: '遮罩 雾幕 隐身 海报 Shift+P',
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

  const badgeForSubPage = (page: CanonicalNavPage): { count: number; warn?: boolean } => {
    switch (page) {
      case 'review':
        return { count: pendingCount, warn: pendingCount > 0 };
      case 'offline':
        return { count: offlineActiveCount };
      case 'library':
        return { count: libraryTotalCount };
      case 'maintenance':
        return { count: govAlertCount, warn: govAlertCount > 0 };
      case 'rules':
        return { count: learnCount };
      default:
        return { count: 0 };
    }
  };

  const dockBadge = (spaceId: DockSpaceId): { text: string; live?: boolean } | null => {
    if (spaceId === 'pipeline') {
      if (isRunning) return { text: '•', live: true };
      const sum = pendingCount + offlineActiveCount;
      if (sum > 0) return { text: sum > 99 ? '99+' : String(sum) };
    }
    if (spaceId === 'tools' && govAlertCount > 0) {
      return { text: govAlertCount > 99 ? '99+' : String(govAlertCount) };
    }
    if (spaceId === 'system' && (hasOpsError || hasUpdate || defaultPassword || defaultCredentials)) {
      return { text: '!' };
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
            aria-label="KuraKeep 光学剧场"
            title={`KuraKeep ${versionText} · ${sseConnected ? '实时推送在线' : '定时轮询中'}`}
          >
            <span className="prism-gem-icon" aria-hidden="true">
              <BrandMark size={17} />
            </span>
            <strong style={{ fontSize: '15px', letterSpacing: '-0.03em' }}>
              KuraKeep
            </strong>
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
            aria-label="打开全局命令面板"
          >
            <span className="prism-omni-pill-main">
              <Search size={15} aria-hidden="true" />
              <span className="trunc">直搜番号、馆藏影片或按指令快捷跳转…</span>
            </span>
            <span className="prism-kbd-chip">{isMac ? '⌘K' : 'Ctrl K'}</span>
          </button>

          <div className="prism-omni-tools">
            <button
              type="button"
              className="prism-stat-capsule"
              onClick={() => onNavigate('review')}
              data-testid="nav-review"
            >
              <span className="prism-stat-dot" style={{ background: 'var(--warn)' }} />
              <span>待审 {pendingCount}</span>
            </button>
            <button
              type="button"
              className="prism-stat-capsule"
              onClick={() => onNavigate('offline')}
              data-testid="nav-offline"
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
                <span>新版本</span>
              </button>
            ) : null}
            <button
              type="button"
              className={`prism-stat-capsule is-priv${prism.privacyLevel === 'strict' ? ' is-strict' : ''}`}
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
              aria-label={dark ? '切换到浅色流光' : '切换到深空暗色'}
              title={dark ? '切换到浅色流光' : '切换到深空暗色'}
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
                {defaultCredentials || defaultPassword ? (
                  <span
                    className="topbar-user-dot"
                    style={{ position: 'absolute', top: '4px', right: '4px' }}
                    aria-hidden="true"
                  />
                ) : null}
                <ChevronDown size={11} style={{ display: 'none' }} aria-hidden="true" />
              </button>

              {userMenuOpen ? (
                <div
                  className="pop topbar-user-menu"
                  role="menu"
                  aria-label="账号菜单"
                >
                  <div className="topbar-user-menu-head">
                    <span className="topbar-user-menu-name">
                      {displayUsername} · {versionText}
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
                    <span>活态棱镜主题</span>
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
                    <span>全链路体检与备份</span>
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
          <nav className="prism-subnav-bar" aria-label={`${activeSpace.label}子工作空间`}>
            <div className="prism-seg-glass">
              {activeSpace.pages.map(({ page, label, icon: Icon }) => {
                const isActive = currentPage === page;
                const b = badgeForSubPage(page);
                return (
                  <button
                    key={page}
                    type="button"
                    data-testid={`nav-${page}`}
                    className={`prism-seg-btn${isActive ? ' is-active' : ''}`}
                    aria-current={isActive ? 'page' : undefined}
                    onClick={() => onNavigate(page)}
                  >
                    <Icon size={14} aria-hidden="true" />
                    <span>{label}</span>
                    {b.count > 0 && page !== 'library' ? (
                      <span
                        className={`prism-seg-badge${b.warn ? ' is-warn' : ''}`}
                        data-testid={`nav-badge-${page}`}
                      >
                        {b.count > 99 ? '99+' : b.count}
                      </span>
                    ) : null}
                  </button>
                );
              })}
            </div>
          </nav>
        ) : null}

        <main className="prism-workspace workspace">{children}</main>
      </div>

      <div className="prism-dock-anchor">
        <nav
          ref={dockRef}
          className="prism-magic-dock"
          aria-label="PRISM 磁吸工作空间 Dock"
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
                onClick={() => onNavigate(sp.defaultPage)}
              >
                <Icon aria-hidden="true" />
                <span className="prism-dock-lbl">{sp.label}</span>
                <span className="prism-dock-tip">{sp.tip}</span>
                {badge ? (
                  <span
                    className={`prism-dock-badge${badge.live ? ' is-live' : ''}`}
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
              className="prism-dock-item prism-dock-extra-add"
              data-testid="global-add-offline"
              aria-label="新建离线任务"
              onClick={onOpenAddOffline}
            >
              <Plus aria-hidden="true" />
              <span className="prism-dock-tip">新建离线</span>
            </button>
          ) : null}
          <button
            type="button"
            className="prism-dock-item"
            aria-label="打开全局指令面板"
            onClick={openPalette}
          >
            <Search aria-hidden="true" />
            <span className="prism-dock-tip">指令 {isMac ? '⌘K' : 'Ctrl K'}</span>
          </button>
        </nav>
      </div>

      <CommandPalette
        open={paletteOpen}
        onClose={closePalette}
        onOpen={openPalette}
        onLibrarySearch={onLibrarySearch}
        items={items}
        placeholder="搜索页面、番号、演员或快捷操作"
      />
    </>
  );
}
