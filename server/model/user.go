package model

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

const UserNameMaxLength = 20

// User if you add sensitive fields, don't forget to clean them in setupLogin function.
// Otherwise, the sensitive information will be saved on local storage in plain text!
type User struct {
	Id                int            `json:"id"`
	Username          string         `json:"username" gorm:"unique;index" validate:"max=20"`
	PreviousUsername  string         `json:"-" gorm:"size:255;not null;default:''"`
	UsernameChangedAt int64          `json:"-" gorm:"not null;default:0"`
	Password          string         `json:"password" gorm:"not null;" validate:"min=8,max=20"`
	OriginalPassword  string         `json:"original_password" gorm:"-:all"` // this field is only for Password change verification, don't save it to database!
	DisplayName       string         `json:"display_name" gorm:"index" validate:"max=20"`
	Role              int            `json:"role" gorm:"type:int;default:1"`   // admin, common
	Status            int            `json:"status" gorm:"type:int;default:1"` // enabled, disabled
	DebtSuspended     bool           `json:"-" gorm:"not null;default:false;column:debt_suspended"`
	Email             string         `json:"email" gorm:"index" validate:"max=50"`
	GitHubId          string         `json:"github_id" gorm:"column:github_id;index"`
	DiscordId         string         `json:"discord_id" gorm:"column:discord_id;index"`
	OidcId            string         `json:"oidc_id" gorm:"column:oidc_id;index"`
	WeChatId          string         `json:"wechat_id" gorm:"column:wechat_id;index"`
	TelegramId        string         `json:"telegram_id" gorm:"column:telegram_id;index"`
	VerificationCode  string         `json:"verification_code" gorm:"-:all"`                         // this field is only for Email verification, don't save it to database!
	AccessToken       *string        `json:"-" gorm:"type:char(32);column:access_token;uniqueIndex"` // this token is for system management
	SessionVersion    int64          `json:"-" gorm:"-:all"`                                         // resolved from auth_sessions, never stored in users
	Quota             int            `json:"quota" gorm:"type:int;default:0"`
	UsedQuota         int            `json:"used_quota" gorm:"type:bigint;default:0;column:used_quota"` // used quota
	RequestCount      int            `json:"request_count" gorm:"type:int;default:0;"`                  // request number
	Group             string         `json:"group" gorm:"type:varchar(64);default:'default'"`
	AffCode           string         `json:"aff_code" gorm:"type:varchar(32);column:aff_code;uniqueIndex"`
	AffCount          int            `json:"aff_count" gorm:"type:int;default:0;column:aff_count"`
	AffQuota          int            `json:"aff_quota" gorm:"type:int;default:0;column:aff_quota"`           // 邀请剩余额度
	AffHistoryQuota   int            `json:"aff_history_quota" gorm:"type:int;default:0;column:aff_history"` // 邀请历史额度
	InviterId         int            `json:"inviter_id" gorm:"type:int;column:inviter_id;index"`
	DeletedAt         gorm.DeletedAt `gorm:"index"`
	LinuxDOId         string         `json:"linux_do_id" gorm:"column:linux_do_id;index"`
	Setting           string         `json:"setting" gorm:"type:text;column:setting"`
	Remark            string         `json:"remark,omitempty" gorm:"type:varchar(255)" validate:"max=255"`
	StripeCustomer    string         `json:"stripe_customer" gorm:"type:varchar(64);column:stripe_customer;index"`
	CreatedAt         int64          `json:"created_at" gorm:"autoCreateTime;column:created_at"`
	LastLoginAt       int64          `json:"last_login_at" gorm:"default:0;column:last_login_at"`
}

func (user *User) ToBaseUser() *UserBase {
	cache := &UserBase{
		Id:       user.Id,
		Group:    user.Group,
		Quota:    user.Quota,
		Status:   user.Status,
		Username: user.Username,
		Setting:  user.Setting,
		Email:    user.Email,
	}
	return cache
}

func (user *User) GetAccessToken() string {
	if user.AccessToken == nil {
		return ""
	}
	return *user.AccessToken
}

func (user *User) SetAccessToken(token string) {
	user.AccessToken = &token
}

func (user *User) GetSetting() dto.UserSetting {
	setting := dto.UserSetting{}
	if user.Setting != "" {
		err := json.Unmarshal([]byte(user.Setting), &setting)
		if err != nil {
			common.SysLog("failed to unmarshal setting: " + err.Error())
		}
	}
	return setting
}

func (user *User) SetSetting(setting dto.UserSetting) {
	settingBytes, err := json.Marshal(setting)
	if err != nil {
		common.SysLog("failed to marshal setting: " + err.Error())
		return
	}
	user.Setting = string(settingBytes)
}

