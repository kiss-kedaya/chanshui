// Zero-dependency ISO/IEC 18004 QR Code encoder (Byte mode / UTF-8, ECC Level M, Versions 1-10).
// Designed for crisp canvas and SVG rendering without external packages.

export interface QRMatrix {
  size: number;
  version: number;
  mask: number;
  modules: boolean[][];
}

export interface QRDrawOptions {
  dark?: string;
  light?: string;
  quietModules?: number;
}

interface VersionSpec {
  version: number;
  totalCodewords: number;
  ecPerBlock: number;
  g1Blocks: number;
  g1Data: number;
  g2Blocks: number;
  g2Data: number;
  alignments: readonly number[];
}

// ISO/IEC 18004 Table 9 (ECC Level M) & Annex E Table E.1 (Versions 1-10).
const VERSION_SPECS: readonly VersionSpec[] = [
  { version: 1, totalCodewords: 26, ecPerBlock: 10, g1Blocks: 1, g1Data: 16, g2Blocks: 0, g2Data: 0, alignments: [] },
  { version: 2, totalCodewords: 44, ecPerBlock: 16, g1Blocks: 1, g1Data: 28, g2Blocks: 0, g2Data: 0, alignments: [6, 18] },
  { version: 3, totalCodewords: 70, ecPerBlock: 26, g1Blocks: 1, g1Data: 44, g2Blocks: 0, g2Data: 0, alignments: [6, 22] },
  { version: 4, totalCodewords: 100, ecPerBlock: 18, g1Blocks: 2, g1Data: 32, g2Blocks: 0, g2Data: 0, alignments: [6, 26] },
  { version: 5, totalCodewords: 134, ecPerBlock: 24, g1Blocks: 2, g1Data: 43, g2Blocks: 0, g2Data: 0, alignments: [6, 30] },
  { version: 6, totalCodewords: 172, ecPerBlock: 16, g1Blocks: 4, g1Data: 27, g2Blocks: 0, g2Data: 0, alignments: [6, 34] },
  { version: 7, totalCodewords: 196, ecPerBlock: 18, g1Blocks: 4, g1Data: 31, g2Blocks: 0, g2Data: 0, alignments: [6, 22, 38] },
  { version: 8, totalCodewords: 242, ecPerBlock: 22, g1Blocks: 2, g1Data: 38, g2Blocks: 2, g2Data: 39, alignments: [6, 24, 42] },
  { version: 9, totalCodewords: 292, ecPerBlock: 22, g1Blocks: 3, g1Data: 36, g2Blocks: 2, g2Data: 37, alignments: [6, 26, 46] },
  { version: 10, totalCodewords: 346, ecPerBlock: 26, g1Blocks: 4, g1Data: 43, g2Blocks: 1, g2Data: 44, alignments: [6, 28, 50] },
];

// ECC Level M indicator in ISO/IEC 18004 Table 25 is binary 00 (0).
const EC_LEVEL_M_BITS = 0;

// ---- UTF-8 encoding (works in Browser, Node, and stripped VM realms) ------

function utf8Encode(text: string): Uint8Array {
  const out: number[] = [];
  for (let i = 0; i < text.length; i++) {
    let cp = text.charCodeAt(i);
    if (cp >= 0xd800 && cp <= 0xdbff && i + 1 < text.length) {
      const lo = text.charCodeAt(i + 1);
      if (lo >= 0xdc00 && lo <= 0xdfff) {
        cp = 0x10000 + ((cp - 0xd800) << 10) + (lo - 0xdc00);
        i++;
      }
    }
    if (cp < 0x80) {
      out.push(cp);
    } else if (cp < 0x800) {
      out.push(0xc0 | (cp >> 6), 0x80 | (cp & 0x3f));
    } else if (cp < 0x10000) {
      out.push(0xe0 | (cp >> 12), 0x80 | ((cp >> 6) & 0x3f), 0x80 | (cp & 0x3f));
    } else {
      out.push(
        0xf0 | (cp >> 18),
        0x80 | ((cp >> 12) & 0x3f),
        0x80 | ((cp >> 6) & 0x3f),
        0x80 | (cp & 0x3f),
      );
    }
  }
  return Uint8Array.from(out);
}

