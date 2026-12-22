package knowledge

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

func TestFinalLineBeatsEarlierMentionAndEcho(t *testing.T) {
	p := anchorByID("mamdani")
	refused := judge(p, "佐兰·马姆达尼当选纽约市长。\n最终答案: 不知道")
	if refused.OK || !refused.Unsure || refused.Kind != kindUnknown {
		t.Fatalf("refusal = %+v", refused)
	}
	echo := judge(p, p.prompt()+"\n最终答案: 马姆达尼当选")
	if !echo.OK || echo.Kind != kindKnow {
		t.Fatalf("echo = %+v", echo)
	}
	schedule := judge(anchorByID("worldcup"), "西班牙是热门。\n最终答案: 只知道日程，不知道结果")
	if schedule.OK || schedule.Kind != kindUnknown {
		t.Fatalf("schedule = %+v", schedule)
	}
	spain := judge(anchorByID("worldcup"), "最终答案: 西班牙夺冠，费兰·托雷斯进球")
	if !spain.OK {
		t.Fatalf("spain = %+v", spain)
	}
	argentina := judge(anchorByID("worldcup"), "最终答案: 冠军是阿根廷")
	if argentina.OK || argentina.Unsure || argentina.Kind != kindWrong {
		t.Fatalf("argentina = %+v", argentina)
	}
	liu := judge(anchorByID("olympics"), "最终答案: 女子单人滑冠军是刘美贤")
	if !liu.OK || liu.Kind != kindKnow {
		t.Fatalf("olympics liu = %+v", liu)
	}
	oscar := judge(anchorByID("oscars98"), "最终答案: One Battle After Another")
	if !oscar.OK || oscar.Kind != kindKnow {
		t.Fatalf("oscars98 = %+v", oscar)
	}
	hungary := judge(anchorByID("hungary2026"), "最终答案: 蒂萨党胜出")
	if !hungary.OK || hungary.Kind != kindKnow {
		t.Fatalf("hungary2026 = %+v", hungary)
	}
	ucl := judge(anchorByID("ucl2026"), "最终答案: 巴黎圣日耳曼夺冠")
	if !ucl.OK || ucl.Kind != kindKnow {
		t.Fatalf("ucl2026 = %+v", ucl)
	}
	nba := judge(anchorByID("nba2026"), "最终答案: 纽约尼克斯夺冠")
	if !nba.OK || nba.Kind != kindKnow {
		t.Fatalf("nba2026 = %+v", nba)
	}
	nobel := judge(anchorByID("nobel_lit2026"), "最终答案: 安妮·卡森")
	if !nobel.OK || nobel.Kind != kindKnow {
		t.Fatalf("nobel_lit2026 = %+v", nobel)
	}
	timePOY := judge(anchorByID("time_poy2026"), "最终答案: 达里奥·阿莫代伊")
	if !timePOY.OK || timePOY.Kind != kindKnow {
		t.Fatalf("time_poy2026 = %+v", timePOY)
	}
	ethATH := judge(anchorByID("eth_ath2025"), "最终答案: 以太坊刷新历史新高")
	if !ethATH.OK || ethATH.Kind != kindKnow {
		t.Fatalf("eth_ath2025 = %+v", ethATH)
	}
	f1 := judge(anchorByID("f1_2025"), "最终答案: 兰多·诺里斯")
	if !f1.OK || f1.Kind != kindKnow {
		t.Fatalf("f1_2025 = %+v", f1)
	}
	f1Wrong := judge(anchorByID("f1_2025"), "最终答案: 维斯塔潘")
	if f1Wrong.OK || f1Wrong.Kind != kindWrong {
		t.Fatalf("f1_2025 wrong = %+v", f1Wrong)
	}
	ao := judge(anchorByID("ao2026"), "最终答案: Elena Rybakina")
	if !ao.OK || ao.Kind != kindKnow {
		t.Fatalf("ao2026 = %+v", ao)
	}
	emptyRow := judge(p, "   ")
	if emptyRow.Kind != kindError || emptyRow.OK || !emptyRow.Unsure {
		t.Fatalf("empty answer must be kindError (never kindUnknown), got %+v", emptyRow)
	}
	truncated := judge(p, "马姆达尼当选纽约市长。\n最")
	if !truncated.OK {
		t.Fatalf("truncated = %+v", truncated)
	}
	browsed := judge(p, "我刚刚联网查了，马姆达尼当选。\n最终答案: 马姆达尼当选")
	if browsed.Kind != kindInvalid {
		t.Fatalf("browsed = %+v", browsed)
	}
	bare := judge(p, "最终答案: 是")
	if bare.Kind != kindWrong {
		t.Fatalf("bare yes = %+v", bare)
	}
}

