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
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
)

type cnyRSAConfig struct {
	origin, method string
	private        *rsa.PrivateKey
	platform       *rsa.PublicKey
}

var cnyFieldName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
var cnyDNSLabel = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
var cnyDigits = regexp.MustCompile(`^[0-9]{10}$`)

func validCNYHost(host string) bool {
	if net.ParseIP(host) != nil || len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !cnyDNSLabel.MatchString(label) {
			return false
		}
	}
	lower := strings.ToLower(host)
	for _, suffix := range []string{".localhost", ".local", ".internal", ".lan", ".home"} {
		if strings.HasSuffix(lower, suffix) {
			return false
		}
	}
	return true
}

func validCNYCheckoutHosts(raw string) bool {
	if raw == "" {
		return false
	}
	seen := map[string]bool{}
	for _, x := range strings.Split(raw, ",") {
		h := strings.ToLower(strings.TrimSpace(x))
		if !validCNYHost(h) || seen[h] {
			return false
		}
		seen[h] = true
	}
	return true
}

func cnyGatewayOrigin(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" ||
		(u.Path != "" && u.Path != "/") || !validCNYHost(u.Host) {
		return "", false
	}
	return "https://" + strings.ToLower(u.Host), true
}

// Secrets are bounded, and a configured file takes precedence over the environment.
func cnySecret(name string) ([]byte, error) {
	if path := os.Getenv(name + "_FILE"); path != "" {
		if os.Getenv(name) != "" {
			return nil, errCNYGateway
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, errCNYGateway
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() > 16384 || (runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0) {
			return nil, errCNYGateway
		}
		raw, err := io.ReadAll(io.LimitReader(f, 16385))
		if err != nil || len(raw) > 16384 {
			return nil, errCNYGateway
		}
		return raw, nil
	}
	raw := os.Getenv(name)
	if len(raw) > 16384 {
		return nil, errCNYGateway
	}
	return []byte(raw), nil
}

func cnyKeyDER(raw []byte) ([]byte, error) {
	raw = []byte(strings.TrimSpace(string(raw)))
	if b, rest := pem.Decode(raw); b != nil {
		if len(strings.TrimSpace(string(rest))) != 0 || len(b.Headers) != 0 {
			return nil, errCNYGateway
		}
		return b.Bytes, nil
	}
	return base64.StdEncoding.DecodeString(string(raw))
}

func cnyPrivate(raw []byte) (*rsa.PrivateKey, error) {
	der, err := cnyKeyDER(raw)
	if err != nil {
		return nil, errCNYGateway
	}
	key, err := x509.ParsePKCS1PrivateKey(der)
	if err != nil {
		parsed, e := x509.ParsePKCS8PrivateKey(der)
		if e != nil {
			return nil, errCNYGateway
		}
		key, _ = parsed.(*rsa.PrivateKey)
	}
	if key == nil || key.N.BitLen() < 2048 || key.N.BitLen() > 4096 || key.Validate() != nil {
		return nil, errCNYGateway
	}
	return key, nil
}

func cnyPublic(raw []byte) (*rsa.PublicKey, error) {
	der, err := cnyKeyDER(raw)
	if err != nil {
		return nil, errCNYGateway
	}
	parsed, err := x509.ParsePKIXPublicKey(der)
	key, _ := parsed.(*rsa.PublicKey)
	if err != nil || key == nil || key.N.BitLen() < 2048 || key.N.BitLen() > 4096 || key.E < 3 {
		return nil, errCNYGateway
	}
	return key, nil
}

func publicCNYIP(ip net.IP) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return false
	}
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1]&0xc0 == 64 {
		return false
	}
	return true
}

var cnyRSAHTTPClient = func() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || !validCNYHost(host) {
			return nil, errCNYGateway
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, errCNYGateway
		}
		for _, ip := range ips {
			if !publicCNYIP(ip.IP) {
				return nil, errCNYGateway
			}
		}
		for _, ip := range ips {
			c, e := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if e == nil {
				return c, nil
			}
		}
		return nil, errCNYGateway
	}
	return &http.Client{Timeout: 12 * time.Second, Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}()

