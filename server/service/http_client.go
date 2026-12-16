package service

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"golang.org/x/net/idna"
	"golang.org/x/net/proxy"
)

var (
	httpClient      *http.Client
	proxyClientLock sync.Mutex
	proxyClients    = make(map[string]*http.Client)
)

func checkRedirect(req *http.Request, via []*http.Request) error {
	fetchSetting := system_setting.GetFetchSetting()
	urlStr := req.URL.String()
	if err := common.ValidateURLWithFetchSetting(urlStr, fetchSetting.EnableSSRFProtection, fetchSetting.AllowPrivateIp, fetchSetting.DomainFilterMode, fetchSetting.IpFilterMode, fetchSetting.DomainList, fetchSetting.IpList, fetchSetting.AllowedPorts, fetchSetting.ApplyIPFilterForDomain); err != nil {
		return fmt.Errorf("redirect to %s blocked: %v", urlStr, err)
	}
	if len(via) >= 10 {
		return fmt.Errorf("stopped after 10 redirects")
	}
	return nil
}

type remoteMediaPolicy struct {
	system_setting.FetchSetting
	httpsOnly bool
}

func (p remoteMediaPolicy) checkURL(u *url.URL) error {
	if (u.Scheme != "https" && u.Scheme != "http") || u.Opaque != "" || u.User != nil || u.Hostname() == "" {
		return fmt.Errorf("remote media requires an HTTP(S) URL without userinfo")
	}
	if p.httpsOnly && u.Scheme != "https" {
		return fmt.Errorf("remote media requires HTTPS")
	}
	if port := u.Port(); port != "" || strings.HasSuffix(u.Host, ":") {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("invalid remote media port")
		}
	}

	// Normalize only the policy copy. Keep the original request authority for TLS and HTTP.
	policyURL := url.URL{Scheme: u.Scheme}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if !isPublicRemoteMediaIP(ip) {
			return fmt.Errorf("remote media address is not public unicast")
		}
		host = ip.Unmap().String()
	} else {
		host, err = idna.Lookup.ToASCII(host)
		if err != nil {
			return fmt.Errorf("invalid remote media hostname: %w", err)
		}
		host = strings.TrimSuffix(host, ".")
		if host == "" {
			return fmt.Errorf("missing remote media hostname")
		}
	}
	if port := u.Port(); port != "" {
		policyURL.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		policyURL.Host = "[" + host + "]"
	} else {
		policyURL.Host = host
	}

	var domains, ips []string
	if p.EnableSSRFProtection {
		domains, ips = p.DomainList, p.IpList
	}
	// The shared validator checks URL rules without DNS. DNS answers are checked at dial time.
	return common.ValidateURLWithFetchSetting(policyURL.String(), true, false,
		p.EnableSSRFProtection && p.DomainFilterMode, p.EnableSSRFProtection && p.IpFilterMode,
		domains, ips, p.AllowedPorts, false)
}

var (
	remoteMediaIPv6Unicast = netip.MustParsePrefix("2000::/3")
	remoteMediaIPv6SixTo4  = netip.MustParsePrefix("2002::/16")
	remoteMediaIPv6Docs    = netip.MustParsePrefix("3fff::/20")
)

func isPublicRemoteMediaIP(addr netip.Addr) bool {
	if addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || (addr.Is6() && (!remoteMediaIPv6Unicast.Contains(addr) ||
		remoteMediaIPv6SixTo4.Contains(addr) || remoteMediaIPv6Docs.Contains(addr))) {
		return false
	}
	return (&common.SSRFProtection{}).IsIPAccessAllowed(addr.AsSlice())
}

func (p remoteMediaPolicy) checkAddresses(addrs []netip.Addr, applyIPFilter bool) error {
	if len(addrs) == 0 {
		return fmt.Errorf("no addresses found for remote media host")
	}
	filter := common.SSRFProtection{IpFilterMode: p.IpFilterMode, IpList: p.IpList}
	for _, addr := range addrs {
		if !isPublicRemoteMediaIP(addr) {
			return fmt.Errorf("remote media address is not public unicast")
		}
		if p.EnableSSRFProtection && applyIPFilter && !filter.IsIPAccessAllowed(addr.Unmap().AsSlice()) {
			return fmt.Errorf("remote media address blocked by IP filter")
		}
	}
	return nil
}

func (p remoteMediaPolicy) dialContext(
	lookup func(context.Context, string, string) ([]netip.Addr, error),
	dial func(context.Context, string, string) (net.Conn, error),
) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		// net/http can detach the dial from request cancellation; bound DNS and all dial attempts.
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		var addrs []netip.Addr
		literal, parseErr := netip.ParseAddr(host)
		if parseErr == nil {
			addrs = []netip.Addr{literal}
		} else {
			addrs, err = lookup(ctx, "ip", host)
			if err != nil {
				return nil, fmt.Errorf("remote media DNS lookup failed: %w", err)
			}
		}
		if err := p.checkAddresses(addrs, parseErr == nil || p.ApplyIPFilterForDomain); err != nil {
			return nil, err
		}
		for _, addr := range addrs {
			conn, err := dial(ctx, network, net.JoinHostPort(addr.Unmap().String(), port))
			if err == nil {
				return conn, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		return nil, fmt.Errorf("could not connect to any approved remote media address")
	}
}

