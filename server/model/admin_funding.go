package model

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// FundingClass is an administrative attribution, not a payment or tax record.
type FundingClass string

const (
	FundingOfflinePaid  FundingClass = "offline_paid"
	FundingFreeGrant    FundingClass = "free_grant"
	FundingInternalTest FundingClass = "internal_test"
	FundingUnclassified FundingClass = "unclassified"
)

var (
	ErrAdminFundingClass        = errors.New("invalid funding class")
	ErrAdminFundingInternalOnly = errors.New("internal users must use internal_test funding")
	ErrAdminFundingReason       = errors.New("funding tag change requires a reason of at most 512 bytes")
)

func (f FundingClass) Valid() bool {
	switch f {
	case FundingOfflinePaid, FundingFreeGrant, FundingInternalTest, FundingUnclassified:
		return true
	}
	return false
}

// Only explicitly set tags live here. Inferred tags never overwrite a choice.
type AdminFundingTag struct {
	UserID     int          `json:"user_id" gorm:"primaryKey;autoIncrement:false"`
	FundingTag FundingClass `json:"funding_tag" gorm:"type:varchar(16);not null"`
	UpdatedAt  time.Time    `json:"updated_at" gorm:"not null"`
}

type AdminFundingTagAudit struct {
	ID                 int          `json:"id"`
	UserID             int          `json:"user_id" gorm:"not null;index"`
	OperatorID         int          `json:"operator_id" gorm:"not null"`
	PreviousFundingTag FundingClass `json:"previous_funding_tag" gorm:"type:varchar(16);not null"`
	FundingTag         FundingClass `json:"funding_tag" gorm:"type:varchar(16);not null"`
	Reason             string       `json:"reason" gorm:"type:text;not null"`
	CreatedAt          time.Time    `json:"created_at" gorm:"not null"`
}

type AdminAdjustmentFunding struct {
	LedgerID              int          `json:"ledger_id" gorm:"primaryKey;autoIncrement:false"`
	FundingClass          FundingClass `json:"funding_class" gorm:"type:varchar(16);not null"`
	RequestedFundingClass FundingClass `json:"-" gorm:"type:varchar(16);not null"`
}

func MigrateAdminFunding(db *gorm.DB) error {
	return db.AutoMigrate(&AdminFundingTag{}, &AdminFundingTagAudit{}, &AdminAdjustmentFunding{})
}

func LegacyAdminOfflineFunding(userID int, username string) (microU int64, found bool) {
	for _, seed := range adminOfflineFundingAccounts() {
		if seed.UserID == userID && seed.Username == username {
			return seed.NetMicroU, true
		}
	}
	return 0, false
}

// VerifiedLegacyAdminOfflineLedgerIDs returns only reviewed IDs, and only when
// the supplied ledger contains the complete, correctly linked signed net.
func VerifiedLegacyAdminOfflineLedgerIDs(userID int, username string, entries []BalanceLedger) ([]int, error) {
	for _, seed := range adminOfflineFundingAccounts() {
		if seed.UserID != userID || seed.Username != username {
			continue
		}
		seen := make(map[int]bool, len(seed.LedgerIDs))
		for _, id := range seed.LedgerIDs {
			seen[id] = false
		}
		var netQuota int64
		for _, entry := range entries {
			duplicate, reviewed := seen[entry.ID]
			if !reviewed {
				continue
			}
			if duplicate || entry.UserID != userID || entry.SourceType != BalanceLedgerSourceAdmin || entry.Delta == 0 || entry.Delta < -maxBalanceLedgerQuota || entry.Delta > maxBalanceLedgerQuota {
				return nil, fmt.Errorf("invalid legacy offline funding ledger %d for user %d", entry.ID, userID)
			}
			seen[entry.ID] = true
			netQuota += entry.Delta
		}
		for _, id := range seed.LedgerIDs {
			if !seen[id] {
				return nil, fmt.Errorf("missing legacy offline funding ledger %d for user %d", id, userID)
			}
		}
		// The reviewed corpus used 500,000 quota per U, exactly two micro-U per quota.
		if netQuota*2 != seed.NetMicroU {
			return nil, fmt.Errorf("legacy offline funding amount mismatch for user %d", userID)
		}
		return append([]int(nil), seed.LedgerIDs...), nil
	}
	return nil, nil
}

