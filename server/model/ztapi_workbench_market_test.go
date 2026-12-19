package model

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestZTAPIWorkbenchMarketUsesActivePublicationIdentitiesWithoutQuotingNewPolicies(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	raw, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })
	raw.SetMaxOpenConns(1)
	require.NoError(t, db.Exec(`CREATE TABLE ztapi_model_configs (
		id INTEGER PRIMARY KEY, source_model TEXT, protocol TEXT, provider_family TEXT,
		publication_snapshot_id INTEGER, version INTEGER, published BOOLEAN)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE ztapi_model_publication_snapshots (
		id INTEGER PRIMARY KEY, model_config_id INTEGER, model_version INTEGER, public_name TEXT,
		source_model TEXT, protocol TEXT, provider_family TEXT, allowed_channel_ids TEXT, price_policy TEXT,
		enabled_groups TEXT, image_protocol_contract_json TEXT)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO ztapi_model_configs VALUES
		(1,'new-claude','anthropic','claude',10,3,true),
		(2,'draft','anthropic','claude',11,3,false),
		(3,'stale','anthropic','claude',12,4,true),
		(4,'disabled','anthropic','claude',13,3,true),
		(5,'mismatched','anthropic','claude',14,3,true)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO ztapi_model_publication_snapshots VALUES
		(10,1,3,'zt-new-claude','new-claude','anthropic','claude','[7]','xcloud_token_quota_guard_v1','["default"]',''),
		(11,2,3,'zt-draft','draft','anthropic','claude','[7]','future_policy','["default"]',''),
		(12,3,3,'zt-stale','stale','anthropic','claude','[7]','future_policy','["default"]',''),
		(13,4,3,'zt-disabled','disabled','anthropic','claude','[]','future_policy','["default"]',''),
		(14,5,3,'zt-mismatched','mismatched','responses','claude','[7]','future_policy','["default"]','')`).Error)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}, &ZTAPIHealthState{}, &ZTAPIHealthEvent{}))
	require.NoError(t, db.Create(&Channel{Id: 7, Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeAnthropic,
		ZTAPIManaged: true, ZTAPIKeyCiphertext: "fixture-ciphertext"}).Error)
	require.NoError(t, db.Create(&Ability{ChannelId: 7, Group: "default", Model: "new-claude", Enabled: true}).Error)
	want := []ZTAPIWorkbenchMarketItem{
		{ModelName: "zt-disabled", Modality: ZTAPIModalityText, Signal: "unavailable"},
		{ModelName: "zt-new-claude", Modality: ZTAPIModalityText, Signal: "available"},
	}
	for id := 6; id < 40; id++ {
		source := fmt.Sprintf("claude-quiet-%02d", id)
		modality, contract := ZTAPIModalityText, ""
		if id == 39 {
			source, modality, contract = "new-image-model", ZTAPIModalityImage, `{"version":1}`
		}
		name := "zt-" + source
		require.NoError(t, db.Exec("INSERT INTO ztapi_model_configs VALUES (?,?, 'anthropic','claude',?,3,true)", id, source, id+100).Error)
		require.NoError(t, db.Exec(`INSERT INTO ztapi_model_publication_snapshots VALUES
			(?,?,3,?,?,'anthropic','claude','[7]','future_policy','["default"]',?)`, id+100, id, name, source, contract).Error)
		require.NoError(t, db.Create(&Ability{ChannelId: 7, Group: "default", Model: source, Enabled: true}).Error)
		want = append(want, ZTAPIWorkbenchMarketItem{ModelName: name, Modality: modality, Signal: "available"})
	}

	require.NoError(t, db.Exec("PRAGMA query_only = ON").Error)
	oldDB := DB
	t.Cleanup(func() { DB = oldDB })
	DB = db.Session(&gorm.Session{Context: context.Background()})
	pool := &workbenchMarketObservedPool{ConnPool: DB.Statement.ConnPool}
	DB.Statement.ConnPool = pool
	start := time.Now()
	market, err := ZTAPIWorkbenchMarket(context.Background())
	end := time.Now()
	require.NoError(t, err)
	require.Len(t, market, 36)
	require.ElementsMatch(t, want, market)
	for i := 1; i < len(market); i++ {
		require.Less(t, market[i-1].ModelName, market[i].ModelName)
	}
	t.Run("all reads share the bounded read-only transaction", func(t *testing.T) {
		require.Equal(t, 1, pool.begins)
		require.True(t, pool.readOnly)
		require.False(t, pool.deadline.Before(start.Add(750*time.Millisecond)))
		require.False(t, pool.deadline.After(end.Add(750*time.Millisecond)))
		require.Zero(t, pool.outsideReads)
	})
	require.NoError(t, db.Exec("PRAGMA query_only = OFF").Error)
	require.NoError(t, db.Exec("DROP TABLE ztapi_model_publication_snapshots").Error)
	_, err = workbenchMarket(context.Background(), db, time.Unix(1796039000, 0))
	require.Error(t, err)
}

