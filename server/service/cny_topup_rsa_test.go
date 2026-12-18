package service

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func rsaFixture(t *testing.T) (CNYGateway, *rsa.PrivateKey) {
	t.Helper()
	merchant, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	platform, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	g := CNYGateway{MerchantNo: "fixture-rsa", AppID: "1533", checkoutHost: "checkout.example.test,qr.alipay.com,mclient.alipay.com", callbackOrigin: "https://ztapi.vip",
		rsa: &cnyRSAConfig{origin: "https://gateway.example.test", method: "web", private: merchant, platform: &platform.PublicKey}}
	return g, platform
}

func rsaEncode(t *testing.T, fields map[string]string, key *rsa.PrivateKey) []byte {
	t.Helper()
	sign, err := cnyRSASign(fields, key)
	require.NoError(t, err)
	fields["sign"] = sign
	v := url.Values{}
	for k, x := range fields {
		v.Set(k, x)
	}
	return []byte(v.Encode())
}

func signedReply(t *testing.T, fields map[string]any, key *rsa.PrivateKey) *http.Response {
	t.Helper()
	raw, err := json.Marshal(fields)
	require.NoError(t, err)
	var parsed map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &parsed))
	signable, err := cnyRSAScalarFields(parsed, true)
	require.NoError(t, err)
	sign, err := cnyRSASign(signable, key)
	require.NoError(t, err)
	fields["sign"] = sign
	raw, err = json.Marshal(fields)
	require.NoError(t, err)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}
}

func TestCNYRSAConfigAndKeyFormats(t *testing.T) {
	g, p := rsaFixture(t)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(g.rsa.private)
	require.NoError(t, err)
	spki, err := x509.MarshalPKIXPublicKey(&p.PublicKey)
	require.NoError(t, err)
	for _, raw := range [][]byte{
		pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(g.rsa.private)}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), []byte(base64.StdEncoding.EncodeToString(pkcs8)),
	} {
		key, err := cnyPrivate(raw)
		require.NoError(t, err)
		require.Equal(t, g.rsa.private.N, key.N)
	}
	for _, raw := range [][]byte{pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: spki}), []byte(base64.StdEncoding.EncodeToString(spki))} {
		key, err := cnyPublic(raw)
		require.NoError(t, err)
		require.Equal(t, p.N, key.N)
	}
	for _, raw := range []string{"http://gateway.example.test", "https://127.0.0.1", "https://[::1]", "https://192.168.1.1", "https://internal", "https://foo.local", "https://user@gateway.example.test", "https://gateway.example.test:443", "https://gateway.example.test/path"} {
		_, ok := cnyGatewayOrigin(raw)
		require.False(t, ok, raw)
	}
	_, ok := cnyGatewayOrigin("https://gateway.example.test/")
	require.True(t, ok)
	prefix := "ZTAPI_CNY_TOPUP_"
	t.Setenv(prefix+"GATEWAY_ORIGIN", "https://gateway.example.test")
	t.Setenv(prefix+"MERCHANT", g.MerchantNo)
	t.Setenv(prefix+"APP", g.AppID)
	t.Setenv(prefix+"CALLBACK_ORIGIN", g.callbackOrigin)
	t.Setenv(prefix+"CHECKOUT_HOST", g.checkoutHost)
	t.Setenv(prefix+"RSA_PRIVATE_KEY_FILE", "")
	t.Setenv(prefix+"RSA_PLATFORM_PUBLIC_KEY_FILE", "")
	t.Setenv(prefix+"RSA_PRIVATE_KEY", base64.StdEncoding.EncodeToString(pkcs8))
	t.Setenv(prefix+"RSA_PLATFORM_PUBLIC_KEY", base64.StdEncoding.EncodeToString(spki))
	loaded, ok := LoadCNYGateway()
	require.True(t, ok)
	require.NotNil(t, loaded.rsa)
	t.Setenv(prefix+"RSA_PLATFORM_PUBLIC_KEY", "invalid")
	_, ok = LoadCNYGateway()
	require.False(t, ok, "bad key must not fall back to MD5")
}

