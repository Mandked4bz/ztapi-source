package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

const workbenchVisionPublic = "zt-fixture-vision"
const workbenchVisionSource = "fixture-vision"

// 2x2 lossless WebP and a 2x2 extended WebP with a separate alpha plane.
const workbenchVisionWebP = "UklGRhoAAABXRUJQVlA4TA4AAAAvAUAAAAcQEf0PRET/Aw=="
const workbenchVisionAlphaWebP = "UklGRk4AAABXRUJQVlA4WAoAAAAQAAAAAQAAAQAAQUxQSAUAAAAAZGRkZABWUDggIgAAAHABAJ0BKgIAAgABQCYllAJ0AUAAAP78N4FX99ToPivgAAA="

func workbenchVisionPolicy(t *testing.T, format types.RelayFormat) (*relaycommon.ZTAPIPublicationSnapshot, ZTAPIWorkbenchImageCapability) {
	t.Helper()
	original := common.QuotaPerUnit
	common.QuotaPerUnit = 1000000
	t.Cleanup(func() { common.QuotaPerUnit = original })
	return &relaycommon.ZTAPIPublicationSnapshot{
			PublicName: workbenchVisionPublic, SourceModel: workbenchVisionSource, Modality: model.ZTAPIModalityText, PriceSourceID: 1, PriceSourceVersion: 1,
			AllowedChannelIDs: []int{7}, BillingDimensions: []string{"input_tokens", "output_tokens"},
			SaleUSD: map[string]string{"input_tokens": "2", "output_tokens": "4"},
		}, ZTAPIWorkbenchImageCapability{
			PublicModel: workbenchVisionPublic, SourceModel: workbenchVisionSource, Protocol: format, MaxInputTokensPerImage: 10000,
		}
}

func workbenchVisionPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h))))
	return buf.Bytes()
}

func workbenchVisionPNGSize(t *testing.T, size int) []byte {
	t.Helper()
	original := workbenchVisionPNG(t, 1, 1)
	// Add a valid ancillary chunk before IEND to hit exact decoded byte limits.
	pad := size - len(original) - 12
	chunk := make([]byte, 12+pad)
	binary.BigEndian.PutUint32(chunk, uint32(pad))
	copy(chunk[4:], "tEXt")
	copy(chunk[8:], "Comment")
	copy(chunk[16:], bytes.Repeat([]byte{'a'}, pad-8))
	binary.BigEndian.PutUint32(chunk[8+pad:], crc32.ChecksumIEEE(chunk[4:8+pad]))
	result := append(bytes.Clone(original[:len(original)-12]), chunk...)
	return append(result, original[len(original)-12:]...)
}

func workbenchVisionBlock(format types.RelayFormat, mime, payload string) string {
	if format == types.RelayFormatClaude {
		return fmt.Sprintf(`{"type":"image","source":{"type":"base64","media_type":%q,"data":%q}}`, mime, payload)
	}
	return fmt.Sprintf(`{"type":"input_image","image_url":%q,"detail":"auto"}`, "data:"+mime+";base64,"+payload)
}

func workbenchVisionWire(format types.RelayFormat, blocks ...string) []byte {
	content := strings.Join(blocks, ",")
	if format == types.RelayFormatClaude {
		return []byte(fmt.Sprintf(`{"model":%q,"max_tokens":64,"stream":true,"messages":[{"role":"user","content":[%s]}]}`, workbenchVisionPublic, content))
	}
	return []byte(fmt.Sprintf(`{"model":%q,"max_output_tokens":64,"stream":true,"store":false,"input":[{"role":"user","content":[%s]}]}`, workbenchVisionPublic, content))
}

