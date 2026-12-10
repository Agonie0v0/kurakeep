import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  Activity,
  Clapperboard,
  Download,
  FlaskConical,
  FolderOpen,
  Inbox,
  LayoutDashboard,
  MoreHorizontal,
  Settings,
  ShieldCheck,
  X,
  type LucideIcon,
} from 'lucide-react';
import type {
  CanonicalNavPage,
  GovernanceTabId,
  InboxTabId,
  LabTabId,
  NavPage,
  NavSubTab,
  OpsTabId,
  SettingsTabId,
} from '../types/api';

export interface NavTabDef<T extends NavSubTab = NavSubTab> {
  id: T;
  label: string;
  keywords?: string;
}

export interface NavSectionDef {
  id: CanonicalNavPage;
  name: string;
  icon: LucideIcon;
  keywords?: string;
  defaultTab?: NavSubTab;
  tabs?: readonly NavTabDef[];
}

/** 9 个扁平一级板块（多子页板块内部通过 SectionTabs 切换） */
export const NAV_SECTIONS: readonly NavSectionDef[] = [
  {
    id: 'overview',
    name: '概览',
    icon: LayoutDashboard,
    keywords: '仪表盘 总览 趋势 引擎 快捷入口',
  },
  {
    id: 'offline',
    name: '离线下载',
    icon: Download,
    keywords: '离线 磁力 magnet ed2k torrent 种子 下载 115 cd2',
  },
  {
    id: 'inbox',
    name: '待整理',
    icon: Inbox,
    keywords: '入库 工作台 待整理 待确认 审核 学习 黑名单',
    defaultTab: 'browse',
    tabs: [
      {
        id: 'browse',
        label: '收件箱',
        keywords: '待整理 扫描 预览 mixed jav cn',
      },
      {
        id: 'queue',
        label: '待确认队列',
        keywords: '核验 审核 手动标题 改名 批准 拉黑 workbench',
      },
      {
        id: 'learn',
        label: '学习建议',
        keywords: '修正 学习 候选 采纳 词表建议 learn',
      },
      {
        id: 'blacklist',
        label: '来源黑名单',
        keywords: '屏蔽 域名 发布组 拦截 blocked_sources',
      },
    ],
  },
  {
    id: 'library',
    name: '媒体库',
    icon: Clapperboard,
    keywords: '影视媒体库 已入库 海报墙 演员 画质 4K 1080p 历史 history',
  },
  {
    id: 'governance',
    name: '治理',
    icon: ShieldCheck,
    keywords: '资产治理 查重 回洗 死链 emby',
    defaultTab: 'duplicates',
    tabs: [
      {
        id: 'duplicates',
        label: '重复检测',
        keywords: '查重 重复文件 去重 指纹 duplicates',
      },
      {
        id: 'rewash',
        label: '存量库回洗',
        keywords: '重新清洗 批量重命名 存量 rewash',
      },
      {
        id: 'deadlinks',
        label: '死链巡检',
        keywords: '失效 链接 strm 巡检 deadlinks',
      },
      {
        id: 'emby',
        label: 'Emby 入库验收',
        keywords: 'emby 同步 验收 定点刷新 可见性',
      },
    ],
  },
  {
    id: 'explorer',
    name: '云盘浏览器',
    icon: FolderOpen,
    keywords: '文件浏览 目录 CD2 115 垃圾清理',
  },
  {
    id: 'lab',
    name: '刮削实验室',
    icon: FlaskConical,
    keywords: '实验室 metatube 沙盒 规则 模板 词表 回放 别名',
    defaultTab: 'search',
    tabs: [
      {
        id: 'search',
        label: 'MetaTube 搜索',
        keywords: '番号直搜 刮削源 FANZA JAVBUS JAVDB',
      },
      {
        id: 'sandbox',
        label: '文件名沙盒',
        keywords: '沙盒 批量测试 分流 洗名 sandbox',
      },
      {
        id: 'words',
        label: '模板与词表',
        keywords: '命名模板 广告词 技术词 括号词 繁简 rules',
      },
      {
        id: 'replay',
        label: '规则回放',
        keywords: '回放 模拟 差异 diff replay',
      },
      {
        id: 'aliases',
        label: '别名映射',
        keywords: '别名 规范名 映射 aliases',
      },
    ],
  },
  {
    id: 'ops',
    name: '日志与体检',
    icon: Activity,
    keywords: '运维 日志 运行记录 回滚 体检 备份 配置迁移',
    defaultTab: 'logs',
    tabs: [
      {
        id: 'logs',
        label: '实时日志',
        keywords: '日志 SSE 排查 logs',
      },
      {
        id: 'runs',
        label: '运行记录与回滚',
        keywords: '批次 任务 审计 有限回滚 rollback runs',
      },
      {
        id: 'health',
        label: '系统体检',
        keywords: '诊断 连通性 FFmpeg MetaTube 通知 Emby health',
      },
      {
        id: 'backup',
        label: '备份与配置迁移',
        keywords: 'SQLite 快照 恢复 导出 导入 JSON backup',
      },
    ],
  },
  {
    id: 'settings',
    name: '设置',
    icon: Settings,
    keywords: '系统设置 存储 风控 封面 推送 emby 安全 外观 更新',
    defaultTab: 'storage',
    tabs: [
      {
        id: 'storage',
        label: '存储与刮削源',
        keywords: 'CD2 115 收件箱 路径 MetaTube 优先级',
      },
      {
        id: 'engine',
        label: '风控与退避',
        keywords: '干跑 调度 退避 限流 黑名单策略 死链定时',
      },
      {
        id: 'media',
        label: '封面 · NFO · 防假片',
        keywords: '抽帧 fanart movie.nfo 假片检测 AI',
      },
      {
        id: 'notify',
        label: '推送与 TG',
        keywords: '通知 Telegram Bark Webhook 长轮询',
      },
      {
        id: 'emby',
        label: 'Emby 联动',
        keywords: 'emby 路径映射 API 刷新延迟',
      },
      {
        id: 'system',
        label: '安全 · 外观 · 更新',
        keywords: '账号 用户名 密码 主题 琉璃 浅色 暗夜 Docker 自更新',
      },
    ],
  },
];

