package api

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	mathrand "math/rand"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/history"
	"github.com/kiss-kedaya/chanshui/internal/integrity"
	"github.com/kiss-kedaya/chanshui/internal/iq"
	"github.com/kiss-kedaya/chanshui/internal/pelican"
)

const (
	pelicanCandidateLimitAll   = 200
	pelicanCandidateLimitSame  = 60
	pelicanCloneCandidateLimit = 300
	pelicanPeerLimit           = 8
	pelicanBackfillStateKey    = "pelican_features_winnow_v2"
)

func (s *Server) backfillPelicanFeatures() {
	if s == nil || s.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	_, _, _ = s.store.BackfillPelicanFeaturesOnce(ctx, pelicanBackfillStateKey, func(html string) (string, string) {
		feats := pelican.ExtractFeatures(html)
		featJSON, _ := json.Marshal(feats)
		palJSON, _ := json.Marshal(feats.Palette)
		return string(featJSON), string(palJSON)
	})
}

type pelicanMatchBrief struct {
	ReportID           string  `json:"report_id"`
	Model              string  `json:"model"`
	Similarity         float64 `json:"similarity"`
	SkeletonSimilarity float64 `json:"skeleton_similarity,omitempty"`
	SameModel          bool    `json:"same_model"`
	Score              *int    `json:"score,omitempty"`
	CreatedAt          string  `json:"created_at,omitempty"`
}

type pelicanSummary struct {
	Status                string                 `json:"status"` // "ok" | "invalid_svg" | "blocked" | "error"
	HasSVG                bool                   `json:"has_svg"`
	HasAnimation          bool                   `json:"has_animation"`
	ElementCount          int                    `json:"element_count"`
	HTMLBytes             int                    `json:"html_bytes"`
	ViewBox               string                 `json:"viewbox,omitempty"`
	Ms                    int64                  `json:"ms"`
	Protocol              string                 `json:"protocol,omitempty"`
	Palette               []string               `json:"palette,omitempty"`
	PromptElements        []pelican.SceneElement `json:"prompt_elements,omitempty"`
	KLineBinding          pelican.KLineBinding   `json:"kline_binding"`
	JEVFlags              []pelican.JEVFlag      `json:"jev_flags,omitempty"`
	ConfirmedStaticReplay bool                   `json:"confirmed_static_replay,omitempty"`
	BestMatch             *pelicanMatchBrief     `json:"best_match,omitempty"`
	SameModelCount        int                    `json:"same_model_count"`
	ExternalStripped      bool                   `json:"external_stripped,omitempty"`
	StopReason            string                 `json:"stop_reason,omitempty"`
	Truncated             bool                   `json:"truncated,omitempty"`
	// Raw upstream usage, persisted so zero_token_output can be re-verified offline.
	InputTokens    int    `json:"input_tokens,omitempty"`
	OutputTokens   int    `json:"output_tokens,omitempty"`
	UsagePresent   bool   `json:"usage_present,omitempty"`
	OutputReported bool   `json:"output_reported,omitempty"`
	Note           string `json:"note,omitempty"`
	Error          string `json:"error,omitempty"`
}

// pelicanMaxTokens returns the max_tokens budget for Pelican SVG generation.
// OpenAI-compatible /v1/chat/completions and /v1/responses treat max_tokens /
// max_output_tokens as optional, so returning 0 omits the field completely and
// avoids artificially truncating long-thinking models (e.g. DeepSeek V4.1 Flash
// reasoning >32k tokens before emitting SVG HTML). Anthropic /v1/messages
// requires a positive max_tokens field by wire schema, so it uses the model's
// native upper bound (128000, or 64000 for 64k-capped Haiku/4.5) and steps down
// automatically on 400/422.
func pelicanMaxTokens(model, protocol string) int {
	if protocol != "messages" {
		return 0
	}
	norm := normalizeNumericProbeModel(model)
	if strings.Contains(norm, "haiku-5-5") || strings.Contains(norm, "haiku-5.5") ||
		strings.Contains(norm, "4-5") || strings.Contains(norm, "4.5") {
		return 64000
	}
	return 128000
}

