import { useCallback, useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  Activity,
  ChevronRight,
  Clapperboard,
  FlaskConical,
  FolderOpen,
  Inbox,
  LayoutDashboard,
  MoreHorizontal,
  PenLine,
  Settings,
  ShieldCheck,
  X,
  type LucideIcon,
} from 'lucide-react';
import type { CanonicalNavPage, NavPage } from '../types/api';

export type NavModuleId =
  | 'overview'
  | 'inbox-group'
  | 'library'
  | 'gov-group'
  | 'explorer'
  | 'rules-group'
  | 'lab-group'
  | 'ops-group'
  | 'settings-group';

export type NavExpandMode = 'all' | 'accordion';

export interface NavChildDef {
  id: CanonicalNavPage;
  name: string;
  keywords?: string;
}

export interface NavModuleDef {
  id: NavModuleId;
  /** 无 children 时直接作为路由 id */
  routeId?: CanonicalNavPage;
  name: string;
  icon: LucideIcon;
  keywords?: string;
  children?: readonly NavChildDef[];
}

export interface NavGroupDef {
  label: string;
  modules: readonly NavModuleDef[];
}

/** 4 组 · 9 一级模块 · 23 二级子菜单（共 26 叶子入口） */
export const NAV_TREE: readonly NavGroupDef[] = [
  {
    label: '日常入库',
    modules: [
      {
        id: 'overview',
        routeId: 'overview',
        name: '概览总台',
        icon: LayoutDashboard,
        keywords: '仪表盘 总览 趋势 引擎 快捷入口',
      },
      {
        id: 'inbox-group',
        name: '入库工作台',
        icon: Inbox,
        children: [
          {
            id: 'inbox-browse',
            name: '收件箱浏览',
            keywords: '待整理 扫描 预览 mixed jav cn',
          },
          {
            id: 'inbox-queue',
            name: '待确认队列',
            keywords: '核验 审核 手动标题 改名 批准 拉黑 workbench',
          },
          {
            id: 'inbox-blacklist',
            name: '来源黑名单',
            keywords: '屏蔽 域名 发布组 拦截 blocked_sources',
          },
        ],
      },
      {
        id: 'library',
        routeId: 'library',
        name: '影视媒体库',
        icon: Clapperboard,
        keywords: '已入库 海报墙 演员 画质 4K 1080p 历史 history',
      },
    ],
  },
  {
    label: '资产治理',
    modules: [
      {
        id: 'gov-group',
        name: '媒体库治理',
        icon: ShieldCheck,
        children: [
          {
            id: 'gov-duplicates',
            name: '重复检测',
            keywords: '查重 重复文件 去重 指纹 duplicates',
          },
          {
            id: 'gov-rewash',
            name: '存量库回洗',
            keywords: '重新清洗 批量重命名 存量 rewash',
          },
          {
            id: 'gov-deadlinks',
            name: '死链巡检',
            keywords: '失效 链接 strm 巡检 deadlinks',
          },
          {
            id: 'gov-emby',
            name: 'Emby 入库验收',
            keywords: 'emby 同步 验收 定点刷新 可见性',
          },
        ],
      },
      {
        id: 'explorer',
        routeId: 'explorer',
        name: '云盘浏览器',
        icon: FolderOpen,
        keywords: '文件浏览 目录 CD2 115 垃圾清理',
      },
    ],
  },
  {
    label: '智能与规则',
    modules: [
      {
        id: 'rules-group',
        name: '清洗与学习',
        icon: PenLine,
        children: [
          {
            id: 'rules-words',
            name: '模板与三词表',
            keywords: '命名模板 广告词 技术词 括号词 繁简 rules',
          },
          {
            id: 'rules-replay',
            name: '规则回放验证',
            keywords: '回放 模拟 差异 diff replay',
          },
          {
            id: 'rules-learn',
            name: '修正学习建议',
            keywords: '学习 候选 采纳 词表建议 learn',
          },
          {
            id: 'rules-aliases',
            name: '别名映射库',
            keywords: '别名 规范名 映射 aliases',
          },
        ],
      },
      {
        id: 'lab-group',
        name: '刮削实验室',
        icon: FlaskConical,
        children: [
          {
            id: 'lab-search',
            name: 'MetaTube 搜索',
            keywords: '番号直搜 刮削源 FANZA JAVBUS JAVDB',
          },
          {
            id: 'lab-sandbox',
            name: '文件名沙盒',
            keywords: '沙盒 批量测试 分流 洗名 sandbox',
          },
        ],
      },
    ],
  },
  {
    label: '运维与系统',
    modules: [
      {
        id: 'ops-group',
        name: '运行与运维',
        icon: Activity,
        children: [
          {
            id: 'ops-runs',
            name: '运行记录与回滚',
            keywords: '批次 任务 审计 有限回滚 rollback runs',
          },
          {
            id: 'ops-logs',
            name: '实时日志流',
            keywords: '日志 SSE 排查 logs',
          },
          {
            id: 'ops-health',
            name: '系统体检',
            keywords: '诊断 连通性 FFmpeg MetaTube 通知 Emby health',
          },
          {
            id: 'ops-backup',
            name: '备份与配置迁移',
            keywords: 'SQLite 快照 恢复 导出 导入 JSON backup',
          },
        ],
      },
      {
        id: 'settings-group',
        name: '系统设置',
        icon: Settings,
        children: [
          {
            id: 'set-storage',
            name: '存储与刮削源',
            keywords: 'CD2 115 收件箱 路径 MetaTube 优先级',
          },
          {
            id: 'set-engine',
            name: '风控与退避',
            keywords: '干跑 调度 退避 限流 黑名单策略 死链定时',
          },
          {
            id: 'set-media',
            name: '封面 · NFO · 防假片',
            keywords: '抽帧 fanart movie.nfo 假片检测 AI',
          },
          {
            id: 'set-notify',
            name: '推送与 TG 交互',
            keywords: '通知 Telegram Bark Webhook 长轮询',
          },
          {
            id: 'set-emby',
            name: 'Emby 联动',
            keywords: 'emby 路径映射 API 刷新延迟',
          },
          {
            id: 'set-system',
            name: '安全 · 外观 · 更新',
            keywords: '账号 用户名 密码 主题 琉璃 浅色 暗夜 Docker 自更新',
          },
        ],
      },
    ],
  },
];

