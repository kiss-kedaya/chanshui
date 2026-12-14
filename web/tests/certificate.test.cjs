const test = require("node:test");
const assert = require("node:assert/strict");
const appRequire = require("./app-require.cjs");

const qr = appRequire("@/lib/qr");
const cert = appRequire("@/lib/certificate-export");

// ---- Independent ISO/IEC 18004 QR Decoder + GF(256) RS Syndrome Verifier ---
// Built independently from web/lib/qr.ts so tests prove real-world scanner
// compliance (WeChat / iOS / Android / ZXing) directly from the boolean matrix.

const ISO_M_SPECS = {
  1: { size: 21, totalCW: 26, ecPerBlock: 10, g1Blocks: 1, g1Data: 16, g2Blocks: 0, g2Data: 0, align: [] },
  2: { size: 25, totalCW: 44, ecPerBlock: 16, g1Blocks: 1, g1Data: 28, g2Blocks: 0, g2Data: 0, align: [6, 18] },
  3: { size: 29, totalCW: 70, ecPerBlock: 26, g1Blocks: 1, g1Data: 44, g2Blocks: 0, g2Data: 0, align: [6, 22] },
  4: { size: 33, totalCW: 100, ecPerBlock: 18, g1Blocks: 2, g1Data: 32, g2Blocks: 0, g2Data: 0, align: [6, 26] },
  5: { size: 37, totalCW: 134, ecPerBlock: 24, g1Blocks: 2, g1Data: 43, g2Blocks: 0, g2Data: 0, align: [6, 30] },
  6: { size: 41, totalCW: 172, ecPerBlock: 16, g1Blocks: 4, g1Data: 27, g2Blocks: 0, g2Data: 0, align: [6, 34] },
  7: { size: 45, totalCW: 196, ecPerBlock: 18, g1Blocks: 4, g1Data: 31, g2Blocks: 0, g2Data: 0, align: [6, 22, 38] },
  8: { size: 49, totalCW: 242, ecPerBlock: 22, g1Blocks: 2, g1Data: 38, g2Blocks: 2, g2Data: 39, align: [6, 24, 42] },
  9: { size: 53, totalCW: 292, ecPerBlock: 22, g1Blocks: 3, g1Data: 36, g2Blocks: 2, g2Data: 37, align: [6, 26, 46] },
  10: { size: 57, totalCW: 346, ecPerBlock: 26, g1Blocks: 4, g1Data: 43, g2Blocks: 1, g2Data: 44, align: [6, 28, 50] },
};

// Independent GF(256) multiply under primitive polynomial 0x11D (no lookup tables shared)
function gfMulDirect(a, b) {
  let res = 0;
  let x = a;
  let y = b;
  while (y > 0) {
    if (y & 1) res ^= x;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
    y >>= 1;
  }
  return res;
}

function gfPowAlpha(exp) {
  let v = 1;
  for (let i = 0; i < exp; i++) {
    v <<= 1;
    if (v & 0x100) v ^= 0x11d;
  }
  return v;
}

// Evaluates codeword polynomial C(alpha^i) for every root i = 0..ecCount-1.
// For a valid Reed-Solomon codeword over GF(256), EVERY syndrome MUST be 0.
function verifyRSSyndromes(codewordBlock, ecCount) {
  for (let rootIdx = 0; rootIdx < ecCount; rootIdx++) {
    const alphaI = gfPowAlpha(rootIdx);
    let acc = 0;
    for (let k = 0; k < codewordBlock.length; k++) {
      acc = gfMulDirect(acc, alphaI) ^ codewordBlock[k];
    }
    assert.equal(
      acc,
      0,
      `RS syndrome at root alpha^${rootIdx} must be 0 (got ${acc})`,
    );
  }
}

function bchRemainder(value, poly, dataWidth, totalWidth) {
  let rem = value;
  const polyDeg = totalWidth - dataWidth;
  for (let i = totalWidth - 1; i >= polyDeg; i--) {
    if ((rem >>> i) & 1) rem ^= poly << (i - polyDeg);
  }
  return rem;
}

function maskCond(mask, r, c) {
  switch (mask) {
    case 0: return (r + c) % 2 === 0;
    case 1: return r % 2 === 0;
    case 2: return c % 3 === 0;
    case 3: return (r + c) % 3 === 0;
    case 4: return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
    case 5: return ((r * c) % 2) + ((r * c) % 3) === 0;
    case 6: return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0;
    case 7: return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;
    default: throw new Error("invalid mask " + mask);
  }
}

