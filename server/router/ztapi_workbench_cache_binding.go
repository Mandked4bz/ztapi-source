package router

import (
	"maps"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// No default cohort. These are commitments to audited price tuples, not
// bearer credentials; a successor publication needs a new reviewed tuple.
type workbenchPromptCacheQA struct {
	UserID int      `json:"user_id"`
	Models []string `json:"models"`
}

var workbenchCacheDigests = map[string]string{
	"zt-claude-opus-5.6":   "9783fbf441c2acd99f6a8eca6824171c9320990ab0530b28010d45c7c88fcbeb",
	"zt-claude-sonnet-5.6": "49a9ec71202fee5a88be3b71997ec4811436660751bff16356c6ba798472a000",
}

func (q *workbenchPromptCacheQA) valid() bool {
	if q == nil || q.UserID <= 0 || len(q.Models) == 0 || len(q.Models) > len(workbenchCacheDigests) {
		return false
	}
	for i, name := range q.Models {
		if workbenchCacheDigests[name] == "" || slices.Contains(q.Models[:i], name) {
			return false
		}
	}
	return true
}

func (p workbenchAcceptancePolicy) cacheScope(uid int, name string) bool {
	q := p.promptCacheQA
	return p.generationControls && p.followsWorkbenchPublication() && p.qianxing != nil && q.valid() &&
		q.UserID == uid && slices.Contains(q.Models, name) && p.modelProtocol(name) == workbenchMessagesProtocol
}

func (p workbenchAcceptancePolicy) cacheBinding(c *gin.Context, uid int, live model.ZTAPIRuntimePublication, price *relaycommon.ZTAPIPublicationSnapshot) string {
	if price == nil || c.GetInt("id") != uid || !p.cacheScope(uid, price.PublicName) {
		return ""
	}
	auth := p.requestPin(c, price.PublicName)
	pin, row := auth.pin, auth.frozen
	pairs, err := p.qianxingPairs(c)
	if err != nil || row.ID <= 0 || pairs[price.PublicName].After.ID != row.ID {
		return ""
	}
	// The middleware narrows AllowedChannelIDs. Check both originals, even
	// for split dispatch where the owned hold can still have an older price.
	if !slices.Equal(live.AllowedChannelIDs, []int{14}) || !slices.Equal(row.ChannelIDs(), []int{14}) ||
		!slices.Equal(price.AllowedChannelIDs, []int{14}) || !validJointWorkbenchPin(pin) || pin.ChannelID != 14 ||
		pin.UpstreamOrigin != "https://fast.qianxing.pro" || pin.CredentialSHA256 != p.qianxing.ClaudeSHA256 ||
		pin.Execution.ReceiptSHA256 != p.qianxing.EvidenceSHA256 || !pin.Execution.UsesNativeClaudeMessages() ||
		pin.Execution.ImageProbeBodySHA256 != "" || pin.Execution.SourceModel != price.SourceModel ||
		pin.Execution.PriceSourceID != price.PriceSourceID || pin.Execution.PriceSourceVersion != 1 ||
		price.AuthorizedGroup != "default" || !slices.Equal(live.Groups, []string{"default"}) ||
		row.Protocol != model.ZTAPIProtocolOpenAICompatible || live.Protocol != row.Protocol ||
		row.ProviderFamily != model.ZTAPIProviderAnthropic || live.ProviderFamily != row.ProviderFamily {
		return ""
	}
	if row.ID != price.WorkbenchSnapshotID || row.ID != pin.SnapshotID || row.ID != live.SnapshotID ||
		row.ModelVersion != pin.Version || price.Version != pin.Version || live.Version != pin.Version ||
		row.PublicName != pin.Model || live.PublicName != pin.Model || row.SourceModel != price.SourceModel || live.SourceModel != row.SourceModel ||
		row.ModelConfigID <= 0 || row.ModelConfigID != price.PublicationID || row.ModelConfigID != live.ModelConfigID ||
		row.PriceSourceID != price.PriceSourceID || row.PriceSourceID != live.PriceSourceID ||
		row.QianxingCostSourceID <= 0 || row.QianxingCostSourceID != price.QianxingCostSourceID || row.QianxingCostSourceID != live.QianxingCostSourceID ||
		price.PriceSourceVersion != 1 || live.PriceSourceVersion != 1 || row.PricePolicy != "qianxing_claude56_78_20261224" ||
		price.PricePolicy != row.PricePolicy || live.PricePolicy != row.PricePolicy || price.SaleMultiplier != "1.0000000000" ||
		live.SaleMultiplier != price.SaleMultiplier || !maps.Equal(live.SaleUSD, price.SaleUSD) ||
		live.TokenPriceRulesJSON != row.TokenPriceRulesJSON || price.TokenPriceRulesJSON != row.TokenPriceRulesJSON {
		return ""
	}
	sale := price.SaleUSD
	dims := []string{"input_tokens", "output_tokens", "cache_read", "cache_write_5m", "cache_write_1h"}
	if len(sale) != len(dims) || len(price.BillingDimensions) != len(dims) || len(live.BillingDimensions) != len(dims) {
		return ""
	}
	// Claude 5.6 retail has one unconditional tier, encoded by ztapiClaude56Retail.
	rule, err := common.Marshal([]struct {
		Conditions []string          `json:"conditions"`
		Sale       map[string]string `json:"sale"`
	}{{Sale: sale}})
	if err != nil || string(rule) != row.TokenPriceRulesJSON {
		return ""
	}
	tuple := []any{"system-ephemeral-v1", pin.Model, pin.ChannelID, row.SourceModel, "ztapi-snapshot-" + strconv.FormatInt(row.ID, 10), "messages", "native-v1", "5m"}
	for _, d := range dims {
		if !slices.Contains(price.BillingDimensions, d) || !slices.Contains(live.BillingDimensions, d) {
			return ""
		}
		tuple = append(tuple, sale[d])
	}
	raw, err := common.Marshal(tuple)
	if err != nil {
		return ""
	}
	digest := common.HashZTAPIKey(string(raw))
	if digest != workbenchCacheDigests[pin.Model] {
		return ""
	}
	return digest
}

func (p workbenchAcceptancePolicy) projectPromptCache(c *gin.Context, uid int, wb gin.H, live model.ZTAPIRuntimePublication, price *relaycommon.ZTAPIPublicationSnapshot) {
	if digest := p.cacheBinding(c, uid, live, price); digest != "" {
		wb["prompt_cache"] = "system-ephemeral-bound-v1"
		wb["prompt_cache_binding"] = digest
	}
}

func (p workbenchAcceptancePolicy) bindPromptCacheCheck(c *gin.Context, uid int, group, name string) {
	if !p.cacheScope(uid, name) {
		return
	}
	service.BindZTAPIWorkbenchCacheCheck(c, func(price *relaycommon.ZTAPIPublicationSnapshot) bool {
		if price.PublicName != name || price.AuthorizedGroup != group {
			return false
		}
		ok := false
		err := p.withCatalogRead(c, func() error {
			pin := p.requestPin(c, name).pin
			live := p.jointAuthorizedPublication(c, pin, group, nil)
			ok = live != nil && p.cacheBinding(c, uid, *live, price) != ""
			return nil
		})
		return err == nil && ok
	})
}