type pelicanSlidePayload struct {
	ReportID           string                 `json:"report_id"`
	Model              string                 `json:"model"`
	CreatedAt          string                 `json:"created_at"`
	Score              *int                   `json:"score,omitempty"`
	Similarity         *float64               `json:"similarity,omitempty"`
	SkeletonSimilarity *float64               `json:"skeleton_similarity,omitempty"`
	SameModel          bool                   `json:"same_model"`
	HasSVG             bool                   `json:"has_svg"`
	HasAnimation       bool                   `json:"has_animation"`
	Truncated          bool                   `json:"truncated,omitempty"`
	ElementCount       int                    `json:"element_count"`
	HTMLBytes          int                    `json:"html_bytes"`
	Ms                 int64                  `json:"ms,omitempty"`
	Palette            []string               `json:"palette,omitempty"`
	PromptElements     []pelican.SceneElement `json:"prompt_elements,omitempty"`
	KLineStatus        string                 `json:"kline_status,omitempty"`
	KLineExpected      string                 `json:"kline_expected,omitempty"`
	KLineBinding       *pelican.KLineBinding  `json:"kline_binding,omitempty"`
	JEVFlags           []pelican.JEVFlag      `json:"jev_flags,omitempty"`
	HTML               string                 `json:"html"`
}

type pelicanGalleryResponse struct {
	ReportID       string                `json:"report_id"`
	Model          string                `json:"model"`
	Mine           pelicanSlidePayload   `json:"mine"`
	BestMatch      *pelicanSlidePayload  `json:"best_match,omitempty"`
	Peers          []pelicanSlidePayload `json:"peers"`
	SameModelTotal int                   `json:"same_model_total"`
}

type pelicanVisionSeed struct {
	Item   iq.Question
	Result QuestionResult
	OK     bool
}

func newPelicanRand() *mathrand.Rand {
	var b [8]byte
	if _, err := cryptorand.Read(b[:]); err == nil {
		return mathrand.New(mathrand.NewSource(int64(binary.LittleEndian.Uint64(b[:]))))
	}
	return mathrand.New(mathrand.NewSource(time.Now().UnixNano()))
}