function decodeAndVerifyQR(modules) {
  const size = modules.length;
  assert.equal((size - 17) % 4, 0, "matrix size must be 17 + 4*V");
  const version = (size - 17) / 4;
  const spec = ISO_M_SPECS[version];
  assert.ok(spec, `unsupported version ${version}`);
  for (let r = 0; r < size; r++) {
    assert.equal(modules[r].length, size, `row ${r} must have length ${size}`);
  }

  const isFunc = Array.from({ length: size }, () => Array(size).fill(false));

  // 1. Verify all 3 finder patterns (7x7) + 1-module white separators
  const finderOrigins = [
    [0, 0],
    [0, size - 7],
    [size - 7, 0],
  ];
  for (const [top, left] of finderOrigins) {
    for (let dr = -1; dr <= 7; dr++) {
      const r = top + dr;
      if (r < 0 || r >= size) continue;
      for (let dc = -1; dc <= 7; dc++) {
        const c = left + dc;
        if (c < 0 || c >= size) continue;
        const inBox = dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6;
        const expectDark =
          inBox &&
          (dr === 0 || dr === 6 || dc === 0 || dc === 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4));
        assert.equal(modules[r][c], expectDark, `finder mismatch at (${r},${c})`);
        isFunc[r][c] = true;
      }
    }
  }

  // 2. Verify timing patterns (row 6 and col 6)
  for (let i = 8; i < size - 8; i++) {
    assert.equal(modules[6][i], i % 2 === 0, `horizontal timing mismatch at (6,${i})`);
    assert.equal(modules[i][6], i % 2 === 0, `vertical timing mismatch at (${i},6)`);
    isFunc[6][i] = true;
    isFunc[i][6] = true;
  }

  // 3. Verify alignment patterns
  for (let i = 0; i < spec.align.length; i++) {
    for (let j = 0; j < spec.align.length; j++) {
      const corner =
        (i === 0 && j === 0) ||
        (i === 0 && j === spec.align.length - 1) ||
        (i === spec.align.length - 1 && j === 0);
      if (corner) continue;
      const cr = spec.align[i];
      const cc = spec.align[j];
      for (let dr = -2; dr <= 2; dr++) {
        for (let dc = -2; dc <= 2; dc++) {
          const expectDark = Math.max(Math.abs(dr), Math.abs(dc)) !== 1;
          assert.equal(modules[cr + dr][cc + dc], expectDark, `alignment mismatch at (${cr + dr},${cc + dc})`);
          isFunc[cr + dr][cc + dc] = true;
        }
      }
    }
  }

  // 4. Verify always-dark module at (4*V + 9, 8)
  assert.equal(modules[4 * version + 9][8], true, "dark module must be true");
  isFunc[4 * version + 9][8] = true;

  // 5. Read and verify BOTH copies of 15-bit format info
  const readBit = (r, c) => {
    isFunc[r][c] = true;
    return modules[r][c] ? 1 : 0;
  };
  let fmt1 = 0;
  for (let i = 0; i <= 5; i++) fmt1 |= readBit(i, 8) << i;
  fmt1 |= readBit(7, 8) << 6;
  fmt1 |= readBit(8, 8) << 7;
  fmt1 |= readBit(8, 7) << 8;
  for (let i = 9; i < 15; i++) fmt1 |= readBit(8, 14 - i) << i;

  let fmt2 = 0;
  for (let i = 0; i < 8; i++) fmt2 |= readBit(8, size - 1 - i) << i;
  for (let i = 8; i < 15; i++) fmt2 |= readBit(size - 15 + i, 8) << i;

  assert.equal(fmt1, fmt2, "both format info copies must be identical");
  const unmaskedFmt = fmt1 ^ 0x5412;
  assert.equal(bchRemainder(unmaskedFmt, 0x537, 5, 15), 0, "format info BCH(15,5) syndrome must be 0");
  const ecBits = (unmaskedFmt >>> 13) & 0x3;
  const mask = (unmaskedFmt >>> 10) & 0x7;
  assert.equal(ecBits, 0, "ECC level indicator must be 00 (Level M)");

  // 6. For V7-10, read and verify BOTH copies of 18-bit version info
  if (version >= 7) {
    let ver1 = 0;
    let ver2 = 0;
    for (let i = 0; i < 18; i++) {
      const a = size - 11 + (i % 3);
      const b = Math.floor(i / 3);
      ver1 |= readBit(a, b) << i;
      ver2 |= readBit(b, a) << i;
    }
    assert.equal(ver1, ver2, "both version info copies must match");
    assert.equal(bchRemainder(ver1, 0x1f25, 6, 18), 0, "version info BCH(18,6) syndrome must be 0");
    assert.equal(ver1 >>> 12, version, "decoded version info must match matrix version");
  }

  // 7. Read unmasked zigzag data+ECC bit stream
  const bits = [];
  let upward = true;
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let step = 0; step < size; step++) {
      const r = upward ? size - 1 - step : step;
      for (let dx = 0; dx < 2; dx++) {
        const c = right - dx;
        if (isFunc[r][c]) continue;
        const unmasked = modules[r][c] !== maskCond(mask, r, c);
        bits.push(unmasked ? 1 : 0);
      }
    }
    upward = !upward;
  }

  const codewords = [];
  for (let i = 0; i < spec.totalCW; i++) {
    let b = 0;
    for (let k = 0; k < 8; k++) b = (b << 1) | bits[i * 8 + k];
    codewords.push(b);
  }
  // Remainder bits (if any) must be 0 before masking
  for (let i = spec.totalCW * 8; i < bits.length; i++) {
    assert.equal(bits[i], 0, `remainder bit ${i} must be 0`);
  }

  // 8. De-interleave blocks & verify Reed-Solomon syndromes === 0 on EVERY block
  const blockCount = spec.g1Blocks + spec.g2Blocks;
  const dataBlocks = [];
  const ecBlocks = [];
  for (let b = 0; b < spec.g1Blocks; b++) dataBlocks.push(new Array(spec.g1Data));
  for (let b = 0; b < spec.g2Blocks; b++) dataBlocks.push(new Array(spec.g2Data));
  for (let b = 0; b < blockCount; b++) ecBlocks.push(new Array(spec.ecPerBlock));

  let pos = 0;
  const maxDataLen = Math.max(spec.g1Data, spec.g2Data);
  for (let i = 0; i < maxDataLen; i++) {
    for (let b = 0; b < blockCount; b++) {
      if (i < dataBlocks[b].length) dataBlocks[b][i] = codewords[pos++];
    }
  }
  for (let i = 0; i < spec.ecPerBlock; i++) {
    for (let b = 0; b < blockCount; b++) {
      ecBlocks[b][i] = codewords[pos++];
    }
  }
  assert.equal(pos, spec.totalCW, "must consume every codeword");

  for (let b = 0; b < blockCount; b++) {
    verifyRSSyndromes([...dataBlocks[b], ...ecBlocks[b]], spec.ecPerBlock);
  }

  // 9. Reconstruct data bit stream and decode Byte-mode UTF-8 payload
  const dataBytes = dataBlocks.flat();
  const dataBits = [];
  for (const byte of dataBytes) {
    for (let k = 7; k >= 0; k--) dataBits.push((byte >>> k) & 1);
  }
  let cursor = 0;
  const take = (n) => {
    let val = 0;
    for (let i = 0; i < n; i++) val = (val << 1) | dataBits[cursor++];
    return val;
  };
  const mode = take(4);
  assert.equal(mode, 0b0100, "must be Byte mode (0100)");
  const charLen = take(version <= 9 ? 8 : 16);
  const payload = [];
  for (let i = 0; i < charLen; i++) payload.push(take(8));

  // Verify terminator bits (up to 4 zeros) and alternating 0xEC / 0x11 pad bytes
  const termLen = Math.min(4, dataBits.length - cursor);
  assert.equal(take(termLen), 0, "terminator bits must be 0");
  while (cursor % 8 !== 0) assert.equal(take(1), 0, "byte padding bit must be 0");
  let padIdx = 0;
  while (cursor < dataBits.length) {
    const pad = take(8);
    assert.equal(pad, padIdx % 2 === 0 ? 0xec : 0x11, `pad byte ${padIdx} must alternate 0xEC/0x11`);
    padIdx++;
  }

  return {
    version,
    mask,
    blockCount,
    text: Buffer.from(payload).toString("utf8"),
  };
}

