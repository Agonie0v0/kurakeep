import {
  Bell,
  Cloud,
  KeyRound,
  Palette,
  RefreshCw,
  ShieldCheck,
  type LucideIcon,
} from 'lucide-react';
import type { SettingsSubSectionId } from '../types/api';

export type SlimSettingsTab = 'storage' | 'notify' | 'security' | 'appearance';

function destination(
  group: string,
  tab: SlimSettingsTab,
  sub: SettingsSubSectionId | undefined,
  label: string,
  icon: LucideIcon,
  keywords: string,
) {
  return {
    group,
    tab,
    sub,
    label,
    icon,
    keywords,
    key: sub ?? tab,
    target: sub ? `${tab}&sub=${sub}` : tab,
  };
}

export const settingsDestinations = [
  destination('连接与接口', 'storage', undefined, '存储连接', Cloud, '云盘 本地 CD2 CloudDrive2 115 登录 驱动'),
  destination('连接与接口', 'notify', undefined, '消息通知', Bell, 'Telegram Bark Webhook 轮询 推送'),
  destination('连接与接口', 'security', 'openapi', '对外 API', KeyRound, 'OpenAPI 密钥 Key 限流 Webhook'),
  destination('系统与安全', 'security', 'account', '账号安全', ShieldCheck, '管理员 安全 用户名 密码'),
  destination('系统与安全', 'appearance', undefined, '外观隐私', Palette, '主题 浅色 深色 动效 遮罩 隐私'),
  destination('系统与安全', 'appearance', 'update', '版本更新', RefreshCw, 'Docker 升级 镜像 更新日志'),
] as const;
