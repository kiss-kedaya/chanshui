package tokenizer

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Observation is one answered tokenizer probe. Empty Probe marks the baseline
// request (wrapper prefix + suffix only).
type Observation struct {
	Probe         string `json:"probe"` // "" = baseline
	Tokens        int    `json:"tokens"`
	ResponseModel string `json:"response_model,omitempty"`
}

// ClassScore is the posterior summary for one tokenizer class.
type ClassScore struct {
	ID       string  `json:"id"`
	Lab      string  `json:"lab,omitempty"`
	LabName  string  `json:"lab_name,omitempty"`
	Series   string  `json:"series,omitempty"`
	SeriesZh string  `json:"series_zh,omitempty"`
	Exact    float64 `json:"exact"`
	Related  float64 `json:"related"`
	Matched  int     `json:"matched"`
	Compared int     `json:"compared"`
	Overhead int     `json:"overhead"`
}

// LabScore aggregates posterior mass across all classes of one lab.
type LabScore struct {
	Lab     string  `json:"lab"`
	LabName string  `json:"lab_name"`
	Total   float64 `json:"total"`
}

// PosteriorResult holds the open-set Bayesian posterior over all classes plus
// unlisted relative and alien hypotheses.
type PosteriorResult struct {
	Classes  []ClassScore `json:"classes"`
	Labs     []LabScore   `json:"labs"`
	Unknown  float64      `json:"unknown"`
	Alien    float64      `json:"alien"`
	Answered int          `json:"answered"`
}

// ClaimCheck compares the posterior against the expected tokenizer of the claimed model.
type ClaimCheck struct {
	Expected    []string `json:"expected"`
	Vendor      string   `json:"vendor"`
	FirstParty  bool     `json:"first_party"`
	Probability float64  `json:"probability"`
	Status      string   `json:"status"` // consistent | inconsistent | uncertain
}

// SummaryVerdict is the high-level classification derived from PosteriorResult.
type SummaryVerdict struct {
	Kind       string      `json:"kind"` // exact | related | unknown
	Top        ClassScore  `json:"top"`
	Confidence float64     `json:"confidence"`
	Claim      *ClaimCheck `json:"claim,omitempty"`
}

const (
	priorKnown    = 0.8
	priorRelative = 0.1
	priorAlien    = 0.1

	narrowGeom    = 0.02
	wideGeom      = 0.85
	residualFloor = 1e-6
	offsetWindow  = 3
	alienSpread   = 0.15

	DefaultMinProbes = 4
	DefaultMaxProbes = 16
	StopThreshold    = 0.99
	minimumGain      = 1e-4
	plannedTopK      = 24

	planRateKnown    = 0.06
	planRateRelative = 0.4
	planWindow       = 24
)

type rateWeight struct {
	rate   float64
	weight float64
}

var (
	knownRates = []rateWeight{
		{0.02, 0.4},
		{0.06, 0.4},
		{0.15, 0.2},
	}
	relativeRates = []rateWeight{
		{0.2, 0.3},
		{0.4, 0.4},
		{0.7, 0.3},
	}
	baselineRate = knownRates[0].rate

	densityMu     sync.RWMutex
	densityTables = map[float64][]float64{}
)

type compiledAPIModel struct {
	re         *modelMatcher
	vendor     string
	classID    string
	hasClassID bool
}

type compiledClassAlias struct {
	classIdx int
	res      []*modelMatcher
}

type planTable struct {
	low   int
	size  int
	mu    sync.RWMutex
	roots map[string][]float64
}

type preparedBank struct {
	probeIdx   map[string]int
	classIdx   map[string]int
	values     [][][]int
	alienScale []float64
	apiModels  []compiledAPIModel
	classAlias []compiledClassAlias
	plans      []*planTable
	initPlanMu sync.Mutex
	initPlans  map[int][]string
}

