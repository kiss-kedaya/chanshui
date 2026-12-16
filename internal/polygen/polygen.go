package polygen

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"strings"
)

const base62Alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// fastRNG is a per-call xorshift64* PRNG seeded from crypto/rand so large
// synthetic documents (tens of KB) generate in sub-millisecond time while
// remaining cryptographically randomized on every invocation.
type fastRNG struct {
	state uint64
}

func newFastRNG() *fastRNG {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	s := binary.LittleEndian.Uint64(buf[:])
	if s == 0 {
		s = 0x9e3779b97f4a7c15
	}
	return &fastRNG{state: s}
}

func (r *fastRNG) nextUint64() uint64 {
	x := r.state
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	r.state = x
	return x * 2685821657736338717
}

func (r *fastRNG) intn(n int) int {
	if n <= 1 {
		return 0
	}
	return int(r.nextUint64() % uint64(n))
}

func (r *fastRNG) pick(items []string) string {
	return items[r.intn(len(items))]
}

func cryptoIntn(n int) int {
	if n <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		var b [8]byte
		_, _ = rand.Read(b[:])
		return int(binary.LittleEndian.Uint64(b[:]) % uint64(n))
	}
	return int(v.Int64())
}

func pickCrypto(items []string) string {
	return items[cryptoIntn(len(items))]
}

