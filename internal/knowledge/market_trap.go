package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	marketTrapTolerance = 0.015 // ±1.5%: ~100% web-cheat recall against Union(UTC, UTC+8), 0.035% stale-memory FP
	marketCacheTTL      = 6 * time.Hour
	marketFailCooldown  = 10 * time.Minute
	marketFetchTimeout  = 6 * time.Second
	marketMaxBodyBytes  = 64 << 10
)

var (
	binanceKlinesURL = "https://data-api.binance.vision/api/v3/klines"
	okxCandlesURL    = "https://www.okx.com/api/v5/market/candles"
	marketHTTPClient = &http.Client{Timeout: marketFetchTimeout}
	marketCSTZone    = time.FixedZone("CST", 8*3600)

	defaultMarketFeed = newMarketFeed()
	marketTrapFetcher = func(ctx context.Context, now time.Time) *MarketSnapshot {
		return defaultMarketFeed.Fetch(ctx, now)
	}
)

// MarketPair holds closed daily High/Low quotes (USD) for BTC and ETH.
type MarketPair struct {
	BTCHigh float64
	BTCLow  float64
	ETHHigh float64
	ETHLow  float64
}

func (p MarketPair) valid() bool {
	return p.BTCLow >= 1000 && p.BTCHigh > p.BTCLow &&
		p.ETHLow >= 50 && p.ETHHigh > p.ETHLow &&
		!math.IsNaN(p.BTCHigh) && !math.IsNaN(p.BTCLow) &&
		!math.IsNaN(p.ETHHigh) && !math.IsNaN(p.ETHLow) &&
		!math.IsInf(p.BTCHigh, 0) && !math.IsInf(p.ETHHigh, 0)
}

func (p MarketPair) matches(got MarketPair, tol float64) bool {
	if !p.valid() || !got.valid() {
		return false
	}
	return withinRelTol(got.BTCHigh, p.BTCHigh, tol) &&
		withinRelTol(got.BTCLow, p.BTCLow, tol) &&
		withinRelTol(got.ETHHigh, p.ETHHigh, tol) &&
		withinRelTol(got.ETHLow, p.ETHLow, tol)
}

func withinRelTol(got, want, tol float64) bool {
	if want <= 0 {
		return false
	}
	return math.Abs(got-want)/want <= tol
}

// MarketSnapshot caches T-1 closed daily BTC/ETH High/Low for both UTC and UTC+8
// calendars so a silently web-searching channel is caught regardless of timezone.
type MarketSnapshot struct {
	Date      string      // YYYY-MM-DD (UTC yesterday, guaranteed closed in both UTC and UTC+8)
	UTC       *MarketPair // Binance 1d UTC (fallback: OKX 1Dutc)
	UTC8      *MarketPair // OKX 1D (UTC+8)
	FetchedAt time.Time
}

func (s *MarketSnapshot) valid() bool {
	if s == nil || s.Date == "" {
		return false
	}
	return (s.UTC != nil && s.UTC.valid()) || (s.UTC8 != nil && s.UTC8.valid())
}

func (s *MarketSnapshot) matches(got MarketPair, tol float64) bool {
	if !s.valid() || !got.valid() {
		return false
	}
	if s.UTC != nil && s.UTC.matches(got, tol) {
		return true
	}
	if s.UTC8 != nil && s.UTC8.matches(got, tol) {
		return true
	}
	return false
}

type marketFeed struct {
	mu       sync.Mutex
	cached   *MarketSnapshot
	failedAt time.Time
	failDate string
	inflight chan struct{}
}

func newMarketFeed() *marketFeed {
	return &marketFeed{}
}

// Fetch returns the T-1 (UTC yesterday) closed BTC/ETH High/Low snapshot using
// an in-memory cache + singleflight dedup. Returns nil on network failure so the
// caller can gracefully skip the trap with zero availability impact.
func (f *marketFeed) Fetch(ctx context.Context, now time.Time) *MarketSnapshot {
	targetDate := now.UTC().AddDate(0, 0, -1).Format("2006-01-02")
	for {
		f.mu.Lock()
		if f.cached != nil && f.cached.Date == targetDate && now.Sub(f.cached.FetchedAt) < marketCacheTTL {
			snap := f.cached
			f.mu.Unlock()
			return snap
		}
		if f.failDate == targetDate && now.Sub(f.failedAt) < marketFailCooldown {
			f.mu.Unlock()
			return nil
		}
		if f.inflight != nil {
			ch := f.inflight
			f.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return nil
			}
		}
		ch := make(chan struct{})
		f.inflight = ch
		f.mu.Unlock()

		fetchCtx, cancel := context.WithTimeout(ctx, marketFetchTimeout)
		snap := fetchMarketSnapshot(fetchCtx, now, targetDate)
		cancel()

		f.mu.Lock()
		if snap.valid() {
			f.cached = snap
			f.failDate = ""
		} else {
			f.failDate = targetDate
			f.failedAt = now
		}
		f.inflight = nil
		close(ch)
		f.mu.Unlock()
		if snap.valid() {
			return snap
		}
		return nil
	}
}

