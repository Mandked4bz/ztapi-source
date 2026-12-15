// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/support"
)

const sandboxReceiptName = "gray-129-once.json"
const sandboxEnv = "telegram-gray-sandbox-once"
const sandboxDir = "/evidence"
const sandboxFile = "/run/secrets/gray-129-provider.json"

var errSandbox = errors.New("sandbox acceptance rejected; do not retry or replace the evidence volume")

// Same frozen quote and channel as gray_stage.new_config. 129 identifies the
// dedicated credential, NOT the channel. Its separately audited pin is required.
func sandboxConfig(key string) support.ProviderConfig {
	return support.ProviderConfig{APIKey: key, ChannelID: 4, Model: support.HaikuModel, Group: "claude-max", Supplier: "xcloud",
		Endpoint: "https://www.xcloudtoken.com/v1/messages", VisionEnabled: true, GroupMultiplier: "1", CashPerCredit: "0.5",
		InputCreditPerMillion: "0.1", OutputCreditPerMillion: "0.5", CacheReadCreditPerMillion: "0.01", CacheWrite5mCreditPerMillion: "0.125", CacheWrite1hCreditPerMillion: "0.2",
		QuoteEvidence: "sha256.8d4b47cfd89cb0af2407ec972e456d575b778c2e9032ca8c4fdfd64f8bfa7e58"}
}
func sandboxDigest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
func parseSandboxConfig(raw []byte, pin string) (support.ProviderConfig, error) {
	var cfg support.ProviderConfig
	if len(raw) > 16384 || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil || common.DecodeJsonStrict(bytes.NewReader(raw), &cfg) != nil ||
		cfg != sandboxConfig(cfg.APIKey) || len(cfg.APIKey) < 16 || sandboxDigest(cfg.APIKey) != pin || telegramCredential.MatchString(cfg.APIKey) {
		return support.ProviderConfig{}, errSandbox
	}
	// Reject case-folded aliases as well as unknown fields; never extract a
	// provider section from a bot, bridge or multi-provider config.
	var fields map[string]json.RawMessage
	canonical, _ := json.Marshal(cfg)
	var allowed map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(canonical, &allowed) != nil || len(fields) != len(allowed) {
		return support.ProviderConfig{}, errSandbox
	}
	for k := range fields {
		if _, ok := allowed[k]; !ok {
			return support.ProviderConfig{}, errSandbox
		}
	}
	return cfg, nil
}
func sandboxMount(mounts, id string) bool {
	for _, line := range strings.Split(mounts, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		a, b := strings.Fields(left), strings.Fields(right)
		if ok && len(a) > 5 && a[0] == id && a[4] == sandboxDir && len(b) > 0 {
			switch b[0] {
			case "ext4", "xfs", "btrfs", "zfs":
				return true
			}
		}
	}
	return false
}
func mountedSandboxDir() bool {
	d, err := os.Open(sandboxDir)
	if err != nil {
		return false
	}
	defer d.Close()
	meta, err := os.ReadFile("/proc/self/fdinfo/" + strconv.FormatUint(uint64(d.Fd()), 10))
	if err != nil {
		return false
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(meta), "\n") {
		if v, ok := strings.CutPrefix(line, "mnt_id:"); ok {
			return sandboxMount(string(mounts), strings.TrimSpace(v))
		}
	}
	return false
}

func TestLiveGraySandboxOnce(t *testing.T) {
	if os.Getenv("ZTAPI_GRAY_LIVE_ONCE") != "APPROVE_ONE_HAIKU_CALL" {
		t.Skip("one-shot paid acceptance disabled")
	}
	if runtime.GOOS != "linux" || flag.Lookup("test.run").Value.String() != "^TestLiveGraySandboxOnce$" {
		t.Fatal(errSandbox)
	}
	info, e := os.Lstat(sandboxDir)
	if e != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || !mountedSandboxDir() {
		t.Fatal("dedicated private evidence mount required")
	}
	path, err := filepath.EvalSymlinks(sandboxFile)
	info, e = os.Lstat(sandboxFile)
	if err != nil || path != sandboxFile || e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		t.Fatal("standalone protected provider file required")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(errSandbox)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		t.Fatal(errSandbox)
	}
	raw, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil {
		t.Fatal(errSandbox)
	}
	cfg, err := parseSandboxConfig(raw, os.Getenv("ZTAPI_GRAY_129_SHA256"))
	if err != nil {
		t.Fatal(errSandbox)
	}
	// Fresh transport, no environment proxy, idle connection, redirect or retry loop.
	p, err := support.NewHTTPProvider(cfg, &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 40 * time.Second})
	if err != nil {
		t.Fatal(errSandbox)
	}
	if err = runGraySandbox(t, sandboxDir, LocalTesseractOCR, p); err != nil {
		t.Fatal(err)
	}
}

type sandboxReceipt struct {
	CallID  *string `json:"call_id"`
	Outcome string  `json:"outcome"`
	Input   *int64  `json:"uncached_input_tokens"`
	Read    *int64  `json:"cache_read_tokens"`
	Write5m *int64  `json:"cache_write_5m_tokens"`
	Write1h *int64  `json:"cache_write_1h_tokens"`
	Output  *int64  `json:"output_tokens"`
	Quote   *string `json:"quote_u"`
	Actual  *string `json:"actual_u"`
}

