import {
  forwardRef,
  useState,
  type ComponentPropsWithoutRef,
} from 'react';
import { Eye, EyeOff } from 'lucide-react';
import { useLocale } from '../../i18n/locale';

export type PasswordFieldProps = Omit<
  ComponentPropsWithoutRef<'input'>,
  'type'
> & {
  label: string;
  error?: string;
  help?: string;
};

export const PasswordField = forwardRef<HTMLInputElement, PasswordFieldProps>(
  function PasswordField(
    {
      id,
      label,
      error,
      help,
      'aria-describedby': ariaDescribedBy,
      'aria-invalid': ariaInvalid,
      ...inputProps
    },
    ref,
  ) {
    const { t } = useLocale();
    const [visible, setVisible] = useState(false);
    const [caps, setCaps] = useState(false);
    const count = Array.from(String(inputProps.value ?? '')).length;
    const internalDescriptionId =
      error !== undefined
        ? `${id}-error`
        : help !== undefined
          ? `${id}-help`
          : undefined;
    const describedBy = [ariaDescribedBy, internalDescriptionId]
      .filter(Boolean)
      .join(' ') || undefined;

    return (
      <div className="auth-field">
        <label htmlFor={id}>{label}</label>
        <div className="auth-password">
          <input
            onKeyUp={e => setCaps(e.getModifierState('CapsLock'))}
            onKeyDown={e => setCaps(e.getModifierState('CapsLock'))}
            onBlur={() => setCaps(false)}
            {...inputProps}
            ref={ref}
            id={id}
            type={visible ? 'text' : 'password'}
            aria-describedby={describedBy}
            aria-invalid={error !== undefined ? true : ariaInvalid}
          />
          <button
            type="button"
            aria-label={visible ? t('隐藏密码') : t('显示密码')}
            title={visible ? t('隐藏密码') : t('显示密码')}
            onClick={() => setVisible((value) => !value)}
          >
            {visible ? (
              <EyeOff size={18} aria-hidden="true" />
            ) : (
              <Eye size={18} aria-hidden="true" />
            )}
          </button>
        </div>
        {id === 'register-password' && <div className="auth-strength" aria-hidden>
          <span style={{ transform: `scaleX(${Math.min(1, count / 10)})` }} />
        </div>}
        {caps && <small className="auth-caps">{t('大写锁定已开启')}</small>}
        {error !== undefined ? (
          <p id={`${id}-error`} className="auth-field__error">
            {error}
          </p>
        ) : help !== undefined ? (
          <p id={`${id}-help`} className="auth-field__help">
            {help}
            {id === 'register-password' && <b> · {count}/10</b>}
          </p>
        ) : null}
      </div>
    );
  },
);