export const SECTION_META: Record<CanonicalNavPage, NavSectionDef> =
  Object.fromEntries(NAV_SECTIONS.map((sec) => [sec.id, sec])) as Record<
    CanonicalNavPage,
    NavSectionDef
  >;

export const VALID_SECTIONS = new Set<CanonicalNavPage>(
  NAV_SECTIONS.map((s) => s.id),
);

export interface NavGroupDef {
  id: 'workbench' | 'assets' | 'rules' | 'system';
  label: string;
  sectionIds: readonly CanonicalNavPage[];
}

export const NAV_GROUPS: readonly NavGroupDef[] = [
  {
    id: 'workbench',
    label: '工作台',
    sectionIds: ['overview', 'offline', 'inbox'],
  },
  {
    id: 'assets',
    label: '媒体资产',
    sectionIds: ['library', 'governance', 'explorer'],
  },
  {
    id: 'rules',
    label: '规则',
    sectionIds: ['lab'],
  },
  {
    id: 'system',
    label: '系统',
    sectionIds: ['ops', 'settings'],
  },
];

export interface ResolvedNavRoute {
  page: CanonicalNavPage;
  tab?: NavSubTab;
}

const INBOX_TABS = new Set<InboxTabId>(['browse', 'queue', 'learn', 'blacklist']);
const GOV_TABS = new Set<GovernanceTabId>(['duplicates', 'rewash', 'deadlinks', 'emby']);
const LAB_TABS = new Set<LabTabId>(['search', 'sandbox', 'words', 'replay', 'aliases']);
const OPS_TABS = new Set<OpsTabId>(['logs', 'runs', 'health', 'backup']);
const SETTINGS_TABS = new Set<SettingsTabId>([
  'storage',
  'engine',
  'media',
  'notify',
  'emby',
  'system',
]);

function normalizeSectionTab(
  page: CanonicalNavPage,
  rawTab?: string,
): NavSubTab | undefined {
  const tab = (rawTab || '').trim().toLowerCase();
  switch (page) {
    case 'inbox':
      return INBOX_TABS.has(tab as InboxTabId) ? (tab as InboxTabId) : 'browse';
    case 'governance':
      return GOV_TABS.has(tab as GovernanceTabId)
        ? (tab as GovernanceTabId)
        : 'duplicates';
    case 'lab':
      if (tab === 'rules') return 'words';
      return LAB_TABS.has(tab as LabTabId) ? (tab as LabTabId) : 'search';
    case 'ops':
      if (tab === 'live') return 'logs';
      return OPS_TABS.has(tab as OpsTabId) ? (tab as OpsTabId) : 'logs';
    case 'settings':
      if (tab === 'metatube') return 'storage';
      if (tab === 'security' || tab === 'appearance' || tab === 'update') {
        return 'system';
      }
      return SETTINGS_TABS.has(tab as SettingsTabId)
        ? (tab as SettingsTabId)
        : 'storage';
    default:
      return undefined;
  }
}

