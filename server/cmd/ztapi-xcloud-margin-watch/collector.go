package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	origin           = "https://www.xcloudtoken.com"
	maxBody          = 2_000_000
	maxStatementRows = 2048
)

var (
	errCoverage   = errors.New("visible rows read; time-window coverage unproven; watermark unchanged")
	errUnresolved = errors.New("one or more rows unresolved; watermark unchanged")
	errResponse   = errors.New("invalid supplier response; watermark unchanged")
	keyPattern    = regexp.MustCompile(`^sk-[A-Za-z0-9_-]{10,150}$`)
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
	hashPattern   = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

var groups = map[string]string{
	"claude-haiku-5-5": "claude-max", "claude-sonnet-5-5": "claude-max", "claude-fable-5-2": "claude-max",
	"gpt-6.1-terra": "gpt-plus", "gpt-6.2-astra": "gpt-plus", "gpt-6.2-sol": "gpt-plus",
}

// An operator-reviewed account funding basis, not a supplier rate inferred from tokens.
type cashBasis struct {
	Group              string `json:"group"`
	KeySHA256          string `json:"credential_sha256"`
	QuotaPerCredit     int64  `json:"quota_per_credit"`
	CashPerCredit      string `json:"cash_u_per_credit"`
	From               int64  `json:"valid_from_unix"`
	Until              int64  `json:"valid_until_unix"`
	RateEvidenceSHA256 string `json:"rate_evidence_sha256"`
}

func (b cashBasis) valid(key string) bool {
	return keyPattern.MatchString(key) && b.KeySHA256 == sum(key) && (b.Group == "claude-max" || b.Group == "gpt-plus") &&
		b.QuotaPerCredit == 500000 && b.CashPerCredit == "0.5" && hashPattern.MatchString(b.RateEvidenceSHA256) && b.From > 0 && b.Until > b.From
}

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

type debit struct {
	bill, request, source, group, evidence, credential string
	channel                                            int
	cash, occurred                                     int64
	usage                                              *model.XcloudCollectedUsage
}

func (f debit) sampleDebit() model.XcloudSampleDebit {
	return model.XcloudSampleDebit{BillID: f.bill, CredentialSHA256: f.credential, UpstreamRequestID: f.request, SourceModel: f.source, Group: f.group, CashMicroU: f.cash, EvidenceSHA256: f.evidence}
}

type report struct {
	Recorded, Unresolved, Healthy int
	Blocked                       []string
}
type object map[string]json.RawMessage

func field[T any](m object, k string) (T, bool) {
	var v T
	raw := m[k]
	ok := len(raw) > 0 && !bytes.Equal(raw, []byte("null")) && common.Unmarshal(raw, &v) == nil
	return v, ok
}

func readClient(rt http.RoundTripper) *http.Client {
	if rt == nil {
		rt = &http.Transport{DisableCompression: true, MaxResponseHeaderBytes: 32 << 10}
	}
	return &http.Client{Transport: rt, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type supplierRateLimitError struct {
	retryAfter time.Duration
}

func (e supplierRateLimitError) Error() string {
	return "supplier read returned HTTP 429; watermark unchanged"
}

func parseSupplierRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if sec, err := strconv.Atoi(raw); err == nil && sec > 0 {
		return clampRetryAfter(time.Duration(sec) * time.Second)
	}
	if t, err := http.ParseTime(raw); err == nil && t.After(now) {
		return clampRetryAfter(t.Sub(now))
	}
	return 0
}

func clampRetryAfter(d time.Duration) time.Duration {
	if d < 65*time.Second {
		return 65 * time.Second
	}
	if d > 300*time.Second {
		return 300 * time.Second
	}
	return d
}

func read(ctx context.Context, c *http.Client, path, key string) (object, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+path, nil)
	if err != nil {
		return nil, errResponse
	}
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := c.Do(req)
	if err != nil {
		return nil, errors.New("supplier read unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests {
		return nil, supplierRateLimitError{retryAfter: parseSupplierRetryAfter(res.Header.Get("Retry-After"), time.Now())}
	}
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("supplier read returned HTTP %d; watermark unchanged", res.StatusCode)
	}
	buf, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	var obj object
	if err != nil || len(buf) > maxBody || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(buf)) != nil || common.Unmarshal(buf, &obj) != nil || obj == nil {
		return nil, errResponse
	}
	return obj, nil
}

