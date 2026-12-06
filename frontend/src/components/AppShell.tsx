import { useState, type ReactNode } from 'react';
import {
  Activity,
  AlertTriangle,
  ArrowUpCircle,
  FlaskConical,
  History,
  Inbox,
  LayoutDashboard,
  LogOut,
  Menu,
  Moon,
  Play,
  Settings,
  SlidersHorizontal,
  Square,
  Sun,
  TestTube2,
  X,
} from 'lucide-react';
import type { ThemeMode } from '../hooks/useTheme';
import { phaseLabel } from '../lib/format';
import type {
  NavPage,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
} from '../types/api';
import { Badge, Button } from '../components/ui';

interface AppShellProps {
  currentPage: NavPage;
  onNavigate: (page: NavPage) => void;
  status: SystemStatus | null;
  pendingCount: number;
  sseConnected: boolean;
  defaultPassword: boolean;
  theme: ThemeMode;
  onToggleTheme: () => void;
  onTriggerRun: (dryRun: boolean) => Promise<void>;
  onCancelRun: () => Promise<void>;
  onLogout: () => Promise<void>;
  versionInfo: SystemVersionInfo | null;
  updateCheck: UpdateCheckResponse | null;
  onOpenUpdate: () => void;
  children: ReactNode;
}

interface NavItem {
  id: NavPage;
  label: string;
  desc: string;
  Icon: typeof LayoutDashboard;
}

const NAV_ITEMS: NavItem[] = [
  { id: 'overview', label: '总览仪表盘', desc: '状态与入库趋势', Icon: LayoutDashboard },
  { id: 'workbench', label: '待确认工作台', desc: '预演与刮削纠偏', Icon: Inbox },
  { id: 'tasks', label: '实时任务与日志', desc: 'SSE 进度与审计流', Icon: Activity },
  { id: 'sandbox', label: '规则与刮削沙盒', desc: '批量命名与匹配测试', Icon: FlaskConical },
  { id: 'history', label: '入库历史审计', desc: '全量记录与导出', Icon: History },
  { id: 'rules', label: '模板、分片与词表', desc: '命名规则与国产词库', Icon: SlidersHorizontal },
  { id: 'settings', label: '系统设置', desc: '存储、目录与风控', Icon: Settings },
];

