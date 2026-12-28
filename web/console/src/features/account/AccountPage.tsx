import { KeyRound, LoaderCircle, MailCheck, ShieldCheck } from 'lucide-react';
import { useEffect, useState, type FormEvent } from 'react';
import { apiClient } from '../../api/client';
import { useAuth } from '../../auth/session';
import { useLocale } from '../../i18n/locale';

type AccountProfile = {
  email: string;
  pendingEmail: string;
  emailVerified: boolean;
  hasPassword: boolean | null;
  username?: string;
  usernameChangesRemaining?: number;
  usernameChanged?: boolean;
  trialState?: string;
  startsOnDelivery?: boolean;
  trialExpiry?: string;
};

function parseAccountProfile(value: unknown): AccountProfile {
  const candidate = typeof value === 'object' && value !== null
    ? value as Record<string, unknown>
    : {};
  const trial = candidate.trial_identity && typeof candidate.trial_identity === 'object'
    ? candidate.trial_identity as Record<string, unknown> : undefined;
  const email = typeof candidate.email === 'string' ? candidate.email : '';
  const pendingEmail = typeof candidate.pending_email === 'string'
    ? candidate.pending_email
    : '';

  return {
    email,
    pendingEmail,
    emailVerified: candidate.email_verified === true && email !== '',
    hasPassword: typeof candidate.has_password === 'boolean' ? candidate.has_password : null,
    username: typeof candidate.username === 'string' ? candidate.username : undefined,
    usernameChangesRemaining: typeof candidate.username_changes_remaining === 'number' ? candidate.username_changes_remaining : undefined,
    usernameChanged: typeof candidate.username_changed_at === 'number' && candidate.username_changed_at > 0,
    trialState: typeof trial?.state === 'string' ? trial.state : undefined,
    startsOnDelivery: trial?.starts_on_delivery === true,
    trialExpiry: typeof trial?.expires_at === 'string' ? trial.expires_at : undefined,
  };
}

const emailPattern = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

function UsernamePanel({ profile }: { profile: AccountProfile }) {
  const { t } = useLocale();
  const { finishPasswordUpdate } = useAuth();
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const [confirmed, setConfirmed] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!confirmed || pending || profile.usernameChangesRemaining !== 1) return;
    if (!/^[a-zA-Z0-9][a-zA-Z0-9_-]{2,23}$/.test(name) || /^\d+$/.test(name) || (profile.hasPassword && !password)) {
      setError(t('请输入有效用户名与当前密码。')); return;
    }
    setPending(true); setError('');
    try {
      await apiClient.put('/user/self/username', { username: name, original_password: password });
      finishPasswordUpdate();
    } catch {
      setError(t('用户名修改失败：请检查用户名是否可用、密码是否正确。'));
      setPending(false);
    }
  }
  return <section className="console-panel" aria-labelledby="account-username-heading">
    <div className="console-panel__heading"><KeyRound aria-hidden="true" /><h2 id="account-username-heading">{t('登录用户名')}</h2></div>
    <p>{profile.username}</p>
    {profile.usernameChangesRemaining === 1 ? <form className="key-form" onSubmit={submit}>
      <div className="console-field"><label htmlFor="account-username-new">{t('新用户名')}</label><input id="account-username-new" autoComplete="off" maxLength={24} required value={name} onChange={e => setName(e.target.value)} disabled={pending} /></div>
      {profile.hasPassword && <div className="console-field"><label htmlFor="account-username-password">{t('当前登录密码')}</label><input id="account-username-password" autoComplete="current-password" type="password" required value={password} onChange={e => setPassword(e.target.value)} disabled={pending} /></div>}
      <label className="key-form__wide"><input type="checkbox" checked={confirmed} onChange={e => setConfirmed(e.target.checked)} disabled={pending} /> {t('我确认用户名仅可修改一次')}</label>
      {error && <div className="console-alert key-form__wide" role="alert">{error}</div>}
      <div className="console-actions key-form__wide"><button className="console-button console-button--primary" type="submit" disabled={!confirmed || pending}>{t('确认修改用户名（仅限 1 次）')}</button></div>
    </form> : <p>{t(profile.usernameChanged ? '已自定义专属用户名（不可再次修改）' : '用户名不可再次修改')}</p>}
  </section>;
}