var internalFundingUsernamePrefixes = [...]string{
	"qa", "rc", "macqa", "e2e", "usdte2e", "agy", "p1_", "p5_", "s1_", "v9_",
	"emb_", "es_", "d2real", "uiflow", "journey_peer_", "gq_", "ztapi-diag-", "ztprobe",
}

const adminFundingAcceptanceMarker = "accept"

func IsAdminFundingAcceptanceLedger(entry BalanceLedger) bool {
	return entry.SourceType == BalanceLedgerSourceAdmin && entry.Reason == adminFundingAcceptanceMarker
}

// acceptanceMarker is the exact stored reason of an admin ledger row, not a
// user remark or the derived test_marker field of an operating export.
func ResolveAdminFundingTag(userID int, username, acceptanceMarker string, role int, override FundingClass) FundingClass {
	if role >= common.RoleAdminUser {
		return FundingInternalTest
	}
	if userID == 107 && override.Valid() {
		return override
	}
	if userID == 107 || acceptanceMarker == adminFundingAcceptanceMarker || hasInternalFundingPrefix(username) {
		return FundingInternalTest
	}
	for _, seed := range adminInternalFundingAccounts() {
		if seed.UserID == userID && seed.Username == username {
			return FundingInternalTest
		}
	}
	if override.Valid() {
		return override
	}
	if _, found := LegacyAdminOfflineFunding(userID, username); found {
		return FundingOfflinePaid
	}
	return FundingUnclassified
}

func hasInternalFundingPrefix(username string) bool {
	// Prefixes are ASCII; non-ASCII lookalikes must not be folded into them.
	for _, prefix := range internalFundingUsernamePrefixes {
		if len(username) < len(prefix) {
			continue
		}
		candidate := username[:len(prefix)]
		ascii := true
		for i := 0; i < len(candidate); i++ {
			ascii = ascii && candidate[i] < 128
		}
		if ascii && strings.EqualFold(candidate, prefix) {
			return true
		}
	}
	return false
}

// Exact identifiers and markers must not inherit MySQL's insensitive collation.
func exactAdminFundingText(db *gorm.DB, column string) string {
	switch db.Dialector.Name() {
	case "mysql":
		return "BINARY " + column
	case "postgres":
		return column + ` COLLATE "C"`
	default:
		return column + " COLLATE BINARY"
	}
}

func adminFundingAcceptancePredicate(db *gorm.DB) string {
	return exactAdminFundingText(db, "source_type") + " = ? AND " + exactAdminFundingText(db, "reason") + " = ?"
}

func loadExactAdminAcceptanceMarker(tx *gorm.DB, userID int) (string, error) {
	var entry BalanceLedger
	err := tx.Select("id").Where("user_id = ?", userID).
		Where(adminFundingAcceptancePredicate(tx), BalanceLedgerSourceAdmin, adminFundingAcceptanceMarker).Take(&entry).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	return adminFundingAcceptanceMarker, err
}

