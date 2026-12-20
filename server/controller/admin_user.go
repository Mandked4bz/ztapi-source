/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

package controller

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type adminUserResponse struct {
	ID               int                       `json:"id"`
	Username         string                    `json:"username"`
	DisplayName      string                    `json:"display_name"`
	Email            string                    `json:"email"`
	Role             int                       `json:"role"`
	Status           int                       `json:"status"`
	Group            string                    `json:"group" gorm:"column:user_group"`
	Quota            int                       `json:"quota"`
	BalanceU         string                    `json:"balance_u"`
	BalanceLabel     string                    `json:"balance_label"`
	HasDebt          bool                      `json:"has_debt"`
	FundingKind      model.FundingClass        `json:"funding_kind,omitempty"`
	UsedQuota        int                       `json:"used_quota"`
	RequestCount     int                       `json:"request_count"`
	Remark           string                    `json:"remark"`
	CreatedAt        int64                     `json:"created_at"`
	LastLoginAt      int64                     `json:"last_login_at"`
	PreviousUsername string                    `json:"previous_username,omitempty"`
	TrialIdentity    *model.ZTAPITrialIdentity `json:"trial_identity,omitempty" gorm:"-"`
}

type adminUserStatusRequest struct {
	Status         int    `json:"status"`
	ExpectedStatus int    `json:"expected_status"`
	Reason         string `json:"reason"`
}

type adminUserPasswordRequest struct {
	Password string `json:"password"`
	Reason   string `json:"reason"`
}

type adminUserRoleRequest struct {
	Role         int    `json:"role"`
	ExpectedRole int    `json:"expected_role"`
	Reason       string `json:"reason"`
}

func GetZTAPIAdminUsers(c *gin.Context) {
	writeZTAPIAdminUserPage(c, false)
}

func GetZTAPIAdminStaff(c *gin.Context) {
	writeZTAPIAdminUserPage(c, true)
}

func writeZTAPIAdminUserPage(c *gin.Context, staffOnly bool) {
	query := model.DB.Model(&model.User{}).Where("deleted_at IS NULL")
	keyword := strings.TrimSpace(c.Query("keyword"))
	if staffOnly && keyword == "" {
		query = query.Where("role IN ?", []int{common.RoleSupportUser, common.RoleFinanceUser, common.RoleAdminUser, common.RoleRootUser})
	}
	if keyword != "" {
		like := "%" + keyword + "%"
		includeEmail := adminViewerCanSearchEmail(c.GetInt("role"))
		trialTable := !staffOnly && model.DB.Migrator().HasTable(&model.ZTAPIClientTrial{})
		if trialTable && (strings.HasPrefix(keyword, "#") || strings.HasPrefix(keyword, "trial:")) {
			slot, err := strconv.Atoi(strings.TrimPrefix(strings.TrimPrefix(keyword, "#"), "trial:"))
			if err != nil || slot < 1 || slot > 100 {
				common.ApiErrorMsg(c, "Invalid trial slot.")
				return
			}
			query = query.Where("users.id IN (?)", model.DB.Model(&model.ZTAPIClientTrial{}).Select("user_id").Where("slot = ?", slot))
		} else if id, err := strconv.Atoi(keyword); err == nil && includeEmail {
			query = query.Where("id = ? OR username LIKE ? OR email LIKE ? OR display_name LIKE ?", id, like, like, like)
		} else if err == nil {
			query = query.Where("id = ? OR username LIKE ? OR display_name LIKE ?", id, like, like)
		} else if includeEmail {
			query = query.Where("username LIKE ? OR email LIKE ? OR display_name LIKE ? OR previous_username = ?", like, like, like, keyword)
		} else {
			query = query.Where("username LIKE ? OR display_name LIKE ? OR previous_username = ?", like, like, keyword)
		}
	}
	if value := c.Query("status"); value != "" {
		status, err := strconv.Atoi(value)
		if err != nil {
			writeAdminUserError(c, model.ErrAdminUserInvalidStatus)
			return
		}
		query = query.Where("status = ?", status)
	}
	if value := c.Query("role"); value != "" && !staffOnly {
		role, err := strconv.Atoi(value)
		if err != nil || !common.IsValidateRole(role) {
			writeAdminUserError(c, model.ErrAdminUserInvalidRole)
			return
		}
		query = query.Where("role = ?", role)
	}

	writeAdminUserPage(c, query)
}