type workbenchMarketObservedPool struct {
	gorm.ConnPool
	begins       int
	readOnly     bool
	deadline     time.Time
	outsideReads int
}

func (p *workbenchMarketObservedPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	p.begins++
	p.readOnly = opts != nil && opts.ReadOnly
	p.deadline, _ = ctx.Deadline()
	return p.ConnPool.(gorm.TxBeginner).BeginTx(ctx, opts)
}

func (p *workbenchMarketObservedPool) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	p.outsideReads++
	return p.ConnPool.QueryContext(ctx, query, args...)
}

func TestZTAPIWorkbenchModelSignals(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	raw, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })
	now := time.Unix(1796039000, 0)
	pubs := []ZTAPIRuntimePublication{
		{ModelConfigID: 1, Version: 2, PublicName: "zt-healthy", Modality: "text", AllowedChannelIDs: []int{5, 6}},
		{ModelConfigID: 2, Version: 2, PublicName: "zt-open", Modality: "text", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 3, Version: 2, PublicName: "zt-inconclusive", Modality: "text", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 4, Version: 2, PublicName: "zt-stale", Modality: "text", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 5, Version: 2, PublicName: "zt-invalid", Modality: "image", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 6, Version: 2, PublicName: "zt-disabled", Modality: "text", AllowedChannelIDs: []int{7, 99}},
		{ModelConfigID: 7, Version: 2, PublicName: "zt-quiet", Modality: "text", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 8, Version: 2, PublicName: "zt-disabled-fallback", Modality: "text", AllowedChannelIDs: []int{5, 7}},
		{ModelConfigID: 9, Version: 2, PublicName: "zt-no-ability", Modality: "text", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 10, Version: 2, PublicName: "zt-untrusted", Modality: "text", AllowedChannelIDs: []int{9}},
		{ModelConfigID: 11, Version: 2, PublicName: "zt-untrusted-fallback", Modality: "text", AllowedChannelIDs: []int{5, 9}},
		{ModelConfigID: 12, Version: 2, PublicName: "zt-wrong-group", Modality: "text", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 13, Version: 2, PublicName: "zt-disabled-ability", Modality: "text", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 14, Version: 2, PublicName: "zt-recovered", Modality: "text", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 15, Version: 2, PublicName: "zt-official", Modality: "text", AllowedChannelIDs: []int{10}},
	}
	for i := range pubs {
		pubs[i].SourceModel, pubs[i].Groups = "gpt-"+pubs[i].PublicName, []string{"default"}
		pubs[i].Protocol, pubs[i].ProviderFamily = ZTAPIProtocolOpenAICompatible, ZTAPIProviderOpenAI
	}
	_, err = workbenchModelSignals(db, pubs, now)
	require.Error(t, err, "DB failures must not become an ordinary market response")
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}, &ZTAPIHealthState{}, &ZTAPIHealthEvent{}))
	untrustedURL, officialURL := "https://upstream.invalid", "https://api.openai.com"
	require.NoError(t, db.Create(&[]Channel{
		{Id: 5, Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI, ZTAPIManaged: true,
			BaseURL: &untrustedURL, ZTAPIKeyCiphertext: "fixture-ciphertext"},
		{Id: 6, Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI, ZTAPIManaged: true,
			BaseURL: &untrustedURL, ZTAPIKeyCiphertext: "fixture-ciphertext"},
		{Id: 7, Status: common.ChannelStatusManuallyDisabled, Type: constant.ChannelTypeOpenAI, ZTAPIManaged: true},
		{Id: 9, Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI, BaseURL: &untrustedURL},
		{Id: 10, Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI, BaseURL: &officialURL},
	}).Error)
	for _, pub := range pubs {
		if pub.ModelConfigID == 9 {
			// An enabled ability on a channel outside the frozen route set is not enough.
			require.NoError(t, db.Create(&Ability{ChannelId: 6, Group: "default", Model: pub.SourceModel, Enabled: true}).Error)
		} else {
			group := "default"
			if pub.ModelConfigID == 12 {
				group = "vip"
			}
			for _, id := range pub.AllowedChannelIDs {
				require.NoError(t, db.Create(&Ability{ChannelId: id, Group: group, Model: pub.SourceModel,
					Enabled: pub.ModelConfigID != 13}).Error)
			}
		}
		if pub.ModelConfigID == 7 {
			continue // Never observed: enabled and eligible, not an outage.
		}
		require.NoError(t, db.Create(&ZTAPIHealthState{ModelID: pub.ModelConfigID, Generation: 3,
			Open: pub.ModelConfigID == 2}).Error)
	}
	event := func(pub ZTAPIRuntimePublication, exec string, seq uint64) ZTAPIHealthEvent {
		return ZTAPIHealthEvent{ExecutionID: exec, ModelID: pub.ModelConfigID, PublicModel: pub.PublicName,
			ConfigVersion: pub.Version, Generation: 3, ChannelID: 5, CompletedAt: now.Unix() - 150,
			CompletionSequence: seq, Source: "real", Result: "success", Modality: pub.Modality}
	}
	green := event(pubs[0], "good", 1)
	otherRouteFailure := event(pubs[0], "other-route", 2)
	otherRouteFailure.Result, otherRouteFailure.ChannelID = "failure", 6
	red := event(pubs[1], "tripped", 1)
	beforeProblem, problem := event(pubs[2], "before-problem", 1), event(pubs[2], "problem", 2)
	problem.Result = "suspected"
	problem.CompletedAt++
	old := event(pubs[3], "old", 1)
	old.Result = "failure"
	old.CompletedAt = now.Add(-time.Hour).Unix()
	wrong := event(pubs[3], "old-version", 2)
	wrong.Result = "failure"
	wrong.ConfigVersion--
	stale := event(pubs[3], "old-generation", 3)
	stale.Result = "failure"
	stale.Generation--
	other := event(pubs[3], "removed-route", 4)
	other.Result = "failure"
	other.ChannelID = 9
	invalid := event(pubs[4], "invalid", 1)
	invalid.CompletionSequence = 3
	future := event(pubs[4], "future", 2)
	future.CompletedAt = now.Add(time.Minute).Unix()
	mediaFailure := event(pubs[4], "media-failure", 1)
	mediaFailure.Result = "failure"
	disabledSuccess := event(pubs[7], "disabled-success", 2)
	disabledSuccess.ChannelID = 7
	enabledFailure := event(pubs[7], "enabled-failure", 1)
	enabledFailure.Result = "failure"
	untrustedSuccess := event(pubs[10], "untrusted-success", 2)
	untrustedSuccess.ChannelID = 9
	trustedFailure := event(pubs[10], "trusted-failure", 1)
	trustedFailure.Result = "failure"
	recovered, recoveredFailure := event(pubs[13], "recovered", 2), event(pubs[13], "recovered-failure", 1)
	recoveredFailure.Result = "failure"
	fixture := []ZTAPIHealthEvent{green, otherRouteFailure, red, beforeProblem, problem, old, wrong, stale, other,
		invalid, future, mediaFailure, disabledSuccess, enabledFailure, untrustedSuccess, trustedFailure, recovered, recoveredFailure}
	require.NoError(t, db.Create(&fixture).Error)
	got, err := workbenchModelSignals(db, pubs, now)
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"zt-healthy": "available", "zt-open": "unavailable", "zt-inconclusive": "unavailable",
		"zt-stale": "available", "zt-invalid": "unavailable", "zt-disabled": "unavailable",
		"zt-quiet": "available", "zt-disabled-fallback": "unavailable",
		"zt-no-ability": "unavailable", "zt-untrusted": "unavailable", "zt-untrusted-fallback": "unavailable",
		"zt-wrong-group": "unavailable", "zt-disabled-ability": "unavailable", "zt-recovered": "available",
		"zt-official": "available",
	}, got)
	require.NoError(t, db.Migrator().DropTable(&Channel{}))
	_, err = workbenchModelSignals(db, pubs, now)
	require.Error(t, err, "a channel lookup failure must propagate")
}

