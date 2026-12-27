package channel

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestYunxinCacheGuardFinalWire(t *testing.T) {
	const path = "/hub/v1/responses"
	for _, tc := range []struct {
		field  string
		reject bool
	}{
		{`"input":[{"content":[{"cache_control":{"type":"ephemeral","ttl":"1h"}}]}]`, true},
		{`"prompt_cache_retention":"12h"`, true},
		{`"prompt_cache_retention":"24h"`, true},
		{`"prompt_cache_options":{}`, true},
		{`"cache_control":{"type":"ephemeral","ttl":"5m"}`, false},
		{`"input":"<>& prompt_cache_retention"`, false},
		{`"tools":[{"parameters":{"properties":{"cache_control":{"type":"string"}}}}]`, false},
		{`"cache_control":{"type":"ephemeral","ttl":"1h","ttl":"5m"}`, true},
	} {
		info := &rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{ChannelId: 2}, ZTAPIPublicationSnapshot: &rc.ZTAPIPublicationSnapshot{SourceModel: "gpt-5.6-luna"}}
		raw := `{"model":"gpt-5.6-luna-hc",` + tc.field + "}"
		req := httptest.NewRequest(http.MethodPost, "https://ai.yunxinapi.com"+path, strings.NewReader(raw))
		err := checkYunxinCacheWire(req, info)
		if tc.reject {
			require.NotNil(t, err)
			require.Equal(t, 400, err.StatusCode)
			require.Empty(t, info.ZTAPIYunxinCachePath)
		} else {
			require.Nil(t, err)
			require.Nil(t, req.GetBody)
			data, e := io.ReadAll(req.Body)
			require.NoError(t, e)
			require.Equal(t, raw, string(data))
			require.Equal(t, path, info.ZTAPIYunxinCachePath)
		}
		info.ChannelId = 13
		require.Nil(t, checkYunxinCacheWire(req, info))
		require.Empty(t, info.ZTAPIYunxinCachePath)
	}
}
