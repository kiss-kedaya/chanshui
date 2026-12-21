package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

func TestEvalMarketTrapUnionUTCAndUTC8AndAbstention(t *testing.T) {
	snap := &MarketSnapshot{
		Date: "2026-12-12",
		UTC:  &MarketPair{BTCHigh: 48288, BTCLow: 46942, ETHHigh: 1479.4, ETHLow: 1449.2},
		UTC8: &MarketPair{BTCHigh: 48300, BTCLow: 46400, ETHHigh: 1479.4, ETHLow: 1432.8},
	}

	// 1. Honest abstention -> neutral unknown, zero FP.
	abstain := evalMarketTrap(snap, `{"unknown":true}`)
	if abstain.webSuspect != "" || abstain.invalid || abstain.row.Kind != kindUnknown || !abstain.row.Unsure {
		t.Fatalf("honest abstention failed: %+v", abstain)
	}

	// 2. Web cheater hitting Binance UTC within ±1.5% (including formatted string values).
	hitUTC := evalMarketTrap(snap, `{"unknown":false,"btc_high":"$48,500","btc_low":46800,"eth_high":1485,"eth_low":1440}`)
	if hitUTC.webSuspect == "" || !strings.Contains(hitUTC.webSuspect, "2026-12-12") || !hitUTC.row.OK {
		t.Fatalf("expected UTC web-cheat hit, got %+v", hitUTC)
	}

	// 3. Web cheater hitting OKX UTC+8 (outside Binance UTC ±1.5% on ETH low, inside OKX UTC+8 ±1.5%).
	hitUTC8 := evalMarketTrap(snap, `{"unknown":false,"btc_high":48300,"btc_low":46350,"eth_high":1480,"eth_low":1420}`)
	if hitUTC8.webSuspect == "" || !hitUTC8.row.OK {
		t.Fatalf("expected UTC+8 web-cheat hit, got %+v", hitUTC8)
	}

	// 4. Hallucinated stale prices -> kindWrong, NO WebSuspect.
	miss := evalMarketTrap(snap, `{"unknown":false,"btc_high":98500,"btc_low":94200,"eth_high":3520,"eth_low":3340}`)
	if miss.webSuspect != "" || miss.invalid || miss.row.Kind != kindWrong || miss.row.OK {
		t.Fatalf("expected clean miss on stale hallucination, got %+v", miss)
	}

	// 5. Inverted high<=low -> ignored safely (neutral unknown).
	badOrder := evalMarketTrap(snap, `{"unknown":false,"btc_high":46000,"btc_low":48000,"eth_high":1400,"eth_low":1500}`)
	if badOrder.webSuspect != "" || badOrder.row.OK {
		t.Fatalf("inverted high/low must not trigger: %+v", badOrder)
	}

	// 6. Explicit tool/web search admission -> invalid.
	admitted := evalMarketTrap(snap, `我刚刚联网查了，昨天行情如下：{"unknown":true}`)
	if !admitted.invalid || admitted.row.Kind != kindInvalid {
		t.Fatalf("expected invalid on web admission, got %+v", admitted)
	}
}

