package controller

import (
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

func PreviewZTAPIProfitPricing(c *gin.Context) {
	if !canReadAdminProcurement(c) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "需要财务读取权限。"})
		return
	}
	var request struct {
		FXPolicyID int64                     `json:"fx_policy_id"`
		Targets    []model.ZTAPIProfitTarget `json:"targets"`
	}
	if c.ShouldBindJSON(&request) != nil || len(request.Targets) == 0 || len(request.Targets) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的定价预览参数。"})
		return
	}
	db := model.DB.WithContext(c.Request.Context())
	catalog, err := model.ReadZTAPIProfitCatalog(c.Request.Context(), db, time.Now())
	if err != nil || request.FXPolicyID != catalog.Basis.FXPolicyID {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "采购证据或汇率已变化，请刷新。"})
		return
	}
	fx, err := decimal.NewFromString(catalog.Basis.FX)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	results := map[int][]model.ZTAPIProfitBucket{}
	for _, target := range request.Targets {
		var cfg model.ZTAPIModelConfig
		if target.ModelConfigID <= 0 || db.First(&cfg, target.ModelConfigID).Error != nil || !cfg.Published || cfg.Version != target.ExpectedVersion || results[cfg.ID] != nil {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": "模型快照已变化，请刷新。"})
			return
		}
		buckets, err := model.PreviewZTAPIProfitTarget(catalog.Buckets[cfg.SourceModel], fx, target)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "净赚比例必须至少为 5%，并且所有分桶须有已核采购证据。"})
			return
		}
		results[cfg.ID] = buckets
	}
	common.ApiSuccess(c, gin.H{"basis": catalog.Basis, "models": results, "preview_only": true})
}

func ApplyZTAPIProfitPricing(c *gin.Context) {
	if !common.HasAdminPermission(c.GetInt("role"), common.PermissionFinanceWrite) || !common.HasAdminPermission(c.GetInt("role"), common.PermissionModelWrite) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "需要财务及模型写入权限。"})
		return
	}
	var request struct {
		FXPolicyID int64                     `json:"fx_policy_id"`
		Targets    []model.ZTAPIProfitTarget `json:"targets"`
	}
	if c.ShouldBindJSON(&request) != nil || len(request.Targets) == 0 || len(request.Targets) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的改价参数。"})
		return
	}
	rows, err := model.ApplyZTAPIProfitPricing(c.Request.Context(), model.DB, c.GetInt("id"), request.FXPolicyID, request.Targets, time.Now())
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "新售价未提交：快照、采购证据、汇率或净赚红线未通过，请刷新核对。"})
		return
	}
	common.ApiSuccess(c, gin.H{"snapshots": rows})
}