export interface RouteMeta {
  id: CanonicalNavPage;
  group: string;
  moduleId: NavModuleId;
  moduleName: string;
  childName: string;
  keywords: string;
}

const routeMetaEntries: Array<[CanonicalNavPage, RouteMeta]> = [];
for (const group of NAV_TREE) {
  for (const mod of group.modules) {
    if (mod.children && mod.children.length > 0) {
      for (const ch of mod.children) {
        routeMetaEntries.push([
          ch.id,
          {
            id: ch.id,
            group: group.label,
            moduleId: mod.id,
            moduleName: mod.name,
            childName: ch.name,
            keywords: ch.keywords ?? '',
          },
        ]);
      }
    } else if (mod.routeId) {
      routeMetaEntries.push([
        mod.routeId,
        {
          id: mod.routeId,
          group: group.label,
          moduleId: mod.id,
          moduleName: mod.name,
          childName: '',
          keywords: mod.keywords ?? '',
        },
      ]);
    }
  }
}

export const ROUTE_META: Record<CanonicalNavPage, RouteMeta> = Object.fromEntries(
  routeMetaEntries,
) as Record<CanonicalNavPage, RouteMeta>;

export const ALL_NAV_ROUTES: readonly RouteMeta[] = routeMetaEntries.map(
  ([, meta]) => meta,
);

export const VALID_CANONICAL_PAGES = new Set<CanonicalNavPage>(
  ALL_NAV_ROUTES.map((r) => r.id),
);

const COLLAPSIBLE_MODULE_IDS: readonly NavModuleId[] = [
  'inbox-group',
  'gov-group',
  'rules-group',
  'lab-group',
  'ops-group',
  'settings-group',
];

const EXPAND_MODE_KEY = 'kk_v1_nav_expand_mode';
const EXPANDED_MAP_KEY = 'kk_v1_nav_expanded';

function defaultExpandedMap(activeModule?: NavModuleId): Record<string, boolean> {
  const isWide = typeof window === 'undefined' || window.innerWidth >= 1200;
  const map: Record<string, boolean> = {};
  for (const id of COLLAPSIBLE_MODULE_IDS) {
    map[id] =
      isWide ||
      id === 'gov-group' ||
      id === 'rules-group' ||
      id === 'ops-group' ||
      id === activeModule;
  }
  return map;
}