func TestZTAPIWorkbenchSampleSignalBoundaries(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}, &ZTAPIHealthState{}, &ZTAPIHealthEvent{}, &xcloudSampleRoute{}, &xcloudSampleRequest{}))
	now := time.Unix(1796039000, 0).UTC()
	pub := ZTAPIRuntimePublication{ModelConfigID: 1, Version: 1, PublicName: "zt-claude-sonnet-5.5", SourceModel: "claude-sonnet-5-5", Modality: "text", Protocol: ZTAPIProtocolOpenAICompatible, ProviderFamily: ZTAPIProviderAnthropic, Groups: []string{"default"}, AllowedChannelIDs: []int{4}}
	for _, id := range []int{2, 4} {
		require.NoError(t, db.Create(&Channel{Id: id, Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI, ZTAPIManaged: true, ZTAPIKeyCiphertext: "fixture-ciphertext"}).Error)
		require.NoError(t, db.Create(&Ability{ChannelId: id, Group: "default", Model: pub.SourceModel, Enabled: true}).Error)
	}
	check := func(want string) {
		t.Helper()
		require.NoError(t, db.Exec("PRAGMA query_only = ON").Error)
		defer func() { require.NoError(t, db.Exec("PRAGMA query_only = OFF").Error) }()
		got, err := workbenchModelSignals(db, []ZTAPIRuntimePublication{pub}, now)
		require.NoError(t, err)
		require.Equal(t, want, got[pub.PublicName])
	}
	check("unavailable") // Missing collector row is not an available route.
	route := xcloudSampleRoute{SourceModel: pub.SourceModel, ChannelID: 4, CredentialSHA256: common.HashZTAPIKey("fixture"), ObservedAt: now.Unix()}
	require.NoError(t, db.Create(&route).Error)
	check("available")
	for _, observed := range []int64{now.Add(-sampleWatchFreshness - time.Second).Unix(), now.Add(time.Second).Unix()} {
		require.NoError(t, db.Model(&route).Update("observed_at", observed).Error)
		check("unavailable")
	}
	require.NoError(t, db.Model(&route).Update("observed_at", now.Add(-sampleWatchFreshness).Unix()).Error)
	check("available")
	require.NoError(t, db.Model(&route).Update("credential_sha256", "invalid").Error)
	check("unavailable")
	require.NoError(t, db.Model(&route).Update("credential_sha256", common.HashZTAPIKey("fixture")).Error)
	for i := 1; i <= sampleWatchPendingLimit; i++ {
		require.NoError(t, db.Create(&xcloudSampleRequest{SettlementID: uint(i), SourceModel: pub.SourceModel, ChannelID: 4, Status: "pending", CreatedAt: now.Add(-sampleWatchFreshness), CredentialSHA256: route.CredentialSHA256}).Error)
		if i == sampleWatchPendingLimit-1 {
			check("available")
		}
	}
	check("unavailable")
	require.NoError(t, db.Model(&xcloudSampleRequest{}).Where("settlement_id = ?", sampleWatchPendingLimit).Update("status", "pass").Error)
	check("available")
	require.NoError(t, db.Model(&xcloudSampleRequest{}).Where("settlement_id = ?", 1).Update("created_at", now.Add(-sampleWatchFreshness-time.Second)).Error)
	check("unavailable")
	pub.AllowedChannelIDs = []int{2, 4}
	check("available") // A separately frozen eligible non-sample route remains available.
}
