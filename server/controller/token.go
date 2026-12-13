package controller

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func buildMaskedTokenResponse(token *model.Token) *model.Token {
	if token == nil {
		return nil
	}
	maskedToken := *token
	maskedToken.KeyPrefix = token.GetMaskedKey()
	maskedToken.KeyCopyable = token.KeyCiphertext != ""
	maskedToken.KeyCiphertext = ""
	return &maskedToken
}

func buildMaskedTokenResponses(tokens []*model.Token) []*model.Token {
	maskedTokens := make([]*model.Token, 0, len(tokens))
	for _, token := range tokens {
		maskedTokens = append(maskedTokens, buildMaskedTokenResponse(token))
	}
	return maskedTokens
}

func normalizeTokenRestrictions(token *model.Token) error {
	modelLimits, err := normalizeTokenModelLimits(token.ModelLimits, token.ModelLimitsEnabled)
	if err != nil {
		return err
	}
	token.ModelLimits = modelLimits

	if token.AllowIps == nil {
		return nil
	}
	allowIPs, err := normalizeTokenAllowIPs(*token.AllowIps)
	if err != nil {
		return err
	}
	token.AllowIps = &allowIPs
	return nil
}

func normalizeTokenModelLimits(raw string, enabled bool) (string, error) {
	if strings.TrimSpace(raw) == "" {
		if enabled {
			return "", fmt.Errorf("model allowlist cannot be blank when enabled")
		}
		return "", nil
	}

	publicCatalog, err := model.ListZTAPIPublicCatalog()
	if err != nil {
		return "", fmt.Errorf("load public model catalog: %w", err)
	}
	knownModels := make(map[string]struct{}, len(publicCatalog))
	for _, modelName := range model.ZTAPIPublicCatalogNames(publicCatalog) {
		normalized := ratio_setting.FormatMatchingModelName(strings.TrimSpace(modelName))
		if normalized != "" {
			knownModels[normalized] = struct{}{}
		}
	}

	normalizedModels := make(map[string]struct{})
	for _, modelName := range strings.Split(raw, ",") {
		modelName = strings.TrimSpace(modelName)
		if modelName == "" {
			return "", fmt.Errorf("model allowlist contains a blank entry")
		}
		normalized := ratio_setting.FormatMatchingModelName(modelName)
		if normalized == "" {
			return "", fmt.Errorf("model allowlist contains a blank entry")
		}
		if _, ok := knownModels[normalized]; !ok {
			if modelName != model.ZTAPIYunxinImage2Spelling {
				return "", fmt.Errorf("unknown public model %q", modelName)
			}
			image, err := model.GetZTAPIRuntimePublication(model.ZTAPIYunxinImage2PublicName)
			if err != nil || !model.IsZTAPIYunxinImage2SpellingPublication(image.ModelConfigID, image.PublicName,
				image.SourceModel, image.Modality, image.PricePolicy) {
				return "", fmt.Errorf("unknown public model %q", modelName)
			}
		}
		normalizedModels[normalized] = struct{}{}
	}

	result := make([]string, 0, len(normalizedModels))
	for modelName := range normalizedModels {
		result = append(result, modelName)
	}
	sort.Strings(result)
	return strings.Join(result, ","), nil
}

func normalizeTokenAllowIPs(raw string) (string, error) {
	entries := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r'
	})
	normalizedCIDRs := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		var normalized string
		if strings.Contains(entry, "/") {
			prefix, err := netip.ParsePrefix(entry)
			if err != nil {
				return "", fmt.Errorf("invalid source IP CIDR %q: %w", entry, err)
			}
			if prefix.Addr().Is4In6() {
				return "", fmt.Errorf("IPv4-mapped IPv6 CIDR %q is not supported", entry)
			}
			normalized = prefix.Masked().String()
		} else {
			address, err := netip.ParseAddr(entry)
			if err != nil || address.Zone() != "" {
				return "", fmt.Errorf("invalid source IP address %q", entry)
			}
			address = address.Unmap()
			bits := 128
			if address.Is4() {
				bits = 32
			}
			normalized = netip.PrefixFrom(address, bits).String()
		}
		normalizedCIDRs[normalized] = struct{}{}
	}

	result := make([]string, 0, len(normalizedCIDRs))
	for cidr := range normalizedCIDRs {
		result = append(result, cidr)
	}
	sort.Strings(result)
	return strings.Join(result, "\n"), nil
}

