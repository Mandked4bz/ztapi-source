package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/QuantumNous/new-api/types"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestS90R1MainGate(t *testing.T) {
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	for _, v := range []string{"", "108", "107,bad", "0", "*,107", "107,"} {
		t.Setenv("TELEGRAM_AI_ALLOW_UIDS", v)
		require.False(t, b.AIAllowed(107))
		for _, op := range []string{"list", "bind", "status", "catalog", "invoke", "lookup", "ack"} {
			r := b.ActionRequest{Action: b.AI, ID: "tg-ai:v1:", AI: &b.AIMain{UserID: 107, Input: b.AIInput{Op: op}}}
			require.Equal(t, "unavailable", runTelegramAI(context.Background(), r, nil).State)
		}
	}
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "107")
	require.True(t, b.AIAllowed(107))
	require.False(t, b.AIAllowed(108))
	t.Setenv("TELEGRAM_AI_ENABLED", "false")
	require.False(t, b.AIAllowed(107))
}

func TestS90Access(t *testing.T) {
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	base := model.Token{KeyHash: strings.Repeat("a", 64), KeyCiphertext: "opaque", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 1}
	require.Empty(t, keyInfo(&base).Disabled)
	ip := "127.0.0.1"
	for _, mutation := range []func(*model.Token){
		func(k *model.Token) { k.AllowIps = &ip }, func(k *model.Token) { k.WorkbenchOnly = true }, func(k *model.Token) { k.Status = common.TokenStatusDisabled }, func(k *model.Token) { k.RemainQuota = 0 }, func(k *model.Token) { k.KeyCiphertext = "" }, func(k *model.Token) { k.ExpiredTime = time.Now().Unix() },
	} {
		tok := base
		mutation(&tok)
		require.NotEmpty(t, keyInfo(&tok).Disabled)
	}
	var rows []model.ZTAPIConnectivityCatalogItem
	for _, v := range []string{"green", "gray", "standby", "red", "paused", "unknown"} {
		var item model.ZTAPIConnectivityCatalogItem
		item.ModelName = v
		item.ConnectivityStatus = v
		rows = append(rows, item)
	}
	require.Len(t, aiProject(rows, &base, nil), 3)
	v := aiProject(rows, &base, nil)[0].Version
	rows[0].SupportsVision = true
	require.NotEqual(t, v, aiProject(rows, &base, nil)[0].Version)
	rows[0].SupportsVision = false
	rows[0].PricingVersion = "changed"
	require.NotEqual(t, v, aiProject(rows, &base, nil)[0].Version)
	base.ModelLimitsEnabled = true
	base.ModelLimits = "green,red"
	out := aiProject(rows, &base, nil)
	require.Len(t, out, 1)
	require.Equal(t, "green", out[0].ID)
}
func TestS90Archived45(t *testing.T) {
	path := os.Getenv("S90_PUBLIC_CATALOG")
	if path == "" {
		t.Skip("optional archived S89 catalog")
	}
	raw, e := os.ReadFile(path)
	require.NoError(t, e)
	var data struct {
		Data []model.ZTAPIConnectivityCatalogItem
	}
	require.NoError(t, json.Unmarshal(raw, &data))
	require.Len(t, data.Data, 45)
	publications := map[string]*model.ZTAPIRuntimePublication{}
	ids := map[string]int{"gpt-image-2": 85, "gpt-image-2.5-flare": 119, "gpt-image-2.5-sunburst": 120}
	for _, row := range data.Data {
		if row.Modality != "image" {
			continue
		}
		p := &model.ZTAPIRuntimePublication{}
		_, e := fmt.Sscanf(row.PricingVersion, "ztapi-snapshot-%d", &p.SnapshotID)
		require.NoError(t, e)
		publications[row.ModelName] = p
		source := strings.TrimPrefix(row.ModelName, "zt-")
		if strings.HasPrefix(source, "nano-") {
			p.PricePolicy = model.NanoPolicy
			continue
		}
		if source == "gp-image-2" {
			source = "gpt-image-2"
		}
		price, e := model.BuildZTAPIYunxinImagePriceSource20261211(source, ids[source], 1)
		require.NoError(t, e)
		proto, _, e := types.BuildZTAPIYunxinImageMultiRefProtocol20261211(source)
		if ids[source] == 120 {
			proto, _, e = types.BuildZTAPISunburstLandscapeProtocol20261219()
		}
		require.NoError(t, e)
		p.ImageProtocolContract = &proto
		p.MediaPriceContractJSON = price.MediaPriceContractJSON
		p.PricePolicy = price.PricePolicy
	}
	got := aiProject(data.Data, &model.Token{}, func(id string) (*model.ZTAPIRuntimePublication, error) { return publications[id], nil })
	seen := map[string]bool{}
	var pic bytes.Buffer
	require.NoError(t, png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 64, 64))))
	vision, text := 0, 0
	for _, m := range got {
		require.False(t, seen[m.ID])
		seen[m.ID] = true
		if len(m.Options) == 0 {
			require.NotContains(t, m.Price, "—", m.ID)
			require.Contains(t, m.Price, "¥", m.ID)
			req, err := aiGatewayRequest(context.Background(), b.AIInput{Media: pic.Bytes(), Text: "describe", Model: m.ID}, m)
			if m.Vision {
				vision++
				require.NoError(t, err, m.ID)
				require.Equal(t, "/v1/chat/completions", req.URL.Path)
				req.Body.Close()
			} else {
				text++
				require.Error(t, err, m.ID)
				require.Nil(t, req)
			}
			continue
		}
		n := 9
		if strings.HasPrefix(m.ID, "zt-nano-") {
			n = 7
		}
		if strings.HasSuffix(m.ID, "sunburst") {
			n = 3
		}
		t.Log(m.ID, len(m.Options), m.Options[0].Price)
		require.Len(t, m.Options, n)
		for _, o := range m.Options {
			require.NotEmpty(t, o.Price)
			require.NotEmpty(t, o.Ratio)
			if n == 3 {
				require.Equal(t, "1536x1024", o.Size)
				require.Empty(t, o.EditPrice)
			} else {
				require.NotEmpty(t, o.EditPrice, m.ID)
			}
			if n == 7 {
				require.Equal(t, map[string]string{"zt-nano-banana-2": "0.06", "zt-nano-banana-3": "0.05", "zt-nano-banana-pro": "0.08"}[m.ID], o.Price)
			} else {
				require.NotEqual(t, "9:16", o.Ratio)
			}
		}
	}
	for _, r := range data.Data {
		require.True(t, seen[r.ModelName], r.ModelName)
	}
	require.Len(t, seen, 45)
	require.Equal(t, 24, vision)
	require.Equal(t, 15, text)
}

