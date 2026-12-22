package api

import (
	"context"
	"github.com/kiss-kedaya/chanshui/internal/gateway"

	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"

	"sort"
	"strings"
	"sync"
	"time"
)

type boundedTransport struct {
	base http.RoundTripper
	sem  chan struct{}
}
type releasedBody struct {
	io.ReadCloser
	once    sync.Once
	release func()
}

func (b *releasedBody) Close() error {
	err := b.ReadCloser.Close()
	if b.release != nil {
		b.once.Do(b.release)
	}
	return err
}
func (t boundedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.sem != nil {
		select {
		case t.sem <- struct{}{}:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	release := func() {
		if t.sem != nil {
			<-t.sem
		}
	}
	resp, e := t.base.RoundTrip(r)
	if e != nil {
		release()
		return nil, e
	}
	resp.Body = &releasedBody{ReadCloser: resp.Body, release: release}
	return resp, nil
}

var blockedIPPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("::ffff:0:0:0/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:2::/48"),
	netip.MustParsePrefix("2001:10::/28"),
	netip.MustParsePrefix("2001:20::/28"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("fec0::/10"),
}

func publicIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, pfx := range blockedIPPrefixes {
		if pfx.Contains(ip) {
			return false
		}
	}
	return true
}

func isNumericIPv4ShorthandLabel(label string) bool {
	if label == "" {
		return false
	}
	if strings.HasPrefix(label, "0x") {
		if len(label) == 2 {
			return false
		}
		for i := 2; i < len(label); i++ {
			c := label[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(label); i++ {
		if label[i] < '0' || label[i] > '9' {
			return false
		}
	}
	return true
}

func validateOutboundHost(host string, allowPrivate bool) error {
	raw := strings.TrimSpace(host)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return fmt.Errorf("不允许访问本地、内网或保留地址")
	}
	if strings.Contains(raw, "%") {
		if allowPrivate {
			return nil
		}
		return fmt.Errorf("不允许访问本地、内网或保留地址")
	}
	h := strings.TrimSuffix(strings.ToLower(raw), ".")
	if h == "" {
		return fmt.Errorf("不允许访问本地、内网或保留地址")
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		if allowPrivate || publicIP(ip) {
			return nil
		}
		return fmt.Errorf("不允许访问本地、内网或保留地址")
	}
	if len(h) > 253 {
		return fmt.Errorf("接口域名长度超过限制")
	}
	labels := strings.Split(h, ".")
	for _, lb := range labels {
		if lb == "" || len(lb) > 63 {
			return fmt.Errorf("接口域名格式无效")
		}
	}
	if allowPrivate {
		return nil
	}
	if len(labels) < 2 {
		return fmt.Errorf("不允许访问本地、内网或保留地址")
	}
	switch labels[len(labels)-1] {
	case "localhost", "local", "internal", "arpa", "localdomain", "lan", "home", "corp", "intranet":
		return fmt.Errorf("不允许访问本地、内网或保留地址")
	}
	if h == "metadata.goog" || h == "metadata.google.internal" {
		return fmt.Errorf("不允许访问本地、内网或保留地址")
	}
	allNumeric := true
	for _, lb := range labels {
		if !isNumericIPv4ShorthandLabel(lb) {
			allNumeric = false
			break
		}
	}
	if allNumeric {
		return fmt.Errorf("不允许访问本地、内网或保留地址")
	}
	return nil
}

type targetSSRFGuardTransport struct {
	base http.RoundTripper
}

func (t targetSSRFGuardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Hostname()
	if err := validateOutboundHost(host, false); err != nil {
		return nil, err
	}
	if ip, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimSpace(host), ".")); err == nil {
		if !publicIP(ip) {
			return nil, fmt.Errorf("不允许访问本地、内网或保留地址")
		}
	} else {
		ips, err := net.DefaultResolver.LookupNetIP(r.Context(), "ip", host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if !publicIP(ip) {
				return nil, fmt.Errorf("不允许访问本地、内网或保留地址")
			}
		}
	}
	return t.base.RoundTrip(r)
}

func parseProxyPool(raw string) []*url.URL {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';'
	})
	out := make([]*url.URL, 0, len(parts))
	for _, p := range parts {
		entry := strings.TrimSpace(p)
		if entry == "" {
			continue
		}
		u, err := url.Parse(entry)
		if err != nil || u == nil || u.Host == "" {
			continue
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "socks5", "socks5h":
			out = append(out, u)
		}
	}
	return out
}

