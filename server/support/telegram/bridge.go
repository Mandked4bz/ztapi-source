// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/support/bridgeapi"
)

const bridgeEndpoint = "http://ztapi-support-20261102:3012" + bridgeapi.Path

type BridgeClient struct {
	endpoint string
	secret   []byte
	http     *http.Client
}

func NewBridgeClient(endpoint string, secret []byte, client *http.Client) (*BridgeClient, error) {
	u, err := url.Parse(endpoint)
	allowed := false
	switch endpoint {
	case bridgeEndpoint, "http://ztapi-support-experience-20261102:3012" + bridgeapi.Path, "http://ztapi-support-experience-20261102-candidate:3012" + bridgeapi.Path,
		"http://ztapi-support-gray-20261206:3012" + bridgeapi.Path, "http://ztapi-support-gray-20261206-candidate:3012" + bridgeapi.Path:
		allowed = true
	}
	if err != nil || !allowed || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(secret) != 32 {
		return nil, errors.New("invalid internal Telegram bridge configuration")
	}
	c := http.Client{}
	if client != nil {
		c = *client
	}
	c.Jar = nil
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if c.Timeout <= 0 || c.Timeout > 25*time.Second {
		c.Timeout = 25 * time.Second
	}
	if c.Transport == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		c.Transport = transport
	}
	return &BridgeClient{endpoint: endpoint, secret: append([]byte(nil), secret...), http: &c}, nil
}

func (c BridgeClient) String() string   { return "TelegramBridgeClient{credentials:hidden}" }
func (c BridgeClient) GoString() string { return c.String() }

func (c *BridgeClient) Execute(ctx context.Context, request bridgeapi.Request) (bridgeapi.Result, error) {
	var result bridgeapi.Result
	if err := ctx.Err(); err != nil {
		return result, err
	}
	limit, reply := 16384, 65536
	switch request.Action {
	case bridgeapi.AI:
		if !bridgeapi.AIEnabled() || request.AI == nil || !request.AI.Valid() {
			return result, errors.New("AI disabled")
		}
		limit, reply = bridgeapi.MaxAIMediaActionBody, bridgeapi.MaxAIReply
	case "claim_binding", "binding_status", "recent_requests", "diagnose", "create_ticket", "poll_notifications", "ack_notification", "authorize_notification",
		"public_model_health", "public_diagnose_request", "private_account_snapshot", bridgeapi.ReconcileRequest, bridgeapi.CheckUSDTTransaction:
	default:
		return result, errors.New("Telegram bridge action rejected")
	}
	raw, err := common.Marshal(request)
	if err != nil || len(raw) > limit {
		return result, errors.New("Telegram bridge request rejected")
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return result, errors.New("Telegram bridge nonce unavailable")
	}
	timestamp, nonceText := strconv.FormatInt(time.Now().Unix(), 10), hex.EncodeToString(nonce[:])
	timeout := 5 * time.Second
	if request.Action == bridgeapi.ReconcileRequest || request.Action == bridgeapi.CheckUSDTTransaction {
		timeout = 25 * time.Second
	}
	client := *c.http
	if request.Action == bridgeapi.AI {
		timeout = bridgeapi.AITimeout() + 5*time.Second
		client.Timeout = timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(raw))
	if err != nil {
		return result, errors.New("Telegram bridge request unavailable")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(bridgeapi.HeaderTimestamp, timestamp)
	req.Header.Set(bridgeapi.HeaderNonce, nonceText)
	req.Header.Set(bridgeapi.HeaderSignature, bridgeapi.Signature(c.secret, timestamp, nonceText, http.MethodPost, bridgeapi.Path, raw))
	if request.Action == bridgeapi.AI {
		req.Header.Set(bridgeapi.AIHeader, bridgeapi.AI)
	}
	res, err := client.Do(req)
	if err != nil {
		return result, errors.New("Telegram bridge temporarily unavailable")
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, int64(reply+1)))
	var envelope bridgeapi.Response
	if err != nil || len(body) > reply || res.StatusCode != http.StatusOK || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(body)) != nil || common.DecodeJsonStrict(bytes.NewReader(body), &envelope) != nil || !envelope.Success {
		return result, errors.New("Telegram bridge response unavailable")
	}
	return envelope.Data, nil
}