func TestZTAPIWorkbenchImageWireAuthorization(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			snapshot, capability := workbenchVisionPolicy(t, format)
			var jpg bytes.Buffer
			require.NoError(t, jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 1, 1)), nil))
			png64 := base64.StdEncoding.EncodeToString(workbenchVisionPNG(t, 1, 1))
			jpg64 := base64.StdEncoding.EncodeToString(jpg.Bytes())
			wire := workbenchVisionWire(format, workbenchVisionBlock(format, "image/png", png64),
				workbenchVisionBlock(format, "image/jpeg", jpg64), workbenchVisionBlock(format, "image/webp", workbenchVisionWebP))
			snapshot.BillingDimensions = append(snapshot.BillingDimensions, "cache_write_1h")
			snapshot.SaleUSD["cache_write_1h"] = "3"
			snapshot.TokenPriceRulesJSON = `[{"conditions":[],"retail_basis_id":1906,"sale":{"input_tokens":"3","output_tokens":"8","cache_write_1h":"5"}}]`
			got, err := ZTAPIWorkbenchAuthorizeImageWire(wire, snapshot, format, capability)
			require.NoError(t, err)
			require.Equal(t, fmt.Sprintf("%x", sha256.Sum256(wire)), got.BodySHA256)
			require.Equal(t, len(wire), got.OutboundBytes)
			require.Equal(t, 64, got.MaxOutput)
			require.Equal(t, 3, got.ImageCount)
			require.Equal(t, 30000, got.ImageInputTokens)
			nonImage := len(wire) - len(png64) - len(jpg64) - len(workbenchVisionWebP)
			require.EqualValues(t, (max(nonImage+256, common.PreConsumedQuota)+30000)*5+64*8, got.entryQuota)
			require.Equal(t, nonImage+256, got.outboundNonImageMax)
			require.EqualValues(t, (max(nonImage+512, common.PreConsumedQuota)+30000)*5+64*8, got.ReservedQuota)

			changed := append(bytes.Clone(wire), ' ')
			other, err := ZTAPIWorkbenchAuthorizeImageWire(changed, snapshot, format, capability)
			require.NoError(t, err)
			require.NotEqual(t, got.BodySHA256, other.BodySHA256)

			extended := workbenchVisionBlock(format, "image/webp", workbenchVisionAlphaWebP)
			_, err = ZTAPIWorkbenchAuthorizeImageWire(workbenchVisionWire(format, extended), snapshot, format, capability)
			require.NoError(t, err)

			if format == types.RelayFormatClaude {
				_, err = ZTAPIWorkbenchMessagesOutput(wire, workbenchVisionPublic)
			} else {
				_, err = ZTAPIWorkbenchWireOutput(wire, workbenchVisionPublic)
			}
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
		})
	}
}