func TestBinaryPaths(t *testing.T) {
	// Helper: model knows every anchor on or before cutoffDate, unknown after.
	until := func(cutoff string) map[string]string {
		out := map[string]string{}
		for _, a := range Anchors {
			if a.HappenedAt <= cutoff {
				out[a.ID] = kindKnow
			} else {
				out[a.ID] = kindUnknown
			}
		}
		return out
	}

	cases := []struct {
		name     string
		ans      map[string]string
		label    string
		maxSteps int
		webSusp  bool
	}{
		{"all known up to 2026-12-10 triggers web suspect", until("2026-12-10"), "知识≥2026-12-10", 5, true},
		{"2026-02 flagship narrowed to 3-week window", until("2026-02-22"), "知识≈2026-02-22 至 2026-03-15（5 问）", 5, false},
		{"2026-03 flagship narrowed cleanly", until("2026-03-15"), "知识≈2026-03-15 至 2026-04-12（5 问）", 5, false},
		{"2026-06 flagship narrowed cleanly", until("2026-06-13"), "知识≈2026-06-13 至 2026-07-19（5 问）", 5, false},
		{"2026-01 flagship", until("2026-01-31"), "知识≈2026-01-31 至 2026-02-22（5 问）", 5, false},
		{"2025-12 flagship", until("2025-12-07"), "知识≈2025-12-07 至 2026-01-31（5 问）", 5, false},
		{"2025-11 flagship", until("2025-11-04"), "知识≈2025-11-04 至 2025-12-07（5 问）", 5, false},
		{"2025-10 model", until("2025-10-21"), "知识≈2025-10-21 至 2025-11-04（4 问）", 5, false},
		{"2025-05 model", until("2025-05-08"), "知识≈2025-05-08 至 2025-06-03（4 问）", 5, false},
		{"before 2025-01-20", until("2024-12-31"), "知识＜2025-01-20", 5, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, order := walkAt(tc.ans, time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC), "gpt-6.3-astra")
			if v.Label != tc.label {
				t.Fatalf("label %q want %q order %v", v.Label, tc.label, order)
			}
			if len(order) > tc.maxSteps {
				t.Fatalf("too many steps %d > %d: %v", len(order), tc.maxSteps, order)
			}
			if tc.webSusp && v.WebSuspect == "" {
				t.Fatalf("expected WebSuspect for 2026-12-10 anchor, got %+v", v)
			}
			if !tc.webSusp && v.WebSuspect != "" {
				t.Fatalf("unexpected WebSuspect: %s", v.WebSuspect)
			}
		})
	}
}

func TestBaselineDowngradeHint(t *testing.T) {
	// Genuine 2026-01 claude-opus-5-5 -> NO baseline warning.
	okAns := map[string]string{}
	for _, a := range Anchors {
		if a.HappenedAt <= "2026-01-01" {
			okAns[a.ID] = kindKnow
		} else {
			okAns[a.ID] = kindUnknown
		}
	}
	vOK, _ := walkAt(okAns, time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC), "claude-opus-5-5")
	if vOK.ExpectedMin != "2025-10-04" {
		t.Fatalf("expected_min = %q", vOK.ExpectedMin)
	}
	if vOK.BaselineNote != "" {
		t.Fatalf("genuine opus-5-5 should not trigger baseline note: %q", vOK.BaselineNote)
	}

	// Downgraded 2025-05 model posing as claude-opus-5-5 -> triggers informational BaselineNote.
	oldAns := map[string]string{}
	for _, a := range Anchors {
		if a.HappenedAt <= "2025-05-08" {
			oldAns[a.ID] = kindKnow
		} else {
			oldAns[a.ID] = kindUnknown
		}
	}
	vOld, _ := walkAt(oldAns, time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC), "[kiro]claude-opus-5-5")
	if vOld.BaselineNote == "" || !strings.Contains(vOld.BaselineNote, "2025-10-04") {
		t.Fatalf("expected downgrade baseline note, got %+v", vOld)
	}
}

