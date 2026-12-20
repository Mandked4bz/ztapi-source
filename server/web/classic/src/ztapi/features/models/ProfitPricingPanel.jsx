import React, { useState } from 'react';
import { ChevronDown, ShieldCheck } from 'lucide-react';
import { adminRequest } from '../../auth/admin-session.js';
import {
  profitForSale,
  saleForProfit,
  supplierName,
} from './profit-pricing.js';

function reference(model) {
  const buckets = model.profit_buckets || [];
  return (
    buckets.find(
      (x) => x.key.endsWith('/input_tokens') && Number(x.cost_u) > 0,
    ) || buckets.find((x) => Number(x.cost_u) > 0)
  );
}

const money = (value, digits = 4) =>
  Number.isFinite(Number(value)) ? Number(value).toFixed(digits) : '—';

export default function ProfitPricingPanel({
  models,
  allModels,
  basis,
  onDetail,
  canWrite,
  onSaved,
}) {
  const [targets, setTargets] = useState({});
  const [bulk, setBulk] = useState('5');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [preview, setPreview] = useState(null);
  const fx = basis.fx_cny_per_u;
  const published = models.filter((model) => model.published);
  const entireCatalog = allModels.filter((model) => model.published);
  const update = (id, value) => {
    setTargets((prior) => ({ ...prior, [id]: value }));
    setPreview(null);
  };
  const view = (model) => {
    const b = reference(model);
    if (!b) return null;
    const t = targets[model.id];
    if (!t)
      return {
        bucket: b,
        pct: b.profit_pct,
        sale: b.sale_u,
        valid: b.meets_floor,
      };
    if (t.target_profit_pct !== undefined) {
      const sale = saleForProfit(b.cost_u, fx, t.target_profit_pct);
      return {
        bucket: b,
        pct: t.target_profit_pct,
        sale: sale || '',
        valid: !!sale,
      };
    }
    const p = profitForSale(b.cost_u, fx, t.target_sale_u);
    return {
      bucket: b,
      pct: p?.pct || '',
      sale: t.target_sale_u,
      valid: !!p?.meetsFloor,
    };
  };
  const selected = entireCatalog.filter((m) => targets[m.id]);
  const valid = selected.length > 0 && selected.every((m) => view(m)?.valid);
  async function requestPreview() {
    setBusy(true);
    setError('');
    setPreview(null);
    const request = {
      fx_policy_id: basis.fx_policy_id,
      targets: selected.map((m) => ({
        model_config_id: m.id,
        expected_version: m.version,
        ...targets[m.id],
      })),
    };
    try {
      const data = await adminRequest({
        method: 'POST',
        url: '/api/models/ztapi/profit-pricing/preview',
        body: JSON.stringify(request),
      });
      setPreview({ models: data.models, request });
    } catch {
      setError('预览未通过；请刷新采购证据、价格与汇率后重试。');
    } finally {
      setBusy(false);
    }
  }
  async function savePrices() {
    if (!preview || !valid || busy) return;
    setBusy(true);
    setError('');
    try {
      await adminRequest({
        method: 'POST',
        url: '/api/models/ztapi/profit-pricing/apply',
        body: JSON.stringify(preview.request),
      });
      setTargets({});
      setPreview(null);
      onSaved?.();
    } catch {
      setPreview(null);
      setError('新售价未提交，请刷新模型、采购证据与汇率。');
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className='ztapi-profit-panel' aria-label='模型定价经营视图'>
      <div className='ztapi-profit-basis'>
        <div>
          <small>支付宝实充 ¥700</small>
          <strong>到账 105 U</strong>
          <span>本金 100 U + 赠额 5 U</span>
        </div>
        <div>
          <small>扣费与返佣后最差净到手</small>
          <strong>¥{basis.net_cny_per_100_paid_u}</strong>
          <span>通道费 6% · 本金返佣 5%</span>
        </div>
        <div>
          <small>每 1 U 额度实际净收</small>
          <strong>
            ¥{money(Number(basis.net_u_per_credit) * Number(fx), 2)}
          </strong>
          <span>成本汇率 {fx} · 前台 1 U = ¥7</span>
        </div>
        <div>
          <small>
            <ShieldCheck size={14} aria-hidden='true' /> 最低净赚红线
          </small>
          <strong>≥ 5.0%</strong>
          <span>未核验成本禁止改价</span>
        </div>
      </div>
      <div className='ztapi-profit-actions'>
        <label>
          全场统一净赚{' '}
          <input
            aria-label='全场统一净赚比例'
            value={bulk}
            onChange={(e) => setBulk(e.target.value)}
            inputMode='decimal'
          />{' '}
          %
        </label>
        <button
          type='button'
          disabled={
            busy || !saleForProfit('1', fx, bulk) ||
            entireCatalog.some((m) => !reference(m))
          }
          onClick={() => {
            setTargets(
              Object.fromEntries(
                entireCatalog.map((m) => [m.id, { target_profit_pct: bulk }]),
              ),
            );
            setPreview(null);
          }}
        >
          一键套用预览
        </button>
        <button
          type='button'
          disabled={!valid || busy}
          onClick={requestPreview}
        >
          核算全部分桶
        </button>
        {canWrite && (
          <button type='button' disabled={!preview || !valid || busy} onClick={savePrices}>
            保存新售价
          </button>
        )}
      </div>
      {error && <p role='alert'>{error}</p>}
      {preview && (
        <p role='status'>
          已核算 {Object.keys(preview.models).length} 款模型，尚未修改任何线上价格。
        </p>
      )}
      <div className='ztapi-profit-scroll'>
        <table className='ztapi-profit-table'>
          <thead>
            <tr>
              <th>模型 / 上游</th>
              <th>进货价 U / ¥</th>
              <th>最低卖价 U</th>
              <th>净赚 %</th>
              <th>卖价 U</th>
              <th>人民币挂牌</th>
              <th>每 ¥700 净利</th>
              <th>详情</th>
            </tr>
          </thead>
          <tbody>
            {published.map((model) => {
              const row = view(model);
              return (
                <React.Fragment key={model.id}>
                  <tr>
                    <th scope='row'>
                      <strong>{model.public_name}</strong>
                      <small>
                        {supplierName(model.allowed_channel_ids)} ·{' '}
                        {model.route_ready ? '线路就绪' : '线路待核'}
                      </small>
                      <small>24h 成功率 {model.profit_health_24h == null ? '暂无样本' : `${money(model.profit_health_24h * 100, 1)}%`}</small>
                      <small>近24h 已结算消耗 {model.profit_consumption_24h_u == null ? '待核' : `${model.profit_consumption_24h_u} U`}</small>
                    </th>
                    {row ? (
                      <>
                        <td>
                          {row.bucket.cost_u}
                          <small>
                            ¥{money(Number(row.bucket.cost_u) * Number(fx))}
                            {row.bucket.quote_only ? '（报价估算）' : ''}
                          </small>
                        </td>
                        <td>{row.bucket.min_sale_u}</td>
                        <td>
                          <input
                            aria-label={`${model.public_name} 净赚比例`}
                            disabled={busy}
                            aria-invalid={!row.valid}
                            inputMode='decimal'
                            value={row.pct}
                            onChange={(e) =>
                              update(model.id, {
                                target_profit_pct: e.target.value,
                              })
                            }
                          />
                        </td>
                        <td>
                          <input
                            aria-label={`${model.public_name} 卖价`}
                            disabled={busy}
                            aria-invalid={!row.valid}
                            inputMode='decimal'
                            value={row.sale}
                            onChange={(e) =>
                              update(model.id, {
                                target_sale_u: e.target.value,
                                reference_key: row.bucket.key,
                              })
                            }
                          />
                          <small>现价 {row.bucket.sale_u}</small>
                        </td>
                        <td>¥{money(Number(row.sale) * 7)}</td>
                        <td>
                          ¥
                          {money(
                            (Number(basis.net_cny_per_100_paid_u) *
                              Number(row.pct)) /
                              100,
                            2,
                          )}
                        </td>
                      </>
                    ) : (
                      <td colSpan={6}>采购确证不可用，禁止改价</td>
                    )}
                    <td>
                      <button
                        type='button'
                        onClick={(event) =>
                          onDetail(model, event.currentTarget)
                        }
                      >
                        详情
                      </button>
                    </td>
                  </tr>
                  <tr>
                    <td colSpan={8}>
                      <details>
                        <summary>
                          <ChevronDown size={14} aria-hidden='true' />{' '}
                          全分桶进销明细（{model.profit_buckets?.length || 0}）
                        </summary>
                        <table>
                          <thead>
                            <tr>
                              <th>计费分桶</th>
                              <th>进价 U</th>
                              <th>冻结售价 U</th>
                              <th>最低售价</th>
                              <th>净赚</th>
                              <th>预览售价</th>
                            </tr>
                          </thead>
                          <tbody>
                            {(model.profit_buckets || []).map((bucket) => (
                              <tr key={bucket.key}>
                                <td>
                                  {bucket.key.split('/').slice(2).join(' / ')}
                                  {bucket.quote_only ? ' · 报价估算' : ''}
                                </td>
                                <td>{bucket.cost_u}</td>
                                <td>{bucket.sale_u}</td>
                                <td>{bucket.min_sale_u}</td>
                                <td>{bucket.profit_pct}%</td>
                                <td>
                                  {preview?.models?.[model.id]?.find(
                                    (p) => p.key === bucket.key,
                                  )?.sale_u || '—'}
                                </td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </details>
                    </td>
                  </tr>
                </React.Fragment>
              );
            })}
          </tbody>
        </table>
      </div>
    </section>
  );
}
