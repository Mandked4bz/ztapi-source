package model

import (
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/types"
)

func TestS89StoredPolicyContracts(t *testing.T) {
	policies := []ZTAPIPricePolicy{
		ZTAPIPricePolicyEnterprise40Margin, ZTAPIPricePolicyPool60Margin,
		ZTAPIPricePolicyEnterprise20Margin, ZTAPIPricePolicyPool30Margin,
		ZTAPIPricePolicyPoolOfficial80, ZTAPIPricePolicyPoolOfficial78Sep2026,
		ZTAPIPricePolicyQuoteFrozenRetail20261019, ZTAPIPricePolicySupplierAdmission20261019,
		ZTAPIPricePolicyXcloudGLM53, ZTAPIPricePolicyCashEnterprise20261030,
		ZTAPIPricePolicyCashPool20261030, ZTAPIPricePolicyYunxinFullCostGuard20261210,
		ZTAPIPricePolicyYunxinBTier20261210, ZTAPIPricePolicyReduction20261107,
		ZTAPIPricePolicyReferralFloor20261107, ZTAPIPricePolicyYunxinImage20261211,
		ZTAPIPricePolicyXcloud20261128, ZTAPIPricePolicyXcloud20261114,
		ZTAPIPricePolicyTokenQuotaGuardV1, ztapiClaude56Policy, geminiCandidatePolicy,
		NanoPolicy, types.ZTAPIQianxingCostPolicy20261215, ztapiProfitSnapshotPolicy,
	}
	seen := make(map[ZTAPIPricePolicy]bool)
	for _, p := range policies {
		if p == "" || len(p) > 32 || seen[p] {
			t.Errorf("invalid or duplicate price_policy %q (%d bytes)", p, len(p))
		}
		seen[p] = true
	}
	// MySQL VARCHAR counts characters, including non-ASCII supplier group names.
	check := func(column string, limit int, values ...string) {
		t.Helper()
		for _, s := range values {
			if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > limit {
				t.Errorf("%s: %q does not fit varchar(%d)", column, s, limit)
			}
		}
	}
	check("spend_tier", 32, types.QianxingGeminiGroup, "nano-banana-pro")
	check("resource_type", 32, "pool")
	check("fx_mode", 16, ZTAPIFXModePlatformV1)
	check("currency", 8, "CNY")
	check("family", 32, ZTAPIModelFamilyGemini)
	check("protocol", 32, ZTAPIProtocolOpenAICompatible)
	check("provider_family", 32, ZTAPIProviderGoogle)
	check("nano_receipts.state", 48, NanoUnknown, NanoLoss, "writing")
	check("nano_gates.public", 64, "zt-nano-banana-pro", "zt-nano-banana-2", "zt-nano-banana-3")
	check("action", 64, ZTAPIS89LaunchAction, ZTAPIS89RollbackAction)
}
