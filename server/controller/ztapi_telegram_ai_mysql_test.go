//go:build s90offline

package controller

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestS90IsolatedMySQL(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("S90_ISOLATED_MYSQL_PORT"))
	if err != nil || port < 1024 || port > 65535 {
		t.Fatal("isolated loopback port required")
	}
	open := func() *gorm.DB {
		db, err := gorm.Open(mysql.Open(fmt.Sprintf("root@tcp(127.0.0.1:%d)/s90_hermetic_0102?charset=utf8mb4&parseTime=true&timeout=3s", port)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		if err != nil {
			t.Fatal(err)
		}
		pool, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pool.Close() })
		return db
	}
	db := open()
	var version, name, mode string
	var n int
	if e := db.Raw("SELECT VERSION(), DATABASE(), @@sql_mode, (SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE())").Row().Scan(&version, &name, &mode, &n); e != nil || !strings.HasPrefix(version, "8.4.") || name != "s90_hermetic_0102" || n != 0 || !strings.Contains(mode, "STRICT_") {
		t.Fatal("empty strict MySQL 8.4 fixture required", e)
	}
	if err := db.AutoMigrate(&model.User{}, &model.Token{}, &model.ZTAPIClientTrial{}); err != nil {
		t.Fatal(err)
	}
	// This fixture verifies direct database state across separate connections.
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedis })
	old := model.DB
	model.DB = db
	defer func() { model.DB = old }()
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "1")
	t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "true")
	u := model.User{Username: "s90-fixture", AffCode: "s90-fixture", Group: "default", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Quota: 1234}
	if e := db.Create(&u).Error; e != nil {
		t.Fatal(e)
	}
	k := model.Token{UserId: u.Id, KeyHash: strings.Repeat("a", 64), KeyCiphertext: "opaque-synthetic", KeyPrefix: "fake", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 1234, Group: "default"}
	if e := db.Create(&k).Error; e != nil {
		t.Fatal(e)
	}
	req := b.ActionRequest{Action: b.AI, ID: "tg-ai:v1:", AI: &b.AIMain{UserID: u.Id, TokenID: k.Id, Hash: k.KeyHash, Input: b.AIInput{Op: "status"}}}
	check := func(want string) {
		t.Helper()
		got := runTelegramAI(context.Background(), req, nil)
		if got.State != want || (want == "ok" && (got.AI == nil || got.AI.Balance != 1234)) {
			t.Fatalf("status=%s want=%s", got.State, want)
		}
	}
	check("ok")
	other := open()
	for _, step := range []struct {
		column string
		value  any
		want   string
	}{
		{"allow_ips", "192.0.2.1", "unavailable"}, {"allow_ips", nil, "ok"}, {"key_hash", strings.Repeat("4", 64), "unavailable"},
	} {
		result := other.Model(&model.Token{}).Where("id=? AND user_id=?", k.Id, u.Id).Update(step.column, step.value)
		if result.Error != nil || result.RowsAffected != 1 {
			t.Fatal("fixture mutation failed", result.Error)
		}
		check(step.want)
	}
	ctx := context.Background()
	gen := strings.Repeat("b", 64)
	actor, e := model.OpenTelegramWallet(ctx, &u, gen, []string{"zt-example"})
	require.NoError(t, e)
	req.AI = &b.AIMain{UserID: u.Id, TokenID: actor.Id, Hash: actor.KeyHash, Input: b.AIInput{Op: "status", Generation: gen}}
	check("ok")
	require.Empty(t, actor.KeyCiphertext)
	_, e = model.ValidateUserToken(actor.KeyHash)
	require.Error(t, e)
	_, e = model.GetTokenByIds(actor.Id, u.Id)
	require.Error(t, e)
	list, e := model.GetAllUserTokens(u.Id, 0, 20)
	require.NoError(t, e)
	require.Len(t, list, 1)
	require.Equal(t, k.Id, list[0].Id)
	require.NoError(t, other.Model(&model.User{}).Where("id=?", u.Id).Update("group", "changed").Error)
	check("unavailable")
	require.NoError(t, other.Model(&model.User{}).Where("id=?", u.Id).Update("group", "default").Error)
	check("ok")
	require.Error(t, model.CloseTelegramWallet(ctx, u.Id, actor.Id, strings.Repeat("a", 64)))
	check("ok")
	req.AI.Input.Op = "wallet_close"
	for i := 0; i < 2; i++ {
		require.Equal(t, "ok", runTelegramAI(ctx, req, nil).State)
	}
	req.AI.Input.Op = "status"
	check("unavailable")
	var persisted model.Token
	require.NoError(t, other.First(&persisted, actor.Id).Error)
	require.Equal(t, common.TokenStatusDisabled, persisted.Status)
	require.Zero(t, persisted.UsedQuota)
	t.Log("R2: private accounting identity, public bearer denied, scope change denied, wrong grant refused, disable acknowledged twice, second connection observes disabled")
	t.Logf("strict MySQL %s: independent connection IP restriction and hash rotation rejected", version)
}