func (s *Server) runPelicanProbe(
	ctx context.Context,
	g gateway.Client,
	q Request,
	taskID, taskSource, taskCreatedAt string,
	taskExpiresAt int64,
	seed *pelicanVisionSeed,
) (any, error) {
	rng := newPelicanRand()

	bindKLine := seed != nil && seed.OK &&
		seed.Result.Error == "" && !seed.Result.Skipped &&
		len(seed.Item.ImagePNG) > 0 && strings.TrimSpace(seed.Item.Answer) != ""

	var (
		hist         []gateway.ConversationMessage
		expectedSum  string
		visionAnsSum string
	)
	if bindKLine {
		expectedSum = strings.TrimSpace(seed.Item.Answer)
		if parsed, ok := parseVisionInt(seed.Result.Answer); ok {
			visionAnsSum = strconv.Itoa(parsed)
		}
		hist = []gateway.ConversationMessage{
			{Role: "user", Content: "", Images: questionImages(seed.Item)},
			{Role: "assistant", Content: convEcho(seed.Result.Answer)},
		}
	}

	prompt, dynamicCode, promptElements := pelican.BuildPromptWithSpec(pelican.PromptOptions{
		BindKLine: bindKLine,
		Rand:      rng,
	})

	maxTokens := pelicanMaxTokens(q.Model, g.ProtocolFor(q.Model))
	callPelican := func(p string, h []gateway.ConversationMessage, mt int) (gateway.Metrics, error) {
		probeTag := "pelican"
		if !bindKLine {
			probeTag = "pelican:dynamic_code"
		}
		return g.CallMessages(gateway.WithProbeTag(ctx, probeTag), gateway.CallRequest{
			Model:                 q.Model,
			Prompt:                p,
			History:               h,
			MaxTokens:             mt,
			Stream:                true,
			TimeoutSeconds:        q.Timeout,
			SuppressDefaultEffort: true,
		})
	}

	m, err := callPelican(prompt, hist, maxTokens)
	// Fallback gracefully if a proxy accepted Turn 1 image but rejects image blocks in multi-turn history.
	if len(hist) > 0 && (m.Status == 400 || m.Status == 422) {
		errMsg := m.Err
		if errMsg == "" && err != nil {
			errMsg = err.Error()
		}
		lowerErr := strings.ToLower(errMsg)
		if unsupportedImage(errMsg) || strings.Contains(lowerErr, "history") || strings.Contains(lowerErr, "image") {
			bindKLine = false
			expectedSum = ""
			visionAnsSum = ""
			prompt, dynamicCode, promptElements = pelican.BuildPromptWithSpec(pelican.PromptOptions{BindKLine: false, Rand: rng})
			hist = nil
			m, err = callPelican(prompt, nil, maxTokens)
		}
	}
	// Fallback gracefully if a strict proxy requires max_tokens on chat/responses
	// (when omitted with maxTokens==0) or caps max_tokens below our ceiling
	// (128000 -> 64000 -> 32768 -> 12288 -> 8192).
	isMaxTokensParamErr := func(status int, errText string, callErr error) bool {
		if status != 400 && status != 422 {
			return false
		}
		if errText == "" && callErr != nil {
			errText = callErr.Error()
		}
		lowerErr := strings.ToLower(errText)
		return strings.Contains(lowerErr, "max_tokens") ||
			strings.Contains(lowerErr, "max_output_tokens") ||
			strings.Contains(lowerErr, "max_completion_tokens")
	}
	if maxTokens == 0 && isMaxTokensParamErr(m.Status, m.Err, err) {
		maxTokens = 64000
		m, err = callPelican(prompt, hist, maxTokens)
	}
	for _, fallbackTokens := range []int{64000, 32768, 12288, 8192} {
		if maxTokens <= fallbackTokens || !isMaxTokensParamErr(m.Status, m.Err, err) {
			continue
		}
		maxTokens = fallbackTokens
		m, err = callPelican(prompt, hist, maxTokens)
	}
	if err != nil {
		return pelicanSummary{Status: "error", Error: err.Error()}, err
	}
	if m.Err != "" && m.Status != 200 {
		return pelicanSummary{Status: "error", Ms: m.Ms, Protocol: m.Protocol, Error: m.Err}, fmt.Errorf("%s", m.Err)
	}

	art := pelican.ExtractAndSanitize(m.Answer)
	if m.Err != "" && !art.HasSVG {
		return pelicanSummary{Status: "error", Ms: m.Ms, Protocol: m.Protocol, Error: m.Err}, fmt.Errorf("%s", m.Err)
	}
	binding := pelican.VerifyKLineBinding(art.HTML, expectedSum, visionAnsSum, dynamicCode)
	feats := pelican.ExtractFeatures(art.HTML)

	modelCanon := integrity.CanonModel(q.Model)
	family := integrity.ModelFamily(q.Model)
	var (
		bestMatch      *pelicanMatchBrief
		sameModelCount int
		maxSkelSim     float64
		cloneShortID   string
	)
	if art.HasSVG && s.store != nil {
		scanCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		// Display pool (best_match / same-model count) excludes flagged and
		// truncated artworks; the clone pool keeps them so replayed templates
		// are still matched.
		allCands, sameCands, listErr := s.store.ListPelicanCandidates(scanCtx, taskID, modelCanon, pelicanCandidateLimitAll, pelicanCandidateLimitSame)
		cloneCands, cloneErr := s.store.ListPelicanCloneCandidates(scanCtx, taskID, pelicanCloneCandidateLimit)
		cancel()
		if listErr == nil {
			sameModelCount = len(sameCands)
			bestMatch, _, _ = rankPelicanCandidates(feats, modelCanon, art.ElementCount, allCands, sameCands)
		}
		if cloneErr == nil {
			_, maxSkelSim, cloneShortID = rankPelicanCandidates(feats, modelCanon, art.ElementCount, cloneCands, nil)
		}
	}

	truncatedByTokens := strings.EqualFold(m.StopReason, "max_tokens") || strings.EqualFold(m.StopReason, "length")
	truncated := art.Truncated || truncatedByTokens || art.Repaired || (art.HasSVG && pelican.LooksTruncated(art.HTML))

	evalArt := art
	if truncated {
		evalArt.Truncated = true
	}
	jevFlags := pelican.EvaluateJEV(evalArt, binding, m.Ms, m.InputTokens, m.OutputTokens, m.UsagePresent, m.OutputReported, maxSkelSim, cloneShortID)
	confirmedReplay := pelican.IsConfirmedStaticReplay(jevFlags, m.Ms)
	status := "ok"
	note := "单文件内联 SVG 鹈鹕骑车二维循环动画生成成功，已在隔离沙箱中完成 K 线融合核验与全站相似度匹配。"
	if !art.HasSVG {
		status = "invalid_svg"
		switch {
		case art.Truncated:
			note = "模型返回的 HTML 超过 160 KB 上限，未予存储展示。"
		case truncatedByTokens:
			if maxTokens > 0 {
				note = fmt.Sprintf("模型输出触及 max_tokens（%d）上限被截断（stop_reason=%s），未能在上限内输出完整的内联 SVG 动画代码。", maxTokens, m.StopReason)
			} else {
				note = fmt.Sprintf("模型输出触及上游默认输出上限被截断（stop_reason=%s），未能在上限内输出完整的内联 SVG 动画代码。", m.StopReason)
			}
		case strings.EqualFold(m.StopReason, "refusal"):
			note = "上游触发安全策略拒答（stop_reason=refusal），未生成内联 SVG 动画代码。"
		default:
			note = "模型未返回有效的内联 SVG 鹈鹕动画代码。"
		}
	} else if truncated {
		if truncatedByTokens {
			if maxTokens > 0 {
				note = fmt.Sprintf("鹈鹕画图输出触及 max_tokens=%d 上限被截断（stop_reason=%s），已自动补全结尾标签，画面可能缺件；按截断样本处理，不进入画廊对比。", maxTokens, m.StopReason)
			} else {
				note = fmt.Sprintf("鹈鹕画图输出触及上游默认输出上限被截断（stop_reason=%s），已自动补全结尾标签，画面可能缺件；按截断样本处理，不进入画廊对比。", m.StopReason)
			}
		} else {
			note = "鹈鹕画图输出不完整（缺少结尾闭合标签或存在未闭合分组），已自动补全，画面可能缺件；按截断样本处理，不进入画廊对比。"
		}
	} else if !art.HasAnimation {
		note = "单文件内联 SVG 鹈鹕画图已生成，但未检出有效动画（静态画面），已在隔离沙箱中完成 K 线融合核验与全站相似度匹配。"
	}

	if art.HasSVG && s.store != nil && taskID != "" {
		palJSON, _ := json.Marshal(feats.Palette)
		featJSON, _ := json.Marshal(feats)
		saveCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = s.store.SavePelicanArtwork(saveCtx, history.PelicanArtwork{
			ReportID:      taskID,
			Model:         q.Model,
			ModelCanon:    modelCanon,
			Family:        family,
			CreatedAt:     taskCreatedAt,
			ExpiresAt:     taskExpiresAt,
			Source:        taskSource,
			HasSVG:        art.HasSVG,
			HasAnimation:  art.HasAnimation,
			KLineStatus:   binding.Status,
			KLineExpected: binding.Expected,
			ElementCount:  art.ElementCount,
			HTMLBytes:     art.HTMLBytes,
			PaletteJSON:   string(palJSON),
			FeaturesJSON:  string(featJSON),
			HTML:          art.HTML,
			// Pelican static replay is itself a confirmed cheat signal; the
			// report-level verdict later refines it via UpdatePelicanVerdict.
			Flagged:   confirmedReplay,
			Truncated: truncated,
		})
		cancel()
	}

	return pelicanSummary{
		Status:                status,
		HasSVG:                art.HasSVG,
		HasAnimation:          art.HasAnimation,
		ElementCount:          art.ElementCount,
		HTMLBytes:             art.HTMLBytes,
		ViewBox:               art.ViewBox,
		Ms:                    m.Ms,
		Protocol:              m.Protocol,
		Palette:               feats.Palette,
		PromptElements:        promptElements,
		KLineBinding:          binding,
		JEVFlags:              jevFlags,
		ConfirmedStaticReplay: confirmedReplay,
		BestMatch:             bestMatch,
		SameModelCount:        sameModelCount,
		ExternalStripped:      art.ExternalStripped,
		StopReason:            m.StopReason,
		Truncated:             truncated,
		InputTokens:           m.InputTokens,
		OutputTokens:          m.OutputTokens,
		UsagePresent:          m.UsagePresent,
		OutputReported:        m.OutputReported,
		Note:                  note,
	}, nil
}