// ---- QR Tests -------------------------------------------------------------

test("QR encoder produces valid ISO-18004 matrices with zero RS syndrome across Versions 1-10", () => {
  const cases = [
    { label: "V1 short", text: "chanshui.dev", expectVersion: 1 },
    { label: "V2 URL", text: "https://chanshui.dev/a", expectVersion: 2 },
    { label: "V3 URL", text: "https://chanshui.dev/history?id=1234", expectVersion: 3 },
    { label: "V4 URL", text: "https://chanshui.dev/history?id=0123456789abcdef0123456", expectVersion: 4 },
    { label: "V5 exact 84-byte boundary", text: "https://chanshui.dev/history?id=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&v=0123456789abcdef0", expectVersion: 5 },
    {
      label: "V6 official 88-char verify URL",
      text: "https://chanshui.dev/history?id=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&verify=0123456789abcdef",
      expectVersion: 6,
    },
    { label: "V7 with 18-bit version info", text: "https://chanshui.dev/history?id=" + "b".repeat(80), expectVersion: 7 },
    { label: "V8 asymmetric G1+G2 blocks", text: "https://chanshui.dev/history?id=" + "c".repeat(108), expectVersion: 8 },
    { label: "V9 5-block interleaving", text: "https://chanshui.dev/history?id=" + "d".repeat(138), expectVersion: 9 },
    { label: "V10 max 213-byte capacity (16-bit len)", text: "x".repeat(213), expectVersion: 10 },
    { label: "UTF-8 Chinese payload (48 bytes)", text: "https://chanshui.dev/history?tag=可达鸭验真", expectVersion: 4 },
    { label: "Empty payload", text: "", expectVersion: 1 },
  ];

  for (const tc of cases) {
    const encoded = qr.encodeQR(tc.text);
    assert.equal(encoded.size, 17 + 4 * tc.expectVersion, `${tc.label}: unexpected size`);
    assert.equal(encoded.version, tc.expectVersion, `${tc.label}: unexpected version`);
    const decoded = decodeAndVerifyQR(encoded.modules);
    assert.equal(decoded.version, tc.expectVersion, `${tc.label}: decoded version mismatch`);
    assert.equal(decoded.text, tc.text, `${tc.label}: round-trip decoded payload mismatch`);
    assert.equal(decoded.mask, encoded.mask, `${tc.label}: format mask mismatch`);
  }

  // Determinism check
  const url = "https://chanshui.dev/history?id=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&verify=0123456789abcdef";
  assert.deepEqual(qr.encodeQR(url), qr.encodeQR(url));

  // Overflow beyond V10-M (213 bytes) throws cleanly
  assert.throws(() => qr.encodeQR("y".repeat(214)), /213 bytes/);
});

