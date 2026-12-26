import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  Clapperboard,
  Download,
  FlaskConical,
  FolderOpen,
  FolderTree,
  Image,
  Inbox,
  Languages,
  LayoutDashboard,
  Link2,
  ListChecks,
  MoreHorizontal,
  Search,
  Server,
  Settings,
  ShieldCheck,
  Sparkles,
  Subtitles,
  Terminal,
  Users,
  X,
  Zap,
  type LucideIcon,
} from 'lucide-react';
import type {
  CanonicalNavPage,
  CleanupTabId,
  LibraryTabId,
  MaintenanceTabId,
  NavPage,
  NavSubTab,
  OpsTabId,
  RulesTabId,
  SettingsSubSectionId,
  SettingsTabId,
  SubtitleTabId,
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
    name: '概览',
    icon: LayoutDashboard,
    keywords: '概览 工作台 仪表盘 总览 趋势 快捷入口 overview dashboard',
  },
  {
    id: 'organize',
    name: '整理任务',
    icon: Zap,
    keywords: '自动整理 立即执行 预览整理 进度 运行记录 手动整理 收件箱 目录 分类 Article organize auto inbox manual routes article',
    defaultTab: 'run',
    tabs: [
      { id: 'run', label: '自动整理', keywords: '自动整理 定时 策略 立即执行 预览 监控 run schedule' },
      { id: 'inbox', label: '手动整理', keywords: '手动整理 收件箱 指定目录 扫描 预览 inbox manual' },
      { id: 'routes', label: '目录与分类', keywords: '收件箱 目标库 分类 路由 日区素人 routes categories' },
      { id: 'article', label: 'Article 联动', keywords: 'Article 下载 映射 收件箱 article' },
      { id: 'runs', label: '整理记录', keywords: '批次 运行记录 审计 回滚 runs rollback' },
    ],
  },
  {
    id: 'review',
    name: '待确认',
    icon: ListChecks,
    keywords: '待确认 核验 审核 手动标题 改名 批准 拉黑 review workbench queue',
  },
  {
    id: 'offline',
    name: '离线下载',
    icon: Download,
    keywords: '离线 磁力 magnet ed2k torrent 种子 下载 115 cd2 offline',
  },
  {
    id: 'library',
    name: '媒体库',
    icon: Clapperboard,
    keywords: '媒体库 海报墙 剧照 4K 索引目录 Emby 入库记录 library history',
    defaultTab: 'posters',
    tabs: [
      { id: 'posters', label: '海报墙', keywords: '媒体库 海报墙 剧照 4K library' },
      { id: 'roots', label: '索引目录', keywords: '索引 根目录 扫描 roots' },
      { id: 'emby', label: 'Emby 媒体库', keywords: 'emby 媒体库 浏览' },
      { id: 'history', label: '入库记录', keywords: '入库记录 历史 表格 history' },
    ],
  },
  {
    id: 'actors',
    name: '演员管理',
    icon: Users,
    keywords: '演员 档案 重名 合并 别名 头像 补齐 Emby 同步 actors',
  },
  {
    id: 'subtitles',
    name: '字幕中心',
    icon: Subtitles,
    keywords: '字幕中心 字幕搜索 日区字幕 中文字幕 自动下载 翻译 SubtitleCat 迅雷云字幕 GitHub 本地字幕库 subtitles',
    defaultTab: 'search',
    tabs: [
      { id: 'search', label: '全网搜字幕', keywords: '番号 搜字幕 下载 预览 翻译' },
      { id: 'missing', label: '日区缺字幕', keywords: '日区 缺字幕 批量匹配 补齐' },
      { id: 'sources', label: '数据源状态', keywords: '字幕源 连通性 状态' },
      { id: 'settings', label: '下载与翻译配置', keywords: '自动下载 机翻 字幕配置 语言偏好 settings' },
    ],
  },
  {
    id: 'explorer',
    name: '云盘浏览',
    icon: FolderOpen,
    keywords: '云盘浏览 文件浏览 本地目录 目录 CD2 115 垃圾清理 explorer',
  },
  {
    id: 'scraper',
    name: '刮削中心',
    icon: Sparkles,
    keywords: '刮削 数据源 优先级 测速 翻译 AI DeepL 封面 海报 剧照 水印 NFO 番号查询 URL刮削 FANZA JAVDB JAVBUS AVBASE FC2 MGS TPDB STASHDB scraper',
    defaultTab: 'sources',
    tabs: [
      { id: 'sources', label: '数据源', keywords: '刮削数据源 优先级 测速 插件 FANZA JAVDB JAVBUS FC2 sources' },
      { id: 'translate', label: '翻译映射', keywords: '翻译 AI DeepL 术语表 演员别名 标签映射 translate' },
      { id: 'media', label: '封面水印', keywords: '封面 海报 剧照 水印 NFO 文件输出 media artwork' },
      { id: 'search', label: '番号调试', keywords: '番号查询 番号直搜 URL刮削 实时预览 NFO 溯源 search' },
    ],
  },
  {
    id: 'maintenance',
    name: '媒体维护',
    icon: ShieldCheck,
    keywords: '补齐 缺失 画质升级 重复文件 死链 清理 重新整理 Emby 连接 路径映射 maintenance governance replacement backfill',
    defaultTab: 'backfill',
    tabs: [
      { id: 'backfill', label: '缺失补齐', keywords: '补齐 缺失 海报 剧照 NFO 字幕 backfill' },
      { id: 'replacement', label: '画质升级', keywords: '洗版 升级 画质 回收 恢复 replacement' },
      { id: 'cleanup', label: '重复与死链', keywords: '查重 重复文件 去重 指纹 失效 链接 strm 巡检 duplicates deadlinks cleanup' },
      { id: 'rewash', label: '批量重命名', keywords: '重新清洗 批量重命名 存量 rewash' },
      { id: 'emby', label: 'Emby 联动', keywords: 'emby 同步 验收 服务器 路径映射 Webhook 定点刷新' },
    ],
  },
  {
    id: 'strm',
    name: 'STRM 同步',
    icon: Link2,
    keywords: 'strm 302 直链 播放 签名 代理 同步 增量 索引 云盘 孤儿 字幕 配置',
    defaultTab: 'sync',
    tabs: [
      { id: 'sync', label: '同步与状态', keywords: 'strm 同步 增量 索引 云盘 孤儿 字幕 缓存 sync status' },
      { id: 'config', label: 'STRM 与 302 配置', keywords: 'strm 302 直链 签名 代理 域名 路径 config' },
    ],
  },
  {
    id: 'rules',
    name: '识别与命名',
    icon: FlaskConical,
    keywords: '规则测试 番号测试 沙盒 命名规则 词表 别名学习 黑名单 队列回放 sandbox naming learning blacklist replay',
    defaultTab: 'words',
    tabs: [
      { id: 'words', label: '识别词与命名', keywords: '命名模板 广告词 技术词 括号词 繁简 rules words' },
      { id: 'sandbox', label: '番号测试', keywords: '沙盒 批量测试 分流 洗名 sandbox' },
      { id: 'learning', label: '别名学习', keywords: '修正 学习 候选 采纳 标题别名 规范名 映射 learn aliases' },
      { id: 'blacklist', label: '黑名单', keywords: '屏蔽 域名 发布组 拦截 blocked_sources blacklist' },
      { id: 'replay', label: '队列回放', keywords: '回放 模拟 差异 历史对比 diff replay' },
    ],
  },
  {
    id: 'ops',
    name: '日志与运维',
    icon: Terminal,
    keywords: '运维 日志 SSE 运行记录 批次 回滚 体检 诊断 FFmpeg 备份 快照 恢复 ops logs runs health backup',
    defaultTab: 'logs',
    tabs: [
      { id: 'logs', label: '实时日志', keywords: '日志 SSE 排查 logs' },
      { id: 'runs', label: '批次与回滚', keywords: '运行记录 批次 任务 审计 有限回滚 rollback runs' },
      { id: 'health', label: '系统体检', keywords: '全链路体检 诊断 连通性 FFmpeg health' },
      { id: 'backup', label: '备份与恢复', keywords: 'SQLite 快照 恢复 导出 导入 JSON backup' },
    ],
  },
  {
    id: 'settings',
    name: '系统设置',
    icon: Settings,
    keywords: '系统设置 存储 云盘 通知 OpenAPI 账号 安全 外观 主题 隐私 更新 settings',
    defaultTab: 'storage',
    tabs: [
      { id: 'storage', label: '存储连接', keywords: 'CD2 115 本地目录 云盘连接 storage' },
      { id: 'notify', label: '消息通知', keywords: '通知 Telegram Bark Webhook 轮询 notify' },
      { id: 'security', label: '对外 API 与安全', keywords: 'OpenAPI API Key 限流 账号 用户名 密码 安全 openapi security' },
      { id: 'appearance', label: '外观、隐私与版本', keywords: '主题 浅色 深色 透明度 动效 隐私遮罩 版本 Docker 自更新 appearance update' },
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
  id: 'workbench' | 'ingest' | 'media' | 'scrape' | 'tools' | 'system';
  label: string;
  sectionIds: readonly CanonicalNavPage[];
}

export const NAV_GROUPS: readonly NavGroupDef[] = [
  { id: 'workbench', label: '概览', sectionIds: ['overview'] },
  { id: 'ingest', label: '整理', sectionIds: ['organize', 'review', 'offline'] },
  { id: 'media', label: '媒体库', sectionIds: ['library', 'actors', 'subtitles', 'explorer'] },
  { id: 'scrape', label: '刮削', sectionIds: ['scraper', 'rules'] },
  { id: 'tools', label: '维护', sectionIds: ['maintenance', 'strm'] },
  { id: 'system', label: '系统', sectionIds: ['settings', 'ops'] },
];

export interface SidebarNavItemDef {
  key: string;
  page: CanonicalNavPage;
  tab?: NavSubTab;
  label: string;
  icon: LucideIcon;
  testId: string;
  isActive: (page: CanonicalNavPage, subTab?: NavSubTab) => boolean;
}

export interface SidebarNavGroupDef {
  id: 'workbench' | 'ingest' | 'media' | 'scrape' | 'tools' | 'system';
  label: string;
  items: readonly SidebarNavItemDef[];
}

const NAV_ITEMS: readonly SidebarNavItemDef[] = [
  {
    key: 'overview',
    page: 'overview',
    label: '概览',
    icon: LayoutDashboard,
    testId: 'nav-overview',
    isActive: (p) => p === 'overview',
  },
  {
    key: 'organize-run',
    page: 'organize',
    tab: 'run',
    label: '自动整理',
    icon: Zap,
    testId: 'nav-organize',
    isActive: (p, t) => p === 'organize' && t !== 'inbox' && t !== 'routes' && t !== 'article',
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
  {
    key: 'organize-routes',
    page: 'organize',
    tab: 'routes',
    label: '目录与分类',
    icon: FolderTree,
    testId: 'nav-organize-routes',
    isActive: (p, t) => p === 'organize' && (t === 'routes' || t === 'article'),
  },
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
  {
    key: 'scraper-sources',
    page: 'scraper',
    tab: 'sources',
    label: '数据源',
    icon: Server,
    testId: 'nav-scraper-sources',
    isActive: (p, t) => p === 'scraper' && (!t || t === 'sources'),
  },
  {
    key: 'scraper-translate',
    page: 'scraper',
    tab: 'translate',
    label: '翻译映射',
    icon: Languages,
    testId: 'nav-scraper-translate',
    isActive: (p, t) => p === 'scraper' && t === 'translate',
  },
  {
    key: 'scraper-media',
    page: 'scraper',
    tab: 'media',
    label: '封面水印',
    icon: Image,
    testId: 'nav-scraper-media',
    isActive: (p, t) => p === 'scraper' && t === 'media',
  },
  {
    key: 'rules',
    page: 'rules',
    tab: 'words',
    label: '识别命名',
    icon: FlaskConical,
    testId: 'nav-rules',
    isActive: (p) => p === 'rules',
  },
  {
    key: 'scraper-search',
    page: 'scraper',
    tab: 'search',
    label: '番号调试',
    icon: Search,
    testId: 'nav-scraper',
    isActive: (p, t) => p === 'scraper' && t === 'search',
  },
  {
    key: 'maintenance',
    page: 'maintenance',
    label: '媒体维护',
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
    label: '日志与运维',
    icon: Terminal,
    testId: 'nav-ops',
    isActive: (p) => p === 'ops',
  },
];

const GROUP_ITEM_KEYS: Record<SidebarNavGroupDef['id'], readonly string[]> = {
  workbench: ['overview'],
  ingest: ['organize-run', 'organize-inbox', 'review', 'offline', 'organize-routes'],
  media: ['library', 'actors', 'subtitles', 'explorer'],
  scrape: ['scraper-sources', 'scraper-translate', 'scraper-media', 'rules', 'scraper-search'],
  tools: ['maintenance', 'strm'],
  system: ['settings', 'ops'],
};

const NAV_ITEMS_BY_KEY = new Map(NAV_ITEMS.map((item) => [item.key, item]));

export const SIDEBAR_GROUPS: readonly SidebarNavGroupDef[] = NAV_GROUPS.map((group) => ({
  ...group,
  items: GROUP_ITEM_KEYS[group.id]
    .map((key) => NAV_ITEMS_BY_KEY.get(key))
    .filter((item): item is SidebarNavItemDef => Boolean(item)),
}));

const SECTION_GROUP_LABEL: Record<CanonicalNavPage, string> = Object.fromEntries(
  NAV_GROUPS.flatMap((g) => g.sectionIds.map((id) => [id, g.label])),
) as Record<CanonicalNavPage, string>;

export function getSectionGroupLabel(page: CanonicalNavPage): string {
  return SECTION_GROUP_LABEL[page] ?? '工作台';
}

export interface ResolvedNavRoute {
  page: CanonicalNavPage;
  tab?: NavSubTab;
  settingsSub?: SettingsSubSectionId;
  cleanupTab?: CleanupTabId;
  rulesSubView?: 'learn' | 'aliases';
  inboxSubView?: 'browse' | 'manual';
  runId?: number;
}

const LIBRARY_TABS = new Set<LibraryTabId>(['posters', 'roots', 'emby', 'history']);
const MAINTENANCE_TABS = new Set<MaintenanceTabId>(['backfill', 'replacement', 'cleanup', 'rewash', 'emby']);
const RULES_TABS = new Set<RulesTabId>(['sandbox', 'words', 'learning', 'blacklist', 'replay']);
const OPS_TABS = new Set<OpsTabId>(['logs', 'runs', 'health', 'backup']);
const SETTINGS_SUB_SECTIONS = new Set<SettingsSubSectionId>([
  'sources',
  'translate',
  'media',
  'emby',
  'strm',
  'subtitles',
  'schedule',
  'article',
  'routes',
  'openapi',
  'account',
  'update',
]);

function normalizeSettingsSub(raw?: string): SettingsSubSectionId | undefined {
  if (!raw) return undefined;
  const clean = raw.trim().toLowerCase() as SettingsSubSectionId;
  return SETTINGS_SUB_SECTIONS.has(clean) ? clean : undefined;
}

function normalizeMaintenanceTab(
  tab: string,
  fallback: MaintenanceTabId,
): MaintenanceTabId {
  if (
    tab === 'duplicates' ||
    tab === 'deadlinks' ||
    tab === 'cleanup:duplicates' ||
    tab === 'cleanup:deadlinks'
  ) {
    return 'cleanup';
  }
  return MAINTENANCE_TABS.has(tab as MaintenanceTabId)
    ? (tab as MaintenanceTabId)
    : fallback;
}

function normalizeRulesTab(tab: string): RulesTabId {
  if (tab === 'rules') return 'words';
  if (tab === 'learn' || tab === 'aliases') return 'learning';
  return RULES_TABS.has(tab as RulesTabId) ? (tab as RulesTabId) : 'words';
}

function normalizeOpsTab(tab: string, fallback: OpsTabId = 'logs'): OpsTabId {
  if (tab === 'live') return 'logs';
  return OPS_TABS.has(tab as OpsTabId) ? (tab as OpsTabId) : fallback;
}

/** 将规范与所有历史路由解析为新版统一工作区及设置中心子分区。 */
export function resolveNavRoute(
  page: NavPage | string,
  subTab?: string,
): ResolvedNavRoute {
  const clean = (page || '').trim().toLowerCase();
  const rawSub = (subTab || '').trim();
  let tabPart = rawSub;
  let runId: number | undefined;
  let modeParam: 'browse' | 'manual' | undefined;
  let subParam: SettingsSubSectionId | undefined;
  const querySplit = rawSub.split(/[?&]/);
  if (querySplit.length > 1) {
    tabPart = querySplit[0] ?? '';
    const sp = new URLSearchParams(querySplit.slice(1).join('&'));
    const rawRun = Number.parseInt(sp.get('run') || '', 10);
    if (Number.isInteger(rawRun) && rawRun > 0) runId = rawRun;
    const rawMode = sp.get('mode')?.trim().toLowerCase();
    if (rawMode === 'manual' || rawMode === 'browse') {
      modeParam = rawMode;
    }
    subParam = normalizeSettingsSub(sp.get('sub') ?? undefined);
  }
  const tab = tabPart.trim().toLowerCase();

  switch (clean) {
    case '':
    case 'overview':
      return { page: 'overview' };

    case 'scraper':
      if (tab === 'sources' || tab === 'translate' || tab === 'media' || tab === 'search') {
        return { page: 'scraper', tab };
      }
      if (tab === 'openapi') {
        return { page: 'settings', tab: 'security', settingsSub: 'openapi' };
      }
      return { page: 'scraper', tab: 'sources' };
    case 'scrape':
    case 'lab-search':
      return { page: 'scraper', tab: 'search' };
    case 'metatube':
      return { page: 'scraper', tab: 'sources' };

    case 'organize':
    case 'auto-organize':
    case 'auto':
      if (tab === 'routes') {
        return { page: 'organize', tab: 'routes' };
      }
      if (tab === 'schedule') {
        return { page: 'organize', tab: 'run' };
      }
      if (tab === 'article') {
        return { page: 'organize', tab: 'article' };
      }
      if (tab === 'manual' || tab === 'inbox:manual') {
        return { page: 'organize', tab: 'inbox', inboxSubView: 'manual' };
      }
      if (tab === 'inbox') {
        return {
          page: 'organize',
          tab: 'inbox',
          inboxSubView: modeParam === 'manual' ? 'manual' : 'browse',
        };
      }
      if (tab === 'runs') {
        return { page: 'organize', tab: 'runs' };
      }
      return { page: 'organize', tab: 'run' };
    case 'article':
      return { page: 'organize', tab: 'article' };
    case 'inbox':
      if (tab === 'queue') return { page: 'review' };
      if (tab === 'blacklist') return { page: 'rules', tab: 'blacklist' };
      if (tab === 'learn') {
        return { page: 'rules', tab: 'learning', rulesSubView: 'learn' };
      }
      if (tab === 'manual') {
        return { page: 'organize', tab: 'inbox', inboxSubView: 'manual' };
      }
      return { page: 'organize', tab: 'inbox', inboxSubView: 'browse' };
    case 'manual':
    case 'manual-organize':
      return { page: 'organize', tab: 'inbox', inboxSubView: 'manual' };
    case 'upload':
    case 'inbox-browse':
      return { page: 'organize', tab: 'inbox', inboxSubView: 'browse' };

    case 'review':
    case 'inbox-queue':
    case 'workbench':
      return { page: 'review' };

    case 'offline':
    case 'downloads':
    case 'download':
    case 'offline-tasks':
      return { page: 'offline' };

    case 'library':
      if (tab === 'actors') return { page: 'actors' };
      if (tab === 'backfill') return { page: 'maintenance', tab: 'backfill' };
      if (tab === 'kurakeep' || tab === 'history') {
        return { page: 'library', tab: 'history' };
      }
      return {
        page: 'library',
        tab: LIBRARY_TABS.has(tab as LibraryTabId) ? (tab as LibraryTabId) : 'posters',
      };
    case 'history':
      return { page: 'library', tab: 'history' };

    case 'subtitles':
    case 'subtitle':
      return {
        page: 'subtitles',
        tab:
          tab === 'missing' || tab === 'sources' || tab === 'settings'
            ? (tab as SubtitleTabId)
            : 'search',
      };

    case 'actors':
      return { page: 'actors' };

    case 'maintenance': {
      if (tab === 'strm') {
        return { page: 'strm', tab: 'sync' };
      }
      const resolvedTab = normalizeMaintenanceTab(tab, 'backfill');
      if (
        resolvedTab === 'cleanup' &&
        (tab === 'deadlinks' || tab === 'cleanup:deadlinks')
      ) {
        return { page: 'maintenance', tab: 'cleanup', cleanupTab: 'deadlinks' };
      }
      if (
        resolvedTab === 'cleanup' &&
        (tab === 'duplicates' || tab === 'cleanup:duplicates')
      ) {
        return { page: 'maintenance', tab: 'cleanup', cleanupTab: 'duplicates' };
      }
      return { page: 'maintenance', tab: resolvedTab };
    }
    case 'governance': {
      if (tab === 'strm') {
        return { page: 'strm', tab: 'sync' };
      }
      const resolvedTab = normalizeMaintenanceTab(tab, 'replacement');
      if (
        resolvedTab === 'cleanup' &&
        (tab === 'deadlinks' || tab === 'cleanup:deadlinks')
      ) {
        return { page: 'maintenance', tab: 'cleanup', cleanupTab: 'deadlinks' };
      }
      if (
        resolvedTab === 'cleanup' &&
        (tab === 'duplicates' || tab === 'cleanup:duplicates')
      ) {
        return { page: 'maintenance', tab: 'cleanup', cleanupTab: 'duplicates' };
      }
      return { page: 'maintenance', tab: resolvedTab };
    }
    case 'gov-duplicates':
      return { page: 'maintenance', tab: 'cleanup', cleanupTab: 'duplicates' };
    case 'gov-deadlinks':
      return { page: 'maintenance', tab: 'cleanup', cleanupTab: 'deadlinks' };
    case 'gov-replacement':
      return { page: 'maintenance', tab: 'replacement' };
    case 'gov-rewash':
      return { page: 'maintenance', tab: 'rewash' };
    case 'strm':
      if (tab === 'config') {
        return { page: 'strm', tab: 'config' };
      }
      if (tab === 'files') {
        return { page: 'strm', tab: 'files' };
      }
      return { page: 'strm', tab: 'sync' };
    case 'gov-emby':
      return { page: 'maintenance', tab: 'emby' };

    case 'explorer':
      return { page: 'explorer' };

    case 'rules': {
      const resolvedTab = normalizeRulesTab(tab);
      if (tab === 'aliases') {
        return { page: 'rules', tab: 'learning', rulesSubView: 'aliases' };
      }
      if (tab === 'learn') {
        return { page: 'rules', tab: 'learning', rulesSubView: 'learn' };
      }
      return { page: 'rules', tab: resolvedTab };
    }
    case 'sandbox':
    case 'lab':
      if (tab === 'search') return { page: 'scraper', tab: 'search' };
      if (tab === 'replay') return { page: 'rules', tab: 'replay' };
      if (tab === 'aliases') {
        return { page: 'rules', tab: 'learning', rulesSubView: 'aliases' };
      }
      return { page: 'rules', tab: normalizeRulesTab(tab) };
    case 'lab-sandbox':
      return { page: 'rules', tab: 'sandbox' };
    case 'naming':
      return { page: 'rules', tab: tab === 'blacklist' ? 'blacklist' : 'words' };
    case 'inbox-blacklist':
      return { page: 'rules', tab: 'blacklist' };
    case 'rules-words':
      return { page: 'rules', tab: 'words' };
    case 'rules-replay':
      return { page: 'rules', tab: 'replay' };
    case 'learning':
    case 'rules-learn':
      return { page: 'rules', tab: 'learning', rulesSubView: 'learn' };
    case 'rules-aliases':
      return { page: 'rules', tab: 'learning', rulesSubView: 'aliases' };

    case 'ops':
    case 'logs':
    case 'activity': {
      const resolvedTab = normalizeOpsTab(tab, 'logs');
      return {
        page: 'ops',
        tab: resolvedTab,
        ...(resolvedTab === 'logs' && runId ? { runId } : {}),
      };
    }
    case 'health':
      return { page: 'ops', tab: tab === 'backup' ? 'backup' : 'health' };
    case 'ops-logs':
      return { page: 'ops', tab: 'logs' };
    case 'ops-runs':
      return { page: 'ops', tab: 'runs' };
    case 'ops-health':
      return { page: 'ops', tab: 'health' };
    case 'ops-backup':
      return { page: 'ops', tab: 'backup' };
    case 'tasks':
      return {
        page: 'ops',
        tab: tab === 'live' || tab === 'logs' ? 'logs' : 'runs',
      };

    case 'settings':
      if (tab === 'storage' && subParam === 'routes') {
        return { page: 'organize', tab: 'routes' };
      }
      if (tab === 'organize') {
        return subParam === 'article'
          ? { page: 'organize', tab: 'article' }
          : { page: 'organize', tab: 'run' };
      }
      if (tab === 'scraper' || tab === 'engine' || tab === 'metatube') {
        return {
          page: 'scraper',
          tab:
            subParam === 'translate' || subParam === 'media'
              ? subParam
              : 'sources',
        };
      }
      if (tab === 'media') {
        return { page: 'scraper', tab: 'media' };
      }
      if (tab === 'streaming') {
        if (subParam === 'strm') return { page: 'strm', tab: 'config' };
        if (subParam === 'subtitles') return { page: 'subtitles', tab: 'settings' };
        return { page: 'maintenance', tab: 'emby' };
      }
      if (tab === 'emby') {
        return { page: 'maintenance', tab: 'emby' };
      }
      if (tab === 'strm') {
        return { page: 'strm', tab: 'config' };
      }
      if (tab === 'subtitles') {
        return { page: 'subtitles', tab: 'settings' };
      }
      if (tab === 'openapi') {
        return { page: 'settings', tab: 'security', settingsSub: 'openapi' };
      }
      if (tab === 'system') {
        return { page: 'settings', tab: 'security', settingsSub: subParam ?? 'account' };
      }
      if (tab === 'update') {
        return { page: 'settings', tab: 'appearance', settingsSub: 'update' };
      }
      return {
        page: 'settings',
        tab:
          tab === 'notify' || tab === 'security' || tab === 'appearance'
            ? (tab as SettingsTabId)
            : 'storage',
        ...(subParam ? { settingsSub: subParam } : {}),
      };

    case 'set-storage':
      return { page: 'settings', tab: 'storage' };
    case 'set-engine':
      return { page: 'scraper', tab: 'sources' };
    case 'set-media':
      return { page: 'scraper', tab: 'media' };
    case 'set-emby':
      return { page: 'maintenance', tab: 'emby' };
    case 'set-notify':
      return { page: 'settings', tab: 'notify' };
    case 'set-system':
      return { page: 'settings', tab: 'security', settingsSub: 'account' };

    default:
      if (clean.startsWith('set-')) {
        return resolveNavRoute('settings', clean.slice(4));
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
  page: NavPage | string,
  subTab?: NavSubTab | string,
  extra?: Pick<
    ResolvedNavRoute,
    'cleanupTab' | 'rulesSubView' | 'inboxSubView' | 'runId' | 'settingsSub'
  >,
): string {
  const resolved = resolveNavRoute(page, subTab);
  const sec = SECTION_META[resolved.page];
  const cleanupTab = extra?.cleanupTab ?? resolved.cleanupTab;
  const rulesSubView = extra?.rulesSubView ?? resolved.rulesSubView;
  const inboxSubView = extra?.inboxSubView ?? resolved.inboxSubView;
  const runId = extra?.runId ?? resolved.runId;
  const settingsSub = extra?.settingsSub ?? resolved.settingsSub;

  if (resolved.page === 'settings') {
    const tab = resolved.tab ?? 'storage';
    return settingsSub
      ? `#/settings?tab=${tab}&sub=${settingsSub}`
      : `#/settings?tab=${tab}`;
  }

  if (
    resolved.page === 'organize' &&
    resolved.tab === 'inbox' &&
    inboxSubView === 'manual'
  ) {
    return '#/organize?tab=inbox&mode=manual';
  }

  if (
    resolved.page === 'maintenance' &&
    resolved.tab === 'cleanup' &&
    cleanupTab === 'deadlinks'
  ) {
    return '#/maintenance?tab=cleanup&cleanup=deadlinks';
  }
  if (
    resolved.page === 'rules' &&
    resolved.tab === 'learning' &&
    rulesSubView === 'aliases'
  ) {
    return '#/rules?tab=aliases';
  }
  if (resolved.page === 'ops' && resolved.tab === 'logs' && runId) {
    return `#/ops?tab=logs&run=${runId}`;
  }
  if (
    !sec?.tabs ||
    !resolved.tab ||
    resolved.tab === sec.defaultTab
  ) {
    return `#/${resolved.page}`;
  }
  return `#/${resolved.page}?tab=${resolved.tab}`;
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
  activeSubTab?: NavSubTab;
  change: (view: CanonicalNavPage, tab?: NavSubTab) => void;
  variant?: 'rail' | 'dock';
}

function formatBadge(n: number, exact = false): string {
  if (exact) return n.toLocaleString('en-US');
  return n > 99 ? '99+' : String(n);
}

export function Navigation({
  active,
  activeSubTab,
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

  const renderSections = (inSheet: boolean) => (
    <nav className="nav" aria-label={inSheet ? '全部功能目录' : '主导航'}>
      {SIDEBAR_GROUPS.map((group) => {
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
            {group.items.map((item) => {
              const Icon = item.icon;
              const isActive = item.isActive(active, activeSubTab);
              const badge = itemBadge(item.key);
              const showRunDot = item.key === 'organize-run' && isRunning;
              const showOpsDot = item.key === 'ops' && (hasOpsError || isRunning);
              const showSetDot = item.key === 'settings' && showSettingsDot;
              const hasTail = badge.count > 0 || showRunDot || showOpsDot || showSetDot;

              return (
                <button
                  key={item.key}
                  type="button"
                  data-testid={item.testId}
                  title={item.label}
                  aria-label={item.label}
                  className={`nav-item${isActive ? ' active' : ''}`}
                  aria-current={isActive ? 'page' : undefined}
                  onClick={() => {
                    change(item.page, item.tab);
                    if (inSheet) setMoreOpen(false);
                  }}
                >
                  <span className="nav-main">
                    <Icon aria-hidden="true" />
                    <span className="nav-text">{item.label}</span>
                  </span>
                  {hasTail ? (
                    <span className="nav-tail">
                      {badge.count > 0 ? (
                        <span
                          className={`nav-badge${badge.warn ? ' is-warn' : badge.info ? ' is-info' : ''}`}
                          data-testid={`nav-badge-${item.page}`}
                        >
                          {formatBadge(badge.count, badge.exact)}
                        </span>
                      ) : null}
                      {showRunDot ? (
                        <span className="nav-dot is-live" aria-label="整理运行中" />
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
    const dockItems: ReadonlyArray<{
      key: CanonicalNavPage;
      tab?: NavSubTab;
      label: string;
      icon: LucideIcon;
      isActive: boolean;
      badge?: number;
      warn?: boolean;
      liveDot?: boolean;
    }> = [
      {
        key: 'overview',
        label: '概览',
        icon: LayoutDashboard,
        isActive: active === 'overview' && !moreOpen,
      },
      {
        key: 'organize',
        tab: 'run',
        label: '整理',
        icon: Zap,
        isActive: active === 'organize' && !moreOpen,
        badge: pendingCount,
        warn: pendingCount > 0,
        liveDot: isRunning,
      },
      {
        key: 'library',
        label: '媒体库',
        icon: Clapperboard,
        isActive: active === 'library' && !moreOpen,
      },
      {
        key: 'scraper',
        tab: 'sources',
        label: '刮削',
        icon: Sparkles,
        isActive: (active === 'scraper' || active === 'rules') && !moreOpen,
      },
    ];

    const inMainDock = dockItems.some((item) => item.key === active);
    const moreBadgeCount = govAlertCount;
    const hasMoreDot =
      offlineActiveCount > 0 || learnCount > 0 || hasOpsError || showSettingsDot;

    return (
      <>
        <nav className="dock" aria-label="移动端主导航">
          {dockItems.map(({ key, tab, label, icon: Icon, isActive, badge, warn, liveDot }) => (
            <button
              key={key}
              type="button"
              data-testid={`dock-${key}`}
              aria-label={label}
              className={`dock-item${isActive ? ' active' : ''}`}
              aria-current={isActive ? 'page' : undefined}
              onClick={() => {
                setMoreOpen(false);
                change(key, tab);
              }}
            >
              <Icon aria-hidden="true" />
              <span>{label}</span>
              {badge && badge > 0 ? (
                <span className={`nav-badge${warn ? ' is-warn' : ''}`}>
                  {formatBadge(badge)}
                </span>
              ) : liveDot ? (
                <span className="nav-dot is-live" aria-label="任务运行中" />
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
            ) : hasMoreDot ? (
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