func rankPelicanCandidates(
	target pelican.Features,
	modelCanon string,
	targetElements int,
	allCands []history.PelicanArtwork,
	sameCands []history.PelicanArtwork,
) (best *pelicanMatchBrief, maxSkel float64, cloneShortID string) {
	merged := make([]history.PelicanArtwork, 0, len(allCands)+len(sameCands))
	seen := make(map[string]struct{}, len(allCands)+len(sameCands))
	for _, list := range [][]history.PelicanArtwork{allCands, sameCands} {
		for _, c := range list {
			if _, ok := seen[c.ReportID]; ok {
				continue
			}
			seen[c.ReportID] = struct{}{}
			merged = append(merged, c)
		}
	}
	targetComplex := (len(target.Winnow) >= 16 || len(target.Shingles) >= 12) && targetElements >= 8
	for _, c := range merged {
		var cf pelican.Features
		if json.Unmarshal([]byte(c.FeaturesJSON), &cf) != nil {
			continue
		}
		overall, skel := pelican.Similarity(target, cf)
		cloneSim := overall
		if skel > cloneSim {
			cloneSim = skel
		}
		candComplex := (len(cf.Winnow) >= 16 || len(cf.Shingles) >= 12) && c.ElementCount >= 8
		if targetComplex && candComplex && cloneSim > maxSkel {
			maxSkel = cloneSim
			if len(c.ReportID) >= 8 {
				cloneShortID = c.ReportID[:8]
			} else {
				cloneShortID = c.ReportID
			}
		}
		if overall <= pelican.SimilarityDisplayThreshold {
			continue
		}
		if best == nil || overall > best.Similarity || (overall == best.Similarity && c.CreatedAt > best.CreatedAt) {
			best = &pelicanMatchBrief{
				ReportID:           c.ReportID,
				Model:              c.Model,
				Similarity:         overall,
				SkeletonSimilarity: skel,
				SameModel:          modelCanon != "" && c.ModelCanon == modelCanon,
				Score:              c.VerdictScore,
				CreatedAt:          c.CreatedAt,
			}
		}
	}
	return best, maxSkel, cloneShortID
}

