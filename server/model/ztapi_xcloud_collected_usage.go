package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const xcloudCollectedAutoSource = "xcloud_collected_auto_v1"

// Only normalized numeric billing evidence is persisted; supplier log content,
// account data and request metadata are deliberately excluded.
type XcloudCollectedUsage struct {
	OccurredAt int64  `json:"occurred_at"`
	Semantic   string `json:"semantic"`
	Input      int64  `json:"input_tokens"`
	Output     int64  `json:"output_tokens"`
	Read       int64  `json:"cache_read"`
	Write5m    int64  `json:"cache_write_5m"`
	Write1h    int64  `json:"cache_write_1h"`
	Expression string `json:"expression"`
	Tier       string `json:"tier"`
	GroupRatio string `json:"group_ratio"`
}

type XcloudCollectedUsageReceipt struct {
	BillID         string `gorm:"type:varchar(128);primaryKey"`
	SettlementID   uint   `gorm:"not null;index"`
	EvidenceSHA256 string `gorm:"type:char(64);not null"`
	UsageJSON      string `gorm:"type:text;not null"`
	UsageSHA256    string `gorm:"type:char(64);not null"`
	Conflicted     bool   `gorm:"not null"`
	RecordedAt     int64  `gorm:"not null"`
}

func (XcloudCollectedUsageReceipt) TableName() string            { return "ztapi_xcloud_collected_usage_receipts" }
func (*XcloudCollectedUsageReceipt) BeforeUpdate(*gorm.DB) error { return ErrZTAPISettlementConflict }
func (*XcloudCollectedUsageReceipt) BeforeDelete(*gorm.DB) error { return ErrZTAPISettlementConflict }

func (u XcloudCollectedUsage) quantities() []ZTAPIAttemptBillingQuantity {
	qs := []ZTAPIAttemptBillingQuantity{{"input_tokens", u.Input}, {"output_tokens", u.Output}, {"cache_read", u.Read}, {"cache_write_5m", u.Write5m}, {"cache_write_1h", u.Write1h}}
	out := qs[:0]
	for _, q := range qs {
		if q.Quantity > 0 {
			out = append(out, q)
		}
	}
	return out
}

// The supplier's per-receipt expression is not our selling price. Evaluate
// only the existing bounded expression grammar and require its debit to agree
// with the independently sampled cash record (500000 quota per credit).
func (u XcloudCollectedUsage) valid(cash int64) bool {
	if cash <= 0 || u.OccurredAt <= 0 || (u.Semantic != "anthropic" && u.Semantic != "openai") {
		return false
	}
	for _, n := range []int64{u.Input, u.Output, u.Read, u.Write5m, u.Write1h} {
		if n < 0 || n > math.MaxInt32 {
			return false
		}
	}
	ratio, err := decimal.NewFromString(u.GroupRatio)
	if err != nil || !ratio.IsPositive() || ratio.GreaterThan(decimal.NewFromInt(100)) || ratio.String() != u.GroupRatio {
		return false
	}
	tiers, err := ztapiXcloudTiers20261128(u.Expression)
	if err != nil {
		return false
	}
	prompt := u.Input + u.Read + u.Write5m + u.Write1h
	for _, t := range tiers {
		if t.name != u.Tier || prompt < t.min || (t.max != 0 && prompt > t.max) {
			continue
		}
		cost := decimal.Zero
		for _, q := range u.quantities() {
			rate, ok := t.rates[q.Dimension]
			if !ok {
				return false
			}
			cost = cost.Add(rate.Mul(decimal.NewFromInt(q.Quantity)))
		}
		return cost.Mul(ratio).Mul(decimal.RequireFromString("0.5")).Round(0).Equal(decimal.NewFromInt(cash))
	}
	return false
}

func xcloudUsageInt(m map[string]json.RawMessage, k string) (int64, bool) {
	var v *int64
	if json.Unmarshal(m[k], &v) != nil || v == nil {
		return 0, false
	}
	return *v, true
}

func xcloudUsageString(m map[string]json.RawMessage, k string) (string, bool) {
	var v *string
	if json.Unmarshal(m[k], &v) != nil || v == nil {
		return "", false
	}
	return *v, true
}