func TestS90R21CloseOnly(t *testing.T) {
	db, e := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, e)
	pool, e := db.DB()
	require.NoError(t, e)
	pool.SetMaxOpenConns(1)
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old; pool.Close() })
	require.NoError(t, db.AutoMigrate(&model.Token{}))
	for i, mode := range []string{"removed", "off", "pause"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			t.Setenv("TELEGRAM_AI_ENABLED", "true")
			t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "8")
			gen := fmt.Sprintf("%064d", i+1)
			pause := filepath.Join(t.TempDir(), "pause")
			t.Setenv("TELEGRAM_AI_PAUSE_FILE", pause)
			token, e := model.OpenTelegramWallet(ctx, &model.User{Id: 8, Group: "default"}, gen, []string{"zt-example"})
			require.NoError(t, e)
			if mode == "pause" {
				require.NoError(t, os.WriteFile(pause, nil, 0600))
			} else if mode == "removed" {
				t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "107")
			} else {
				t.Setenv("TELEGRAM_AI_ENABLED", "false")
			}
			a := &b.AIMain{UserID: 8, TokenID: token.Id, Hash: token.KeyHash, Input: b.AIInput{Generation: gen}}
			r := b.ActionRequest{Action: b.AI, ID: "tg-ai:v1:", AI: a}
			for _, op := range []string{"wallet_open", "list", "bind", "catalog", "lookup", "invoke", "ack", "status"} {
				a.Input.Op = op
				if mode == "pause" {
					require.False(t, r.Valid(), op)
				}
				require.Equal(t, "unavailable", runTelegramAI(ctx, r, nil).State, op)
			}
			a.Input.Op = "wallet_close"
			require.True(t, r.Valid())
			a.Hash = strings.Repeat("a", 64)
			require.Equal(t, "unavailable", runTelegramAI(ctx, r, nil).State)
			a.Hash = token.KeyHash
			a.UserID = 9
			require.Equal(t, "unavailable", runTelegramAI(ctx, r, nil).State)
			a.UserID = 8
			a.Input.Text = "unexpected"
			require.False(t, r.Valid())
			a.Input.Text = ""
			require.NoError(t, db.First(token, token.Id).Error)
			require.Equal(t, common.TokenStatusEnabled, token.Status)
			for i := 0; i < 2; i++ {
				require.Equal(t, "ok", runTelegramAI(ctx, r, nil).State)
			}
			require.NoError(t, db.First(token, token.Id).Error)
			require.Equal(t, common.TokenStatusDisabled, token.Status)
			require.Zero(t, token.UsedQuota)
		})
	}
}
