package model

import (
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/schema"
)

func TestZTAPIStability20261211RejectsAnyUnpricedSupplierDimension(t *testing.T) {
	for _, name := range []string{"claude-fable-5-1", "claude-haiku-5-5"} {
		t.Run(name, func(t *testing.T) {
			spec := ztapiYunxinBTierSpecs20261210[name]
			cfg := ZTAPIModelConfig{ID: spec.expectedConfigID, SourceModel: name, PublicName: &spec.publicName,
				ProviderFamily: spec.providerFamily, Protocol: ZTAPIProtocolOpenAICompatible}
			yunxin, err := BuildZTAPIYunxinBTierPriceSource20261210(name, cfg.ID, 1)
			require.NoError(t, err)
			xcloud, err := BuildZTAPIXcloudPriceSource20261128(cfg, "claude-max", 1, "")
			require.NoError(t, err)
			require.NoError(t, ValidateZTAPIStabilityAlternatePrice20261211(cfg.ID, name, yunxin.TokenPriceRulesJSON, &xcloud))
			var rules []ztapiABFrozenSaleRule
			require.NoError(t, common.UnmarshalJsonStr(yunxin.TokenPriceRulesJSON, &rules))
			delete(rules[0].Sale, "cache_write_1h")
			bad, err := common.Marshal(rules)
			require.NoError(t, err)
			require.ErrorContains(t, ValidateZTAPIStabilityAlternatePrice20261211(cfg.ID, name, string(bad), &xcloud), "cache_write_1h")
		})
	}
}

func TestZTAPIStability20261211CleanupInventoryRejectsSurpriseRemovals(t *testing.T) {
	item := ztapiStabilityCleanupTargets20261211[0]
	next, err := item.models(append(append([]string{}, item.keep...), item.remove...))
	require.NoError(t, err)
	require.Equal(t, "claude-sonnet-5-5,claude-fable-5-1,claude-fable-5-2,claude-haiku-5-5", next)
	idempotent, err := item.models(item.keep)
	require.NoError(t, err)
	require.Equal(t, next, idempotent)
	_, err = item.models(append(append([]string{}, item.keep...), "unknown-model"))
	require.Error(t, err)
	_, err = item.models(item.keep[1:])
	require.Error(t, err)
}

