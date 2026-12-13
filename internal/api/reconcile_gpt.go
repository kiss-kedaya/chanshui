package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/gptcheck"
	"github.com/kiss-kedaya/chanshui/internal/history"
)

const gptReconcileStateKey = "reconcile_gpt_official_v01111_v1"

// reconcileGPTVerdictJSON reconciles a persisted legacy v0.1.110 gpt_official
// block inside verdict_json, recomputes total using the exact channel/ability
// weighting & anti-cheat penalty logic, preserves all other (including unknown)
// JSON fields, and records gpt_official.legacy_total_score when total.score
// changes so previously exported QR certificates remain verifiable.
func reconcileGPTVerdictJSON(model string, raw json.RawMessage) (json.RawMessage, *int, bool) {
	if len(raw) == 0 || !bytes.Contains(raw, []byte(`"gpt_official"`)) {
		return raw, nil, false
	}
	if !bytes.Contains(raw, []byte(`"param_strictness"`)) &&
		!bytes.Contains(raw, []byte(`"reasoning_effort"`)) &&
		!bytes.Contains(raw, []byte(`"fast"`)) &&
		!bytes.Contains(raw, []byte(`"ultrafast"`)) {
		return raw, nil, false
	}

	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw, nil, false
	}
	rawGPO, ok := doc["gpt_official"]
	if !ok || len(rawGPO) == 0 || string(rawGPO) == "null" {
		return raw, nil, false
	}
	var gpo gptcheck.Verdict
	if err := json.Unmarshal(rawGPO, &gpo); err != nil {
		return raw, nil, false
	}
	if !gptcheck.ReconcileLegacy(&gpo) {
		return raw, nil, false
	}

	var newScorePtr *int
	if rawTotal, hasTotal := doc["total"]; hasTotal && len(rawTotal) > 0 && string(rawTotal) != "null" {
		oldScore, _, _, hasOldScore := extractCertFields(raw)

		var verdict Verdict
		if err := json.Unmarshal(raw, &verdict); err == nil {
			if gpoMap, err := verdictToAnyMap(gpo); err == nil {
				verdict.GPTOfficial = gpoMap
				var selected map[string]bool
				if len(verdict.Sections) > 0 {
					selected = make(map[string]bool, len(verdict.Sections))
					for _, id := range verdict.Sections {
						selected[id] = true
					}
				}
				recomputed := buildTotalFor(verdict, model, selected)
				if hasOldScore && recomputed.Score != oldScore && gpo.LegacyTotalScore == nil {
					legacy := oldScore
					gpo.LegacyTotalScore = &legacy
				}
				if encodedTotal, err := json.Marshal(recomputed); err == nil {
					doc["total"] = encodedTotal
					s := recomputed.Score
					newScorePtr = &s
				}
			}
		}
	}

	encodedGPO, err := json.Marshal(gpo)
	if err != nil {
		return raw, nil, false
	}
	doc["gpt_official"] = encodedGPO

	rebuilt, err := json.Marshal(doc)
	if err != nil {
		return raw, nil, false
	}
	return rebuilt, newScorePtr, true
}

func verdictToAnyMap(v gptcheck.Verdict) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// reconcileLegacyGPTReports runs an idempotent startup backfill guarded by
// runtime_state key "reconcile_gpt_official_v01111_v1" so all historical
// v0.1.110 GPT reports in SQLite regain their rightful status and total score.
func (s *Server) reconcileLegacyGPTReports() {
	if s == nil || s.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	scanned, updated, alreadyDone, err := s.store.ReconcileDetectionsOnce(
		ctx,
		gptReconcileStateKey,
		`%"gpt_official"%`,
		func(c history.LegacyGPTCandidate) (json.RawMessage, *int, bool) {
			return reconcileGPTVerdictJSON(c.Model, c.Verdict)
		},
	)
	if err != nil {
		log.Printf("legacy GPT report reconciliation failed: %v", err)
		return
	}
	if !alreadyDone && updated > 0 {
		log.Printf("reconciled %d/%d legacy GPT reports to new official protocol criteria", updated, scanned)
	}
}
