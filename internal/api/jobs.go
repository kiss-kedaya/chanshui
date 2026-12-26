package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"github.com/kiss-kedaya/chanshui/internal/history"
	"github.com/kiss-kedaya/chanshui/internal/integrity"
	"github.com/kiss-kedaya/chanshui/internal/iq"
	"log"
	"net/http"
	"strings"

	"time"
)

type queuedJob struct {
	task     *Task
	request  Request
	selected map[string]bool
	ctx      context.Context
	clientIP string
}

func controlHash(value string) string {
	h := sha256.Sum256([]byte(value))
	return hex.EncodeToString(h[:])
}

// visitorHashOf returns the hashed anonymous visitor identifier of the
// submitting browser, or "" when the client sent none. The raw value is never
// stored: only this hash is kept, so the column is useless on its own.
func visitorHashOf(r *http.Request) string {
	v := strings.TrimSpace(r.Header.Get("X-Visitor-ID"))
	if !visitorIDValid(v) {
		return ""
	}
	return controlHash(v)
}

// visitorIDValid accepts the 32-hex identifier the frontend generates.
func visitorIDValid(v string) bool {
	if len(v) != 32 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
func controlHashMatches(value, expected string) bool {
	if value == "" || expected == "" {
		return false
	}
	got := controlHash(value)
	return len(got) == len(expected) && subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}
func (s *Server) startWorkers() {
	for i := 0; i < s.opts.Workers; i++ {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			for {
				select {
				case <-s.ctx.Done():
					return
				case j := <-s.queue:
					func(j queuedJob) {
						defer s.releaseActiveJob(j.clientIP)
						j.task.mu.Lock()
						if j.task.Status == "queued" {
							j.task.Status = "running"
						}
						j.task.mu.Unlock()
						s.persist(j.task)
						s.run(j.ctx, j.task, j.request, j.selected)
						j.request.Key = ""
					}(j)
				}
			}
		}()
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				s.cleanup()
			}
		}
	}()
}
func (s *Server) cleanup() {
	now := time.Now()
	for batch := 0; batch < 20; batch++ {
		n, e := s.store.PurgeExpired(s.ctx, now)
		if e != nil {
			if s.ctx.Err() == nil {
				log.Printf("expired-job cleanup failed: %v", e)
			}
			break
		}
		if n < 500 {
			break
		}
	}
	s.mu.Lock()
	for id, t := range s.tasks {
		t.mu.Lock()
		expired := now.Unix() >= t.ExpiresAt
		finished := t.Status != "running" && t.Status != "queued"
		old := now.Sub(t.finished) > time.Minute
		if expired && t.cancel != nil {
			t.cancel()
		}
		t.mu.Unlock()
		if expired || finished && old {
			delete(s.tasks, id)
		}
	}
	s.mu.Unlock()
}
func (s *Server) Close() {
	s.stop()
	s.wg.Wait()
	if s.transport != nil {
		s.transport.CloseIdleConnections()
	}
	for _, tr := range s.proxyTransports {
		tr.CloseIdleConnections()
	}
}

const persistDebounceWindow = 2 * time.Second

func isTerminalStatus(status string) bool {
	switch status {
	case "done", "partial", "failed", "cancelled", "interrupted":
		return true
	default:
		return false
	}
}

func (s *Server) persist(t *Task) {
	if s.store == nil {
		return
	}
	t.persistMu.Lock()
	defer t.persistMu.Unlock()
	t.mu.Lock()
	terminal := isTerminalStatus(t.Status)
	if !terminal && !t.lastPersist.IsZero() && time.Since(t.lastPersist) < persistDebounceWindow {
		t.mu.Unlock()
		return
	}
	t.refreshUsageLocked()
	if t.Status == "done" {
		t.controlHash = ""
	}
	r := history.Record{ReportID: t.ID, Source: t.Source, Status: t.Status, Model: t.Model, BaseURL: t.BaseURL, CreatedAt: t.CreatedAt}
	raw, e := json.Marshal(t.Verdict)
	if e != nil {
		t.mu.Unlock()
		return
	}
	progress, e := json.Marshal(t.Probes)
	if e != nil {
		t.mu.Unlock()
		return
	}
	r.Verdict = raw
	if m, ok := t.Verdict.IQ.(map[string]any); ok {
		if n, ok := m["score"].(int); ok {
			r.IQScore = &n
		}
	}
	if total, ok := t.Verdict.Total.(integrity.Total); ok {
		n := total.Score
		r.TotalScore = &n
	}
	if m, ok := t.Verdict.Thinking.(map[string]any); ok {
		if b, ok := m["pass"].(bool); ok {
			r.ThinkingPass = &b
		}
	}
	if m, ok := t.Verdict.Fingerprint.(map[string]any); ok {
		r.Family, _ = m["family"].(string)
	}
	t.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e = s.store.UpdateJob(ctx, r, progress); e != nil {
		t.mu.Lock()
		t.Warning = "结果保存暂时失败，请稍后刷新"
		t.mu.Unlock()
		return
	}
	t.lastPersist = time.Now()
}

// authorize accepts either the per-job control token or the visitor identifier
// of the browser that created the job. Retrying never escalates beyond the
// job's own failed probes.
func (s *Server) authorize(r *http.Request, t *Task) bool {
	if controlHashMatches(r.Header.Get("X-Job-Token"), t.controlHash) {
		return true
	}
	if t.visitorHash != "" && controlHashMatches(r.Header.Get("X-Visitor-ID"), t.visitorHash) {
		return true
	}
	return s.visitorMatches(r, t.ID)
}
func (s *Server) fromRecord(r *history.Record) *Task {
	t := &Task{ID: r.ReportID, ReportID: r.ReportID, HistoryID: r.ID, Source: r.Source, CreatedAt: r.CreatedAt, BaseURL: r.BaseURL, Model: r.Model, Status: r.Status, ExpiresAt: r.ExpiresAt}
	verdictRaw := r.Verdict
	if reconciled, _, changed := reconcileGPTVerdictJSON(r.Model, verdictRaw); changed {
		verdictRaw = reconciled
	}
	json.Unmarshal(verdictRaw, &t.Verdict)
	if fp, ok := t.Verdict.Fingerprint.(map[string]any); ok {
		if ref, ok := fp["reference"].(map[string]any); ok {
			delete(ref, "source")
		}
	}
	json.Unmarshal(r.Progress, &t.Probes)
	json.Unmarshal(r.Questions, &t.questions)
	t.answers = map[string]QuestionResult{}
	var data struct {
		IQ struct {
			PerQuestion []QuestionResult `json:"per_question"`
		}
	}
	json.Unmarshal(verdictRaw, &data)
	for _, q := range data.IQ.PerQuestion {
		t.answers[q.ID] = q
	}
	if t.Status == "interrupted" {
		for i := range t.Probes {
			if t.Probes[i].Status == "running" || t.Probes[i].Status == "queued" {
				t.Probes[i].Status = "error"
				t.Probes[i].Error = "服务重启，请重新提供密钥后重跑"
			}
		}
	}
	if t.questions == nil {
		t.questions = []iq.Question{}
	}
	return t
}