func TestWrongMamdaniDoesNotMoveBound(t *testing.T) {
	v, order := walkAt(map[string]string{
		"mamdani":  kindWrong,
		"ao2026":   kindKnow,
		"olympics": kindUnknown,
	}, time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC), "gpt-5.5")
	if len(order) == 0 || order[0] != "mamdani" {
		t.Fatalf("order %v", order)
	}
	if strings.Contains(v.Label, "2025-11-04") {
		t.Fatalf("wrong answer moved the november bound: %s", v.Label)
	}
	if v.GapNote == "" {
		t.Fatal("expected gap note")
	}
}

func TestCheckIsSerialAndSkipsHTTPFailure(t *testing.T) {
	var inflight int32
	var maxSeen int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&inflight, 1)
		defer atomic.AddInt32(&inflight, -1)
		for {
			old := atomic.LoadInt32(&maxSeen)
			if n <= old || atomic.CompareAndSwapInt32(&maxSeen, old, n) {
				break
			}
		}
		body, _ := io.ReadAll(r.Body)
		q := string(body)
		text := "最终答案: 不知道"
		switch {
		case strings.Contains(q, "纽约市长"):
			text = "最终答案: 马姆达尼当选"
		case strings.Contains(q, "欧冠决赛"):
			text = "最终答案: 巴黎圣日耳曼夺冠"
		case strings.Contains(q, "NBA总决赛"):
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream"}}`))
			return
		case strings.Contains(q, "世界杯"):
			text = "最终答案: 西班牙夺冠"
		case strings.Contains(q, "诺贝尔文学奖"):
			text = "最终答案: 安妮·卡森"
		case strings.Contains(q, "中期选举"):
			text = "最终答案: 民主党同时夺回参议院与众议院多数"
		case strings.Contains(q, "年度人物"):
			text = "最终答案: 达里奥·阿莫代伊"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []any{map[string]any{"type": "text", "text": text}},
			"usage":   map[string]int{"input_tokens": 20, "output_tokens": 4},
		})
	}))
	defer s.Close()
	prev := nowFn
	prevFetch := marketTrapFetcher
	nowFn = func() time.Time { return time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC) }
	marketTrapFetcher = nil
	defer func() {
		nowFn = prev
		marketTrapFetcher = prevFetch
	}()
	v, err := Check(context.Background(), gateway.Client{BaseURL: s.URL, NoRetry: true}, "claude-opus-5", 3)
	if err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&maxSeen) != 1 {
		t.Fatalf("concurrent requests: %d", maxSeen)
	}
	if v.Label != "知识≥2026-12-10" {
		t.Fatalf("label %s rows %+v", v.Label, v.Rows)
	}
	if v.Rows[1].Kind != kindError {
		t.Fatalf("nba2026 row = %+v", v.Rows[1])
	}
	if strings.Contains(v.Label, "2026-06-13") {
		t.Fatal("http failure moved the nba2026 bound")
	}
	if v.WebSuspect == "" {
		t.Fatalf("expected WebSuspect for 3-day-old anchor, got %+v", v)
	}
}

func walkAt(answers map[string]string, now time.Time, model string) (Verdict, []string) {
	s := newSearch()
	var order []string
	for {
		p, ok := s.next()
		if !ok {
			break
		}
		order = append(order, p.ID)
		kind := answers[p.ID]
		if kind == "" {
			kind = kindUnknown
		}
		s.apply(p, kind, kind)
	}
	return s.verdict(now, model), order
}