test("renderQRSVG and drawQRToCanvas produce crisp output", () => {
  const url = "https://chanshui.dev/history?id=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&verify=0123456789abcdef";
  const svg = qr.renderQRSVG(url, 168);
  assert.match(svg, /^<svg[^>]*xmlns="http:\/\/www\.w3\.org\/2000\/svg"/);
  assert.match(svg, /viewBox="0 0 49 49"/);
  assert.match(svg, /shape-rendering="crispEdges"/);
  assert.match(svg, /<rect[^>]*fill="#FFFFFF"/);
  assert.match(svg, /<path d="M[^"]+" fill="#111418"\/>/);
  assert.ok(svg.endsWith("</svg>"));

  const rects = [];
  let smoothing = true;
  let saved = 0;
  let restored = 0;
  const mockCtx = {
    imageSmoothingEnabled: true,
    fillStyle: "",
    save() { saved++; },
    restore() { restored++; },
    fillRect(x, y, w, h) {
      if (rects.length === 0) smoothing = this.imageSmoothingEnabled;
      rects.push({ x, y, w, h, fill: this.fillStyle });
    },
  };

  qr.drawQRToCanvas(mockCtx, url, 10.4, 20.6, 168);
  assert.equal(smoothing, false, "drawQRToCanvas must disable imageSmoothingEnabled");
  assert.equal(saved, 1);
  assert.equal(restored, 1);
  assert.ok(rects.length > 50, "must render background plus dark module runs");
  assert.deepEqual(rects[0], { x: 10, y: 21, w: 168, h: 168, fill: "#FFFFFF" });
  for (const r of rects) {
    assert.ok(Number.isInteger(r.x) && Number.isInteger(r.y) && Number.isInteger(r.w) && Number.isInteger(r.h));
  }
});

// ---- Certificate Extractor & Markdown Battle Report Tests -----------------

const makePart = (key, contribution, coefficient) => ({
  key,
  label: key,
  applicable: true,
  known: true,
  points: contribution,
  max_points: coefficient,
  weight: coefficient,
  coefficient,
  contribution,
});

function richClaudeV11Input() {
  return {
    reportId: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    model: "claude-opus-5-5",
    createdAt: "2026-12-13T01:00:00Z",
    siteAlias: "A站 | 主力池",
    fp: "match",
    cert: {
      cert_no: "CS-20261213-AAAAAAAA",
      sig: "0123456789abcdef",
      verify_url: "https://chanshui.dev/history?id=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&verify=0123456789abcdef",
      issued_at: "2026-12-13T01:00:00Z",
      issuer: "chanshui.dev",
    },
    verdict: {
      protocol: "anthropic",
      total: {
        mode: "channel",
        score: 98,
        max: 100,
        reason: "",
        parts: [
          makePart("fingerprint", 36, 36),
          makePart("injection", 16, 16),
          makePart("thinking", 18, 18),
          makePart("deep", 10, 10),
          makePart("tools", 10, 10),
          makePart("vision", 6, 6),
          makePart("cache", 4, 4),
        ],
      },
      capability: {
        score: 91,
        max: 100,
        iq_score: 89,
        iq_complete: true,
        vision_score: 94,
        vision_read: 45,
        vision_read_max: 50,
        low_alert: false,
      },
      usage: {
        input_tokens: 148200,
        output_tokens: 30900,
        cache_read_tokens: 2400,
        cache_write_tokens: 1800,
        total_tokens: 182087,
        requests: 76,
      },
      fingerprint: {
        basis: "numeric",
        family: "claude",
        family_name: "Claude",
        family_prob: 0.9998,
        top_model: "claude-opus-5-5",
        top_display: "Claude Opus 5.5",
        top_prob: 0.9994,
        results: [],
        used_outputs: 6,
        low_confidence: false,
        note: "",
        evidence: [],
      },
      injection: {
        inj: 0,
        slope: 0.25,
        r2: 0.999,
        max_residual: 2,
        reliable: true,
        score: 10,
        max_score: 10,
        note: "",
        points: [],
        cache_header: "",
      },
      hidden: {
        status: "clean",
        injected: false,
        score: 10,
        max_score: 10,
        reason: "未检出隐藏系统指令",
        protocol: "anthropic",
        attempts: 2,
        ack_count: 0,
        deny_count: 2,
        asks: [],
        signals: [],
      },
      thinking: {
        pass: true,
        score: 12,
        max_score: 12,
        signature_present: true,
        sig_class: "真签（Anthropic ch.f21）",
        sig_timestamp: 1797123500,
        sig_age_seconds: 12,
        sig_fresh: true,
        original_replay: true,
        tamper_rejected: true,
        tamper_status: 400,
        strictness: [
          { name: "bad_image", title: "坏图校验", status: 400, pass: true },
          { name: "random_thinking_sig", title: "乱码签名", status: 400, pass: true },
          { name: "neg_max_tokens", title: "负数 max_tokens", status: 400, pass: true },
        ],
        think_len: 120,
        sig_len: 692,
        reason: "真签现签且篡改拒收",
        thinking_text: "",
        signature: "",
        answer: "",
      },
      claude_deep: {
        checks: [
          { name: "signature_fresh", title: "现签/复签", pass: true },
          { name: "hi_usage", title: "零注入基准", pass: true },
          { name: "injection", title: "指令注入", pass: true, detail: "干净" },
          { name: "system_passthrough", title: "system 透传", pass: true },
          { name: "tool_range_hijack", title: "工具区间反劫持", pass: true },
        ],
        note: "",
      },
      tools: { status: "pass", pass: true, reason: "工具调用往返一致", protocol: "anthropic" },
      web: { status: "pass", pass: true, reason: "检索到实时事件", protocol: "anthropic" },
      vision: {
        score: 94,
        max: 100,
        recognized: true,
        recognized_score: 50,
        recognized_max: 50,
        answer_score: 45,
        answer_max: 50,
        correct: true,
        chart_version: "v2-20bar-sum",
      },
      iq: {
        score: 89,
        max: 100,
        paper_max: 100,
        complete: true,
        done_count: 9,
        total_questions: 9,
        per_question: Array.from({ length: 9 }, (_, i) => ({
          id: "q" + i,
          title: "Q" + i,
          max: 10,
          earned: i < 8 ? 10 : 5,
          half: i === 8,
          tags: [],
          prompt: "",
          expected: "",
          answer: "",
          thinking_text: "",
          signature: "",
          ms: 500,
          metrics: {
            Status: 200, Ms: 500, Err: "", Answer: "", ThinkingText: "", Signature: "",
            InputTokens: 10, OutputTokens: 10, ThinkingTokens: 0, CacheCreation5m: 0, CacheCreation1h: 0, CacheRead: 0, StopReason: "end_turn",
          },
        })),
        note: "",
      },
      cache: {
        status: "pass",
        pass: true,
        reason: "缓存读取命中 99.2%",
        first: { read: 0, write: 2048, input: 100 },
        second: { read: 2048, write: 0, input: 100 },
        expected_read: 2048,
        actual_read: 2048,
        delta: 0,
        protocol: "anthropic",
      },
      force_cache: {
        steps: [],
        forced: false,
        conclusion: "未强制加缓存",
        note: "",
      },
      conversation: {
        rounds: 4,
        hits: 3,
        drops: 0,
        status: "pass",
        pass: true,
        reason: "4 轮连续命中",
        turns: [],
      },
      token_inflation: {
        status: "normal",
        reason: "四轮守恒误差 < 2%",
        total_estimated_input: 5000,
        total_reported_input: 5040,
        input_inflation_pct: 0.8,
        total_estimated_output: 1000,
        total_reported_output: 1010,
        output_inflation_pct: 1.0,
        fixed_overhead: 18,
        rounds: [],
      },
      knowledge: {
        status: "pass",
        cutoff: "2026-08",
        label: "2026 年 8 月",
        correct: 8,
        total: 8,
        reason: "锚点一致",
        protocol: "anthropic",
      },
      anticheat: {
        detected: false,
        confirmed_count: 0,
        signals: [],
      },
    },
  };
}