func TestZTAPIStability20261211AuthorizesOnlyExactPairAndPhysicalRoutes(t *testing.T) {
	const xcloud = "https://www.xcloudtoken.com"
	const yunxin = "https://ai.yunxinapi.com/hub"
	const gpt = "gpt-6.2-sol"
	for _, tc := range []struct {
		name, source, origin, physical string
		allowed                        []int
		channel                        int
		valid                          bool
	}{
		{"rejected GPT primary", gpt, xcloud, gpt, []int{7, 2}, 7, false},
		{"rejected GPT pair", gpt, yunxin, gpt + "-hc", []int{2, 7}, 2, false},
		{"unchanged singleton", gpt, yunxin, gpt + "-hc", []int{2}, 2, true},
		{"missing backup", gpt, xcloud, gpt, []int{7}, 7, false},
		{"wrong group", gpt, xcloud, gpt, []int{2, 6}, 6, false},
		{"third route", gpt, yunxin, gpt + "-hc", []int{2, 4, 7}, 2, false},
		{"missing primary", gpt, yunxin, gpt + "-hc", []int{2, 2}, 2, false},
		{"wrong physical", gpt, xcloud, gpt + "-hc", []int{2, 7}, 7, false},
		{"wrong origin", gpt, "https://www.xcloudtoken.com.example.test", gpt, []int{2, 7}, 7, false},
		{"Claude primary", "claude-haiku-5-5", xcloud, "claude-haiku-5-5", []int{2, 4}, 4, true},
		{"Claude backup", "claude-fable-5-1", yunxin, "claude-fable-5-1-hc", []int{4, 2}, 2, true},
		{"unapproved Claude pair", "claude-fable-5", xcloud, "claude-fable-5", []int{2, 4}, 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateZTAPIYunxinBTierPublicationRoute20261211(tc.source, tc.allowed, tc.channel, tc.origin, tc.physical)
			if tc.valid {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestZTAPIStability20261211KeepsAllThreeGPTsYunxinOnly(t *testing.T) {
	for _, source := range []string{"gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-terra"} {
		require.Zero(t, ZTAPIStabilityPrimary20261211(source))
		require.Error(t, ValidateZTAPIYunxinBTierPublicationRoute20261211(source, []int{7, 2}, 7, "https://www.xcloudtoken.com", source))
		require.NoError(t, ValidateZTAPIYunxinBTierPublicationRoute20261211(source, []int{2}, 2, "https://ai.yunxinapi.com/hub", source+"-hc"))
	}
}

func TestZTAPIStability20261211VisionCatalog20And14(t *testing.T) {
	type identity struct{ source, public string }
	vision := []identity{
		{"claude-opus-5-5", "zt-claude-opus-5.5"},
		{"claude-opus-5", "zt-claude-opus-5"},
		{"claude-opus-4-8", "zt-claude-opus-4.8"},
		{"claude-opus-4-7", "zt-claude-opus-4.7"},
		{"claude-opus-4-6", "zt-claude-opus-4.6"},
		{"claude-sonnet-5-5", "zt-claude-sonnet-5.5"},
		{"claude-sonnet-5", "zt-claude-sonnet-5"},
		{"claude-sonnet-4-6", "zt-claude-sonnet-4.6"},
		{"claude-fable-5", "zt-claude-fable-5"},
		{"claude-fable-5-1", "zt-claude-fable-5-1"},
		{"claude-fable-5-2", "zt-claude-fable-5-2"},
		{"gpt-6.3-astra", "zt-gpt-6.3-astra"},
		{"gpt-6.2-sol", "zt-gpt-6.2-sol"},
		{"gpt-6.1-terra", "zt-gpt-6.1-terra"},
		{"gpt-6.1-sol", "zt-gpt-6.1-sol"},
		{"gpt-6-astra", "zt-gpt-6-astra"},
		{"gpt-6-sol", "zt-gpt-6-sol"},
		{"gpt-5.6-terra", "zt-gpt-5.6-terra"},
		{"gpt-5.6-sol", "zt-gpt-5.6-sol"},
		{"gpt-5.6-luna", "zt-gpt-5.6-luna"},
	}
	text := []identity{
		{"claude-haiku-5-5", "zt-claude-haiku-5.5"},
		{"gpt-6.2-astra", "zt-gpt-6.2-astra"},
		{"gpt-6-luna", "zt-gpt-6-luna"},
		{"kimi-k3.1-pro", "zt-kimi-k3.1-pro"},
		{"kimi-k3.1-pro-highspeed", "zt-kimi-k3.1-pro-highspeed"},
		{"kimi-k3", "zt-kimi-k3"},
		{"glm-5.3", "zt-glm-5.3"},
		{"glm-5.3-flash", "zt-glm-5.3-flash"},
		{"deepseek-v4.1-flash", "zt-deepseek-v4.1-flash"},
		{"deepseek-v4-pro", "zt-deepseek-v4-pro"},
		{"deepseek-v4-flash", "zt-deepseek-v4-flash"},
		{"glm-5.2", "zt-glm-5.2"},
		{"glm-5", "zt-glm-5"},
		{"glm-5.1", "zt-glm-5.1"},
	}
	var publications []ZTAPIRuntimePublication
	for i, id := range append(vision, text...) {
		publications = append(publications, ZTAPIRuntimePublication{
			SourceModel: id.source, PublicName: id.public, Modality: ZTAPIModalityText,
			SnapshotID: int64(i + 1), Protocol: ZTAPIProtocolOpenAICompatible,
			Groups: []string{"default"}, AllowedChannelIDs: []int{2, 7},
			InputPricePerMillion: 1, OutputPricePerMillion: 5,
		})
	}
	catalog, prices := buildZTAPIPublicCatalog(publications), projectZTAPIPublicPricing(publications)
	require.Len(t, catalog, 34)
	require.Len(t, prices, 34)
	count := 0
	for i, p := range publications {
		want := i < len(vision)
		require.Equal(t, want, catalog[i].SupportsVision, p.PublicName)
		require.Equal(t, want, prices[i].SupportsVision, p.PublicName)
		if want {
			count++
			ids := p.VisionInlineInputChannelIDs()
			require.Equal(t, []int{2, 7}, ids, p.PublicName)
			ids[0] = -1
			require.Equal(t, []int{2, 7}, p.AllowedChannelIDs)
		} else {
			require.Empty(t, p.VisionInlineInputChannelIDs())
		}
	}
	require.Equal(t, 20, count)
	require.Equal(t, 14, len(catalog)-count)
}

func TestZTAPIStability20261211VisionRejectsWrongIdentityAndModality(t *testing.T) {
	base := ZTAPIRuntimePublication{SourceModel: "claude-sonnet-5-5", PublicName: "zt-claude-sonnet-5.5",
		Modality: ZTAPIModalityText, AllowedChannelIDs: []int{2}}
	wrongAlias := base
	wrongAlias.PublicName = "zt-claude-sonnet-5-5"
	wrongSource := base
	wrongSource.SourceModel = "claude-sonnet-5-5-preview"
	media := base
	media.Modality = ZTAPIModalityVideo
	for _, p := range []ZTAPIRuntimePublication{wrongAlias, wrongSource, media} {
		require.Empty(t, p.VisionInlineInputChannelIDs())
	}
}

func TestZTAPIStability20261211VisionNotPartOfPublicationSchema(t *testing.T) {
	definition, err := schema.Parse(&ZTAPIModelPublicationSnapshot{}, &sync.Map{}, schema.NamingStrategy{})
	require.NoError(t, err)
	require.NotContains(t, definition.DBNames, "vision_input_evidence_json")
}
