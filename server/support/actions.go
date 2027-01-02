package support

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/support/bridgeapi"
)

type ActionClient interface {
	ExecuteAction(context.Context, bridgeapi.ActionRequest) (bridgeapi.ActionResult, error)
}

type supportActionClient struct {
	endpoint string
	secret   []byte
	http     *http.Client
}

func (c *supportActionClient) String() string   { return "SupportActionClient{credentials:hidden}" }
func (c *supportActionClient) GoString() string { return c.String() }

func NewSupportActionClient(endpoint, path string) (ActionClient, error) {
	if endpoint == "" && path == "" {
		return nil, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.Port() != "3000" || u.User != nil || u.Fragment != "" ||
		u.RawQuery != "" || u.RawPath != "" || u.Path != bridgeapi.ActionsPath || u.Hostname() == "" {
		return nil, errors.New("invalid internal support action endpoint")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("support action secret unavailable")
	}
	defer f.Close()
	secret, err := io.ReadAll(io.LimitReader(f, 33))
	if err != nil || len(secret) != 32 || bytes.Equal(secret, make([]byte, 32)) {
		return nil, errors.New("invalid support action secret")
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.DialContext = supportActionPrivateDial
	return &supportActionClient{endpoint: endpoint, secret: secret, http: &http.Client{
		Transport: t, Timeout: 22 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func supportActionPrivateDial(ctx context.Context, network, target string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return nil, errors.New("support action private peer unavailable")
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, errors.New("support action private peer unavailable")
	}
	for _, addr := range ips {
		if !addr.IP.IsPrivate() || addr.Zone != "" {
			return nil, errors.New("support action requires a private peer")
		}
	}
	dial := net.Dialer{Timeout: 3 * time.Second}
	for _, addr := range ips {
		if conn, err := dial.DialContext(ctx, network, net.JoinHostPort(addr.IP.String(), port)); err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("support action private peer unavailable")
}

func (c *supportActionClient) ExecuteAction(ctx context.Context, action bridgeapi.ActionRequest) (bridgeapi.ActionResult, error) {
	var result bridgeapi.ActionResult
	if !action.Valid() {
		return result, ErrConflict
	}
	raw, err := common.Marshal(action)
	if err != nil {
		return result, ErrConflict
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return result, errors.New("support action nonce unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(raw))
	if err != nil {
		return result, errors.New("support action unavailable")
	}
	stamp, token := strconv.FormatInt(time.Now().Unix(), 10), hex.EncodeToString(nonce[:])
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(bridgeapi.HeaderTimestamp, stamp)
	req.Header.Set(bridgeapi.HeaderNonce, token)
	req.Header.Set(bridgeapi.HeaderSignature, bridgeapi.Signature(c.secret, stamp, token, http.MethodPost, bridgeapi.ActionsPath, raw))
	client := *c.http
	limit := bridgeapi.MaxActionBody
	if action.Action == bridgeapi.AI {
		req.Header.Set(bridgeapi.AIHeader, bridgeapi.AI)
		client.Timeout = bridgeapi.AITimeout()
		limit = bridgeapi.MaxAIReply
		if len(raw) > bridgeapi.MaxAIMediaActionBody {
			return result, ErrConflict
		}
	}
	res, err := client.Do(req)
	if err != nil {
		return result, errors.New("support action unavailable")
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, int64(limit+1)))
	if err != nil || res.StatusCode != http.StatusOK || len(body) > limit ||
		common.RejectDuplicateJsonObjectMembers(bytes.NewReader(body)) != nil || common.DecodeJsonStrict(bytes.NewReader(body), &result) != nil {
		return bridgeapi.ActionResult{}, errors.New("support action unavailable")
	}
	return result, nil
}

var actionReplyModel = regexp.MustCompile(`^zt-[a-z0-9][a-z0-9.-]{0,125}$`)

const actionUnavailable = "即时核查暂不可用。未确认入账或扣费结果，请稍后重查或联系站内客服。"

// FormatSupportActionReply does not include any backend-supplied free text.
func FormatSupportActionReply(action bridgeapi.ActionRequest, result bridgeapi.ActionResult, escalated bool) string {
	if !action.Valid() {
		return actionUnavailable
	}
	if action.Action == bridgeapi.CheckUSDTTransaction {
		masked := action.ID[:8] + "..." + action.ID[len(action.ID)-6:]
		switch result.State {
		case "credited":
			return "波场交易 " + masked + " 已匹配到系统入账记录，请登录控制台刷新余额查看。"
		case "confirming":
			return "已在平台收款地址检测到交易 " + masked + "，尚在等待链上确认或系统入账，请稍后刷新。"
		case "unmatched_on_receiving_address":
			reply := "已在平台收款地址查到交易 " + masked + "，但未匹配有效订单。请核对订单专属小数尾数和有效期，勿重复转账。"
			if escalated {
				return reply + " 已登记给负责人核查。"
			}
			return reply + " 请联系站内客服核查。"
		case "not_found":
			return "平台收款地址近 48 小时内暂未查到交易 " + masked + "。请核对 TRC20 网络和收款地址；若刚提币，可稍后再查。"
		default:
			return actionUnavailable
		}
	}
	if result.State == "not_found" {
		return "没有可核实的公开请求记录。请登录控制台查看本人请求。"
	}
	d := result.Diagnosis
	if d == nil || !actionReplyModel.MatchString(d.Model) {
		return actionUnavailable
	}
	at, err := time.Parse(time.RFC3339, d.Time)
	if err != nil {
		return actionUnavailable
	}
	httpStatus := "未知"
	if d.HTTPStatus >= 100 && d.HTTPStatus <= 599 {
		httpStatus = strconv.Itoa(d.HTTPStatus)
	}
	summary := fmt.Sprintf("公开请求状态：模型 %s；时间 %s（北京时间）；HTTP %s；结算：", d.Model, at.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05"), httpStatus)
	switch result.State {
	case "settled_now":
		return summary + "已即时核对用量并按原价结算；如有多余预留，差额已退回。请刷新查看。"
	case "released_now":
		return summary + "已核实符合零扣费释放条件，原冻结预留已全额退回。请刷新查看。"
	case "settled":
		return summary + "此前已结算。"
	case "released":
		return summary + "此前已释放。"
	case "still_pending":
		if escalated {
			return summary + "暂未取得足够凭证，仍保留预留，已登记给负责人核查。"
		}
		return summary + "暂未取得足够凭证，仍保留预留，可联系站内客服核查。"
	default:
		return actionUnavailable
	}
}
