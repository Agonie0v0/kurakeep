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
  ListChecks,
  MoreHorizontal,
  Settings,
  ShieldCheck,
  Sparkles,
  Tags,
  Terminal,
  Workflow,
  X,
  Zap,
  type LucideIcon,
} from 'lucide-react';
import type {
  AutoOrganizeTabId,
  CanonicalNavPage,
  GovernanceTabId,
  HealthTabId,
  InboxTabId,
  LabTabId,
  LearningTabId,
  NamingTabId,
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

export const NAV_SECTIONS: readonly NavSectionDef[] = [
  {
    id: 'overview',
    name: '工作台',
    icon: LayoutDashboard,
    keywords: '概览 仪表盘 总览 趋势 引擎 快捷入口 overview dashboard',
  },
  {
    id: 'auto-organize',
    name: '自动整理',
    icon: Zap,
    keywords: '自动整理 执行 监控 路由 分类 调度 风控 批次 回滚 auto organize schedule routes runs',
    defaultTab: 'run',
    tabs: [
      {
        id: 'run',
        label: '整理',
        keywords: '自动整理 立即执行 试运行 监控 run',
      },
      {
        id: 'routes',
        label: '整理规则',
        keywords: '路由 分类 收件箱 目标库 routes categories',
      },
      {
        id: 'schedule',
        label: '整理计划',
        keywords: '定时 调度 静置 限流 退避 查重 schedule',
      },
      {
        id: 'runs',
        label: '整理记录',
        keywords: '批次 运行记录 审计 回滚 runs rollback',
      },
    ],
  },
  {
    id: 'article',
    name: 'Article 联动',
    icon: Workflow,
    keywords: 'article 联动 板块 分类 映射 试分 下载 115 CloudDrive2 收件箱 保存目录 模板',
  },
  {
    id: 'offline',
    name: '离线任务',
    icon: Download,
    keywords: '离线 磁力 magnet ed2k torrent 种子 下载 115 cd2 offline',
  },
  {
    id: 'inbox',
    name: '手动整理',
    icon: Inbox,
    keywords: '手动整理 收件箱 指定目录 待整理 扫描 预览 混合 日区 国产 欧美 韩区 动漫 mixed jav cn western kr anime inbox manual',
    defaultTab: 'browse',
    tabs: [
      {
        id: 'browse',
        label: '收件箱',
        keywords: '收件箱 待整理 扫描 预览 browse',
      },
      {
        id: 'manual',
        label: '按目录整理',
        keywords: '指定目录 任意目录 手动整理 强制分类 manual',
      },
    ],
  },
  {
    id: 'review',
    name: '待确认',
    icon: ListChecks,
    keywords: '待确认 核验 审核 手动标题 改名 批准 拉黑 review workbench queue',
  },
  {
    id: 'library',
    name: '媒体库',
    icon: Clapperboard,
    keywords: '媒体库 已入库 海报墙 剧照 演员 表格 4K Emby library history',
  },
  {
    id: 'governance',
    name: '媒体库维护',
    icon: ShieldCheck,
    keywords: '重复文件 智能洗版 库治理 查重 批量重命名 死链 emby governance replacement',
    defaultTab: 'duplicates',
    tabs: [
      {
        id: 'duplicates',
        label: '重复文件',
        keywords: '查重 重复文件 去重 指纹 duplicates',
      },
      {
        id: 'replacement',
        label: '智能洗版',
        keywords: '洗版 升级 画质 回收 恢复 replacement',
      },
      {
        id: 'rewash',
        label: '批量重命名',
        keywords: '重新清洗 批量重命名 存量 rewash',
      },
      {
        id: 'deadlinks',
        label: '失效文件',
        keywords: '失效 链接 strm 巡检 deadlinks',
      },
      {
        id: 'emby',
        label: 'Emby 同步',
        keywords: 'emby 同步 验收 定点刷新 可见性',
      },
    ],
  },
  {
    id: 'explorer',
    name: '云盘文件',
    icon: FolderOpen,
    keywords: '云盘浏览 文件浏览 本地目录 目录 CD2 115 垃圾清理 explorer',
  },
  {
    id: 'sandbox',
    name: '规则测试',
    icon: FlaskConical,
    keywords: '测试沙盒 刮削 builtin 内置多源 沙盒 规则回放 sandbox lab',
    defaultTab: 'sandbox',
    tabs: [
      {
        id: 'sandbox',
        label: '测试文件名',
        keywords: '沙盒 批量测试 分流 洗名 sandbox',
      },
      {
        id: 'search',
        label: '搜索资料',
        keywords: '番号直搜 URL刮削 内置多源刮削 FANZA JAVBUS JAVDB AVBASE FC2 MGS TPDB STASHDB search builtin',
      },
      {
        id: 'replay',
        label: '历史对比',
        keywords: '回放 模拟 差异 diff replay',
      },
    ],
  },
  {
    id: 'naming',
    name: '命名规则',
    icon: Tags,
    keywords: '命名规则 命名模板 词表 广告词 技术词 括号词 繁简 来源黑名单 naming words blacklist',
    defaultTab: 'words',
    tabs: [
      {
        id: 'words',
        label: '模板与词表',
        keywords: '命名模板 广告词 技术词 括号词 繁简 rules words',
      },
      {
        id: 'blacklist',
        label: '来源黑名单',
        keywords: '屏蔽 域名 发布组 拦截 blocked_sources blacklist',
      },
    ],
  },
  {
    id: 'learning',
    name: '学习与别名',
    icon: Sparkles,
    keywords: '修正 学习 候选 采纳 别名 规范名 映射 learn aliases',
    defaultTab: 'learn',
    tabs: [
      {
        id: 'learn',
        label: '学习建议',
        keywords: '修正 学习 候选 采纳 词表建议 learn',
      },
      {
        id: 'aliases',
        label: '标题别名',
        keywords: '别名 规范名 映射 aliases',
      },
    ],
  },
  {
    id: 'logs',
    name: '运行日志',
    icon: Terminal,
    keywords: '运行日志 运维 日志 SSE 运行记录 批次 回滚 logs runs rollback',
    defaultTab: 'logs',
    tabs: [
      {
        id: 'logs',
        label: '实时日志',
        keywords: '日志 SSE 排查 logs',
      },
      {
        id: 'runs',
        label: '整理记录',
        keywords: '批次 任务 审计 有限回滚 rollback runs',
      },
    ],
  },
  {
    id: 'health',
    name: '检查与备份',
    icon: Activity,
    keywords: '体检 诊断 连通性 FFmpeg 备份 快照 恢复 配置迁移 health backup',
    defaultTab: 'health',
    tabs: [
      {
        id: 'health',
        label: '连接检查',
        keywords: '全链路体检 诊断 连通性 FFmpeg 内置多源刮削 翻译 开放接口 通知 Emby health',
      },
      {
        id: 'backup',
        label: '备份与恢复',
        keywords: 'SQLite 快照 恢复 导出 导入 JSON backup',
      },
    ],
  },
  {
    id: 'settings',
    name: '系统设置',
    icon: Settings,
    keywords: '系统设置 存储 风控 封面 推送 emby 安全 外观 更新 settings',
    defaultTab: 'storage',
    tabs: [
      {
        id: 'storage',
        label: '云盘与资料源',
        keywords: 'CD2 115 本地目录 收件箱 路径 内置多源刮削 TPDB STASHDB 优先级 翻译 插件 OpenAPI',
      },
      {
        id: 'engine',
        label: '整理计划',
        keywords: '试运行 调度 退避 限流 黑名单策略 死链定时',
      },
      {
        id: 'media',
        label: '封面与资料',
        keywords: '抽帧 fanart movie.nfo 假片检测 AI',
      },
      {
        id: 'notify',
        label: '通知与 Emby',
        keywords: '通知 Telegram Bark Webhook 长轮询 emby 路径映射 API 刷新延迟',
      },
      {
        id: 'system',
        label: '账号与更新',
        keywords: '账号 用户名 密码 Docker 自更新',
      },
      {
        id: 'appearance',
        label: '外观与主题',
        keywords: '主题 琉璃 浅色 暗夜 透明度 隐私模式 appearance',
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
  id: 'overview' | 'ingest' | 'assets' | 'rules' | 'system';
  label: string;
  sectionIds: readonly CanonicalNavPage[];
}

export const NAV_GROUPS: readonly NavGroupDef[] = [
  {
    id: 'overview',
    label: '概览',
    sectionIds: ['overview'],
  },
  {
    id: 'ingest',
    label: '资源整理',
    sectionIds: ['auto-organize', 'article', 'inbox', 'review', 'offline'],
  },
  {
    id: 'assets',
    label: '媒体管理',
    sectionIds: ['library', 'governance', 'explorer'],
  },
  {
    id: 'rules',
    label: '工具与规则',
    sectionIds: ['sandbox', 'naming', 'learning'],
  },
  {
    id: 'system',
    label: '系统管理',
    sectionIds: ['logs', 'health', 'settings'],
  },
];

const SECTION_GROUP_LABEL: Record<CanonicalNavPage, string> = Object.fromEntries(
  NAV_GROUPS.flatMap((g) => g.sectionIds.map((id) => [id, g.label])),
) as Record<CanonicalNavPage, string>;

export function getSectionGroupLabel(page: CanonicalNavPage): string {
  return SECTION_GROUP_LABEL[page] ?? '概览';
}

export interface ResolvedNavRoute {
  page: CanonicalNavPage;
  tab?: NavSubTab;
}

const AUTO_ORGANIZE_TABS = new Set<AutoOrganizeTabId>(['run', 'routes', 'schedule', 'runs']);
const INBOX_TABS = new Set<InboxTabId>(['browse', 'manual']);
const GOV_TABS = new Set<GovernanceTabId>(['duplicates', 'replacement', 'rewash', 'deadlinks', 'emby']);
const SANDBOX_TABS = new Set<LabTabId>(['search', 'sandbox', 'replay']);
const NAMING_TABS = new Set<NamingTabId>(['words', 'blacklist']);
const LEARNING_TABS = new Set<LearningTabId>(['learn', 'aliases']);
const LOGS_TABS = new Set<OpsTabId>(['logs', 'runs']);
const HEALTH_TABS = new Set<HealthTabId>(['health', 'backup']);
const SETTINGS_TABS = new Set<SettingsTabId>([
  'appearance',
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
    case 'auto-organize':
      return AUTO_ORGANIZE_TABS.has(tab as AutoOrganizeTabId)
        ? (tab as AutoOrganizeTabId)
        : 'run';
    case 'inbox':
      return INBOX_TABS.has(tab as InboxTabId) ? (tab as InboxTabId) : 'browse';
    case 'governance':
      return GOV_TABS.has(tab as GovernanceTabId)
        ? (tab as GovernanceTabId)
        : 'duplicates';
    case 'sandbox':
      return SANDBOX_TABS.has(tab as LabTabId) ? (tab as LabTabId) : 'sandbox';
    case 'naming':
      if (tab === 'rules') return 'words';
      return NAMING_TABS.has(tab as NamingTabId) ? (tab as NamingTabId) : 'words';
    case 'learning':
      return LEARNING_TABS.has(tab as LearningTabId)
        ? (tab as LearningTabId)
        : 'learn';
    case 'logs':
      if (tab === 'live') return 'logs';
      return LOGS_TABS.has(tab as OpsTabId) ? (tab as OpsTabId) : 'logs';
    case 'health':
      return HEALTH_TABS.has(tab as HealthTabId)
        ? (tab as HealthTabId)
        : 'health';
    case 'settings':
      if (tab === 'metatube') return 'storage';
      if (tab === 'emby') return 'notify';
      if (tab === 'security' || tab === 'update') {
        return 'system';
      }
      return SETTINGS_TABS.has(tab as SettingsTabId)
        ? (tab as SettingsTabId)
        : 'storage';
    default:
      return undefined;
  }
}

/** 将规范和旧版链接解析为当前板块及子页签。 */
export function resolveNavRoute(
  page: NavPage | string,
  subTab?: string,
): ResolvedNavRoute {
  const clean = (page || '').trim().toLowerCase();
  const tab = (subTab || '').trim().toLowerCase();

  // 收件箱/手动整理历史子页签分流
  if (clean === 'inbox') {
    if (tab === 'queue') return { page: 'review' };
    if (tab === 'blacklist') return { page: 'naming', tab: 'blacklist' };
    if (tab === 'learn') return { page: 'learning', tab: 'learn' };
    if (tab === 'manual') return { page: 'inbox', tab: 'manual' };
    return { page: 'inbox', tab: 'browse' };
  }

  // 沙盒页历史子页签分流
  if (clean === 'sandbox') {
    if (tab === 'words' || tab === 'rules') return { page: 'naming', tab: 'words' };
    if (tab === 'blacklist') return { page: 'naming', tab: 'blacklist' };
    if (tab === 'aliases') return { page: 'learning', tab: 'aliases' };
    if (tab === 'learn') return { page: 'learning', tab: 'learn' };
    return { page: 'sandbox', tab: normalizeSectionTab('sandbox', tab) };
  }

  // 日志页历史子页签分流
  if (clean === 'logs' || clean === 'activity') {
    if (tab === 'health') return { page: 'health', tab: 'health' };
    if (tab === 'backup') return { page: 'health', tab: 'backup' };
    return { page: 'logs', tab: normalizeSectionTab('logs', tab) };
  }

  if (VALID_SECTIONS.has(clean as CanonicalNavPage)) {
    const sec = clean as CanonicalNavPage;
    return { page: sec, tab: normalizeSectionTab(sec, tab) };
  }

  switch (clean) {
    case 'auto':
      return { page: 'auto-organize', tab: normalizeSectionTab('auto-organize', tab) };
    case 'manual':
    case 'manual-organize':
      return { page: 'inbox', tab: tab === 'manual' ? 'manual' : 'browse' };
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
      return { page: 'review' };
    case 'inbox-blacklist':
      return { page: 'naming', tab: 'blacklist' };
    case 'rules-learn':
      return { page: 'learning', tab: 'learn' };

    case 'gov-duplicates':
      return { page: 'governance', tab: 'duplicates' };
    case 'gov-replacement':
      return { page: 'governance', tab: 'replacement' };
    case 'gov-rewash':
      return { page: 'governance', tab: 'rewash' };
    case 'gov-deadlinks':
      return { page: 'governance', tab: 'deadlinks' };
    case 'gov-emby':
      return { page: 'governance', tab: 'emby' };

    case 'lab':
      if (tab === 'search') return { page: 'sandbox', tab: 'search' };
      if (tab === 'replay') return { page: 'sandbox', tab: 'replay' };
      if (tab === 'words' || tab === 'rules') return { page: 'naming', tab: 'words' };
      if (tab === 'blacklist') return { page: 'naming', tab: 'blacklist' };
      if (tab === 'aliases') return { page: 'learning', tab: 'aliases' };
      if (tab === 'learn') return { page: 'learning', tab: 'learn' };
      return { page: 'sandbox', tab: 'sandbox' };
    case 'lab-search':
    case 'metatube':
      return { page: 'sandbox', tab: 'search' };
    case 'lab-sandbox':
      return { page: 'sandbox', tab: 'sandbox' };
    case 'rules-words':
      return { page: 'naming', tab: 'words' };
    case 'rules-replay':
      return { page: 'sandbox', tab: 'replay' };
    case 'rules-aliases':
      return { page: 'learning', tab: 'aliases' };
    case 'rules':
      if (tab === 'learn') return { page: 'learning', tab: 'learn' };
      if (tab === 'aliases') return { page: 'learning', tab: 'aliases' };
      if (tab === 'replay') return { page: 'sandbox', tab: 'replay' };
      if (tab === 'blacklist') return { page: 'naming', tab: 'blacklist' };
      return { page: 'naming', tab: 'words' };

    case 'ops':
      if (tab === 'health') return { page: 'health', tab: 'health' };
      if (tab === 'backup') return { page: 'health', tab: 'backup' };
      if (tab === 'runs') return { page: 'logs', tab: 'runs' };
      return { page: 'logs', tab: 'logs' };
    case 'ops-logs':
      return { page: 'logs', tab: 'logs' };
    case 'ops-runs':
      return { page: 'logs', tab: 'runs' };
    case 'ops-health':
      return { page: 'health', tab: 'health' };
    case 'ops-backup':
      return { page: 'health', tab: 'backup' };
    case 'tasks':
      return {
        page: 'logs',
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
      if (clean.startsWith('set-')) {
        return {
          page: 'settings',
          tab: normalizeSectionTab('settings', clean.slice(4)),
        };
      }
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
  // 设置页签对应长页面中的分区，默认的存储区也需要明确保留在链接中。
  if (!sec?.tabs || !subTab || (page !== 'settings' && subTab === sec.defaultTab)) {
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
  libraryTotalCount?: number;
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

function formatBadge(n: number, exact = false): string {
  if (exact) return n.toLocaleString('en-US');
  return n > 99 ? '99+' : String(n);
}

export function Navigation({
  active,
  change,
  variant = 'rail',
  offlineActiveCount = 0,
  pendingCount = 0,
  libraryTotalCount = 0,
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
  ): { count: number; warn?: boolean; info?: boolean; exact?: boolean } => {
    switch (id) {
      case 'offline':
        return { count: offlineActiveCount, info: true };
      case 'review':
        return { count: pendingCount, warn: pendingCount > 0 };
      case 'library':
        return { count: libraryTotalCount, exact: true };
      case 'governance':
        return { count: govAlertCount, warn: govAlertCount > 0 };
      case 'learning':
        return { count: learnCount };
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
              const showLogsDot = sec.id === 'logs' && (hasOpsError || isRunning);
              const showSetDot = sec.id === 'settings' && showSettingsDot;
              const hasTail = badge.count > 0 || showLogsDot || showSetDot;

              return (
                <button
                  key={sec.id}
                  type="button"
                  data-testid={`nav-${sec.id}`}
                  title={sec.name}
                  aria-label={sec.name}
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
                          className={`nav-badge${badge.warn ? ' is-warn' : badge.info ? ' is-info' : ''}`}
                          data-testid={`nav-badge-${sec.id}`}
                        >
                          {formatBadge(badge.count, badge.exact)}
                        </span>
                      ) : null}
                      {showLogsDot ? (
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
        key: 'auto-organize',
        label: '自动整理',
        icon: Zap,
        isActive: active === 'auto-organize' && !moreOpen,
      },
      {
        key: 'article',
        label: 'Article',
        icon: Workflow,
        isActive: active === 'article' && !moreOpen,
      },
      {
        key: 'inbox',
        label: '手动整理',
        icon: Inbox,
        isActive: active === 'inbox' && !moreOpen,
      },
      {
        key: 'library',
        label: '媒体库',
        icon: Clapperboard,
        isActive: active === 'library' && !moreOpen,
      },
    ];

    const inMainDock = dockItems.some(item => item.key === active);
    const moreBadgeCount =
      pendingCount + offlineActiveCount + govAlertCount + learnCount;

    return (
      <>
        <nav className="dock" aria-label="移动端主导航">
          {dockItems.map(({ key, label, icon: Icon, isActive, badge, warn }) => (
            <button
              key={key}
              type="button"
              data-testid={`dock-${key}`}
              aria-label={key === 'article' ? SECTION_META.article.name : undefined}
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
