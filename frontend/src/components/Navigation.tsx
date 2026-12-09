import {
  Activity,
  Clapperboard,
  FlaskConical,
  FolderOpen,
  Inbox,
  LayoutDashboard,
  Settings,
  type LucideIcon,
} from 'lucide-react';
import type { NavPage } from '../types/api';

/** 导航项 id（与新版 NavPage 取值一致） */
export type NavigationView =
  | 'overview'
  | 'inbox'
  | 'library'
  | 'explorer'
  | 'lab'
  | 'activity'
  | 'settings';

export interface NavItemDef {
  id: NavigationView;
  name: string;
  /** 底部 Dock 的短标签 */
  short: string;
  icon: LucideIcon;
}

export interface NavGroupDef {
  label: string;
  items: readonly NavItemDef[];
}

/** 三组导航：日常 / 媒体与云盘 / 工具与系统 */
export const NAV_GROUPS: readonly NavGroupDef[] = [
  {
    label: '日常',
    items: [
      { id: 'overview', name: '概览', short: '概览', icon: LayoutDashboard },
      { id: 'inbox', name: '待整理', short: '待整理', icon: Inbox },
    ],
  },
  {
    label: '媒体与云盘',
    items: [
      { id: 'library', name: '影视媒体库', short: '媒体库', icon: Clapperboard },
      { id: 'explorer', name: '云盘浏览器', short: '云盘', icon: FolderOpen },
    ],
  },
  {
    label: '工具与系统',
    items: [
      { id: 'lab', name: '刮削实验室', short: '实验室', icon: FlaskConical },
      { id: 'activity', name: '日志与体检', short: '日志', icon: Activity },
      { id: 'settings', name: '设置', short: '设置', icon: Settings },
    ],
  },
];

export const NAV_ITEMS: readonly NavItemDef[] = NAV_GROUPS.flatMap(
  (group) => group.items,
);

export const NAV_TITLES: Record<NavigationView, string> = Object.fromEntries(
  NAV_ITEMS.map((item) => [item.id, item.name]),
) as Record<NavigationView, string>;

/** 旧 NavPage 值（history / sandbox / logs）映射到新导航项，供高亮使用 */
export function toNavigationView(page: NavPage): NavigationView {
  switch (page) {
    case 'history':
      return 'library';
    case 'sandbox':
      return 'lab';
    case 'logs':
      return 'activity';
    default:
      return page;
  }
}

export interface NavigationProps {
  active: NavPage;
  change: (view: NavPage) => void;
  variant?: 'rail' | 'dock';
  /** 「待整理」数字角标 */
  pendingCount?: number;
  /** 有可用更新：设置项显示提示点 */
  hasUpdate?: boolean;
  /** 设置提醒（默认密码等）：设置项显示提示点 */
  hasSettingsAlert?: boolean;
  /** 任务运行中：「日志与体检」显示脉冲点 */
  isRunning?: boolean;
}

export function Navigation({
  active,
  change,
  variant = 'rail',
  pendingCount = 0,
  hasUpdate = false,
  hasSettingsAlert = false,
  isRunning = false,
}: NavigationProps) {
  const current = toNavigationView(active);
  const showSettingsDot = hasUpdate || hasSettingsAlert;

  const renderTail = (id: NavigationView) => (
    <>
      {id === 'inbox' && pendingCount > 0 ? (
        <span className="nav-badge">{pendingCount > 99 ? '99+' : pendingCount}</span>
      ) : null}
      {id === 'activity' && isRunning ? (
        <span className="nav-dot is-live" aria-label="任务运行中" />
      ) : null}
      {id === 'settings' && showSettingsDot ? (
        <span className="nav-dot" aria-label="有设置提醒或可用更新" />
      ) : null}
    </>
  );

  if (variant === 'dock') {
    return (
      <nav className="dock" aria-label="主导航">
        {NAV_ITEMS.map(({ id, short, icon: Icon }) => (
          <button
            key={id}
            type="button"
            data-testid={`dock-${id}`}
            className={`dock-item${current === id ? ' active' : ''}`}
            aria-current={current === id ? 'page' : undefined}
            onClick={() => change(id)}
          >
            <Icon aria-hidden="true" />
            <span>{short}</span>
            {renderTail(id)}
          </button>
        ))}
      </nav>
    );
  }

  return (
    <nav className="nav" aria-label="主导航">
      {NAV_GROUPS.map((group) => (
        <div className="nav-group" key={group.label}>
          <div className="nav-label">{group.label}</div>
          {group.items.map(({ id, name, icon: Icon }) => (
            <button
              key={id}
              type="button"
              data-testid={`nav-${id}`}
              className={`nav-item${current === id ? ' active' : ''}`}
              aria-current={current === id ? 'page' : undefined}
              onClick={() => change(id)}
            >
              <span className="nav-main">
                <Icon aria-hidden="true" />
                <span className="nav-text">{name}</span>
              </span>
              {renderTail(id)}
            </button>
          ))}
        </div>
      ))}
    </nav>
  );
}