// ---- GF(256) arithmetic with primitive polynomial 0x11D -------------------

const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);

(() => {
  let x = 1;
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x;
    GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) {
    GF_EXP[i] = GF_EXP[i - 255];
  }
})();

function gfMul(a: number, b: number): number {
  if (a === 0 || b === 0) return 0;
  return GF_EXP[GF_LOG[a] + GF_LOG[b]];
}

// Returns generator polynomial coefficients of degree `degree` in descending order,
// omitting the implicit leading 1 (length === degree).
// g(x) = prod_{i=0..degree-1} (x - alpha^i).
function rsGeneratorPoly(degree: number): Uint8Array {
  let poly = new Uint8Array([1]);
  for (let i = 0; i < degree; i++) {
    const root = GF_EXP[i];
    const next = new Uint8Array(poly.length + 1);
    for (let j = 0; j < poly.length; j++) {
      next[j] ^= poly[j];
      next[j + 1] ^= gfMul(poly[j], root);
    }
    poly = next;
  }
  return poly.slice(1);
}

function rsRemainder(data: Uint8Array, ecCount: number): Uint8Array {
  const gen = rsGeneratorPoly(ecCount);
  const rem = new Uint8Array(ecCount);
  for (let i = 0; i < data.length; i++) {
    const factor = data[i] ^ rem[0];
    rem.copyWithin(0, 1);
    rem[ecCount - 1] = 0;
    if (factor !== 0) {
      for (let j = 0; j < ecCount; j++) {
        rem[j] ^= gfMul(gen[j], factor);
      }
    }
  }
  return rem;
}

// ---- Bit buffer & Version selection ---------------------------------------

function dataCodewordCount(spec: VersionSpec): number {
  return spec.g1Blocks * spec.g1Data + spec.g2Blocks * spec.g2Data;
}

function byteLengthBitWidth(version: number): number {
  return version <= 9 ? 8 : 16;
}

function selectVersion(byteLen: number): VersionSpec {
  for (const spec of VERSION_SPECS) {
    const totalDataBits = dataCodewordCount(spec) * 8;
    const neededBits = 4 + byteLengthBitWidth(spec.version) + byteLen * 8;
    if (neededBits <= totalDataBits) {
      return spec;
    }
  }
  throw new Error(`QR payload (${byteLen} bytes) exceeds Version 10-M capacity (213 bytes)`);
}

function buildDataCodewords(bytes: Uint8Array, spec: VersionSpec): Uint8Array {
  const dataCW = dataCodewordCount(spec);
  const totalBits = dataCW * 8;
  const bits: number[] = [];

  const pushBits = (val: number, width: number) => {
    for (let i = width - 1; i >= 0; i--) {
      bits.push((val >>> i) & 1);
    }
  };

  // Byte mode indicator: 0100
  pushBits(0b0100, 4);
  // Character count indicator: 8-bit (V1-9) or 16-bit (V10)
  pushBits(bytes.length, byteLengthBitWidth(spec.version));
  // Raw UTF-8 payload bytes
  for (let i = 0; i < bytes.length; i++) {
    pushBits(bytes[i], 8);
  }
  // Up to 4 zero terminator bits
  const term = Math.min(4, totalBits - bits.length);
  pushBits(0, term);
  // Pad to byte boundary
  while (bits.length % 8 !== 0) {
    bits.push(0);
  }
  // Pack bytes
  const out = new Uint8Array(dataCW);
  const filledBytes = bits.length / 8;
  for (let b = 0; b < filledBytes; b++) {
    let val = 0;
    for (let k = 0; k < 8; k++) {
      val = (val << 1) | bits[b * 8 + k];
    }
    out[b] = val;
  }
  // Alternating 0xEC / 0x11 pad bytes
  let padIdx = 0;
  for (let b = filledBytes; b < dataCW; b++) {
    out[b] = padIdx % 2 === 0 ? 0xec : 0x11;
    padIdx++;
  }
  return out;
}

