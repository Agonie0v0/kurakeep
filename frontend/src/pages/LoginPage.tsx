import { useState, type FormEvent } from 'react';
import {
  CircleAlert,
  Clapperboard,
  Eye,
  EyeOff,
  KeyRound,
  ShieldAlert,
} from 'lucide-react';
import { ThemePicker } from '../components/ThemePicker';
import { Button } from '../components/ui';
import { api } from '../lib/api';
import type { AppearanceController } from '../lib/theme';

export interface LoginPageProps {
  defaultPassword: boolean;
  appearance: AppearanceController;
  onLoginSuccess: (goToSettings: boolean) => void;
}

export function LoginPage({
  defaultPassword,
  appearance,
  onLoginSuccess,
}: LoginPageProps) {
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  const submitLogin = async (goToSettings: boolean) => {
    if (!password.trim()) {
      setError('请输入管理员密码');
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
    <>
      <div className="ambient-backdrop" aria-hidden="true" />
      <div className="login-page">
        <div className="login-topbar">
          <ThemePicker controller={appearance} />
        </div>

        <section
          className="login-dialog"
          aria-labelledby="kurakeep-login-title"
        >
          <header className="login-header">
            <div className="login-brand">
              <span className="login-brand-mark" aria-hidden="true">
                <Clapperboard size={18} />
              </span>
              <span>KuraKeep</span>
            </div>
            <h2 id="kurakeep-login-title">蔵库媒体治理面板</h2>
            <p>115 / CloudDrive2 零上传智能媒体整理</p>
          </header>

          {defaultPassword ? (
            <div className="login-warn-box" role="note">
              <ShieldAlert
                size={16}
                style={{ flexShrink: 0, marginTop: 2 }}
                aria-hidden="true"
              />
              <div>
                <p style={{ fontWeight: 650, marginBottom: 3 }}>
                  当前仍为默认管理密码
                </p>
                <p style={{ color: 'var(--ink)' }}>
                  初始默认密码为{' '}
                  <code className="kk-mono" style={{ fontWeight: 700 }}>
                    kurakeep
                  </code>
                  （除非已通过环境变量覆写），登录后建议立即修改。
                </p>
              </div>
            </div>
          ) : null}

          <form
            onSubmit={handleSubmit}
            className="login-form"
            aria-busy={submitting}
          >
            <div className="login-field">
              <label htmlFor="login-password">管理员密码</label>
              <div className="login-password">
                <input
                  id="login-password"
                  type={showPassword ? 'text' : 'password'}
                  value={password}
                  onChange={(e) => {
                    setPassword(e.target.value);
                    setError('');
                  }}
                  autoComplete="current-password"
                  autoFocus
                  disabled={submitting}
                  aria-invalid={Boolean(error)}
                  aria-describedby={error ? 'login-error' : undefined}
                  placeholder="请输入控制台密码"
                  className="login-input"
                />
                <button
                  type="button"
                  onClick={() => setShowPassword((v) => !v)}
                  aria-label={showPassword ? '隐藏密码' : '显示密码'}
                  aria-pressed={showPassword}
                  aria-controls="login-password"
                  disabled={submitting}
                  className="login-reveal"
                >
                  {showPassword ? (
                    <EyeOff size={16} aria-hidden="true" />
                  ) : (
                    <Eye size={16} aria-hidden="true" />
                  )}
                </button>
              </div>
            </div>

            {error ? (
              <p className="login-error" id="login-error" role="alert">
                <CircleAlert
                  size={16}
                  style={{ flexShrink: 0, marginTop: 2 }}
                  aria-hidden="true"
                />
                <span>{error}</span>
              </p>
            ) : null}

            <div className="kk-stack" style={{ gap: 10 }}>
              <Button
                type="submit"
                variant="primary"
                loading={submitting}
                className="login-submit"
              >
                {submitting ? '正在登录…' : '进入控制台'}
              </Button>

              {defaultPassword ? (
                <Button
                  type="button"
                  variant="secondary"
                  disabled={submitting}
                  onClick={() => void submitLogin(true)}
                  style={{ width: '100%' }}
                >
                  <KeyRound size={14} aria-hidden="true" />
                  登录并立即前往修改密码
                </Button>
              ) : null}
            </div>
          </form>
        </section>
      </div>
    </>
  );
}