test("extractCertificateSections and buildBattleReportMarkdown cover all v11 Claude sections with zero NaN/undefined", () => {
  const input = richClaudeV11Input();
  const sections = cert.extractCertificateSections(input);
  const byKey = Object.fromEntries(sections.map((s) => [s.key, s]));

  const expectedKeys = [
    "fingerprint",
    "injection",
    "thinking",
    "claude_deep",
    "strictness",
    "tools",
    "web",
    "vision",
    "iq",
    "cache",
    "force_cache",
    "conversation",
    "token_inflation",
    "knowledge",
    "anticheat",
  ];
  for (const key of expectedKeys) {
    assert.ok(byKey[key], `missing expected section: ${key}`);
  }

  assert.equal(byKey.fingerprint.status, "pass");
  assert.match(byKey.fingerprint.headline, /99\.9%/);
  assert.equal(byKey.fingerprint.scoreLabel, "36/36");

  assert.equal(byKey.injection.status, "pass");
  assert.match(byKey.injection.headline, /0 token/);
  assert.match(byKey.injection.headline, /10\/10/);

  assert.equal(byKey.thinking.status, "pass");
  assert.match(byKey.thinking.headline, /真签现签/);

  assert.equal(byKey.vision.status, "pass");
  assert.match(byKey.vision.headline, /45\/50/);
  assert.match(byKey.vision.detail, /20 根柱图/);

  assert.equal(byKey.iq.status, "pass");
  assert.equal(byKey.iq.scoreLabel, "能力实测");
  assert.match(byKey.iq.headline, /89\/100/);
  assert.match(byKey.iq.headline, /8\/9/);

  assert.equal(byKey.token_inflation.status, "pass");
  assert.equal(byKey.token_inflation.scoreLabel, "不计主分");
  assert.match(byKey.token_inflation.headline, /\+0\.8%/);
  assert.match(byKey.token_inflation.detail, /18 tok/);

  assert.equal(byKey.anticheat.status, "pass");
  assert.match(byKey.anticheat.headline, /0 信号/);

  // Zero undefined / NaN anywhere in extracted section text
  const serializedSections = JSON.stringify(sections);
  assert.doesNotMatch(serializedSections, /\bundefined\b|\bNaN\b/);

  const md = cert.buildBattleReportMarkdown(input);
  assert.doesNotMatch(md, /\bundefined\b|\bNaN\b/);
  assert.match(md, /claude-opus-5-5/);
  assert.match(md, /A站 \| 主力池/);
  assert.match(md, /CS-20261213-AAAAAAAA/);
  assert.match(md, /0123456789abcdef/);
  assert.match(md, /98 \/ 100/);
  assert.match(md, /能力综合 91\/100/);
  assert.match(md, /推理 89\/100/);
  assert.match(md, /识图精读 45\/50/);
  assert.match(md, /https:\/\/chanshui\.dev\/history\?id=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&verify=0123456789abcdef/);
  for (const s of sections) {
    assert.ok(md.includes(s.title), `markdown table must include ${s.title}`);
  }
});