function interleaveCodewords(dataCodewords: Uint8Array, spec: VersionSpec): Uint8Array {
  const dataBlocks: Uint8Array[] = [];
  const ecBlocks: Uint8Array[] = [];
  let offset = 0;

  for (let i = 0; i < spec.g1Blocks; i++) {
    const blk = dataCodewords.slice(offset, offset + spec.g1Data);
    offset += spec.g1Data;
    dataBlocks.push(blk);
    ecBlocks.push(rsRemainder(blk, spec.ecPerBlock));
  }
  for (let i = 0; i < spec.g2Blocks; i++) {
    const blk = dataCodewords.slice(offset, offset + spec.g2Data);
    offset += spec.g2Data;
    dataBlocks.push(blk);
    ecBlocks.push(rsRemainder(blk, spec.ecPerBlock));
  }

  const out = new Uint8Array(spec.totalCodewords);
  let pos = 0;
  const maxDataLen = Math.max(spec.g1Data, spec.g2Data);
  for (let i = 0; i < maxDataLen; i++) {
    for (let b = 0; b < dataBlocks.length; b++) {
      if (i < dataBlocks[b].length) {
        out[pos++] = dataBlocks[b][i];
      }
    }
  }
  for (let i = 0; i < spec.ecPerBlock; i++) {
    for (let b = 0; b < ecBlocks.length; b++) {
      out[pos++] = ecBlocks[b][i];
    }
  }
  return out;
}

// ---- Function patterns, format & version BCH ------------------------------

function computeFormatBits(mask: number): number {
  const data = (EC_LEVEL_M_BITS << 3) | (mask & 7);
  let rem = data << 10;
  for (let i = 14; i >= 10; i--) {
    if ((rem >>> i) & 1) rem ^= 0x537 << (i - 10);
  }
  return ((data << 10) | rem) ^ 0x5412;
}

function computeVersionBits(version: number): number {
  let rem = version << 12;
  for (let i = 17; i >= 12; i--) {
    if ((rem >>> i) & 1) rem ^= 0x1f25 << (i - 12);
  }
  return (version << 12) | rem;
}

function createMatrix(size: number): boolean[][] {
  return Array.from({ length: size }, () => Array<boolean>(size).fill(false));
}

function drawFinderPattern(
  modules: boolean[][],
  isFunction: boolean[][],
  top: number,
  left: number,
): void {
  const size = modules.length;
  for (let dr = -1; dr <= 7; dr++) {
    const r = top + dr;
    if (r < 0 || r >= size) continue;
    for (let dc = -1; dc <= 7; dc++) {
      const c = left + dc;
      if (c < 0 || c >= size) continue;
      const inOuter = dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6;
      const dark =
        inOuter &&
        (dr === 0 ||
          dr === 6 ||
          dc === 0 ||
          dc === 6 ||
          (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4));
      modules[r][c] = dark;
      isFunction[r][c] = true;
    }
  }
}

function drawAlignmentPattern(
  modules: boolean[][],
  isFunction: boolean[][],
  centerR: number,
  centerC: number,
): void {
  for (let dr = -2; dr <= 2; dr++) {
    for (let dc = -2; dc <= 2; dc++) {
      const dist = Math.max(Math.abs(dr), Math.abs(dc));
      modules[centerR + dr][centerC + dc] = dist !== 1;
      isFunction[centerR + dr][centerC + dc] = true;
    }
  }
}

