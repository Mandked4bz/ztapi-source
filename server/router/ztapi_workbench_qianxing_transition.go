package router

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const workbenchRequestPinKey = "ztapi_workbench_request_execution_pin"

func (p workbenchAcceptancePolicy) withCatalogRead(c *gin.Context, read func() error) error {
	if p.qianxing == nil {
		return read()
	}
	return model.WithZTAPIWorkbenchCatalogRead(c.Request.Context(), func(ctx context.Context) error {
		request := c.Request
		c.Request = request.WithContext(ctx)
		defer func() { c.Request = request }()
		return read()
	})
}

type workbenchQianxingTransition struct {
	EvidenceSHA256 string `json:"evidence_sha256"`
	CodexSHA256    string `json:"codex_credential_sha256"`
	ClaudeSHA256   string `json:"claude_credential_sha256"`
}

func (t *workbenchQianxingTransition) valid() bool {
	return validWorkbenchDigest(t.EvidenceSHA256) && validWorkbenchDigest(t.CodexSHA256) &&
		validWorkbenchDigest(t.ClaudeSHA256) && t.CodexSHA256 != t.ClaudeSHA256
}

type workbenchQianxingPairsRead struct {
	pairs map[string]model.ZTAPIWorkbenchQianxingPair
	err   error
}

func (p workbenchAcceptancePolicy) qianxingPairs(c *gin.Context) (map[string]model.ZTAPIWorkbenchQianxingPair, error) {
	const key = "ztapi_workbench_qianxing_pairs"
	if stored, ok := c.Get(key); ok {
		r := stored.(workbenchQianxingPairsRead)
		return r.pairs, r.err
	}
	pairs, err := model.LoadZTAPIWorkbenchQianxingPairs(c.Request.Context(), p.qianxing.EvidenceSHA256)
	c.Set(key, workbenchQianxingPairsRead{pairs, err})
	return pairs, err
}

func (p workbenchAcceptancePolicy) qianxingAfterPin(row model.ZTAPIModelPublicationSnapshot, priceVersion uint64) WorkbenchAcceptanceModel {
	ids := row.ChannelIDs()
	if row.ID <= 0 || row.PriceSourceID <= 0 || priceVersion == 0 || len(ids) != 1 {
		return WorkbenchAcceptanceModel{}
	}
	exec := &model.ZTAPIWorkbenchExecution{Role: "project", SourceModel: row.SourceModel, UpstreamModel: row.SourceModel,
		PriceSourceID: row.PriceSourceID, PriceSourceVersion: priceVersion, ReceiptSHA256: p.qianxing.EvidenceSHA256}
	pin := WorkbenchAcceptanceModel{Model: row.PublicName, SnapshotID: row.ID, Version: row.ModelVersion,
		ChannelID: ids[0], Execution: exec}
	if row.SourceModel == "claude-haiku-5-5" && row.PublicName == "zt-claude-haiku-5.5" && row.XcloudCostSourceID > 0 && ids[0] == 4 {
		pin.UpstreamOrigin = model.ZTAPIWorkbenchXcloudOrigin
		pin.CredentialSHA256 = p.models["zt-claude-sonnet-5.5"].CredentialSHA256
		exec.ClientProtocol, exec.UpstreamProtocol = "messages", "messages"
	} else if row.QianxingCostSourceID > 0 {
		pin.UpstreamOrigin = "https://fast.qianxing.pro"
		exec.ImageInputs = model.ZTAPIWorkbenchInlineImageInputs
		exec.ImageReceiptSHA256 = model.QianxingWorkbenchImageReceipt(row.SourceModel)
		switch {
		case types.IsZTAPIQianxingCodexModel(row.SourceModel):
			pin.CredentialSHA256 = p.qianxing.CodexSHA256
			exec.ClientProtocol, exec.UpstreamProtocol, exec.MaxInputTokensPerImage = "responses", "responses", 12288
		case types.IsZTAPIQianxingClaudeModel(row.SourceModel):
			pin.CredentialSHA256 = p.qianxing.ClaudeSHA256
			exec.ClientProtocol, exec.UpstreamProtocol, exec.MaxInputTokensPerImage = "messages", "messages", 6656
		}
	}
	if !validJointWorkbenchPin(pin) {
		return WorkbenchAcceptanceModel{}
	}
	bound := bindWorkbenchUpstream(pin)
	pin.Execution = &bound
	return pin
}

func (p workbenchAcceptancePolicy) pinForQianxingRuntime(ctx context.Context, pairs map[string]model.ZTAPIWorkbenchQianxingPair, pub model.ZTAPIRuntimePublication) WorkbenchAcceptanceModel {
	if pair, ok := pairs[pub.PublicName]; ok {
		if pair.After.ID == pub.SnapshotID {
			return p.qianxingAfterPin(pair.After, pub.PriceSourceVersion)
		}
		var row model.ZTAPIModelPublicationSnapshot
		db := model.ZTAPIWorkbenchCatalogReadDB(ctx)
		if err := db.First(&row, pub.SnapshotID).Error; err != nil {
			return WorkbenchAcceptanceModel{}
		}
		base, err := model.VerifiedZTAPIProfitBase(db, &row)
		if err != nil {
			return WorkbenchAcceptanceModel{}
		}
		if base.ID == pair.After.ID {
			// Reuse only the original audited execution/vision pin. Runtime
			// pricing and the hold continue to bind the actual new snapshot.
			return p.qianxingAfterPin(pair.After, pub.PriceSourceVersion)
		}
	}
	return p.models[pub.PublicName]
}