func (s *Server) pelicanGallery(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if !history.ValidReportID(id) || s.store == nil {
		reply(w, 404, map[string]string{"error": "报告不存在或未包含鹈鹕画图数据"})
		return
	}
	mine, err := s.store.GetPelicanArtwork(r.Context(), id)
	if err != nil || mine == nil {
		reply(w, 404, map[string]string{"error": "该报告暂无鹈鹕画图数据或已过期"})
		return
	}

	var (
		mineFeatures pelican.Features
		minePalette  []string
		mineSummary  *pelicanSummary
	)
	_ = json.Unmarshal([]byte(mine.FeaturesJSON), &mineFeatures)
	if mineFeatures.Version < pelican.FeaturesVersion && mine.HTML != "" {
		mineFeatures = pelican.ExtractFeatures(mine.HTML)
	}
	_ = json.Unmarshal([]byte(mine.PaletteJSON), &minePalette)
	if rec, recErr := s.store.GetByReportID(id); recErr == nil && rec != nil && len(rec.Verdict) > 0 {
		var doc struct {
			Pelican *pelicanSummary `json:"pelican"`
		}
		if json.Unmarshal(rec.Verdict, &doc) == nil && doc.Pelican != nil {
			mineSummary = doc.Pelican
		}
	}

	allCands, sameCands, err := s.store.ListPelicanCandidates(r.Context(), id, mine.ModelCanon, pelicanCandidateLimitAll, pelicanCandidateLimitSame)
	if err != nil {
		reply(w, 500, map[string]string{"error": "鹈鹕图集读取失败"})
		return
	}

	type scoredArt struct {
		art     history.PelicanArtwork
		sim     float64
		skel    float64
		palette []string
	}
	scoreItem := func(c history.PelicanArtwork) scoredArt {
		var cf pelican.Features
		var pal []string
		_ = json.Unmarshal([]byte(c.FeaturesJSON), &cf)
		_ = json.Unmarshal([]byte(c.PaletteJSON), &pal)
		overall, skel := pelican.Similarity(mineFeatures, cf)
		return scoredArt{art: c, sim: overall, skel: skel, palette: pal}
	}

	// Best match across all public artworks (only surfaced when pure-code similarity > 90%).
	var bestScored *scoredArt
	seenAll := map[string]bool{}
	for _, list := range [][]history.PelicanArtwork{allCands, sameCands} {
		for _, c := range list {
			if seenAll[c.ReportID] {
				continue
			}
			seenAll[c.ReportID] = true
			sc := scoreItem(c)
			if sc.sim <= pelican.SimilarityDisplayThreshold {
				continue
			}
			if bestScored == nil || sc.sim > bestScored.sim || (sc.sim == bestScored.sim && sc.art.CreatedAt > bestScored.art.CreatedAt) {
				cp := sc
				bestScored = &cp
			}
		}
	}

	// Same-model peer list: >90% code matches surface first, then newest same-model artworks.
	peerScored := make([]scoredArt, 0, len(sameCands))
	for _, c := range sameCands {
		peerScored = append(peerScored, scoreItem(c))
	}
	sort.Slice(peerScored, func(i, j int) bool {
		hiI := peerScored[i].sim > pelican.SimilarityDisplayThreshold
		hiJ := peerScored[j].sim > pelican.SimilarityDisplayThreshold
		if hiI != hiJ {
			return hiI
		}
		if hiI && peerScored[i].sim != peerScored[j].sim {
			return peerScored[i].sim > peerScored[j].sim
		}
		return peerScored[i].art.CreatedAt > peerScored[j].art.CreatedAt
	})
	if len(peerScored) > pelicanPeerLimit {
		peerScored = peerScored[:pelicanPeerLimit]
	}

	// Batch-load HTML only for best_match + selected peers.
	needIDs := make([]string, 0, 1+len(peerScored))
	seenNeed := map[string]bool{}
	if bestScored != nil {
		needIDs = append(needIDs, bestScored.art.ReportID)
		seenNeed[bestScored.art.ReportID] = true
	}
	for _, p := range peerScored {
		if !seenNeed[p.art.ReportID] {
			seenNeed[p.art.ReportID] = true
			needIDs = append(needIDs, p.art.ReportID)
		}
	}
	htmlByID, _ := s.store.GetPelicanHTMLBatch(r.Context(), needIDs)

	toSlide := func(sc scoredArt) pelicanSlidePayload {
		var simPtr, skelPtr *float64
		if sc.sim > pelican.SimilarityDisplayThreshold {
			sim := sc.sim
			skel := sc.skel
			simPtr = &sim
			skelPtr = &skel
		}
		return pelicanSlidePayload{
			ReportID:           sc.art.ReportID,
			Model:              sc.art.Model,
			CreatedAt:          sc.art.CreatedAt,
			Score:              sc.art.VerdictScore,
			Similarity:         simPtr,
			SkeletonSimilarity: skelPtr,
			SameModel:          mine.ModelCanon != "" && sc.art.ModelCanon == mine.ModelCanon,
			HasSVG:             sc.art.HasSVG,
			HasAnimation:       sc.art.HasAnimation,
			Truncated:          sc.art.Truncated,
			ElementCount:       sc.art.ElementCount,
			HTMLBytes:          sc.art.HTMLBytes,
			Palette:            sc.palette,
			KLineStatus:        sc.art.KLineStatus,
			KLineExpected:      sc.art.KLineExpected,
			HTML:               pelican.HardenHTML(htmlByID[sc.art.ReportID]),
		}
	}

	mineSlide := pelicanSlidePayload{
		ReportID:      mine.ReportID,
		Model:         mine.Model,
		CreatedAt:     mine.CreatedAt,
		Score:         mine.VerdictScore,
		SameModel:     true,
		HasSVG:        mine.HasSVG,
		HasAnimation:  mine.HasAnimation,
		Truncated:     mine.Truncated,
		ElementCount:  mine.ElementCount,
		HTMLBytes:     mine.HTMLBytes,
		Palette:       minePalette,
		KLineStatus:   mine.KLineStatus,
		KLineExpected: mine.KLineExpected,
		HTML:          pelican.HardenHTML(mine.HTML),
	}
	if mineSummary != nil {
		mineSlide.Ms = mineSummary.Ms
		mineSlide.PromptElements = mineSummary.PromptElements
		kb := mineSummary.KLineBinding
		mineSlide.KLineBinding = &kb
		mineSlide.JEVFlags = mineSummary.JEVFlags
		mineSlide.Truncated = mineSlide.Truncated || mineSummary.Truncated
	}

	resp := pelicanGalleryResponse{
		ReportID:       mine.ReportID,
		Model:          mine.Model,
		Mine:           mineSlide,
		Peers:          make([]pelicanSlidePayload, 0, len(peerScored)),
		SameModelTotal: len(sameCands),
	}
	if bestScored != nil && htmlByID[bestScored.art.ReportID] != "" {
		slide := toSlide(*bestScored)
		if slide.HTML != "" {
			resp.BestMatch = &slide
		}
	}
	for _, p := range peerScored {
		if htmlByID[p.art.ReportID] == "" {
			continue
		}
		slide := toSlide(p)
		if slide.HTML != "" {
			resp.Peers = append(resp.Peers, slide)
		}
	}

	switch {
	case mine.Source == "api":
		w.Header().Set("Cache-Control", "private, no-store")
	case mine.VerdictScore == nil:
		w.Header().Set("Cache-Control", "no-store")
	default:
		w.Header().Set("Cache-Control", "public, max-age=60, s-maxage=120, stale-while-revalidate=60")
	}
	replyConditional(w, r, resp)
}