func collect(ctx context.Context, c *http.Client, key string, b cashBasis, record func(debit) error) (report, error) {
	return scan(ctx, c, key, b, false, record)
}

func visibleRows(ctx context.Context, c *http.Client, key string, b cashBasis) ([]object, error) {
	if !b.valid(key) {
		return nil, errors.New("unverified credential or funding basis")
	}
	status, e := read(ctx, c, "/api/status", "")
	if e != nil {
		return nil, e
	}
	d, _ := field[object](status, "data")
	unit, _ := field[int64](d, "quota_per_unit")
	if ok, _ := field[bool](status, "success"); status["success"] != nil && !ok || unit != b.QuotaPerCredit {
		return nil, errors.New("supplier quota unit unconfirmed")
	}
	env, e := read(ctx, c, "/api/log/token", key)
	if e != nil {
		return nil, e
	}
	ok, _ := field[bool](env, "success")
	if !ok {
		return nil, errResponse
	}
	rows, valid := field[[]object](env, "data")
	if !valid {
		data, _ := field[object](env, "data")
		rows, valid = field[[]object](data, "items")
	}
	if !valid || len(rows) > maxStatementRows {
		return nil, errResponse
	}
	return rows, nil
}

func scan(ctx context.Context, c *http.Client, key string, b cashBasis, wholeKey bool, record func(debit) error) (report, error) {
	var result report
	rows, e := visibleRows(ctx, c, key, b)
	if e != nil {
		return result, e
	}
	// The reviewed bill identity is a single consumption row per gateway request.
	// Count first: recording the first of two competing rows would be irreversible.
	counts := make(map[string]int)
	for _, row := range rows {
		id, _ := field[string](row, "request_id")
		kind, _ := field[int](row, "type")
		q, hasQ := field[int64](row, "quota")
		if kind != 5 || !hasQ || q != 0 {
			counts[id]++
		}
	}
	for _, row := range rows {
		name, hasModel := field[string](row, "model_name")
		if !hasModel || name == "" {
			result.Unresolved++
			continue
		}
		wanted, inScope := groups[name]
		if !inScope {
			if wholeKey {
				result.Unresolved++
			}
			continue
		}
		group, _ := field[string](row, "group")
		kind, _ := field[int](row, "type")
		q, hasQ := field[int64](row, "quota")
		if !wholeKey && kind == 5 && hasQ && q == 0 {
			continue
		} // Explicitly non-debit diagnostics, not evidence of free use.
		id, _ := field[string](row, "request_id")
		ts, _ := field[int64](row, "created_at")
		if wanted != group || group != b.Group || kind != 2 || !hasQ || q <= 0 || !idPattern.MatchString(id) || counts[id] != 1 || ts <= 0 || (!wholeKey && (ts < b.From || ts >= b.Until)) {
			result.Unresolved++
			continue
		}
		f := makeDebit(b, id, name, ts, q)
		if ctx.Err() != nil {
			return result, errors.New("collection interrupted")
		}
		if record(f) != nil {
			result.Unresolved++
			continue
		}
		result.Recorded++
	}
	if result.Unresolved != 0 {
		return result, errUnresolved
	}
	// This endpoint has no evidenced complete-window / pagination contract.
	// Neither empty results nor a successful import can advance a route.
	return result, errCoverage
}

func channelFor(group string) int {
	if group == "claude-max" {
		return 4
	}
	return 7
}
func makeDebit(b cashBasis, id, source string, ts, q int64) debit {
	bill := sum("xcloud/token-debit/v1\x00" + b.KeySHA256 + "\x00" + id)
	projection, _ := common.Marshal([]any{"xcloud/quota-receipt/v1", b.KeySHA256, id, source, b.Group, 2, ts, q, b.QuotaPerCredit, b.CashPerCredit, b.RateEvidenceSHA256})
	return debit{bill: bill, request: id, source: source, group: b.Group, credential: b.KeySHA256, channel: channelFor(b.Group), cash: q, occurred: ts, evidence: sum(string(projection))}
}