// 根据用户角色生成默认的边栏配置
func generateDefaultSidebarConfigForRole(userRole int) string {
	defaultConfig := map[string]interface{}{}

	// 聊天区域 - 所有用户都可以访问
	defaultConfig["chat"] = map[string]interface{}{
		"enabled":    true,
		"playground": true,
		"chat":       true,
	}

	// 控制台区域 - 所有用户都可以访问
	defaultConfig["console"] = map[string]interface{}{
		"enabled":    true,
		"detail":     true,
		"token":      true,
		"log":        true,
		"midjourney": true,
		"task":       true,
	}

	// 个人中心区域 - 所有用户都可以访问
	defaultConfig["personal"] = map[string]interface{}{
		"enabled":  true,
		"topup":    true,
		"personal": true,
	}

	// 管理员区域 - 根据角色决定
	if userRole == common.RoleAdminUser {
		// 管理员可以访问管理员区域，但不能访问系统设置
		defaultConfig["admin"] = map[string]interface{}{
			"enabled":    true,
			"channel":    true,
			"models":     true,
			"redemption": true,
			"user":       true,
			"setting":    false, // 管理员不能访问系统设置
		}
	} else if userRole == common.RoleRootUser {
		// 超级管理员可以访问所有功能
		defaultConfig["admin"] = map[string]interface{}{
			"enabled":    true,
			"channel":    true,
			"models":     true,
			"redemption": true,
			"user":       true,
			"setting":    true,
		}
	}
	// 普通用户不包含admin区域

	// 转换为JSON字符串
	configBytes, err := json.Marshal(defaultConfig)
	if err != nil {
		common.SysLog("生成默认边栏配置失败: " + err.Error())
		return ""
	}

	return string(configBytes)
}

// CheckUserExistOrDeleted check if user exist or deleted, if not exist, return false, nil, if deleted or exist, return true, nil
func CheckUserExistOrDeleted(username string, email string) (bool, error) {
	var user User

	// err := DB.Unscoped().First(&user, "username = ? or email = ?", username, email).Error
	// check email if empty
	var err error
	if email == "" {
		err = DB.Unscoped().First(&user, "username = ? OR previous_username = ?", username, username).Error
	} else {
		err = DB.Unscoped().First(&user, "username = ? OR previous_username = ? OR email = ?", username, username, email).Error
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// not exist, return false, nil
			return false, nil
		}
		// other error, return false, err
		return false, err
	}
	// exist, return true, nil
	return true, nil
}

func GetMaxUserId() int {
	var user User
	DB.Unscoped().Last(&user)
	return user.Id
}

func GetAllUsers(pageInfo *common.PageInfo) (users []*User, total int64, err error) {
	// Start transaction
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// Get total count within transaction
	err = tx.Unscoped().Model(&User{}).Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated users within same transaction
	err = tx.Unscoped().Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Omit("password").Find(&users).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Commit transaction
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return users, total, nil
}

func SearchUsers(keyword string, group string, role *int, status *int, startIdx int, num int) ([]*User, int64, error) {
	return SearchUsersWithEmailVisibility(keyword, group, role, status, true, startIdx, num)
}

func SearchUsersWithEmailVisibility(keyword string, group string, role *int, status *int, includeEmail bool, startIdx int, num int) ([]*User, int64, error) {
	var users []*User
	var total int64
	var err error

	// 开始事务
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// 构建基础查询
	query := tx.Unscoped().Model(&User{})

	// 构建搜索条件
	likeCondition := "username LIKE ? OR display_name LIKE ?"
	likeArgs := []interface{}{"%" + keyword + "%", "%" + keyword + "%"}
	if includeEmail {
		likeCondition = "username LIKE ? OR email LIKE ? OR display_name LIKE ?"
		likeArgs = []interface{}{"%" + keyword + "%", "%" + keyword + "%", "%" + keyword + "%"}
	}

	// 尝试将关键字转换为整数ID
	keywordInt, err := strconv.Atoi(keyword)
	if err == nil {
		// 如果是数字，同时搜索ID和其他字段
		likeCondition = "id = ? OR " + likeCondition
		likeArgs = append([]interface{}{keywordInt}, likeArgs...)
	}

	query = query.Where("("+likeCondition+")", likeArgs...)
	if group != "" {
		query = query.Where(commonGroupCol+" = ?", group)
	}
	if role != nil {
		query = query.Where("role = ?", *role)
	}
	if status != nil {
		if *status == -1 {
			query = query.Where("deleted_at IS NOT NULL")
		} else {
			query = query.Where("deleted_at IS NULL").Where("status = ?", *status)
		}
	}

	// 获取总数
	err = query.Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 获取分页数据
	err = query.Omit("password").Order("id desc").Limit(num).Offset(startIdx).Find(&users).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 提交事务
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return users, total, nil
}

func GetUserById(id int, selectAll bool) (*User, error) {
	if id == 0 {
		return nil, errors.New("id 为空！")
	}
	user := User{Id: id}
	var err error = nil
	if selectAll {
		err = DB.First(&user, "id = ?", id).Error
	} else {
		err = DB.Omit("password").First(&user, "id = ?", id).Error
	}
	return &user, err
}

func GetUserIdByAffCode(affCode string) (int, error) {
	if affCode == "" {
		return 0, errors.New("affCode 为空！")
	}
	var user User
	err := DB.Select("id").First(&user, "aff_code = ?", affCode).Error
	return user.Id, err
}

func DeleteUserById(id int) (err error) {
	if id == 0 {
		return errors.New("id 为空！")
	}
	user := User{Id: id}
	return user.Delete()
}

func HardDeleteUserById(id int) error {
	if id == 0 {
		return errors.New("id 为空！")
	}
	user := User{Id: id}
	return user.HardDelete()
}