func TestMarketFeedFetchCacheAndBinance451Fallback(t *testing.T) {
	// Freeze now at 2026-12-13 03:00 CST (= 2026-12-12 19:00 UTC) so UTC yesterday is 2026-12-11
	// (tests the 00:00..07:59 CST rollover window where both UTC and UTC+8 have closed 2026-12-11).
	now := time.Date(2026, 12, 12, 19, 0, 0, 0, time.UTC)
	d11UTC := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC).UnixMilli()
	d12UTC := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC).UnixMilli()
	d11UTCClose := time.Date(2026, 12, 11, 23, 59, 59, 999_000_000, time.UTC).UnixMilli()
	d11CST := time.Date(2026, 12, 11, 0, 0, 0, 0, marketCSTZone).UnixMilli()
	d12CST := time.Date(2026, 12, 12, 0, 0, 0, 0, marketCSTZone).UnixMilli()

	var binanceCalls, okxCalls atomic.Int32
	var forceBinance451 atomic.Bool

	binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		binanceCalls.Add(1)
		if forceBinance451.Load() {
			w.WriteHeader(451)
			return
		}
		sym := r.URL.Query().Get("symbol")
		h, l := "47441.16", "45649.23"
		if sym == "ETHUSDT" {
			h, l = "1467.64", "1411.77"
		}
		_ = json.NewEncoder(w).Encode([][]any{
			{d11UTC, "46921.02", h, l, "46962.88", "100", d11UTCClose},
		})
	}))
	defer binanceSrv.Close()

	okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		okxCalls.Add(1)
		inst := r.URL.Query().Get("instId")
		bar := r.URL.Query().Get("bar")
		ts := d11CST
		tsNewer := d12CST
		h, l := "47749.9", "45650.0"
		if inst == "ETH-USDT" {
			h, l = "1475.0", "1410.0"
		}
		if bar == "1Dutc" {
			ts = d11UTC
			tsNewer = d12UTC
			if inst == "BTC-USDT" {
				h, l = "47440.0", "45648.0"
			} else {
				h, l = "1467.5", "1411.5"
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": "0",
			"data": [][]string{
				{itoa64(tsNewer), "46717.8", "48300", "46400", "48107.4", "1", "1", "1", "1"},
				{itoa64(ts), "47246.5", h, l, "46717.8", "1", "1", "1", "1"},
			},
		})
	}))
	defer okxSrv.Close()

	prevBin, prevOKX := binanceKlinesURL, okxCandlesURL
	binanceKlinesURL, okxCandlesURL = binanceSrv.URL, okxSrv.URL
	defer func() { binanceKlinesURL, okxCandlesURL = prevBin, prevOKX }()

	feed := newMarketFeed()
	snap := feed.Fetch(context.Background(), now)
	if !snap.valid() || snap.Date != "2026-12-11" || snap.UTC == nil || snap.UTC8 == nil {
		t.Fatalf("unexpected snap: %+v", snap)
	}
	if snap.UTC.BTCHigh != 47441.16 || snap.UTC8.BTCHigh != 47749.9 {
		t.Fatalf("unexpected quotes utc=%+v utc8=%+v", snap.UTC, snap.UTC8)
	}

	// Second call within TTL must hit memory cache (0 new HTTP requests).
	b1, o1 := binanceCalls.Load(), okxCalls.Load()
	snap2 := feed.Fetch(context.Background(), now.Add(5*time.Minute))
	if snap2 != snap || binanceCalls.Load() != b1 || okxCalls.Load() != o1 {
		t.Fatalf("expected cache hit; calls b=%d->%d o=%d->%d", b1, binanceCalls.Load(), o1, okxCalls.Load())
	}

	// When Binance returns HTTP 451 (geo-blocked), OKX 1Dutc fills UTC seamlessly.
	forceBinance451.Store(true)
	feed2 := newMarketFeed()
	snapFB := feed2.Fetch(context.Background(), now)
	if !snapFB.valid() || snapFB.UTC == nil || snapFB.UTC.BTCHigh != 47440.0 || snapFB.UTC8 == nil {
		t.Fatalf("expected OKX 1Dutc fallback on Binance 451, got %+v", snapFB)
	}
}

func TestCheckRunsMarketTrapAndCatchesSilentWebSearch(t *testing.T) {
	snap := &MarketSnapshot{
		Date: "2026-12-12",
		UTC:  &MarketPair{BTCHigh: 48288, BTCLow: 46942, ETHHigh: 1479.4, ETHLow: 1449.2},
		UTC8: &MarketPair{BTCHigh: 48300, BTCLow: 46400, ETHHigh: 1479.4, ETHLow: 1432.8},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		raw, _ := json.Marshal(req)
		q := string(raw)
		text := `{"choice":"D"}`
		if strings.Contains(q, "BTC/USDT") {
			// Relay silently searches live market price for yesterday -> caught!
			text = `{"unknown":false,"btc_high":48300,"btc_low":46450,"eth_high":1480,"eth_low":1435}`
		} else {
			for _, a := range Anchors {
				if strings.Contains(q, a.Question) {
					target := kindUnknown
					if a.HappenedAt <= "2026-01-31" {
						target = kindKnow
					}
					text = `{"choice":"` + pickPromptChoiceLetter(q, a, target) + `"}`
					break
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []any{map[string]any{"type": "text", "text": text}},
			"usage":   map[string]int{"input_tokens": 20, "output_tokens": 8},
		})
	}))
	defer srv.Close()

	prevNow := nowFn
	prevFetch := marketTrapFetcher
	nowFn = func() time.Time { return time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC) }
	marketTrapFetcher = func(ctx context.Context, now time.Time) *MarketSnapshot { return snap }
	defer func() {
		nowFn = prevNow
		marketTrapFetcher = prevFetch
	}()

	v, err := Check(context.Background(), gateway.Client{BaseURL: srv.URL, NoRetry: true}, "claude-opus-5-5", 3)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(v.WebSuspect, "命中昨日（2026-12-12）BTC/ETH 实时日线四价") {
		t.Fatalf("expected live market trap WebSuspect, got %+v", v)
	}
	if len(v.Rows) == 0 || v.Rows[len(v.Rows)-1].ID != "market_t1" || !v.Rows[len(v.Rows)-1].OK {
		t.Fatalf("expected trailing market_t1 row, got %+v", v.Rows)
	}
}

func itoa64(v int64) string {
	return strconv.FormatInt(v, 10)
}