/** 将任意规范/旧版 NavPage (+ 可选 tab) 解析为 8 大板块 + 子页签 */
export function resolveNavRoute(
  page: NavPage | string,
  subTab?: string,
): ResolvedNavRoute {
  const clean = (page || '').trim().toLowerCase();
  const tab = (subTab || '').trim().toLowerCase();

  if (VALID_SECTIONS.has(clean as CanonicalNavPage)) {
    const sec = clean as CanonicalNavPage;
    return { page: sec, tab: normalizeSectionTab(sec, tab) };
  }

  switch (clean) {
    case 'downloads':
    case 'download':
    case 'offline-tasks':
      return { page: 'offline' };
    case 'history':
      return { page: 'library' };
    case 'inbox-browse':
      return { page: 'inbox', tab: 'browse' };
    case 'inbox-queue':
    case 'workbench':
      return { page: 'inbox', tab: 'queue' };
    case 'inbox-blacklist':
      return { page: 'inbox', tab: 'blacklist' };
    case 'rules-learn':
      return { page: 'inbox', tab: 'learn' };

    case 'gov-duplicates':
      return { page: 'governance', tab: 'duplicates' };
    case 'gov-rewash':
      return { page: 'governance', tab: 'rewash' };
    case 'gov-deadlinks':
      return { page: 'governance', tab: 'deadlinks' };
    case 'gov-emby':
      return { page: 'governance', tab: 'emby' };

    case 'lab-search':
    case 'metatube':
      return { page: 'lab', tab: 'search' };
    case 'lab-sandbox':
    case 'sandbox':
      return { page: 'lab', tab: 'sandbox' };
    case 'rules-words':
      return { page: 'lab', tab: 'words' };
    case 'rules-replay':
      return { page: 'lab', tab: 'replay' };
    case 'rules-aliases':
      return { page: 'lab', tab: 'aliases' };
    case 'rules':
      if (tab === 'learn') return { page: 'inbox', tab: 'learn' };
      if (tab === 'replay') return { page: 'lab', tab: 'replay' };
      if (tab === 'aliases') return { page: 'lab', tab: 'aliases' };
      return { page: 'lab', tab: 'words' };

    case 'ops-logs':
      return { page: 'ops', tab: 'logs' };
    case 'ops-runs':
      return { page: 'ops', tab: 'runs' };
    case 'ops-health':
      return { page: 'ops', tab: 'health' };
    case 'ops-backup':
      return { page: 'ops', tab: 'backup' };
    case 'logs':
    case 'activity':
      return { page: 'ops', tab: normalizeSectionTab('ops', tab) };
    case 'tasks':
      return {
        page: 'ops',
        tab: tab === 'live' || tab === 'logs' ? 'logs' : 'runs',
      };

    case 'set-storage':
      return { page: 'settings', tab: 'storage' };
    case 'set-engine':
      return { page: 'settings', tab: 'engine' };
    case 'set-media':
      return { page: 'settings', tab: 'media' };
    case 'set-notify':
      return { page: 'settings', tab: 'notify' };
    case 'set-emby':
      return { page: 'settings', tab: 'emby' };
    case 'set-system':
      return { page: 'settings', tab: 'system' };

    default:
      return { page: 'overview' };
  }
}

export function toCanonicalRoute(
  page: NavPage | string,
  subTab?: string,
): CanonicalNavPage {
  return resolveNavRoute(page, subTab).page;
}

export function formatNavHash(
  page: CanonicalNavPage,
  subTab?: NavSubTab,
): string {
  const sec = SECTION_META[page];
  if (!sec?.tabs || !subTab || subTab === sec.defaultTab) {
    return `#/${page}`;
  }
  return `#/${page}?tab=${subTab}`;
}

export function getSectionTabLabel(
  page: CanonicalNavPage,
  subTab?: NavSubTab,
): string | undefined {
  const sec = SECTION_META[page];
  if (!sec?.tabs || sec.tabs.length === 0) return undefined;
  const resolved = subTab ?? sec.defaultTab;
  return sec.tabs.find((t) => t.id === resolved)?.label ?? sec.tabs[0]?.label;
}

export interface NavigationBadges {
  offlineActiveCount?: number;
  pendingCount?: number;
  dupCount?: number;
  deadlinkCount?: number;
  embyPendingCount?: number;
  learnCount?: number;
  hasUpdate?: boolean;
  hasSettingsAlert?: boolean;
  hasOpsError?: boolean;
  isRunning?: boolean;
}

export interface NavigationProps extends NavigationBadges {
  active: CanonicalNavPage;
  change: (view: CanonicalNavPage) => void;
  variant?: 'rail' | 'dock';
}

function formatBadge(n: number): string {
  return n > 99 ? '99+' : String(n);
}

