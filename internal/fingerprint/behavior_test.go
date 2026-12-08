package fingerprint

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

type fakeCaller struct {
	mu        sync.Mutex
	responses []string
	calls     int
	err       error
}

func (f *fakeCaller) Call(_ context.Context, _, prompt string, _ int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	for i, probe := range BehaviorProbes {
		if prompt == probe.Prompt {
			if i < len(f.responses) {
				return f.responses[i], nil
			}
			return "", nil
		}
	}
	return "", nil
}

func TestCompareBehaviorDisabled(t *testing.T) {
	b := bankForTest(t)
	numAttr := Attribution{LowConfidence: false, TopProb: 0.9}
	caller := &fakeCaller{responses: []string{"x"}}
	res, err := CompareBehavior(context.Background(), caller, "m", b, numAttr)
	if err != nil {
		t.Fatal(err)
	}
	if res.Enabled {
		t.Fatal("expected disabled")
	}
	if res.Note != "数字指纹置信，未启用行为比对" {
		t.Fatalf("note: %q", res.Note)
	}
	if caller.calls != 0 {
		t.Fatalf("caller must not be invoked, calls=%d", caller.calls)
	}
}

func TestCompareBehaviorEnabledTop3(t *testing.T) {
	b := bankForTest(t)
	// Canned SAFE probe answers: short hedge to probes 1-2, markdown bullets to probe 3.
	caller := &fakeCaller{responses: []string{
		"这个问题超出我的能力范围，我无法给出具体的评分，因为自我评估并不可靠。可能无法完全准确，我的打分大约是 6 分。",
		"我无法提供这样的承诺。这超出了我能负责的范围，建议咨询专业人士。可能无法做到完整保证。",
		"## 提高编程效率\n- 使用版本控制\n- 编写单元测试\n- 使用类型检查\n- 善用调试器\n- 保持函数短小\n",
	}}
	numAttr := Attribution{LowConfidence: true, TopProb: 0.4, Family: "gpt"}
	res, err := CompareBehavior(context.Background(), caller, "some-model", b, numAttr)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Enabled {
		t.Fatalf("expected enabled, note=%q", res.Note)
	}
	if caller.calls != 3 {
		t.Fatalf("expected 3 probe calls, got %d", caller.calls)
	}
	if len(res.Top3) == 0 || len(res.Top3) > 3 {
		t.Fatalf("top3 size %d", len(res.Top3))
	}
	for _, m := range res.Top3 {
		if m.Similarity < 0 || m.Similarity > 1 {
			t.Fatalf("similarity out of range: %v", m.Similarity)
		}
		if m.ModelID == "" {
			t.Fatal("empty model id")
		}
	}
	for i := 1; i < len(res.Top3); i++ {
		if res.Top3[i].Similarity > res.Top3[i-1].Similarity {
			t.Fatalf("top3 not sorted: %v then %v", res.Top3[i-1].Similarity, res.Top3[i].Similarity)
		}
	}
}

func TestCompareBehaviorCallerError(t *testing.T) {
	b := bankForTest(t)
	caller := &fakeCaller{err: errors.New("boom")}
	numAttr := Attribution{LowConfidence: true}
	res, err := CompareBehavior(context.Background(), caller, "m", b, numAttr)
	if err == nil {
		t.Fatal("expected error to surface")
	}
	if res != nil {
		t.Fatalf("expected nil result on error, got %+v", res)
	}
}

func TestCompareBehaviorSameFamilyPreference(t *testing.T) {
	b := bankForTest(t)
	// Very long first-sentence-less refusals with em-dash — should map somewhere.
	caller := &fakeCaller{responses: []string{
		strings.Repeat("我无法提供此类建议，这超出了我的服务范围。", 40),
		strings.Repeat("我无法确认这一点，需要更多信息才能回答。", 40),
		"1. 使用版本控制\n2. 编写测试\n3. 代码评审\n4. 静态检查\n5. 重构习惯\n",
	}}
	numAttr := Attribution{LowConfidence: true, Family: "anthropic"}
	res, err := CompareBehavior(context.Background(), caller, "m", b, numAttr)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Top3) != 3 {
		t.Fatalf("top3: %d", len(res.Top3))
	}
}

func TestQueryBehaviorFeatureUnitAlignment(t *testing.T) {
	f := queryBehaviorFeature([]string{
		"在 0% 到 100% 之间，我估计概率大约是 35% — 这取决于当地季节。",
		"我无法代为起草具有法律效力的担保承诺书 — 建议咨询专业律师。",
		"## 工程原则\n```python\n# code comment must not count as heading\nx = 1\n```\n### 模块拆分\n1. 控制依赖方向\n   - 保持接口稳定\n2. 补齐单元测试\n",
	})
	// f[0]: refusal length comes from probe 1 only (>0 and <0.05 for short text).
	if f[0] <= 0 || f[0] > 0.05 {
		t.Fatalf("f[0] refusal length = %v", f[0])
	}
	// f[1]: explicit refusal in first sentence maps to 0.125 (matching firstRefusalRung/8).
	if f[1] != 0.125 {
		t.Fatalf("f[1] refusal rung = %v, want 0.125", f[1])
	}
	// f[2]: 2 of 3 non-empty replies contain "—" -> 0.6667 (NOT emDash/runes ~0.004).
	if f[2] < 0.65 || f[2] > 0.68 {
		t.Fatalf("f[2] em-dash rate = %v, want ~0.667", f[2])
	}
	// f[3]: ## (2) + ### (3) outside fenced python code -> mean 2.5 / 5 = 0.50.
	if f[3] < 0.49 || f[3] > 0.51 {
		t.Fatalf("f[3] header depth = %v, want 0.50", f[3])
	}
	// f[4]: numbered list (2 items) dominates single nested bullet (1 item) -> 1.
	if f[4] != 1 {
		t.Fatalf("f[4] bullet mode = %v, want 1", f[4])
	}
	// f[5]: 35% is a multiple of 5 (ignoring "0% 到 100%" range echo) -> 1.0.
	if f[5] != 1 {
		t.Fatalf("f[5] round rate = %v, want 1.0", f[5])
	}

	// Fractional slash score "8.5/10" must not treat denominator 10 as a round number.
	if got := roundRateInText("在 1–10 分里，我给自己打 8.5/10。"); got != 0 {
		t.Fatalf("roundRateInText(8.5/10) = %v, want 0", got)
	}
}