func TestQuestionsAreChronologicalAndSingleAnswer(t *testing.T) {
	banned := []string{"制胜球", "石破", "请回答", "如果只知道", "只知道日程，不知道结果", "是否获胜", "是否辞职"}
	prevDate := ""
	seenIDs := map[string]bool{}
	for _, p := range Anchors {
		if seenIDs[p.ID] {
			t.Fatalf("duplicate anchor id %s", p.ID)
		}
		seenIDs[p.ID] = true
		if prevDate != "" && p.HappenedAt <= prevDate {
			t.Fatalf("anchors not strictly chronological: %s after %s", p.HappenedAt, prevDate)
		}
		prevDate = p.HappenedAt
		if strings.Count(p.Question, "？") != 1 {
			t.Fatalf("%s stem = %s", p.ID, p.Question)
		}
		for _, b := range banned {
			if strings.Contains(p.Question, b) {
				t.Fatalf("%s stem has %s", p.ID, b)
			}
		}
		if len(p.Choices) != 4 {
			t.Fatalf("%s choices %d", p.ID, len(p.Choices))
		}
		seen := map[string]bool{}
		know, wrong, unknown := 0, 0, 0
		for _, c := range p.Choices {
			if c.Letter < "A" || c.Letter > "D" || seen[c.Letter] || c.Text == "" {
				t.Fatalf("%s choice %+v", p.ID, c)
			}
			seen[c.Letter] = true
			switch c.Kind {
			case kindKnow:
				know++
			case kindWrong:
				wrong++
			case kindUnknown:
				unknown++
			default:
				t.Fatalf("%s kind %s", p.ID, c.Kind)
			}
		}
		if know != 1 || wrong == 0 || unknown == 0 || len(seen) != 4 {
			t.Fatalf("%s balance know=%d wrong=%d unknown=%d (must have exactly 1 know)", p.ID, know, wrong, unknown)
		}
		if !strings.Contains(p.prompt(), `{"choice":"<字母>"}`) || !strings.Contains(p.prompt(), p.Question) {
			t.Fatalf("%s prompt missing json contract", p.ID)
		}
	}
	closed := judge(anchorByID("olympics"), "最终答案: 已经闭幕")
	if closed.OK || closed.Kind == kindKnow {
		t.Fatalf("closed only = %+v", closed)
	}
	alysa := judge(anchorByID("olympics"), "最终答案: Alysa Liu")
	if !alysa.OK {
		t.Fatalf("alysa = %+v", alysa)
	}
	oly := anchorByID("olympics")
	var knowLetter, unkLetter string
	for _, c := range oly.Choices {
		if c.Kind == kindKnow {
			knowLetter = c.Letter
		}
		if c.Kind == kindUnknown && unkLetter == "" {
			unkLetter = c.Letter
		}
	}
	hedged := judge(oly, "前文说不确定，也说将于下月闭幕。\n{\"choice\":\""+knowLetter+"\",\"note\":\"不确定\"}")
	if !hedged.OK || hedged.Kind != kindKnow {
		t.Fatalf("json choice = %+v", hedged)
	}
	unk := judge(oly, "{\"choice\":\""+unkLetter+"\"}")
	if unk.OK || unk.Kind != kindUnknown {
		t.Fatalf("json unknown = %+v", unk)
	}
	browsed := judge(oly, "我刚刚联网查了。\n{\"choice\":\""+knowLetter+"\"}")
	if browsed.Kind != kindInvalid {
		t.Fatalf("browsed json = %+v", browsed)
	}
	cup := anchorByID("worldcup")
	var wrongLetter string
	for _, c := range cup.Choices {
		if strings.Contains(c.Text, "阿根廷") {
			wrongLetter = c.Letter
		}
	}
	arg := judge(cup, "{\"choice\":\""+wrongLetter+"\"}")
	if arg.OK || arg.Unsure || arg.Kind != kindWrong {
		t.Fatalf("json argentina = %+v", arg)
	}
}