func inviteUser(inviterId int) (err error) {
	result := DB.Model(&User{}).Where("id = ?", inviterId).Updates(map[string]any{
		"aff_count":   gorm.Expr("aff_count + ?", 1),
		"aff_quota":   gorm.Expr("aff_quota + ?", common.QuotaForInviter),
		"aff_history": gorm.Expr("aff_history + ?", common.QuotaForInviter),
	})
	if result.Error == nil && result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}

func (user *User) TransferAffQuotaToQuota(quota int) error {
	if quota <= 0 || float64(quota) < common.QuotaPerUnit {
		return fmt.Errorf("转移额度最小为%s！", logger.LogQuota(int(common.QuotaPerUnit)))
	}
	if DB.Dialector.Name() == "sqlite" {
		balanceLedgerSQLiteMu.Lock()
		defer balanceLedgerSQLiteMu.Unlock()
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var locked User
		userQuery := tx.Where("id = ?", user.Id)
		if tx.Dialector.Name() != "sqlite" {
			userQuery = userQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := userQuery.First(&locked).Error; err != nil {
			return err
		}
		if locked.AffQuota < quota {
			return errors.New("邀请额度不足！")
		}
		before := int64(locked.Quota)
		after, err := checkedBalanceLedgerSum(before, int64(quota))
		if err != nil {
			return err
		}
		updates := balanceLedgerUserUpdates(locked, after, false)
		updates["aff_quota"] = locked.AffQuota - quota
		if err := tx.Model(&User{}).Where("id = ?", locked.Id).Updates(updates).Error; err != nil {
			return err
		}
		entry := BalanceLedger{
			UserID:         locked.Id,
			OperatorID:     locked.Id,
			Delta:          int64(quota),
			BalanceBefore:  before,
			BalanceAfter:   after,
			Reason:         "affiliate quota transfer to wallet",
			IdempotencyKey: fmt.Sprintf("aff-transfer:%d:%s", locked.Id, common.GetUUID()),
			SourceType:     "affiliate_quota_transfer",
			CreatedAt:      time.Now().UTC(),
		}
		if err := tx.Create(&entry).Error; err != nil {
			return err
		}
		user.AffQuota = locked.AffQuota - quota
		user.Quota = int(after)
		return nil
	})
	if err != nil {
		return err
	}
	return balanceLedgerCacheSync(user.Id)
}

func (user *User) Insert(inviterId int) error {
	var err error
	if user.Password != "" {
		user.Password, err = common.Password2Hash(user.Password)
		if err != nil {
			return err
		}
	}
	user.Quota = common.QuotaForNewUser
	//user.SetAccessToken(common.GetUUID())
	user.AffCode = common.GetRandomString(4)

	// 初始化用户设置，包括默认的边栏配置
	if user.Setting == "" {
		defaultSetting := dto.UserSetting{}
		// 这里暂时不设置SidebarModules，因为需要在用户创建后根据角色设置
		user.SetSetting(defaultSetting)
	}

	result := DB.Create(user)
	if result.Error != nil {
		return result.Error
	}

	// 用户创建成功后，根据角色初始化边栏配置
	// 需要重新获取用户以确保有正确的ID和Role
	var createdUser User
	if err := DB.Where("username = ?", user.Username).First(&createdUser).Error; err == nil {
		// 生成基于角色的默认边栏配置
		defaultSidebarConfig := generateDefaultSidebarConfigForRole(createdUser.Role)
		if defaultSidebarConfig != "" {
			currentSetting := createdUser.GetSetting()
			currentSetting.SidebarModules = defaultSidebarConfig
			createdUser.SetSetting(currentSetting)
			createdUser.Update(false)
			common.SysLog(fmt.Sprintf("为新用户 %s (角色: %d) 初始化边栏配置", createdUser.Username, createdUser.Role))
		}
	}

	if common.QuotaForNewUser > 0 {
		RecordLog(user.Id, LogTypeSystem, fmt.Sprintf("新用户注册赠送 %s", logger.LogQuota(common.QuotaForNewUser)))
	}
	if inviterId != 0 && operation_setting.IsPaymentComplianceConfirmed() {
		if common.QuotaForInvitee > 0 {
			_ = IncreaseUserQuota(user.Id, common.QuotaForInvitee, true)
			RecordLog(user.Id, LogTypeSystem, fmt.Sprintf("使用邀请码赠送 %s", logger.LogQuota(common.QuotaForInvitee)))
		}
		if common.QuotaForInviter > 0 {
			//_ = IncreaseUserQuota(inviterId, common.QuotaForInviter)
			RecordLog(inviterId, LogTypeSystem, fmt.Sprintf("邀请用户赠送 %s", logger.LogQuota(common.QuotaForInviter)))
			_ = inviteUser(inviterId)
		}
	}
	return nil
}

// CreateZTAPIUserWithEncodedPassword creates a ZTAPI account without
// invoking the legacy bcrypt password path.
func CreateZTAPIUserWithEncodedPassword(username string, encodedPassword string) (*User, error) {
	return CreateZTAPIUserWithEncodedPasswordAndEmail(username, encodedPassword, "")
}