func (b *Bank) prepared() *preparedBank {
	b.prepOnce.Do(func() {
		p := &preparedBank{
			probeIdx:   make(map[string]int, len(b.Probes)),
			classIdx:   make(map[string]int, len(b.Classes)),
			values:     make([][][]int, len(b.Classes)),
			alienScale: make([]float64, len(b.Probes)),
			plans:      make([]*planTable, len(b.Probes)),
			initPlans:  map[int][]string{},
		}
		for j, pr := range b.Probes {
			p.probeIdx[pr.ID] = j
		}
		for c, cls := range b.Classes {
			p.classIdx[cls.ID] = c
			row := make([][]int, len(b.Probes))
			for j, val := range cls.Counts {
				if alts, ok := cls.Alternatives[strconv.Itoa(j)]; ok && len(alts) > 0 {
					cp := make([]int, len(alts))
					copy(cp, alts)
					row[j] = cp
				} else {
					row[j] = []int{val}
				}
			}
			p.values[c] = row
			var aliasRes []*modelMatcher
			for _, pat := range cls.Aliases {
				if re, err := compileModelPattern(pat); err == nil {
					aliasRes = append(aliasRes, re)
				}
			}
			p.classAlias = append(p.classAlias, compiledClassAlias{classIdx: c, res: aliasRes})
		}
		for j := range b.Probes {
			sorted := make([]int, len(b.Classes))
			minV, maxV := math.MaxInt, math.MinInt
			for c, cls := range b.Classes {
				v := cls.Counts[j]
				sorted[c] = v
				base := p.values[c][j][0]
				if base < minV {
					minV = base
				}
				if base > maxV {
					maxV = base
				}
			}
			sort.Ints(sorted)
			med := float64(sorted[len(sorted)/2])
			denom := math.Max(1.5, alienSpread*med)
			p.alienScale[j] = math.Exp(-1.0 / denom)
			low := minV - planWindow
			p.plans[j] = &planTable{
				low:   low,
				size:  maxV + planWindow - low + 1,
				roots: map[string][]float64{},
			}
		}
		for _, am := range b.APIModels {
			re, err := compileModelPattern(am.Pattern)
			if err != nil {
				continue
			}
			cm := compiledAPIModel{re: re, vendor: am.Vendor}
			if am.Class != nil && *am.Class != "" {
				cm.classID = *am.Class
				cm.hasClassID = true
			}
			p.apiModels = append(p.apiModels, cm)
		}
		b.prep = p
	})
	return b.prep
}

func logSumExp(vals []float64) float64 {
	if len(vals) == 0 {
		return math.Inf(-1)
	}
	top := math.Inf(-1)
	for _, v := range vals {
		if v > top {
			top = v
		}
	}
	if math.IsInf(top, -1) {
		return top
	}
	sum := 0.0
	for _, v := range vals {
		sum += math.Exp(v - top)
	}
	return top + math.Log(sum)
}

func logGeometric(distance int, p float64) float64 {
	if distance < 0 {
		distance = -distance
	}
	return math.Log((1.0-p)/(1.0+p)) + float64(distance)*math.Log(p)
}

func logResidual(distance int, rate float64) float64 {
	return logSumExp([]float64{
		math.Log(1.0-rate) + logGeometric(distance, narrowGeom),
		math.Log(rate) + logGeometric(distance, wideGeom),
		math.Log(residualFloor),
	})
}

func nearestResidual(delta int, allowed []int) int {
	best := math.MaxInt
	bestAbs := math.MaxInt
	for _, v := range allowed {
		d := delta - v
		ad := d
		if ad < 0 {
			ad = -ad
		}
		if ad < bestAbs {
			bestAbs = ad
			best = d
		}
	}
	return best
}

func densityOf(distance int, rate float64) float64 {
	if distance < 0 {
		distance = -distance
	}
	if distance > 2047 {
		distance = 2047
	}
	densityMu.RLock()
	tbl := densityTables[rate]
	densityMu.RUnlock()
	if tbl == nil {
		tbl = make([]float64, 2048)
		for d := range tbl {
			tbl[d] = math.Exp(logResidual(d, rate))
		}
		densityMu.Lock()
		densityTables[rate] = tbl
		densityMu.Unlock()
	}
	return tbl[distance]
}

