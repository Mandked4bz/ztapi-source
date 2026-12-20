/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import React, { useCallback, useEffect, useRef, useState } from 'react';
import { Eye, Search, UsersRound } from 'lucide-react';
import { adminRequest } from '../../auth/admin-session.js';
import { formatU, useQuotaPerUnit } from '../../quota.jsx';
import UserDetailDrawer from './UserDetailDrawer.jsx';
import { FundingBadge, FundingSelect } from './funding-kind.jsx';

const roleLabels = {
  1: '普通用户',
  2: '客服',
  3: '财务',
  10: '管理员',
  100: '超级管理员',
};

export default function AdminUsersPage({
  canAdjustBalance = false,
  canChangeStaffStatus = false,
  canChangeStatus = false,
  canEditFundingKind = false,
  canResetPassword = false,
  canViewLedger = false,
  canViewLogs = false,
}) {
  const [users, setUsers] = useState([]);
  const [query, setQuery] = useState('');
  const [activeQuery, setActiveQuery] = useState('');
  const [fundingKind, setFundingKind] = useState('');
  const [pageNumber, setPageNumber] = useState(1);
  const [total, setTotal] = useState(0);
  const [selectedUserId, setSelectedUserId] = useState(null);
  const [status, setStatus] = useState('loading');
  const [error, setError] = useState('');
  const loadGeneration = useRef(0);
  const quotaPerUnit = useQuotaPerUnit();

  const load = useCallback(async () => {
    const generation = ++loadGeneration.current;
    setStatus('loading');
    setError('');
    const params = new URLSearchParams({ p: String(pageNumber), page_size: '20' });
    if (activeQuery) params.set('keyword', activeQuery);
    if (fundingKind) params.set('funding_kind', fundingKind);
    try {
      const page = await adminRequest({ url: `/api/admin/users?${params}` });
      if (generation !== loadGeneration.current) return;
      setUsers(page?.items || []);
      setTotal(page?.total ?? 0);
      setStatus('ready');
    } catch {
      if (generation !== loadGeneration.current) return;
      setError('用户列表加载失败。');
      setStatus('error');
    }
  }, [activeQuery, fundingKind, pageNumber]);

  useEffect(() => {
    load();
    return () => { loadGeneration.current += 1; };
  }, [load]);

  const search = (event) => {
    event.preventDefault();
    setPageNumber(1);
    setActiveQuery(query.trim());
  };

  return (
    <section
      className='ztapi-admin-page ztapi-users-page'
      aria-labelledby='ztapi-users-title'
    >
      <div className='ztapi-user-page-heading'>
        <div>
          <span className='ztapi-user-eyebrow'>
            <UsersRound aria-hidden='true' size={15} />
            用户运营
          </span>
          <h1 id='ztapi-users-title'>用户管理</h1>
        </div>
      </div>

      <div className='ztapi-list-filters'>
        <form className='ztapi-user-search' role='search' onSubmit={search}>
          <Search aria-hidden='true' size={17} />
          <input
            aria-label='搜索用户'
            type='search'
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            placeholder='账号、邮箱、UID 或体验号 #23'
          />
          <button type='submit'>搜索</button>
        </form>
        <FundingSelect
          aria-label='资金性质筛选'
          emptyLabel='全部资金性质'
          value={fundingKind}
          onChange={(event) => {
            setPageNumber(1);
            setFundingKind(event.target.value);
          }}
        />
      </div>

      {status === 'loading' ? (
        <p role='status' className='ztapi-user-state'>
          正在加载用户...
        </p>
      ) : null}
      {error ? (
        <p role='alert' className='ztapi-user-error ztapi-user-state'>
          {error}
        </p>
      ) : null}
      {status === 'ready' ? (
        <div className='ztapi-user-table' role='table' aria-label='用户列表'>
          <div className='ztapi-user-row ztapi-user-table-head' role='row'>
            <span role='columnheader'>用户</span>
            <span role='columnheader'>角色</span>
            <span role='columnheader'>状态</span>
            <span role='columnheader'>资金性质</span>
            <span role='columnheader'>余额 / 已用</span>
            <span role='columnheader'>操作</span>
          </div>
          {users.map((item) => (
            <div className='ztapi-user-row' role='row' key={item.id}>
              <div className='ztapi-user-identity' role='cell'>
                <strong>{item.username}</strong>
                {item.trial_identity && <small>体验号 #{item.trial_identity.slot} · {({ waiting: '待激活', active: '体验中', promoted: '已充值转正', expired: '已到期' })[item.trial_identity.state]}</small>}
                <small>{item.email || `用户 #${item.id}`}</small>
              </div>
              <span role='cell'>{roleLabels[item.role] || '未知'}</span>
              <span
                role='cell'
                className={item.status === 1 ? 'is-enabled' : 'is-disabled'}
              >
                {item.status === 1 ? '启用' : '停用'}
              </span>
              <span role='cell'><FundingBadge kind={item.funding_kind} /></span>
              <span role='cell'>
                {item.quota == null ? '未核' : formatU(item.quota, quotaPerUnit)} /{' '}
                {item.used_quota == null ? '未核' : formatU(item.used_quota, quotaPerUnit)}
              </span>
              <span role='cell'>
                <button
                  type='button'
                  className='ztapi-user-icon-button'
                  aria-label={`查看 ${item.username}`}
                  title='查看详情'
                  onClick={() => setSelectedUserId(item.id)}
                >
                  <Eye aria-hidden='true' size={17} />
                </button>
              </span>
            </div>
          ))}
          {!users.length ? (
            <p className='ztapi-user-empty'>没有符合条件的用户。</p>
          ) : null}
        </div>
      ) : null}
      {status === 'ready' && (total > 20 || pageNumber > 1) ? (
        <nav className='ztapi-ops-pagination' aria-label='用户列表分页'>
          <button type='button' disabled={pageNumber === 1} onClick={() => setPageNumber(pageNumber - 1)}>上一页</button>
          <span>第 {pageNumber} 页 · 共 {total} 条</span>
          <button type='button' disabled={pageNumber * 20 >= total} onClick={() => setPageNumber(pageNumber + 1)}>下一页</button>
        </nav>
      ) : null}

      {selectedUserId ? (
        <UserDetailDrawer
          userId={selectedUserId}
          canAdjustBalance={canAdjustBalance}
          canChangeStaffStatus={canChangeStaffStatus}
          canChangeStatus={canChangeStatus}
          canEditFundingKind={canEditFundingKind}
          canResetPassword={canResetPassword}
          canViewLedger={canViewLedger}
          canViewLogs={canViewLogs}
          onChanged={load}
          onClose={() => setSelectedUserId(null)}
        />
      ) : null}
    </section>
  );
}
