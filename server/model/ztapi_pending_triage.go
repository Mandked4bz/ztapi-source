package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ZTAPIAutoUpstreamErrorSource = "auto_reconcile_confirmed_upstream_error"
	ztapiPendingQuietWindow      = 15 * time.Minute
	ztapiPendingXcloudWindow     = 25 * time.Minute
)

type ZTAPIPendingTriage struct {
	Tier                 string
	Reason               string
	CanRelease           bool
	NotBefore            time.Time
	Attempts             []ZTAPIRequestAttempt
	Evidence             *types.ZTAPIMeteringEvidence
	Xcloud               bool
	BillCount            int64
	CashMicroU           int64
	WireID               string
	XcloudSampleVerified bool
	XcloudSource         string
	XcloudVerifiedBillID string
	xcloudSample         *xcloudSampleRequest
	xcloudRoute          *xcloudSampleRoute
	xcloudOnlyZeroBills  bool
}

// Internal only: populated by the authenticated Xcloud statement reader.
type ZTAPIXcloudZeroReceipt struct {
	LogID     int64
	WireID    string
	Source    string
	Group     string
	CreatedAt int64
}

func legacyZTAPIPendingXcloudChannel(channel int) bool {
	switch channel {
	case 4, 5, 6, 7, 8:
		return true
	}
	return false
}

func IsZTAPIXcloudChannel(ch Channel) bool {
	if legacyZTAPIPendingXcloudChannel(ch.Id) {
		return true
	}
	if u, err := url.Parse(strings.TrimSpace(ch.GetBaseURL())); err == nil {
		switch strings.TrimSuffix(strings.ToLower(u.Hostname()), ".") {
		case "www.xcloudtoken.com", "xcloudtoken.com":
			return true
		}
	}
	if strings.EqualFold(strings.TrimSpace(ch.ZTAPIFamily), "xcloud") ||
		(ch.Tag != nil && strings.EqualFold(strings.TrimSpace(*ch.Tag), "xcloud")) {
		return true
	}
	var metadata struct {
		Provider string `json:"provider"`
		Supplier string `json:"supplier"`
	}
	return common.UnmarshalJsonStr(ch.OtherInfo, &metadata) == nil &&
		(strings.EqualFold(strings.TrimSpace(metadata.Provider), "xcloud") ||
			strings.EqualFold(strings.TrimSpace(metadata.Supplier), "xcloud"))
}