type datum struct {
	j      int
	tokens int
}

func classEvidence(p *preparedBank, rows []datum, c int, grid []rateWeight, baseline int) (float64, int) {
	terms := make([]float64, 0, (2*offsetWindow+1)*len(grid))
	bestLog := math.Inf(-1)
	bestOffset := baseline
	offsetPrior := -math.Log(float64(2*offsetWindow + 1))
	res := make([]int, len(rows))
	for off := baseline - offsetWindow; off <= baseline+offsetWindow; off++ {
		for i, row := range rows {
			if row.j == -1 {
				res[i] = row.tokens - off
			} else {
				res[i] = nearestResidual(row.tokens-off, p.values[c][row.j])
			}
		}
		for _, rw := range grid {
			ll := 0.0
			for i, val := range res {
				r := rw.rate
				if rows[i].j == -1 {
					r = baselineRate
				}
				ll += logResidual(val, r)
			}
			terms = append(terms, offsetPrior+math.Log(rw.weight)+ll)
			if ll > bestLog {
				bestLog = ll
				bestOffset = off
			}
		}
	}
	return logSumExp(terms), bestOffset
}

func alienEvidence(p *preparedBank, rows []datum, size int, baseline int) float64 {
	offsetPrior := -math.Log(float64(2*offsetWindow + 1))
	terms := make([]float64, 0, 2*offsetWindow+1)
	fSize := float64(size)
	for off := baseline - offsetWindow; off <= baseline+offsetWindow; off++ {
		sum := offsetPrior
		for _, row := range rows {
			if row.j == -1 {
				sum += logResidual(row.tokens-off, baselineRate)
				continue
			}
			density := 0.0
			scale := p.alienScale[row.j]
			for c := 0; c < size; c++ {
				d := nearestResidual(row.tokens-off, p.values[c][row.j])
				density += math.Exp(logGeometric(d, scale))
			}
			density /= fSize
			sum += math.Log(density + residualFloor)
		}
		terms = append(terms, sum)
	}
	return logSumExp(terms)
}

