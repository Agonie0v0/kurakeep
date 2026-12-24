import {
  Bell, CalendarClock, Captions, Cloud, FolderTree, Image, KeyRound, Languages,
  Link2, Palette, RefreshCw, Server, ShieldCheck, Tv, Workflow, type LucideIcon,
} from 'lucide-react';
import type { SettingsSubSectionId } from '../types/api';

function destination(
  group: string, tab: 'storage' | 'organize' | 'scraper' | 'streaming' | 'notify' | 'security' | 'appearance', sub: SettingsSubSectionId | undefined,
  label: string, icon: LucideIcon, keywords: string,
) {
  return { group, tab, sub, label, icon, keywords, key: sub ?? tab, target: sub ? `${tab}&sub=${sub}` : tab };
}

export const settingsDestinations = [
  destination('文件与入库', 'storage', undefined, '存储连接', Cloud, '云盘 本地 CD2 CloudDrive2 115 登录'),
  destination('文件与入库', 'storage', 'routes', '收件箱与分类目录', FolderTree, '路由 目标库 路径'),
  destination('文件与入库', 'organize', 'schedule', '自动整理策略', CalendarClock, '定时 计划 限流 间隔 异常 死链 重复'),
  destination('文件与入库', 'organize', 'article', 'Article 联动', Workflow, '下载 映射'),
  destination('刮削与输出', 'scraper', 'sources', '刮削数据源', Server, '优先级 测速 番号'),
  destination('刮削与输出', 'scraper', 'translate', '翻译与映射', Languages, 'AI DeepL 机翻'),
  destination('刮削与输出', 'scraper', 'media', '文件输出与水印', Image, '封面 海报 剧照 NFO'),
  destination('播放与字幕', 'streaming', 'emby', 'Emby 联动', Tv, '服务器 路径映射 Webhook'),
  destination('播放与字幕', 'streaming', 'strm', 'STRM 与直链', Link2, '302 代理 播放 生成'),
  destination('播放与字幕', 'streaming', 'subtitles', '字幕下载', Captions, '自动下载 字幕源 翻译'),
  destination('通知与接口', 'notify', undefined, '消息通知', Bell, 'Telegram Bark Webhook 轮询'),
  destination('通知与接口', 'security', 'openapi', '对外 API', KeyRound, 'OpenAPI 密钥 Key 限流'),
  destination('账户与系统', 'security', 'account', '账号与密码', ShieldCheck, '管理员 安全 用户名'),
  destination('账户与系统', 'appearance', undefined, '外观与隐私', Palette, '主题 浅色 深色 动效 遮罩'),
  destination('账户与系统', 'appearance', 'update', '版本更新', RefreshCw, 'Docker 升级'),
];