function drawFormatBits(modules: boolean[][], isFunction: boolean[][], mask: number): void {
  const size = modules.length;
  const bits = computeFormatBits(mask);

  // Copy 1: around top-left finder
  for (let i = 0; i <= 5; i++) {
    modules[i][8] = ((bits >>> i) & 1) !== 0;
    isFunction[i][8] = true;
  }
  modules[7][8] = ((bits >>> 6) & 1) !== 0;
  isFunction[7][8] = true;
  modules[8][8] = ((bits >>> 7) & 1) !== 0;
  isFunction[8][8] = true;
  modules[8][7] = ((bits >>> 8) & 1) !== 0;
  isFunction[8][7] = true;
  for (let i = 9; i < 15; i++) {
    modules[8][14 - i] = ((bits >>> i) & 1) !== 0;
    isFunction[8][14 - i] = true;
  }

  // Copy 2: top-right and bottom-left
  for (let i = 0; i < 8; i++) {
    modules[8][size - 1 - i] = ((bits >>> i) & 1) !== 0;
    isFunction[8][size - 1 - i] = true;
  }
  for (let i = 8; i < 15; i++) {
    modules[size - 15 + i][8] = ((bits >>> i) & 1) !== 0;
    isFunction[size - 15 + i][8] = true;
  }

  // Always-dark module at (4*V + 9, 8) === (size - 8, 8)
  modules[size - 8][8] = true;
  isFunction[size - 8][8] = true;
}

function drawVersionBits(modules: boolean[][], isFunction: boolean[][], version: number): void {
  if (version < 7) return;
  const size = modules.length;
  const bits = computeVersionBits(version);
  for (let i = 0; i < 18; i++) {
    const bit = ((bits >>> i) & 1) !== 0;
    const a = size - 11 + (i % 3);
    const b = Math.floor(i / 3);
    modules[a][b] = bit;
    isFunction[a][b] = true;
    modules[b][a] = bit;
    isFunction[b][a] = true;
  }
}

function drawFunctionPatterns(
  modules: boolean[][],
  isFunction: boolean[][],
  spec: VersionSpec,
): void {
  const size = modules.length;

  // Timing patterns (row 6 and col 6)
  for (let i = 0; i < size; i++) {
    const dark = i % 2 === 0;
    modules[6][i] = dark;
    isFunction[6][i] = true;
    modules[i][6] = dark;
    isFunction[i][6] = true;
  }

  // 3 Finder patterns + 1-module white separators
  drawFinderPattern(modules, isFunction, 0, 0);
  drawFinderPattern(modules, isFunction, 0, size - 7);
  drawFinderPattern(modules, isFunction, size - 7, 0);

  // Alignment patterns (skip the 3 corners overlapping finders)
  const coords = spec.alignments;
  for (let i = 0; i < coords.length; i++) {
    for (let j = 0; j < coords.length; j++) {
      const isCorner =
        (i === 0 && j === 0) ||
        (i === 0 && j === coords.length - 1) ||
        (i === coords.length - 1 && j === 0);
      if (isCorner) continue;
      drawAlignmentPattern(modules, isFunction, coords[i], coords[j]);
    }
  }

  // Reserve format info (placeholder mask 0) and version info (V7-10)
  drawFormatBits(modules, isFunction, 0);
  drawVersionBits(modules, isFunction, spec.version);
}

function placeCodewords(
  modules: boolean[][],
  isFunction: boolean[][],
  codewords: Uint8Array,
): void {
  const size = modules.length;
  const totalBits = codewords.length * 8;
  let bitIndex = 0;
  let upward = true;

  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let step = 0; step < size; step++) {
      const r = upward ? size - 1 - step : step;
      for (let dx = 0; dx < 2; dx++) {
        const c = right - dx;
        if (isFunction[r][c]) continue;
        let dark = false;
        if (bitIndex < totalBits) {
          dark = ((codewords[bitIndex >>> 3] >>> (7 - (bitIndex & 7))) & 1) !== 0;
          bitIndex++;
        }
        modules[r][c] = dark;
      }
    }
    upward = !upward;
  }
}

// ---- Masking & ISO/IEC 18004 N1-N4 Penalty Evaluation ---------------------

