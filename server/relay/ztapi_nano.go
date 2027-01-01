package relay

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/qximage"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func nanoBody(c *gin.Context, public, sourceModel string, saleMap map[string]string) ([]byte, model.NanoVerifiedSpec, bool) {
	fields := map[string]string{}
	var ref []byte
	isEdit := false
	switch c.Request.URL.Path {
	case "/v1/images/generations":
		st, e := common.GetBodyStorage(c)
		if e != nil {
			return nil, model.NanoVerifiedSpec{}, false
		}
		raw, e := st.Bytes()
		if e != nil || len(raw) > 65536 || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil {
			return nil, model.NanoVerifiedSpec{}, false
		}
		var v map[string]json.RawMessage
		if json.Unmarshal(raw, &v) != nil {
			return nil, model.NanoVerifiedSpec{}, false
		}
		for k, x := range v {
			if k == "n" && string(x) == "1" {
				fields[k] = "1"
				continue
			}
			var s string
			if k == "n" || string(x) == "null" || json.Unmarshal(x, &s) != nil {
				return nil, model.NanoVerifiedSpec{}, false
			}
			fields[k] = s
		}
	case "/v1/images/edits":
		isEdit = true
		f := c.Request.MultipartForm
		if f == nil || len(f.File) != 1 || len(f.File["image"]) != 1 {
			return nil, model.NanoVerifiedSpec{}, false
		}
		for k, v := range f.Value {
			if len(v) != 1 {
				return nil, model.NanoVerifiedSpec{}, false
			}
			fields[k] = v[0]
		}
		fh, e := f.File["image"][0].Open()
		if e != nil {
			return nil, model.NanoVerifiedSpec{}, false
		}
		defer fh.Close()
		ref, e = io.ReadAll(io.LimitReader(fh, (3<<20)+1))
		if e != nil || len(ref) == 0 || len(ref) > 3<<20 {
			return nil, model.NanoVerifiedSpec{}, false
		}
	default:
		return nil, model.NanoVerifiedSpec{}, false
	}
	for k, v := range fields {
		switch k {
		case "model", "prompt", "size":
		case "quality":
			if strings.TrimSpace(v) == "" {
				return nil, model.NanoVerifiedSpec{}, false
			}
		case "n":
			if v != "1" {
				return nil, model.NanoVerifiedSpec{}, false
			}
		case "response_format":
			if v != "b64_json" {
				return nil, model.NanoVerifiedSpec{}, false
			}
		default:
			return nil, model.NanoVerifiedSpec{}, false
		}
	}
	if fields["model"] != public || fields["size"] == "" || strings.TrimSpace(fields["prompt"]) == "" || len(fields["prompt"]) > 16384 {
		return nil, model.NanoVerifiedSpec{}, false
	}
	spec, specOK := model.ResolveNanoRequestSpec(saleMap, isEdit, fields["size"], fields["quality"])
	if !specOK {
		return nil, model.NanoVerifiedSpec{}, false
	}
	parts := []gin.H{{"text": fields["prompt"]}}
	if ref != nil {
		conf, kind, e := image.DecodeConfig(bytes.NewReader(ref))
		if e != nil || (kind != "png" && kind != "jpeg") || conf.Width < 1 || conf.Height < 1 || conf.Width > 4096 || conf.Height > 4096 || conf.Width*conf.Height > 16_000_000 {
			return nil, model.NanoVerifiedSpec{}, false
		}
		if _, _, e = image.Decode(bytes.NewReader(ref)); e != nil {
			return nil, model.NanoVerifiedSpec{}, false
		}
		parts = append(parts, gin.H{"inlineData": gin.H{"mimeType": "image/" + kind, "data": base64.StdEncoding.EncodeToString(ref)}})
	}
	raw, e := json.Marshal(gin.H{
		"contents": []gin.H{{"role": "user", "parts": parts}},
		"generationConfig": gin.H{
			"candidateCount":     1,
			"responseModalities": model.NanoResponseModalities(sourceModel),
			"imageConfig":        gin.H{"aspectRatio": spec.AspectRatio, "imageSize": spec.Resolution},
		},
	})
	return raw, spec, e == nil
}

func nanoError(status int) *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("Image request could not be completed under the verified specification contract."), "square_image_error", status, types.ErrOptionWithSkipRetry())
}