export function Navigation({
  active,
  change,
  variant = 'rail',
  offlineActiveCount = 0,
  pendingCount = 0,
  dupCount = 0,
  deadlinkCount = 0,
  embyPendingCount = 0,
  learnCount = 0,
  hasUpdate = false,
  hasSettingsAlert = false,
  hasOpsError = false,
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

  const govAlertCount = dupCount + deadlinkCount + embyPendingCount;
  const showSettingsDot = hasUpdate || hasSettingsAlert;

  const sectionBadge = (
    id: CanonicalNavPage,
  ): { count: number; warn?: boolean; dot?: boolean } => {
    switch (id) {
      case 'offline':
        return { count: offlineActiveCount };
      case 'inbox':
        return {
          count: pendingCount,
          warn: pendingCount > 0,
          dot: pendingCount === 0 && learnCount > 0,
        };
      case 'governance':
        return { count: govAlertCount };
      default:
        return { count: 0 };
    }
  };

  const renderSections = (inSheet: boolean) => (
    <nav className="nav" aria-label={inSheet ? '全部功能目录' : '主导航'}>
      {NAV_GROUPS.map((group) => {
        const groupLabelId = `${inSheet ? 'sheet' : 'rail'}-nav-group-${group.id}`;
        return (
          <div
            key={group.id}
            className="nav-group"
            role="group"
            aria-labelledby={groupLabelId}
          >
            <div id={groupLabelId} className="nav-group-label">
              {group.label}
            </div>
            {group.sectionIds.map((secId) => {
              const sec = SECTION_META[secId];
              if (!sec) return null;
              const Icon = sec.icon;
              const isActive = active === sec.id;
              const badge = sectionBadge(sec.id);
              const showOpsDot = sec.id === 'ops' && (hasOpsError || isRunning);
              const showSetDot = sec.id === 'settings' && showSettingsDot;
              const hasTail =
                badge.count > 0 || Boolean(badge.dot) || showOpsDot || showSetDot;

              return (
                <button
                  key={sec.id}
                  type="button"
                  data-testid={`nav-${sec.id}`}
                  className={`nav-item${isActive ? ' active' : ''}`}
                  aria-current={isActive ? 'page' : undefined}
                  onClick={() => {
                    change(sec.id);
                    if (inSheet) setMoreOpen(false);
                  }}
                >
                  <span className="nav-main">
                    <Icon aria-hidden="true" />
                    <span className="nav-text">{sec.name}</span>
                  </span>
                  {hasTail ? (
                    <span className="nav-tail">
                      {badge.count > 0 ? (
                        <span
                          className={`nav-badge${badge.warn ? ' is-warn' : ''}`}
                          data-testid={`nav-badge-${sec.id}`}
                        >
                          {formatBadge(badge.count)}
                        </span>
                      ) : null}
                      {badge.dot ? (
                        <span className="nav-dot" aria-label="有待处理学习建议" />
                      ) : null}
                      {showOpsDot ? (
                        <span
                          className={`nav-dot${hasOpsError ? ' is-danger' : ' is-live'}`}
                          aria-label={hasOpsError ? '最近运行异常' : '任务运行中'}
                        />
                      ) : null}
                      {showSetDot ? (
                        <span className="nav-dot" aria-label="有设置提醒或可用更新" />
                      ) : null}
                    </span>
                  ) : null}
                </button>
              );
            })}
          </div>
        );
      })}
    </nav>
  );

  if (variant === 'dock') {
    const inMainDock =
      active === 'overview' || active === 'inbox' || active === 'library';

    const dockItems: ReadonlyArray<{
      key: CanonicalNavPage;
      label: string;
      icon: LucideIcon;
      isActive: boolean;
      badge?: number;
      warn?: boolean;
    }> = [
      {
        key: 'overview',
        label: '概览',
        icon: LayoutDashboard,
        isActive: active === 'overview' && !moreOpen,
      },
      {
        key: 'inbox',
        label: '待整理',
        icon: Inbox,
        isActive: active === 'inbox' && !moreOpen,
        badge: pendingCount,
        warn: pendingCount > 0,
      },
      {
        key: 'library',
        label: '媒体库',
        icon: Clapperboard,
        isActive: active === 'library' && !moreOpen,
      },
    ];

    const moreBadgeCount = offlineActiveCount + govAlertCount;

    return (
      <>
        <nav className="dock" aria-label="移动端主导航">
          {dockItems.map(({ key, label, icon: Icon, isActive, badge, warn }) => (
            <button
              key={key}
              type="button"
              data-testid={`dock-${key}`}
              className={`dock-item${isActive ? ' active' : ''}`}
              aria-current={isActive ? 'page' : undefined}
              onClick={() => {
                setMoreOpen(false);
                change(key);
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
            {moreBadgeCount > 0 ? (
              <span className="nav-badge">{formatBadge(moreBadgeCount)}</span>
            ) : hasOpsError || showSettingsDot ? (
              <span
                className={`nav-dot${hasOpsError ? ' is-danger' : ''}`}
                aria-label="有提醒"
              />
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
                  <div className="more-sheet-body">{renderSections(true)}</div>
                </div>
              </div>,
              document.body,
            )
          : null}
      </>
    );
  }

  return renderSections(false);
}
