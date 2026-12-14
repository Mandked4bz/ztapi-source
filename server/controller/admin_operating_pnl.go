package controller

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/operating"
	"github.com/gin-gonic/gin"
)

var operatingReadSlot = make(chan struct{}, 1)

type cachedOperatingReport struct {
	report   operating.Report
	expiry   time.Time
	revision uint64
}

var operatingCache = struct {
	sync.Mutex
	revision uint64
	entries  map[[3]string]cachedOperatingReport
}{entries: make(map[[3]string]cachedOperatingReport)}

func GetAdminOperatingPnL(c *gin.Context) {
	key := [3]string{c.Query("period"), c.Query("from"), c.Query("to")}
	now := time.Now()
	window, err := operating.NewWindow(key[0], key[1], key[2], now)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid operating period"})
		return
	}
	c.Header("Cache-Control", "private, no-store")
	operatingCache.Lock()
	entry, hit := operatingCache.entries[key]
	rev := operatingCache.revision
	operatingCache.Unlock()
	if hit && entry.revision == rev && now.Before(entry.expiry) &&
		now.In(time.FixedZone("CST", 8*3600)).Day() == entry.report.AsOf.Day() {
		common.ApiSuccess(c, entry.report)
		return
	}
	select {
	case operatingReadSlot <- struct{}{}:
		defer func() { <-operatingReadSlot }()
	default:
		c.Header("Retry-After", "2")
		c.JSON(http.StatusTooManyRequests, gin.H{"success": false, "message": "operating report is being refreshed"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	result, err := operating.ReadReport(ctx, model.DB, window)
	if err != nil {
		code := "operating_evidence_unavailable"
		if errors.Is(err, operating.ErrCoverageLimit) {
			code = "operating_replay_limit"
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "operating report temporarily unavailable", "code": code})
		return
	}
	operatingCache.Lock()
	if len(operatingCache.entries) >= 16 {
		operatingCache.entries = make(map[[3]string]cachedOperatingReport)
	}
	operatingCache.entries[key] = cachedOperatingReport{result, time.Now().Add(20 * time.Second), rev}
	operatingCache.Unlock()
	common.ApiSuccess(c, result)
}

func SetAdminOperatingCostFactor(c *gin.Context) {
	var req struct {
		Value    string `json:"value"`
		Expected string `json:"expected_value"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
	if c.ShouldBindJSON(&req) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid factor payload"})
		return
	}
	rate := operating.CashFactor(req.Value)
	if rate == nil || (req.Expected != "" && operating.CashFactor(req.Expected) == nil) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid Xcloud cash factor"})
		return
	}
	next := rate.String()
	err := model.UpdateOptionIfMatches(operating.XcloudRateOption, req.Expected, next, "")
	if errors.Is(err, model.ErrOptionValueConflict) {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "operating factor changed"})
		return
	}
	if err != nil && !errors.Is(err, model.ErrOptionRuntimeSyncPending) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "operating factor not updated"})
		return
	}
	operatingCache.Lock()
	operatingCache.revision++
	operatingCache.Unlock()
	recordManageAudit(c, "settings.operating_cost_factor", map[string]interface{}{"previous": req.Expected, "value": next})
	common.ApiSuccess(c, gin.H{"xcloud_cash_factor": next})
}

func SetAdminOperatingSupplierBalances(c *gin.Context) {
	var req struct {
		YunxinPoints       *string `json:"yunxin_points"`
		XcloudNominalUSD   *string `json:"xcloud_nominal_usd"`
		QianxingNominalUSD *string `json:"qianxing_nominal_usd"`
		ExpectedRevision   *string `json:"expected_revision"`
	}
	c.Header("Cache-Control", "private, no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
	if c.ShouldBindJSON(&req) != nil || req.ExpectedRevision == nil ||
		(req.YunxinPoints == nil) != (req.XcloudNominalUSD == nil) ||
		(req.YunxinPoints == nil && req.QianxingNominalUSD == nil) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid supplier balance payload"})
		return
	}
	prev, raw, err := operating.ReadManualSupplierSnapshot(model.DB.WithContext(c.Request.Context()))
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "supplier balance snapshot unavailable"})
		return
	}
	revision := ""
	if prev != nil {
		revision = prev.Revision
	}
	if revision != *req.ExpectedRevision {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "supplier balance snapshot changed"})
		return
	}
	now := time.Now()
	var next operating.ManualSupplierSnapshot
	if prev != nil {
		next = *prev
		next.Revision = ""
	}
	if req.YunxinPoints != nil {
		legacy, validationErr := operating.NewManualSupplierSnapshot(*req.YunxinPoints, *req.XcloudNominalUSD, now)
		if validationErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid supplier balances"})
			return
		}
		next.YunxinPoints, next.XcloudNominalUSD, next.ObservedAt = legacy.YunxinPoints, legacy.XcloudNominalUSD, legacy.ObservedAt
	} else if prev == nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "legacy supplier balances required for first snapshot"})
		return
	}
	if req.QianxingNominalUSD != nil {
		next, err = next.WithQianxingBalance(*req.QianxingNominalUSD, now)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid Qianxing supplier balance"})
			return
		}
	}
	encoded, err := common.Marshal(next)
	if err == nil {
		err = model.UpdateOptionIfMatches(operating.ManualSupplierOption, raw, string(encoded), "")
	}
	if errors.Is(err, model.ErrOptionValueConflict) {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "supplier balance snapshot changed"})
		return
	}
	if err != nil && !errors.Is(err, model.ErrOptionRuntimeSyncPending) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "supplier balance snapshot not saved"})
		return
	}
	operatingCache.Lock()
	operatingCache.revision++
	operatingCache.Unlock()
	recordManageAudit(c, "settings.operating_supplier_balances", map[string]interface{}{
		"yunxin_points": next.YunxinPoints, "xcloud_nominal_usd": next.XcloudNominalUSD,
		"qianxing_nominal_usd": next.QianxingNominalUSD, "previous_revision": revision,
	})
	common.ApiSuccess(c, next)
}