func xcloudUsageObject(raw []byte) (map[string]json.RawMessage, bool) {
	var v map[string]json.RawMessage
	returnObject := len(raw) > 0 && len(raw) <= 1<<20 && common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) == nil && json.Unmarshal(raw, &v) == nil && v != nil
	return v, returnObject
}

func xcloudUsageOther(raw []byte) (map[string]json.RawMessage, bool) {
	var str string
	if json.Unmarshal(raw, &str) == nil {
		raw = []byte(str)
	}
	return xcloudUsageObject(raw)
}

func xcloudDiagnosticHasNoBilling(raw json.RawMessage, depth int) bool {
	if depth < 0 {
		return false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) == nil && obj != nil {
		for k, v := range obj {
			lower := strings.ToLower(k)
			if strings.Contains(lower, "cache") || strings.Contains(lower, "token") || strings.Contains(lower, "billing") || strings.Contains(lower, "audio") || strings.Contains(lower, "image") || strings.Contains(lower, "tool_use") || strings.Contains(lower, "quota") || strings.Contains(lower, "multiplier") || strings.Contains(lower, "ratio") {
				d, e := decimal.NewFromString(string(v))
				if e != nil || !d.IsZero() {
					return false
				}
			} else if !xcloudDiagnosticHasNoBilling(v, depth-1) {
				return false
			}
		}
		return true
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		for _, v := range list {
			if !xcloudDiagnosticHasNoBilling(v, depth-1) {
				return false
			}
		}
	}
	return true
}