// RandomHex returns nBytes of cryptographically random bytes encoded as
// lowercase hexadecimal (2*nBytes characters).
func RandomHex(nBytes int) string {
	if nBytes <= 0 {
		return ""
	}
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

var fieldNamePrefixes = []string{
	"trace_ctx",
	"routing_meta",
	"span_hint",
	"edge_tag",
	"req_scope",
	"client_ctx",
	"shard_hint",
	"session_meta",
	"dispatch_ctx",
	"telemetry_ref",
	"pipeline_tag",
	"ingress_meta",
	"tenant_hint",
	"audit_scope",
}

// RandomFieldName returns a realistic, non-standard JSON field name for schema
// strictness probes (e.g. "trace_ctx_7a3f", "routing_meta_9b12").
func RandomFieldName() string {
	return fmt.Sprintf("%s_%s", pickCrypto(fieldNamePrefixes), RandomHex(2))
}

var (
	betaTiers = []string{
		"experimental",
		"preview",
		"internal",
		"staging",
		"canary",
		"labs",
	}
	betaDomains = []string{
		"routing",
		"telemetry",
		"scheduler",
		"transport",
		"dispatch",
		"streaming",
		"session",
		"gateway",
		"caching",
		"framing",
	}
)

// RandomBetaFlag returns a plausible-looking invalid Anthropic beta flag that
// cannot collide with any real dated beta release.
func RandomBetaFlag() string {
	year := 2026 + cryptoIntn(2)
	month := 80 + cryptoIntn(20) // 80..99, impossible calendar month
	return fmt.Sprintf("%s-%s-%d-%02d-%s",
		pickCrypto(betaTiers),
		pickCrypto(betaDomains),
		year,
		month,
		RandomHex(2),
	)
}

// RandomInvalidSig returns standard Base64 of 32–48 random bytes without any
// static prefix, guaranteed not to look like a real protobuf signature header.
func RandomInvalidSig() string {
	n := 32 + cryptoIntn(17) // [32, 48]
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	// Avoid protobuf varint/length-delimited outer tags (0x08, 0x12) at byte 0.
	if buf[0] == 0x08 || buf[0] == 0x12 || buf[0] == 0x0a {
		buf[0] ^= 0x55
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// RandomBadImageBase64 returns valid Base64 encoding random non-image bytes
// that never begin with any valid image magic header (PNG/JPEG/GIF/WebP/BMP/SVG).
func RandomBadImageBase64() string {
	n := 24 + cryptoIntn(25) // [24, 48]
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	// Pin leading byte into 0x21..0x2f (ASCII punctuation, excludes '<' and all binary magic headers).
	buf[0] = 0x21 + (buf[0] % 15)
	buf[1] = 0x21 + (buf[1] % 15)
	return base64.StdEncoding.EncodeToString(buf)
}

// RandomInvalidTemp returns a random out-of-range temperature in [1.3, 4.8]
// rounded to one decimal place.
func RandomInvalidTemp() float64 {
	tenths := 13 + cryptoIntn(36) // 13..48 inclusive
	return math.Round(float64(tenths)) / 10.0
}

var invalidEfforts = []string{
	"hyper",
	"extreme",
	"turbo",
	"overdrive",
	"ultimate",
	"maximum",
}

// RandomInvalidEffort returns a random unsupported reasoning effort label.
func RandomInvalidEffort() string {
	return pickCrypto(invalidEfforts)
}

// RandomCapMaxTokens returns a random integer in the closed interval [min, max].
func RandomCapMaxTokens(min, max int) int {
	if max <= min {
		return min
	}
	return min + cryptoIntn(max-min+1)
}

// RandomToolID returns an Anthropic-style tool_use ID ("toolu_01" + 22 Base62 chars).
func RandomToolID() string {
	var b strings.Builder
	b.Grow(30)
	b.WriteString("toolu_01")
	buf := make([]byte, 22)
	_, _ = rand.Read(buf)
	for _, v := range buf {
		b.WriteByte(base62Alphabet[int(v)%len(base62Alphabet)])
	}
	return b.String()
}

var markerPrefixes = []string{"TAG", "REF", "CHK", "ID"}

// RandomMarker returns a short randomized echo marker such as "TAG-7a3f".
func RandomMarker() string {
	return fmt.Sprintf("%s-%s", pickCrypto(markerPrefixes), RandomHex(2))
}

// EstimateTokensUpper returns a conservative upper bound on token count for
// arbitrary UTF-8 text so CJK / non-ASCII input is never underestimated.
func EstimateTokensUpper(text string) int {
	if text == "" {
		return 0
	}
	ascii := 0
	nonASCII := 0
	for _, r := range text {
		if r < 0x80 {
			ascii++
		} else {
			nonASCII++
		}
	}
	return int(math.Ceil(float64(ascii)/2.8)) + int(math.Ceil(float64(nonASCII)*2.0)) + 4
}

type businessToolSpec struct {
	baseName string
	desc     string
	argKey   string
	argDesc  string
}

var businessToolPool = []businessToolSpec{
	{
		baseName: "query_order_status",
		desc:     "Retrieve current fulfillment stage and carrier milestone for a customer order.",
		argKey:   "order_ref",
		argDesc:  "Alphanumeric order reference identifier.",
	},
	{
		baseName: "calc_shipping_fee",
		desc:     "Calculate domestic parcel freight cost based on destination zone and package weight.",
		argKey:   "parcel_ref",
		argDesc:  "Shipment quote token or parcel manifest ID.",
	},
	{
		baseName: "fetch_inventory_item",
		desc:     "Look up available stock quantity and reservation status for a catalog SKU.",
		argKey:   "sku_code",
		argDesc:  "Catalog SKU code to inspect.",
	},
	{
		baseName: "verify_coupon_code",
		desc:     "Check promotion eligibility, expiry timestamp, and discount cap for a voucher code.",
		argKey:   "coupon_ref",
		argDesc:  "Promotional voucher code supplied at checkout.",
	},
	{
		baseName: "lookup_invoice_record",
		desc:     "Fetch billing ledger summary and settlement status for a posted invoice.",
		argKey:   "invoice_id",
		argDesc:  "Billing invoice identifier.",
	},
	{
		baseName: "estimate_delivery_eta",
		desc:     "Estimate transit days and handoff cutoff for an active logistics lane.",
		argKey:   "lane_token",
		argDesc:  "Origin-destination corridor code.",
	},
	{
		baseName: "check_refund_eligibility",
		desc:     "Evaluate return window and restocking policy rules for a completed purchase.",
		argKey:   "return_ref",
		argDesc:  "Return authorization reference.",
	},
	{
		baseName: "resolve_sku_pricing",
		desc:     "Return active tier price and currency conversion snapshot for a product SKU.",
		argKey:   "price_key",
		argDesc:  "Catalog price-book lookup key.",
	},
	{
		baseName: "fetch_shipment_trace",
		desc:     "Fetch latest scan checkpoints and hub transfer timestamps for a tracking number.",
		argKey:   "tracking_id",
		argDesc:  "Carrier waybill or tracking code.",
	},
	{
		baseName: "validate_tax_exemption",
		desc:     "Verify business tax certificate jurisdiction and renewal status.",
		argKey:   "cert_ref",
		argDesc:  "Tax exemption certificate reference.",
	},
	{
		baseName: "lookup_account_tier",
		desc:     "Inspect workspace subscription tier, rate quota, and seat allocation.",
		argKey:   "account_ref",
		argDesc:  "Workspace account reference token.",
	},
	{
		baseName: "query_quota_balance",
		desc:     "Retrieve remaining monthly credit units and renewal cycle for a tenant.",
		argKey:   "tenant_ref",
		argDesc:  "Tenant billing identifier.",
	},
}

// BusinessTool returns a randomized domain-realistic tool definition tuple
// with a 2–4 character random suffix appended to its name.
func BusinessTool() (name, desc, argKey, argDesc string) {
	spec := businessToolPool[cryptoIntn(len(businessToolPool))]
	suffixLen := 2 + cryptoIntn(3) // 2..4 chars
	suffix := RandomHex(2)[:suffixLen]
	return spec.baseName + "_" + suffix, spec.desc, spec.argKey, spec.argDesc
}

type webSearchTopic struct {
	project  string
	source   string
	artifact string
}

var webSearchTopics = []webSearchTopic{
	{"Rust", "releases.rs or github.com/rust-lang/rust/releases", "latest stable release version"},
	{"Python", "python.org/downloads", "latest stable Python 3 release version"},
	{"Node.js", "nodejs.org", "current Active LTS version"},
	{"PostgreSQL", "postgresql.org/support/versioning", "latest major release minor version"},
	{"Redis", "github.com/redis/redis/releases", "latest stable release tag"},
	{"Kubernetes", "kubernetes.io/releases", "latest stable minor release"},
	{"SQLite", "sqlite.org/changes.html", "latest release version"},
	{"TypeScript", "github.com/microsoft/TypeScript/releases", "latest stable release tag"},
	{"Vite", "github.com/vitejs/vite/releases", "latest stable release tag"},
	{"Next.js", "github.com/vercel/next.js/releases", "latest stable release tag"},
	{"Vue", "github.com/vuejs/core/releases", "latest stable release tag"},
	{"React", "github.com/facebook/react/releases", "latest stable release version"},
	{"Caddy", "github.com/caddyserver/caddy/releases", "latest stable release tag"},
	{"Prometheus", "github.com/prometheus/prometheus/releases", "latest stable release tag"},
	{"Envoy Proxy", "github.com/envoyproxy/envoy/releases", "latest stable release tag"},
	{"NGINX", "nginx.org/en/CHANGES", "latest mainline or stable release version"},
	{"Docker Engine", "docs.docker.com/engine/release-notes", "latest stable version"},
	{"DuckDB", "github.com/duckdb/duckdb/releases", "latest stable release tag"},
	{"ClickHouse", "github.com/ClickHouse/ClickHouse/releases", "latest stable release tag"},
	{"OpenSSL", "openssl-library.org/news/vulnerabilities", "latest active LTS release version"},
	{"Zig", "ziglang.org/download", "latest tagged release version"},
	{"LLVM", "github.com/llvm/llvm-project/releases", "latest stable release tag"},
	{"Tailwind CSS", "github.com/tailwindlabs/tailwindcss/releases", "latest stable release tag"},
	{"Terraform", "github.com/hashicorp/terraform/releases", "latest stable release tag"},
}

var webSearchTemplates = []string{
	"Use web search once to check the %s for %s (%s)%s. Return the version number and cite the source URL; do not rely on memory.",
	"Search the web for the %s of %s from %s%s. State the version tag clearly and include the source link rather than answering from memory.",
	"Look up the %s for %s via %s using web search%s. Provide the exact release version with its source citation without guessing from memory.",
}

// WebSearchPrompt builds a randomized public open-source release lookup prompt
// using today's date (e.g. "2026-12-16") to trigger real web search.
func WebSearchPrompt(today string) string {
	topic := webSearchTopics[cryptoIntn(len(webSearchTopics))]
	tmpl := webSearchTemplates[cryptoIntn(len(webSearchTemplates))]
	asOf := ""
	if strings.TrimSpace(today) != "" {
		asOf = " as of " + strings.TrimSpace(today)
	}
	return fmt.Sprintf(tmpl, topic.artifact, topic.project, topic.source, asOf)
}

var (
	rfcDomains = []string{
		"distributed lease coordination",
		"multi-region read-replica routing",
		"idempotent webhook delivery",
		"write-ahead log compaction",
		"adaptive backpressure control",
		"sharded session token validation",
		"streaming telemetry ingestion",
		"zero-downtime schema migration",
		"edge rate-limit synchronization",
		"incremental artifact caching",
	}
	rfcServices = []string{
		"edge-router", "ledger-sync", "quota-guard", "event-relay",
		"shard-broker", "index-worker", "policy-eval", "session-hub",
		"stream-mux", "billing-agg", "state-keeper", "dispatch-core",
	}
	rfcStorages = []string{
		"PostgreSQL 17 with partitioned B-tree tables",
		"Redis Cluster with hash-tagged slots",
		"NVMe-backed Pebble LSM shards",
		"object-storage Parquet segments with manifest snapshots",
		"Raft-replicated metadata log groups",
		"append-only WAL segments with CRC32C framing",
	}
	rfcRegions = []string{
		"us-east-1", "us-west-2", "eu-central-1", "ap-northeast-1",
		"ap-southeast-1", "ca-central-1", "eu-west-1",
	}
	rfcGoPackages = []string{
		"internal/coord", "internal/scheduler", "internal/transport",
		"internal/ledger", "internal/compactor", "internal/ingress",
		"internal/snapshot", "internal/reconciler",
	}
	rfcTSModules = []string{
		"packages/sdk/src/client.ts", "apps/console/src/store/stream.ts",
		"packages/protocol/src/codec.ts", "apps/dashboard/src/hooks/useMetrics.ts",
		"packages/worker/src/backoff.ts", "packages/telemetry/src/batcher.ts",
	}
	rfcSectionTitles = []string{
		"Control Plane State Machine",
		"Failure Domains and Quorum Transitions",
		"Memory Budget and Allocation Profile",
		"Wire Protocol Compatibility Matrix",
		"Backpressure and Queue Isolation",
		"Observability and Tail-Latency SLOs",
		"Rollout Sequence and Rollback Invariants",
		"Concurrency Safety and Lock Ordering",
		"TypeScript Client Retry Semantics",
		"Storage Compaction and Tombstone Retention",
		"Snapshot Verification and Checksum Audits",
		"Multi-Tenant Fairness and Burst Clamping",
	}
)

// TechDoc programmatically generates realistic distributed-systems / Go+TS
// architecture review and RFC prose approximating targetTokens tokens (~4 bytes
// per token). Every call varies identifiers, numbers, and phrasing, and never
// emits legacy static probe boilerplate.
func TechDoc(targetTokens int) string {
	if targetTokens <= 0 {
		return ""
	}
	rng := newFastRNG()
	targetBytes := targetTokens * 4
	var b strings.Builder
	b.Grow(targetBytes + 512)

	rfcNum := 140 + rng.intn(780)
	rev := 1 + rng.intn(9)
	domain := rng.pick(rfcDomains)
	svcA := rng.pick(rfcServices)
	svcB := rng.pick(rfcServices)
	if svcB == svcA {
		svcB = rfcServices[(rng.intn(len(rfcServices)-1)+1)%len(rfcServices)]
	}
	regA := rng.pick(rfcRegions)
	regB := rng.pick(rfcRegions)
	storage := rng.pick(rfcStorages)
	goPkg := rng.pick(rfcGoPackages)
	tsMod := rng.pick(rfcTSModules)

	fmt.Fprintf(&b,
		"# RFC-%d (Rev %d): %s for %s and %s\n\n"+
			"Status: Proposed Architecture Review | Primary Regions: %s, %s | Backing Store: %s.\n"+
			"This specification documents the control-plane boundaries, Go worker lifecycle in `%s`, "+
			"and TypeScript client contract in `%s` required to keep tail latency predictable under "+
			"bursty multi-tenant workloads without breaking rolling upgrades.\n\n",
		rfcNum, rev, domain, svcA, svcB, regA, regB, storage, goPkg, tsMod,
	)

	secIdx := 0
	for b.Len() < targetBytes {
		secIdx++
		title := rfcSectionTitles[(secIdx+rng.intn(len(rfcSectionTitles)))%len(rfcSectionTitles)]
		svc := rng.pick(rfcServices)
		peer := rng.pick(rfcServices)
		reg := rng.pick(rfcRegions)
		pkg := rng.pick(rfcGoPackages)
		ts := rng.pick(rfcTSModules)
		p99 := 18 + rng.intn(140)
		qps := 1200 + rng.intn(18000)
		shards := 16 << uint(rng.intn(4)) // 16, 32, 64, 128
		leaseMs := 1500 + rng.intn(6000)
		batch := 32 + rng.intn(224)
		epoch := 100 + rng.intn(8900)
		retries := 2 + rng.intn(4)
		timeoutMs := 250 + rng.intn(2250)

		fmt.Fprintf(&b, "## Section %d.%d: %s (%s)\n", rev, secIdx, title, svc)
		switch secIdx % 5 {
		case 0:
			fmt.Fprintf(&b,
				"Workers in `%s` partition inbound work across %d deterministic hash rings keyed by tenant epoch %d. "+
					"Before mutating shared state in %s, each %s node acquires a fenced lease lasting %dms and checks "+
					"monotonic generation counters against %s replicas in %s. When sustained load exceeds %d req/s, "+
					"adaptive concurrency sheds excess low-priority calls before p99 latency crosses %dms, while "+
					"`%s` applies decorrelated jitter over at most %d retries with a %dms per-attempt deadline.\n\n",
				pkg, shards, epoch, storage, svc, leaseMs, peer, reg, qps, p99, ts, retries, timeoutMs,
			)
		case 1:
			fmt.Fprintf(&b,
				"In `%s`, serialization avoids reflection on hot paths by reusing pooled `bytes.Buffer` encoders "+
					"capped at %d KiB per frame and flushing batches of %d envelopes every %dms. Downstream consumers "+
					"in %s verify frame checksums prior to advancing commit offsets, ensuring partial socket resets "+
					"between %s and %s never leave orphaned locks. Front-end consumers importing `%s` normalize "+
					"structured error payloads and surface deterministic correlation tags for incident triage.\n\n",
				pkg, 64+rng.intn(192), batch, 10+rng.intn(45), reg, svc, peer, ts,
			)
		case 2:
			fmt.Fprintf(&b,
				"Graceful drain requires %s to stop accepting new gRPC streams while allowing active transactions "+
					"under epoch %d up to %dms to settle into %s. During blue-green transitions across %d logical "+
					"shards, canary instances mirror read-only traffic at %d req/s and compare p99 allocation rates "+
					"(target <= %dms) against the incumbent fleet. Any schema field added to `%s` must remain "+
					"optional for two minor releases so older Go binaries in `%s` decode cleanly without panics.\n\n",
				svc, epoch, timeoutMs, storage, shards, qps/10, p99, ts, pkg,
			)
		case 3:
			fmt.Fprintf(&b,
				"To prevent lock convoying inside `%s`, read-mostly routing tables are swapped atomically via "+
					"`atomic.Pointer` snapshots rebuilt every %dms from %s. Background reconciliation scans at most "+
					"%d partitions per tick in %s and emits structured histograms for queue depth, lease renewal "+
					"skew, and dead-letter ratios. On the TypeScript side (`%s`), abort signals propagate directly "+
					"into fetch controllers so cancelled browser navigations release upstream sockets immediately.\n\n",
				pkg, leaseMs, storage, batch, reg, ts,
			)
		default:
			fmt.Fprintf(&b,
				"Load testing %s alongside %s in %s confirmed that bounding goroutine fan-out to %d workers "+
					"cuts heap retention by %d%% when %d req/s bursts coincide with checkpoint compaction. "+
					"Idempotency keys remain indexed in %s for %d minutes so client retries triggered by `%s` "+
					"after transient %dms timeouts return the original receipt instead of duplicating ledger writes. "+
					"Operators verify rollback readiness by auditing metrics emitted from `%s` before shifting traffic.\n\n",
				svc, peer, reg, 8+rng.intn(56), 18+rng.intn(42), qps, storage, 15+rng.intn(45), ts, timeoutMs, pkg,
			)
		}
	}
	return strings.TrimSpace(b.String()) + "\n"
}

type codeReviewScenario struct {
	pkgName    string
	structName string
	methodName string
	domainDesc string
	codeBody   string
	turn2      string
	turn3      string
}

var codeReviewScenarios = []codeReviewScenario{
	{
		pkgName:    "leasepool",
		structName: "LeaseRegistry",
		methodName: "RenewAndDispatch",
		domainDesc: "a Go lease registry that refreshes distributed worker leases and notifies waiters over buffered channels",
		codeBody: `type LeaseEntry struct {
	Owner     string
	Version   uint64
	ExpiresAt time.Time
	Notify    chan struct{}
}

type LeaseRegistry struct {
	mu      sync.RWMutex
	entries map[string]*LeaseEntry
	ttl     time.Duration
}

func (r *LeaseRegistry) RenewAndDispatch(ctx context.Context, key, owner string, expected uint64) (uint64, error) {
	r.mu.RLock()
	cur, ok := r.entries[key]
	r.mu.RUnlock()
	if !ok {
		return 0, fmt.Errorf("lease %s not found", key)
	}
	if cur.Owner != owner || cur.Version != expected {
		return 0, fmt.Errorf("stale lease owner or version")
	}
	r.mu.Lock()
	cur.Version++
	cur.ExpiresAt = time.Now().Add(r.ttl)
	nextVer := cur.Version
	ch := cur.Notify
	r.mu.Unlock()
	select {
	case ch <- struct{}{}:
	case <-ctx.Done():
		return nextVer, ctx.Err()
	default:
	}
	return nextVer, nil
}`,
		turn2: "Good catch on the check-then-act race. What happens if another goroutine calls EvictExpired concurrently and closes `cur.Notify` right before the non-blocking send runs? How should channel lifecycle ownership be structured here?",
		turn3: "Please sketch the minimal corrected Go methods for `RenewAndDispatch` and `EvictExpired` without adding a second mutex, and mention the exact `go test -race` test case you would add to reproduce the original TOCTOU bug reliably.",
	},
	{
		pkgName:    "batchflush",
		structName: "TelemetrySink",
		methodName: "Enqueue",
		domainDesc: "a Go async telemetry batcher that flushes events on either size threshold or ticker interval",
		codeBody: `type TelemetrySink struct {
	mu       sync.Mutex
	buf      []Event
	maxBatch int
	closed   bool
	flushFn  func(context.Context, []Event) error
	wg       sync.WaitGroup
}

func (s *TelemetrySink) Enqueue(ctx context.Context, ev Event) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("sink closed")
	}
	s.buf = append(s.buf, ev)
	var batch []Event
	if len(s.buf) >= s.maxBatch {
		batch = s.buf
		s.buf = s.buf[:0]
	}
	s.mu.Unlock()
	if batch != nil {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			_ = s.flushFn(ctx, batch)
		}()
	}
	return nil
}`,
		turn2: "Look closely at `s.buf = s.buf[:0]` combined with spawning the flush goroutine after releasing `s.mu`. Besides backing-array aliasing on the next append, what race occurs with `Close()` calling `s.wg.Wait()`?",
		turn3: "Write a compact revised `Enqueue` and `Close` implementation that bounds concurrent flushes, avoids sharing the slice backing array, and ensures `wg.Add(1)` cannot race with `wg.Wait()`, plus note how to verify it under `-race`.",
	},
	{
		pkgName:    "cachegate",
		structName: "SingleFlightLRU",
		methodName: "Fetch",
		domainDesc: "a Go single-flight cache loader that deduplicates concurrent cold misses across goroutines",
		codeBody: `type inflight struct {
	done chan struct{}
	val  []byte
	err  error
}

type SingleFlightLRU struct {
	mu      sync.Mutex
	items   map[string][]byte
	pending map[string]*inflight
	loader  func(context.Context, string) ([]byte, error)
}

func (c *SingleFlightLRU) Fetch(ctx context.Context, key string) ([]byte, error) {
	c.mu.Lock()
	if v, ok := c.items[key]; ok {
		c.mu.Unlock()
		return v, nil
	}
	if call, ok := c.pending[key]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.val, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &inflight{done: make(chan struct{})}
	c.pending[key] = call
	c.mu.Unlock()
	call.val, call.err = c.loader(ctx, key)
	close(call.done)
	c.mu.Lock()
	if call.err == nil {
		c.items[key] = call.val
	}
	delete(c.pending, key)
	c.mu.Unlock()
	return call.val, call.err
}`,
		turn2: "What happens if the leader goroutine's `ctx` cancels while three follower goroutines with live contexts are still waiting on `call.done`, or if `c.loader` panics before `close(call.done)` runs?",
		turn3: "Give a concise Go fix showing panic-safe cleanup, detached leader context (or reference-counted cancellation), and defensive copying of cached slices so callers cannot mutate shared memory, plus one `-race` regression test outline.",
	},
	{
		pkgName:    "ratelim",
		structName: "WindowLimiter",
		methodName: "Allow",
		domainDesc: "a Go sliding-window rate limiter shared by HTTP middleware handlers with periodic bucket pruning",
		codeBody: `type bucket struct {
	tokens   float64
	lastSeen time.Time
}

type WindowLimiter struct {
	mu      sync.RWMutex
	buckets map[string]*bucket
	rate    float64
	burst   float64
}

func (l *WindowLimiter) Allow(tenant string, now time.Time) bool {
	l.mu.RLock()
	b, ok := l.buckets[tenant]
	l.mu.RUnlock()
	if !ok {
		l.mu.Lock()
		b = &bucket{tokens: l.burst, lastSeen: now}
		l.buckets[tenant] = b
		l.mu.Unlock()
	}
	elapsed := now.Sub(b.lastSeen).Seconds()
	b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rate)
	b.lastSeen = now
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}`,
		turn2: "Beyond the unsynchronized mutation of `b.tokens` and `b.lastSeen`, what happens on a cold burst when 50 goroutines for the same new tenant miss `RLock` simultaneously and overwrite each other's bucket?",
		turn3: "Provide a minimal sharded or per-bucket-mutex rewrite of `Allow` and a bounded eviction sweep so high-cardinality keys cannot cause unbounded memory growth, and specify how to stress-test it with `go test -race`.",
	},
}

// CodeReviewPrompt builds a realistic 3-turn developer concurrency/architecture
// code-review conversation. Turn 1 approximates targetTokens tokens; turns 2
// and 3 are compact (~60 and ~80 tokens) natural engineering follow-ups.
func CodeReviewPrompt(targetTokens int) (turn1Prompt, turn2FollowUp, turn3FollowUp string) {
	rng := newFastRNG()
	sc := codeReviewScenarios[rng.intn(len(codeReviewScenarios))]
	suffix := RandomHex(2)
	pkg := sc.pkgName + "_" + suffix

	var b strings.Builder
	b.WriteString(fmt.Sprintf("Please review the following design context and Go snippet from package `%s` (%s).\n\n", pkg, sc.domainDesc))

	// Reserve roughly 320 tokens for the Go snippet and closing question; fill
	// remaining budget with realistic architecture context from TechDoc.
	overheadTokens := len(sc.codeBody)/4 + 80
	if targetTokens > overheadTokens+64 {
		b.WriteString("Background design notes:\n")
		b.WriteString(TechDoc(targetTokens - overheadTokens))
		b.WriteString("\n")
	}

	b.WriteString(fmt.Sprintf("Implementation under review (`%s.%s`):\n```go\npackage %s\n\n%s\n```\n\n", sc.structName, sc.methodName, pkg, sc.codeBody))
	b.WriteString("Identify the highest-severity concurrency bugs, memory-ordering hazards, or resource leaks in bullet form, ordered by production impact.")

	return b.String(), sc.turn2, sc.turn3
}