function LoginPasswordPanel({ hasPassword }: { hasPassword: boolean }) {
  const { t } = useLocale();
  const { finishPasswordUpdate } = useAuth();
  const [original, setOriginal] = useState('');
  const [password, setPassword] = useState('');
  const [confirmation, setConfirmation] = useState('');
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');

  async function savePassword(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    if (hasPassword && !original) {
      setError(t('请输入原密码'));
      return;
    }
    if ([...password].length < 10 || new TextEncoder().encode(password).length > 256) {
      setError(t('密码至少 10 个字符，最多 256 字节'));
      return;
    }
    if (password !== confirmation) {
      setError(t('两次输入的密码不一致'));
      return;
    }
    setPending(true);
    setError('');
    try {
      await apiClient.put('/user/self', {
        password,
        ...(hasPassword ? { original_password: original } : {}),
      });
      finishPasswordUpdate();
    } catch {
      setError(t(hasPassword ? '密码修改失败，请检查原密码后重试。' : '密码设置失败，请重试。'));
      setPending(false);
    }
  }

  return (
    <section className="console-panel" aria-labelledby="account-password-heading">
      <div className="console-panel__heading">
        <KeyRound aria-hidden="true" />
        <h2 id="account-password-heading">{t('登录密码')}</h2>
      </div>
      <form className="key-form" onSubmit={savePassword} noValidate>
        {hasPassword && (
          <div className="console-field key-form__wide">
            <label htmlFor="account-original-password">{t('原密码')}</label>
            <input id="account-original-password" type="password" autoComplete="current-password" required
              value={original} onChange={(event) => setOriginal(event.target.value)} disabled={pending} />
          </div>
        )}
        <div className="console-field">
          <label htmlFor="account-new-password">{t('新密码')}</label>
          <input id="account-new-password" type="password" autoComplete="new-password" required
            value={password} onChange={(event) => setPassword(event.target.value)} disabled={pending} />
        </div>
        <div className="console-field">
          <label htmlFor="account-confirm-password">{t('确认新密码')}</label>
          <input id="account-confirm-password" type="password" autoComplete="new-password" required
            value={confirmation} onChange={(event) => setConfirmation(event.target.value)} disabled={pending} />
        </div>
        {error && <div className="console-alert key-form__wide" role="alert">{error}</div>}
        <div className="console-actions key-form__wide">
          <button className="console-button console-button--primary" type="submit" disabled={pending}>
            {pending && <LoaderCircle size={16} aria-hidden="true" />}
            {t(hasPassword ? '修改登录密码' : '设置登录密码')}
          </button>
        </div>
      </form>
    </section>
  );
}

function TrialExpiry({ profile }: { profile: AccountProfile }) {
  const { t } = useLocale();
  if (!profile.startsOnDelivery || profile.trialState === 'promoted') return null;
  if (profile.trialState === 'waiting' && !profile.trialExpiry) {
    return <div>{t('首次成功使用后开始计 14 天')}</div>;
  }
  const raw = profile.trialExpiry;
  const expiry = raw && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z$/.test(raw) ? new Date(raw) : null;
  if (!expiry || !Number.isFinite(expiry.getTime())) return <div>{t('暂时无法读取体验到期时间')}</div>;
  const pad = (n: number) => String(n).padStart(2, '0');
  const local = `${expiry.getFullYear()}-${pad(expiry.getMonth() + 1)}-${pad(expiry.getDate())} ${pad(expiry.getHours())}:${pad(expiry.getMinutes())}`;
  const offset = -expiry.getTimezoneOffset();
  const zone = `UTC${offset < 0 ? '-' : '+'}${pad(Math.floor(Math.abs(offset) / 60))}:${pad(Math.abs(offset) % 60)}`;
  return <div><time dateTime={raw}>{t('体验期至 {{date}}（本地时间，{{zone}}）', { date: local, zone })}</time></div>;
}

export function AccountPage() {
  const { user } = useAuth();
  // A handoff can replace the account in the same tab. Drop the entire old form.
  return <AccountDetails key={user?.id} />;
}