func (p workbenchAcceptancePolicy) activeQianxingPins(c *gin.Context) (map[string]WorkbenchAcceptanceModel, error) {
	var pins map[string]WorkbenchAcceptanceModel
	err := p.withCatalogRead(c, func() error {
		var err error
		pins, err = p.readActiveQianxingPins(c)
		return err
	})
	return pins, err
}

func (p workbenchAcceptancePolicy) readActiveQianxingPins(c *gin.Context) (map[string]WorkbenchAcceptanceModel, error) {
	pairs, err := p.qianxingPairs(c)
	if err != nil || len(pairs) == 0 {
		return p.models, err
	}
	_, runtime, err := model.ListZTAPIWorkbenchCurrentCatalog(c.Request.Context())
	if err != nil {
		return nil, err
	}
	pins := make(map[string]WorkbenchAcceptanceModel, len(runtime))
	for name, pub := range runtime {
		if pin := p.pinForQianxingRuntime(c.Request.Context(), pairs, pub); pin.Model != "" && slices.Contains(pub.AllowedChannelIDs, pin.ChannelID) {
			pins[name] = pin
		}
	}
	return pins, nil
}

type workbenchAuthorizedExecutionPin struct {
	pin    WorkbenchAcceptanceModel
	frozen model.ZTAPIModelPublicationSnapshot
}

func (p workbenchAcceptancePolicy) requestPin(c *gin.Context, name string) workbenchAuthorizedExecutionPin {
	if candidate, ok := c.Get(workbenchRequestPinKey); ok {
		pin := candidate.(workbenchAuthorizedExecutionPin)
		if pin.pin.Model == name {
			return pin
		}
	}
	return workbenchAuthorizedExecutionPin{pin: p.models[name]}
}

func (p workbenchAcceptancePolicy) authorizeTransitionHold(c *gin.Context, key *model.Token, group string, messages bool) (*relaycommon.ZTAPIPublicationSnapshot, int) {
	pairs, err := p.qianxingPairs(c)
	if err != nil {
		return nil, http.StatusServiceUnavailable
	}
	pair, ok := pairs[key.ModelLimits]
	if !ok {
		return nil, 0 // ordinary Workbench path
	}
	row, price, status := readWorkbenchOwnedPrice(c, key, key.ModelLimits, messages)
	if status != http.StatusOK {
		return nil, status
	}
	if row.FinalAttempt != 0 || key.ExpiredTime <= time.Now().Unix() || !pair.AllowsFrozen(c.Request.Context(), price.WorkbenchSnapshotID) {
		return nil, http.StatusConflict
	}
	frozen, baseID, err := pair.FrozenSnapshotAt(c.Request.Context(), price.WorkbenchSnapshotID)
	if err != nil || price.PublicationID != frozen.ModelConfigID || price.PublicName != frozen.PublicName ||
		price.SourceModel != frozen.SourceModel || price.Version != frozen.ModelVersion || price.PriceSourceID != frozen.PriceSourceID ||
		price.QianxingCostSourceID != frozen.QianxingCostSourceID || price.XcloudCostSourceID != frozen.XcloudCostSourceID ||
		price.AuthorizedGroup != group || (price.GuardSnapshotID != 0 && price.GuardSnapshotID != frozen.ID) {
		return nil, http.StatusConflict
	}
	pin := p.models[key.ModelLimits]
	if baseID == pair.After.ID {
		pin = p.qianxingAfterPin(pair.After, price.PriceSourceVersion)
	}
	if pin.Execution == nil || pin.SnapshotID > frozen.ID || pin.Version > frozen.ModelVersion ||
		!slices.Equal(price.AllowedChannelIDs, []int{pin.ChannelID}) || (pin.Execution.ClientProtocol == "messages") != messages ||
		helper.ValidateZTAPIMappedPriceRoute(price, pin.ChannelID, pin.UpstreamOrigin, pin.Execution.UpstreamModel) != nil {
		return nil, http.StatusConflict
	}
	channel, err := model.ZTAPIWorkbenchFrozenDirectChannel(c.Request.Context(), frozen, group, pin.ChannelID)
	if err != nil || !jointWorkbenchChannelMatches(channel, pin) {
		return nil, http.StatusForbidden
	}
	if _, err := service.ZTAPIWorkbenchQuote(price, 1024, 2048); err != nil ||
		pin.Execution.UsesInlineImages() && !service.ZTAPIWorkbenchImagePricingEligible(price) {
		return nil, http.StatusConflict
	}
	common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	middleware.PinZTAPIWorkbenchPublication(c, price.PublicName, frozen.ModelVersion, frozen.ID, pin.ChannelID)
	c.Set(workbenchRequestPinKey, workbenchAuthorizedExecutionPin{pin: pin, frozen: frozen})
	return price, http.StatusOK
}