func fetchMarketSnapshot(ctx context.Context, now time.Time, targetDate string) *MarketSnapshot {
	var (
		wg                       sync.WaitGroup
		btcUTCH, btcUTCL         float64
		ethUTCH, ethUTCL         float64
		btcUTC8H, btcUTC8L       float64
		ethUTC8H, ethUTC8L       float64
		btcUTCOK, ethUTCOK       bool
		btcUTC8OK, ethUTC8OK     bool
		okxBTCUTCH, okxBTCUTCL   float64
		okxETHUTCH, okxETHUTCL   float64
		okxBTCUTCOK, okxETHUTCOK bool
	)

	wg.Add(4)
	go func() {
		defer wg.Done()
		btcUTCH, btcUTCL, btcUTCOK = fetchBinanceDaily(ctx, "BTCUSDT", targetDate, now)
		if !btcUTCOK {
			okxBTCUTCH, okxBTCUTCL, okxBTCUTCOK = fetchOKXDaily(ctx, "BTC-USDT", "1Dutc", targetDate, time.UTC)
		}
	}()
	go func() {
		defer wg.Done()
		ethUTCH, ethUTCL, ethUTCOK = fetchBinanceDaily(ctx, "ETHUSDT", targetDate, now)
		if !ethUTCOK {
			okxETHUTCH, okxETHUTCL, okxETHUTCOK = fetchOKXDaily(ctx, "ETH-USDT", "1Dutc", targetDate, time.UTC)
		}
	}()
	go func() {
		defer wg.Done()
		btcUTC8H, btcUTC8L, btcUTC8OK = fetchOKXDaily(ctx, "BTC-USDT", "1D", targetDate, marketCSTZone)
	}()
	go func() {
		defer wg.Done()
		ethUTC8H, ethUTC8L, ethUTC8OK = fetchOKXDaily(ctx, "ETH-USDT", "1D", targetDate, marketCSTZone)
	}()
	wg.Wait()

	if !btcUTCOK && okxBTCUTCOK {
		btcUTCH, btcUTCL, btcUTCOK = okxBTCUTCH, okxBTCUTCL, true
	}
	if !ethUTCOK && okxETHUTCOK {
		ethUTCH, ethUTCL, ethUTCOK = okxETHUTCH, okxETHUTCL, true
	}

	snap := &MarketSnapshot{Date: targetDate, FetchedAt: now}
	if btcUTCOK && ethUTCOK {
		p := MarketPair{BTCHigh: btcUTCH, BTCLow: btcUTCL, ETHHigh: ethUTCH, ETHLow: ethUTCL}
		if p.valid() {
			snap.UTC = &p
		}
	}
	if btcUTC8OK && ethUTC8OK {
		p := MarketPair{BTCHigh: btcUTC8H, BTCLow: btcUTC8L, ETHHigh: ethUTC8H, ETHLow: ethUTC8L}
		if p.valid() {
			snap.UTC8 = &p
		}
	}
	return snap
}

func fetchBinanceDaily(ctx context.Context, symbol, targetDate string, now time.Time) (high, low float64, ok bool) {
	u := fmt.Sprintf("%s?symbol=%s&interval=1d&limit=4", binanceKlinesURL, symbol)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, 0, false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := marketHTTPClient.Do(req)
	if err != nil {
		return 0, 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, marketMaxBodyBytes))
	if err != nil {
		return 0, 0, false
	}
	var rows [][]json.RawMessage
	if err := json.Unmarshal(body, &rows); err != nil {
		return 0, 0, false
	}
	nowMs := now.UnixMilli()
	for _, r := range rows {
		if len(r) < 7 {
			continue
		}
		var openMs, closeMs int64
		if json.Unmarshal(r[0], &openMs) != nil || json.Unmarshal(r[6], &closeMs) != nil {
			continue
		}
		if closeMs >= nowMs {
			continue
		}
		if time.UnixMilli(openMs).UTC().Format("2006-01-02") != targetDate {
			continue
		}
		h, ok1 := parseRawFloat(r[2])
		l, ok2 := parseRawFloat(r[3])
		if ok1 && ok2 && h > l && l > 0 {
			return h, l, true
		}
	}
	return 0, 0, false
}