// Parse a single, already ownership-checked positive supplier log row.
// Unknown/bad billing fields disqualify auto-settlement, not cost collection.
func ParseXcloudCollectedUsage(raw []byte, f XcloudSampleDebit) (*XcloudCollectedUsage, bool) {
	row, ok := xcloudUsageObject(raw)
	if !ok {
		return nil, false
	}
	for k, v := range row {
		switch k {
		case "prompt_tokens", "completion_tokens", "quota", "token_id", "token_name", "type", "other", "id", "created_at", "request_id", "model_name", "group", "content", "ip", "is_stream", "user_id", "username", "channel", "channel_name", "use_time":
			continue
		}
		lower := strings.ToLower(k)
		if strings.Contains(lower, "token") || strings.Contains(lower, "cache") || strings.Contains(lower, "billing") || strings.Contains(lower, "ratio") || strings.Contains(lower, "quota") || strings.Contains(lower, "audio") || strings.Contains(lower, "image") || strings.Contains(lower, "usage") || strings.Contains(lower, "tool") {
			d, e := decimal.NewFromString(string(v))
			if e != nil || !d.IsZero() {
				return nil, false
			}
		} else if !xcloudDiagnosticHasNoBilling(v, 8) {
			return nil, false
		}
	}
	other, ok := xcloudUsageOther(row["other"])
	if !ok {
		return nil, false
	}
	q, qok := xcloudUsageInt(row, "quota")
	typ, tok := xcloudUsageInt(row, "type")
	ts, tsok := xcloudUsageInt(row, "created_at")
	p, pok := xcloudUsageInt(row, "prompt_tokens")
	c, cok := xcloudUsageInt(row, "completion_tokens")
	name, _ := xcloudUsageString(row, "model_name")
	group, _ := xcloudUsageString(row, "group")
	wire, _ := xcloudUsageString(row, "request_id")
	alternate, _ := xcloudUsageString(other, "request_id")
	if !qok || !tok || !tsok || !pok || !cok || q != f.CashMicroU || typ != 2 || name != f.SourceModel || group != f.Group || (wire != f.UpstreamRequestID && alternate != f.UpstreamRequestID) || (wire != "" && alternate != "" && wire != alternate) {
		return nil, false
	}
	semantic, _ := xcloudUsageString(other, "usage_semantic")
	mode, _ := xcloudUsageString(other, "billing_mode")
	source, _ := xcloudUsageString(other, "billing_source")
	unit, _ := xcloudUsageString(other, "billing_unit")
	tier, _ := xcloudUsageString(other, "matched_tier")
	expr64, _ := xcloudUsageString(other, "expr_b64")
	if mode != "tiered_expr" || source != "wallet" || unit != "token" || len(expr64) > 12000 {
		return nil, false
	}
	expr, err := base64.StdEncoding.Strict().DecodeString(expr64)
	if err != nil {
		return nil, false
	}
	read, rok := xcloudUsageInt(other, "cache_tokens")
	writes, wok := xcloudUsageInt(other, "cache_creation_tokens")
	w5, w1 := int64(0), int64(0)
	if _, exists := other["claude_cache_creation_5_m_tokens"]; exists {
		w5, ok = xcloudUsageInt(other, "claude_cache_creation_5_m_tokens")
		if !ok {
			return nil, false
		}
	}
	if _, exists := other["claude_cache_creation_1_h_tokens"]; exists {
		w1, ok = xcloudUsageInt(other, "claude_cache_creation_1_h_tokens")
		if !ok {
			return nil, false
		}
	}
	if !rok || !wok || w5 < 0 || w1 < 0 || w5 > math.MaxInt32 || w1 > math.MaxInt32 || writes != w5+w1 || read < 0 || read > math.MaxInt32 || p < 0 || p > math.MaxInt32 || c < 0 || c > math.MaxInt32 {
		return nil, false
	}
	input := p
	if semantic == "openai" {
		input -= read + writes
	}
	if semantic != "openai" && semantic != "anthropic" {
		return nil, false
	}
	ratio, err := decimal.NewFromString(string(other["group_ratio"]))
	if err != nil {
		return nil, false
	}
	userRatio, err := decimal.NewFromString(string(other["user_group_ratio"]))
	if err != nil || (!userRatio.Equal(decimal.NewFromInt(-1)) && !userRatio.Equal(ratio)) {
		return nil, false
	}
	// For tiered expressions, legacy ratios are only admitted at known zero.
	for _, k := range []string{"cache_creation_ratio", "cache_ratio", "completion_ratio", "model_ratio"} {
		if v, exists := other[k]; exists {
			d, e := decimal.NewFromString(string(v))
			if e != nil || !d.IsZero() {
				return nil, false
			}
		}
	}
	if v, exists := other["model_price"]; exists {
		d, e := decimal.NewFromString(string(v))
		if e != nil || !(d.IsZero() || d.Equal(decimal.NewFromInt(-1))) {
			return nil, false
		}
	}
	// Nested native counters may be omitted. If present they must agree with
	// the independent top-level counters, never overwrite them.
	if v, exists := other["billing_usage"]; exists && !bytes.Equal(v, []byte("null")) {
		b, ok := xcloudUsageObject(v)
		if !ok || len(b) != 2 {
			return nil, false
		}
		s, _ := xcloudUsageString(b, "semantic")
		cu, ok := xcloudUsageObject(b["claude_usage"])
		if !ok || s != "anthropic" || semantic != "anthropic" {
			return nil, false
		}
		for k, want := range map[string]int64{"input_tokens": input, "output_tokens": c, "cache_read_input_tokens": read, "cache_creation_input_tokens": writes} {
			n, ok := xcloudUsageInt(cu, k)
			if !ok || n != want {
				return nil, false
			}
		}
		for k := range cu {
			if k != "input_tokens" && k != "output_tokens" && k != "cache_read_input_tokens" && k != "cache_creation_input_tokens" && k != "cache_creation" {
				return nil, false
			}
		}
		if cc, exists := cu["cache_creation"]; exists && !bytes.Equal(cc, []byte("null")) {
			m, ok := xcloudUsageObject(cc)
			if !ok || len(m) != 2 {
				return nil, false
			}
			a, aok := xcloudUsageInt(m, "ephemeral_5m_input_tokens")
			b, bok := xcloudUsageInt(m, "ephemeral_1h_input_tokens")
			if !aok || !bok || a != w5 || b != w1 {
				return nil, false
			}
		} else if writes != 0 {
			return nil, false
		}
	}
	for k, v := range other {
		switch k {
		case "request_id", "usage_semantic", "billing_mode", "billing_source", "billing_unit", "matched_tier", "expr_b64", "group_ratio", "user_group_ratio", "cache_tokens", "cache_creation_tokens", "claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens", "cache_creation_ratio", "cache_ratio", "completion_ratio", "model_ratio", "model_price", "billing_usage":
			continue
		case "claude", "frt", "reasoning_effort", "request_conversion", "request_path", "stream_status":
			if !xcloudDiagnosticHasNoBilling(v, 8) {
				return nil, false
			}
			continue
		}
		// Never guess an extra paid quantity or rate. Unknown scalar zero is
		// harmless; unknown structured counters require a reviewed mapping.
		d, e := decimal.NewFromString(string(v))
		if e != nil || !d.IsZero() {
			return nil, false
		}
	}
	u := XcloudCollectedUsage{OccurredAt: ts, Semantic: semantic, Input: input, Output: c, Read: read, Write5m: w5, Write1h: w1, Expression: string(expr), Tier: tier, GroupRatio: ratio.String()}
	if !u.valid(f.CashMicroU) {
		return nil, false
	}
	return &u, true
}