// AdminFundingTagProjection returns the admin-only scope and the matching CASE
// expression. Using the same expression for count and projection keeps filters
// correct before pagination, including rows that have not been tagged.
func AdminFundingTagProjection(query *gorm.DB) (*gorm.DB, string, []any) {
	seeds := adminOfflineFundingAccounts()
	internal := adminInternalFundingAccounts()
	if len(seeds)+len(internal) != 0 {
		// GORM's rendered SQL can include private bind values on errors or in debug mode.
		query = query.Session(&gorm.Session{Logger: logger.Discard})
	}
	query = query.Joins("LEFT JOIN admin_funding_tags AS aft ON aft.user_id = users.id")
	validOverride := exactAdminFundingText(query, "aft.funding_tag") + " IN (?,?,?,?)"
	overrides := []any{FundingOfflinePaid, FundingFreeGrant, FundingInternalTest, FundingUnclassified}
	expr := "CASE WHEN users.role >= ? THEN ? WHEN users.id = 107 AND " + validOverride + " THEN aft.funding_tag" +
		" WHEN users.id = 107 OR EXISTS (SELECT 1 FROM balance_ledgers WHERE user_id = users.id AND " + adminFundingAcceptancePredicate(query) + ") OR ("
	args := append([]any{common.RoleAdminUser, FundingInternalTest}, overrides...)
	args = append(args, BalanceLedgerSourceAdmin, adminFundingAcceptanceMarker)
	for i, prefix := range internalFundingUsernamePrefixes {
		if i != 0 {
			expr += " OR "
		}
		// Applying the exact collation before LOWER keeps the PostgreSQL fold ASCII-only.
		candidate := "SUBSTR(users.username, 1, ?)"
		switch query.Dialector.Name() {
		case "postgres":
			candidate = exactAdminFundingText(query, candidate)
		case "mysql":
			candidate = "CONVERT(" + candidate + " USING ascii)"
		}
		expr += exactAdminFundingText(query, "LOWER("+candidate+")") + " = ?"
		args = append(args, len(prefix), prefix)
	}
	expr += ") THEN ?"
	args = append(args, FundingInternalTest)
	for _, seed := range internal {
		expr += " WHEN users.id = ? AND " + exactAdminFundingText(query, "COALESCE(NULLIF(users.previous_username, ''), users.username)") + " = ? THEN ?"
		args = append(args, seed.UserID, seed.Username, FundingInternalTest)
	}
	expr += " WHEN " + validOverride + " THEN aft.funding_tag"
	args = append(args, overrides...)
	for _, seed := range seeds {
		expr += " WHEN users.id = ? AND " + exactAdminFundingText(query, "COALESCE(NULLIF(users.previous_username, ''), users.username)") + " = ? THEN ?"
		args = append(args, seed.UserID, seed.Username, FundingOfflinePaid)
	}
	return query, expr + " ELSE ? END", append(args, FundingUnclassified)
}

func loadAdminFundingTag(tx *gorm.DB, userID int) (FundingClass, error) {
	var tag AdminFundingTag
	err := tx.Take(&tag, "user_id = ?", userID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	return tag.FundingTag, err
}

// Lock both people in the same order for tag writes and balance adjustments.
// A named route permission alone cannot protect against stale or replaced roles.
func lockAdminFundingTarget(tx *gorm.DB, userID, operatorID, operatorRole int) (User, error) {
	if userID <= 0 || operatorID <= 0 || !common.HasAdminPermission(operatorRole, common.PermissionBalanceWrite) {
		return User{}, ErrAdminUserForbidden
	}
	var users []User
	query := tx.Select("id", "username", "role", "status", "quota", "debt_suspended").Where("id IN ?", []int{userID, operatorID}).Order("id")
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.Find(&users).Error; err != nil {
		return User{}, err
	}
	var user, operator User
	for _, candidate := range users {
		if candidate.Id == userID {
			user = candidate
		}
		if candidate.Id == operatorID {
			operator = candidate
		}
	}
	if operator.Id == 0 || operator.Role != operatorRole || operator.Status != common.UserStatusEnabled {
		return User{}, ErrAdminUserForbidden
	}
	if user.Id == 0 {
		return User{}, gorm.ErrRecordNotFound
	}
	if !common.IsValidateRole(user.Role) || (operatorRole != common.RoleRootUser && user.Role != common.RoleCommonUser) {
		return User{}, ErrAdminUserForbidden
	}
	return user, nil
}

func SetAdminUserFundingTag(userID, operatorID, operatorRole int, tag FundingClass, reason string) (FundingClass, error) {
	if !tag.Valid() {
		return "", ErrAdminFundingClass
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 512 {
		return "", ErrAdminFundingReason
	}
	if DB.Dialector.Name() == "sqlite" {
		balanceLedgerSQLiteMu.Lock()
		defer balanceLedgerSQLiteMu.Unlock()
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		user, err := lockAdminFundingTarget(tx, userID, operatorID, operatorRole)
		if err != nil {
			return err
		}
		marker, err := loadExactAdminAcceptanceMarker(tx, userID)
		if err != nil {
			return err
		}
		if ResolveAdminFundingTag(userID, user.FundingIdentityUsername(), marker, user.Role, tag) != tag {
			return ErrAdminFundingInternalOnly
		}
		current, err := loadAdminFundingTag(tx, userID)
		if err != nil || current == tag {
			return err
		}
		previous := ResolveAdminFundingTag(userID, user.FundingIdentityUsername(), marker, user.Role, current)
		now := time.Now().UTC()
		record := AdminFundingTag{UserID: userID, FundingTag: tag, UpdatedAt: now}
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "user_id"}}, DoUpdates: clause.AssignmentColumns([]string{"funding_tag", "updated_at"}),
		}).Create(&record).Error; err != nil {
			return err
		}
		return tx.Create(&AdminFundingTagAudit{
			UserID: userID, OperatorID: operatorID, PreviousFundingTag: previous, FundingTag: tag, Reason: reason, CreatedAt: now,
		}).Error
	})
	if err != nil {
		return "", err
	}
	return tag, nil
}