func GetAllTokens(c *gin.Context) {
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	tokens, err := model.GetAllUserTokens(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	total, _ := model.CountUserTokens(userId)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func SearchTokens(c *gin.Context) {
	userId := c.GetInt("id")
	keyword := c.Query("keyword")
	token := c.Query("token")

	pageInfo := common.GetPageQuery(c)

	tokens, total, err := model.SearchUserTokens(userId, keyword, token, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func GetToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildMaskedTokenResponse(token))
}

func GetTokenStatus(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(tokenId, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}
	c.JSON(http.StatusOK, gin.H{
		"object":          "credit_summary",
		"total_granted":   token.RemainQuota,
		"total_used":      0, // not supported currently
		"total_available": token.RemainQuota,
		"expires_at":      expiredAt * 1000,
	})
}

func GetTokenUsage(c *gin.Context) {
	authHeader := c.GetHeader("Authorization")
	if authHeader == "" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "No Authorization header",
		})
		return
	}

	parts := strings.Split(authHeader, " ")
	if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "Invalid Bearer token",
		})
		return
	}
	tokenKey := parts[1]

	token, err := model.GetTokenByHash(common.HashZTAPIKey(tokenKey), false)
	if err != nil {
		common.SysError("failed to get token by key: " + err.Error())
		common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
		return
	}
	if token.IsZTAPIWorkbenchImageTask() {
		c.Status(http.StatusForbidden)
		return
	}

	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    true,
		"message": "ok",
		"data": gin.H{
			"object":               "token_usage",
			"name":                 token.Name,
			"total_granted":        token.RemainQuota + token.UsedQuota,
			"total_used":           token.UsedQuota,
			"total_available":      token.RemainQuota,
			"unlimited_quota":      token.UnlimitedQuota,
			"model_limits":         token.GetModelLimitsMap(),
			"model_limits_enabled": token.ModelLimitsEnabled,
			"expires_at":           expiredAt,
		},
	})
}

func AddToken(c *gin.Context) {
	token := model.Token{}
	err := c.ShouldBindJSON(&token)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if token.IsZTAPIWorkbenchImageTask() {
		c.Status(http.StatusForbidden)
		return
	}
	if len(token.Name) > 50 {
		common.ApiErrorI18n(c, i18n.MsgTokenNameTooLong)
		return
	}
	// 非无限额度时，检查额度值是否超出有效范围
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorI18n(c, i18n.MsgTokenQuotaNegative)
			return
		}
		maxQuotaValue := int((1000000000 * common.QuotaPerUnit))
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorI18n(c, i18n.MsgTokenQuotaExceedMax, map[string]any{"Max": maxQuotaValue})
			return
		}
	}
	// 检查用户令牌数量是否已达上限
	if err := normalizeTokenRestrictions(&token); err != nil {
		common.ApiError(c, err)
		return
	}

	maxTokens := operation_setting.GetMaxUserTokens()
	count, err := model.CountUserTokens(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if int(count) >= maxTokens {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": fmt.Sprintf("已达到最大令牌数量限制 (%d)", maxTokens),
		})
		return
	}
	plaintext, keyHash, keyPrefix, err := common.GenerateZTAPIKey()
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgTokenGenerateFailed)
		common.SysLog("failed to generate token key: " + err.Error())
		return
	}
	cleanToken := model.Token{
		UserId:             c.GetInt("id"),
		Name:               token.Name,
		KeyHash:            keyHash,
		KeyPrefix:          keyPrefix,
		KeyCiphertext:      sealTokenKeyForLaterCopy(plaintext),
		Status:             token.Status,
		CreatedTime:        common.GetTimestamp(),
		AccessedTime:       common.GetTimestamp(),
		ExpiredTime:        token.ExpiredTime,
		RemainQuota:        token.RemainQuota,
		UnlimitedQuota:     token.UnlimitedQuota,
		ModelLimitsEnabled: token.ModelLimitsEnabled,
		ModelLimits:        token.ModelLimits,
		AllowIps:           token.AllowIps,
		Group:              token.Group,
		CrossGroupRetry:    token.CrossGroupRetry,
	}
	err = cleanToken.Insert()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"id":           cleanToken.Id,
			"key":          plaintext,
			"key_prefix":   keyPrefix,
			"key_copyable": cleanToken.KeyCiphertext != "",
		},
	})
}

// sealTokenKeyForLaterCopy encrypts a new key so its owner can copy it again.
// Key creation must not fail on this, so a missing master key only means the
// key falls back to being shown once.
func sealTokenKeyForLaterCopy(plaintext string) string {
	ciphertext, err := model.EncryptZTAPITokenKey(plaintext)
	if err != nil {
		common.SysError("failed to encrypt token key for later copy: " + err.Error())
		return ""
	}
	return ciphertext
}

