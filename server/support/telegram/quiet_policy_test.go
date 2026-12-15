// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"context"
	"html"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/support"
	"github.com/stretchr/testify/require"
)

func TestQuietStopPhrasesDoNotCallOrReply(t *testing.T) {
	for _, gray := range []bool{false, true} {
		var h *harness
		var p *fakeProvider
		if gray {
			h, p, _ = grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "synthetic", nil })
		} else {
			h = newHarness(t)
			h.enable()
			p = h.provider
		}
		for i, msg := range []string{"闭嘴！", "@ztapi_bot，不用回了。", "别说话", "好的，谢谢", "Shut up!", "stop", "没事了", "退下", "滚"} {
			u := h.message(int64(i+2), h.cfg.OwnerID, msg)
			u.Message.ReplyToMessage = &Message{From: &User{ID: h.cfg.BotID, IsBot: true}}
			h.step(u)
		}
		require.Zero(t, p.calls)
		require.Empty(t, h.sent)
		if gray {
			var n int64
			require.NoError(t, h.db.Model(&grayAdmission{}).Count(&n).Error)
			require.Zero(t, n)
		}
		h.step(h.message(20, 9, "@ztapi_bot stop 命令怎么配置？"))
		require.Equal(t, 1, p.calls, "stop mentioned in a real question is not an instruction to stop")
	}
}

func TestGrayPublicPriceAndDepositQuestionsAreNotPrivate(t *testing.T) {
	h, p, _ := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "synthetic", nil })
	h.worker.knowledge = func(_ context.Context, _ string) (string, error) {
		return "projection\n" + `{"available":true,"models":[{"model_name":"zt-gpt-6.2-sol","billing_dimensions":["input_tokens","output_tokens"],"supported_endpoint_types":["openai","anthropic"],"token_price_rules":[{"conditions":["输入长度≤272K"],"sale_usd":{"input_tokens":"0.250000","output_tokens":"2.50000"}},{"conditions":["输入长度>272K"],"sale_usd":{"input_tokens":"0.5","output_tokens":"5"}}]},{"model_name":"zt-claude-opus-5.5","billing_dimensions":["input_tokens","output_tokens"],"supported_endpoint_types":["anthropic"],"token_price_rules":[{"conditions":[],"sale_usd":{"input_tokens":"1.25","output_tokens":"7.5"}}]}]}`, nil
	}
	h.step(h.message(2, 9, "@ztapi_bot zt-gpt-6.2-sol 多少钱 / 10 U 能用多久"))
	require.Zero(t, p.calls, "a public catalog price must not be invented by inference")
	require.Len(t, h.sent, 1)
	require.Contains(t, h.sent[0].Text, "输入 0.25 U、输出 2.5 U")
	require.Contains(t, h.sent[0].Text, "输入长度&gt;272K：输入 0.5 U、输出 5 U")
	require.Contains(t, html.UnescapeString(h.sent[0].Text), "输入长度>272K：输入 0.5 U、输出 5 U")
	h.step(h.message(3, 9, "@ztapi_bot 充 10 U 怎么充？哪个渠道稳？"))
	require.Equal(t, 1, p.calls)
	require.Len(t, h.sent, 2)
	require.NotContains(t, h.sent[1].Text, "请移除")
	h.step(h.message(4, 9, "@ztapi_bot 帮用户 ID:123 查账单，邮箱 sample@example.invalid"))
	require.Equal(t, 1, p.calls)
	require.Len(t, h.sent, 3)
	require.Contains(t, h.sent[2].Text, bindingURL)
	require.False(t, strings.Contains(h.sent[2].Text, "example.invalid"))
	h.step(h.message(5, 10, "@ztapi_bot opus-5.5 是 3.12 U 吗？"))
	require.Equal(t, 1, p.calls)
	require.Len(t, h.sent, 4)
	require.Contains(t, h.sent[3].Text, "输入 1.25 U、输出 7.5 U")
	require.NotContains(t, h.sent[3].Text, "3.12")
}

func TestGroupModelCannotClaimPriceOrSupplierFacts(t *testing.T) {
	h := newHarness(t)
	row := inbox{IsGroup: true}
	for _, text := range []string{"售价 10 U", "你的余额是 10 元", "供应商 qianxing", "yunxin", "该请求已结算"} {
		require.Equal(t, seriousFallback, h.worker.safeAnswer(row, text))
	}
}