// ComputePosterior evaluates the open-set Bayesian posterior over all classes.
// Returns nil until at least one baseline observation (Probe == "") exists.
func ComputePosterior(bank *Bank, observations []Observation) (*PosteriorResult, error) {
	p := bank.prepared()
	rows := make([]datum, 0, len(observations))
	firstBaseline := -1
	for _, obs := range observations {
		if obs.Probe == "" {
			if firstBaseline < 0 {
				firstBaseline = obs.Tokens
			}
			rows = append(rows, datum{j: -1, tokens: obs.Tokens})
			continue
		}
		j, ok := p.probeIdx[obs.Probe]
		if !ok {
			return nil, fmt.Errorf("unknown tokenizer probe %q", obs.Probe)
		}
		rows = append(rows, datum{j: j, tokens: obs.Tokens})
	}
	if firstBaseline < 0 {
		return nil, nil
	}

	size := len(bank.Classes)
	knownLogs := make([]float64, size)
	knownOffsets := make([]int, size)
	relLogs := make([]float64, size)
	allLogs := make([]float64, 0, 2*size+1)

	logKnownPrior := math.Log(priorKnown / float64(size))
	logRelPrior := math.Log(priorRelative / float64(size))
	for c := 0; c < size; c++ {
		kl, koff := classEvidence(p, rows, c, knownRates, firstBaseline)
		rl, _ := classEvidence(p, rows, c, relativeRates, firstBaseline)
		knownLogs[c] = logKnownPrior + kl
		knownOffsets[c] = koff
		relLogs[c] = logRelPrior + rl
		allLogs = append(allLogs, knownLogs[c], relLogs[c])
	}
	alienLog := math.Log(priorAlien) + alienEvidence(p, rows, size, firstBaseline)
	allLogs = append(allLogs, alienLog)
	evidence := logSumExp(allLogs)

	var probeRows []datum
	for _, r := range rows {
		if r.j != -1 {
			probeRows = append(probeRows, r)
		}
	}

	classes := make([]ClassScore, size)
	labMap := map[string]*LabScore{}
	unknown := math.Exp(alienLog - evidence)
	alien := unknown

	for c, cls := range bank.Classes {
		exact := math.Exp(knownLogs[c] - evidence)
		rel := math.Exp(relLogs[c] - evidence)
		unknown += rel
		matched := 0
		for _, pr := range probeRows {
			if nearestResidual(pr.tokens-knownOffsets[c], p.values[c][pr.j]) == 0 {
				matched++
			}
		}
		classes[c] = ClassScore{
			ID:       cls.ID,
			Lab:      cls.Lab,
			LabName:  cls.LabName,
			Series:   cls.Series,
			SeriesZh: cls.SeriesZh,
			Exact:    exact,
			Related:  rel,
			Matched:  matched,
			Compared: len(probeRows),
			Overhead: knownOffsets[c],
		}
		ls := labMap[cls.Lab]
		if ls == nil {
			ls = &LabScore{Lab: cls.Lab, LabName: cls.LabName}
			labMap[cls.Lab] = ls
		}
		ls.Total += exact + rel
	}
	sort.Slice(classes, func(i, j int) bool {
		si := classes[i].Exact + classes[i].Related
		sj := classes[j].Exact + classes[j].Related
		if si != sj {
			return si > sj
		}
		return classes[i].ID < classes[j].ID
	})
	labs := make([]LabScore, 0, len(labMap))
	for _, ls := range labMap {
		labs = append(labs, *ls)
	}
	sort.Slice(labs, func(i, j int) bool {
		if labs[i].Total != labs[j].Total {
			return labs[i].Total > labs[j].Total
		}
		return labs[i].Lab < labs[j].Lab
	})
	return &PosteriorResult{
		Classes:  classes,
		Labs:     labs,
		Unknown:  unknown,
		Alien:    alien,
		Answered: len(probeRows),
	}, nil
}

type planAtom struct {
	group  string
	weight float64
	kind   string // known | relative | alien
	c      int
}

func rootsOf(p *preparedBank, atom planAtom, j int) []float64 {
	tbl := p.plans[j]
	key := atom.kind + ":" + strconv.Itoa(atom.c)
	tbl.mu.RLock()
	cached := tbl.roots[key]
	tbl.mu.RUnlock()
	if cached != nil {
		return cached
	}
	raw := make([]float64, tbl.size)
	norm := 0.0
	for i := 0; i < tbl.size; i++ {
		y := tbl.low + i
		var val float64
		switch atom.kind {
		case "known":
			val = densityOf(y-p.values[atom.c][j][0], planRateKnown)
		case "relative":
			val = densityOf(y-p.values[atom.c][j][0], planRateRelative)
		default:
			scale := p.alienScale[j]
			for c := range p.values {
				val += math.Exp(logGeometric(y-p.values[c][j][0], scale))
			}
		}
		raw[i] = val
		norm += val
	}
	roots := make([]float64, tbl.size)
	if norm > 0 {
		for i, v := range raw {
			roots[i] = math.Sqrt(v / norm)
		}
	}
	tbl.mu.Lock()
	tbl.roots[key] = roots
	tbl.mu.Unlock()
	return roots
}

func dotSlice(a, b []float64) float64 {
	sum := 0.0
	for i := range a {
		sum += a[i] * b[i]
	}
	return sum
}