test("extractCertificateSections and Markdown handle GPT official pass and softland failure", () => {
  const gptPass = {
    reportId: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    model: "gpt-6.3",
    createdAt: "2026-12-13T02:00:00Z",
    fp: "match",
    verdict: {
      protocol: "openai",
      total: {
        mode: "channel",
        score: 96,
        max: 100,
        reason: "",
        parts: [makePart("fingerprint", 40, 40), makePart("gpt_official", 12, 12)],
      },
      fingerprint: {
        basis: "numeric",
        family: "gpt",
        family_name: "GPT",
        family_prob: 0.9999,
        top_model: "gpt-6.3",
        top_prob: 0.9995,
        results: [],
        used_outputs: 5,
        low_confidence: false,
        note: "",
        evidence: [],
      },
      injection: null,
      hidden: null,
      thinking: null,
      iq: null,
      gpt_official: {
        model: "gpt-6.3",
        status: "official",
        service_tier: "priority",
        softland_detected: false,
        hard_passed: 3,
        hard_total: 3,
        checks: [
          { name: "responses_wire", title: "Responses 原生协议", pass: true },
          { name: "param_strictness", title: "参数边界校验", pass: true },
          { name: "reasoning_effort", title: "推理参数支持", pass: true },
        ],
        summary: "Responses 与 reasoning.effort 均符合 OpenAI 官方规范",
      },
    },
  };

  const passSections = cert.extractCertificateSections(gptPass);
  const gptItem = passSections.find((s) => s.key === "gpt_official");
  assert.ok(gptItem, "gpt_official section must be extracted");
  assert.equal(gptItem.status, "pass");
  assert.equal(gptItem.scoreLabel, "12/12");
  assert.match(gptItem.headline, /原厂官方 · 3\/3/);
  assert.match(gptItem.detail, /service_tier=priority/);

  // Now simulate soft-landing fake GPT proxy
  const gptSoftland = {
    ...gptPass,
    verdict: {
      ...gptPass.verdict,
      gpt_official: {
        model: "gpt-6.3",
        status: "unofficial",
        softland_detected: true,
        hard_passed: 1,
        hard_total: 3,
        summary: "非法 temperature=99 返回 HTTP 200",
      },
    },
  };
  const failSections = cert.extractCertificateSections(gptSoftland);
  const failItem = failSections.find((s) => s.key === "gpt_official");
  assert.equal(failItem.status, "fail");
  assert.match(failItem.headline, /200 软着陆伪装/);

  const failMd = cert.buildBattleReportMarkdown(gptSoftland);
  assert.match(failMd, /建议复核/);
  assert.match(failMd, /GPT 官方协议/);
  assert.doesNotMatch(failMd, /\bundefined\b|\bNaN\b/);
});