func newRemoteMediaClient(p remoteMediaPolicy, timeout time.Duration) *http.Client {
	resolver := &net.Resolver{PreferGo: true, StrictErrors: true}
	dialer := &net.Dialer{}
	return &http.Client{
		Transport: &http.Transport{
			// Dial anew for each hop; never use the relay's proxy or insecure TLS setting.
			DialContext:         p.dialContext(resolver.LookupNetIP, dialer.DialContext),
			DisableKeepAlives:   true,
			TLSHandshakeTimeout: 10 * time.Second,
		},
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			return p.checkURL(req.URL)
		},
	}
}

func InitHttpClient() {
	transport := &http.Transport{
		MaxIdleConns:        common.RelayMaxIdleConns,
		MaxIdleConnsPerHost: common.RelayMaxIdleConnsPerHost,
		IdleConnTimeout:     time.Duration(common.RelayIdleConnTimeout) * time.Second,
		ForceAttemptHTTP2:   true,
		Proxy:               http.ProxyFromEnvironment, // Support HTTP_PROXY, HTTPS_PROXY, NO_PROXY env vars
	}
	if common.TLSInsecureSkipVerify {
		transport.TLSClientConfig = common.InsecureTLSConfig
	}

	if common.RelayTimeout == 0 {
		httpClient = &http.Client{
			Transport:     transport,
			CheckRedirect: checkRedirect,
		}
	} else {
		httpClient = &http.Client{
			Transport:     transport,
			Timeout:       time.Duration(common.RelayTimeout) * time.Second,
			CheckRedirect: checkRedirect,
		}
	}
}

func GetHttpClient() *http.Client {
	return httpClient
}

// GetHttpClientWithProxy returns the default client or a proxy-enabled one when proxyURL is provided.
func GetHttpClientWithProxy(proxyURL string) (*http.Client, error) {
	if proxyURL == "" {
		return GetHttpClient(), nil
	}
	return NewProxyHttpClient(proxyURL)
}

// ResetProxyClientCache 清空代理客户端缓存，确保下次使用时重新初始化
func ResetProxyClientCache() {
	proxyClientLock.Lock()
	defer proxyClientLock.Unlock()
	for _, client := range proxyClients {
		if transport, ok := client.Transport.(*http.Transport); ok && transport != nil {
			transport.CloseIdleConnections()
		}
	}
	for _, transport := range qianxingHTTP1Pools {
		transport.CloseIdleConnections()
	}
	clear(qianxingHTTP1Pools)
	proxyClients = make(map[string]*http.Client)
}

// NewProxyHttpClient 创建支持代理的 HTTP 客户端
func NewProxyHttpClient(proxyURL string) (*http.Client, error) {
	if proxyURL == "" {
		if client := GetHttpClient(); client != nil {
			return client, nil
		}
		return http.DefaultClient, nil
	}

	proxyClientLock.Lock()
	if client, ok := proxyClients[proxyURL]; ok {
		proxyClientLock.Unlock()
		return client, nil
	}
	proxyClientLock.Unlock()

	parsedURL, err := url.Parse(proxyURL)
	if err != nil {
		return nil, err
	}

	switch parsedURL.Scheme {
	case "http", "https":
		transport := &http.Transport{
			MaxIdleConns:        common.RelayMaxIdleConns,
			MaxIdleConnsPerHost: common.RelayMaxIdleConnsPerHost,
			IdleConnTimeout:     time.Duration(common.RelayIdleConnTimeout) * time.Second,
			ForceAttemptHTTP2:   true,
			Proxy:               http.ProxyURL(parsedURL),
		}
		if common.TLSInsecureSkipVerify {
			transport.TLSClientConfig = common.InsecureTLSConfig
		}
		client := &http.Client{
			Transport:     transport,
			CheckRedirect: checkRedirect,
		}
		client.Timeout = time.Duration(common.RelayTimeout) * time.Second
		proxyClientLock.Lock()
		proxyClients[proxyURL] = client
		proxyClientLock.Unlock()
		return client, nil

	case "socks5", "socks5h":
		// 获取认证信息
		var auth *proxy.Auth
		if parsedURL.User != nil {
			auth = &proxy.Auth{
				User:     parsedURL.User.Username(),
				Password: "",
			}
			if password, ok := parsedURL.User.Password(); ok {
				auth.Password = password
			}
		}

		// 创建 SOCKS5 代理拨号器
		// proxy.SOCKS5 使用 tcp 参数，所有 TCP 连接包括 DNS 查询都将通过代理进行。行为与 socks5h 相同
		dialer, err := proxy.SOCKS5("tcp", parsedURL.Host, auth, proxy.Direct)
		if err != nil {
			return nil, err
		}

		transport := &http.Transport{
			MaxIdleConns:        common.RelayMaxIdleConns,
			MaxIdleConnsPerHost: common.RelayMaxIdleConnsPerHost,
			IdleConnTimeout:     time.Duration(common.RelayIdleConnTimeout) * time.Second,
			ForceAttemptHTTP2:   true,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return dialer.Dial(network, addr)
			},
		}
		if common.TLSInsecureSkipVerify {
			transport.TLSClientConfig = common.InsecureTLSConfig
		}

		client := &http.Client{Transport: transport, CheckRedirect: checkRedirect}
		client.Timeout = time.Duration(common.RelayTimeout) * time.Second
		proxyClientLock.Lock()
		proxyClients[proxyURL] = client
		proxyClientLock.Unlock()
		return client, nil

	default:
		return nil, fmt.Errorf("unsupported proxy scheme: %s, must be http, https, socks5 or socks5h", parsedURL.Scheme)
	}
}