func TestZTAPIWorkbenchImageWireRejectsInvalidContent(t *testing.T) {
	valid := workbenchVisionPNG(t, 1, 1)
	png64 := base64.StdEncoding.EncodeToString(valid)
	corrupt := bytes.Clone(valid)
	corrupt[len(corrupt)-5] ^= 1
	var jpg bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 1, 1)), nil))
	webp, err := base64.StdEncoding.DecodeString(workbenchVisionWebP)
	require.NoError(t, err)
	badCanvas, err := base64.StdEncoding.DecodeString(workbenchVisionAlphaWebP)
	require.NoError(t, err)
	badCanvas[24] = 0 // Canvas says width 1; frame header says width 2.
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			snapshot, capability := workbenchVisionPolicy(t, format)
			block := workbenchVisionBlock(format, "image/png", png64)
			cases := map[string]string{
				"MIME mismatch":       workbenchVisionBlock(format, "image/jpeg", png64),
				"SVG":                 workbenchVisionBlock(format, "image/svg+xml", base64.StdEncoding.EncodeToString([]byte("<svg/>"))),
				"MIME parameters":     workbenchVisionBlock(format, "image/png;charset=utf-8", png64),
				"corrupt PNG":         workbenchVisionBlock(format, "image/png", base64.StdEncoding.EncodeToString(corrupt)),
				"trailing PNG data":   workbenchVisionBlock(format, "image/png", base64.StdEncoding.EncodeToString(append(bytes.Clone(valid), 'x'))),
				"concatenated JPEG":   workbenchVisionBlock(format, "image/jpeg", base64.StdEncoding.EncodeToString(bytes.Repeat(jpg.Bytes(), 2))),
				"trailing WebP data":  workbenchVisionBlock(format, "image/webp", base64.StdEncoding.EncodeToString(append(bytes.Clone(webp), 'x', 'y'))),
				"truncated WebP":      workbenchVisionBlock(format, "image/webp", base64.StdEncoding.EncodeToString(webp[:len(webp)-4])),
				"WebP frame mismatch": workbenchVisionBlock(format, "image/webp", base64.StdEncoding.EncodeToString(badCanvas)),
				"whitespace base64":   workbenchVisionBlock(format, "image/png", png64[:4]+"\n"+png64[4:]),
				"invalid pad bits":    workbenchVisionBlock(format, "image/png", "Zh=="),
				"not an image":        workbenchVisionBlock(format, "image/png", "bm90IGFuIGltYWdl"),
				"axis":                workbenchVisionBlock(format, "image/png", base64.StdEncoding.EncodeToString(workbenchVisionPNG(t, 4097, 1))),
				"pixels":              workbenchVisionBlock(format, "image/png", base64.StdEncoding.EncodeToString(workbenchVisionPNG(t, 2049, 2048))),
				"unknown field":       strings.Replace(block, `{"type":`, `{"unknown":null,"type":`, 1),
				"duplicate field":     strings.Replace(block, `{"type":`, `{"type":"text","type":`, 1),
				"case-alias field":    strings.Replace(block, `{"type":`, `{"TYPE":"text","type":`, 1),
			}
			if format == types.RelayFormatClaude {
				cases["URL source"] = `{"type":"image","source":{"type":"url","url":"https://example.invalid/image.png"}}`
				cases["extra source key"] = strings.Replace(block, `"data":`, `"url":null,"data":`, 1)
			} else {
				cases["remote URL"] = `{"type":"input_image","image_url":"https://example.invalid/image.png"}`
				cases["file ID"] = strings.Replace(block, `"image_url":`, `"file_id":null,"image_url":`, 1)
				cases["unknown detail"] = strings.Replace(block, `"auto"`, `"original"`, 1)
				cases["null detail"] = strings.Replace(block, `"auto"`, `null`, 1)
			}
			for name, invalidBlock := range cases {
				t.Run(name, func(t *testing.T) {
					_, err := ZTAPIWorkbenchAuthorizeImageWire(workbenchVisionWire(format, block, invalidBlock), snapshot, format, capability)
					require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
				})
			}
			for _, wire := range [][]byte{
				bytes.Replace(workbenchVisionWire(format, block), []byte(`"role":"user"`), []byte(`"role":"assistant"`), 1),
				bytes.Replace(workbenchVisionWire(format, block), []byte(`"role":"user"`), []byte(`"ROLE":"assistant","role":"user"`), 1),
				bytes.Replace(workbenchVisionWire(format, block), []byte(`"stream":true`), []byte(`"STREAM":false,"stream":true`), 1),
				workbenchVisionWire(format, block, block, block, block),
				workbenchVisionWire(format, block, `{"type":"`+map[bool]string{true: "text", false: "input_text"}[format == types.RelayFormatClaude]+`","text":"`+string([]byte{0xff})+`"}`),
			} {
				_, err := ZTAPIWorkbenchAuthorizeImageWire(wire, snapshot, format, capability)
				require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
			}
		})
	}
}