test("extractCertificateSections handles legacy verdicts, DeepSeek/Kimi, anti-cheat, stale ch.f21, and missing cert", () => {
  const legacy = {
    reportId: "cccccccccccccccccccccccccccccccc",
    model: "deepseek-r2",
    createdAt: "2026-11-01T12:00:00Z",
    fp: "fake",
    verdict: {
      total: {
        score: 42,
        max: 100,
        reason: "",
        parts: [
          makePart("fingerprint", 0, 30),
          makePart("deepseek_official", 0, 15),
          makePart("kimi_kvv", 10, 10),
        ],
      },
      fingerprint: {
        basis: "numeric",
        family: "qwen",
        family_name: "Qwen",
        family_prob: 0.9999,
        top_model: "qwen-3-32b",
        top_prob: 0.9998,
        results: [],
        used_outputs: 8,
        low_confidence: false,
        note: "",
        evidence: [],
      },
      injection: {
        inj: 2400,
        slope: 0.25,
        r2: 0.99,
        max_residual: 5,
        reliable: true,
        score: 6,
        max_score: 10,
        mode: "visible_injection",
        note: "",
        points: [{ n: 100, input: 2425, total: 2425 }],
        cache_header: "",
      },
      hidden: null,
      thinking: {
        pass: true,
        score: 8,
        max_score: 12,
        signature_present: true,
        sig_class: "历史/缓存签",
        sig_timestamp: 1700000000,
        sig_age_seconds: 7200,
        sig_fresh: false,
        think_len: 40,
        sig_len: 500,
        reason: "",
        thinking_text: "",
        signature: "",
        answer: "",
      },
      claude_deep: {
        checks: [{ name: "signature_fresh", title: "现签/复签", pass: true }],
        note: "",
      },
      deepseek_official: {
        status: "unofficial",
        official: false,
        passed: 1,
        total: 5,
        hard_passed: 0,
        hard_total: 4,
        softland_detected: true,
        reason: "非法参数返回 200",
        checks: [],
      },
      kimi_kvv: {
        status: "verified",
        verified: true,
        vendor_mode: "official_1p",
        passed: 5,
        total: 5,
        hard_passed: 4,
        hard_total: 4,
        reason: "全部通过",
        checks: [],
      },
      vision: {
        score: 50,
        max: 100,
        recognized: true,
        recognized_score: 50,
        recognized_max: 50,
        answer_score: 0,
        answer_max: 50,
        correct: false,
      },
      tools: { status: "error", pass: null, reason: "", protocol: "chat", error: "upstream timeout" },
      iq: null,
      anticheat: {
        detected: true,
        confirmed_count: 1,
        penalized_parts: ["fingerprint"],
        signals: [
          {
            code: "claude_deep_tool_hijack",
            section: "fingerprint",
            severity: "high",
            title: "工具区间劫持",
            detail: "命中固定查表回复",
          },
        ],
      },
    },
  };

  const sections = cert.extractCertificateSections(legacy);
  const byKey = Object.fromEntries(sections.map((s) => [s.key, s]));

  assert.equal(byKey.fingerprint.status, "fail");
  assert.equal(byKey.injection.status, "warn");
  assert.equal(byKey.thinking.status, "warn");
  assert.match(byKey.thinking.headline, /历史\/缓存复签/);
  // claude_deep must reconcile against stale ch.f21 signature!
  assert.equal(byKey.claude_deep.status, "warn");
  assert.equal(byKey.deepseek_official.status, "fail");
  assert.equal(byKey.kimi_kvv.status, "pass");
  assert.equal(byKey.tools.status, "skip");
  assert.equal(byKey.vision.status, "warn");
  assert.match(byKey.vision.detail, /40 根 K 线/);
  assert.equal(byKey.anticheat.status, "fail");
  assert.match(byKey.anticheat.headline, /1 项作假信号/);

  const md = cert.buildBattleReportMarkdown(legacy);
  assert.doesNotMatch(md, /\bundefined\b|\bNaN\b/);
  assert.match(md, /CS-20261101-CCCCCCCC/);
  assert.match(md, /实锤掺水/);
  assert.match(md, /https:\/\/chanshui\.dev\/history\?id=cccccccccccccccccccccccccccccccc/);
});

test("renderCertificateCanvas draws both light and dark themes cleanly at 2x HiDPI", async () => {
  const fs = require("node:fs");
  const path = require("node:path");
  const vm = require("node:vm");
  const ts = require("typescript");

  // Without DOM, renderCertificateCanvas throws cleanly and copyCertificatePNG returns false
  const input = richClaudeV11Input();
  assert.throws(() => cert.renderCertificateCanvas(input), /browser DOM/);
  assert.equal(await cert.copyCertificatePNG(input), false);

  const file = path.join(__dirname, "../lib/certificate-export.ts");
  const compiled = ts.transpileModule(fs.readFileSync(file, "utf8"), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, esModuleInterop: true },
  }).outputText;

  for (const theme of ["light", "dark"]) {
    let qrDisabledSmoothing = false;
    let scaleArgs = null;
    const drawnTexts = [];

    const mockCtx = {
      fillStyle: "",
      strokeStyle: "",
      lineWidth: 1,
      lineCap: "butt",
      lineJoin: "miter",
      font: "",
      textAlign: "left",
      textBaseline: "alphabetic",
      globalAlpha: 1,
      imageSmoothingEnabled: true,
      scale(sx, sy) { scaleArgs = [sx, sy]; },
      save() {},
      restore() {},
      beginPath() {},
      closePath() {},
      moveTo() {},
      lineTo() {},
      arc() {},
      arcTo() {},
      quadraticCurveTo() {},
      rect() {},
      clip() {},
      translate() {},
      rotate() {},
      setLineDash() {},
      fill() {},
      stroke() {},
      strokeRect() {},
      fillRect() {
        if (this.imageSmoothingEnabled === false) qrDisabledSmoothing = true;
      },
      fillText(text) { drawnTexts.push(String(text)); },
      measureText(text) { return { width: String(text).length * 7 }; },
      createLinearGradient() {
        return { addColorStop() {} };
      },
    };

    const mockCanvas = {
      width: 0,
      height: 0,
      getContext(kind) {
        assert.equal(kind, "2d");
        return mockCtx;
      },
    };

    const mod = { exports: {} };
    vm.runInNewContext(
      compiled,
      {
        exports: mod.exports,
        module: mod,
        require: (dep) => appRequire(dep, path.dirname(file)),
        document: {
          createElement(tag) {
            assert.equal(tag, "canvas");
            return mockCanvas;
          },
        },
        console,
      },
      { filename: file },
    );

    const out = mod.exports.renderCertificateCanvas({ ...input, theme });
    assert.equal(out, mockCanvas);
    assert.equal(out.width, 2400, "logical 1200px @ 2x scale must produce 2400px physical width");
    assert.ok(out.height >= 2400, "dynamic 2x height must accommodate all 15 sections + header + footer");
    assert.deepEqual(scaleArgs, [2, 2]);
    assert.equal(qrDisabledSmoothing, true, "QR code must render with imageSmoothingEnabled=false");
    assert.ok(drawnTexts.some((t) => t.includes("CS-20261213-AAAAAAAA")));
    assert.ok(drawnTexts.some((t) => t.includes("鉴定通过")));
    assert.ok(drawnTexts.some((t) => t.includes("模型能力实测")));
  }
});