func writeAdminUserPage(c *gin.Context, query *gorm.DB) {
	params, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		writeAdminUserError(c, errors.New("invalid admin user query"))
		return
	}
	filter := params["funding_kind"]
	if len(filter) != 0 && (len(filter) != 1 || !model.FundingClass(filter[0]).Valid()) {
		writeAdminUserError(c, model.ErrAdminFundingClass)
		return
	}
	query, kind, args := model.AdminFundingTagProjection(query)
	if len(filter) == 1 {
		query = query.Where("("+kind+") = ?", append(append([]any(nil), args...), filter[0])...)
	}
	pageInfo := common.GetPageQuery(c)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	items := make([]adminUserResponse, 0)
	if err := query.Select(adminUserProjectionColumns()+", ("+kind+") AS funding_kind", args...).Order("users.id DESC").Offset(pageInfo.GetStartIdx()).Limit(pageInfo.GetPageSize()).Scan(&items).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	for i := range items {
		decorateAdminUserResponse(&items[i], c.GetInt("role"))
		trial, err := model.ReadZTAPITrialIdentity(items[i].ID)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		items[i].TrialIdentity = trial
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}

func GetZTAPIAdminUser(c *gin.Context) {
	userID, ok := parseAdminUserID(c)
	if !ok {
		return
	}
	writeAdminUserDetail(c, userID, false)
}

func writeAdminUserDetail(c *gin.Context, userID int, enforceTargetRole bool) {
	query, kind, args := model.AdminFundingTagProjection(model.DB.Model(&model.User{}))
	var user adminUserResponse
	err := query.Select(adminUserProjectionColumns()+", ("+kind+") AS funding_kind", args...).Where("users.id = ?", userID).Scan(&user).Error
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if user.ID == 0 {
		writeAdminUserError(c, gorm.ErrRecordNotFound)
		return
	}
	if enforceTargetRole && !canManageTargetRole(c.GetInt("role"), user.Role) {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionSameLevel)
		return
	}
	decorateAdminUserResponse(&user, c.GetInt("role"))
	user.TrialIdentity, err = model.ReadZTAPITrialIdentity(user.ID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, user)
}

func adminUserProjectionColumns() string {
	groupColumn := "`group`"
	if model.DB.Dialector.Name() == "postgres" {
		groupColumn = `"group"`
	}
	return "users.id, users.username, users.previous_username, users.display_name, users.email, users.role, users.status, users." + groupColumn +
		" AS user_group, users.quota, users.used_quota, users.request_count, users.remark, users.created_at, users.last_login_at"
}

func UpdateZTAPIAdminUserStatus(c *gin.Context) {
	userID, ok := parseAdminUserID(c)
	if !ok {
		return
	}
	var request adminUserStatusRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeAdminUserError(c, err)
		return
	}
	request.Reason = strings.TrimSpace(request.Reason)
	if request.Reason == "" {
		writeAdminUserError(c, errors.New("status change reason is required"))
		return
	}
	updated, err := model.UpdateZTAPIUserStatus(userID, c.GetInt("role"), request.Status, request.ExpectedStatus)
	cacheSyncPending := errors.Is(err, model.ErrAdminUserCacheSyncPending)
	if err != nil && !cacheSyncPending {
		writeAdminUserError(c, err)
		return
	}
	if cacheSyncPending {
		common.SysLog(fmt.Sprintf("user %d status committed with delayed cache synchronization: %s", updated.Id, err.Error()))
	}
	invalidateAdminUserSecurityCaches(updated.Id)
	auditResult := "committed"
	if cacheSyncPending {
		auditResult = "committed_cache_sync_pending"
	}
	recordManageAuditFor(c, updated.Id, "user.status_update", map[string]interface{}{
		"target_user_id": updated.Id,
		"from_status":    request.ExpectedStatus,
		"to_status":      updated.Status,
		"reason":         request.Reason,
		"result":         auditResult,
	})
	if cacheSyncPending {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data":    projectAdminUser(updated, c.GetInt("role")),
			"warning": "用户状态已更新，但缓存同步暂时延迟。",
		})
		return
	}
	common.ApiSuccess(c, projectAdminUser(updated, c.GetInt("role")))
}