func blockRedirect(*http.Request, []*http.Request) error {
	return fmt.Errorf("redirect blocked")
}

func (s *Server) initTransport() {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.MaxIdleConns = 256
	tr.MaxIdleConnsPerHost = 64
	tr.MaxConnsPerHost = 64
	tr.ResponseHeaderTimeout = 120 * time.Second
	tr.TLSHandshakeTimeout = 15 * time.Second
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, e := net.SplitHostPort(address)
		if e != nil {
			return nil, e
		}
		if e := validateOutboundHost(host, s.opts.AllowPrivate); e != nil {
			return nil, e
		}
		ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if e != nil {
			return nil, e
		}
		for _, ip := range ips {
			if !s.opts.AllowPrivate && !publicIP(ip) {
				return nil, fmt.Errorf("不允许访问本地、内网或保留地址")
			}
		}
		var last error
		for _, ip := range ips {
			conn, e := (&net.Dialer{Timeout: 12 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if e == nil {
				return conn, nil
			}
			last = e
		}
		return nil, last
	}
	s.transport = tr
	base := http.RoundTripper(tr)
	customHTTP := s.opts.HTTP != nil && s.opts.HTTP.Transport != nil
	if customHTTP {
		base = s.opts.HTTP.Transport
	}
	s.httpClient = &http.Client{Transport: boundedTransport{base: base, sem: s.globalSem}, CheckRedirect: blockRedirect}

	s.proxyTransports = nil
	s.proxyClients = nil
	if customHTTP {
		return
	}
	proxyURLs := parseProxyPool(os.Getenv("CHANSHUI_PROXY_POOL"))
	if len(proxyURLs) == 0 {
		return
	}
	s.proxyTransports = make([]*http.Transport, 0, len(proxyURLs))
	s.proxyClients = make([]*http.Client, 0, len(proxyURLs))
	for _, u := range proxyURLs {
		ptr := http.DefaultTransport.(*http.Transport).Clone()
		ptr.Proxy = http.ProxyURL(u)
		ptr.MaxIdleConns = 256
		ptr.MaxIdleConnsPerHost = 64
		ptr.MaxConnsPerHost = 64
		ptr.ResponseHeaderTimeout = 120 * time.Second
		ptr.TLSHandshakeTimeout = 15 * time.Second
		ptr.DialContext = (&net.Dialer{Timeout: 12 * time.Second, KeepAlive: 30 * time.Second}).DialContext
		var proxyBase http.RoundTripper = ptr
		if !s.opts.AllowPrivate {
			proxyBase = targetSSRFGuardTransport{base: ptr}
		}
		s.proxyTransports = append(s.proxyTransports, ptr)
		s.proxyClients = append(s.proxyClients, &http.Client{
			Transport:     boundedTransport{base: proxyBase, sem: s.globalSem},
			CheckRedirect: blockRedirect,
		})
	}
}
func (s *Server) client(q Request) (gateway.Client, error) {
	baseClient := s.httpClient
	if n := len(s.proxyClients); n > 0 {
		idx := (s.proxyCursor.Add(1) - 1) % uint64(n)
		baseClient = s.proxyClients[idx]
	}
	copy := *baseClient
	copy.Timeout = time.Duration(q.Timeout) * time.Second
	if q.Concurrency > 0 {
		copy.Transport = boundedTransport{base: copy.Transport, sem: make(chan struct{}, q.Concurrency)}
	}
	devID, sessID := gateway.NewClientIdentity()
	return gateway.Client{
		BaseURL: q.BaseURL, Key: q.Key, HTTP: &copy, Mode: q.Protocol, DefaultEffort: "medium",
		ClientDeviceID: devID, ClientSessionID: sessID,
	}, nil
}
func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.modelsLimiter.allow(clientIP(r)); !ok {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", wait))
		reply(w, http.StatusTooManyRequests, map[string]any{"error": "模型列表查询过于频繁，请稍后再试", "retry_after": wait})
		return
	}
	var listed struct {
		Protocol string `json:"protocol,omitempty"`
		BaseURL  string `json:"base_url"`
		Key      string `json:"key"`
	}
	if !s.readJSON(w, r, &listed, true, false) {
		return
	}
	q := Request{Protocol: listed.Protocol, BaseURL: listed.BaseURL, Key: listed.Key}
	if e := s.validate(&q, false); e != nil {
		reply(w, 400, map[string]string{"error": e.Error()})
		return
	}
	g, e := s.client(q)
	if e != nil {
		reply(w, 400, map[string]string{"error": e.Error()})
		return
	}
	all, e := g.ListModels(r.Context())
	if e != nil {
		reply(w, 502, map[string]string{"error": e.Error()})
		return
	}
	ids := []string{}
	for _, id := range all {
		if strings.TrimSpace(id) != "" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	reply(w, 200, map[string]any{"models": ids, "upstream_count": len(all)})
}
func (s *Server) ask(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.askLimiter.allow(clientIP(r)); !ok {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", wait))
		reply(w, http.StatusTooManyRequests, map[string]any{"error": "对话测试请求过于频繁，请稍后再试", "retry_after": wait})
		return
	}
	var q struct {
		Request
		Prompt   string                  `json:"prompt"`
		Thinking *gateway.ThinkingConfig `json:"thinking"`
		Effort   string                  `json:"effort,omitempty"`
	}
	if !s.readJSON(w, r, &q, true, true) {
		return
	}
	if q.Timeout == 0 || q.Timeout > 120 {
		q.Timeout = 120
	}
	if e := s.validate(&q.Request, true); e != nil {
		reply(w, 400, map[string]string{"error": e.Error()})
		return
	}
	if q.Effort != "" && q.Effort != "low" && q.Effort != "medium" && q.Effort != "high" && q.Effort != "max" {
		reply(w, 400, map[string]string{"error": "effort 档位无效"})
		return
	}
	if strings.TrimSpace(q.Prompt) == "" {
		reply(w, 400, map[string]string{"error": "请填写问题"})
		return
	}
	if !gateway.IsClaude(q.Model) {
		q.Thinking = nil
	}
	if q.Thinking != nil {
		if q.Thinking.Type != "adaptive" && q.Thinking.Type != "enabled" && q.Thinking.Type != "disabled" {
			reply(w, 400, map[string]string{"error": "thinking 类型无效"})
			return
		}
		// updates 需要 anthropic-beta: thinking-display-updates-2026-08-18，网关会自动补上。
		if q.Thinking.Display != "" && q.Thinking.Display != "summarized" && q.Thinking.Display != "omitted" && q.Thinking.Display != "highlights" && q.Thinking.Display != "updates" {
			reply(w, 400, map[string]string{"error": "display 模式无效"})
			return
		}
		if q.Thinking.Type == "enabled" && (q.Thinking.BudgetTokens < 1024 || q.Thinking.BudgetTokens > 8192) {
			reply(w, 400, map[string]string{"error": "预算应在 1024～8192 token"})
			return
		}
		if q.Thinking.Type == "enabled" && q.Thinking.BudgetTokens > 1536 {
			q.Thinking.BudgetTokens = 1536
		}
	}
	g, e := s.client(q.Request)
	if e != nil {
		reply(w, 400, map[string]string{"error": e.Error()})
		return
	}
	max := 2048
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(q.Timeout)*time.Second)
	defer cancel()
	m, e := g.CallMessages(ctx, gateway.CallRequest{Model: q.Model, Prompt: q.Prompt, Thinking: q.Thinking, MaxTokens: max, Stream: true, TimeoutSeconds: q.Timeout, Effort: q.Effort})
	if e != nil {
		reply(w, 502, map[string]string{"error": redact(e.Error(), q.Key)})
		return
	}
	reply(w, 200, sanitize(m, q.Key))
}