func collectedUsageDigest(f XcloudSampleDebit, raw string) string {
	data, _ := common.Marshal([]any{"xcloud-collected-usage-v1", f.CredentialSHA256, f.BillID, f.UpstreamRequestID, f.SourceModel, f.Group, f.EvidenceSHA256, f.CashMicroU, raw})
	return ztapiSupplierRefundHash(string(data))
}

func recordXcloudCollectedUsageTx(tx *gorm.DB, f XcloudSampleDebit, settlement uint, u *XcloudCollectedUsage) error {
	var saved XcloudCollectedUsageReceipt
	err := tx.Where("bill_id = ?", f.BillID).Take(&saved).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if u == nil || !u.valid(f.CashMicroU) {
		if err == nil && !saved.Conflicted {
			return tx.Model(&saved).UpdateColumn("conflicted", true).Error
		}
		return nil
	}
	raw, e := common.Marshal(u)
	if e != nil {
		return e
	}
	digest := collectedUsageDigest(f, string(raw))
	if err == nil {
		if saved.SettlementID != settlement || saved.EvidenceSHA256 != f.EvidenceSHA256 || saved.UsageSHA256 != digest || saved.UsageJSON != string(raw) {
			return tx.Model(&saved).UpdateColumn("conflicted", true).Error
		}
		return nil
	}
	var s ZTAPIRequestSettlement
	if e = tx.Select("status", "dispatched").Take(&s, settlement).Error; e != nil {
		return e
	}
	if !s.Dispatched || (s.Status != ZTAPISettlementPending && s.Status != ZTAPISettlementReserved) {
		return nil
	}
	return tx.Create(&XcloudCollectedUsageReceipt{BillID: f.BillID, SettlementID: settlement, EvidenceSHA256: f.EvidenceSHA256, UsageJSON: string(raw), UsageSHA256: digest, RecordedAt: time.Now().Unix()}).Error
}