func getAdjustmentFunding(tx *gorm.DB, ledgerID int) (AdminAdjustmentFunding, error) {
	var funding AdminAdjustmentFunding
	err := tx.Take(&funding, "ledger_id = ?", ledgerID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return AdminAdjustmentFunding{FundingClass: FundingUnclassified}, nil
	}
	if err == nil && !funding.FundingClass.Valid() {
		return AdminAdjustmentFunding{}, ErrAdminFundingClass
	}
	return funding, err
}

func loadAdminAdjustmentReplay(tx *gorm.DB, entry *BalanceLedger, adjustment BalanceAdjustment) error {
	if !balanceLedgerRequestMatches(*entry, adjustment) {
		return ErrBalanceLedgerIdempotencyConflict
	}
	if adjustment.adminOperatorRole == 0 {
		return nil
	}
	funding, err := getAdjustmentFunding(tx, entry.ID)
	if err != nil {
		return err
	}
	if funding.RequestedFundingClass != adjustment.FundingClass {
		return ErrBalanceLedgerIdempotencyConflict
	}
	entry.FundingClass = funding.FundingClass
	return nil
}

func adjustmentFundingClass(tx *gorm.DB, user User, reason string, requested FundingClass) (FundingClass, error) {
	marker, err := loadExactAdminAcceptanceMarker(tx, user.Id)
	if err != nil {
		return "", err
	}
	var identityOverride FundingClass
	if user.Id == 107 {
		identityOverride, err = loadAdminFundingTag(tx, user.Id)
		if err != nil {
			return "", err
		}
	}
	if reason == adminFundingAcceptanceMarker || ResolveAdminFundingTag(user.Id, user.FundingIdentityUsername(), marker, user.Role, identityOverride) == FundingInternalTest {
		if requested != "" && requested != FundingInternalTest {
			return "", ErrAdminFundingInternalOnly
		}
		return FundingInternalTest, nil
	}
	if requested == "" {
		return FundingUnclassified, nil
	}
	return requested, nil
}

// LoadAdminAdjustmentFunding decorates admin-only ledger responses. Missing
// metadata means unclassified; it is never inferred from a current user tag.
func LoadAdminAdjustmentFunding(entries []BalanceLedger) error {
	var ids []int
	for _, entry := range entries {
		if entry.SourceType == BalanceLedgerSourceAdmin {
			ids = append(ids, entry.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var metadata []AdminAdjustmentFunding
	if err := DB.Where("ledger_id IN ?", ids).Find(&metadata).Error; err != nil {
		return err
	}
	byID := make(map[int]FundingClass, len(metadata))
	for _, row := range metadata {
		if !row.FundingClass.Valid() {
			return ErrAdminFundingClass
		}
		byID[row.LedgerID] = row.FundingClass
	}
	for i := range entries {
		if entries[i].SourceType == BalanceLedgerSourceAdmin {
			entries[i].FundingClass = FundingUnclassified
			if class, ok := byID[entries[i].ID]; ok {
				entries[i].FundingClass = class
			}
		}
	}
	return nil
}