func CreateZTAPIUserWithEncodedPasswordAndEmail(username string, encodedPassword string, email string) (*User, error) {
	user := &User{
		Username:    username,
		Password:    encodedPassword,
		Email:       email,
		DisplayName: username,
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Quota:       common.QuotaForNewUser,
		Group:       "default",
		AffCode:     common.GetRandomString(4),
		Setting:     "{}",
	}
	sensitiveDB := DB.Session(&gorm.Session{
		Logger: DB.Logger.LogMode(gormlogger.Silent),
	})
	if err := sensitiveDB.Create(user).Error; err != nil {
		return nil, err
	}
	return user, nil
}

// CreateZTAPIUserWithEncodedPasswordAndPendingEmail records an optional
// registration email without granting password-recovery authority. The
// address moves to User.Email only after the signed-in user verifies it.
func CreateZTAPIUserWithEncodedPasswordAndPendingEmail(username string, encodedPassword string, pendingEmail string, inviteCodes ...string) (*User, error) {
	if len(inviteCodes) > 1 {
		return nil, ErrZTAPIReferralInvalid
	}
	inviteCode := ""
	if len(inviteCodes) == 1 {
		inviteCode = inviteCodes[0]
	}
	if inviteCode != "" {
		if len(inviteCode) < 4 || len(inviteCode) > 32 {
			return nil, ErrZTAPIReferralInvalid
		}
		for _, c := range inviteCode {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
				return nil, ErrZTAPIReferralInvalid
			}
		}
	}
	user := &User{
		Username:    username,
		Password:    encodedPassword,
		DisplayName: username,
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Quota:       common.QuotaForNewUser,
		Group:       "default",
		AffCode:     common.GetRandomString(4),
	}
	setting := dto.UserSetting{PendingEmail: strings.TrimSpace(pendingEmail)}
	user.SetSetting(setting)
	sensitiveDB := DB.Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)})
	if inviteCode != "" {
		err := sensitiveDB.Transaction(func(tx *gorm.DB) error {
			var inviter User
			if err := tx.Select("id", "status").Where("aff_code = ?", inviteCode).First(&inviter).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrZTAPIReferralInvalid
				}
				return err
			}
			if inviter.Status != common.UserStatusEnabled {
				return ErrZTAPIReferralInvalid
			}
			if err := tx.Create(user).Error; err != nil {
				return err
			}
			return RecordZTAPIReferralBindingTx(tx, user.Id, inviter.Id, time.Now().UTC())
		})
		if err != nil {
			return nil, err
		}
		return user, nil
	}
	if err := sensitiveDB.Create(user).Error; err != nil {
		return nil, err
	}
	return user, nil
}

var ErrZTAPIEmailAlreadyBound = errors.New("ztapi email already bound")

func SetZTAPIPendingEmail(userID int, email string) error {
	if DB == nil || userID <= 0 {
		return errors.New("invalid user")
	}
	var user User
	if err := DB.First(&user, userID).Error; err != nil {
		return err
	}
	setting := user.GetSetting()
	setting.PendingEmail = strings.TrimSpace(email)
	user.SetSetting(setting)
	if err := DB.Model(&User{}).Where("id = ?", userID).Update("setting", user.Setting).Error; err != nil {
		return err
	}
	return invalidateUserCache(userID)
}

func ZTAPIEmailBelongsToAnotherUser(userID int, email string) (bool, error) {
	if DB == nil {
		return false, errors.New("database is not initialized")
	}
	var count int64
	err := DB.Unscoped().Model(&User{}).
		Where("email = ? AND id <> ?", strings.TrimSpace(email), userID).
		Count(&count).Error
	return count > 0, err
}

func BindZTAPIUserEmail(userID int, email string) error {
	if DB == nil || userID <= 0 {
		return errors.New("invalid user")
	}
	email = strings.TrimSpace(email)
	err := DB.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Unscoped().Model(&User{}).
			Where("email = ? AND id <> ?", email, userID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrZTAPIEmailAlreadyBound
		}
		var user User
		if err := tx.First(&user, userID).Error; err != nil {
			return err
		}
		setting := user.GetSetting()
		if !strings.EqualFold(strings.TrimSpace(setting.PendingEmail), email) {
			return errors.New("pending email does not match")
		}
		setting.PendingEmail = ""
		user.SetSetting(setting)
		return tx.Model(&User{}).Where("id = ?", userID).Updates(map[string]interface{}{
			"email": email, "setting": user.Setting,
		}).Error
	})
	if err != nil {
		return err
	}
	return invalidateUserCache(userID)
}

// CreateZTAPIManagedUserWithEncodedPassword creates an administrator-managed
// account without sending its Argon2id password through the legacy bcrypt path.
func CreateZTAPIManagedUserWithEncodedPassword(user *User) error {
	if user == nil {
		return errors.New("user is required")
	}
	if user.Role == 0 {
		user.Role = common.RoleCommonUser
	}
	user.Status = common.UserStatusEnabled
	user.Quota = common.QuotaForNewUser
	if user.Group == "" {
		user.Group = "default"
	}
	user.AffCode = common.GetRandomString(4)
	if user.Setting == "" {
		user.Setting = "{}"
	}
	defaultSidebarConfig := generateDefaultSidebarConfigForRole(user.Role)
	if defaultSidebarConfig != "" {
		setting := user.GetSetting()
		setting.SidebarModules = defaultSidebarConfig
		user.SetSetting(setting)
	}

	sensitiveDB := DB.Session(&gorm.Session{
		Logger: DB.Logger.LogMode(gormlogger.Silent),
	})
	if err := sensitiveDB.Create(user).Error; err != nil {
		return err
	}
	if common.QuotaForNewUser > 0 {
		RecordLog(user.Id, LogTypeSystem, fmt.Sprintf("新用户注册赠送 %s", logger.LogQuota(common.QuotaForNewUser)))
	}
	return nil
}