func loadXcloudCollectedUsage(tx *gorm.DB, settlement uint, bill string, lock bool) (XcloudCollectedUsageReceipt, xcloudSampleBill, XcloudCollectedUsage, error) {
	var receipt XcloudCollectedUsageReceipt
	var debit xcloudSampleBill
	var usage XcloudCollectedUsage
	query := func() *gorm.DB {
		q := tx.Session(&gorm.Session{})
		if lock {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		return q
	}
	if err := query().Where("bill_id = ?", bill).Take(&debit).Error; err != nil {
		return receipt, debit, usage, err
	}
	if err := query().Where("bill_id = ?", bill).Take(&receipt).Error; err != nil {
		return receipt, debit, usage, err
	}
	if receipt.Conflicted || receipt.SettlementID != settlement || debit.SettlementID != settlement || debit.BillID != ztapiSupplierRefundHash("xcloud/token-debit/v1\x00"+debit.CredentialSHA256+"\x00"+debit.UpstreamRequestID) || receipt.EvidenceSHA256 != debit.EvidenceSHA256 || receipt.UsageSHA256 != collectedUsageDigest(debit.XcloudSampleDebit, receipt.UsageJSON) || common.UnmarshalJsonStr(receipt.UsageJSON, &usage) != nil || !usage.valid(debit.CashMicroU) {
		return receipt, debit, usage, ErrZTAPISettlementConflict
	}
	return receipt, debit, usage, nil
}

func xcloudCollectedMissingReason(raw string) bool {
	return raw == ZTAPIMissingUpstreamBillingUnconfirmed || raw == `["upstream_usage_missing"]`
}

// For an interrupted native Messages stream only, the collector's independently
// claimed, immutable wire can supply the missing attempt identity. The caller
// must revalidate and bind it inside the finalization transaction.
func collectedMessagesWire(a ZTAPIRequestAttempt, bill xcloudSampleBill) bool {
	return a.Attempt == 1 && a.ChannelID == 4 && a.Protocol == "/v1/messages" && a.HTTPStatus == 200 &&
		!a.SafetyOutcome && a.UpstreamRequestID == "" && a.CredentialVersion == bill.CredentialSHA256 &&
		bill.UpstreamRequestID != "" && ztapiSupplierCodePattern.MatchString(bill.UpstreamRequestID)
}

func xcloudCollectedSubmission(row ZTAPIRequestSettlement, a ZTAPIRequestAttempt, receipt XcloudCollectedUsageReceipt, bill xcloudSampleBill, u XcloudCollectedUsage) ZTAPIAttemptBillingSubmission {
	ref := fmt.Sprintf("xcloud:%s:sha256:%s:usage:%s", bill.UpstreamRequestID, bill.EvidenceSHA256, receipt.UsageSHA256)
	return ZTAPIAttemptBillingSubmission{Source: xcloudCollectedAutoSource, ProofID: bill.BillID, RequestID: row.RequestID, UserID: row.UserID, Attempt: a.Attempt, ChannelID: a.ChannelID, CredentialVersion: a.CredentialVersion, UpstreamRequestID: a.UpstreamRequestID, UpstreamBillID: bill.BillID, Kind: "billed", UsageSemantic: u.Semantic, Usage: u.quantities(), EvidenceReference: ref, DistinctUsageReference: ref}
}

// Reserve the system source for this locked internal transaction. It uses
// the same immutable proof/approval and price validation as operator review,
// without impersonating an administrator or introducing a public approval API.
func xcloudCollectedAutomaticApprovalTx(tx *gorm.DB, row *ZTAPIRequestSettlement, sub ZTAPIAttemptBillingSubmission, priced ZTAPIAttemptBillingPriced) error {
	if err := normalizeZTAPIAttemptBillingSubmission(&sub); err != nil {
		return err
	}
	if err := EnsureZTAPIAttemptBillingReviewsTx(tx, row); err != nil {
		return err
	}
	var review ZTAPIAttemptBillingReview
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("settlement_id = ? AND attempt = ?", row.ID, sub.Attempt).Take(&review).Error; err != nil {
		return err
	}
	if review.Status != "pending" || review.AppliedProofID != 0 {
		return ErrZTAPISettlementConflict
	}
	payload, err := common.Marshal(sub)
	if err != nil {
		return err
	}
	identity, _ := common.Marshal([]string{sub.Source, sub.ProofID})
	proof := ZTAPIAttemptBillingProof{ProofKey: ztapiSupplierRefundHash(string(identity)), Source: sub.Source, ProofID: sub.ProofID, RequestID: sub.RequestID, Attempt: sub.Attempt, SubmissionJSON: string(payload), PayloadHash: ztapiSupplierRefundHash(string(payload)), Status: "approved", PendingReason: "billing_application_pending"}
	if err = tx.Create(&proof).Error; err != nil {
		return err
	}
	if overlapping, err := overlappingZTAPIAttemptUsageTx(tx, row, sub, proof.ID); err != nil {
		return err
	} else if overlapping {
		return ErrZTAPIAttemptBillingConflict
	}
	if _, err = validateZTAPIAttemptPrice(row, sub, &priced); err != nil {
		return err
	}
	pricedRaw, err := common.Marshal(priced)
	if err != nil || len(pricedRaw) > 65536 {
		return ErrZTAPIAttemptBillingConflict
	}
	approval := ZTAPIAttemptBillingApproval{ProofID: proof.ID, ReviewID: review.ID, OperatorID: 0, VerificationReference: sub.EvidenceReference, PayloadHash: proof.PayloadHash, PriceSnapshotHash: ztapiSupplierRefundHash(row.PriceSnapshotJSON), PricedJSON: string(pricedRaw), ApplyTarget: "pending_final", PendingUsageJSON: row.UsageJSON, PendingMissingDimensionsJSON: row.MissingDimensionsJSON}
	key := ztapiSupplierRefundHash(string(identity))
	approval.UsageIdentityKey = &key
	approval.PricedHash = ztapiAttemptBillingApprovalDigest(approval)
	if err = tx.Create(&approval).Error; err != nil {
		return err
	}
	return tx.Model(&review).Updates(map[string]any{"applied_proof_id": proof.ID, "pending_reason": "billing_application_pending"}).Error
}

func xcloudCollectedApprovalMatches(tx *gorm.DB, row *ZTAPIRequestSettlement, p ZTAPIAttemptBillingProof, approval ZTAPIAttemptBillingApproval) bool {
	if p.Source != xcloudCollectedAutoSource || approval.ApplyTarget != "pending_final" || approval.OperatorID != 0 {
		return false
	}
	input, err := validateZTAPIAttemptProof(p)
	if err != nil {
		return false
	}
	receipt, bill, u, err := loadXcloudCollectedUsage(tx, row.ID, input.UpstreamBillID, false)
	if err != nil {
		return false
	}
	var a ZTAPIRequestAttempt
	if err = tx.Where("settlement_id = ? AND attempt = ?", row.ID, input.Attempt).Take(&a).Error; err != nil {
		return false
	}
	expected := xcloudCollectedSubmission(*row, a, receipt, bill, u)
	if normalizeZTAPIAttemptBillingSubmission(&expected) != nil {
		return false
	}
	data, err := common.Marshal(expected)
	return err == nil && string(data) == p.SubmissionJSON && approval.VerificationReference == input.EvidenceReference
}

// Reconcile only a single, independently collected and still unambiguous
// charged request. The wallet, review, immutable proof and sample pass commit
// together; the collector itself cannot invoke this path.
func FinalizeZTAPICollectedXcloudBilling(ctx context.Context, settlement uint, billID string, now time.Time, pricer ZTAPIAttemptBillingPricer) (*ZTAPIRequestSettlement, error) {
	if DB == nil || ctx == nil || settlement == 0 || pricer == nil {
		return nil, ErrZTAPIAttemptBillingInvalid
	}
	var expected ZTAPIRequestSettlement
	if err := DB.WithContext(ctx).Take(&expected, settlement).Error; err != nil {
		return nil, err
	}
	if expected.Status != ZTAPISettlementPending || !expected.Dispatched || !xcloudCollectedMissingReason(expected.MissingDimensionsJSON) {
		return nil, ErrZTAPISettlementPending
	}
	receipt, bill, u, err := loadXcloudCollectedUsage(DB.WithContext(ctx), settlement, billID, false)
	if err != nil {
		return nil, fmt.Errorf("collected receipt read: %w", err)
	}
	var attempt ZTAPIRequestAttempt
	if err = DB.WithContext(ctx).Where("settlement_id = ? AND attempt = ?", settlement, 1).Take(&attempt).Error; err != nil {
		return nil, err
	}
	bindMessagesWire := collectedMessagesWire(attempt, bill)
	originalWire := attempt.UpstreamRequestID
	if bindMessagesWire {
		attempt.UpstreamRequestID = bill.UpstreamRequestID
	}
	sub := xcloudCollectedSubmission(expected, attempt, receipt, bill, u)
	if err = normalizeZTAPIAttemptBillingSubmission(&sub); err != nil {
		return nil, err
	}
	priced, err := pricer(expected, sub)
	if err != nil {
		return nil, err
	}
	actual, err := validateZTAPIAttemptPrice(&expected, sub, &priced)
	if err != nil {
		return nil, fmt.Errorf("collected price validation: %w", err)
	}
	if actual <= 0 || actual > expected.ReservedQuota || !xcloudSampleFloor(actual, bill.CashMicroU) {
		return nil, fmt.Errorf("collected reserve or margin: %w", ErrZTAPISettlementConflict)
	}
	dims, err := common.Marshal(priced.Dimensions)
	if err != nil {
		return nil, err
	}
	usage, err := common.Marshal(map[string]any{"usage_semantic": sub.UsageSemantic, "dimensions": sub.Usage, "usage_source": xcloudCollectedAutoSource, "supplier_bill_id": billID, "supplier_evidence_sha256": receipt.EvidenceSHA256, "supplier_usage_sha256": receipt.UsageSHA256})
	if err != nil {
		return nil, err
	}
	evidence := ZTAPISettlementEvidence{FinalAttempt: attempt.Attempt, ConsumeLog: priced.ConsumeLog}
	return finalizeZTAPIRequestSettlementWithOptions(expected.OperationID, actual, string(usage), string(dims), &evidence, false, ztapiSettlementFinalizeOptions{
		directEvidence: true, allowedPendingMissing: expected.MissingDimensionsJSON,
		precondition: func(tx *gorm.DB, row *ZTAPIRequestSettlement) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if row.ID != expected.ID || row.Status != ZTAPISettlementPending || row.UsageJSON != expected.UsageJSON || row.PriceSnapshotJSON != expected.PriceSnapshotJSON || row.MissingDimensionsJSON != expected.MissingDimensionsJSON || row.ReservedQuota != expected.ReservedQuota || row.ChargedQuota != 0 || row.RefundedQuota != 0 || row.UpdatedAt.IsZero() || row.UpdatedAt.After(now.Add(-3*time.Second)) {
				return fmt.Errorf("collected parent changed: %w", ErrZTAPISettlementConflict)
			}
			user, _, err := ztapiSettlementOwners(tx, row)
			if err != nil {
				return err
			}
			if user.DeletedAt.Valid {
				return fmt.Errorf("collected owner deleted: %w", ErrZTAPISettlementConflict)
			}
			t, err := inspectZTAPIPendingTriage(tx, *row, now, true)
			if err != nil {
				return err
			}
			if t.Reason == "finalization_intent" || t.xcloudRoute == nil || t.xcloudRoute.PausedSettlementID != 0 || t.xcloudRoute.CredentialSHA256 != attempt.CredentialVersion || len(t.Attempts) != 1 || t.Attempts[0].ID != attempt.ID || t.Attempts[0].SafetyOutcome || t.Attempts[0].Attempt != 1 || t.Attempts[0].UpstreamRequestID != originalWire || !t.Attempts[0].UpdatedAt.Equal(attempt.UpdatedAt) || (t.Evidence != nil && t.Evidence.UnverifiedUsage != nil) {
				return fmt.Errorf("collected sample or attempt mismatch: %w", ErrZTAPISettlementConflict)
			}
			if bindMessagesWire {
				group, known := ZTAPIXcloudChannelGroup20261128(attempt.ChannelID)
				if !known || bill.Group != group || bill.SourceModel != sampleSourceForPublicModel(row.PublicModel) || !collectedMessagesWire(t.Attempts[0], bill) || t.xcloudSample == nil || !sampleSnapshotMatches(row.PriceSnapshotJSON, t.XcloudSource, attempt.ChannelID) ||
					t.xcloudSample.Status != "pending" || t.xcloudSample.NetQuota != 0 || t.xcloudSample.BookedNetQuota != 0 ||
					t.xcloudSample.ChannelID != attempt.ChannelID || t.xcloudSample.CredentialSHA256 != attempt.CredentialVersion || t.WireID != bill.UpstreamRequestID {
					return ErrZTAPISettlementConflict
				}
				// Check the complete bill set and global wire ownership under the
				// existing settlement -> route -> sample transaction locks.
				bills, err := xcloudPendingBills(tx, row.ID, t.Attempts, t.xcloudSample, true)
				if err != nil || len(bills) != 1 || bills[0] != bill || t.xcloudSample.BillCount != 1 || t.xcloudSample.CashMicroU != bill.CashMicroU {
					return ErrZTAPISettlementConflict
				}
				if err := claimXcloudSampleWire(tx, *t.xcloudSample, bill.UpstreamRequestID); err != nil {
					return err
				}
				var count int64
				if err := tx.Model(&xcloudSampleRequest{}).Where("wire_id = ?", bill.UpstreamRequestID).Count(&count).Error; err != nil || count != 1 {
					return ErrZTAPISettlementConflict
				}
			} else if !t.XcloudSampleVerified || t.XcloudVerifiedBillID != billID || originalWire == "" {
				return ErrZTAPISettlementConflict
			}
			if t.CashMicroU != bill.CashMicroU || t.BillCount != 1 {
				return ErrZTAPISettlementConflict
			}
			fresh, freshBill, freshUsage, err := loadXcloudCollectedUsage(tx, row.ID, billID, true)
			if err != nil {
				return err
			}
			if fresh.UsageSHA256 != receipt.UsageSHA256 || freshBill.XcloudSampleDebit != bill.XcloudSampleDebit || freshUsage != u || freshUsage.OccurredAt < attempt.CreatedAt.Add(-3*time.Second).Unix() || freshUsage.OccurredAt > now.Add(3*time.Second).Unix() || freshUsage.OccurredAt > attempt.UpdatedAt.Add(2*time.Hour).Unix() || bill.UpstreamRequestID != attempt.UpstreamRequestID || bill.CredentialSHA256 != attempt.CredentialVersion || bill.SourceModel != t.XcloudSource {
				return fmt.Errorf("collected receipt changed: %w", ErrZTAPISettlementConflict)
			}
			var n int64
			if err = tx.Model(&ZTAPIRequestAttempt{}).Where("upstream_request_id = ? AND settlement_id <> ?", attempt.UpstreamRequestID, row.ID).Count(&n).Error; err != nil {
				return err
			}
			if n != 0 {
				return ErrZTAPISettlementConflict
			}
			if bindMessagesWire {
				result := tx.Model(&ZTAPIRequestAttempt{}).Where("id = ? AND upstream_request_id = ?", attempt.ID, "").UpdateColumn("upstream_request_id", attempt.UpstreamRequestID)
				if result.Error != nil || result.RowsAffected != 1 {
					return ErrZTAPISettlementConflict
				}
			}
			if err := xcloudCollectedAutomaticApprovalTx(tx, row, sub, priced); err != nil {
				return fmt.Errorf("collected automatic approval: %w", err)
			}
			return nil
		},
		hook: func(tx *gorm.DB, row *ZTAPIRequestSettlement) error {
			var sample xcloudSampleRequest
			if err := tx.Take(&sample, row.ID).Error; err != nil {
				return err
			}
			route, err := lockSampleRoute(tx, sample.SourceModel, sample.ChannelID)
			if err != nil {
				return err
			}
			if err = evaluateSampleRequest(tx, &route, &sample); err != nil {
				return err
			}
			if sample.Status != "pass" {
				return ErrZTAPISettlementConflict
			}
			return nil
		},
	})
}