// The receipt itself is the permanent lock. Updates replace it atomically:
// there is never an interval where another process can acquire its name.
func (r sandboxReceipt) persist(dir string, first bool) error {
	path := filepath.Join(dir, sandboxReceiptName)
	var f *os.File
	var err error
	if first {
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	} else {
		f, err = os.CreateTemp(dir, ".gray-receipt-*")
	}
	if err != nil {
		return errSandbox
	}
	if !first {
		defer os.Remove(f.Name())
	}
	err = json.NewEncoder(f).Encode(r)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err != nil || e != nil {
		return errSandbox
	}
	if !first && os.Rename(f.Name(), path) != nil {
		return errSandbox
	}
	if runtime.GOOS == "linux" {
		d, e := os.Open(dir)
		if e != nil {
			return errSandbox
		}
		defer d.Close()
		if d.Sync() != nil {
			return errSandbox
		}
	}
	return nil
}

func runGraySandbox(t *testing.T, dir string, ocr func(context.Context, *support.ImageInput) (string, error), p support.Provider) error {
	t.Helper()
	report := sandboxReceipt{Outcome: "not_dispatched"}
	if err := report.persist(dir, true); err != nil {
		return err
	}
	h, guard, _ := grayHarness(t, ocr) // SQLite :memory:, testTransport Telegram, no deployed services.
	h.cfg.Environment, h.cfg.GrayChannelID = sandboxEnv, 4
	h.cfg.Now = func() time.Time { return time.Now().UTC() }
	h.cfg.Bridge = nil
	h.restart()
	h.worker.knowledge = func(context.Context, string) (string, error) {
		return "合成测试知识：HTTP 错误请核对客户端接口地址。", nil
	}
	h.fileData = grayConfigScreenshot(t)
	start := time.Now().UTC()
	h.now = start
	const updateID = 2
	forwarded := false
	guard.fn = func(ctx context.Context, in support.ProviderInput) (support.ProviderResult, error) {
		refuse := support.ProviderResult{Outcome: "not_dispatched"}
		if forwarded || guard.calls != 1 || in.Image == nil || len(in.Messages) == 0 {
			return refuse, errSandbox
		}
		raw, e := base64.StdEncoding.DecodeString(in.Image.DataBase64)
		if e != nil {
			return refuse, errSandbox
		}
		size, e := png.DecodeConfig(bytes.NewReader(raw))
		m := in.Messages[len(in.Messages)-1]
		s, _ := m.Content.(string)
		if e != nil || size.Width != 900 || size.Height != 260 || m.Role != "user" || !strings.Contains(s, "503") {
			return refuse, errSandbox
		}
		var row inbox
		if h.db.WithContext(ctx).Take(&row, "update_id = ?", updateID).Error != nil || row.CallID == "" {
			return refuse, errSandbox
		}
		id := sandboxDigest(row.CallID)
		report.CallID, report.Outcome = &id, "dispatch_unknown"
		if report.persist(dir, false) != nil {
			return refuse, errSandbox
		}
		forwarded = true
		return p.Complete(ctx, in)
	}
	u := grayPhoto(h, updateID, 9, "@ztapi_bot 请说明图中的 HTTP 错误码和下一项排查步骤。")
	h.updates = []Update{u}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	stepErr := h.worker.Step(ctx) // exactly one Step, never Run/poll retries.
	collect, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	rows, err := support.ReadFinancialUsage(collect, h.db, start.Add(-time.Second), time.Now().UTC().Add(time.Second))
	if err != nil || len(rows) != 1 {
		return errSandbox
	}
	uq := rows[0]
	if uq.Environment != sandboxEnv || uq.ChannelID != 4 || uq.Model != support.HaikuModel || uq.CallID == "" {
		return errSandbox
	}
	id := sandboxDigest(uq.CallID)
	if !forwarded {
		report.CallID, report.Outcome = &id, "not_dispatched"
		if err := report.persist(dir, false); err != nil {
			return err
		}
		return errSandbox
	}
	if report.CallID == nil || *report.CallID != id || !uq.Dispatched {
		return errSandbox
	}
	switch uq.Outcome {
	case "completed", "upstream_error", "upstream_transport", "upstream_auth", "upstream_rate_limit", "upstream_http_error", "invalid_response", "usage_missing", "usage_conflict", "quote_unrepresentable", "empty_output", "provider_panic", "interrupted":
		report.Outcome = uq.Outcome
	}
	q, valid := support.ReadHaikuQuote(uq)
	if valid {
		report.Input, report.Read, report.Write5m, report.Write1h, report.Output = &q.UncachedInput, &q.Read, &q.Write5m, &q.Write1h, &q.Output
		report.Quote = uq.QuoteCostU
	}
	if uq.ActualCostU != nil && uq.ActualEvidence != "" && grayAmount.MatchString(*uq.ActualCostU) {
		report.Actual = uq.ActualCostU
	}
	if report.persist(dir, false) != nil || stepErr != nil || !valid || report.Outcome != "completed" || !forwarded || guard.calls != 1 || h.provider.calls != 0 {
		return errSandbox
	}
	if len(h.sent) != 1 || h.sent[0].ChatID != u.Message.Chat.ID || !strings.Contains(h.sent[0].Text, "503") {
		return errSandbox
	}
	return nil
}

