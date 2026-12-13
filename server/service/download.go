package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

const (
	remoteMediaMaxTimeout = 15 * time.Second
	remoteMediaMaxBytes   = 20 * 1024 * 1024
)

var errRemoteMediaTooLarge = errors.New("remote media exceeds the download size limit")

func remoteMediaDownloadSize() int64 {
	configured := constant.MaxFileDownloadMB
	if configured > 0 && configured < remoteMediaMaxBytes/(1024*1024) {
		return int64(configured) * 1024 * 1024
	}
	return remoteMediaMaxBytes
}

// WorkerRequest Worker请求的数据结构
type WorkerRequest struct {
	URL     string            `json:"url"`
	Key     string            `json:"key"`
	Method  string            `json:"method,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    json.RawMessage   `json:"body,omitempty"`
}

// DoWorkerRequest 通过Worker发送请求
func DoWorkerRequest(req *WorkerRequest) (*http.Response, error) {
	if !system_setting.EnableWorker() {
		return nil, fmt.Errorf("worker not enabled")
	}
	if !system_setting.WorkerAllowHttpImageRequestEnabled && !strings.HasPrefix(req.URL, "https") {
		return nil, fmt.Errorf("only support https url")
	}

	// SSRF防护：验证请求URL
	fetchSetting := system_setting.GetFetchSetting()
	if err := common.ValidateURLWithFetchSetting(req.URL, fetchSetting.EnableSSRFProtection, fetchSetting.AllowPrivateIp, fetchSetting.DomainFilterMode, fetchSetting.IpFilterMode, fetchSetting.DomainList, fetchSetting.IpList, fetchSetting.AllowedPorts, fetchSetting.ApplyIPFilterForDomain); err != nil {
		return nil, fmt.Errorf("request reject: %v", err)
	}

	workerUrl := system_setting.WorkerUrl
	if !strings.HasSuffix(workerUrl, "/") {
		workerUrl += "/"
	}

	// 序列化worker请求数据
	workerPayload, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal worker payload: %v", err)
	}

	return GetHttpClient().Post(workerUrl, "application/json", bytes.NewBuffer(workerPayload))
}

func DoDownloadRequest(originURL string, reason ...string) (*http.Response, error) {
	return downloadRemoteMedia(context.Background(), originURL, time.Duration(common.RelayTimeout)*time.Second, reason...)
}

func downloadRemoteMedia(ctx context.Context, originURL string, timeout time.Duration, reason ...string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, originURL, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid remote media URL")
	}
	policy := remoteMediaPolicy{
		FetchSetting: *system_setting.GetFetchSetting(),
		httpsOnly:    system_setting.EnableWorker() && !system_setting.WorkerAllowHttpImageRequestEnabled,
	}
	if err := policy.checkURL(req.URL); err != nil {
		return nil, fmt.Errorf("remote media request rejected: %w", err)
	}
	if common.DebugEnabled {
		common.SysLog(fmt.Sprintf("downloading remote media, reason: %s", strings.Join(reason, ", ")))
	}
	if timeout <= 0 || timeout > remoteMediaMaxTimeout {
		timeout = remoteMediaMaxTimeout
	}
	// An external worker would resolve the media URL outside the guarded transport.
	resp, err := newRemoteMediaClient(policy, timeout).Do(req)
	if err != nil {
		// net/http errors can include the original URL or an untrusted redirect Location.
		var netErr net.Error
		switch {
		case errors.Is(err, context.Canceled):
			return nil, context.Canceled
		case errors.As(err, &netErr) && netErr.Timeout():
			return nil, fmt.Errorf("remote media request timed out: %w", context.DeadlineExceeded)
		default:
			return nil, fmt.Errorf("remote media connection or redirect failed")
		}
	}
	maxSize := remoteMediaDownloadSize()
	if resp.ContentLength > maxSize {
		resp.Body.Close()
		return nil, errRemoteMediaTooLarge
	}
	resp.Body = &cappedRemoteMediaBody{ReadCloser: resp.Body, remaining: maxSize}
	return resp, nil
}

type cappedRemoteMediaBody struct {
	io.ReadCloser
	remaining int64
}

func (body *cappedRemoteMediaBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if body.remaining == 0 {
		var probe [1]byte
		if n, err := body.ReadCloser.Read(probe[:]); n != 0 {
			return 0, errRemoteMediaTooLarge
		} else {
			return 0, err
		}
	}
	p = p[:min(int64(len(p)), body.remaining)]
	n, err := body.ReadCloser.Read(p)
	body.remaining -= int64(n)
	return n, err
}