// ResetZTAPIAdminUserPassword sets a password for a customer who cannot reach
// password recovery, and records who did it and why. The password itself never
// reaches the audit log, and the account's sessions end with the change.
func ResetZTAPIAdminUserPassword(c *gin.Context) {
	userID, ok := parseAdminUserID(c)
	if !ok {
		return
	}
	var request adminUserPasswordRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeAdminUserError(c, err)
		return
	}
	request.Reason = strings.TrimSpace(request.Reason)
	if request.Reason == "" {
		writeAdminUserError(c, errors.New("password reset reason is required"))
		return
	}
	if err := service.ValidateZTAPIPassword(request.Password); err != nil {
		writeAdminUserError(c, errors.New("password must be 10 to 256 characters"))
		return
	}
	encodedPassword, err := service.HashZTAPIPassword(request.Password)
	if err != nil {
		writeAdminUserError(c, errors.New("password could not be stored"))
		return
	}
	updated, err := model.ResetZTAPIUserPasswordByAdmin(userID, c.GetInt("id"), c.GetInt("role"), encodedPassword, time.Now().UTC())
	if err != nil {
		writeAdminUserError(c, err)
		return
	}
	invalidateAdminUserSecurityCaches(updated.Id)
	recordManageAuditFor(c, updated.Id, "user.password_reset", map[string]interface{}{
		"target_user_id": updated.Id,
		"reason":         request.Reason,
		"result":         "committed",
	})
	common.ApiSuccess(c, projectAdminUser(updated, c.GetInt("role")))
}

func UpdateZTAPIAdminStaffRole(c *gin.Context) {
	userID, ok := parseAdminUserID(c)
	if !ok {
		return
	}
	var request adminUserRoleRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeAdminUserError(c, err)
		return
	}
	request.Reason = strings.TrimSpace(request.Reason)
	if request.Reason == "" {
		writeAdminUserError(c, errors.New("role change reason is required"))
		return
	}
	updated, err := model.UpdateZTAPIUserRole(userID, request.Role, request.ExpectedRole)
	if err != nil {
		writeAdminUserError(c, err)
		return
	}
	invalidateAdminUserSecurityCaches(updated.Id)
	recordManageAuditFor(c, updated.Id, "user.role_update", map[string]interface{}{
		"target_user_id": updated.Id,
		"from_role":      request.ExpectedRole,
		"to_role":        updated.Role,
		"reason":         request.Reason,
	})
	common.ApiSuccess(c, projectAdminUser(updated, c.GetInt("role")))
}

func projectAdminUser(user *model.User, viewerRole int) adminUserResponse {
	projected := adminUserResponse{
		ID: user.Id, Username: user.Username, DisplayName: user.DisplayName, Email: user.Email,
		Role: user.Role, Status: user.Status, Group: user.Group, Quota: user.Quota,
		UsedQuota: user.UsedQuota, RequestCount: user.RequestCount, Remark: user.Remark,
		CreatedAt: user.CreatedAt, LastLoginAt: user.LastLoginAt,
	}
	decorateAdminUserResponse(&projected, viewerRole)
	return projected
}

func decorateAdminUserResponse(user *adminUserResponse, viewerRole int) {
	user.BalanceU = decimal.NewFromInt(int64(user.Quota)).DivRound(decimal.NewFromFloat(common.QuotaPerUnit), 6).StringFixed(6)
	user.BalanceLabel = user.BalanceU + " U"
	user.HasDebt = user.Quota < 0
	if !adminViewerCanSearchEmail(viewerRole) {
		user.Email = maskAdminUserEmail(user.Email)
	}
}

func adminViewerCanSearchEmail(viewerRole int) bool {
	return viewerRole == common.RoleAdminUser || viewerRole == common.RoleRootUser
}

func maskAdminUserEmail(email string) string {
	separator := strings.LastIndexByte(email, '@')
	if separator <= 0 || separator == len(email)-1 {
		return "***"
	}
	local := []rune(email[:separator])
	if len(local) == 0 {
		return "***"
	}
	return string(local[0]) + "***" + email[separator:]
}

func parseAdminUserID(c *gin.Context) (int, bool) {
	userID, err := strconv.Atoi(c.Param("id"))
	if err != nil || userID <= 0 {
		writeAdminUserError(c, errors.New("invalid user id"))
		return 0, false
	}
	return userID, true
}

func invalidateAdminUserSecurityCaches(userID int) {
	if err := model.InvalidateUserCache(userID); err != nil {
		common.SysLog(fmt.Sprintf("failed to invalidate user cache for user %d: %s", userID, err.Error()))
	}
	if err := model.InvalidateUserTokensCache(userID); err != nil {
		common.SysLog(fmt.Sprintf("failed to invalidate token cache for user %d: %s", userID, err.Error()))
	}
}

func writeAdminUserError(c *gin.Context, err error) {
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		status = http.StatusNotFound
	case errors.Is(err, model.ErrAdminUserForbidden):
		status = http.StatusForbidden
	case errors.Is(err, model.ErrAdminUserStateConflict), errors.Is(err, model.ErrLastEnabledRoot), errors.Is(err, model.ErrAdminUserDebtOutstanding):
		status = http.StatusConflict
	}
	c.JSON(status, gin.H{"success": false, "message": err.Error()})
}