// RevealTokenKey returns the full key of one of the caller's own tokens.
func RevealTokenKey(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	token, err := model.GetTokenByIds(id, c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	plaintext, err := model.DecryptZTAPITokenKey(token.KeyCiphertext)
	if errors.Is(err, model.ErrTokenKeyNotRecoverable) {
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"message": "这个 API Key 创建时只保存了校验值，无法再次显示。请重新生成后再复制。",
		})
		return
	}
	if err != nil {
		common.SysError(fmt.Sprintf("failed to decrypt token %d key: %v", token.Id, err))
		common.ApiErrorMsg(c, "暂时无法读取这个 API Key，请稍后重试。")
		return
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{"key": plaintext})
}

// RegenerateTokenKey issues a new key for one of the caller's tokens. The old
// key stops working at once; quota, limits and usage stay with the token.
func RegenerateTokenKey(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if token.IsZTAPIWorkbenchImageTask() {
		c.Status(http.StatusForbidden)
		return
	}
	plaintext, keyHash, keyPrefix, err := common.GenerateZTAPIKey()
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgTokenGenerateFailed)
		common.SysLog("failed to generate token key: " + err.Error())
		return
	}
	ciphertext := sealTokenKeyForLaterCopy(plaintext)
	if err := model.RegenerateTokenKey(id, userId, keyHash, keyPrefix, ciphertext); err != nil {
		common.ApiError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"id":           id,
			"key":          plaintext,
			"key_prefix":   keyPrefix,
			"key_copyable": ciphertext != "",
		},
	})
}

func DeleteToken(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	err := model.DeleteTokenById(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func UpdateToken(c *gin.Context) {
	userId := c.GetInt("id")
	statusOnly := c.Query("status_only")
	if c.Query("model_limits_only") == "true" {
		updateTokenModelLimits(c, userId)
		return
	}
	token := model.Token{}
	err := c.ShouldBindJSON(&token)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if len(token.Name) > 50 {
		common.ApiErrorI18n(c, i18n.MsgTokenNameTooLong)
		return
	}
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorI18n(c, i18n.MsgTokenQuotaNegative)
			return
		}
		maxQuotaValue := int((1000000000 * common.QuotaPerUnit))
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorI18n(c, i18n.MsgTokenQuotaExceedMax, map[string]any{"Max": maxQuotaValue})
			return
		}
	}
	if statusOnly == "" {
		if err := normalizeTokenRestrictions(&token); err != nil {
			common.ApiError(c, err)
			return
		}
	}

	cleanToken, err := model.GetTokenByIds(token.Id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if cleanToken.IsZTAPIWorkbenchImageTask() || token.IsZTAPIWorkbenchImageTask() {
		c.Status(http.StatusForbidden)
		return
	}
	if token.Status == common.TokenStatusEnabled {
		if cleanToken.Status == common.TokenStatusExpired && cleanToken.ExpiredTime <= common.GetTimestamp() && cleanToken.ExpiredTime != -1 {
			common.ApiErrorI18n(c, i18n.MsgTokenExpiredCannotEnable)
			return
		}
		if cleanToken.Status == common.TokenStatusExhausted && cleanToken.RemainQuota <= 0 && !cleanToken.UnlimitedQuota {
			common.ApiErrorI18n(c, i18n.MsgTokenExhaustedCannotEable)
			return
		}
	}
	if statusOnly != "" {
		cleanToken.Status = token.Status
	} else {
		// If you add more fields, please also update token.Update()
		cleanToken.Name = token.Name
		cleanToken.ExpiredTime = token.ExpiredTime
		cleanToken.RemainQuota = token.RemainQuota
		cleanToken.UnlimitedQuota = token.UnlimitedQuota
		cleanToken.ModelLimitsEnabled = token.ModelLimitsEnabled
		cleanToken.ModelLimits = token.ModelLimits
		cleanToken.AllowIps = token.AllowIps
		cleanToken.Group = token.Group
		cleanToken.CrossGroupRetry = token.CrossGroupRetry
	}
	err = cleanToken.Update()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    buildMaskedTokenResponse(cleanToken),
	})
}

func updateTokenModelLimits(c *gin.Context, userID int) {
	var request struct {
		ID      int    `json:"id"`
		Enabled *bool  `json:"model_limits_enabled"`
		Limits  string `json:"model_limits"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.ID <= 0 || request.Enabled == nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	token, err := model.GetTokenByIds(request.ID, userID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if token.WorkbenchOnly || token.IsZTAPIWorkbenchImageTask() {
		c.Status(http.StatusForbidden)
		return
	}
	limits, err := normalizeTokenModelLimits(request.Limits, *request.Enabled)
	if err == nil {
		token, err = token.UpdatePublicModelLimits(*request.Enabled, limits)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildMaskedTokenResponse(token))
}

type TokenBatch struct {
	Ids []int `json:"ids"`
}

func DeleteTokenBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil || len(tokenBatch.Ids) == 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	userId := c.GetInt("id")
	count, err := model.BatchDeleteTokens(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    count,
	})
}