func GetZTAPIUserForLogin(username string) (*User, error) {
	return lookupUserSessionSnapshot(DB.Where("username = ?", username))
}

func lookupUserSessionSnapshot(query *gorm.DB) (*User, error) {
	var match User
	if err := query.Session(&gorm.Session{}).Select("id").First(&match).Error; err != nil {
		return nil, err
	}
	return loadUserSessionSnapshot(query, match.Id)
}

// InsertWithTx inserts a new user within an existing transaction.
// This is used for OAuth registration where user creation and binding need to be atomic.
// Post-creation tasks (sidebar config, logs, inviter rewards) are handled after the transaction commits.
func (user *User) InsertWithTx(tx *gorm.DB, inviterId int) error {
	var err error
	if user.Password != "" {
		user.Password, err = common.Password2Hash(user.Password)
		if err != nil {
			return err
		}
	}
	user.Quota = common.QuotaForNewUser
	user.AffCode = common.GetRandomString(4)

	// 初始化用户设置
	if user.Setting == "" {
		defaultSetting := dto.UserSetting{}
		user.SetSetting(defaultSetting)
	}

	result := tx.Create(user)
	if result.Error != nil {
		return result.Error
	}

	if inviterId > 0 && tx.Migrator().HasTable(&ZTAPIReferralCampaign{}) {
		if err := RecordZTAPIReferralBindingTx(tx, user.Id, inviterId, time.Now().UTC()); err != nil {
			return err
		}
	}
	return nil
}

// FinalizeOAuthUserCreation performs post-transaction tasks for OAuth user creation.
// This should be called after the transaction commits successfully.
func (user *User) FinalizeOAuthUserCreation(inviterId int) {
	// 用户创建成功后，根据角色初始化边栏配置
	var createdUser User
	if err := DB.Where("id = ?", user.Id).First(&createdUser).Error; err == nil {
		defaultSidebarConfig := generateDefaultSidebarConfigForRole(createdUser.Role)
		if defaultSidebarConfig != "" {
			currentSetting := createdUser.GetSetting()
			currentSetting.SidebarModules = defaultSidebarConfig
			createdUser.SetSetting(currentSetting)
			createdUser.Update(false)
			common.SysLog(fmt.Sprintf("为新用户 %s (角色: %d) 初始化边栏配置", createdUser.Username, createdUser.Role))
		}
	}

	if common.QuotaForNewUser > 0 {
		RecordLog(user.Id, LogTypeSystem, fmt.Sprintf("新用户注册赠送 %s", logger.LogQuota(common.QuotaForNewUser)))
	}
	if inviterId != 0 && operation_setting.IsPaymentComplianceConfirmed() {
		if common.QuotaForInvitee > 0 {
			_ = IncreaseUserQuota(user.Id, common.QuotaForInvitee, true)
			RecordLog(user.Id, LogTypeSystem, fmt.Sprintf("使用邀请码赠送 %s", logger.LogQuota(common.QuotaForInvitee)))
		}
		if common.QuotaForInviter > 0 {
			RecordLog(inviterId, LogTypeSystem, fmt.Sprintf("邀请用户赠送 %s", logger.LogQuota(common.QuotaForInviter)))
			_ = inviteUser(inviterId)
		}
	}
}

func (user *User) Update(updatePassword bool) error {
	if updatePassword {
		return errors.New("password updates require credential revocation")
	}
	// Callers may hold a snapshot from before a credential or status change.
	if err := DB.Model(&User{}).Where("id = ?", user.Id).
		Omit("password", "access_token", "status", "debt_suspended", "username", "previous_username", "username_changed_at").
		Updates(*user).Error; err != nil {
		return err
	}
	return invalidateUserCache(user.Id)
}

// UpdateWithEncodedPassword updates the self-service profile while preserving
// a password hash that was produced by the caller's authentication scheme.
func (user *User) UpdateWithEncodedPassword(encodedPassword string, previous *User) error {
	return user.updateEncodedPassword(previous, map[string]any{
		"display_name": user.DisplayName,
		"password":     encodedPassword,
	})
}

func (user *User) UpdateOnlyEncodedPassword(encodedPassword string, previous *User) error {
	return user.updateEncodedPassword(previous, map[string]any{"password": encodedPassword})
}

func (user *User) Edit(updatePassword bool) error {
	if updatePassword {
		return errors.New("password updates require credential revocation")
	}

	updates := map[string]interface{}{
		"username":     user.Username,
		"display_name": user.DisplayName,
		"group":        user.Group,
		"remark":       user.Remark,
	}
	if err := DB.Model(&User{}).Where("id = ?", user.Id).Updates(updates).Error; err != nil {
		return err
	}
	return invalidateUserCache(user.Id)
}

