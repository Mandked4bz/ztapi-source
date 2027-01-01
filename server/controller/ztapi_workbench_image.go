package controller

import (
	"bytes"
	"io"
	"net/http"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

const workbenchImageMaxTTL = model.ZTAPIWorkbenchImageMaxTTL

type workbenchImageKeyRequest struct {
	Name               string `json:"name"`
	Status             int    `json:"status"`
	ExpiredTime        int64  `json:"expired_time"`
	RemainQuota        int    `json:"remain_quota"`
	UnlimitedQuota     bool   `json:"unlimited_quota"`
	ModelLimitsEnabled bool   `json:"model_limits_enabled"`
	ModelLimits        string `json:"model_limits"`
	Group              string `json:"group"`
	CrossGroupRetry    bool   `json:"cross_group_retry"`
}

func (r workbenchImageKeyRequest) allowed(now int64, wallet int) bool {
	return r.Status == common.TokenStatusEnabled && r.ExpiredTime > now && r.ExpiredTime <= now+workbenchImageMaxTTL &&
		r.RemainQuota > 0 && r.RemainQuota <= min(wallet, model.ZTAPIWorkbenchImageMaxQuota) && !r.UnlimitedQuota &&
		r.ModelLimitsEnabled && model.IsZTAPIWorkbenchNativeImage(r.ModelLimits) && r.Group == "" && !r.CrossGroupRetry
}

func ZTAPIWorkbenchNativeImageScope(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if c.GetHeader("X-ZTAPI-Workbench-Scope") != "native-image-v1" {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.Next()
}

func GetZTAPIWorkbenchImageModels(c *gin.Context) {
	user, err := model.GetUserById(c.GetInt("id"), false)
	if err != nil || user.Status != common.UserStatusEnabled {
		c.Status(http.StatusForbidden)
		return
	}
	catalog, err := model.ListZTAPIPublicCatalog()
	if err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	images := []model.ZTAPIPublicCatalogItem{}
	if _, ok := service.GetUserUsableGroups(user.Group)["default"]; ok {
		for _, item := range model.FilterZTAPIPublicCatalogByGroups(catalog, []string{"default"}) {
			if item.ImageCapabilities != nil && model.IsZTAPIWorkbenchNativeImage(item.ModelName) {
				images = append(images, item)
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": model.ZTAPIPublicCatalogNames(images), "catalog": images})
}

func CreateZTAPIWorkbenchImageKey(c *gin.Context) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	if err != nil {
		c.Status(http.StatusRequestEntityTooLarge)
		return
	}
	var r workbenchImageKeyRequest
	if common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil || common.DecodeJsonStrict(bytes.NewReader(raw), &r) != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	user, err := model.GetUserById(c.GetInt("id"), false)
	now := common.GetTimestamp()
	if err != nil || user.Status != common.UserStatusEnabled || !r.allowed(now, user.Quota) {
		c.Status(http.StatusForbidden)
		return
	}
	pub, err := model.GetZTAPIRuntimePublication(r.ModelLimits)
	if _, usable := service.GetUserUsableGroups(user.Group)["default"]; !usable || err != nil ||
		pub == nil || (pub.PricePolicy != string(model.ZTAPIPricePolicyYunxinImage20261211) && pub.PricePolicy != model.NanoPolicy) || !slices.Contains(pub.Groups, "default") {
		c.Status(http.StatusForbidden)
		return
	}
	count, err := model.CountUserTokens(user.Id)
	if err != nil || count >= int64(operation_setting.GetMaxUserTokens()) {
		c.Status(http.StatusConflict)
		return
	}
	plain, hash, prefix, err := common.GenerateZTAPIKey()
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	// Keep one-time plaintext and an immutable scope marker, not a reusable secret copy.
	key := model.Token{UserId: user.Id, Name: model.ZTAPIWorkbenchImageKeyPrefix + hash[:24], KeyHash: hash, KeyPrefix: prefix,
		Status: common.TokenStatusEnabled, CreatedTime: now, AccessedTime: now, ExpiredTime: r.ExpiredTime, RemainQuota: r.RemainQuota,
		ModelLimitsEnabled: true, ModelLimits: r.ModelLimits, Group: "default", WorkbenchOnly: true}
	if err := key.Insert(); err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	common.ApiSuccess(c, gin.H{"id": key.Id, "key": plain, "key_prefix": prefix, "key_copyable": false})
}

func RequireZTAPIWorkbenchOwnedImageKey(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	key, err := model.GetTokenByIds(id, c.GetInt("id"))
	if err != nil || !key.IsZTAPIWorkbenchImageTask() || !key.WorkbenchOnly {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.Next()
}
