package fingerprint

import (
	"encoding/json"
	"testing"
)

func TestLocalReferenceValidationAndIdempotence(t *testing.T) {
	var b Bank
	if err := json.Unmarshal(bankGenerated, &b); err != nil {
		t.Fatal(err)
	}
	n := len(b.Numeric.Models)
	ref := LocalReference{ID: "fixture-local", Aliases: []string{"fixture-alias"}, Family: "deepseek", FamilyName: "DeepSeek", Source: "https://fixture.invalid"}
	nums := make([]int, 300)
	for i := range nums {
		nums[i] = 1 + (i*71)%355
	}
	for i := 0; i < 36; i++ {
		ref.Samples = append(ref.Samples, nums)
	}
	if err := AddLocalReference(&b, ref); err != nil {
		t.Fatal(err)
	}
	if err := AddLocalReference(&b, ref); err != nil {
		t.Fatal(err)
	}
	if len(b.Numeric.Models) != n+1 || b.NumericModel("fixture-alias").ID != "fixture-local" {
		t.Fatal("alias duplicate or missing")
	}
	ref.Samples[0] = []int{999}
	if err := AddLocalReference(&b, ref); err == nil {
		t.Fatal("invalid sample accepted")
	}
}

func TestNumericModelRelayPrefixesAndVariants(t *testing.T) {
	var b Bank
	if err := json.Unmarshal(bankGenerated, &b); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ query, wantID string }{
		{"[kiro]claude-haiku-5-5-thinking", "claude-haiku-5.5"},
		{"[kiro]claude-haiku-5-5-nothinking", "claude-haiku-5.5"},
		{"claude-opus-5.5", "claude-opus-5.5"},
		{"[ent-0.1]gemini-4-argon", "gemini-4-argon"},
		{"deepseek-v4-1-flash-1017", "deepseek-v4.1-flash-1017"},
		{"gpt-6.1-sol", "gpt-6-astra"},
		{"openai/gpt-6.1-sol", "gpt-6-astra"},
		{"[ent-0.1]gpt-6-1-sol", "gpt-6-astra"},
		{"deepseek/deepseek-v4.1-flash-1214-free", "deepseek-v4.1-flash-1214"},
		{"deepseek/deepseek-v4.1-flash-1214:free", "deepseek-v4.1-flash-1214"},
		{"deepseek-v4.1-flash-free", "deepseek-v4.1-flash"},
		{"deepseek-v4.1-flash-abliterated", "deepseek-v4.1-flash"},
		{"deepseek-v4.1-flash-1214-unc", "deepseek-v4.1-flash-1214"},
		{"deepseek-v4.1-flash-1214-uncensored", "deepseek-v4.1-flash-1214"},
		{"deepseek-v4.1-flash-1017-uncensored", "deepseek-v4.1-flash-1017"},
		{"claude-opus-5-5-high", "claude-opus-5.5"},
		{"claude-opus-5-5-thinking:free", "claude-opus-5.5"},
		{"anthropic/claude-opus-5-5-discount", "claude-opus-5.5"},
		{"claude-opus-5-5:discount", "claude-opus-5.5"},
		{"claude-opus-5-5[1m]", "claude-opus-5.5"},
		{"[codex] gpt-6.3-astra  [不补]", "gpt-6.3-astra"},
		{"[薄][次]gemini-4-neon[0.1]", "gemini-4-neon"},
		{"[官逆]gemini-4-argon-high", "gemini-4-argon"},
		{"gemini-4-hydrogen-xhigh", "gemini-4-hydrogen"},
		{"openai/gpt-6.3-astra:nitro", "gpt-6.3-astra"},
	}
	for _, tc := range cases {
		m := b.NumericModel(tc.query)
		if m == nil {
			t.Fatalf("NumericModel(%q) = nil, want %q", tc.query, tc.wantID)
		}
		if m.ID != tc.wantID {
			t.Errorf("NumericModel(%q) = %q, want %q", tc.query, m.ID, tc.wantID)
		}
	}
}

func TestDeepSeekV41Flash1214BaselineLoaded(t *testing.T) {
	b, err := LoadBank()
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"deepseek-flash", "deepseek-v4.1-flash-1214", "deepseek-v4-1-flash-1214", "[relay]deepseek-v4.1-flash-1214"} {
		m := b.NumericModel(query)
		if m == nil || m.ID != "deepseek-v4.1-flash-1214" {
			t.Fatalf("NumericModel(%q) = %+v, want deepseek-v4.1-flash-1214", query, m)
		}
		if m.ReferenceSamples < 60 {
			t.Fatalf("ReferenceSamples = %d, want >= 60", m.ReferenceSamples)
		}
	}
	for _, legacy := range []string{"deepseek-v4.1-flash-1017", "deepseek-v4.1-flash-0910"} {
		m := b.NumericModel(legacy)
		if m == nil || m.ID != legacy {
			t.Fatalf("legacy baseline %q lost: %+v", legacy, m)
		}
	}
}
