package service

import (
	"encoding/base64"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"testing"
)

func TestS89Statement(t *testing.T) {
	var u qianxingStatementUsage
	if common.UnmarshalJsonStr(`{"request_path":"/v1/chat/completions","billing_mode":"tiered_expr","matched_tier":"base","group_ratio":0.8,"user_group_ratio":-1,"billing_tokens":{"img_cr":0,"cc12h":0,"len":1142,"cc":0,"ai":0,"c":29,"p":1142,"cr":0,"cc1h":0,"ao":0,"img":1089,"img_o":0}}`, &u) != nil {
		t.Fatal()
	}
	u.Expression = base64.StdEncoding.EncodeToString([]byte(`tier("base", p * 1.5 + c * 7.5 + cr * 0.075 + cc * 1.875)`))
	r := xcloudTokenLogRow{Type: 2, Group: types.QianxingGeminiGroup, ExplicitQuota: true, ExplicitTokens: true, ModelName: "gemini-4-hydrogen", PromptTokens: 1142, CompletionTokens: 29, Quota: 772}
	for _, k := range []string{"cc", "cc1h", "cc12h", "cr", "ao", "img_cr", "img_o", "ai", "extra", "img", "len"} {
		old := u.BillingTokens[k]
		u.BillingTokens[k] = []byte("8888")
		if verifiedGeminiStatement(r, &u) {
			t.Fatal(k)
		}
		if old == nil {
			delete(u.BillingTokens, k)
		} else {
			u.BillingTokens[k] = old
		}
	}
	r.Quota++
	if verifiedGeminiStatement(r, &u) {
		t.Fatal("cost mismatch")
	}
	r.Quota--
	if !verifiedGeminiStatement(r, &u) {
		t.Fatal("verified sample")
	}
	q, ok := qianxingBilledQuantities(r, u, "openai")
	if !ok || len(q) != 2 || q[0].Quantity != 1142 || q[1].Quantity != 29 {
		t.Fatal(q)
	}
}
