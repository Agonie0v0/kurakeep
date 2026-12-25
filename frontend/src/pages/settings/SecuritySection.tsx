import { useEffect, useState, type FormEvent } from 'react';
import {
  CheckCircle2,
  KeyRound,
  ShieldAlert,
  ShieldCheck,
  UserCheck,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Badge, Button, Panel } from '../../components/ui';
import { api } from '../../lib/api';
import { Block, Field, TextInput } from './fields';

export interface SecuritySectionProps {
  username?: string;
  defaultPassword: boolean;
  defaultCredentials?: boolean;
  onRefreshAll: () => Promise<void>;
}

const USERNAME_MIN_LEN = 2;
const USERNAME_MAX_LEN = 32;
const PASSWORD_MIN_LEN = 8;

export function SecuritySection({
  username,
  defaultPassword,
  defaultCredentials = false,
  onRefreshAll,
}: SecuritySectionProps) {
  const toast = useToast();
  const currentUsername = username?.trim() || 'admin';

  const [nextUsername, setNextUsername] = useState(currentUsername);
  const [oldPassword, setOldPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setNextUsername(currentUsername);
  }, [currentUsername]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const trimmedUser = nextUsername.trim();
    const userChanged = trimmedUser !== currentUsername;
    const hasNewPassword = newPassword.length > 0;

    if (!oldPassword) {
      toast.warning('请填写当前密码');
      return;
    }
    if (!userChanged && !hasNewPassword) {
      toast.warning('请修改用户名或填写新密码');
      return;
    }

    const userLen = Array.from(trimmedUser).length;
    if (userLen < USERNAME_MIN_LEN || userLen > USERNAME_MAX_LEN) {
      toast.warning(
        `用户名长度需为 ${USERNAME_MIN_LEN}-${USERNAME_MAX_LEN} 个字符`,
      );
      return;
    }
    if (/[\s\p{C}]/u.test(trimmedUser)) {
      toast.warning('用户名不能包含空格或控制字符');
      return;
    }

    if (hasNewPassword || confirmPassword.length > 0) {
      if (
        !newPassword.trim() ||
        Array.from(newPassword).length < PASSWORD_MIN_LEN
      ) {
        toast.warning(`新密码长度至少 ${PASSWORD_MIN_LEN} 位`);
        return;
      }
      if (newPassword !== confirmPassword) {
        toast.warning('两次输入的新密码不一致');
        return;
      }
    }

    setSaving(true);
    try {
      await api.changePassword(
        oldPassword,
        hasNewPassword ? newPassword : undefined,
        userChanged ? trimmedUser : undefined,
      );
      setOldPassword('');
      setNewPassword('');
      setConfirmPassword('');
      await onRefreshAll();
      if (userChanged && hasNewPassword) {
        toast.success('账号与密码已更新');
      } else if (userChanged) {
        toast.success(`用户名已更新为 ${trimmedUser}`);
      } else {
        toast.success('登录密码已更新');
      }
    } catch (err) {
      toast.error(
        '更新账号或密码失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setSaving(false);
    }
  };

  const hasDefaultWarn = Boolean(defaultCredentials || defaultPassword);

  return (
    <div className="security-bento-grid" data-testid="security-bento">
      <Panel className="crystal-lens">
        <form
          onSubmit={(e) => void handleSubmit(e)}
          className="settings-security-form"
        >
          <Block title="修改登录凭据">
            <div className="field-grid">
              <Field label="用户名" htmlFor="cfg-sec-username">
                <TextInput
                  id="cfg-sec-username"
                  type="text"
                  value={nextUsername}
                  onChange={(e) => setNextUsername(e.target.value)}
                  autoComplete="username"
                  minLength={USERNAME_MIN_LEN}
                  maxLength={USERNAME_MAX_LEN}
                  placeholder="2–32 个字符，不含空格"
                />
              </Field>

              <Field label="当前密码" htmlFor="cfg-sec-old">
                <TextInput
                  id="cfg-sec-old"
                  type="password"
                  value={oldPassword}
                  onChange={(e) => setOldPassword(e.target.value)}
                  autoComplete="current-password"
                  placeholder={defaultPassword ? '输入当前密码' : '请输入当前密码'}
                />
              </Field>

              <Field
                label="新密码"
                htmlFor="cfg-sec-new"
                hint={`至少 ${PASSWORD_MIN_LEN} 位，留空则仅修改用户名`}
              >
                <TextInput
                  id="cfg-sec-new"
                  type="password"
                  value={newPassword}
                  onChange={(e) => setNewPassword(e.target.value)}
                  autoComplete="new-password"
                  placeholder="输入新密码"
                />
              </Field>

              <Field label="确认新密码" htmlFor="cfg-sec-confirm">
                <TextInput
                  id="cfg-sec-confirm"
                  type="password"
                  value={confirmPassword}
                  onChange={(e) => setConfirmPassword(e.target.value)}
                  autoComplete="new-password"
                  placeholder="再次输入新密码"
                />
              </Field>
            </div>
          </Block>

          <div className="settings-security-foot">
            <Button type="submit" variant="primary" loading={saving}>
              <CheckCircle2 size={14} aria-hidden="true" />
              保存账号
            </Button>
          </div>
        </form>
      </Panel>

      <Panel className="crystal-lens">
        <Block
          title="账户安全概览"
          actions={
            <Badge variant={hasDefaultWarn ? 'warn' : 'ok'}>
              {hasDefaultWarn ? '需修改默认密码' : '安全'}
            </Badge>
          }
        >
          <div
            className="security-status-card"
            data-tone={hasDefaultWarn ? 'warn' : 'ok'}
          >
            <span className="security-status-icon" aria-hidden="true">
              {hasDefaultWarn ? (
                <ShieldAlert size={18} />
              ) : (
                <ShieldCheck size={18} />
              )}
            </span>
            <div className="security-status-copy">
              <strong>
                {hasDefaultWarn ? '仍在使用默认凭据' : '自定义登录凭据已启用'}
              </strong>
              <span>
                {hasDefaultWarn
                  ? '建议立即修改初始用户名与密码，防止公网或局域网未授权访问。'
                  : '当前管理员账户已配置独立密码，访问状态正常。'}
              </span>
            </div>
          </div>

          <div className="security-meta-row">
            <span className="security-meta-label">
              <UserCheck size={14} aria-hidden="true" />
              当前登录账号
            </span>
            <span className="mono security-meta-val">{currentUsername}</span>
          </div>

          <div className="security-guide-box">
            <span className="security-guide-title">
              <KeyRound size={13} aria-hidden="true" />
              密码设置建议
            </span>
            <ul className="security-guide-list">
              <li>密码长度不少于 {PASSWORD_MIN_LEN} 位，建议组合大小写字母与数字。</li>
              <li>用户名支持 {USERNAME_MIN_LEN}–{USERNAME_MAX_LEN} 个字符，不可含空格。</li>
              <li>仅修改用户名时，新密码可留空并输入当前密码确认。</li>
            </ul>
          </div>
        </Block>
      </Panel>
    </div>
  );
}