export function AppShell({
  currentPage,
  onNavigate,
  status,
  pendingCount,
  sseConnected,
  defaultPassword,
  theme,
  onToggleTheme,
  onTriggerRun,
  onCancelRun,
  onLogout,
  versionInfo,
  updateCheck,
  onOpenUpdate,
  children,
}: AppShellProps) {
  const [mobileOpen, setMobileOpen] = useState(false);
  const [confirmLive, setConfirmLive] = useState(false);
  const [busyAction, setBusyAction] = useState<'dry' | 'live' | 'cancel' | null>(null);

  const isRunning = Boolean(status?.running);
  const progressText =
    isRunning && status && status.total > 0
      ? `${status.processed}/${status.total}`
      : null;

  const handleRunClick = async (dryRun: boolean) => {
    if (!dryRun && !confirmLive) {
      setConfirmLive(true);
      return;
    }
    setConfirmLive(false);
    setBusyAction(dryRun ? 'dry' : 'live');
    try {
      await onTriggerRun(dryRun);
    } finally {
      setBusyAction(null);
    }
  };

  const handleCancelClick = async () => {
    setBusyAction('cancel');
    try {
      await onCancelRun();
    } finally {
      setBusyAction(null);
    }
  };

  const sidebarContent = (
    <div className="flex h-full flex-col">
      <div className="flex h-14 items-center justify-between border-b border-[var(--border-subtle)] px-4">
        <button
          type="button"
          onClick={() => {
            onNavigate('overview');
            setMobileOpen(false);
          }}
          className="flex items-center gap-2.5 text-left"
        >
          <span className="flex h-8 w-8 items-center justify-center rounded-lg bg-[var(--brand-solid)] text-xs font-bold text-[var(--on-solid)]">
            蔵
          </span>
          <div>
            <div className="text-sm font-semibold tracking-tight text-[var(--text-primary)]">
              KuraKeep
            </div>
            <div className="text-[11px] text-[var(--text-muted)]">
              {status?.backend ? `后端 ${status.backend.toUpperCase()}` : '云端媒体整理'}
            </div>
          </div>
        </button>
        <button
          type="button"
          onClick={() => setMobileOpen(false)}
          aria-label="关闭菜单"
          className="rounded-lg p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] lg:hidden"
        >
          <X className="h-4 w-4" />
        </button>
      </div>

      <nav className="flex-1 space-y-1 overflow-y-auto p-3" aria-label="主导航">
        {NAV_ITEMS.map(({ id, label, desc, Icon }) => {
          const active = currentPage === id;
          return (
            <button
              key={id}
              type="button"
              onClick={() => {
                onNavigate(id);
                setMobileOpen(false);
              }}
              className={`group flex w-full items-center justify-between gap-2.5 rounded-lg border px-3 py-2.5 text-left transition-colors ${
                active
                  ? 'border-[var(--brand-soft-border)] bg-[var(--brand-soft)] text-[var(--brand)]'
                  : 'border-transparent text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]'
              }`}
            >
              <span className="flex min-w-0 items-center gap-2.5">
                <Icon className="h-4 w-4 shrink-0" />
                <span className="min-w-0">
                  <span
                    className={`block truncate text-sm ${
                      active ? 'font-semibold' : 'font-medium'
                    }`}
                  >
                    {label}
                  </span>
                  <span className="block truncate text-[11px] opacity-75">{desc}</span>
                </span>
              </span>
              {id === 'workbench' && pendingCount > 0 ? (
                <Badge variant="coral-solid" className="tabular-nums">
                  {pendingCount}
                </Badge>
              ) : null}
              {id === 'tasks' && isRunning ? (
                <span
                  className="h-2 w-2 shrink-0 rounded-full bg-[var(--brand)]"
                  title="任务运行中"
                />
              ) : null}
            </button>
          );
        })}
      </nav>

      <div className="border-t border-[var(--border-subtle)] p-3">
        <div className="kk-card-subtle space-y-1.5 px-3 py-2.5 text-xs">
          <div className="flex items-center justify-between">
            <span className="text-[var(--text-muted)]">事件通道</span>
            <span className="flex items-center gap-1.5 font-medium text-[var(--text-secondary)]">
              <span
                className={`h-2 w-2 rounded-full ${
                  sseConnected ? 'bg-[var(--ok)]' : 'bg-[var(--warn)]'
                }`}
              />
              {sseConnected ? 'SSE 实时' : '轮询兜底'}
            </span>
          </div>
          <div className="flex items-center justify-between">
            <span className="text-[var(--text-muted)]">默认模式</span>
            <span className="font-medium text-[var(--text-secondary)]">
              {status?.dry_run ?? true ? '干跑 Dry-Run' : '正式入库'}
            </span>
          </div>
          <div className="flex items-center justify-between border-t border-[var(--border-subtle)] pt-1.5">
            <span className="font-mono text-[11px] text-[var(--text-muted)]">
              {versionInfo?.current.short_commit && versionInfo.current.short_commit !== 'none'
                ? `${versionInfo.current.version}`
                : versionInfo?.current.version || 'dev'}
            </span>
            <button
              type="button"
              onClick={() => {
                setMobileOpen(false);
                onOpenUpdate();
              }}
              className={`inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium transition-colors ${
                updateCheck?.update_available
                  ? 'bg-[var(--coral-soft)] text-[var(--coral)]'
                  : 'text-[var(--brand)] hover:bg-[var(--bg-hover)]'
              }`}
            >
              {updateCheck?.update_available ? (
                <span className="h-1.5 w-1.5 rounded-full bg-[var(--coral)]" />
              ) : (
                <ArrowUpCircle className="h-3 w-3" />
              )}
              {updateCheck?.update_available ? '发现新版本' : '检查更新'}
            </button>
          </div>
        </div>
      </div>
    </div>
  );

  return (
    <div className="flex min-h-screen bg-[var(--bg-canvas)] text-[var(--text-primary)]">
      {/* Desktop Sidebar */}
      <aside className="hidden w-64 shrink-0 border-r border-[var(--border-subtle)] bg-[var(--bg-surface)] lg:block">
        <div className="sticky top-0 h-screen">{sidebarContent}</div>
      </aside>

      {/* Mobile Drawer Sidebar */}
      {mobileOpen ? (
        <div
          className="fixed inset-0 z-50 flex bg-[var(--scrim)] lg:hidden"
          onClick={() => setMobileOpen(false)}
        >
          <aside
            className="h-full w-72 border-r border-[var(--border-strong)] bg-[var(--bg-surface)]"
            onClick={(e) => e.stopPropagation()}
          >
            {sidebarContent}
          </aside>
        </div>
      ) : null}

      {/* Main Column */}
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="sticky top-0 z-30 flex flex-wrap items-center justify-between gap-3 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-4 py-2.5 lg:px-6">
          <div className="flex items-center gap-2.5">
            <button
              type="button"
              onClick={() => setMobileOpen(true)}
              aria-label="打开导航菜单"
              className="rounded-lg border border-[var(--border-subtle)] p-1.5 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] lg:hidden"
            >
              <Menu className="h-4 w-4" />
            </button>

            <div className="flex items-center gap-2">
              <span
                className={`h-2.5 w-2.5 rounded-full ${
                  isRunning
                    ? 'bg-[var(--brand)]'
                    : status?.last_error
                      ? 'bg-[var(--danger)]'
                      : status?.configured
                        ? 'bg-[var(--ok)]'
                        : 'bg-[var(--warn)]'
                }`}
              />
              <span className="text-xs font-medium text-[var(--text-primary)]">
                {isRunning
                  ? `运行中 · ${phaseLabel(status?.phase ?? '')}${progressText ? ` (${progressText})` : ''}`
                  : status?.configured
                    ? '引擎就绪'
                    : '待配置路由'}
              </span>
              {status && isRunning ? (
                <Badge variant={status.dry_run ? 'warn' : 'coral-solid'} className="tabular-nums">
                  {status.dry_run ? '干跑' : '正式'} · {status.ops_used}/{status.max_ops} 次操作
                </Badge>
              ) : null}
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {isRunning ? (
              <Button
                size="sm"
                variant="danger"
                loading={busyAction === 'cancel'}
                onClick={() => void handleCancelClick()}
              >
                <Square className="h-3.5 w-3.5" />
                安全中止
              </Button>
            ) : (
              <>
                <Button
                  size="sm"
                  variant="secondary"
                  loading={busyAction === 'dry'}
                  disabled={busyAction !== null}
                  onClick={() => void handleRunClick(true)}
                >
                  <TestTube2 className="h-3.5 w-3.5 text-[var(--brand)]" />
                  干跑一轮
                </Button>
                {confirmLive ? (
                  <div className="flex items-center gap-1.5 rounded-lg border border-[var(--coral-soft-border)] bg-[var(--coral-soft)] px-2 py-1">
                    <span className="text-xs font-medium text-[var(--coral)]">
                      确认真实重命名/移动？
                    </span>
                    <Button
                      size="xs"
                      variant="coral"
                      loading={busyAction === 'live'}
                      onClick={() => void handleRunClick(false)}
                    >
                      确认执行
                    </Button>
                    <Button
                      size="xs"
                      variant="ghost"
                      onClick={() => setConfirmLive(false)}
                    >
                      取消
                    </Button>
                  </div>
                ) : (
                  <Button
                    size="sm"
                    variant="primary"
                    loading={busyAction === 'live'}
                    disabled={busyAction !== null}
                    onClick={() => void handleRunClick(false)}
                  >
                    <Play className="h-3.5 w-3.5" />
                    正式运行
                  </Button>
                )}
              </>
            )}

            <Button
              size="sm"
              variant="ghost"
              onClick={onToggleTheme}
              aria-label="切换浅色或深色主题"
              title={theme === 'dark' ? '切换浅色模式' : '切换深色模式'}
            >
              {theme === 'dark' ? (
                <Sun className="h-4 w-4" />
              ) : (
                <Moon className="h-4 w-4" />
              )}
            </Button>

            <Button
              size="sm"
              variant="ghost"
              onClick={() => void onLogout()}
              title="退出登录"
            >
              <LogOut className="h-4 w-4" />
              <span className="hidden sm:inline">登出</span>
            </Button>
          </div>
        </header>

        {defaultPassword || (status && !status.configured) ? (
          <div className="border-b border-[var(--warn-soft-border)] bg-[var(--warn-soft)] px-4 py-2 text-xs lg:px-6">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-[var(--warn)]">
                <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                <span>
                  {defaultPassword
                    ? '安全提示：当前仍在使用默认密码，建议尽快前往设置页修改管理员密码。'
                    : '配置提示：尚未完成存储凭据或收件箱/媒体库路径配置，整理引擎暂无法启动。'}
                </span>
              </div>
              <Button
                size="xs"
                variant="secondary"
                onClick={() => onNavigate('settings')}
              >
                前往系统设置
              </Button>
            </div>
          </div>
        ) : null}

        <main className="mx-auto w-full max-w-7xl flex-1 px-4 py-6 lg:px-6">
          {children}
        </main>
      </div>
    </div>
  );
}
