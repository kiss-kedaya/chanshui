package tokenizer

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

//go:embed tokenizer_bank.json
var embeddedBank []byte

// Probe is one differential probe string. The request sends
// Wrapper.Prefix + Text + Wrapper.Suffix as the sole user message.
type Probe struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Text     string `json:"text"`
}

// Class is one open-tokenizer lineage whose token counts agree on the probes.
type Class struct {
	ID           string           `json:"id"`
	Lab          string           `json:"lab"`
	LabName      string           `json:"lab_name"`
	Series       string           `json:"series"`
	SeriesZh     string           `json:"series_zh"`
	Members      []string         `json:"members"`
	Aliases      []string         `json:"aliases"`
	Counts       []int            `json:"counts"`
	Alternatives map[string][]int `json:"alternatives,omitempty"`
	Note         string           `json:"note,omitempty"`
}

// APIModel maps a first-party API model ID regex to its published tokenizer class
// (empty/nil Class means the vendor has not published its tokenizer).
type APIModel struct {
	Pattern string  `json:"pattern"`
	Vendor  string  `json:"vendor"`
	Class   *string `json:"class"`
}

// Wrapper holds the fixed prefix and suffix used to cancel hidden prompt overhead.
type Wrapper struct {
	Prefix string `json:"prefix"`
	Suffix string `json:"suffix"`
}

// SourceMeta records upstream build provenance of the tokenizer bank.
type SourceMeta struct {
	Tool                  string `json:"tool"`
	ArchiveManifestSHA256 string `json:"archive_manifest_sha256"`
	Tokenizers            int    `json:"tokenizers"`
	Candidates            int    `json:"candidates"`
}

// Bank is the Ikaleio/dubias tokenizer-bank-v1 reference dataset.
type Bank struct {
	Schema      string     `json:"schema"`
	GeneratedAt string     `json:"generated_at"`
	Source      SourceMeta `json:"source"`
	Wrapper     Wrapper    `json:"wrapper"`
	Probes      []Probe    `json:"probes"`
	Classes     []Class    `json:"classes"`
	APIModels   []APIModel `json:"api_models"`

	prepOnce sync.Once
	prep     *preparedBank
}

// LoadBank parses and validates the embedded tokenizer bank.
func LoadBank() (*Bank, error) {
	return ParseBank(embeddedBank)
}

// ParseBank unmarshals and validates a tokenizer-bank-v1 JSON payload.
func ParseBank(raw []byte) (*Bank, error) {
	var b Bank
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	if err := ValidateBank(&b); err != nil {
		return nil, err
	}
	return &b, nil
}

// ValidateBank rejects stale, truncated, or malformed tokenizer banks before use.
func ValidateBank(b *Bank) error {
	if b == nil || b.Schema != "tokenizer-bank-v1" {
		return fmt.Errorf("tokenizer bank schema must be tokenizer-bank-v1")
	}
	if len(b.Probes) == 0 || len(b.Classes) < 2 {
		return fmt.Errorf("tokenizer bank requires probes and at least 2 classes")
	}
	if b.Wrapper.Prefix == "" || b.Wrapper.Suffix == "" {
		return fmt.Errorf("tokenizer bank requires non-empty wrapper prefix and suffix")
	}
	ids := make(map[string]bool, len(b.Classes))
	for _, cls := range b.Classes {
		if strings.TrimSpace(cls.ID) == "" || ids[cls.ID] {
			return fmt.Errorf("duplicate or empty tokenizer class id %q", cls.ID)
		}
		ids[cls.ID] = true
		if len(cls.Counts) != len(b.Probes) {
			return fmt.Errorf("tokenizer class %q count length %d != probes %d", cls.ID, len(cls.Counts), len(b.Probes))
		}
		for _, alias := range cls.Aliases {
			if _, err := compileModelPattern(alias); err != nil {
				return fmt.Errorf("invalid alias regex %q in class %q: %w", alias, cls.ID, err)
			}
		}
	}
	for _, am := range b.APIModels {
		if am.Class != nil && !ids[*am.Class] {
			return fmt.Errorf("api_model %q references unknown class %q", am.Pattern, *am.Class)
		}
		if _, err := compileModelPattern(am.Pattern); err != nil {
			return fmt.Errorf("invalid api_model regex %q: %w", am.Pattern, err)
		}
	}
	return nil
}

// modelMatcher compiles upstream JS regex patterns including simple negative
// lookahead clauses such as "^deepseek-r1(?!-distill)" that RE2 does not parse natively.
type modelMatcher struct {
	re        *regexp.Regexp
	prefixRe  *regexp.Regexp
	excludeRe *regexp.Regexp
	suffixRe  *regexp.Regexp
}

func compileModelPattern(pattern string) (*modelMatcher, error) {
	if idx := strings.Index(pattern, "(?!"); idx >= 0 {
		// Find matching closing parenthesis for the negative lookahead group.
		depth := 0
		end := -1
		for i := idx; i < len(pattern); i++ {
			if pattern[i] == '\\' && i+1 < len(pattern) {
				i++
				continue
			}
			if pattern[i] == '(' {
				depth++
			} else if pattern[i] == ')' {
				depth--
				if depth == 0 {
					end = i
					break
				}
			}
		}
		if end > idx+3 {
			prefix := pattern[:idx]
			forbid := pattern[idx+3 : end]
			suffix := pattern[end+1:]
			preRe, err := regexp.Compile("(?i)" + prefix)
			if err != nil {
				return nil, err
			}
			exRe, err := regexp.Compile("(?i)^(?:" + forbid + ")")
			if err != nil {
				return nil, err
			}
			var sufRe *regexp.Regexp
			if suffix != "" {
				sufRe, err = regexp.Compile("(?i)^(?:" + suffix + ")")
				if err != nil {
					return nil, err
				}
			}
			return &modelMatcher{prefixRe: preRe, excludeRe: exRe, suffixRe: sufRe}, nil
		}
	}
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return nil, err
	}
	return &modelMatcher{re: re}, nil
}

func (m *modelMatcher) MatchString(s string) bool {
	if m.re != nil {
		return m.re.MatchString(s)
	}
	locs := m.prefixRe.FindAllStringIndex(s, -1)
	for _, loc := range locs {
		rest := s[loc[1]:]
		if m.excludeRe.MatchString(rest) {
			continue
		}
		if m.suffixRe == nil || m.suffixRe.MatchString(rest) {
			return true
		}
	}
	return false
}

// WrapProbe wraps probe text with the bank's fixed prefix and suffix.
func (b *Bank) WrapProbe(text string) string {
	return b.Wrapper.Prefix + text + b.Wrapper.Suffix
}