func TestZTAPIWorkbenchImageWirePreservesToolPairing(t *testing.T) {
	png64 := base64.StdEncoding.EncodeToString(workbenchVisionPNG(t, 1, 1))
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			snapshot, capability := workbenchVisionPolicy(t, format)
			block := workbenchVisionBlock(format, "image/png", png64)
			var wire []byte
			if format == types.RelayFormatClaude {
				body := strings.Replace(workbenchMessagesFixture, "zt-claude-sonnet-5", workbenchVisionPublic, 1)
				wire = []byte(strings.Replace(body, `"Read the fixture"`, `[{"type":"text","text":"Read the fixture"},`+block+`]`, 1))
			} else {
				wire = []byte(fmt.Sprintf(`{"model":%q,"max_output_tokens":64,"stream":true,"store":false,"input":[
{"role":"user","content":[{"type":"input_text","text":"Inspect this"},%s]},
{"type":"function_call","call_id":"toolu_fixture","name":"read_file","arguments":"{}"},
{"type":"function_call_output","call_id":"toolu_fixture","output":"result"}]}`, workbenchVisionPublic, block))
			}
			got, err := ZTAPIWorkbenchAuthorizeImageWire(wire, snapshot, format, capability)
			require.NoError(t, err)
			require.Equal(t, 1, got.ImageCount)
			_, err = ZTAPIWorkbenchAuthorizeImageWire(bytes.Replace(wire, []byte("toolu_fixture"), []byte("incorrect_id"), 1), snapshot, format, capability)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
		})
	}
}

func TestZTAPIWorkbenchImageCannotHideBehindCaseFoldedTextContent(t *testing.T) {
	for _, tc := range []struct {
		protocol types.RelayFormat
		block    string
		validate func([]byte, string) (int, error)
	}{
		{types.RelayFormatClaude, `{"type":"image","source":{"type":"url","url":"https://example.invalid/image.png"}}`, ZTAPIWorkbenchMessagesOutput},
		{types.RelayFormatOpenAIResponses, `{"type":"input_image","image_url":"https://example.invalid/image.png"}`, ZTAPIWorkbenchWireOutput},
	} {
		t.Run(string(tc.protocol), func(t *testing.T) {
			wire := workbenchVisionWire(tc.protocol, tc.block)
			wire = bytes.Replace(wire, []byte("]}]"), []byte(`],"CONTENT":"apparently text"}]`), 1)
			_, err := tc.validate(wire, workbenchVisionPublic)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
		})
	}
}

func TestZTAPIWorkbenchImageWireRetainsIndependentByteLimits(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			snapshot, capability := workbenchVisionPolicy(t, format)
			block := func(size int) string {
				return workbenchVisionBlock(format, "image/png", base64.StdEncoding.EncodeToString(workbenchVisionPNGSize(t, size)))
			}
			first := block(2 * 1024 * 1024)
			wire := workbenchVisionWire(format, first, first)
			got, err := ZTAPIWorkbenchAuthorizeImageWire(wire, snapshot, format, capability)
			require.NoError(t, err)
			require.Equal(t, 4*1024*1024, got.ImageDecodedBytes)
			_, err = ZTAPIWorkbenchAuthorizeImageWire(workbenchVisionWire(format, first, block(2*1024*1024+1)), snapshot, format, capability)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)

			textType := "input_text"
			legacy := ZTAPIWorkbenchWireOutput
			if format == types.RelayFormatClaude {
				textType = "text"
				legacy = ZTAPIWorkbenchMessagesOutput
			}
			text := fmt.Sprintf(`{"type":%q,"text":%q}`, textType, strings.Repeat("x", ZTAPIWorkbenchMaxWire))
			small := workbenchVisionBlock(format, "image/png", base64.StdEncoding.EncodeToString(workbenchVisionPNG(t, 1, 1)))
			_, err = ZTAPIWorkbenchAuthorizeImageWire(workbenchVisionWire(format, small, text), snapshot, format, capability)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
			_, err = legacy(workbenchVisionWire(format, text), workbenchVisionPublic)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
			_, err = ZTAPIWorkbenchAuthorizeImageWire(workbenchVisionWire(format, fmt.Sprintf(`{"type":%q,"text":"hello"}`, textType)), snapshot, format, capability)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
		})
	}
}