// NextProbes greedily picks the next batch of probes maximizing the pairwise
// Bhattacharyya error-bound reduction.
func NextProbes(bank *Bank, post *PosteriorResult, asked map[string]bool, count int) []string {
	if count <= 0 {
		return nil
	}
	p := bank.prepared()
	if post == nil && len(asked) == 0 {
		p.initPlanMu.Lock()
		cached, ok := p.initPlans[count]
		p.initPlanMu.Unlock()
		if ok {
			out := make([]string, len(cached))
			copy(out, cached)
			return out
		}
	}

	var atoms []planAtom
	if post == nil {
		for c, cls := range bank.Classes {
			atoms = append(atoms, planAtom{group: cls.ID, weight: 1, kind: "known", c: c})
		}
	} else {
		limit := plannedTopK
		if limit > len(post.Classes) {
			limit = len(post.Classes)
		}
		for _, sc := range post.Classes[:limit] {
			c := p.classIdx[sc.ID]
			atoms = append(atoms, planAtom{group: sc.ID, weight: sc.Exact, kind: "known", c: c})
			if sc.Related > 0 {
				atoms = append(atoms, planAtom{group: "unknown", weight: sc.Related, kind: "relative", c: c})
			}
		}
		if post.Alien > 0 {
			atoms = append(atoms, planAtom{group: "unknown", weight: post.Alien, kind: "alien", c: -1})
		}
	}
	total := 0.0
	for _, a := range atoms {
		total += a.weight
	}
	if total == 0 {
		total = 1
	}
	type pair struct {
		a, b   int
		weight float64
	}
	var pairs []pair
	for a := 0; a < len(atoms); a++ {
		for b := a + 1; b < len(atoms); b++ {
			if atoms[a].group != atoms[b].group {
				pairs = append(pairs, pair{a: a, b: b, weight: math.Sqrt(atoms[a].weight*atoms[b].weight) / total})
			}
		}
	}
	type cand struct {
		id string
		j  int
		bc []float64
	}
	var cands []cand
	for j, pr := range bank.Probes {
		if asked[pr.ID] {
			continue
		}
		roots := make([][]float64, len(atoms))
		for i, a := range atoms {
			roots[i] = rootsOf(p, a, j)
		}
		bc := make([]float64, len(pairs))
		for t, prPair := range pairs {
			bc[t] = dotSlice(roots[prPair.a], roots[prPair.b])
		}
		cands = append(cands, cand{id: pr.ID, j: j, bc: bc})
	}
	remaining := make([]float64, len(pairs))
	for i := range remaining {
		remaining[i] = 1
	}
	chosenSet := map[string]bool{}
	chosen := make([]string, 0, count)
	for len(chosen) < count {
		bestIdx := -1
		bestGain := -1.0
		for idx, c := range cands {
			if chosenSet[c.id] {
				continue
			}
			gain := 0.0
			for t, prPair := range pairs {
				gain += prPair.weight * remaining[t] * (1.0 - c.bc[t])
			}
			if gain > bestGain {
				bestGain = gain
				bestIdx = idx
			}
		}
		if bestIdx < 0 || bestGain < minimumGain {
			break
		}
		pick := cands[bestIdx]
		chosenSet[pick.id] = true
		chosen = append(chosen, pick.id)
		for t := range remaining {
			remaining[t] *= pick.bc[t]
		}
	}
	if post == nil && len(asked) == 0 {
		cp := make([]string, len(chosen))
		copy(cp, chosen)
		p.initPlanMu.Lock()
		p.initPlans[count] = cp
		p.initPlanMu.Unlock()
	}
	return chosen
}

// ProbingDone returns true once enough probes have settled one class or unknown.
func ProbingDone(post *PosteriorResult, maxProbes int) bool {
	if post == nil {
		return false
	}
	if maxProbes <= 0 {
		maxProbes = DefaultMaxProbes
	}
	if post.Answered >= maxProbes {
		return true
	}
	if post.Answered < DefaultMinProbes {
		return false
	}
	topExact := 0.0
	if len(post.Classes) > 0 {
		topExact = post.Classes[0].Exact
	}
	return math.Max(topExact, post.Unknown) >= StopThreshold
}

