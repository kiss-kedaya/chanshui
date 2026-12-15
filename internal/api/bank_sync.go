package api

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/kiss-kedaya/chanshui/internal/fingerprint"
	"github.com/kiss-kedaya/chanshui/internal/tokenizer"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	bankStateKey           = "lm-detector-bank-v2"
	tokenizerBankStateKey  = "dubias-tokenizer-bank-v1"
	latestBankCommitURL    = "https://api.github.com/repos/Ikaleio/dubias/commits/main"
	maxBankSyncBytes       = 64 << 20
	maxTokenizerSyncBytes  = 4 << 20
	bankSyncHTTPTimeout    = 60 * time.Second
	bankSyncAttemptTimeout = 90 * time.Second
)

var commitPattern = regexp.MustCompile("^[a-f0-9]{40}$")

func (s *Server) currentBank() *fingerprint.Bank {
	s.bankMu.RLock()
	defer s.bankMu.RUnlock()
	return s.bank
}
func (s *Server) currentTokenizerBank() *tokenizer.Bank {
	s.bankMu.RLock()
	defer s.bankMu.RUnlock()
	return s.tokenizerBank
}
func (s *Server) loadCachedBank() {
	raw, e := s.store.LoadRuntimeState(s.ctx, bankStateKey)
	if e == nil {
		var b fingerprint.Bank
		if json.Unmarshal(raw, &b) == nil && fingerprint.MergeLocalReferences(&b) == nil && s.mergeCustomReferences(&b) == nil {
			s.bank = &b
		}
	}
	if tokRaw, e := s.store.LoadRuntimeState(s.ctx, tokenizerBankStateKey); e == nil {
		if tb, err := tokenizer.ParseBank(tokRaw); err == nil {
			s.tokenizerBank = tb
		}
	}
}
func (s *Server) publishTokenizerBank(ctx context.Context, tb *tokenizer.Bank) error {
	if err := tokenizer.ValidateBank(tb); err != nil {
		return err
	}
	raw, err := json.Marshal(tb)
	if err != nil {
		return err
	}
	if err := s.store.SaveRuntimeState(ctx, tokenizerBankStateKey, raw); err != nil {
		return err
	}
	s.bankMu.Lock()
	s.tokenizerBank = tb
	s.bankMu.Unlock()
	return nil
}
func (s *Server) publishBank(ctx context.Context, b *fingerprint.Bank) error {
	s.bankWriteMu.Lock()
	defer s.bankWriteMu.Unlock()
	// Never append local centroids into a snapshot already used by jobs.
	copyRaw, e := json.Marshal(b)
	if e != nil {
		return e
	}
	var next fingerprint.Bank
	if e = json.Unmarshal(copyRaw, &next); e != nil {
		return e
	}
	b = &next
	if e := fingerprint.MergeLocalReferences(b); e != nil {
		return e
	}
	if e := s.mergeCustomReferences(b); e != nil {
		return e
	}
	raw, e := json.Marshal(b)
	if e != nil {
		return e
	}
	if e = s.store.SaveRuntimeState(ctx, bankStateKey, raw); e != nil {
		return e
	}
	s.bankMu.Lock()
	s.bank = b
	s.bankMu.Unlock()
	return nil
}
func fetchSyncJSON(ctx context.Context, c *http.Client, url string, out any) error {
	return fetchSyncJSONWithLimit(ctx, c, url, maxBankSyncBytes, out)
}

func fetchSyncJSONWithLimit(ctx context.Context, c *http.Client, url string, limit int64, out any) error {
	req, e := http.NewRequestWithContext(ctx, "GET", url, nil)
	if e != nil {
		return e
	}
	req.Header.Set("User-Agent", "chanshui-model-bank-sync")
	if strings.EqualFold(req.URL.Hostname(), "api.github.com") {
		req.Header.Set("Accept", "application/vnd.github+json")
		if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	} else {
		req.Header.Set("Accept", "application/json")
	}
	resp, e := c.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("bank source HTTP %d", resp.StatusCode)
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil {
		return e
	}
	if int64(len(raw)) > limit {
		if limit >= 1<<20 && limit%(1<<20) == 0 {
			return fmt.Errorf("bank payload exceeds %d MiB limit", limit>>20)
		}
		return fmt.Errorf("bank payload exceeds %d byte limit", limit)
	}
	return json.Unmarshal(raw, out)
}
func (s *Server) syncBank(ctx context.Context, c *http.Client) error {
	var head struct {
		SHA string `json:"sha"`
	}
	if e := fetchSyncJSON(ctx, c, latestBankCommitURL, &head); e != nil {
		return e
	}
	if !commitPattern.MatchString(head.SHA) {
		return fmt.Errorf("invalid source commit")
	}
	current := s.currentBank()
	if current.Source["commit"] == head.SHA {
		return nil
	}
	var remote struct {
		fingerprint.NumericBank
		BuiltAt string `json:"built_at"`
	}
	url := "https://raw.githubusercontent.com/Ikaleio/dubias/" + head.SHA + "/data/unified_bank.json"
	if e := fetchSyncJSON(ctx, c, url, &remote); e != nil {
		return e
	}
	next := &fingerprint.Bank{Numeric: remote.NumericBank, Behavioral: current.Behavioral, Source: map[string]string{"repository": "Ikaleio/dubias", "commit": head.SHA, "path": "data/unified_bank.json", "built_at": remote.BuiltAt, "synced_at": time.Now().UTC().Format(time.RFC3339)}}
	if err := s.publishBank(ctx, next); err != nil {
		return err
	}
	// Best-effort sync of upstream tokenizer_bank.json at the same commit SHA;
	// failures retain the verified embedded/cached tokenizer bank.
	tokURL := "https://raw.githubusercontent.com/Ikaleio/dubias/" + head.SHA + "/data/tokenizer_bank.json"
	var remoteTok tokenizer.Bank
	if err := fetchSyncJSONWithLimit(ctx, c, tokURL, maxTokenizerSyncBytes, &remoteTok); err == nil {
		_ = s.publishTokenizerBank(ctx, &remoteTok)
	}
	return nil
}
func (s *Server) startBankSync() {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = nil
		defer tr.CloseIdleConnections()
		client := &http.Client{
			Transport:     tr,
			Timeout:       bankSyncHTTPTimeout,
			CheckRedirect: checkSyncRedirect,
		}
		for {
			ctx, cancel := context.WithTimeout(s.ctx, bankSyncAttemptTimeout)
			e := s.syncBank(ctx, client)
			cancel()
			delay := 6 * time.Hour
			if e != nil {
				if s.ctx.Err() != nil {
					return
				}
				log.Printf("model bank sync unavailable (%v); retaining last verified bank", e)
				delay = 5 * time.Minute
			} else {
				log.Print("model bank background sync checked")
			}
			timer := time.NewTimer(delay)
			select {
			case <-s.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
}

func checkSyncRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return fmt.Errorf("too many sync redirects")
	}
	if !strings.EqualFold(req.URL.Scheme, "https") || !isAllowedSyncHost(req.URL.Hostname()) {
		return fmt.Errorf("sync redirect blocked: %s", req.URL.Hostname())
	}
	return nil
}

func isAllowedSyncHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "api.github.com", "raw.githubusercontent.com", "github.com":
		return true
	default:
		return false
	}
}