// EditWithEncodedPassword updates the administrator-editable profile while
// preserving a password hash that was produced by the caller's auth scheme.
func (user *User) EditWithEncodedPassword(encodedPassword string, previous *User) error {
	return user.updateEncodedPassword(previous, map[string]any{
		"username":     user.Username,
		"display_name": user.DisplayName,
		"group":        user.Group,
		"remark":       user.Remark,
		"password":     encodedPassword,
	})
}

func (user *User) updateEncodedPassword(previous *User, updates map[string]any) error {
	unlock := lockStaffRoleSQLite()
	defer unlock()
	err := DB.Transaction(func(tx *gorm.DB) error {
		current, err := LockUserSessionState(tx, user.Id)
		if err != nil {
			return err
		}
		if current.Password != previous.Password || current.SessionVersion != previous.SessionVersion ||
			current.Role != previous.Role {
			return ErrUserCredentialsChanged
		}
		return revokeUserCredentialsTx(tx, current, updates, time.Now())
	})
	if err == nil {
		invalidateUserCredentialCache(user.Id)
	}
	return err
}

func (user *User) ClearBinding(bindingType string) error {
	if user.Id == 0 {
		return errors.New("user id is empty")
	}

	bindingColumnMap := map[string]string{
		"email":    "email",
		"github":   "github_id",
		"discord":  "discord_id",
		"oidc":     "oidc_id",
		"wechat":   "wechat_id",
		"telegram": "telegram_id",
		"linuxdo":  "linux_do_id",
	}

	column, ok := bindingColumnMap[bindingType]
	if !ok {
		return errors.New("invalid binding type")
	}

	if err := DB.Model(&User{}).Where("id = ?", user.Id).Update(column, "").Error; err != nil {
		return err
	}

	if err := DB.Where("id = ?", user.Id).First(user).Error; err != nil {
		return err
	}

	return updateUserCache(*user)
}

func (user *User) Delete() error {
	if user.Id == 0 {
		return errors.New("id 为空！")
	}
	handled, err := deleteZTAPIUserWithReferralGuard(user.Id, false)
	if err != nil {
		return err
	}
	if !handled {
		if err := DB.Delete(user).Error; err != nil {
			return err
		}
	}

	// 清除缓存
	return invalidateUserCache(user.Id)
}

func (user *User) HardDelete() error {
	if user.Id == 0 {
		return errors.New("id 为空！")
	}
	handled, err := deleteZTAPIUserWithReferralGuard(user.Id, true)
	if err != nil {
		return err
	}
	if !handled {
		if err := DB.Unscoped().Delete(user).Error; err != nil {
			return err
		}
	}
	return invalidateUserCache(user.Id)
}

// ValidateAndFill check password & user status
func (user *User) ValidateAndFill() (err error) {
	// When querying with struct, GORM will only query with non-zero fields,
	// that means if your field's value is 0, '', false or other zero values,
	// it won't be used to build query conditions
	password := user.Password
	username := strings.TrimSpace(user.Username)
	if username == "" || password == "" {
		return ErrUserEmptyCredentials
	}
	// find by username or email
	current, err := lookupUserSessionSnapshot(DB.Where("username = ? OR email = ?", username, username))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrInvalidCredentials
		}
		return credentialStoreError{err}
	}
	*user = *current
	okay := common.ValidatePasswordAndHash(password, user.Password)
	if !okay || !user.CanAccessConsoleSelfService() {
		return ErrInvalidCredentials
	}
	return nil
}

func (user *User) FillUserById() error {
	if user.Id == 0 {
		return errors.New("id 为空！")
	}
	DB.Where(User{Id: user.Id}).First(user)
	return nil
}

func (user *User) FillUserByEmail() error {
	if user.Email == "" {
		return errors.New("email 为空！")
	}
	DB.Where(User{Email: user.Email}).First(user)
	return nil
}

func (user *User) FillUserByGitHubId() error {
	if user.GitHubId == "" {
		return errors.New("GitHub id 为空！")
	}
	DB.Where(User{GitHubId: user.GitHubId}).First(user)
	return nil
}

// UpdateGitHubId updates the user's GitHub ID (used for migration from login to numeric ID)
func (user *User) UpdateGitHubId(newGitHubId string) error {
	if user.Id == 0 {
		return errors.New("user id is empty")
	}
	return DB.Model(user).Update("github_id", newGitHubId).Error
}

func (user *User) FillUserByDiscordId() error {
	if user.DiscordId == "" {
		return errors.New("discord id 为空！")
	}
	DB.Where(User{DiscordId: user.DiscordId}).First(user)
	return nil
}

func (user *User) FillUserByOidcId() error {
	if user.OidcId == "" {
		return errors.New("oidc id 为空！")
	}
	DB.Where(User{OidcId: user.OidcId}).First(user)
	return nil
}

func (user *User) FillUserByWeChatId() error {
	if user.WeChatId == "" {
		return errors.New("WeChat id 为空！")
	}
	DB.Where(User{WeChatId: user.WeChatId}).First(user)
	return nil
}

func (user *User) FillUserByTelegramId() error {
	if user.TelegramId == "" {
		return errors.New("Telegram id 为空！")
	}
	err := DB.Where(User{TelegramId: user.TelegramId}).First(user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errors.New("该 Telegram 账户未绑定")
	}
	return nil
}

func IsEmailAlreadyTaken(email string) bool {
	return DB.Unscoped().Where("email = ?", email).Find(&User{}).RowsAffected == 1
}