func normalizeClaimModel(model string) string {
	s := strings.TrimSpace(model)
	for strings.HasPrefix(s, "[") {
		end := strings.IndexByte(s, ']')
		if end <= 0 || end+1 >= len(s) {
			break
		}
		s = strings.TrimSpace(s[end+1:])
	}
	s = strings.ToLower(s)
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		s = s[i+1:]
	}
	if i := strings.IndexByte(s, ':'); i >= 0 {
		s = s[:i]
	}
	for _, suf := range []string{"-nothinking", "-thinking"} {
		if strings.HasSuffix(s, suf) && len(s) > len(suf) {
			s = strings.TrimSuffix(s, suf)
			break
		}
	}
	return strings.TrimSpace(s)
}

// ExpectedClasses maps a claimed model ID to the tokenizer class(es) it expects.
// Nil return means the bank has no expectation rule for this model name.
func ExpectedClasses(bank *Bank, model string) *ClaimCheck {
	id := normalizeClaimModel(model)
	if id == "" {
		return nil
	}
	p := bank.prepared()
	for _, am := range p.apiModels {
		if am.re.MatchString(id) {
			exp := []string{}
			if am.hasClassID {
				exp = []string{am.classID}
			}
			return &ClaimCheck{Expected: exp, Vendor: am.vendor, FirstParty: true}
		}
	}
	var matched []string
	vendor := ""
	for _, ca := range p.classAlias {
		for _, re := range ca.res {
			if re.MatchString(id) {
				cls := bank.Classes[ca.classIdx]
				matched = append(matched, cls.ID)
				if vendor == "" {
					vendor = cls.LabName
				}
				break
			}
		}
	}
	if len(matched) == 0 {
		return nil
	}
	return &ClaimCheck{Expected: matched, Vendor: vendor, FirstParty: false}
}

func classPosteriorSum(post *PosteriorResult, want []string, includeRelative bool) float64 {
	set := make(map[string]bool, len(want))
	for _, w := range want {
		set[w] = true
	}
	sum := 0.0
	for _, sc := range post.Classes {
		if set[sc.ID] {
			sum += sc.Exact
			if includeRelative {
				sum += sc.Related
			}
		}
	}
	return sum
}

// SummarizeVerdict classifies the posterior and evaluates compatibility with model.
func SummarizeVerdict(bank *Bank, post *PosteriorResult, model string) SummaryVerdict {
	byExact := post.Classes[0]
	byRel := post.Classes[0]
	for _, sc := range post.Classes[1:] {
		if sc.Exact > byExact.Exact {
			byExact = sc
		}
		if sc.Related > byRel.Related {
			byRel = sc
		}
	}
	var kind string
	var top ClassScore
	var conf float64
	if byExact.Exact >= post.Unknown {
		kind, top, conf = "exact", byExact, byExact.Exact
	} else if byRel.Related >= post.Alien {
		kind, top, conf = "related", byRel, byRel.Related
	} else {
		kind, top, conf = "unknown", post.Classes[0], post.Unknown
	}
	claim := ExpectedClasses(bank, model)
	if claim != nil {
		var prob float64
		if len(claim.Expected) > 0 {
			prob = classPosteriorSum(post, claim.Expected, !claim.FirstParty)
		} else {
			prob = post.Unknown
		}
		claim.Probability = prob
		switch {
		case prob >= 0.9:
			claim.Status = "consistent"
		case prob <= 0.1:
			// An uninformative/collapsed posterior (e.g. every probe hit
			// residualFloor after a mid-run overhead jump, leaving all classes
			// at the uniform prior ~0.8/62 and post.Unknown at ~0.20) must never
			// emit an active mismatch ("inconsistent").
			if kind == "unknown" && post.Unknown < 0.5 {
				claim.Status = "uncertain"
			} else {
				claim.Status = "inconsistent"
			}
		default:
			claim.Status = "uncertain"
		}
	}
	return SummaryVerdict{Kind: kind, Top: top, Confidence: conf, Claim: claim}
}