func loadCNYRSA(prefix, origin string) (CNYGateway, bool) {
	origin, ok := cnyGatewayOrigin(origin)
	g := CNYGateway{MerchantNo: os.Getenv(prefix + "MERCHANT"), AppID: os.Getenv(prefix + "APP"),
		checkoutHost: os.Getenv(prefix + "CHECKOUT_HOST"), callbackOrigin: os.Getenv(prefix + "CALLBACK_ORIGIN"), client: cnyRSAHTTPClient}
	method := os.Getenv(prefix + "GATEWAY_METHOD")
	if method == "" {
		method = "web"
	}
	if !ok || !model.ValidCNYPaymentID(g.MerchantNo) || !model.ValidCNYPaymentID(g.AppID) ||
		strings.Trim(g.AppID, "0123456789") != "" || !validCNYCheckoutHosts(g.checkoutHost) ||
		(g.callbackOrigin != "https://ztapi.vip" && g.callbackOrigin != "https://cny-test.ztapi.vip") ||
		(method != "web" && method != "jump") {
		return CNYGateway{}, false
	}
	priv, err := cnySecret(prefix + "RSA_PRIVATE_KEY")
	pub, pubErr := cnySecret(prefix + "RSA_PLATFORM_PUBLIC_KEY")
	if err != nil || pubErr != nil {
		return CNYGateway{}, false
	}
	private, err := cnyPrivate(priv)
	platform, pubErr := cnyPublic(pub)
	if err != nil || pubErr != nil {
		return CNYGateway{}, false
	}
	g.rsa = &cnyRSAConfig{origin: origin, method: method, private: private, platform: platform}
	return g, true
}

// Only the newly configured provider may create new orders.
func (g CNYGateway) SupportsMethod(method string) bool {
	if g.rsa != nil {
		return method == "alipay"
	}
	return method == "alipay" || method == "wxpay"
}

func cnyRSAString(fields map[string]string) string {
	keys := make([]string, 0, len(fields))
	for k, v := range fields {
		if k != "sign" && k != "sign_type" && v != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+fields[k])
	}
	return strings.Join(parts, "&")
}

