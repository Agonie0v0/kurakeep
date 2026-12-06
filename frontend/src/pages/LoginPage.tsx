import { useState, type FormEvent } from 'react';
import { Eye, EyeOff, KeyRound, Lock, Moon, ShieldAlert, Sun } from 'lucide-react';
import { api } from '../lib/api';
import type { ThemeMode } from '../hooks/useTheme';
import { Button } from '../components/ui';

interface LoginPageProps {
  defaultPassword: boolean;
  theme: ThemeMode;
  onToggleTheme: () => void;
  onLoginSuccess: (goToSettings: boolean) => void;
}

export function LoginPage({
  defaultPassword,
  theme,
  onToggleTheme,
  onLoginSuccess,
}: LoginPageProps) {
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  const submitLogin = async (goToSettings: boolean) => {
    if (!password.trim()) {
      setError('请输入管理密码');
      return;
    }
    setSubmitting(true);
    setError('');
    try {
      await api.login(password);
      onLoginSuccess(goToSettings);
    } catch (err) {
      setError(err instanceof Error ? err.message : '登录失败，请检查密码');
    } finally {
      setSubmitting(false);
    }
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    void submitLogin(false);
  };

  return (
    <div className="relative flex min-h-screen flex-col items-center justify-center bg-[var(--bg-canvas)] px-4 py-10">
      <div className="fixed top-4 right-4">
        <Button
          variant="secondary"
          size="sm"
          onClick={onToggleTheme}
          aria-label="切换主题"
        >
          {theme === 'dark' ? (
            <>
              <Sun className="h-3.5 w-3.5" />
              浅色模式
            </>
          ) : (
            <>
              <Moon className="h-3.5 w-3.5" />
              深色模式
            </>
          )}
        </Button>
      </div>

      <div className="kk-card w-full max-w-md p-7">
        <div className="mb-6 flex items-center gap-3">
          <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-[var(--brand-solid)] text-[var(--on-solid)]">
            <Lock className="h-5 w-5" />
          </div>
          <div>
            <h1 className="text-lg font-semibold tracking-tight text-[var(--text-primary)]">
              KuraKeep · 蔵库控制台
            </h1>
            <p className="text-xs text-[var(--text-secondary)]">
              115 / CloudDrive2 零上传智能媒体整理
            </p>
          </div>
        </div>

        {defaultPassword ? (
          <div className="mb-5 flex items-start gap-2.5 rounded-lg border border-[var(--warn-soft-border)] bg-[var(--warn-soft)] px-3.5 py-3 text-xs text-[var(--warn)]">
            <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0" />
            <div className="space-y-1">
              <p className="font-semibold">当前仍为默认管理密码</p>
              <p className="text-[var(--text-secondary)]">
                初始默认密码通常为 <code className="font-mono font-semibold">kurakeep</code>
                （除非通过环境变量覆写）。登录后建议立即前往系统设置修改密码。
              </p>
            </div>
          </div>
        ) : null}

        <form onSubmit={handleSubmit} className="space-y-4">
          <div>
            <label
              htmlFor="login-password"
              className="mb-1.5 block text-xs font-medium text-[var(--text-secondary)]"
            >
              管理员密码
            </label>
            <div className="relative">
              <input
                id="login-password"
                type={showPassword ? 'text' : 'password'}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                autoComplete="current-password"
                autoFocus
                placeholder="请输入控制台密码"
                className="kk-input h-10 w-full pr-10 pl-3 text-sm"
              />
              <button
                type="button"
                onClick={() => setShowPassword((v) => !v)}
                aria-label={showPassword ? '隐藏密码' : '显示密码'}
                className="absolute top-1/2 right-2.5 -translate-y-1/2 rounded p-1 text-[var(--text-muted)] hover:text-[var(--text-primary)]"
              >
                {showPassword ? (
                  <EyeOff className="h-4 w-4" />
                ) : (
                  <Eye className="h-4 w-4" />
                )}
              </button>
            </div>
          </div>

          {error ? (
            <div
              role="alert"
              className="rounded-lg border border-[var(--danger-soft-border)] bg-[var(--danger-soft)] px-3 py-2 text-xs text-[var(--danger)]"
            >
              {error}
            </div>
          ) : null}

          <div className="space-y-2.5 pt-1">
            <Button
              type="submit"
              variant="primary"
              loading={submitting}
              className="h-10 w-full"
            >
              进入控制台
            </Button>

            {defaultPassword ? (
              <Button
                type="button"
                variant="secondary"
                disabled={submitting}
                onClick={() => void submitLogin(true)}
                className="h-9 w-full"
              >
                <KeyRound className="h-3.5 w-3.5" />
                登录并立即前往修改密码
              </Button>
            ) : null}
          </div>
        </form>
      </div>
    </div>
  );
}