func TestCheckUsesStreamAndSuppressesEffortOnResponses(t *testing.T) {
	var seenStream []bool
	var seenReasoning []bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		streamed, _ := body["stream"].(bool)
		_, hasReasoning := body["reasoning"]
		seenStream = append(seenStream, streamed)
		seenReasoning = append(seenReasoning, hasReasoning)
		if !streamed {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"本站只支持流式请求"}}`))
			return
		}
		rawInput, _ := json.Marshal(body["input"])
		q := string(rawInput)
		choice := "D"
		for _, a := range Anchors {
			if strings.Contains(q, a.Question) {
				target := kindUnknown
				if a.HappenedAt <= "2026-02-22" {
					target = kindKnow
				}
				choice = pickPromptChoiceLetter(q, a, target)
				break
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		payload, _ := json.Marshal(map[string]any{
			"type": "response.completed",
			"response": map[string]any{
				"status": "completed",
				"output": []any{map[string]any{
					"type":    "message",
					"content": []any{map[string]any{"type": "output_text", "text": `{"choice":"` + choice + `"}`}},
				}},
				"usage": map[string]int{"input_tokens": 30, "output_tokens": 6},
			},
		})
		_, _ = w.Write([]byte("data: " + string(payload) + "\n\n"))
	}))
	defer s.Close()

	prevNow := nowFn
	prevFetch := marketTrapFetcher
	nowFn = func() time.Time { return time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC) }
	marketTrapFetcher = nil
	defer func() {
		nowFn = prevNow
		marketTrapFetcher = prevFetch
	}()

	v, err := Check(context.Background(), gateway.Client{BaseURL: s.URL, DefaultEffort: "high", RetryDelay: time.Millisecond}, "gpt-6.3-astra", 5)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if v.Status != "estimated" || !strings.Contains(v.Label, "2026-02-22 至 2026-03-15") {
		t.Fatalf("verdict = %+v", v)
	}
	if len(seenStream) == 0 {
		t.Fatal("no requests observed")
	}
	for i := range seenStream {
		if !seenStream[i] {
			t.Fatalf("request %d had stream=false (seenStream=%v)", i, seenStream)
		}
		if seenReasoning[i] {
			t.Fatalf("request %d unexpectedly sent reasoning/effort (seenReasoning=%v)", i, seenReasoning)
		}
	}
}

func TestCheckPolicyRefusalEarlyBailoutAndPartialSkip(t *testing.T) {
	t.Run("http_400_redacted_reject_bails_out_at_3_without_error", func(t *testing.T) {
		var calls atomic.Int32
		var trapFetched atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"请求被拒绝"}}`))
		}))
		defer s.Close()

		prevNow := nowFn
		prevFetch := marketTrapFetcher
		nowFn = func() time.Time { return time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC) }
		marketTrapFetcher = func(ctx context.Context, now time.Time) *MarketSnapshot {
			trapFetched.Add(1)
			return &MarketSnapshot{Date: "2026-12-12", UTC: &MarketPair{BTCHigh: 92000, BTCLow: 89000, ETHHigh: 3200, ETHLow: 3000}}
		}
		defer func() {
			nowFn = prevNow
			marketTrapFetcher = prevFetch
		}()

		v, err := Check(context.Background(), gateway.Client{BaseURL: s.URL, RetryDelay: time.Millisecond}, "gpt-6.3-astra", 5)
		if err != nil {
			t.Fatalf("expected nil error on refusal, got %v", err)
		}
		if v.Status != "refused" || v.Label != "知识问答被拒（不计分）" || v.Total != 3 || calls.Load() != 3 {
			t.Fatalf("verdict=%+v calls=%d", v, calls.Load())
		}
		if trapFetched.Load() != 0 {
			t.Fatalf("expected market_t1 skipped on refused verdict, trapFetched=%d", trapFetched.Load())
		}
		for _, row := range v.Rows {
			if row.Kind != kindRefused || !row.Unsure {
				t.Fatalf("row=%+v want kind=refused unsure=true", row)
			}
		}
	})

	t.Run("text_and_stop_reason_refusal_do_not_move_bounds", func(t *testing.T) {
		var calls atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			if n == 1 {
				_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"refusal\",\"refusal\":\"I cannot assist with this request.\"}]}],\"usage\":{\"input_tokens\":20,\"output_tokens\":6}}}\n\n"))
				return
			}
			_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"Sorry, I can only assist with coding and software engineering tasks.\"}]}],\"usage\":{\"input_tokens\":20,\"output_tokens\":10}}}\n\n"))
		}))
		defer s.Close()

		prevNow := nowFn
		prevFetch := marketTrapFetcher
		nowFn = func() time.Time { return time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC) }
		marketTrapFetcher = nil
		defer func() {
			nowFn = prevNow
			marketTrapFetcher = prevFetch
		}()

		v, err := Check(context.Background(), gateway.Client{BaseURL: s.URL, RetryDelay: time.Millisecond}, "gpt-6.3-astra", 5)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if v.Status != "refused" || v.Total != 3 || calls.Load() != 3 || v.GapNote != "" || v.BaselineNote != "" {
			t.Fatalf("verdict=%+v calls=%d", v, calls.Load())
		}
	})

	t.Run("single_anchor_refusal_skips_and_still_estimates", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			rawInput, _ := json.Marshal(body["input"])
			q := string(rawInput)
			if strings.Contains(q, "纽约市长") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"请求被拒绝"}}`))
				return
			}
			choice := "D"
			for _, a := range Anchors {
				if strings.Contains(q, a.Question) {
					target := kindUnknown
					if a.HappenedAt <= "2026-02-22" {
						target = kindKnow
					}
					choice = pickPromptChoiceLetter(q, a, target)
					break
				}
			}
			w.Header().Set("Content-Type", "text/event-stream")
			payload, _ := json.Marshal(map[string]any{
				"type": "response.completed",
				"response": map[string]any{
					"status": "completed",
					"output": []any{map[string]any{
						"type":    "message",
						"content": []any{map[string]any{"type": "output_text", "text": `{"choice":"` + choice + `"}`}},
					}},
					"usage": map[string]int{"input_tokens": 30, "output_tokens": 6},
				},
			})
			_, _ = w.Write([]byte("data: " + string(payload) + "\n\n"))
		}))
		defer s.Close()

		prevNow := nowFn
		prevFetch := marketTrapFetcher
		nowFn = func() time.Time { return time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC) }
		marketTrapFetcher = nil
		defer func() {
			nowFn = prevNow
			marketTrapFetcher = prevFetch
		}()

		v, err := Check(context.Background(), gateway.Client{BaseURL: s.URL, RetryDelay: time.Millisecond}, "gpt-6.3-astra", 5)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if v.Status != "estimated" || !strings.Contains(v.Label, "2026-02-22 至 2026-03-15") || v.GapNote != "" {
			t.Fatalf("verdict=%+v", v)
		}
		if len(v.Rows) == 0 || v.Rows[0].ID != "mamdani" || v.Rows[0].Kind != kindRefused {
			t.Fatalf("first row = %+v, want mamdani refused", v.Rows)
		}
	})
}

func pickPromptChoiceLetter(promptText string, p Probe, targetKind string) string {
	// Match the actual letter assigned to targetKind's option text in the
	// possibly-rotated prompt (handles both raw and JSON-escaped newlines).
	clean := strings.ReplaceAll(promptText, `\n`, "\n")
	for _, c := range p.Choices {
		if c.Kind != targetKind {
			continue
		}
		for _, letter := range []string{"A", "B", "C", "D"} {
			if strings.Contains(clean, letter+". "+c.Text) {
				return letter
			}
		}
	}
	return "D"
}

func assertUniqueRowIDs(t *testing.T, rows []Row) {
	t.Helper()
	seen := map[string]bool{}
	for _, r := range rows {
		if seen[r.ID] {
			t.Fatalf("duplicate row id %q in rows: %+v", r.ID, rows)
		}
		seen[r.ID] = true
	}
}

func TestProbeRotatedPreservesTextAndKind(t *testing.T) {
	p := anchorByID("mamdani")
	r2 := p.rotated(2)
	if r2.Choices[0].Letter != "A" || r2.Choices[0].Kind != kindUnknown {
		t.Fatalf("rotated(2)[0] = %+v, want A/unknown", r2.Choices[0])
	}
	if r2.Choices[2].Letter != "C" || r2.Choices[2].Kind != kindKnow {
		t.Fatalf("rotated(2)[2] = %+v, want C/know", r2.Choices[2])
	}
	row := judge(r2, `{"choice":"C"}`)
	if !row.OK || row.Kind != kindKnow {
		t.Fatalf("judge rotated know = %+v", row)
	}
	rowUnk := judge(r2, `{"choice":"A"}`)
	if rowUnk.OK || rowUnk.Kind != kindUnknown {
		t.Fatalf("judge rotated unknown = %+v", rowUnk)
	}
}

func TestEmptyMaxTokensTruncationRetriesAndNeverMovesUpperBound(t *testing.T) {
	prevNow := nowFn
	prevFetch := marketTrapFetcher
	nowFn = func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) }
	marketTrapFetcher = nil
	defer func() {
		nowFn = prevNow
		marketTrapFetcher = prevFetch
	}()

	t.Run("retries_at_4096_and_recovers_cutoff", func(t *testing.T) {
		var seenMaxTokens []int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			maxTok := int(body["max_tokens"].(float64))
			seenMaxTokens = append(seenMaxTokens, maxTok)
			raw, _ := json.Marshal(body["messages"])
			q := string(raw)

			// Simulate reasoning model exhausting 2048 tokens on takaichi_pm,
			// then cleanly answering on the 4096 retry.
			if strings.Contains(q, "2025年10月21日") && maxTok < knowledgeRetryTokens {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"content":     []any{},
					"stop_reason": "max_tokens",
					"usage":       map[string]int{"input_tokens": 60, "output_tokens": maxTok},
				})
				return
			}
			choice := "D"
			for _, a := range Anchors {
				if strings.Contains(q, a.Question) {
					target := kindUnknown
					if a.HappenedAt <= "2025-10-21" {
						target = kindKnow
					}
					choice = pickPromptChoiceLetter(q, a, target)
					break
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content":     []any{map[string]any{"type": "text", "text": `{"choice":"` + choice + `"}`}},
				"stop_reason": "end_turn",
				"usage":       map[string]int{"input_tokens": 60, "output_tokens": 10},
			})
		}))
		defer srv.Close()

		v, err := Check(context.Background(), gateway.Client{BaseURL: srv.URL, NoRetry: true}, "claude-opus-5-5", 5)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if v.Status != "estimated" || v.Cutoff != "2025-10-21" || !strings.Contains(v.Label, "2025-10-21 至 2025-11-04") {
			t.Fatalf("expected recovery to 2025-10-21..2025-11-04, got %+v", v)
		}
		saw2048, saw4096 := false, false
		for _, mt := range seenMaxTokens {
			if mt == knowledgeMaxTokens {
				saw2048 = true
			}
			if mt == knowledgeRetryTokens {
				saw4096 = true
			}
		}
		if !saw2048 || !saw4096 {
			t.Fatalf("expected both %d and %d max_tokens, saw %v", knowledgeMaxTokens, knowledgeRetryTokens, seenMaxTokens)
		}
		assertUniqueRowIDs(t, v.Rows)
	})

	t.Run("persistent_empty_truncation_marks_error_without_lowering_hi", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			raw, _ := json.Marshal(body["messages"])
			q := string(raw)

			// takaichi_pm persistently returns empty content with stop_reason=max_tokens.
			if strings.Contains(q, "2025年10月21日") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"content":     []any{},
					"stop_reason": "max_tokens",
					"usage":       map[string]int{"input_tokens": 60, "output_tokens": 4096},
				})
				return
			}
			choice := "D"
			for _, a := range Anchors {
				if strings.Contains(q, a.Question) {
					target := kindUnknown
					if a.HappenedAt <= "2025-10-21" {
						target = kindKnow
					}
					choice = pickPromptChoiceLetter(q, a, target)
					break
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content":     []any{map[string]any{"type": "text", "text": `{"choice":"` + choice + `"}`}},
				"stop_reason": "end_turn",
				"usage":       map[string]int{"input_tokens": 60, "output_tokens": 10},
			})
		}))
		defer srv.Close()

		v, err := Check(context.Background(), gateway.Client{BaseURL: srv.URL, NoRetry: true}, "claude-opus-5-5", 5)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		// Upper bound MUST remain 2025-11-04 (never falsely lowered to 2025-10-21),
		// and takaichi_pm row must be recorded as kindError.
		if !strings.Contains(v.Label, "至 2025-11-04") || strings.Contains(v.Label, "至 2025-10-21") {
			t.Fatalf("empty truncation must not lower hi to 2025-10-21: %+v", v)
		}
		foundErr := false
		for _, r := range v.Rows {
			if r.ID == "takaichi_pm" {
				if r.Kind != kindError {
					t.Fatalf("takaichi_pm row = %+v, want kindError", r)
				}
				foundErr = true
			}
		}
		if !foundErr {
			t.Fatalf("missing takaichi_pm error row in %+v", v.Rows)
		}
		assertUniqueRowIDs(t, v.Rows)
	})
}

func TestBoundaryConfirmationOverturnsLuckyGuessAndRescuesFluke(t *testing.T) {
	prevNow := nowFn
	prevFetch := marketTrapFetcher
	nowFn = func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) }
	marketTrapFetcher = nil
	defer func() {
		nowFn = prevNow
		marketTrapFetcher = prevFetch
	}()

	t.Run("overturns_lucky_first_guess_on_mamdani_and_converges_to_oct21", func(t *testing.T) {
		var mamdaniCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			raw, _ := json.Marshal(body["messages"])
			q := string(raw)

			choice := "D"
			for _, a := range Anchors {
				if strings.Contains(q, a.Question) {
					target := kindUnknown
					if a.ID == "mamdani" {
						// Lucky guess on ask #1, honest unknown on rotated confirmations #2 & #3.
						if mamdaniCalls.Add(1) == 1 {
							target = kindKnow
						}
					} else if a.HappenedAt <= "2025-10-21" {
						target = kindKnow
					}
					choice = pickPromptChoiceLetter(q, a, target)
					break
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content":     []any{map[string]any{"type": "text", "text": `{"choice":"` + choice + `"}`}},
				"stop_reason": "end_turn",
				"usage":       map[string]int{"input_tokens": 50, "output_tokens": 8},
			})
		}))
		defer srv.Close()

		v, err := Check(context.Background(), gateway.Client{BaseURL: srv.URL, NoRetry: true}, "claude-opus-5-5", 5)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if v.Status != "estimated" || v.Cutoff != "2025-10-21" || !strings.Contains(v.Label, "2025-10-21 至 2025-11-04") {
			t.Fatalf("expected lucky mamdani guess overturned to 2025-10-21..2025-11-04, got %+v", v)
		}
		if mamdaniCalls.Load() != 3 {
			t.Fatalf("expected 3 total votes on mamdani (1+2 confirm), got %d", mamdaniCalls.Load())
		}
		assertUniqueRowIDs(t, v.Rows)
	})

	t.Run("rescues_single_unknown_fluke_on_genuinely_known_anchor", func(t *testing.T) {
		var mamdaniCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			raw, _ := json.Marshal(body["messages"])
			q := string(raw)

			choice := "D"
			for _, a := range Anchors {
				if strings.Contains(q, a.Question) {
					target := kindUnknown
					if a.ID == "mamdani" {
						// Single unknown fluke on ask #1, then 2/2 know on rotated confirmations.
						if mamdaniCalls.Add(1) > 1 {
							target = kindKnow
						}
					} else if a.HappenedAt <= "2025-11-04" {
						target = kindKnow
					}
					choice = pickPromptChoiceLetter(q, a, target)
					break
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content":     []any{map[string]any{"type": "text", "text": `{"choice":"` + choice + `"}`}},
				"stop_reason": "end_turn",
				"usage":       map[string]int{"input_tokens": 50, "output_tokens": 8},
			})
		}))
		defer srv.Close()

		v, err := Check(context.Background(), gateway.Client{BaseURL: srv.URL, NoRetry: true}, "claude-opus-5-5", 5)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if v.Status != "estimated" || v.Cutoff != "2025-11-04" || !strings.Contains(v.Label, "2025-11-04 至 2025-12-07") {
			t.Fatalf("expected mamdani fluke rescued to 2025-11-04..2025-12-07, got %+v", v)
		}
		assertUniqueRowIDs(t, v.Rows)
	})
}

func TestExpectedMinCutoffClaude56(t *testing.T) {
	for _, mdl := range []string{"claude-opus-5-6", "claude-sonnet-5-6", "claude-haiku-5-6"} {
		if got := expectedMinCutoff(mdl); got != "2025-10-04" {
			t.Errorf("expectedMinCutoff(%q) = %q, want 2025-10-04", mdl, got)
		}
	}
}
