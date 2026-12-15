import React, { useEffect, useId, useRef, useState } from 'react';
import { Pencil } from 'lucide-react';
import { adminRequest } from '../../auth/admin-session.js';

const valid = (s) => /^[0-9]{1,10}(?:\.[0-9]{1,12})?$/.test(s) && Number(s) <= 1_000_000_000;
const canonical = (s) => s.replace(/^0+(?=\d)/, '').replace(/(\.\d*?)0+$/, '$1').replace(/\.$/, '');
const balanceFields = [
  ['yunxin_points', '云信剩余积分', '积分'],
  ['xcloud_nominal_usd', 'Xcloud 剩余名义美元', '名义美元'],
  ['qianxing_nominal_usd', '乾行面板美元', '面板美元'],
];

export default function SupplierBalanceEditor({ current, initialDraft, onSaved, saving, onSaving }) {
  const [draft, setDraft] = useState(null);
  const [error, setError] = useState('');
  const [conflict, setConflict] = useState(false);
  const opener = useRef(null);
  const modal = useRef(null);
  const title = useId();
  const isOpen = draft !== null;
  const changes = draft ? Object.fromEntries(balanceFields.flatMap(([key]) => {
    const before = draft.initial[key] ?? '';
    const value = draft.values[key];
    return (!draft.revision && key !== 'qianxing_nominal_usd') || canonical(before) !== canonical(value)
      ? [[key, value]] : [];
  })) : {};
  const canSave = Object.keys(changes).length > 0 && Object.values(changes).every(valid);

  useEffect(() => {
    const el = modal.current;
    if (!el) return undefined;
    if (typeof el.showModal === 'function') el.showModal();
    else el.setAttribute('open', '');
    const button = opener.current;
    return () => {
      if (el.open && typeof el.close === 'function') el.close();
      button?.focus();
    };
  }, [isOpen]);

  const dismiss = () => {
    if (saving) return;
    setDraft(null);
    setError('');
    setConflict(false);
  };
  const save = async (event) => {
    event.preventDefault();
    if (!draft || saving || conflict || !canSave) return;
    onSaving(true);
    setError('');
    try {
      await adminRequest({
        method: 'PUT',
        url: '/api/admin/operating-pnl/supplier-balances',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...changes, expected_revision: draft.revision }),
      });
      setDraft(null);
      onSaved();
    } catch (err) {
      const stale = err?.status === 409;
      setConflict(stale);
      setError(stale ? '快照已被更新。请关闭并刷新后重试。' : '保存失败，请核对登记金额后重试。');
    } finally {
      onSaving(false);
    }
  };

  return (
    <>
      <button ref={opener} type='button' className='ztapi-user-secondary-button' disabled={saving} onClick={() => setDraft({
        values: Object.fromEntries(balanceFields.map(([key]) => [key, String(current?.[key] ?? initialDraft?.[key] ?? '')])),
        initial: current ?? {},
        revision: current?.revision ?? '',
      })}>
        <Pencil size={14} aria-hidden='true' />登记余额快照
      </button>
      {draft ? (
        <dialog ref={modal} className='ztapi-pnl-dialog v3-dialog' aria-labelledby={title} onCancel={(event) => {
          event.preventDefault();
          dismiss();
        }}>
          <form className='ztapi-user-inline-form ztapi-pnl-supplier-form' onSubmit={save}>
            <h2 id={title}>登记供应商余额</h2>
            <p className='v3-sub'>手工登记的快照只用于估算可用天数，不会记账。</p>
            {balanceFields.map(([key, label, unit]) => <div className='v3-field' key={key}>
              <label htmlFor={`${title}-${key}`}>{label}</label>
              <span className='v3-input'>
                <input id={`${title}-${key}`} inputMode='decimal' maxLength={23} required={key !== 'qianxing_nominal_usd'} value={draft.values[key]} disabled={saving || conflict}
                  onChange={(event) => setDraft({ ...draft, values: { ...draft.values, [key]: event.target.value } })} />
                <span className='v3-unit' aria-hidden='true'>{unit}</span>
              </span>
            </div>)}
            <p className='v3-hint'>按近 7 个完整日的报价成本估算，超过 24 小时的快照会标为过期。</p>
            {error ? <p role='alert'>{error}</p> : null}
            <div className='ztapi-ops-actions v3-dialog-actions'>
              <button type='button' className='ztapi-user-secondary-button v3-btn' disabled={saving} onClick={dismiss}>取消</button>
              <button type='submit' className='ztapi-user-primary-button v3-btn v3-primary' disabled={saving || conflict || !canSave}>
                {saving ? '正在保存…' : '保存快照'}
              </button>
            </div>
          </form>
        </dialog>
      ) : null}
    </>
  );
}