func TestCNYRSANoticeExtensionAndTampering(t *testing.T) {
	g, p := rsaFixture(t)
	fields := map[string]string{"pid": "1533", "trade_no": "trade-rsa-1", "out_trade_no": "CNY-rsa-order", "type": "alipay", "money": "10.01",
		"trade_status": "TRADE_SUCCESS", "param": "CNY-rsa-order", "sign_type": "RSA", "api_trade_no": "provider-rsa", "future_field": "extension", "empty": ""}
	raw := rsaEncode(t, fields, p)
	notice, err := g.DecodeNotice(raw)
	require.NoError(t, err)
	require.Equal(t, int64(1001), notice.Evidence().PaidFen)
	for _, bad := range [][]byte{
		[]byte(strings.Replace(string(raw), "money=10.01", "money=10.02", 1)),
		[]byte(strings.Replace(string(raw), "future_field=extension", "future_field=modified", 1)),
		append(append([]byte(nil), raw...), []byte("&%6doney=1")...),
		[]byte(strings.Replace(string(raw), "sign_type=RSA", "sign_type=MD5", 1)),
	} {
		_, err := g.DecodeNotice(bad)
		require.Error(t, err)
	}
	for _, change := range []map[string]string{{"pid": "1"}, {"param": "different"}, {"money": "10.001"}, {"type": "wxpay"}, {"future_field": "a&money=1"}, {"future_field": "x\x01"}} {
		f := map[string]string{}
		for k, v := range fields {
			f[k] = v
		}
		for k, v := range change {
			f[k] = v
		}
		_, err := g.DecodeNotice(rsaEncode(t, f, p))
		require.Error(t, err)
	}
	_, err = g.DecodeNotice(rsaEncode(t, fields, g.rsa.private))
	require.Error(t, err, "wrong signing identity")
}

func assertRSARequest(t *testing.T, r *http.Request, g CNYGateway, route string) map[string]string {
	t.Helper()
	require.Equal(t, "https://gateway.example.test"+route, r.URL.String())
	require.Equal(t, http.MethodPost, r.Method)
	require.Equal(t, "application/x-www-form-urlencoded", r.Header.Get("Content-Type"))
	require.NoError(t, r.ParseForm())
	f := map[string]string{}
	for k, v := range r.PostForm {
		require.Len(t, v, 1)
		f[k] = v[0]
	}
	require.Equal(t, g.AppID, f["pid"])
	require.Equal(t, "RSA", f["sign_type"])
	require.Regexp(t, cnyDigits, f["timestamp"])
	sig, err := base64.StdEncoding.DecodeString(f["sign"])
	require.NoError(t, err)
	h := sha256.Sum256([]byte(cnyRSAString(f)))
	require.NoError(t, rsa.VerifyPKCS1v15(&g.rsa.private.PublicKey, crypto.SHA256, h[:], sig))
	return f
}

