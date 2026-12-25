import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from 'react';
import {
  ArchiveRestore,
  Clapperboard,
  Download,
  Eye,
  EyeOff,
  HeartPulse,
  KeyRound,
  LayoutDashboard,
  ListChecks,
  LogOut,
  Moon,
  Palette,
  Plus,
  Search,
  Settings,
  ShieldCheck,
  Sparkles,
  Sun,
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
import { settingsDestinations } from '../lib/settings-navigation';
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

type DockSpaceId = 'overview' | 'ingest' | 'media' | 'scrape' | 'maintain' | 'system';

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

function itemsFor(id: typeof SIDEBAR_GROUPS[number]['id']) {
  return SIDEBAR_GROUPS.find((group) => group.id === id)!.items;
}

const DOCK_SPACES: readonly DockSpaceDef[] = [
  {
    id: 'overview',
    label: '概览',
    tip: '工作台概览',
    icon: LayoutDashboard,
    defaultPage: 'overview',
    pages: itemsFor('workbench'),
  },
  {
    id: 'ingest',
    label: '整理',
    tip: '自动整理、手动入库、待确认与分类目录',
    icon: Zap,
    defaultPage: 'organize',
    defaultTab: 'run',
    pages: itemsFor('ingest'),
  },
  {
    id: 'media',
    label: '媒体库',
    tip: '海报墙、演员、字幕中心与云盘浏览',
    icon: Clapperboard,
    defaultPage: 'library',
    pages: itemsFor('media'),
  },
  {
    id: 'scrape',
    label: '刮削',
    tip: '数据源、翻译、封面水印、识别命名与番号调试',
    icon: Sparkles,
    defaultPage: 'scraper',
    defaultTab: 'sources',
    pages: itemsFor('scrape'),
  },
  {
    id: 'maintain',
    label: '维护',
    tip: '缺失补齐、洗版清理、Emby 与 STRM 同步',
    icon: Wrench,
    defaultPage: 'maintenance',
    pages: itemsFor('tools'),
  },
  {
    id: 'system',
    label: '系统',
    tip: '系统底座设置与运维日志',
    icon: Settings,
    defaultPage: 'settings',
    defaultTab: 'storage',
    pages: itemsFor('system'),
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
  const dockPillRef = useRef<HTMLDivElement>(null);
  const subnavTrackRef = useRef<HTMLDivElement>(null);
  const subnavSliderRef = useRef<HTMLDivElement>(null);

  const dark = appearance.resolvedScheme === 'dark';
  const activeSpace = resolveSpaceForPage(currentPage, currentSubTab);
  const hasSubnav = activeSpace.pages.length > 1;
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

  // 顶栏中央岛二级导航水银滑动胶囊同步
  const syncSubnavSlider = useCallback((instant = false) => {
    const track = subnavTrackRef.current;
    const slider = subnavSliderRef.current;
    if (!track || !slider) return;
    const activeBtn = track.querySelector<HTMLElement>('.prism-subtab-btn.is-active');
    if (!activeBtn) {
      slider.style.opacity = '0';
      return;
    }
    if (instant) slider.style.transition = 'none';
    slider.style.opacity = '1';
    slider.style.width = `${activeBtn.offsetWidth}px`;
    slider.style.transform = `translate3d(${activeBtn.offsetLeft}px, 0, 0)`;
    if (instant) {
      void slider.offsetWidth;
      slider.style.transition = '';
    }
  }, []);

  useLayoutEffect(() => {
    if (!hasSubnav) return;
    const raf = requestAnimationFrame(() => syncSubnavSlider(false));
    const track = subnavTrackRef.current;
    if (!track || typeof ResizeObserver === 'undefined') {
      return () => cancelAnimationFrame(raf);
    }
    const ro = new ResizeObserver(() => syncSubnavSlider(true));
    ro.observe(track);
    return () => {
      cancelAnimationFrame(raf);
      ro.disconnect();
    };
  }, [hasSubnav, activeSpace.id, currentPage, currentSubTab, pendingCount, offlineActiveCount, libraryTotalCount, syncSubnavSlider]);

  // 底部 Fluid Magnetic Prism Dock：水银滑移底座 + 无碰撞弹簧阻尼波浪（rAF + 动态间距补偿）
  const syncDockPill = useCallback((instant = false) => {
    const dock = dockRef.current;
    const pill = dockPillRef.current;
    if (!dock || !pill) return;
    const activeBtn = dock.querySelector<HTMLElement>('.prism-dock-item.is-active');
    if (!activeBtn) {
      pill.style.opacity = '0';
      return;
    }
    if (instant) pill.style.transition = 'none';
    pill.style.opacity = '1';
    pill.style.width = `${activeBtn.offsetWidth}px`;
    pill.style.transform = `translate3d(${activeBtn.offsetLeft}px, 0, 0)`;
    if (instant) {
      void pill.offsetWidth;
      pill.style.transition = '';
    }
  }, []);

  useLayoutEffect(() => {
    const raf = requestAnimationFrame(() => syncDockPill(false));
    const dock = dockRef.current;
    if (!dock || typeof ResizeObserver === 'undefined') {
      return () => cancelAnimationFrame(raf);
    }
    const ro = new ResizeObserver(() => syncDockPill(true));
    ro.observe(dock);
    return () => {
      cancelAnimationFrame(raf);
      ro.disconnect();
    };
  }, [activeSpace.id, syncDockPill]);

  useEffect(() => {
    const dock = dockRef.current;
    if (
      !dock ||
      !window.matchMedia('(hover: hover) and (pointer: fine)').matches ||
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      return;
    }

    const buttons = Array.from(dock.querySelectorAll<HTMLElement>('.prism-dock-item'));
    const springs = buttons.map(() => ({ s: 1, ts: 1, y: 0, ty: 0, m: 0, tm: 0 }));
    let raf = 0;

    const step = () => {
      let moving = false;
      for (let i = 0; i < buttons.length; i += 1) {
        const btn = buttons[i]!;
        const p = springs[i]!;
        p.s += (p.ts - p.s) * 0.24;
        p.y += (p.ty - p.y) * 0.24;
        p.m += (p.tm - p.m) * 0.24;
        if (
          Math.abs(p.ts - p.s) > 0.001 ||
          Math.abs(p.ty - p.y) > 0.05 ||
          Math.abs(p.tm - p.m) > 0.05
        ) {
          moving = true;
        } else {
          p.s = p.ts;
          p.y = p.ty;
          p.m = p.tm;
        }
        if (p.s === 1 && p.y === 0 && p.m === 0) {
          btn.style.transform = '';
          btn.style.marginLeft = '';
          btn.style.marginRight = '';
        } else {
          btn.style.transform = `translate3d(0, ${p.y.toFixed(2)}px, 0) scale(${p.s.toFixed(3)})`;
          btn.style.marginLeft = `${p.m.toFixed(2)}px`;
          btn.style.marginRight = `${p.m.toFixed(2)}px`;
        }
      }
      syncDockPill(true);
      if (moving) {
        raf = requestAnimationFrame(step);
      } else {
        raf = 0;
      }
    };

    const onMove = (e: PointerEvent) => {
      if (window.innerWidth <= 767) return;
      const range = 132;
      for (let i = 0; i < buttons.length; i += 1) {
        const btn = buttons[i]!;
        const r = btn.getBoundingClientRect();
        const dist = Math.abs(e.clientX - (r.left + r.width / 2));
        const k = dist < range ? Math.cos((dist / range) * (Math.PI / 2)) : 0;
        const boost = btn.classList.contains('is-icon-only') ? 0.22 : 0.17;
        springs[i]!.ts = 1 + k * boost;
        springs[i]!.ty = -k * 7.5;
        springs[i]!.tm = k * 5.0;
      }
      if (!raf) raf = requestAnimationFrame(step);
    };

    const onLeave = () => {
      for (let i = 0; i < springs.length; i += 1) {
        springs[i]!.ts = 1;
        springs[i]!.ty = 0;
        springs[i]!.tm = 0;
      }
      if (!raf) raf = requestAnimationFrame(step);
    };

    dock.addEventListener('pointermove', onMove);
    dock.addEventListener('pointerleave', onLeave);
    return () => {
      if (raf) cancelAnimationFrame(raf);
      dock.removeEventListener('pointermove', onMove);
      dock.removeEventListener('pointerleave', onLeave);
      buttons.forEach((btn) => {
        btn.style.transform = '';
        btn.style.marginLeft = '';
        btn.style.marginRight = '';
      });
    };
  }, [syncDockPill, onOpenAddOffline]);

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
      if (sec.id === 'settings') {
        pages.push({ id: 'section:settings', group: '系统', title: '系统设置', run: () => onNavigate('settings') });
        for (const item of settingsDestinations) {
          pages.push({
            id: 'settings:' + item.key,
            group: '系统设置',
            title: item.label,
            keywords: '设置 ' + item.group + ' ' + item.keywords,
            run: () => onNavigate('settings', item.target),
          });
        }
        continue;
      }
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
          if (tab.label === sec.name) continue;
          pages.push({
            id: `tab:${sec.id}:${tab.id}`,
            group: sec.name,
            title:
              sec.id === 'organize' || sec.id === 'scraper'
                ? tab.label
                : `${sec.name} · ${tab.label}`,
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
    if (spaceId === 'scrape' && learnCount > 0) {
      return { text: learnCount > 99 ? '99+' : String(learnCount) };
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
        {/* 悬浮三岛顶栏：左品牌岛 · 中岛(首页全局搜索 / 子空间融合滑动二级导航) · 右精简工具岛 */}
        <header className="prism-omni-bar">
          <button
            type="button"
            className="prism-island prism-brand-gem"
            onClick={() => onNavigate('overview')}
            aria-label="KuraKeep 概览"
            title={`KuraKeep ${versionText} · ${sseConnected ? '实时推送在线' : '定时轮询中'}`}
          >
            <span className="prism-gem-icon" aria-hidden="true">
              <BrandMark size={16} />
            </span>
            <strong className="prism-brand-title">KuraKeep</strong>
            <span
              className={`prism-live-pulse${sseConnected ? '' : ' is-warn'}`}
              data-testid="rail-telemetry"
              aria-hidden="true"
            />
          </button>

          <div
            className={`prism-island prism-center-island${hasSubnav ? ' is-subnav' : ' is-search'}`}
          >
            {hasSubnav ? (
              <nav
                ref={subnavTrackRef}
                className="prism-subnav-track"
                aria-label={`${activeSpace.label}子功能导航`}
              >
                <div
                  ref={subnavSliderRef}
                  className="prism-subnav-slider"
                  aria-hidden="true"
                />
                {activeSpace.pages.map((item) => {
                  const Icon = item.icon;
                  const isActive = item.isActive(currentPage, currentSubTab);
                  const b = badgeForSubItem(item.key);
                  return (
                    <button
                      key={item.key}
                      type="button"
                      data-testid={item.testId}
                      className={`prism-subtab-btn${isActive ? ' is-active' : ''}`}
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
              </nav>
            ) : (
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
            )}
          </div>

          <div className="prism-island prism-omni-tools">
            <button
              type="button"
              className={`prism-stat-capsule${pendingCount > 0 ? ' is-warn-pill' : ''}`}
              onClick={() => onNavigate('review')}
              data-testid="nav-review-quick"
              title={`待确认队列 (${pendingCount})`}
              aria-label={`待确认队列 ${pendingCount} 项`}
            >
              <ListChecks size={15} aria-hidden="true" />
              <span className="prism-stat-lbl">待确认</span>
              <span className="prism-counter">{pendingCount}</span>
            </button>
            <button
              type="button"
              className={`prism-stat-capsule${offlineActiveCount > 0 ? ' is-active-pill' : ''}`}
              onClick={() => onNavigate('offline')}
              data-testid="nav-offline-quick"
              title={`活跃离线下载 (${offlineActiveCount})`}
              aria-label={`活跃离线下载 ${offlineActiveCount} 项`}
            >
              <Download size={14} aria-hidden="true" />
              <span className="prism-stat-lbl">离线</span>
              <span className="prism-counter">{offlineActiveCount}</span>
            </button>
            {topbarActions}
            {hasUpdate && onOpenUpdate ? (
              <button
                type="button"
                className="prism-stat-capsule is-ok-pill"
                onClick={onOpenUpdate}
                title="有新版本可用"
              >
                <span className="prism-stat-dot" style={{ background: 'var(--ok)' }} />
                <span>有更新</span>
              </button>
            ) : null}
            {hasSubnav ? (
              <button
                type="button"
                className="prism-glass-orb"
                data-testid="cmd-trigger"
                aria-label="全局搜索"
                title={`全局搜索 (${isMac ? '⌘K' : 'Ctrl K'})`}
                onClick={openPalette}
              >
                <Search size={15} aria-hidden="true" />
              </button>
            ) : null}
            <span className="prism-tool-sep" aria-hidden="true" />
            <button
              type="button"
              className={`prism-glass-orb is-priv-orb${
                prism.privacyLevel === 'strict' ? ' is-strict' : ''
              }`}
              data-testid="topbar-privacy-toggle"
              aria-pressed={prism.privacyLevel !== 'open'}
              title={privMeta.tip}
              aria-label={privMeta.tip}
              onClick={handleCyclePrivacy}
            >
              <PrivIcon size={15} aria-hidden="true" />
              <span
                className={`prism-orb-dot ${
                  prism.privacyLevel === 'strict'
                    ? 'is-warn'
                    : prism.privacyLevel === 'open'
                      ? 'is-ok'
                      : 'is-accent'
                }`}
                aria-hidden="true"
              />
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
                className="prism-glass-orb prism-user-orb"
                onClick={() => setUserMenuOpen((prev) => !prev)}
                aria-haspopup="menu"
                aria-expanded={userMenuOpen}
                aria-label={`当前账号 ${displayUsername}，打开账号菜单`}
                title={`当前账号：${displayUsername} · ${versionText}`}
                data-testid="topbar-user-pill"
              >
                <span>{userInitial}</span>
                {hasCredentialAlert ? (
                  <span className="topbar-user-dot" aria-hidden="true" />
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
                    <span>外观隐私</span>
                  </button>
                  <button
                    type="button"
                    className="topbar-user-menu-item"
                    role="menuitem"
                    onClick={() => {
                      setUserMenuOpen(false);
                      onNavigate('settings', 'security&sub=account');
                    }}
                  >
                    <ShieldCheck size={15} aria-hidden="true" />
                    <span>账号安全</span>
                  </button>
                  <button
                    type="button"
                    className="topbar-user-menu-item"
                    role="menuitem"
                    onClick={() => {
                      setUserMenuOpen(false);
                      onNavigate('settings', 'security&sub=openapi');
                    }}
                  >
                    <KeyRound size={15} aria-hidden="true" />
                    <span>对外 API</span>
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
                    <span>系统体检</span>
                  </button>
                  <button
                    type="button"
                    className="topbar-user-menu-item"
                    role="menuitem"
                    onClick={() => {
                      setUserMenuOpen(false);
                      onNavigate('ops', 'backup');
                    }}
                  >
                    <ArchiveRestore size={15} aria-hidden="true" />
                    <span>备份与恢复</span>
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

      {/* 底部 Fluid Magnetic Prism Dock：水银滑移底座 + 无碰撞弹簧波浪 + 去重搜索 */}
      <div className="prism-dock-anchor">
        <nav
          ref={dockRef}
          className="prism-magic-dock"
          aria-label="主功能导航栏"
        >
          <div
            ref={dockPillRef}
            className="prism-dock-active-pill"
            aria-hidden="true"
          />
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
                aria-label={sp.label}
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
          {onOpenAddOffline ? (
            <>
              <span className="prism-dock-sep" aria-hidden="true" />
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
            </>
          ) : null}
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