function AccountDetails() {
  const { t } = useLocale();
  const [profile, setProfile] = useState<AccountProfile | null>(null);
  const [email, setEmail] = useState('');
  const [verificationCode, setVerificationCode] = useState('');
  const [codeRequested, setCodeRequested] = useState(false);
  const [pendingAction, setPendingAction] = useState<'send' | 'bind' | null>(null);
  const [error, setError] = useState('');

  useEffect(() => {
    let active = true;
    void apiClient.get<unknown>('/user/self')
      .then(parseAccountProfile)
      .then((nextProfile) => {
        if (!active) return;
        setProfile(nextProfile);
        setEmail(nextProfile.pendingEmail || nextProfile.email);
      })
      .catch(() => {
        if (active) setError(t('账号信息加载失败，请刷新后重试。'));
      });

    return () => {
      active = false;
    };
  }, [t]);

  function normalizedEmail() {
    return email.trim().toLowerCase();
  }

  async function requestCode() {
    const normalized = normalizedEmail();
    if (!emailPattern.test(normalized)) {
      setError(t('请输入有效的邮箱地址'));
      return;
    }
    setPendingAction('send');
    setError('');
    try {
      await apiClient.post('/user/self/email/verification', { email: normalized });
      setEmail(normalized);
      setVerificationCode('');
      setCodeRequested(true);
    } catch {
      setError(t('验证码发送失败，请确认邮箱未被其他账号使用后重试。'));
    } finally {
      setPendingAction(null);
    }
  }

  async function bindEmail(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const normalized = normalizedEmail();
    const code = verificationCode.trim();
    if (!emailPattern.test(normalized) || code === '') {
      setError(t('请填写有效邮箱和邮箱验证码'));
      return;
    }
    setPendingAction('bind');
    setError('');
    try {
      await apiClient.put<unknown, { email: string; verification_code: string }>(
        '/user/self/email',
        { email: normalized, verification_code: code },
      );
      setProfile((current) => ({
        ...current,
        email: normalized, pendingEmail: '', emailVerified: true,
        hasPassword: current?.hasPassword ?? null,
      }));
      setCodeRequested(false);
      setVerificationCode('');
    } catch {
      setError(t('邮箱绑定失败，请检查验证码是否正确或重新发送。'));
    } finally {
      setPendingAction(null);
    }
  }

  return (
    <div className="console-page">
      <header className="console-page__header">
        <div>
          <p className="console-eyebrow">{t('账户安全')}</p>
          <h1>{t('账号设置')}</h1>
        </div>
        <p>{t('补充并验证邮箱后，可通过邮件找回密码。未验证邮箱不能用于重置密码。')}</p>
      </header>

      {profile?.trialState && (profile.trialState !== 'promoted' || profile.usernameChangesRemaining === 1) && (
        <div className="console-alert">
          <div>{t('当前为体验账号：您可自定义专属用户名（限改 1 次）、修改密码并绑定邮箱；完成任意支付宝或 USDT 充值后，剩余额度永久保留，并自动解锁全站 37 款模型与通用 API。')}</div>
          <TrialExpiry profile={profile} />
        </div>
      )}

      <section className="console-panel" aria-labelledby="account-email-heading">
        <div className="console-panel__heading">
          <MailCheck aria-hidden="true" />
          <h2 id="account-email-heading">{t('登录邮箱')}</h2>
        </div>

        {profile === null && error === '' ? (
          <div className="console-state">
            <LoaderCircle aria-hidden="true" />
            <span>{t('正在加载账号信息...')}</span>
          </div>
        ) : (
          <form className="key-form" onSubmit={bindEmail} noValidate>
            {profile?.emailVerified === true && (
              <div className="console-status console-status--success key-form__wide">
                <ShieldCheck size={15} aria-hidden="true" />
                {t('邮箱已验证，可用于找回密码。')}
              </div>
            )}

            <div className="console-field key-form__wide">
              <label htmlFor="account-email">{t('邮箱地址')}</label>
              <input
                id="account-email"
                type="email"
                autoComplete="email"
                value={email}
                onChange={(event) => {
                  setEmail(event.target.value);
                  setCodeRequested(false);
                  setVerificationCode('');
                  setError('');
                }}
              />
              <p className="console-field__help">
                {profile?.emailVerified === true
                  ? t('更换邮箱时，原邮箱会保留到新邮箱验证成功。')
                  : t('验证码发送成功后，再输入验证码完成绑定。')}
              </p>
            </div>

            {codeRequested && (
              <div className="console-field key-form__wide">
                <label htmlFor="account-email-code">{t('邮箱验证码')}</label>
                <input
                  id="account-email-code"
                  autoComplete="one-time-code"
                  value={verificationCode}
                  onChange={(event) => {
                    setVerificationCode(event.target.value);
                    setError('');
                  }}
                />
              </div>
            )}

            {error !== '' && (
              <div className="console-alert key-form__wide" role="alert">{error}</div>
            )}

            <div className="console-actions key-form__wide">
              <button
                className="console-button console-button--secondary"
                type="button"
                disabled={pendingAction !== null}
                onClick={() => void requestCode()}
              >
                {pendingAction === 'send' && <LoaderCircle size={16} aria-hidden="true" />}
                {codeRequested ? t('重新发送') : t('发送验证码')}
              </button>
              {codeRequested && (
                <button
                  className="console-button console-button--primary"
                  type="submit"
                  disabled={pendingAction !== null}
                >
                  {pendingAction === 'bind' && <LoaderCircle size={16} aria-hidden="true" />}
                  {t('确认绑定')}
                </button>
              )}
            </div>
          </form>
        )}
      </section>
      {profile?.username && profile.usernameChangesRemaining !== undefined && <>
        <p>{t('建议先绑定并验证个人邮箱，以免遗忘新用户名或密码。修改成功后，请在桌面客户端使用新凭据重新登录。')}</p>
        <UsernamePanel profile={profile} />
      </>}
      {profile?.hasPassword != null && <LoginPasswordPanel hasPassword={profile.hasPassword} />}
    </div>
  );
}
