package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

// Use only known inclusive OpenAI receipt shapes. Unknown buckets, clipped
// observations and native exclusive Claude input require independent proof.
func ztapiObservedPendingQuantities(e *types.ZTAPIMeteringEvidence) ([]model.ZTAPIAttemptBillingQuantity, string, bool) {
	if e == nil || (e.UpstreamProtocol != string(types.RelayFormatOpenAI) && e.UpstreamProtocol != string(types.RelayFormatOpenAIResponses)) {
		return nil, "", false
	}
	o := e.UnverifiedUsage
	if o == nil || len(o.RawUsage) == 0 || len(o.RawUsage) > types.MaxZTAPIUnverifiedUsageBytes ||
		(o.Location != "stream" && o.Location != "nonstream") {
		return nil, "", false
	}
	switch o.Reason {
	case "usage_incomplete", "usage_alias_conflict", "usage_missing_token_counts", "":
	default:
		return nil, "", false
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(o.RawUsage))
	if o.RawUsageSHA256 != hash || common.RejectDuplicateJsonObjectMembers(strings.NewReader(string(o.RawUsage))) != nil {
		return nil, "", false
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(o.RawUsage, &fields) != nil {
		return nil, "", false
	}
	values := map[string]int64{}
	add := func(key string, raw json.RawMessage) bool {
		q, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil || q < 0 || q > math.MaxInt32 {
			return false
		}
		if prior, present := values[key]; present && prior != q {
			return false
		}
		values[key] = q
		return true
	}
	for k, v := range fields {
		switch k {
		case "input_tokens", "prompt_tokens":
			if !add("input_tokens", v) {
				return nil, "", false
			}
		case "output_tokens", "completion_tokens":
			if !add("output_tokens", v) {
				return nil, "", false
			}
		case "total_tokens":
			if !add(k, v) {
				return nil, "", false
			}
		case "cached_tokens":
			if !add("cache_read", v) {
				return nil, "", false
			}
		case "input_tokens_details", "prompt_tokens_details", "output_tokens_details", "completion_tokens_details":
			var nested map[string]json.RawMessage
			if common.Unmarshal(v, &nested) != nil || nested == nil {
				return nil, "", false
			}
			for n, w := range nested {
				var bucket string
				switch {
				case n == "cached_tokens" && (k == "input_tokens_details" || k == "prompt_tokens_details"):
					bucket = "cache_read"
				case n == "reasoning_tokens" && (k == "output_tokens_details" || k == "completion_tokens_details"):
					bucket = "reasoning"
				default:
					return nil, "", false
				}
				if !add(bucket, w) {
					return nil, "", false
				}
			}
		default:
			return nil, "", false
		}
	}
	in, iok := values["input_tokens"]
	out, ook := values["output_tokens"]
	total, tok := values["total_tokens"]
	if !iok || !ook || !tok || total <= 0 || in+out != total || values["cache_read"] > in || values["reasoning"] > out {
		return nil, "", false
	}
	var result []model.ZTAPIAttemptBillingQuantity
	for _, q := range []model.ZTAPIAttemptBillingQuantity{{Dimension: "input_tokens", Quantity: in - values["cache_read"]}, {Dimension: "output_tokens", Quantity: out}, {Dimension: "cache_read", Quantity: values["cache_read"]}} {
		if q.Quantity > 0 {
			result = append(result, q)
		}
	}
	return result, hash, len(result) > 0
}

func BuildZTAPIPendingObservedProof(row model.ZTAPIRequestSettlement, triage *model.ZTAPIPendingTriage) (model.ZTAPIAttemptBillingSubmission, bool) {
	var sub model.ZTAPIAttemptBillingSubmission
	if triage.Tier != "B" || len(triage.Attempts) != 1 {
		return sub, false
	}
	var missing []string
	if common.UnmarshalJsonStr(row.MissingDimensionsJSON, &missing) != nil {
		triage.Tier, triage.Reason = "C", "ambiguous_usage"
		return sub, false
	}
	for _, d := range missing {
		switch d {
		case "upstream_usage_missing", "upstream_billing_unconfirmed", "usage_incomplete", "usage_alias_conflict", "usage_missing_token_counts":
		default:
			triage.Tier, triage.Reason = "C", "ambiguous_usage"
			return sub, false
		}
	}
	quantity, digest, ok := ztapiObservedPendingQuantities(triage.Evidence)
	if !ok {
		triage.Tier, triage.Reason = "C", "ambiguous_usage"
		return sub, false
	}
	a := triage.Attempts[0]
	ref := "local-observed-usage:sha256:" + digest
	billID := "local-usage:" + a.UpstreamRequestID
	if triage.Xcloud {
		billID = triage.XcloudVerifiedBillID
	}
	sub = model.ZTAPIAttemptBillingSubmission{Source: "admin_observed_usage", ProofID: fmt.Sprintf("%d:%s", row.ID, digest),
		RequestID: row.RequestID, UserID: row.UserID, Attempt: a.Attempt, ChannelID: a.ChannelID, CredentialVersion: a.CredentialVersion,
		UpstreamRequestID: a.UpstreamRequestID, UpstreamBillID: billID, Kind: "billed",
		UsageSemantic: "openai", Usage: quantity, EvidenceReference: ref, DistinctUsageReference: ref}
	priced, err := PriceZTAPIAttemptBilling(row, sub)
	if err != nil || priced.ConsumeLog.Quota <= 0 {
		triage.Tier, triage.Reason = "C", "frozen_price_missing"
		return sub, false
	}
	return sub, true
}

func ConfirmZTAPIPendingObservedBilling(db *gorm.DB, id uint, operator int, now time.Time) (uint, error) {
	var row model.ZTAPIRequestSettlement
	if err := db.Take(&row, id).Error; err != nil {
		return 0, err
	}
	triage, err := model.InspectZTAPIPendingTriage(db, row, now)
	if err != nil {
		return 0, err
	}
	sub, ok := BuildZTAPIPendingObservedProof(row, &triage)
	if !ok {
		return 0, model.ErrZTAPIAttemptBillingConflict
	}
	proof, err := model.SubmitZTAPIAttemptBilling(sub)
	if err != nil {
		return 0, err
	}
	err = model.ApproveZTAPIAttemptBilling(proof.ID, operator, sub.EvidenceReference, func(current model.ZTAPIRequestSettlement, input model.ZTAPIAttemptBillingSubmission) (model.ZTAPIAttemptBillingPriced, error) {
		if current.Status != model.ZTAPISettlementPending || current.UsageJSON != row.UsageJSON || current.PriceSnapshotJSON != row.PriceSnapshotJSON || current.MissingDimensionsJSON != row.MissingDimensionsJSON {
			return model.ZTAPIAttemptBillingPriced{}, model.ErrZTAPIAttemptBillingConflict
		}
		return PriceZTAPIAttemptBilling(current, input)
	})
	if err == nil {
		err = model.ProcessZTAPIAttemptBilling(proof.ID, EnqueueZTAPIAttemptBillingLogTx)
	}
	return proof.ID, err
}

var ztapiPendingReleaseCursor atomic.Uint64
var ztapiPendingXcloudStatement atomic.Int64

func reconcileZTAPIPendingXcloudZero(row model.ZTAPIRequestSettlement, now time.Time) (bool, error) {
	if os.Getenv("ZTAPI_ENV") != "production" {
		return false, nil
	}
	last := ztapiPendingXcloudStatement.Load()
	if now.Unix()-last < 600 {
		return false, nil
	}
	t, err := model.InspectZTAPIPendingTriage(model.DB, row, now)
	if err != nil || t.Reason != "xcloud_zero_charge_unverified" || !t.XcloudSampleVerified || len(t.Attempts) != 1 {
		return false, err
	}
	a := t.Attempts[0]
	group, known := model.ZTAPIXcloudChannelGroup20261128(a.ChannelID)
	if !known {
		return false, nil
	}
	ch, err := model.GetChannelById(a.ChannelID, true)
	if err != nil {
		return false, err
	}
	base := strings.TrimRight(strings.TrimSpace(ch.GetBaseURL()), "/")
	if base != ztapiXcloudAutoReconcileOrigin {
		return false, nil
	}
	for _, key := range strings.Split(ch.Key, "\n") {
		key = strings.TrimSpace(key)
		if key == "" || fmt.Sprintf("%x", sha256.Sum256([]byte(key))) != a.CredentialVersion {
			continue
		}
		if !ztapiPendingXcloudStatement.CompareAndSwap(last, now.Unix()) {
			return false, nil
		}
		client := &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		entries, err := fetchXcloudTokenLogRows(context.Background(), client, base, key)
		if err != nil {
			return false, err
		}
		var receipt model.ZTAPIXcloudZeroReceipt
		for _, e := range entries {
			if e.RequestID != a.UpstreamRequestID {
				continue
			}
			if e.ID <= 0 || !e.ExplicitQuota || e.Quota != 0 || e.Type != ztapiXcloudLogTypeError || e.Group != group || e.ModelName != t.XcloudSource ||
				e.CreatedAt < row.CreatedAt.Add(-3*time.Second).Unix() || e.CreatedAt > a.UpdatedAt.Add(2*time.Minute).Unix() {
				return false, nil
			}
			if receipt.LogID == 0 || e.ID < receipt.LogID {
				receipt = model.ZTAPIXcloudZeroReceipt{LogID: e.ID, WireID: e.RequestID, CreatedAt: e.CreatedAt, Source: e.ModelName, Group: e.Group}
			}
		}
		if receipt.LogID == 0 {
			return false, nil
		}
		_, err = model.ReleaseZTAPITriagedXcloudPending(row.ID, now, receipt)
		return err == nil, err
	}
	return false, nil
}

// Reuse the master-only commercial maintenance ticker. A bounded rotating
// cursor ensures an old C-tier backlog cannot starve newer eligible holds.
func reconcileZTAPIPendingReleases(now time.Time) (int, error) {
	db := model.DB
	if db == nil {
		return 0, nil
	}
	var rows []model.ZTAPIRequestSettlement
	if err := db.Where("status = ? AND created_at <= ? AND id > ?", model.ZTAPISettlementPending, now.Add(-15*time.Minute), ztapiPendingReleaseCursor.Load()).
		Order("id asc").Limit(50).Find(&rows).Error; err != nil {
		return 0, err
	}
	var failures []error
	count := 0
	for _, row := range rows {
		if _, err := model.ReleaseZTAPITriagedPending(row.ID, 0, now); err == nil {
			count++
		} else if !errors.Is(err, model.ErrZTAPISettlementConflict) && !errors.Is(err, model.ErrZTAPISettlementPending) && !errors.Is(err, gorm.ErrRecordNotFound) {
			failures = append(failures, err)
		} else if changed, err := reconcileZTAPIPendingXcloudZero(row, now); changed {
			count++
		} else if err != nil && !errors.Is(err, model.ErrZTAPISettlementConflict) && !errors.Is(err, model.ErrZTAPISettlementPending) {
			failures = append(failures, err)
		}
	}
	if len(rows) < 50 {
		ztapiPendingReleaseCursor.Store(0)
	} else {
		ztapiPendingReleaseCursor.Store(uint64(rows[len(rows)-1].ID))
	}
	return count, errors.Join(failures...)
}
