// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/finance"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestFinanceRollbackModePreservesReadsAndRejectsWrites(t *testing.T) {
	calls := 0
	h := financeReadOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(http.StatusOK) }))
	for _, method := range []string{"GET", "HEAD", "OPTIONS"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/api/admin/finance-reporting/report", nil))
		require.Equal(t, 200, w.Code)
	}
	require.Equal(t, 3, calls)
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/api/admin/finance-reporting/facts", nil))
		require.Equal(t, http.StatusLocked, w.Code)
	}
	require.Equal(t, 3, calls, "rollback mode must not invoke a write handler")
}

func TestOpenFinancePrivateStorePreservesInodeEnablesWALAndEnforcesSingleWriter(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "finance.db")
	// Pre-create a legacy DELETE-journal SQLite store to verify in-place WAL upgrade keeps the file identity.
	legacy, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, legacy.Exec("PRAGMA journal_mode=DELETE").Error)
	_, err = finance.NewStore(legacy)
	require.NoError(t, err)
	legacySQL, err := legacy.DB()
	require.NoError(t, err)
	require.NoError(t, legacySQL.Close())

	infoBefore, err := os.Stat(dbPath)
	require.NoError(t, err)

	writer, closeWriter, err := openFinancePrivateStore(dbPath, false)
	require.NoError(t, err)
	defer closeWriter()

	infoAfter, err := os.Stat(dbPath)
	require.NoError(t, err)
	require.True(t, os.SameFile(infoBefore, infoAfter), "WAL activation must preserve the shared finance.db inode")

	// Second concurrent writer against the same store must fail closed immediately.
	_, _, err = openFinancePrivateStore(dbPath, false)
	require.EqualError(t, err, "another finance writer owns the private store")

	// Concurrent read-only report sidecar reads live WAL updates without locking out the writer.
	reader, closeReader, err := openFinancePrivateStore(dbPath, true)
	require.NoError(t, err)
	defer closeReader()

	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	_, err = writer.Append(context.Background(), finance.Submission{
		Kind:           "funding",
		Ref:            "ledger:73548",
		Funding:        &finance.Funding{Kind: "cash", Amount: "50.000000", Currency: "USDT", Rate: "1", ReceivedAt: 1798723431, Evidence: "tron-tx"},
		IdempotencyKey: "wal-shared-inode-key",
	}, 1, now)
	require.NoError(t, err)

	// Read-only store sees the committed WAL fact and refuses mutations.
	facts, err := reader.List(context.Background())
	require.NoError(t, err)
	require.Len(t, facts, 1)
	require.Equal(t, "ledger:73548", facts[0].Ref)
	_, err = reader.Append(context.Background(), finance.Submission{
		Kind:           "funding",
		Ref:            "ledger:73549",
		Funding:        &finance.Funding{Kind: "gift", Amount: "0", Evidence: "bonus"},
		IdempotencyKey: "ro-denied",
	}, 1, now)
	require.Error(t, err)
}