function maskBit(mask: number, r: number, c: number): boolean {
  switch (mask) {
    case 0:
      return (r + c) % 2 === 0;
    case 1:
      return r % 2 === 0;
    case 2:
      return c % 3 === 0;
    case 3:
      return (r + c) % 3 === 0;
    case 4:
      return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
    case 5:
      return ((r * c) % 2) + ((r * c) % 3) === 0;
    case 6:
      return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0;
    case 7:
      return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;
    default:
      return false;
  }
}

function applyMask(base: boolean[][], isFunction: boolean[][], mask: number): boolean[][] {
  const size = base.length;
  const masked = createMatrix(size);
  for (let r = 0; r < size; r++) {
    for (let c = 0; c < size; c++) {
      masked[r][c] = isFunction[r][c] ? base[r][c] : base[r][c] !== maskBit(mask, r, c);
    }
  }
  drawFormatBits(masked, isFunction, mask);
  return masked;
}

const FINDER_LIKE_A = [true, false, true, true, true, false, true, false, false, false, false];
const FINDER_LIKE_B = [false, false, false, false, true, false, true, true, true, false, true];

function matchesPattern11(line: boolean[], start: number, pattern: readonly boolean[]): boolean {
  for (let k = 0; k < 11; k++) {
    if (line[start + k] !== pattern[k]) return false;
  }
  return true;
}

function linePenaltyN1N3(line: boolean[]): number {
  const n = line.length;
  let score = 0;
  // N1: runs of 5 or more adjacent modules of the same color
  let runColor = line[0];
  let runLen = 1;
  for (let i = 1; i < n; i++) {
    if (line[i] === runColor) {
      runLen++;
    } else {
      if (runLen >= 5) score += 3 + (runLen - 5);
      runColor = line[i];
      runLen = 1;
    }
  }
  if (runLen >= 5) score += 3 + (runLen - 5);

  // N3: finder-like 1:1:3:1:1 with 4 light modules on either side
  for (let i = 0; i <= n - 11; i++) {
    if (matchesPattern11(line, i, FINDER_LIKE_A) || matchesPattern11(line, i, FINDER_LIKE_B)) {
      score += 40;
    }
  }
  return score;
}

function computePenalty(modules: boolean[][]): number {
  const size = modules.length;
  let score = 0;

  // N1 + N3 on rows
  for (let r = 0; r < size; r++) {
    score += linePenaltyN1N3(modules[r]);
  }
  // N1 + N3 on columns
  const col = new Array<boolean>(size);
  for (let c = 0; c < size; c++) {
    for (let r = 0; r < size; r++) col[r] = modules[r][c];
    score += linePenaltyN1N3(col);
  }

  // N2: 2x2 blocks of identical color
  for (let r = 0; r < size - 1; r++) {
    const row0 = modules[r];
    const row1 = modules[r + 1];
    for (let c = 0; c < size - 1; c++) {
      const color = row0[c];
      if (color === row0[c + 1] && color === row1[c] && color === row1[c + 1]) {
        score += 3;
      }
    }
  }

  // N4: dark/light module balance in 5% steps from 50%
  let dark = 0;
  for (let r = 0; r < size; r++) {
    for (let c = 0; c < size; c++) {
      if (modules[r][c]) dark++;
    }
  }
  const total = size * size;
  const k = Math.floor(Math.abs(dark * 20 - total * 10) / total);
  score += k * 10;

  return score;
}

// ---- Public API -----------------------------------------------------------

export function encodeQR(text: string): QRMatrix {
  const payload = utf8Encode(text);
  const spec = selectVersion(payload.length);
  const size = 17 + 4 * spec.version;

  const dataCW = buildDataCodewords(payload, spec);
  const finalCW = interleaveCodewords(dataCW, spec);

  const base = createMatrix(size);
  const isFunction = createMatrix(size);
  drawFunctionPatterns(base, isFunction, spec);
  placeCodewords(base, isFunction, finalCW);

  let bestMask = 0;
  let bestScore = Number.POSITIVE_INFINITY;
  let bestModules = base;

  for (let mask = 0; mask < 8; mask++) {
    const candidate = applyMask(base, isFunction, mask);
    const penalty = computePenalty(candidate);
    if (penalty < bestScore) {
      bestScore = penalty;
      bestMask = mask;
      bestModules = candidate;
    }
  }

  return {
    size,
    version: spec.version,
    mask: bestMask,
    modules: bestModules,
  };
}