func TestZTAPIWorkbenchImageWireFailsClosedOnCapabilityOrPricing(t *testing.T) {
	const format = types.RelayFormatOpenAIResponses
	snapshot, capability := workbenchVisionPolicy(t, format)
	png64 := base64.StdEncoding.EncodeToString(workbenchVisionPNG(t, 1, 1))
	wire := workbenchVisionWire(format, workbenchVisionBlock(format, "image/png", png64))
	for name, edit := range map[string]func(*relaycommon.ZTAPIPublicationSnapshot, *ZTAPIWorkbenchImageCapability){
		"not enabled": func(_ *relaycommon.ZTAPIPublicationSnapshot, c *ZTAPIWorkbenchImageCapability) {
			*c = ZTAPIWorkbenchImageCapability{}
		},
		"wrong source": func(_ *relaycommon.ZTAPIPublicationSnapshot, c *ZTAPIWorkbenchImageCapability) {
			c.SourceModel = "another-model"
		},
		"wrong public model": func(_ *relaycommon.ZTAPIPublicationSnapshot, c *ZTAPIWorkbenchImageCapability) {
			c.PublicModel = "another-alias"
		},
		"wrong protocol": func(_ *relaycommon.ZTAPIPublicationSnapshot, c *ZTAPIWorkbenchImageCapability) {
			c.Protocol = types.RelayFormatClaude
		},
		"missing bound": func(_ *relaycommon.ZTAPIPublicationSnapshot, c *ZTAPIWorkbenchImageCapability) {
			c.MaxInputTokensPerImage = 0
		},
		"overflow bound": func(_ *relaycommon.ZTAPIPublicationSnapshot, c *ZTAPIWorkbenchImageCapability) {
			c.MaxInputTokensPerImage = int(^uint(0) >> 1)
		},
		"unpriced input": func(s *relaycommon.ZTAPIPublicationSnapshot, _ *ZTAPIWorkbenchImageCapability) {
			s.SaleUSD["input_tokens"], s.SaleUSD["cache_read"] = "0", "1"
		},
		"no price version": func(s *relaycommon.ZTAPIPublicationSnapshot, _ *ZTAPIWorkbenchImageCapability) {
			s.PriceSourceVersion = 0
		},
		"no declared dimensions": func(s *relaycommon.ZTAPIPublicationSnapshot, _ *ZTAPIWorkbenchImageCapability) {
			s.BillingDimensions = nil
		},
		"undeclared cache tier": func(s *relaycommon.ZTAPIPublicationSnapshot, _ *ZTAPIWorkbenchImageCapability) {
			s.TokenPriceRulesJSON = `[{"conditions":[],"sale":{"input_tokens":"2","output_tokens":"4","cache_write_1h":"5"}}]`
		},
		"media contract": func(s *relaycommon.ZTAPIPublicationSnapshot, _ *ZTAPIWorkbenchImageCapability) {
			s.MediaPriceContractJSON = "{}"
		},
		"image multiplier": func(s *relaycommon.ZTAPIPublicationSnapshot, _ *ZTAPIWorkbenchImageCapability) { s.ImageRatio = 2 },
		"declared dimension": func(s *relaycommon.ZTAPIPublicationSnapshot, _ *ZTAPIWorkbenchImageCapability) {
			s.BillingDimensions = append(s.BillingDimensions, "image_input_tokens")
		},
		"separate image rate": func(s *relaycommon.ZTAPIPublicationSnapshot, _ *ZTAPIWorkbenchImageCapability) {
			s.SaleUSD["image_input_tokens"] = "3"
		},
		"tier image rate": func(s *relaycommon.ZTAPIPublicationSnapshot, _ *ZTAPIWorkbenchImageCapability) {
			s.TokenPriceRulesJSON = `[{"conditions":[],"sale":{"input_tokens":"2","output_tokens":"4","image_units":"5"}}]`
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, c := snapshot.Clone(), capability
			edit(s, &c)
			got, err := ZTAPIWorkbenchAuthorizeImageWire(wire, s, format, c)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
			require.Zero(t, got)
		})
	}
}