test("certificate palette enforces WCAG AA contrast and syncs all 8 heraldic accents", () => {
  function parseHex(hex) {
    const clean = hex.replace(/^#/, "");
    return [
      parseInt(clean.slice(0, 2), 16),
      parseInt(clean.slice(2, 4), 16),
      parseInt(clean.slice(4, 6), 16),
    ];
  }
  function blendRgba(rgba, bgHex) {
    const m = rgba.match(/^rgba\(\s*(\d+),\s*(\d+),\s*(\d+),\s*([0-9.]+)\s*\)$/);
    assert.ok(m, `Expected rgba string, got ${rgba}`);
    const [br, bg, bb] = parseHex(bgHex);
    const a = Number(m[4]);
    return [
      Math.round(Number(m[1]) * a + br * (1 - a)),
      Math.round(Number(m[2]) * a + bg * (1 - a)),
      Math.round(Number(m[3]) * a + bb * (1 - a)),
    ];
  }
  function relLum([r, g, b]) {
    const lin = [r, g, b].map((c) => {
      const s = c / 255;
      return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
    });
    return 0.2126 * lin[0] + 0.7152 * lin[1] + 0.0722 * lin[2];
  }
  function contrast(fgRgb, bgRgb) {
    const l1 = relLum(fgRgb);
    const l2 = relLum(bgRgb);
    return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
  }

  // Default normalization falls back cleanly to brass
  assert.equal(cert.normalizeCertificateAccent(undefined), "brass");
  assert.equal(cert.normalizeCertificateAccent("unknown-accent"), "brass");
  assert.equal(cert.normalizeCertificateAccent(" COBALT "), "cobalt");

  const expectedAccents = {
    mono: { light: "#3F4450", dark: "#C8CDD8" },
    cobalt: { light: "#1C54B8", dark: "#76ABFF" },
    mint: { light: "#0E6E64", dark: "#5ECBB9" },
    orange: { light: "#A63D16", dark: "#EF9464" },
    brass: { light: "#7C530E", dark: "#DEB862" },
    fjord: { light: "#0F6482", dark: "#66C2E0" },
    rosewood: { light: "#9E2954", dark: "#EB88AB" },
    indigo: { light: "#384699", dark: "#91A2F0" },
  };

  // Base Light AA contrast fixes
  const lightDefault = cert.resolveCertificatePalette("light");
  assert.equal(lightDefault.accent, "#7C530E");
  assert.equal(lightDefault.inkSub, "#414855");
  assert.equal(lightDefault.inkMuted, "#596170");
  assert.equal(lightDefault.status.warn.fg, "#945005");
  assert.equal(lightDefault.status.skip.fg, "#555C69");
  assert.ok(contrast(parseHex(lightDefault.inkMuted), parseHex(lightDefault.paper)) >= 4.5);
  assert.ok(contrast(parseHex(lightDefault.inkMuted), parseHex(lightDefault.card)) >= 4.5);
  assert.ok(contrast(parseHex(lightDefault.inkSub), parseHex(lightDefault.paper)) >= 4.5);
  assert.ok(contrast(parseHex(lightDefault.status.warn.fg), parseHex(lightDefault.status.warn.bg)) >= 4.5);
  assert.ok(contrast(parseHex(lightDefault.status.skip.fg), parseHex(lightDefault.status.skip.bg)) >= 4.5);

  // Base Dark inkMuted fix
  const darkDefault = cert.resolveCertificatePalette("dark");
  assert.equal(darkDefault.accent, "#DEB862");
  assert.equal(darkDefault.inkMuted, "#8D98AA");
  assert.ok(contrast(parseHex(darkDefault.inkMuted), parseHex(darkDefault.paper)) >= 4.5);
  assert.ok(contrast(parseHex(darkDefault.inkMuted), parseHex(darkDefault.card)) >= 4.5);

  // All 8 accents across light & dark meet >= 4.5:1 AA on paper, card, and soft pill
  for (const [id, hexes] of Object.entries(expectedAccents)) {
    const lp = cert.resolveCertificatePalette("light", id);
    const dp = cert.resolveCertificatePalette("dark", id);
    assert.equal(lp.accent, hexes.light, `light ${id} accent mismatch`);
    assert.equal(dp.accent, hexes.dark, `dark ${id} accent mismatch`);

    assert.ok(
      contrast(parseHex(lp.accent), parseHex(lp.paper)) >= 4.5,
      `light ${id} accent on paper failed AA`,
    );
    assert.ok(
      contrast(parseHex(lp.accent), blendRgba(lp.accentSoft, lp.paper)) >= 4.5,
      `light ${id} accent on accentSoft failed AA`,
    );
    assert.ok(
      contrast(parseHex(dp.accent), parseHex(dp.card)) >= 4.5,
      `dark ${id} accent on card failed AA`,
    );
    assert.ok(
      contrast(parseHex(dp.accent), blendRgba(dp.accentSoft, dp.paper)) >= 4.5,
      `dark ${id} accent on accentSoft failed AA`,
    );
  }
});
