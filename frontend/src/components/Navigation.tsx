import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  Clapperboard,
  Download,
  FlaskConical,
  FolderOpen,
  LayoutDashboard,
  Link2,
  ListChecks,
  MoreHorizontal,
  Radar,
  Settings,
  ShieldCheck,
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
  OrganizeTabId,
  RulesTabId,
  ScraperTabId,
  SettingsTabId,
  StrmTabId,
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
    keywords: '概览 工作台 仪表盘 总览 趋势 引擎 快捷入口 overview dashboard',
  },
  {
    id: 'scraper',
    name: '刮削中心',
    icon: Radar,
    keywords:
      '刮削中心 内置多源刮削 融合 番号直搜 URL刮削 翻译 封面 水印 NFO OpenAPI FANZA JAVDB JAVBUS AVBASE FC2 MGS TPDB STASHDB scraper',
    defaultTab: 'sources',
    tabs: [
      {
        id: 'sources',
        label: '数据源与优先级',
        keywords: '数据源 融合 优先级 插件 FANZA JAVDB JAVBUS AVBASE FC2 MGS TPDB STASHDB sources',
      },
      {
        id: 'search',
        label: '番号直搜',
        keywords: '番号直搜 URL刮削 实时预览 NFO 溯源 search',
      },
      {
        id: 'translate',
        label: '翻译与映射',
        keywords: '翻译 AI LLM DeepL Google 演员映射 标签映射 translate',
      },
      {
        id: 'media',
        label: '输出与水印',
        keywords: '封面 海报 剧照 预告片 NFO 水印 4K 8K VR 中字 LTX 自定义水印 media artwork',
      },
      {
        id: 'openapi',
        label: '对外 API',
        keywords: 'OpenAPI 开放接口 API Key 密钥 限流 openapi',
      },
    ],
  },
  {
    id: 'organize',
    name: '整理中心',
    icon: Zap,
    keywords:
      '整理中心 自动整理 手动整理 收件箱 指定目录 Article 联动 路由 分类 调度 计划 运行记录 organize auto inbox manual article',
    defaultTab: 'run',
    tabs: [
      {
        id: 'run',
        label: '自动执行',
        keywords: '自动整理 立即执行 试运行 监控 run',
      },
      {
        id: 'inbox',
        label: '手动整理',
        keywords: '手动整理 收件箱 指定目录 扫描 预览 排队 inbox manual',
      },
      {
        id: 'routes',
        label: '分类路由',
        keywords: '路由 分类 收件箱 目标库 routes categories',
      },
      {
        id: 'schedule',
        label: '定时计划',
        keywords: '定时 调度 静置 限流 退避 查重 schedule',
      },
      {
        id: 'article',
        label: 'Article 联动',
        keywords: 'article 联动 板块 分类 映射 下载 115 CloudDrive2 收件箱',
      },
      {
        id: 'runs',
        label: '运行记录',
        keywords: '批次 运行记录 审计 回滚 runs rollback',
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
      {
        id: 'posters',
        label: '海报墙',
        keywords: '媒体库 海报墙 剧照 4K library',
      },
      {
        id: 'roots',
        label: '索引目录',
        keywords: '索引 根目录 扫描 roots',
      },
      {
        id: 'emby',
        label: 'Emby 媒体库',
        keywords: 'emby 媒体库 浏览',
      },
      {
        id: 'history',
        label: '入库记录',
        keywords: '入库记录 历史 表格 history',
      },
    ],
  },
  {
    id: 'subtitles',
    name: '字幕中心',
    icon: Subtitles,
    keywords:
      '字幕中心 字幕搜索 日区字幕 中文字幕 SubtitleCat 迅雷云字幕 GitHub 本地字幕库 翻译 subtitles',
    defaultTab: 'search',
    tabs: [
      {
        id: 'search',
        label: '全网搜字幕',
        keywords: '番号 搜字幕 下载 预览 翻译',
      },
      {
        id: 'missing',
        label: '日区缺字幕',
        keywords: '日区 缺字幕 批量匹配 补齐',
      },
      {
        id: 'sources',
        label: '数据源状态',
        keywords: '字幕源 连通性 配置',
      },
      {
        id: 'settings',
        label: '字幕设置',
        keywords: '字幕设置 自动下载 自动机翻 迅雷 SubtitleCat GitHub 本地字幕库 硬字幕 -C -UC settings',
      },
    ],
  },
  {
    id: 'actors',
    name: '演员管理',
    icon: Users,
    keywords: '演员 档案 重名 合并 别名 头像 补齐 Emby 同步 actors',
  },
  {
    id: 'strm',
    name: 'STRM 与直链',
    icon: Link2,
    keywords: 'strm 302 直链 播放 签名 代理 同步 增量 索引 云盘 孤儿 字幕',
    defaultTab: 'sync',
    tabs: [
      {
        id: 'sync',
        label: '同步与状态',
        keywords: 'strm 同步 增量 索引 云盘 孤儿 字幕 缓存 sync status',
      },
      {
        id: 'config',
        label: '生成与 302 配置',
        keywords: 'strm 配置 302 代理 签名 密钥 前缀 映射 预览 测链 config',
      },
    ],
  },
  {
    id: 'maintenance',
    name: '补齐与洗版',
    icon: ShieldCheck,
    keywords: '补齐 缺失 智能洗版 重复文件 死链 清理 二次洗版 Emby maintenance governance replacement backfill',
    defaultTab: 'backfill',
    tabs: [
      {
        id: 'backfill',
        label: '缺失补齐',
        keywords: '补齐 缺失 海报 剧照 NFO 字幕 backfill',
      },
      {
        id: 'replacement',
        label: '智能洗版',
        keywords: '洗版 升级 画质 回收 恢复 replacement',
      },
      {
        id: 'cleanup',
        label: '重复与死链',
        keywords: '查重 重复文件 去重 指纹 失效 链接 strm 巡检 duplicates deadlinks cleanup',
      },
      {
        id: 'rewash',
        label: '二次洗版',
        keywords: '重新清洗 批量重命名 存量 rewash',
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
    name: '云盘浏览',
    icon: FolderOpen,
    keywords: '云盘浏览 文件浏览 本地目录 目录 CD2 115 垃圾清理 explorer',
  },
  {
    id: 'rules',
    name: '规则与测试',
    icon: FlaskConical,
    keywords: '规则测试 编号测试 沙盒 命名规则 词表 别名学习 黑名单 队列回放 sandbox naming learning blacklist replay',
    defaultTab: 'sandbox',
    tabs: [
      {
        id: 'sandbox',
        label: '编号测试',
        keywords: '沙盒 批量测试 分流 洗名 sandbox',
      },
      {
        id: 'words',
        label: '识别词与命名',
        keywords: '命名模板 广告词 技术词 括号词 繁简 rules words',
      },
      {
        id: 'learning',
        label: '别名学习',
        keywords: '修正 学习 候选 采纳 标题别名 规范名 映射 learn aliases',
      },
      {
        id: 'blacklist',
        label: '黑名单',
        keywords: '屏蔽 域名 发布组 拦截 blocked_sources blacklist',
      },
      {
        id: 'replay',
        label: '队列回放',
        keywords: '回放 模拟 差异 历史对比 diff replay',
      },
    ],
  },
  {
    id: 'ops',
    name: '运维与日志',
    icon: Terminal,
    keywords: '运维 日志 SSE 运行记录 批次 回滚 体检 诊断 FFmpeg 备份 快照 恢复 ops logs runs health backup',
    defaultTab: 'logs',
    tabs: [
      {
        id: 'logs',
        label: '实时日志',
        keywords: '日志 SSE 排查 logs',
      },
      {
        id: 'runs',
        label: '运行记录',
        keywords: '批次 任务 审计 有限回滚 rollback runs',
      },
      {
        id: 'health',
        label: '系统体检',
        keywords: '全链路体检 诊断 连通性 FFmpeg health',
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
    keywords: '系统设置 存储 云盘 分类 通知 Emby 外观 主题 账号 安全 更新 settings',
    defaultTab: 'storage',
    tabs: [
      {
        id: 'storage',
        label: '云盘与分类',
        keywords: 'CD2 115 本地目录 收件箱 路径 分类 storage',
      },
      {
        id: 'notify',
        label: '通知与 Emby',
        keywords: '通知 Telegram Bark Webhook 长轮询 emby 路径映射 API 刷新延迟',
      },
      {
        id: 'appearance',
        label: '主题与外观',
        keywords: '主题 琉璃 浅色 暗夜 透明度 隐私模式 appearance',
      },
      {
        id: 'system',
        label: '账号与版本',
        keywords: '账号 用户名 密码 Docker 自更新 system',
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
  id: 'workbench' | 'ingest' | 'media' | 'system';
  label: string;
  sectionIds: readonly CanonicalNavPage[];
}

export const NAV_GROUPS: readonly NavGroupDef[] = [
  {
    id: 'workbench',
    label: '工作台',
    sectionIds: ['overview'],
  },
  {
    id: 'ingest',
    label: '刮削与整理',
    sectionIds: ['scraper', 'organize', 'review', 'offline'],
  },
  {
    id: 'media',
    label: '媒体管理',
    sectionIds: ['library', 'subtitles', 'actors', 'strm', 'maintenance', 'explorer'],
  },
  {
    id: 'system',
    label: '规则与系统',
    sectionIds: ['rules', 'ops', 'settings'],
  },
];

const SECTION_GROUP_LABEL: Record<CanonicalNavPage, string> = Object.fromEntries(
  NAV_GROUPS.flatMap((g) => g.sectionIds.map((id) => [id, g.label])),
) as Record<CanonicalNavPage, string>;

export function getSectionGroupLabel(page: CanonicalNavPage): string {
  return SECTION_GROUP_LABEL[page] ?? '工作台';
}

export interface ResolvedNavRoute {
  page: CanonicalNavPage;
  tab?: NavSubTab;
  cleanupTab?: CleanupTabId;
  rulesSubView?: 'learn' | 'aliases';
  inboxSubView?: 'browse' | 'manual';
  runId?: number;
}

const SCRAPER_TABS = new Set<ScraperTabId>(['search', 'sources', 'translate', 'media', 'openapi']);
const ORGANIZE_TABS = new Set<OrganizeTabId>(['run', 'inbox', 'routes', 'schedule', 'article', 'runs']);
const LIBRARY_TABS = new Set<LibraryTabId>(['posters', 'roots', 'emby', 'history']);
const SUBTITLE_TABS = new Set<SubtitleTabId>(['search', 'missing', 'sources', 'settings']);
const STRM_TABS = new Set<StrmTabId>(['sync', 'config']);
const MAINTENANCE_TABS = new Set<MaintenanceTabId>(['backfill', 'replacement', 'cleanup', 'rewash', 'emby']);
const RULES_TABS = new Set<RulesTabId>(['sandbox', 'words', 'learning', 'blacklist', 'replay']);
const OPS_TABS = new Set<OpsTabId>(['logs', 'runs', 'health', 'backup']);
const SETTINGS_DISPLAY_TABS = new Set<SettingsTabId>(['storage', 'notify', 'appearance', 'system']);

function normalizeScraperTab(tab: string): ScraperTabId {
  return SCRAPER_TABS.has(tab as ScraperTabId) ? (tab as ScraperTabId) : 'sources';
}

function normalizeOrganizeTab(tab: string): OrganizeTabId {
  return ORGANIZE_TABS.has(tab as OrganizeTabId) ? (tab as OrganizeTabId) : 'run';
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
  return RULES_TABS.has(tab as RulesTabId) ? (tab as RulesTabId) : 'sandbox';
}

function normalizeOpsTab(tab: string, fallback: OpsTabId = 'logs'): OpsTabId {
  if (tab === 'live') return 'logs';
  return OPS_TABS.has(tab as OpsTabId) ? (tab as OpsTabId) : fallback;
}

/** 将规范和旧版链接解析为当前板块及子页签。 */
export function resolveNavRoute(
  page: NavPage | string,
  subTab?: string,
): ResolvedNavRoute {
  const clean = (page || '').trim().toLowerCase();
  const rawSub = (subTab || '').trim();
  let tabPart = rawSub;
  let runId: number | undefined;
  let modeParam: 'browse' | 'manual' | undefined;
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
  }
  const tab = tabPart.trim().toLowerCase();

  switch (clean) {
    case '':
    case 'overview':
      return { page: 'overview' };

    case 'scraper':
      return { page: 'scraper', tab: normalizeScraperTab(tab) };
    case 'scrape':
    case 'lab-search':
      return { page: 'scraper', tab: 'search' };
    case 'metatube':
      return { page: 'scraper', tab: 'sources' };

    case 'organize':
    case 'auto-organize':
    case 'auto':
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
      return { page: 'organize', tab: normalizeOrganizeTab(tab) };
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
        tab: SUBTITLE_TABS.has(tab as SubtitleTabId) ? (tab as SubtitleTabId) : 'search',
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
      return {
        page: 'strm',
        tab: STRM_TABS.has(tab as StrmTabId) ? (tab as StrmTabId) : 'sync',
      };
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
      if (tab === 'engine' || tab === 'scraper' || tab === 'metatube') {
        return { page: 'scraper', tab: 'sources' };
      }
      if (tab === 'media') {
        return { page: 'scraper', tab: 'media' };
      }
      if (tab === 'emby' || tab === 'notify') {
        return { page: 'settings', tab: 'notify' };
      }
      if (tab === 'security' || tab === 'update' || tab === 'system') {
        return { page: 'settings', tab: 'system' };
      }
      return {
        page: 'settings',
        tab: SETTINGS_DISPLAY_TABS.has(tab as SettingsTabId)
          ? (tab as SettingsTabId)
          : 'storage',
      };

    case 'set-storage':
      return { page: 'settings', tab: 'storage' };
    case 'set-engine':
      return { page: 'scraper', tab: 'sources' };
    case 'set-media':
      return { page: 'scraper', tab: 'media' };
    case 'set-notify':
    case 'set-emby':
      return { page: 'settings', tab: 'notify' };
    case 'set-system':
      return { page: 'settings', tab: 'system' };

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
  extra?: Pick<ResolvedNavRoute, 'cleanupTab' | 'rulesSubView' | 'inboxSubView' | 'runId'>,
): string {
  const resolved = resolveNavRoute(page, subTab);
  const sec = SECTION_META[resolved.page];
  const cleanupTab = extra?.cleanupTab ?? resolved.cleanupTab;
  const rulesSubView = extra?.rulesSubView ?? resolved.rulesSubView;
  const inboxSubView = extra?.inboxSubView ?? resolved.inboxSubView;
  const runId = extra?.runId ?? resolved.runId;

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
  // 设置页签对应长页面中的分区，默认的存储区也需要明确保留在链接中。
  if (
    !sec?.tabs ||
    !resolved.tab ||
    (resolved.page !== 'settings' && resolved.tab === sec.defaultTab)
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
              const hasTail = badge.count > 0 || showOpsDot || showSetDot;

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
        label: '刮削',
        icon: Radar,
        isActive: active === 'scraper' && !moreOpen,
      },
    ];

    const inMainDock = dockItems.some((item) => item.key === active);
    const moreBadgeCount = govAlertCount;
    const hasMoreDot =
      offlineActiveCount > 0 || learnCount > 0 || hasOpsError || showSettingsDot;

    return (
      <>
        <nav className="dock" aria-label="移动端主导航">
          {dockItems.map(({ key, label, icon: Icon, isActive, badge, warn, liveDot }) => (
            <button
              key={key}
              type="button"
              data-testid={`dock-${key}`}
              aria-label={SECTION_META[key].name}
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
