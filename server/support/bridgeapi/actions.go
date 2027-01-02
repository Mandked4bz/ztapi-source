package bridgeapi

import (
	"regexp"
	"strings"
)

const (
	ActionsPath          = "/internal/support-actions"
	ReconcileRequest     = "public_reconcile_request"
	CheckUSDTTransaction = "public_check_usdt_tx"
	MaxActionBody        = 16 << 10
)

type ActionRequest struct {
	AI     *AIMain `json:"ai,omitempty"`
	Action string  `json:"action"`
	ID     string  `json:"id"`
}

type ActionResult struct {
	AI        *AIResult        `json:"ai,omitempty"`
	State     string           `json:"state"`
	Diagnosis *PublicDiagnosis `json:"diagnosis,omitempty"`
}

var txIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var txInText = regexp.MustCompile(`(?i)\b[0-9a-f]{64}\b`)
var txContext = regexp.MustCompile(`(?i)充值|到账|转账|交易哈希|\b(?:trc20|usdt|tx[-_ ]?id)\b`)
var requestInText = regexp.MustCompile(`(?i)(?:\brequest[_ -]?id|请求(?:单号|编号|\s*ID))\s*[:：=]\s*([a-f0-9-]+)(?:$|[\s,;，；。\x60])`)

func (r ActionRequest) Valid() bool {
	if r.Action == AI {
		if r.AI == nil || r.AI.UserID <= 0 || r.ID != "tg-ai:v1:"+r.AI.Input.Task {
			return false
		}
		q := r.AI.Input
		if q.Op == "wallet_close" {
			return r.AI.TokenID > 0 && aiID.MatchString(q.Generation) && q.Task == "" && q.Model == "" && q.Version == "" && q.Text == "" && q.Size == "" && q.Quality == "" && len(q.Media) == 0 && len(q.History) == 0
		}
		return AIEnabled()
	}
	if r.AI != nil {
		return false
	}
	switch r.Action {
	case ReconcileRequest:
		return ValidPublicRequestID(r.ID)
	case CheckUSDTTransaction:
		return txIDPattern.MatchString(r.ID)
	default:
		return false
	}
}

// DetectAction accepts only one unambiguous identifier and is called only
// from admitted user input, never from provider output.
func DetectAction(text string) (ActionRequest, bool) {
	trimmed := strings.TrimSpace(text)
	tx := txInText.FindAllString(text, 2)
	ids := requestInText.FindAllStringSubmatch(text, 2)
	if len(tx) == 1 && len(ids) == 0 && (strings.EqualFold(tx[0], trimmed) || txContext.MatchString(text)) {
		r := ActionRequest{Action: CheckUSDTTransaction, ID: strings.ToLower(tx[0])}
		return r, r.Valid()
	}
	if len(ids) == 1 && len(tx) == 0 {
		r := ActionRequest{Action: ReconcileRequest, ID: ids[0][1]}
		return r, r.Valid()
	}
	r := ActionRequest{Action: ReconcileRequest, ID: trimmed}
	return r, len(ids) == 0 && len(tx) == 0 && r.Valid()
}