func IsWeChatIdAlreadyTaken(wechatId string) bool {
	return DB.Unscoped().Where("wechat_id = ?", wechatId).Find(&User{}).RowsAffected == 1
}

func IsGitHubIdAlreadyTaken(githubId string) bool {
	return DB.Unscoped().Where("github_id = ?", githubId).Find(&User{}).RowsAffected == 1
}

func IsDiscordIdAlreadyTaken(discordId string) bool {
	return DB.Unscoped().Where("discord_id = ?", discordId).Find(&User{}).RowsAffected == 1
}

func IsOidcIdAlreadyTaken(oidcId string) bool {
	return DB.Where("oidc_id = ?", oidcId).Find(&User{}).RowsAffected == 1
}

func IsTelegramIdAlreadyTaken(telegramId string) bool {
	return DB.Unscoped().Where("telegram_id = ?", telegramId).Find(&User{}).RowsAffected == 1
}

func GetZTAPIUserByEmail(email string) (*User, error) {
	var user User
	err := DB.Where("email = ?", email).First(&user).Error
	return &user, err
}

func ResetZTAPIUserPasswordByEmail(email string, encodedPassword string, now time.Time) error {
	if email == "" || encodedPassword == "" {
		return errors.New("email or password is empty")
	}
	unlock := lockStaffRoleSQLite()
	defer unlock()
	var user User
	err := DB.Transaction(func(tx *gorm.DB) error {
		query := tx.Select("id").Where("email = ?", email)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&user).Error; err != nil {
			return err
		}
		return revokeUserCredentialsTx(tx, &user, map[string]any{"password": encodedPassword}, now)
	})
	if err == nil {
		invalidateUserCredentialCache(user.Id)
	}
	return err
}

func IsAdmin(userId int) bool {
	if userId == 0 {
		return false
	}
	var user User
	err := DB.Where("id = ?", userId).Select("role").Find(&user).Error
	if err != nil {
		common.SysLog("no such user " + err.Error())
		return false
	}
	return user.Role == common.RoleAdminUser || user.Role == common.RoleRootUser
}

//// IsUserEnabled checks user status from Redis first, falls back to DB if needed
//func IsUserEnabled(id int, fromDB bool) (status bool, err error) {
//	defer func() {
//		// Update Redis cache asynchronously on successful DB read
//		if shouldUpdateRedis(fromDB, err) {
//			gopool.Go(func() {
//				if err := updateUserStatusCache(id, status); err != nil {
//					common.SysError("failed to update user status cache: " + err.Error())
//				}
//			})
//		}
//	}()
//	if !fromDB && common.RedisEnabled {
//		// Try Redis first
//		status, err := getUserStatusCache(id)
//		if err == nil {
//			return status == common.UserStatusEnabled, nil
//		}
//		// Don't return error - fall through to DB
//	}
//	fromDB = true
//	var user User
//	err = DB.Where("id = ?", id).Select("status").Find(&user).Error
//	if err != nil {
//		return false, err
//	}
//
//	return user.Status == common.UserStatusEnabled, nil
//}

func ValidateAccessToken(token string) (*User, error) {
	if token == "" {
		return nil, nil
	}
	token = strings.Replace(token, "Bearer ", "", 1)
	user, err := lookupUserSessionSnapshot(silentCredentialDB(DB).Where("access_token = ?", token))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, credentialStoreError{err}
	}
	return user, nil
}