export function drawQRToCanvas(
  ctx: CanvasRenderingContext2D,
  text: string,
  x: number,
  y: number,
  pixelSize: number,
  opts: QRDrawOptions = {},
): void {
  const dark = opts.dark ?? "#111418";
  const light = opts.light ?? "#FFFFFF";
  const quiet = Math.max(0, Math.round(opts.quietModules ?? 4));
  const qr = encodeQR(text);
  const totalModules = qr.size + quiet * 2;

  const rx = Math.round(x);
  const ry = Math.round(y);
  const rSize = Math.max(1, Math.round(pixelSize));

  ctx.save();
  ctx.imageSmoothingEnabled = false;

  // Solid quiet-zone background
  ctx.fillStyle = light;
  ctx.fillRect(rx, ry, rSize, rSize);

  ctx.fillStyle = dark;
  const modulePx = Math.floor(rSize / totalModules);
  if (modulePx >= 1) {
    const usedPx = modulePx * totalModules;
    const pad = Math.floor((rSize - usedPx) / 2);
    const originX = rx + pad + quiet * modulePx;
    const originY = ry + pad + quiet * modulePx;
    for (let r = 0; r < qr.size; r++) {
      const row = qr.modules[r];
      let c = 0;
      while (c < qr.size) {
        if (!row[c]) {
          c++;
          continue;
        }
        const start = c;
        while (c < qr.size && row[c]) c++;
        ctx.fillRect(
          originX + start * modulePx,
          originY + r * modulePx,
          (c - start) * modulePx,
          modulePx,
        );
      }
    }
  } else {
    // Sub-1px fallback for tiny thumbnails using snapped cell boundaries
    const scale = rSize / totalModules;
    for (let r = 0; r < qr.size; r++) {
      const y0 = ry + Math.round((r + quiet) * scale);
      const y1 = ry + Math.round((r + quiet + 1) * scale);
      const h = Math.max(1, y1 - y0);
      for (let c = 0; c < qr.size; c++) {
        if (!qr.modules[r][c]) continue;
        const x0 = rx + Math.round((c + quiet) * scale);
        const x1 = rx + Math.round((c + quiet + 1) * scale);
        ctx.fillRect(x0, y0, Math.max(1, x1 - x0), h);
      }
    }
  }

  ctx.restore();
}

function escapeXmlAttr(s: string): string {
  return s.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

export function renderQRSVG(
  text: string,
  size = 168,
  opts: QRDrawOptions = {},
): string {
  const dark = escapeXmlAttr(opts.dark ?? "#111418");
  const light = escapeXmlAttr(opts.light ?? "#FFFFFF");
  const quiet = Math.max(0, Math.round(opts.quietModules ?? 4));
  const qr = encodeQR(text);
  const viewSize = qr.size + quiet * 2;
  const px = Math.max(16, Math.round(size));

  const segments: string[] = [];
  for (let r = 0; r < qr.size; r++) {
    const row = qr.modules[r];
    let c = 0;
    while (c < qr.size) {
      if (!row[c]) {
        c++;
        continue;
      }
      const start = c;
      while (c < qr.size && row[c]) c++;
      const run = c - start;
      segments.push(`M${start + quiet} ${r + quiet}h${run}v1h-${run}z`);
    }
  }

  return [
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${viewSize} ${viewSize}" width="${px}" height="${px}" shape-rendering="crispEdges" role="img" aria-label="QR Code">`,
    `<rect width="${viewSize}" height="${viewSize}" fill="${light}"/>`,
    `<path d="${segments.join("")}" fill="${dark}"/>`,
    `</svg>`,
  ].join("");
}