func TestCNYRSACheckoutRequiresPlatformSignatureAndSafePayType(t *testing.T) {
	g, p := rsaFixture(t)
	for _, tc := range []struct {
		name, kind, info   string
		unsigned, wrongKey bool
		pass               bool
	}{
		{"jump", "jump", "https://mclient.alipay.com/cashier?a=1&b=2", false, false, true},
		{"qr", "qrcode", "https://qr.alipay.com/abc", false, false, true},
		{"unsigned", "jump", "https://mclient.alipay.com/pay", true, false, false},
		{"wrong_key", "jump", "https://mclient.alipay.com/pay", false, true, false},
		{"html", "html", "https://mclient.alipay.com/pay", false, false, false},
		{"host_suffix", "jump", "https://mclient.alipay.com.evil.test/pay", false, false, false},
		{"credential_url", "jump", "https://bad@mclient.alipay.com/pay", false, false, false},
		{"scheme", "qrcode", "alipays://pay", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g.client = &http.Client{Transport: cnyFixtureTransport(func(r *http.Request) (*http.Response, error) {
				f := assertRSARequest(t, r, g, "/api/pay/create")
				require.Equal(t, "web", f["method"])
				require.Equal(t, "10.01", f["money"])
				require.Equal(t, "pc", f["device"])
				require.Equal(t, "https://ztapi.vip/console/wallet", f["return_url"])
				require.Equal(t, "https://ztapi.vip/api/payment/cny/notify", f["notify_url"])
				require.Equal(t, "CNY-rsa-order", f["param"])
				require.Equal(t, "alipay", f["type"])
				reply := map[string]any{"code": 0, "trade_no": "trade-rsa-1", "pay_type": tc.kind, "pay_info": tc.info, "timestamp": strconv.FormatInt(time.Now().Unix(), 10)}
				if tc.unsigned {
					raw, _ := json.Marshal(reply)
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
				}
				key := p
				if tc.wrongKey {
					key = g.rsa.private
				}
				return signedReply(t, reply, key), nil
			})}
			o, err := g.CreateCheckout(context.Background(), model.CNYTopUpOrder{OrderNo: "CNY-rsa-order", MerchantNo: g.MerchantNo, AppID: g.AppID, PayFen: 1001, Method: "alipay"}, "192.0.2.1")
			if tc.pass {
				require.NoError(t, err)
				require.Equal(t, "trade-rsa-1", o.TradeNo)
				if tc.kind == "jump" {
					require.Equal(t, tc.info, o.URL)
				} else {
					require.Equal(t, tc.info, o.QRCode)
				}
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestCNYRSAQueryRequiresExactSignedPaidOrder(t *testing.T) {
	g, p := rsaFixture(t)
	f := map[string]string{"pid": "1533", "trade_no": "trade-rsa-1", "out_trade_no": "CNY-rsa-order", "type": "alipay",
		"money": "10.01", "trade_status": "TRADE_SUCCESS", "sign_type": "RSA"}
	n, err := g.DecodeNotice(rsaEncode(t, f, p))
	require.NoError(t, err)
	for _, tc := range []struct {
		name      string
		changes   map[string]any
		malformed string
		pass      bool
	}{
		{"paid", nil, "", true}, {"pid_string", map[string]any{"pid": "1533"}, "", true},
		{"wrong_app", map[string]any{"pid": 1234}, "", false}, {"null_app", map[string]any{"pid": nil}, "", false},
		{"wrong_order", map[string]any{"out_trade_no": "other"}, "", false}, {"wrong_trade", map[string]any{"trade_no": "other"}, "", false},
		{"wrong_method", map[string]any{"type": "wxpay"}, "", false}, {"wrong_amount", map[string]any{"money": "10.02"}, "", false},
		{"unpaid", map[string]any{"status": 0}, "", false}, {"refunded", map[string]any{"status": 2}, "", false}, {"frozen", map[string]any{"status": 3}, "", false},
		{"partial_refund", map[string]any{"refundmoney": "1.00"}, "", false}, {"old_timestamp", map[string]any{"timestamp": "1700000000"}, "", false},
		{"unsigned", nil, "unsigned", false}, {"duplicate", nil, "duplicate", false}, {"forged", nil, "forged", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g.client = &http.Client{Transport: cnyFixtureTransport(func(r *http.Request) (*http.Response, error) {
				request := assertRSARequest(t, r, g, "/api/pay/query")
				require.Equal(t, "CNY-rsa-order", request["out_trade_no"])
				require.NotContains(t, request, "key")
				fields := map[string]any{"code": 0, "status": 1, "pid": 1533, "out_trade_no": "CNY-rsa-order", "trade_no": "trade-rsa-1", "type": "alipay", "money": "10.01", "timestamp": strconv.FormatInt(time.Now().Unix(), 10)}
				for k, v := range tc.changes {
					fields[k] = v
				}
				if tc.malformed == "unsigned" {
					raw, _ := json.Marshal(fields)
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
				}
				resp := signedReply(t, fields, p)
				if tc.malformed != "" {
					raw, _ := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if tc.malformed == "forged" {
						raw = []byte(strings.Replace(string(raw), "\"money\":\"10.01\"", "\"money\":\"11.01\"", 1))
					} else {
						raw = []byte(strings.Replace(string(raw), "\"status\":1", "\"status\":0,\"status\":1", 1))
					}
					resp.Body = io.NopCloser(strings.NewReader(string(raw)))
				}
				return resp, nil
			})}
			err := g.VerifyPaid(context.Background(), n)
			if tc.pass {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}