// Bounded indexed sweep of stored receipts; no second upstream HTTP call.
func ReconcileZTAPICollectedXcloudPending(ctx context.Context, now time.Time, limit int, pricer ZTAPIAttemptBillingPricer) (int, error) {
	if DB == nil || ctx == nil || limit <= 0 || limit > 100 {
		return 0, ErrZTAPIAttemptBillingInvalid
	}
	var rows []struct {
		BillID       string
		SettlementID uint
	}
	// Recent receipts take precedence over already escalated historical entries.
	err := DB.WithContext(ctx).Table("ztapi_xcloud_collected_usage_receipts AS r").Select("r.bill_id,r.settlement_id").Joins("JOIN ztapi_request_settlements s ON s.id = r.settlement_id").Where("r.conflicted = ? AND s.status = ? AND s.created_at >= ? AND s.updated_at <= ?", false, ZTAPISettlementPending, now.Add(-48*time.Hour), now.Add(-3*time.Second)).Where("s.missing_dimensions_json IN ?", []string{ZTAPIMissingUpstreamBillingUnconfirmed, `["upstream_usage_missing"]`}).Order("s.id DESC,r.bill_id ASC").Limit(limit).Scan(&rows).Error
	if err != nil {
		return 0, err
	}
	n := 0
	var failures []error
	for _, r := range rows {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		if _, err := FinalizeZTAPICollectedXcloudBilling(ctx, r.SettlementID, r.BillID, now, pricer); err == nil {
			n++
		} else if !errors.Is(err, ErrZTAPISettlementConflict) && !errors.Is(err, ErrZTAPISettlementPending) && !errors.Is(err, ErrZTAPIAttemptBillingConflict) && !errors.Is(err, ErrZTAPIAttemptBillingPending) {
			failures = append(failures, err)
		}
	}
	return n, errors.Join(failures...)
}