// GetUserQuota gets quota from Redis first, falls back to DB if needed
func GetUserQuota(id int, fromDB bool) (quota int, err error) {
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := updateUserQuotaCache(id, quota); err != nil {
					common.SysLog("failed to update user quota cache: " + err.Error())
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		quota, err := getUserQuotaCache(id)
		if err == nil {
			return quota, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	err = DB.Model(&User{}).Where("id = ?", id).Select("quota").Find(&quota).Error
	if err != nil {
		return 0, err
	}

	return quota, nil
}

func GetUserUsedQuota(id int) (quota int, err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Select("used_quota").Find(&quota).Error
	return quota, err
}

func GetUserEmail(id int) (email string, err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Select("email").Find(&email).Error
	return email, err
}

// GetUserGroup gets group from Redis first, falls back to DB if needed
func GetUserGroup(id int, fromDB bool) (group string, err error) {
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := updateUserGroupCache(id, group); err != nil {
					common.SysLog("failed to update user group cache: " + err.Error())
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		group, err := getUserGroupCache(id)
		if err == nil {
			return group, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	err = DB.Model(&User{}).Where("id = ?", id).Select(commonGroupCol).Find(&group).Error
	if err != nil {
		return "", err
	}

	return group, nil
}

// GetUserSetting gets setting from Redis first, falls back to DB if needed
func GetUserSetting(id int, fromDB bool) (settingMap dto.UserSetting, err error) {
	var setting string
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := updateUserSettingCache(id, setting); err != nil {
					common.SysLog("failed to update user setting cache: " + err.Error())
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		setting, err := getUserSettingCache(id)
		if err == nil {
			return setting, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	// can be nil setting
	var safeSetting sql.NullString
	err = DB.Model(&User{}).Where("id = ?", id).Select("setting").Find(&safeSetting).Error
	if err != nil {
		return settingMap, err
	}
	if safeSetting.Valid {
		setting = safeSetting.String
	} else {
		setting = ""
	}
	userBase := &UserBase{
		Setting: setting,
	}
	return userBase.GetSetting(), nil
}

func IncreaseUserQuota(id int, quota int, db bool) (err error) {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	gopool.Go(func() {
		err := cacheIncrUserQuota(id, int64(quota))
		if err != nil {
			common.SysLog("failed to increase user quota: " + err.Error())
		}
	})
	if !db && common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUserQuota, id, quota)
		return nil
	}
	return increaseUserQuota(id, quota)
}

func increaseUserQuota(id int, quota int) (err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Update("quota", gorm.Expr("quota + ?", quota)).Error
	if err != nil {
		return err
	}
	return err
}

func DecreaseUserQuota(id int, quota int, _ bool) (err error) {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	if err := decreaseUserQuota(id, quota); err != nil {
		return err
	}
	gopool.Go(func() {
		err := cacheDecrUserQuota(id, int64(quota))
		if err != nil {
			common.SysLog("failed to decrease user quota: " + err.Error())
		}
	})
	return nil
}

func decreaseUserQuota(id int, quota int) (err error) {
	result := DB.Model(&User{}).
		Where("id = ? AND quota >= ?", id, quota).
		Update("quota", gorm.Expr("quota - ?", quota))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrInsufficientUserQuota
	}
	return nil
}

func DeltaUpdateUserQuota(id int, delta int) (err error) {
	if delta == 0 {
		return nil
	}
	if delta > 0 {
		return IncreaseUserQuota(id, delta, false)
	} else {
		return DecreaseUserQuota(id, -delta, false)
	}
}

//func GetRootUserEmail() (email string) {
//	DB.Model(&User{}).Where("role = ?", common.RoleRootUser).Select("email").Find(&email)
//	return email
//}

func GetRootUser() (user *User) {
	DB.Where("role = ?", common.RoleRootUser).First(&user)
	return user
}

func UpdateUserLastLoginAt(id int) {
	if err := DB.Model(&User{}).Where("id = ?", id).Update("last_login_at", common.GetTimestamp()).Error; err != nil {
		common.SysLog("failed to update user last_login_at: " + err.Error())
	}
}

func UpdateUserUsedQuotaAndRequestCount(id int, quota int) {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUsedQuota, id, quota)
		addNewRecord(BatchUpdateTypeRequestCount, id, 1)
		return
	}
	updateUserUsedQuotaAndRequestCount(id, quota, 1)
}

func updateUserUsedQuotaAndRequestCount(id int, quota int, count int) {
	err := DB.Model(&User{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"request_count": gorm.Expr("request_count + ?", count),
		},
	).Error
	if err != nil {
		common.SysLog("failed to update user used quota and request count: " + err.Error())
		return
	}

	//// 更新缓存
	//if err := invalidateUserCache(id); err != nil {
	//	common.SysError("failed to invalidate user cache: " + err.Error())
	//}
}

func updateUserQuotaUsedQuotaAndRequestCount(id int, quota int, usedQuota int, requestCount int) {
	if quota == 0 && usedQuota == 0 && requestCount == 0 {
		return
	}

	err := DB.Model(&User{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"quota":         gorm.Expr("quota + ?", quota),
			"used_quota":    gorm.Expr("used_quota + ?", usedQuota),
			"request_count": gorm.Expr("request_count + ?", requestCount),
		},
	).Error
	if err != nil {
		common.SysLog("failed to batch update user quota, used quota and request count: " + err.Error())
	}
}

func updateUserUsedQuota(id int, quota int) {
	err := DB.Model(&User{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"used_quota": gorm.Expr("used_quota + ?", quota),
		},
	).Error
	if err != nil {
		common.SysLog("failed to update user used quota: " + err.Error())
	}
}

func updateUserRequestCount(id int, count int) {
	err := DB.Model(&User{}).Where("id = ?", id).Update("request_count", gorm.Expr("request_count + ?", count)).Error
	if err != nil {
		common.SysLog("failed to update user request count: " + err.Error())
	}
}

// GetUsernameById gets username from Redis first, falls back to DB if needed
func GetUsernameById(id int, fromDB bool) (username string, err error) {
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := updateUserNameCache(id, username); err != nil {
					common.SysLog("failed to update user name cache: " + err.Error())
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		username, err := getUserNameCache(id)
		if err == nil {
			return username, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	err = DB.Model(&User{}).Where("id = ?", id).Select("username").Find(&username).Error
	if err != nil {
		return "", err
	}

	return username, nil
}

func IsLinuxDOIdAlreadyTaken(linuxDOId string) bool {
	var user User
	err := DB.Unscoped().Where("linux_do_id = ?", linuxDOId).First(&user).Error
	return !errors.Is(err, gorm.ErrRecordNotFound)
}

func (user *User) FillUserByLinuxDOId() error {
	if user.LinuxDOId == "" {
		return errors.New("linux do id is empty")
	}
	err := DB.Where("linux_do_id = ?", user.LinuxDOId).First(user).Error
	return err
}

func RootUserExists() bool {
	var user User
	err := DB.Where("role = ?", common.RoleRootUser).First(&user).Error
	if err != nil {
		return false
	}
	return true
}