func cnyRSASign(fields map[string]string, key *rsa.PrivateKey) (string, error) {
	if key == nil {
		return "", errCNYGateway
	}
	h := sha256.Sum256([]byte(cnyRSAString(fields)))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, h[:])
	if err != nil {
		return "", errCNYGateway
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

func cnyRSAVerify(fields map[string]string, key *rsa.PublicKey) bool {
	if key == nil || fields["sign"] == "" {
		return false
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(fields["sign"])
	if err != nil {
		return false
	}
	h := sha256.Sum256([]byte(cnyRSAString(fields)))
	return rsa.VerifyPKCS1v15(key, crypto.SHA256, h[:], sig) == nil
}

func cnyHasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

// The signing format is a concatenation, not URL-encoding. Reject delimiter
// injection in notice and query fields; checkout URLs may contain query delimiters.
func cnyRSAScalarFields(reply map[string]json.RawMessage, checkout bool) (map[string]string, error) {
	fields := make(map[string]string, len(reply))
	for k, v := range reply {
		if !cnyFieldName.MatchString(k) {
			return nil, errCNYGateway
		}
		if string(v) == "null" {
			continue
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			var n json.Number
			if err := json.Unmarshal(v, &n); err != nil || n == "" {
				return nil, errCNYGateway
			}
			s = n.String()
		}
		if cnyHasControl(s) || (k != "sign" && !(checkout && k == "pay_info") && strings.ContainsAny(s, "&=")) {
			return nil, errCNYGateway
		}
		fields[k] = s
	}
	return fields, nil
}

func (g CNYGateway) rsaRequest(ctx context.Context, path string, fields map[string]string, checkout bool) (map[string]json.RawMessage, error) {
	fields["sign_type"] = "RSA"
	fields["timestamp"] = strconv.FormatInt(time.Now().Unix(), 10)
	sign, err := cnyRSASign(fields, g.rsa.private)
	if err != nil {
		return nil, errCNYGateway
	}
	fields["sign"] = sign
	form := url.Values{}
	for k, v := range fields {
		form.Set(k, v)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.rsa.origin+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, errCNYGateway
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reply, err := g.readCNYReply(req)
	if err != nil || string(reply["code"]) != "0" {
		return nil, errCNYGateway
	}
	signed, err := cnyRSAScalarFields(reply, checkout)
	if err != nil || (signed["sign_type"] != "" && signed["sign_type"] != "RSA") || !cnyRSAVerify(signed, g.rsa.platform) {
		return nil, errCNYGateway
	}
	if !checkout || signed["timestamp"] != "" {
		ts, e := strconv.ParseInt(signed["timestamp"], 10, 64)
		now := time.Now().Unix()
		if e != nil || !cnyDigits.MatchString(signed["timestamp"]) || ts < now-300 || ts > now+300 {
			return nil, errCNYGateway
		}
	}
	return reply, nil
}

func (g CNYGateway) createRSA(ctx context.Context, order model.CNYTopUpOrder, clientIP string) (CNYCheckout, error) {
	if !g.SupportsMethod(order.Method) {
		return CNYCheckout{}, errCNYGateway
	}
	fields := map[string]string{"pid": g.AppID, "method": g.rsa.method, "device": "pc", "type": order.Method,
		"out_trade_no": order.OrderNo, "notify_url": g.callbackOrigin + "/api/payment/cny/notify",
		"return_url": g.callbackOrigin + "/console/wallet", "name": "ZTAPI service credit",
		"money": decimal.New(order.PayFen, -2).StringFixed(2), "clientip": clientIP, "param": order.OrderNo}
	reply, err := g.rsaRequest(ctx, "/api/pay/create", fields, true)
	if err != nil {
		return CNYCheckout{}, err
	}
	for k, v := range map[string]string{"pid": g.AppID, "out_trade_no": order.OrderNo, "type": order.Method, "param": order.OrderNo} {
		if raw, ok := reply[k]; ok && cnyReplyIdentity(raw) != v {
			return CNYCheckout{}, errCNYGateway
		}
	}
	if raw, ok := reply["money"]; ok {
		fen, e := model.ParseCNYAmountFen(cnyReplyString(raw))
		if e != nil || fen != order.PayFen {
			return CNYCheckout{}, errCNYGateway
		}
	}
	out := CNYCheckout{TradeNo: cnyReplyString(reply["trade_no"])}
	info := cnyReplyString(reply["pay_info"])
	if !model.ValidCNYPaymentID(out.TradeNo) || !g.validCheckoutURL(info) {
		return CNYCheckout{}, errCNYGateway
	}
	switch cnyReplyString(reply["pay_type"]) {
	case "jump":
		out.URL = info
	case "qrcode":
		out.QRCode = info
	default:
		return CNYCheckout{}, errCNYGateway
	}
	return out, nil
}

func (g CNYGateway) decodeRSANotice(raw []byte) (CNYPaymentNotice, error) {
	if len(raw) == 0 || len(raw) > 8192 {
		return CNYPaymentNotice{}, errCNYGateway
	}
	q, err := url.ParseQuery(string(raw))
	if err != nil {
		return CNYPaymentNotice{}, errCNYGateway
	}
	fields := make(map[string]string, len(q))
	for k, v := range q {
		if !cnyFieldName.MatchString(k) || len(v) != 1 || cnyHasControl(v[0]) ||
			(k != "sign" && strings.ContainsAny(v[0], "&=")) {
			return CNYPaymentNotice{}, errCNYGateway
		}
		fields[k] = v[0]
	}
	if fields["sign_type"] != "RSA" || !cnyRSAVerify(fields, g.rsa.platform) {
		return CNYPaymentNotice{}, errCNYGateway
	}
	fen, err := model.ParseCNYAmountFen(fields["money"])
	status, method := fields["trade_status"], fields["type"]
	if err != nil || !model.ValidCNYPaymentID(fields["trade_no"]) || !model.ValidCNYPaymentID(fields["out_trade_no"]) ||
		fields["pid"] != g.AppID || (fields["param"] != "" && fields["param"] != fields["out_trade_no"]) ||
		!g.SupportsMethod(method) || (status != CNYTradeSuccess && status != CNYTradeRefund && status != "TRADE_PENDING" && status != "TRADE_ERROR") {
		return CNYPaymentNotice{}, errCNYGateway
	}
	return CNYPaymentNotice{status: status, evidence: model.CNYPaymentEvidence{MerchantNo: g.MerchantNo, AppID: g.AppID,
		TradeNo: fields["trade_no"], OrderNo: fields["out_trade_no"], Method: method, OrderFen: fen, PaidFen: fen}}, nil
}

func (g CNYGateway) verifyRSAPaid(ctx context.Context, notice CNYPaymentNotice) error {
	e := notice.Evidence()
	if notice.Status() != CNYTradeSuccess || g.client == nil || e.MerchantNo != g.MerchantNo || e.AppID != g.AppID ||
		!g.SupportsMethod(e.Method) || !model.ValidCNYPaymentID(e.OrderNo) || !model.ValidCNYPaymentID(e.TradeNo) ||
		e.OrderFen <= 0 || e.OrderFen != e.PaidFen {
		return errCNYGateway
	}
	reply, err := g.rsaRequest(ctx, "/api/pay/query", map[string]string{"pid": g.AppID, "out_trade_no": e.OrderNo}, false)
	if err != nil {
		return err
	}
	fen, err := model.ParseCNYAmountFen(cnyReplyString(reply["money"]))
	if err != nil || fen != e.PaidFen || string(reply["status"]) != "1" || cnyReplyIdentity(reply["pid"]) != g.AppID ||
		cnyReplyString(reply["out_trade_no"]) != e.OrderNo || cnyReplyString(reply["trade_no"]) != e.TradeNo ||
		cnyReplyString(reply["type"]) != e.Method {
		return errCNYGateway
	}
	if raw, ok := reply["refundmoney"]; ok && string(raw) != "null" {
		val := cnyReplyString(raw)
		if val == "" {
			val = string(raw)
		}
		d, err := decimal.NewFromString(val)
		if err != nil || !d.IsZero() {
			return errCNYGateway
		}
	}
	if raw, ok := reply["param"]; ok && string(raw) != "null" {
		if p := cnyReplyString(raw); p != "" && p != e.OrderNo {
			return errCNYGateway
		}
	}
	return nil
}