func ztapiPendingXcloudChannels(tx *gorm.DB, attempts []ZTAPIRequestAttempt) (bool, error) {
	ids := make([]int, 0, len(attempts))
	seen := make(map[int]bool, len(attempts))
	for _, a := range attempts {
		if legacyZTAPIPendingXcloudChannel(a.ChannelID) {
			return true, nil
		}
		if !seen[a.ChannelID] {
			seen[a.ChannelID] = true
			ids = append(ids, a.ChannelID)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	production := os.Getenv("ZTAPI_ENV") == "production"
	if !production && !tx.Migrator().HasTable(&Channel{}) {
		return false, nil
	}
	var channels []Channel
	if err := tx.Select("id", "type", "base_url", "ztapi_family", "tag", "other_info").Where("id IN ?", ids).Find(&channels).Error; err != nil {
		return false, err
	}
	for _, ch := range channels {
		if IsZTAPIXcloudChannel(ch) {
			return true, nil
		}
	}
	// In production a deleted/unknown channel isn't evidence of a safe release.
	return production && len(channels) < len(ids), nil
}

func ztapiPendingMetering(usage string) *types.ZTAPIMeteringEvidence {
	var v struct {
		Evidence *types.ZTAPIMeteringEvidence `json:"ztapi_metering_evidence"`
	}
	if len(usage) > 65535 || common.RejectDuplicateJsonObjectMembers(strings.NewReader(usage)) != nil ||
		common.UnmarshalJsonStr(usage, &v) != nil || v.Evidence == nil || v.Evidence.Version != 1 {
		return nil
	}
	return v.Evidence
}

func ztapiPendingCompleted(e *types.ZTAPIMeteringEvidence) bool {
	return e != nil && e.DownstreamWriteState != "disconnected" && (e.DownstreamWriteState == "complete" ||
		e.UpstreamTerminal == "completed" || e.UpstreamTerminal == "response.completed")
}

func ztapiPendingFastNoDelivery(e *types.ZTAPIMeteringEvidence, a ZTAPIRequestAttempt) bool {
	return ztapiPendingFastNoUsage(e, a) && *e.DownstreamBytesWritten == 0
}

func ztapiPendingFastNoUsage(e *types.ZTAPIMeteringEvidence, a ZTAPIRequestAttempt) bool {
	if e == nil || e.DownstreamBytesWritten == nil || *e.DownstreamBytesWritten < 0 || e.DownstreamWriteState == "disconnected" ||
		e.UpstreamAttemptMS == nil || *e.UpstreamAttemptMS < 0 || *e.UpstreamAttemptMS >= 3000 || e.NeedsSupplierStatement == nil ||
		ztapiPendingCompleted(e) || e.UnverifiedUsage != nil || e.RawUsageOmitted || len(e.RawUsage) > 0 ||
		e.UsageObservations != 0 || len(e.UsageIntegrityReasons) != 0 || e.UsageSource == "upstream_reported" || a.SafetyOutcome {
		return false
	}
	return true
}

func ztapiPendingFastResponsesFailure(row ZTAPIRequestSettlement, e *types.ZTAPIMeteringEvidence, a ZTAPIRequestAttempt) bool {
	if !ztapiPendingFastNoUsage(e, a) || e.UpstreamTerminal != "response.failed" ||
		a.HTTPStatus != http.StatusOK || !strings.HasSuffix(a.Protocol, "/responses") ||
		(e.DownstreamWriteState != "not_completed" && e.DownstreamWriteState != "failed") ||
		(*e.DownstreamBytesWritten != 0 && !e.ResponsesFailedBeforeOutput) {
		return false
	}
	var fields map[string]json.RawMessage
	if common.UnmarshalJsonStr(row.UsageJSON, &fields) != nil {
		return false
	}
	for name, value := range fields {
		switch name {
		case "ztapi_metering_evidence", "usage_source", "usage_semantic":
			continue
		case "ztapi_billing_dimension_evidence":
			var dimensions struct {
				Dimensions        []json.RawMessage `json:"dimensions"`
				OmittedDimensions int               `json:"omitted_dimensions"`
			}
			if common.Unmarshal(value, &dimensions) != nil || len(dimensions.Dimensions) != 0 || dimensions.OmittedDimensions != 0 {
				return false
			}
			continue
		}
		if !ztapiPendingZeroQuantity(value, 2) {
			return false
		}
	}
	return true
}

func ztapiPendingZeroQuantity(raw json.RawMessage, depth int) bool {
	var count int64
	if common.Unmarshal(raw, &count) == nil {
		return count == 0
	}
	if depth == 0 {
		return false
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(raw, &fields) != nil || fields == nil {
		return false
	}
	for _, value := range fields {
		if !ztapiPendingZeroQuantity(value, depth-1) {
			return false
		}
	}
	return true
}

func ztapiPendingFastRejection(a ZTAPIRequestAttempt) bool {
	switch a.HTTPStatus {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound,
		http.StatusUnprocessableEntity, http.StatusTooManyRequests:
		return true
	}
	// A 502/503 alone cannot distinguish a rejected connection from an
	// upstream retry after billable prefill. Provably unsent attempts use
	// the immediate local release path instead, not this deferred heuristic.
	return false
}

// xcloudPendingExposure reads current collector evidence. In a mutation it
// locks in the collector's route -> sample order, after settlement owners.
func xcloudPendingExposure(tx *gorm.DB, row ZTAPIRequestSettlement, attempts []ZTAPIRequestAttempt, lock bool, t *ZTAPIPendingTriage) error {
	current, err := ztapiPendingXcloudChannels(tx, attempts)
	if err != nil {
		return err
	}
	if t.Evidence == nil {
		t.Evidence = ztapiPendingMetering(row.UsageJSON)
	}
	t.Xcloud = current || (t.Evidence != nil && t.Evidence.NeedsSupplierStatement != nil && *t.Evidence.NeedsSupplierStatement)
	if !tx.Migrator().HasTable(&xcloudSampleRequest{}) {
		if t.Xcloud || os.Getenv("ZTAPI_ENV") == "production" {
			return ErrZTAPISettlementConflict
		}
		return nil
	}
	var sample xcloudSampleRequest
	err = tx.Take(&sample, row.ID).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil {
		t.Xcloud = true
		if lock {
			route, lockErr := lockSampleRoute(tx, sample.SourceModel, sample.ChannelID)
			if lockErr != nil {
				return lockErr
			}
			t.xcloudRoute = &route
			if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&sample, row.ID).Error; err != nil {
				return err
			}
		}
		t.WireID, t.CashMicroU, t.BillCount = sample.WireID, sample.CashMicroU, sample.BillCount
		t.xcloudSample = &sample
		t.XcloudSource = sample.SourceModel
		if len(attempts) == 1 {
			a := attempts[0]
			t.XcloudSampleVerified = sample.ChannelID == a.ChannelID && sample.CredentialSHA256 == a.CredentialVersion &&
				sample.SourceModel == sampleSourceForPublicModel(row.PublicModel) && sample.Status == "pending" &&
				sample.NetQuota == 0 && sample.BookedNetQuota == 0 && t.WireID != "" && t.WireID == a.UpstreamRequestID
		}
	}
	if !t.Xcloud {
		return nil
	}
	bills, err := xcloudPendingBills(tx, row.ID, attempts, t.xcloudSample, lock)
	if err != nil {
		return err
	}
	if len(bills) > 0 {
		t.BillCount = max(t.BillCount, int64(len(bills)))
	}
	for _, b := range bills {
		t.CashMicroU = max(t.CashMicroU, b.CashMicroU)
	}
	group, known := ZTAPIXcloudChannelGroup20261128(sample.ChannelID)
	t.xcloudOnlyZeroBills = t.xcloudSample != nil && known && t.WireID != "" &&
		sample.BillCount == int64(len(bills)) && len(bills) < 2 && sample.CashMicroU == 0
	for _, b := range bills {
		t.xcloudOnlyZeroBills = t.xcloudOnlyZeroBills && b.SettlementID == row.ID && b.UpstreamRequestID == sample.WireID &&
			b.CredentialSHA256 == sample.CredentialSHA256 && b.SourceModel == sample.SourceModel && b.Group == group && b.CashMicroU == 0
	}
	if t.XcloudSampleVerified && len(bills) == 1 && sample.BillCount == 1 && sample.CashMicroU > 0 {
		b := bills[0]
		if known && b.SettlementID == row.ID && b.UpstreamRequestID == sample.WireID && b.CredentialSHA256 == sample.CredentialSHA256 &&
			b.SourceModel == sample.SourceModel && b.Group == group && b.CashMicroU == sample.CashMicroU && b.BillID != "" {
			t.XcloudVerifiedBillID = b.BillID
		}
	}
	return nil
}

func xcloudPendingBills(tx *gorm.DB, id uint, attempts []ZTAPIRequestAttempt, sample *xcloudSampleRequest, lock bool) ([]xcloudSampleBill, error) {
	type lookup struct{ credential, wire string }
	keys := map[lookup]struct{}{}
	for _, a := range attempts {
		if a.UpstreamRequestID != "" {
			keys[lookup{a.CredentialVersion, a.UpstreamRequestID}] = struct{}{}
		}
	}
	if sample != nil && sample.WireID != "" {
		keys[lookup{sample.CredentialSHA256, sample.WireID}] = struct{}{}
	}
	ordered := make([]lookup, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].credential != ordered[j].credential {
			return ordered[i].credential < ordered[j].credential
		}
		return ordered[i].wire < ordered[j].wire
	})
	bills := make([]xcloudSampleBill, 0, 2)
	seen := make(map[string]bool, 2)
	load := func(q *gorm.DB) error {
		var batch []xcloudSampleBill
		if lock {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := q.Limit(2).Find(&batch).Error; err != nil {
			return err
		}
		for _, bill := range batch {
			if !seen[bill.BillID] {
				seen[bill.BillID] = true
				bills = append(bills, bill)
			}
		}
		return nil
	}
	if err := load(tx.Where("settlement_id = ?", id)); err != nil {
		return nil, err
	}
	for _, key := range ordered {
		if err := load(tx.Where("credential_sha256 = ? AND upstream_request_id = ?", key.credential, key.wire)); err != nil {
			return nil, err
		}
	}
	return bills, nil
}

func InspectZTAPIPendingTriage(tx *gorm.DB, row ZTAPIRequestSettlement, now time.Time) (ZTAPIPendingTriage, error) {
	return inspectZTAPIPendingTriage(tx, row, now, false)
}

func inspectZTAPIPendingTriage(tx *gorm.DB, row ZTAPIRequestSettlement, now time.Time, lock bool) (ZTAPIPendingTriage, error) {
	t := ZTAPIPendingTriage{Tier: "C", Reason: "evidence_missing", Evidence: ztapiPendingMetering(row.UsageJSON)}
	if row.Status != ZTAPISettlementPending || row.ID == 0 {
		return t, ErrZTAPISettlementPending
	}
	if err := tx.Where("settlement_id = ?", row.ID).Order("attempt").Limit(3).Find(&t.Attempts).Error; err != nil {
		return t, err
	}
	if err := xcloudPendingExposure(tx, row, t.Attempts, lock, &t); err != nil {
		return t, err
	}
	if t.BillCount != 0 || t.CashMicroU != 0 {
		t.Reason = "xcloud_bill_present"
	}
	var intentExists bool
	var intentErr error
	if lock {
		intentExists, intentErr = HasZTAPISettlementFinalizationIntentTx(tx, row.RequestID)
	} else {
		var intents []ZTAPISettlementFinalizationIntent
		intentErr = tx.Select("operation_id").Where("request_id = ?", row.RequestID).Limit(1).Find(&intents).Error
		intentExists = len(intents) > 0
	}
	if intentErr != nil {
		return t, intentErr
	} else if intentExists {
		t.Reason = "finalization_intent"
		return t, nil
	}
	if len(t.Attempts) == 0 || !row.Dispatched {
		return t, nil
	}
	if len(t.Attempts) != 1 {
		t.Reason = "multiple_attempts"
		return t, nil
	}
	a := t.Attempts[0]
	if t.Evidence != nil && t.Evidence.DownstreamWriteState == "disconnected" {
		t.Reason = "client_disconnected"
		return t, nil
	}
	if t.Evidence != nil && t.Evidence.UnverifiedUsage != nil && ztapiPendingCompleted(t.Evidence) && a.HTTPStatus == 200 && a.UpstreamRequestID != "" && (!t.Xcloud || t.XcloudVerifiedBillID != "") {
		t.Tier, t.Reason = "B", "observed_usage"
		return t, nil
	}
	if t.BillCount != 0 || t.CashMicroU != 0 {
		return t, nil
	}
	fastResponsesFailure := !t.Xcloud && ztapiPendingFastResponsesFailure(row, t.Evidence, a)
	noDelivery := ztapiPendingFastNoDelivery(t.Evidence, a)
	fastRejection := noDelivery && ztapiPendingFastRejection(a)
	// A short upstream gateway failure is not itself proof of non-billing.
	// A monitored route may finish review with its separate authenticated
	// zero-charge statement, never via generic A-tier release.
	sampledGateway := noDelivery && t.XcloudSampleVerified && (a.HTTPStatus == 502 || a.HTTPStatus == 503)
	if !fastRejection && !sampledGateway && !fastResponsesFailure {
		return t, nil
	}
	if row.CreatedAt.IsZero() {
		return t, nil
	}
	quiet := ztapiPendingQuietWindow
	if t.Xcloud {
		quiet = ztapiPendingXcloudWindow
	}
	latest := row.CreatedAt
	if a.UpdatedAt.After(latest) {
		latest = a.UpdatedAt
	}
	t.NotBefore = latest.Add(quiet)
	if t.Xcloud && !now.Before(t.NotBefore) {
		t.Reason = "xcloud_zero_charge_unverified"
		return t, nil
	}
	if sampledGateway {
		t.Reason = "xcloud_gateway_waiting_for_statement"
		return t, nil
	}
	t.Tier, t.Reason = "A", "zero_delivery"
	t.CanRelease = !t.Xcloud && !now.Before(t.NotBefore)
	return t, nil
}

func ReleaseZTAPITriagedPending(id uint, operator int, now time.Time) (*ZTAPIRequestSettlement, error) {
	if id == 0 || operator < 0 {
		return nil, ErrZTAPISettlementInvalid
	}
	var row ZTAPIRequestSettlement
	if err := DB.Take(&row, id).Error; err != nil {
		return nil, err
	}
	t, err := InspectZTAPIPendingTriage(DB, row, now)
	if err != nil {
		return nil, err
	}
	if !t.CanRelease || len(t.Attempts) != 1 {
		return nil, ErrZTAPISettlementConflict
	}
	a := t.Attempts[0]
	ref := fmt.Sprintf("local:zero-downstream-bytes:settlement:%d:attempt:%d", id, a.Attempt)
	proof := ZTAPINoChargeProof{Source: ZTAPIAutoUpstreamErrorSource, ProofID: ref, VerificationReference: ref,
		Attempts: []ZTAPINoChargeAttempt{{Attempt: a.Attempt, ChannelID: a.ChannelID, CredentialVersion: a.CredentialVersion, UpstreamRequestID: a.UpstreamRequestID, VerificationReference: ref}}}
	return resolveZTAPIPendingNoChargeAt(id, operator, proof, operator > 0, now, nil)
}

func ReleaseZTAPITriagedXcloudPending(id uint, now time.Time, receipt ZTAPIXcloudZeroReceipt) (*ZTAPIRequestSettlement, error) {
	var row ZTAPIRequestSettlement
	if err := DB.Take(&row, id).Error; err != nil {
		return nil, err
	}
	t, err := InspectZTAPIPendingTriage(DB, row, now)
	if err != nil {
		return nil, err
	}
	if !t.XcloudSampleVerified || len(t.Attempts) != 1 || t.Reason != "xcloud_zero_charge_unverified" {
		return nil, ErrZTAPISettlementConflict
	}
	a := t.Attempts[0]
	ref := fmt.Sprintf("xcloud:/api/log/token:id=%d:type=5:quota=0", receipt.LogID)
	proof := ZTAPINoChargeProof{Source: ZTAPIAutoUpstreamErrorSource, ProofID: fmt.Sprintf("sample:%d:%d", id, receipt.LogID), VerificationReference: ref,
		Attempts: []ZTAPINoChargeAttempt{{Attempt: a.Attempt, ChannelID: a.ChannelID, CredentialVersion: a.CredentialVersion, UpstreamRequestID: a.UpstreamRequestID, VerificationReference: ref}}}
	return resolveZTAPIPendingNoChargeAt(id, 0, proof, false, now, &receipt)
}

func validateZTAPIXcloudZeroReceipt(tx *gorm.DB, row ZTAPIRequestSettlement, t ZTAPIPendingTriage, r ZTAPIXcloudZeroReceipt, now time.Time) (*xcloudSampleRequest, error) {
	if !t.XcloudSampleVerified || t.BillCount != 0 || t.CashMicroU != 0 || len(t.Attempts) != 1 || t.Reason != "xcloud_zero_charge_unverified" ||
		r.LogID <= 0 || r.WireID != t.WireID || r.Source != t.XcloudSource || r.CreatedAt < row.CreatedAt.Add(-3*time.Second).Unix() || r.CreatedAt > t.Attempts[0].UpdatedAt.Add(2*time.Minute).Unix() {
		return nil, ErrZTAPISettlementConflict
	}
	a := t.Attempts[0]
	group, known := ZTAPIXcloudChannelGroup20261128(a.ChannelID)
	if !known || r.Group != group {
		return nil, ErrZTAPISettlementConflict
	}
	route, sample := t.xcloudRoute, t.xcloudSample
	if route == nil || sample == nil || route.CredentialSHA256 != a.CredentialVersion || route.PausedSettlementID != 0 || route.ObservedAt < t.NotBefore.Unix() ||
		route.ObservedAt < now.Add(-sampleWatchFreshness).Unix() || route.ObservedAt > now.Add(time.Minute).Unix() {
		return nil, ErrZTAPISettlementConflict
	}
	if err := claimXcloudSampleWire(tx, *sample, r.WireID); err != nil {
		return nil, err
	}
	return sample, nil
}

// FinalizeZTAPISupportSampledBilling consumes an existing independently
// collected debit. The support bridge cannot create or rebind samples.
func FinalizeZTAPISupportSampledBilling(expected ZTAPIRequestSettlement, attempt ZTAPIRequestAttempt,
	bill string, cash, actual int64, usage, dimensions string, evidence ZTAPISettlementEvidence, now time.Time) (*ZTAPIRequestSettlement, error) {
	if bill == "" || cash <= 0 || actual <= 0 || actual > expected.ReservedQuota || !xcloudSampleFloor(actual, cash) {
		return nil, ErrZTAPISettlementConflict
	}
	return finalizeZTAPIRequestSettlementWithOptions(expected.OperationID, actual, usage, dimensions, &evidence, false, ztapiSettlementFinalizeOptions{
		directEvidence:        true,
		allowedPendingMissing: expected.MissingDimensionsJSON,
		precondition: func(tx *gorm.DB, row *ZTAPIRequestSettlement) error {
			if row.Status != ZTAPISettlementPending || row.ID != expected.ID || row.UsageJSON != expected.UsageJSON ||
				row.PriceSnapshotJSON != expected.PriceSnapshotJSON || row.MissingDimensionsJSON != expected.MissingDimensionsJSON ||
				row.ReservedQuota != expected.ReservedQuota || row.UpdatedAt.IsZero() || row.UpdatedAt.After(now.Add(-3*time.Second)) {
				return ErrZTAPISettlementConflict
			}
			if _, _, err := ztapiSettlementOwners(tx, row); err != nil {
				return err
			}
			t, err := inspectZTAPIPendingTriage(tx, *row, now, true)
			if err != nil {
				return err
			}
			if !t.XcloudSampleVerified || t.XcloudVerifiedBillID != bill || t.CashMicroU != cash || t.BillCount != 1 ||
				t.Reason == "finalization_intent" || t.xcloudRoute == nil || t.xcloudRoute.PausedSettlementID != 0 ||
				t.xcloudRoute.CredentialSHA256 != attempt.CredentialVersion || len(t.Attempts) != 1 ||
				t.Attempts[0].ID != attempt.ID || t.Attempts[0].SafetyOutcome || t.Attempts[0].UpstreamRequestID != attempt.UpstreamRequestID ||
				t.Attempts[0].UpdatedAt.UnixNano() != attempt.UpdatedAt.UnixNano() {
				return ErrZTAPISettlementConflict
			}
			var n int64
			if err := tx.Model(&ZTAPIRequestAttempt{}).Where("upstream_request_id = ? AND settlement_id <> ?", attempt.UpstreamRequestID, row.ID).Count(&n).Error; err != nil {
				return err
			}
			if n != 0 {
				return ErrZTAPISettlementConflict
			}
			return EnsureZTAPIAttemptBillingReviewsTx(tx, row)
		},
	})
}