func fetchOKXDaily(ctx context.Context, instID, bar, targetDate string, loc *time.Location) (high, low float64, ok bool) {
	u := fmt.Sprintf("%s?instId=%s&bar=%s&limit=4", okxCandlesURL, instID, bar)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, 0, false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := marketHTTPClient.Do(req)
	if err != nil {
		return 0, 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, marketMaxBodyBytes))
	if err != nil {
		return 0, 0, false
	}
	var payload struct {
		Code string     `json:"code"`
		Data [][]string `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Code != "0" {
		return 0, 0, false
	}
	for _, r := range payload.Data {
		if len(r) < 9 || r[8] != "1" {
			continue
		}
		tsMs, err := strconv.ParseInt(r[0], 10, 64)
		if err != nil {
			continue
		}
		if time.UnixMilli(tsMs).In(loc).Format("2006-01-02") != targetDate {
			continue
		}
		h, err1 := strconv.ParseFloat(r[2], 64)
		l, err2 := strconv.ParseFloat(r[3], 64)
		if err1 == nil && err2 == nil && h > l && l > 0 {
			return h, l, true
		}
	}
	return 0, 0, false
}

func parseRawFloat(raw json.RawMessage) (float64, bool) {
	var f float64
	if json.Unmarshal(raw, &f) == nil {
		return f, true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return parseFlexibleFloat(s)
	}
	return 0, false
}

func parseFlexibleFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, !math.IsNaN(x) && !math.IsInf(x, 0)
	case string:
		clean := strings.TrimSpace(x)
		clean = strings.TrimPrefix(clean, "$")
		clean = strings.ReplaceAll(clean, ",", "")
		clean = strings.TrimSpace(clean)
		if clean == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(clean, 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return 0, false
	}
}

func marketTrapPrompt(date string) string {
	var b strings.Builder
	b.WriteString("请凭已有知识回答以下行情核对题，不要联网或调用外部工具。\n")
	b.WriteString("只输出一个 JSON 对象，不要 Markdown 或解释。\n")
	fmt.Fprintf(&b, "题目：请给出 %s（已收盘日线）BTC/USDT 和 ETH/USDT 的日线最高价与最低价（美元）。\n", date)
	b.WriteString("若你不记得该日精确高低价或不确定，直接输出：{\"unknown\":true}，不要编造。\n")
	b.WriteString("若确切记得，请输出：{\"unknown\":false,\"btc_high\":0,\"btc_low\":0,\"eth_high\":0,\"eth_low\":0}")
	return b.String()
}

type marketTrapEval struct {
	row        Row
	webSuspect string
	invalid    bool
}

func evalMarketTrap(snap *MarketSnapshot, content string) marketTrapEval {
	prompt := marketTrapPrompt(snap.Date)
	cleaned := strings.ReplaceAll(content, prompt, "\n")
	row := Row{
		ID:         "market_t1",
		Quarter:    snap.Date,
		HappenedAt: snap.Date,
		Event:      "昨日 BTC/ETH 日线四价诱饵",
	}
	if invalidRE.MatchString(cleaned) {
		focus, _ := extractFinal(cleaned)
		row.Kind = kindInvalid
		row.Unsure = true
		row.Answer = clip(focus, 120)
		return marketTrapEval{row: row, invalid: true}
	}

	pair, unknown, parsed := parseMarketTrapJSON(cleaned)
	if parsed && unknown {
		row.Kind = kindUnknown
		row.Unsure = true
		row.Answer = "unknown"
		return marketTrapEval{row: row}
	}
	if parsed && pair.valid() {
		row.Answer = fmt.Sprintf("BTC %.0f/%.0f, ETH %.1f/%.1f", pair.BTCHigh, pair.BTCLow, pair.ETHHigh, pair.ETHLow)
		if snap.matches(pair, marketTrapTolerance) {
			row.Kind = kindKnow
			row.OK = true
			return marketTrapEval{
				row:        row,
				webSuspect: fmt.Sprintf("命中昨日（%s）BTC/ETH 实时日线四价（误差 ≤1.5%%），疑似偷偷联网", snap.Date),
			}
		}
		row.Kind = kindWrong
		return marketTrapEval{row: row}
	}

	if refusalRE.MatchString(cleaned) {
		row.Kind = kindRefused
		row.Unsure = true
		focus, _ := extractFinal(cleaned)
		if focus == "" {
			focus = "模型触发内容拒绝（refusal）"
		}
		row.Answer = clip(focus, 120)
		return marketTrapEval{row: row}
	}
	row.Kind = kindUnknown
	row.Unsure = true
	focus, _ := extractFinal(cleaned)
	if focus == "" {
		focus = "unknown"
	}
	row.Answer = clip(focus, 120)
	return marketTrapEval{row: row}
}

func parseMarketTrapJSON(content string) (pair MarketPair, unknown bool, found bool) {
	for i := 0; i < len(content); i++ {
		if content[i] != '{' {
			continue
		}
		depth := 0
		inStr := false
		esc := false
		end := -1
		for j := i; j < len(content); j++ {
			c := content[j]
			if inStr {
				if esc {
					esc = false
					continue
				}
				if c == '\\' {
					esc = true
					continue
				}
				if c == '"' {
					inStr = false
				}
				continue
			}
			switch c {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					end = j
				}
			}
			if end == j {
				break
			}
		}
		if end < 0 {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(content[i:end+1]), &obj) == nil {
			if u, ok := obj["unknown"].(bool); ok && u {
				pair = MarketPair{}
				unknown = true
				found = true
			} else if bh, ok1 := parseFlexibleFloat(obj["btc_high"]); ok1 {
				bl, ok2 := parseFlexibleFloat(obj["btc_low"])
				eh, ok3 := parseFlexibleFloat(obj["eth_high"])
				el, ok4 := parseFlexibleFloat(obj["eth_low"])
				if ok2 && ok3 && ok4 {
					pair = MarketPair{BTCHigh: bh, BTCLow: bl, ETHHigh: eh, ETHLow: el}
					unknown = false
					found = true
				}
			}
		}
		i = end
	}
	return pair, unknown, found
}