func TestGraySandboxOfflineOnce(t *testing.T) {
	for _, fail := range []bool{false, true} {
		dir := t.TempDir()
		calls := 0
		cfg := sandboxConfig(strings.Repeat("fixture", 5))
		p, err := support.NewHTTPProvider(cfg, &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			receipt := sandboxReadFixture(t, dir)
			if receipt["outcome"] != "dispatch_unknown" || receipt["call_id"] == nil {
				t.Fatal("missing durable pre-send receipt")
			}
			if fail {
				return nil, context.DeadlineExceeded
			}
			return testResponse(200, `{"type":"message","role":"assistant","content":[{"type":"text","text":"HTTP 503"}],"usage":{"input_tokens":11,"output_tokens":13,"cache_read_input_tokens":7,"cache_creation_input_tokens":8,"cache_creation":{"ephemeral_5m_input_tokens":3,"ephemeral_1h_input_tokens":5}}}`), nil
		})})
		if err != nil {
			t.Fatal("mock configuration")
		}
		ocr := func(context.Context, *support.ImageInput) (string, error) {
			return "Client configuration Base URL: example.invalid HTTP 503", nil
		}
		err = runGraySandbox(t, dir, ocr, p)
		if (err != nil) != fail {
			t.Fatal("wrong attempt result")
		}
		rec := sandboxReadFixture(t, dir)
		if len(rec) != 9 || rec["actual_u"] != nil || len(rec["call_id"].(string)) != 64 {
			t.Fatal("unexpected public receipt")
		}
		if fail {
			if rec["outcome"] != "upstream_transport" || rec["quote_u"] != nil || rec["output_tokens"] != nil {
				t.Fatal("ambiguous cost converted to zero")
			}
		} else if rec["outcome"] != "completed" || rec["uncached_input_tokens"] != float64(11) || rec["cache_read_tokens"] != float64(7) || rec["cache_write_5m_tokens"] != float64(3) || rec["cache_write_1h_tokens"] != float64(5) || rec["output_tokens"] != float64(13) || rec["quote_u"] == nil {
			t.Fatal("incomplete financial projection")
		}
		if runGraySandbox(t, dir, ocr, p) == nil || calls != 1 {
			t.Fatal("duplicate invocation not blocked")
		}
	}
}

func sandboxReadFixture(t *testing.T, dir string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, sandboxReceiptName))
	var v map[string]any
	if err != nil || json.Unmarshal(raw, &v) != nil {
		t.Fatal("receipt unavailable")
	}
	return v
}

func TestGraySandboxOfflineConfig(t *testing.T) {
	cfg := sandboxConfig(strings.Repeat("fixture", 5))
	b, _ := json.Marshal(cfg)
	pin := sandboxDigest(cfg.APIKey)
	if _, err := parseSandboxConfig(b, pin); err != nil {
		t.Fatal("valid fixture rejected")
	}
	for _, raw := range [][]byte{append([]byte(`{"bridge_token":"synthetic",`), b[1:]...), append([]byte(`{"bot_token":"synthetic",`), b[1:]...), append([]byte(`{"channel_id":4,`), b[1:]...), bytes.Replace(b, []byte(`"channel_id":4`), []byte(`"channel_id":129`), 1), bytes.Replace(b, []byte(support.HaikuModel), []byte("legacy"), 1)} {
		if _, err := parseSandboxConfig(raw, pin); err == nil {
			t.Fatal("mixed or unauthorized config accepted")
		}
	}
	if _, err := parseSandboxConfig(b, strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong dedicated fingerprint accepted")
	}
}

func TestGraySandboxOfflineMountAndRefusedDispatch(t *testing.T) {
	mounts := "10 1 0:1 / /evidence rw - ext4 /dev/unit rw\n11 10 0:2 / /evidence rw - tmpfs tmpfs rw"
	if !sandboxMount(mounts, "10") || sandboxMount(mounts, "11") || sandboxMount(mounts, "12") {
		t.Fatal("incorrect mounted evidence identity")
	}
	dir := t.TempDir()
	fake := &fakeProvider{}
	ocr := func(context.Context, *support.ImageInput) (string, error) {
		return "Client configuration HTTP 502", nil
	}
	if runGraySandbox(t, dir, ocr, fake) == nil || fake.calls != 0 {
		t.Fatal("wrong visual evidence was dispatched")
	}
	rec := sandboxReadFixture(t, dir)
	if rec["call_id"] == nil || rec["outcome"] != "not_dispatched" || rec["quote_u"] != nil || rec["actual_u"] != nil {
		t.Fatal("missing receipt for admitted but refused request")
	}
}