/** 将任意新/旧 NavPage (+ 可选旧 subTab) 归一到规范 v1.0.0 路由 */
export function toCanonicalRoute(
  page: NavPage | string,
  subTab?: string,
): CanonicalNavPage {
  const clean = (page || '').trim().toLowerCase();
  if (VALID_CANONICAL_PAGES.has(clean as CanonicalNavPage)) {
    return clean as CanonicalNavPage;
  }
  const tab = (subTab || '').trim().toLowerCase();
  switch (clean) {
    case 'history':
      return 'library';
    case 'workbench':
      return 'inbox-queue';
    case 'inbox':
      if (tab === 'queue') return 'inbox-queue';
      if (tab === 'blacklist') return 'inbox-blacklist';
      return 'inbox-browse';
    case 'sandbox':
      return 'lab-sandbox';
    case 'rules':
      if (tab === 'replay') return 'rules-replay';
      if (tab === 'learn') return 'rules-learn';
      if (tab === 'aliases') return 'rules-aliases';
      return 'rules-words';
    case 'lab':
      if (tab === 'sandbox') return 'lab-sandbox';
      if (tab === 'rules') return 'rules-words';
      return 'lab-search';
    case 'logs':
      return tab === 'runs' ? 'ops-runs' : 'ops-logs';
    case 'tasks':
      return tab === 'live' ? 'ops-logs' : 'ops-runs';
    case 'activity':
      if (tab === 'runs') return 'ops-runs';
      if (tab === 'health') return 'ops-health';
      if (tab === 'backup') return 'ops-backup';
      return 'ops-logs';
    case 'settings':
      if (tab === 'engine') return 'set-engine';
      if (tab === 'media') return 'set-media';
      if (tab === 'notify') return 'set-notify';
      if (tab === 'emby') return 'set-emby';
      if (tab === 'security' || tab === 'appearance' || tab === 'update' || tab === 'system') {
        return 'set-system';
      }
      return 'set-storage';
    default:
      return 'overview';
  }
}

export interface NavigationBadges {
  pendingCount?: number;
  dupCount?: number;
  deadlinkCount?: number;
  embyPendingCount?: number;
  learnCount?: number;
  hasUpdate?: boolean;
  hasSettingsAlert?: boolean;
  isRunning?: boolean;
}

export function useNavExpansion(activeRoute: CanonicalNavPage) {
  const activeModId = ROUTE_META[activeRoute]?.moduleId;

  const [expandMode, setExpandModeState] = useState<NavExpandMode>(() => {
    try {
      const saved = window.localStorage.getItem(EXPAND_MODE_KEY);
      if (saved === 'accordion' || saved === 'all') return saved;
    } catch {
      /* ignore storage errors */
    }
    return 'all';
  });

  const [expanded, setExpanded] = useState<Record<string, boolean>>(() => {
    try {
      const raw = window.localStorage.getItem(EXPANDED_MAP_KEY);
      if (raw) {
        const parsed = JSON.parse(raw) as Record<string, boolean>;
        if (parsed && typeof parsed === 'object') {
          return { ...defaultExpandedMap(activeModId), ...parsed, ...(activeModId ? { [activeModId]: true } : {}) };
        }
      }
    } catch {
      /* ignore storage errors */
    }
    return defaultExpandedMap(activeModId);
  });

  // 路由切换时，自动展开其所属一级模块（手风琴模式下收起其余）
  useEffect(() => {
    if (!activeModId || !COLLAPSIBLE_MODULE_IDS.includes(activeModId)) return;
    setExpanded((prev) => {
      let next: Record<string, boolean>;
      if (expandMode === 'accordion') {
        next = {};
        for (const id of COLLAPSIBLE_MODULE_IDS) next[id] = id === activeModId;
      } else {
        if (prev[activeModId]) return prev;
        next = { ...prev, [activeModId]: true };
      }
      try {
        window.localStorage.setItem(EXPANDED_MAP_KEY, JSON.stringify(next));
      } catch {
        /* ignore */
      }
      return next;
    });
  }, [activeModId, expandMode]);

  const setExpandMode = useCallback(
    (mode: NavExpandMode) => {
      setExpandModeState(mode);
      const next: Record<string, boolean> = {};
      for (const id of COLLAPSIBLE_MODULE_IDS) {
        next[id] = mode === 'all' ? true : id === activeModId;
      }
      setExpanded(next);
      try {
        window.localStorage.setItem(EXPAND_MODE_KEY, mode);
        window.localStorage.setItem(EXPANDED_MAP_KEY, JSON.stringify(next));
      } catch {
        /* ignore */
      }
    },
    [activeModId],
  );

  const toggleModule = useCallback(
    (modId: NavModuleId) => {
      setExpanded((prev) => {
        const willOpen = !prev[modId];
        let next: Record<string, boolean>;
        if (expandMode === 'accordion' && willOpen) {
          next = {};
          for (const id of COLLAPSIBLE_MODULE_IDS) next[id] = id === modId;
        } else {
          next = { ...prev, [modId]: willOpen };
        }
        try {
          window.localStorage.setItem(EXPANDED_MAP_KEY, JSON.stringify(next));
        } catch {
          /* ignore */
        }
        return next;
      });
    },
    [expandMode],
  );

  return { expandMode, setExpandMode, expanded, toggleModule };
}