func relayNano(c *gin.Context, i *rc.RelayInfo) *types.NewAPIError {
	p := i.ZTAPIPublicationSnapshot
	_, specsOK := model.NanoSpecsFromSaleMap(p.SaleUSD)
	if i.ChannelId != model.NanoChannel || i.ChannelBaseUrl != types.QianxingGeminiOrigin || p.PublicName != "zt-"+p.SourceModel || !model.NanoAvailable(model.DB, p.PublicName) || !specsOK || len(p.AllowedChannelIDs) != 1 || p.AllowedChannelIDs[0] != model.NanoChannel || i.ApiKey == "" || common.QuotaPerUnit != 500000 {
		return nanoError(503)
	}
	body, spec, ok := nanoBody(c, p.PublicName, p.SourceModel, p.SaleUSD)
	if !ok {
		return nanoError(400)
	}
	ctx := c.Request.Context()
	req, e := http.NewRequestWithContext(ctx, "POST", i.ChannelBaseUrl+"/v1beta/models/"+p.SourceModel+":generateContent", bytes.NewReader(body))
	if e != nil || ctx.Err() != nil {
		return nanoError(400)
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+i.ApiKey)
	fingerprint, e := model.FingerprintZTAPICredential(i.ApiKey)
	if e != nil {
		return nanoError(503)
	}
	frozen := *p
	frozen.SaleUSD = maps.Clone(p.SaleUSD)
	if frozen.SaleUSD == nil {
		frozen.SaleUSD = map[string]string{}
	}
	frozen.SaleUSD["selected_size"] = spec.Size
	frozen.SaleUSD["selected_sale_usd"] = spec.SaleUSD
	frozen.SaleUSD["selected_supplier_quota"] = strconv.FormatInt(spec.SupplierQuota, 10)
	snapshot, e := json.Marshal(&frozen)
	if e != nil {
		return nanoError(503)
	}
	op := common.GetUUID()
	_, e = model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{OperationID: op, RequestID: i.RequestId, UserID: i.UserId, TokenID: i.TokenId, TokenUnlimited: i.TokenUnlimited, PublicModel: p.PublicName, ReservedQuota: spec.SaleQuota, PriceSnapshotJSON: string(snapshot)})
	if e != nil {
		return nanoError(403)
	}
	if _, e = model.BeginZTAPIRequestAttempt(op, i.ChannelId, fingerprint.String(), "images"); e != nil {
		if _, e = model.ReleaseZTAPIRequestSettlement(op); e != nil {
			return nanoError(503)
		}
		return nanoError(503)
	}
	ambiguous := func() *types.NewAPIError {
		if _, e := model.PendZTAPIRequestSettlement(op, "{}", `["dispatch_evidence_missing"]`); e != nil {
			return nanoError(503)
		}
		return nanoError(502)
	}
	client := http.Client{Transport: service.GetHttpClient().Transport, Timeout: 180 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return ambiguous()
	}
	defer resp.Body.Close()
	id, bad := service.NanoResponseID(resp, p.SourceModel, i.ApiKey)
	if bad || id == "" || model.RecordZTAPIRequestAttemptResponse(op, 1, i.ChannelId, resp.StatusCode, id) != nil || resp.StatusCode != 200 {
		return ambiguous()
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	var file qximage.Payload
	if e == nil && len(raw) < 32<<20 {
		file, e = qximage.DeliverNano(ctx, qximage.Contract{Model: p.SourceModel, Width: spec.Width, Height: spec.Height, MIME: qximage.NanoJPEGOrPNG}, raw)
	}
	payload, packErr := json.Marshal(gin.H{"data": []qximage.Payload{file}})
	if e != nil || file.B64 == "" || packErr != nil || ctx.Err() != nil {
		if _, e = model.StageNano(op, id, true); e != nil {
			return ambiguous()
		}
		return nanoError(502)
	}
	staged, e := model.StageNano(op, id, false)
	if e != nil {
		return ambiguous()
	}
	c.Header("Content-Type", "application/json")
	n, e := c.Writer.Write(payload)
	if e == nil && n == len(payload) && ctx.Err() == nil {
		if model.FinishNano(staged, id) != nil {
			c.Error(errors.New("image settlement pending"))
		}
	}
	return nil
}
