// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/support"
	"github.com/QuantumNous/new-api/support/telegram"
)

func readTicketAlertConfig(path string) (support.TicketAlertSend, error) {
	bad := errors.New("invalid protected ticket alert configuration")
	if !filepath.IsAbs(path) {
		return nil, bad
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, bad
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, bad
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	var cfg struct {
		BotToken string `json:"bot_token"`
		OwnerID  int64  `json:"owner_id"`
	}
	if err != nil || len(raw) > 4096 || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil ||
		common.DecodeJsonStrict(bytes.NewReader(raw), &cfg) != nil || cfg.OwnerID <= 0 {
		return nil, bad
	}
	client, err := telegram.NewClient(cfg.BotToken, nil)
	if err != nil {
		return nil, bad
	}
	return func(ctx context.Context, body string) support.TicketAlertResult {
		return client.SendTicketAlert(ctx, cfg.OwnerID, body)
	}, nil
}