export interface NavigationProps extends NavigationBadges {
  active: CanonicalNavPage;
  change: (view: CanonicalNavPage) => void;
  variant?: 'rail' | 'dock';
  expanded?: Record<string, boolean>;
  onToggleModule?: (modId: NavModuleId) => void;
}

function formatBadge(n: number): string {
  return n > 99 ? '99+' : String(n);
}

export function Navigation({
  active,
  change,
  variant = 'rail',
  expanded,
  onToggleModule,
  pendingCount = 0,
  dupCount = 0,
  deadlinkCount = 0,
  embyPendingCount = 0,
  learnCount = 0,
  hasUpdate = false,
  hasSettingsAlert = false,
  isRunning = false,
}: NavigationProps) {
  const [moreOpen, setMoreOpen] = useState(false);

  useEffect(() => {
    if (!moreOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setMoreOpen(false);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [moreOpen]);

  const govAlertCount = dupCount + deadlinkCount;
  const showSettingsDot = hasUpdate || hasSettingsAlert;

  const moduleBadge = (modId: NavModuleId): { count: number; warn?: boolean } => {
    switch (modId) {
      case 'inbox-group':
        return { count: pendingCount, warn: true };
      case 'gov-group':
        return { count: govAlertCount };
      case 'rules-group':
        return { count: learnCount };
      default:
        return { count: 0 };
    }
  };

  const childBadge = (id: CanonicalNavPage): { count: number; warn?: boolean } => {
    switch (id) {
      case 'inbox-queue':
        return { count: pendingCount, warn: true };
      case 'gov-duplicates':
        return { count: dupCount };
      case 'gov-deadlinks':
        return { count: deadlinkCount };
      case 'gov-emby':
        return { count: embyPendingCount };
      case 'rules-learn':
        return { count: learnCount };
      default:
        return { count: 0 };
    }
  };

  const renderTree = (inSheet: boolean) => (
    <nav className="nav" aria-label={inSheet ? '全部功能目录' : '主导航'}>
      {NAV_TREE.map((group) => (
        <div className="nav-group" key={group.label}>
          <div className="nav-label">{group.label}</div>
          {group.modules.map((mod) => {
            const Icon = mod.icon;
            if (!mod.children && mod.routeId) {
              const isActive = active === mod.routeId;
              return (
                <button
                  key={mod.id}
                  type="button"
                  data-testid={`nav-${mod.routeId}`}
                  className={`nav-item${isActive ? ' active' : ''}`}
                  aria-current={isActive ? 'page' : undefined}
                  onClick={() => {
                    change(mod.routeId!);
                    if (inSheet) setMoreOpen(false);
                  }}
                >
                  <span className="nav-main">
                    <Icon aria-hidden="true" />
                    <span className="nav-text">{mod.name}</span>
                  </span>
                </button>
              );
            }

            const children = mod.children ?? [];
            const isOpen = inSheet ? true : Boolean(expanded?.[mod.id]);
            const hasActiveChild = children.some((c) => c.id === active);
            const mb = moduleBadge(mod.id);

            return (
              <div key={mod.id}>
                <button
                  type="button"
                  data-testid={`nav-${mod.id}`}
                  className={`nav-item${hasActiveChild ? ' active-branch' : ''}`}
                  aria-expanded={inSheet ? true : isOpen}
                  onClick={() => {
                    if (inSheet) {
                      if (children[0]) {
                        change(children[0].id);
                        setMoreOpen(false);
                      }
                    } else {
                      onToggleModule?.(mod.id);
                    }
                  }}
                >
                  <span className="nav-main">
                    <Icon aria-hidden="true" />
                    <span className="nav-text">{mod.name}</span>
                  </span>
                  <span className="nav-tail">
                    {mb.count > 0 ? (
                      <span className={`nav-badge${mb.warn ? ' is-warn' : ''}`}>
                        {formatBadge(mb.count)}
                      </span>
                    ) : null}
                    {mod.id === 'ops-group' && isRunning ? (
                      <span className="nav-dot is-live" aria-label="任务运行中" />
                    ) : null}
                    {mod.id === 'settings-group' && showSettingsDot ? (
                      <span className="nav-dot" aria-label="有设置提醒或可用更新" />
                    ) : null}
                    {!inSheet ? (
                      <span className={`nav-chev${isOpen ? ' open' : ''}`} aria-hidden="true">
                        <ChevronRight />
                      </span>
                    ) : null}
                  </span>
                </button>

                {isOpen ? (
                  <div className="nav-sublist">
                    {children.map((ch) => {
                      const cActive = active === ch.id;
                      const cb = childBadge(ch.id);
                      return (
                        <button
                          key={ch.id}
                          type="button"
                          data-testid={`nav-${ch.id}`}
                          className={`nav-subitem${cActive ? ' active' : ''}`}
                          aria-current={cActive ? 'page' : undefined}
                          onClick={() => {
                            change(ch.id);
                            if (inSheet) setMoreOpen(false);
                          }}
                        >
                          <span className="nav-subitem-main">
                            <span className="nav-tree-dot" aria-hidden="true" />
                            <span className="nav-text">{ch.name}</span>
                          </span>
                          <span className="nav-tail">
                            {cb.count > 0 ? (
                              <span className={`nav-badge${cb.warn ? ' is-warn' : ''}`}>
                                {formatBadge(cb.count)}
                              </span>
                            ) : null}
                            {ch.id === 'set-system' && showSettingsDot ? (
                              <span className="nav-dot" aria-label="有设置提醒或可用更新" />
                            ) : null}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                ) : null}
              </div>
            );
          })}
        </div>
      ))}
    </nav>
  );

  if (variant === 'dock') {
    const isInbox = active.startsWith('inbox-');
    const isGov = active.startsWith('gov-');
    const inMainDock = active === 'overview' || isInbox || active === 'library' || isGov;

    const dockItems: ReadonlyArray<{
      key: string;
      route: CanonicalNavPage;
      label: string;
      icon: LucideIcon;
      isActive: boolean;
      badge?: number;
      warn?: boolean;
    }> = [
      {
        key: 'overview',
        route: 'overview',
        label: '概览',
        icon: LayoutDashboard,
        isActive: active === 'overview' && !moreOpen,
      },
      {
        key: 'inbox',
        route: 'inbox-queue',
        label: '待整理',
        icon: Inbox,
        isActive: isInbox && !moreOpen,
        badge: pendingCount,
        warn: true,
      },
      {
        key: 'library',
        route: 'library',
        label: '媒体库',
        icon: Clapperboard,
        isActive: active === 'library' && !moreOpen,
      },
      {
        key: 'gov',
        route: 'gov-duplicates',
        label: '治理',
        icon: ShieldCheck,
        isActive: isGov && !moreOpen,
        badge: govAlertCount,
      },
    ];

    return (
      <>
        <nav className="dock" aria-label="移动端主导航">
          {dockItems.map(({ key, route, label, icon: Icon, isActive, badge, warn }) => (
            <button
              key={key}
              type="button"
              data-testid={`dock-${key}`}
              className={`dock-item${isActive ? ' active' : ''}`}
              aria-current={isActive ? 'page' : undefined}
              onClick={() => {
                setMoreOpen(false);
                change(route);
              }}
            >
              <Icon aria-hidden="true" />
              <span>{label}</span>
              {badge && badge > 0 ? (
                <span className={`nav-badge${warn ? ' is-warn' : ''}`}>
                  {formatBadge(badge)}
                </span>
              ) : null}
            </button>
          ))}
          <button
            type="button"
            data-testid="dock-more"
            className={`dock-item${!inMainDock || moreOpen ? ' active' : ''}`}
            aria-expanded={moreOpen}
            onClick={() => setMoreOpen((v) => !v)}
          >
            <MoreHorizontal aria-hidden="true" />
            <span>更多</span>
            {learnCount > 0 ? (
              <span className="nav-badge">{formatBadge(learnCount)}</span>
            ) : showSettingsDot ? (
              <span className="nav-dot" aria-label="有提醒" />
            ) : null}
          </button>
        </nav>

        {moreOpen
          ? createPortal(
              <div
                className="more-sheet-overlay"
                role="dialog"
                aria-modal="true"
                aria-label="全部功能目录"
                onClick={(e) => {
                  if (e.target === e.currentTarget) setMoreOpen(false);
                }}
              >
                <div className="more-sheet">
                  <div className="more-sheet-head">
                    <span className="t-section">全部功能目录</span>
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost"
                      onClick={() => setMoreOpen(false)}
                    >
                      <X size={14} aria-hidden="true" />
                      关闭
                    </button>
                  </div>
                  <div className="more-sheet-body">{renderTree(true)}</div>
                </div>
              </div>,
              document.body,
            )
          : null}
      </>
    );
  }

  return renderTree(false);
}
