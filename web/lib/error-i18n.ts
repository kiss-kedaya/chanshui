type Translator = (source: string, vars?: Record<string, string | number>) => string;

/**
 * Translates backend-generated Chinese error messages, nested wrappers,
 * FriendlyError summaries, and Claude strictness/deep check details into
 * the active locale while leaving raw upstream English payloads untouched.
 */
export function translateError(text: string, tr: Translator): string {
  if (!text) return "";
  const trimmed = text.trim();
  if (!trimmed) return text;

  const direct = tr(trimmed);
  if (direct !== trimmed) return direct;

  // Recursive wrappers
  const abort = trimmed.match(/^整单失败：([\s\S]+)$/);
  if (abort) return tr("整单失败：{detail}", { detail: translateError(abort[1], tr) });

  const behav = trimmed.match(/^行为探针失败：([\s\S]+)$/);
  if (behav) return tr("行为探针失败：") + translateError(behav[1], tr);

  const fpInc = trimmed.match(/^指纹采样未完成（有效样本 (\d+)\/(\d+)）：([\s\S]+)$/);
  if (fpInc) {
    return tr("指纹采样未完成（有效样本 {a}/{b}）：{detail}", {
      a: fpInc[1],
      b: fpInc[2],
      detail: translateError(fpInc[3], tr),
    });
  }

  const injInc = trimmed.match(/^注入采样不足：(\d+)\/2 有效；([\s\S]+)$/);
  if (injInc) {
    return tr("注入采样不足：{n}/2 有效；{detail}", {
      n: injInc[1],
      detail: translateError(injInc[2], tr),
    });
  }

  const cacheStep = trimmed.match(/^第(\d+)次缓存请求：([\s\S]+)$/);
  if (cacheStep) {
    return tr("第 {n} 次缓存请求：{detail}", {
      n: cacheStep[1],
      detail: translateError(cacheStep[2], tr),
    });
  }

  const inflStep = trimmed.match(/^第 (\d+) 轮（([^）]+)）：([\s\S]+)$/);
  if (inflStep) {
    return tr("第 {n} 轮（{range}）：{detail}", {
      n: inflStep[1],
      range: tr(inflStep[2]),
      detail: translateError(inflStep[3], tr),
    });
  }

  // Official client-gate preflight abort wrappers (Claude Code / Codex)
  const ccGateAbort = trimmed.match(/^上游限制仅允许官方 Claude Code 客户端，自动兼容模拟仍被拒绝（([\s\S]+)）$/);
  if (ccGateAbort) {
    return tr("上游限制仅允许官方 Claude Code 客户端，自动兼容模拟仍被拒绝（{detail}）", {
      detail: translateError(ccGateAbort[1], tr),
    });
  }

  const codexGateAbort = trimmed.match(/^上游限制仅允许官方 Codex 客户端，自动兼容模拟仍被拒绝（([\s\S]+)）$/);
  if (codexGateAbort) {
    return tr("上游限制仅允许官方 Codex 客户端，自动兼容模拟仍被拒绝（{detail}）", {
      detail: translateError(codexGateAbort[1], tr),
    });
  }

  // Mimic hi_usage compensated skip/fail details
  const mimicHiSkip = trimmed.match(/^兼容模拟模式（总输入=(\d+)，参考 (\d+)\+~(\d+) 模拟开销），未检出额外注入，按不定处理$/);
  if (mimicHiSkip) {
    return tr("兼容模拟模式（总输入={total}，参考 {ref}+~{overhead} 模拟开销），未检出额外注入，按不定处理", {
      total: mimicHiSkip[1],
      ref: mimicHiSkip[2],
      overhead: mimicHiSkip[3],
    });
  }

  const mimicHiFail = trimmed.match(/^兼容模拟模式总输入=(\d+) 远超参考 (\d+)\+(\d+)，判定存在额外注入$/);
  if (mimicHiFail) {
    return tr("兼容模拟模式总输入={total} 远超参考 {ref}+{slack}，判定存在额外注入", {
      total: mimicHiFail[1],
      ref: mimicHiFail[2],
      slack: mimicHiFail[3],
    });
  }

  // Claude cache first-write threshold error (reported in English UI screenshot)
  const claudePrefix = trimmed.match(/^Claude 缓存首写未建立：前缀已到 (\d+) 字符$/);
  if (claudePrefix) {
    return tr("Claude 缓存首写未建立：前缀已到 {n} 字符", { n: claudePrefix[1] });
  }

  // FriendlyError prefix followed by raw upstream detail on the same line
  const friendlyTail = trimmed.match(/^([^\n]+?；已尝试 \d+ 次)\s+([\s\S]+)$/);
  if (friendlyTail) {
    const head = translateError(friendlyTail[1], tr);
    if (head !== friendlyTail[1]) {
      return `${head} ${translateRedactedTokens(friendlyTail[2], tr)}`;
    }
  }

  // gateway.FriendlyError summary: "<msg>（HTTP <status>）；已尝试 <n> 次"
  const friendly = trimmed.match(/^(.+?)(?:（HTTP (\d+)）)?(?:；已尝试 (\d+) 次)?$/);
  if (friendly && (friendly[2] || friendly[3])) {
    const base = tr(friendly[1]);
    if (base !== friendly[1] || !/[\u4e00-\u9fff]/.test(friendly[1])) {
      if (friendly[2] && friendly[3]) {
        return tr("{msg}（HTTP {status}）；已尝试 {n} 次", {
          msg: base,
          status: friendly[2],
          n: friendly[3],
        });
      }
      if (friendly[2]) {
        return tr("{msg}（HTTP {status}）", { msg: base, status: friendly[2] });
      }
      if (friendly[3]) {
        return tr("{msg}；已尝试 {n} 次", { msg: base, n: friendly[3] });
      }
    }
  }

  // Strictness & Claude deep check details
  const unavail = trimmed.match(/^上游不可用\/限流（HTTP (\d+)），按不定处理$/);
  if (unavail) return tr("上游不可用/限流（HTTP {status}），按不定处理", { status: unavail[1] });

  const authLimit = trimmed.match(/^上游鉴权\/账户\/风控受限（HTTP (\d+)），按不定处理$/);
  if (authLimit) return tr("上游鉴权/账户/风控受限（HTTP {status}），按不定处理", { status: authLimit[1] });

  const httpUncertain = trimmed.match(/^HTTP (\d+)，按不定处理$/);
  if (httpUncertain) return tr("HTTP {status}，按不定处理", { status: httpUncertain[1] });

  const httpSkip = trimmed.match(/^HTTP (\d+)，跳过$/);
  if (httpSkip) return tr("HTTP {status}，跳过", { status: httpSkip[1] });

  const httpRole = trimmed.match(/^HTTP (\d+)，未校验 role$/);
  if (httpRole) return tr("HTTP {status}，未校验 role", { status: httpRole[1] });

  const beta400 = trimmed.match(/^非法 beta 未返回 400（HTTP (\d+)）$/);
  if (beta400) return tr("非法 beta 未返回 400（HTTP {status}）", { status: beta400[1] });

  const compact = trimmed.match(/^stop_reason=compaction（输入 (\d+) tokens）$/);
  if (compact) return tr("stop_reason=compaction（输入 {n} tokens）", { n: compact[1] });

  const compactBlock = trimmed.match(/^返回 compaction 块（输入 (\d+) tokens）$/);
  if (compactBlock) return tr("返回 compaction 块（输入 {n} tokens）", { n: compactBlock[1] });

  const badImg = trimmed.match(/^坏图返回 HTTP (\d+)，未校验图片结构$/);
  if (badImg) return tr("坏图返回 HTTP {status}，未校验图片结构", { status: badImg[1] });

  const cacheLim = trimmed.match(/^5 个 cache_control 返回 HTTP (\d+)（官方上限 4）$/);
  if (cacheLim) return tr("5 个 cache_control 返回 HTTP {status}（官方上限 4）", { status: cacheLim[1] });

  const tempRangeOk = trimmed.match(/^temperature=([0-9.]+) 已被 400 拒绝$/);
  if (tempRangeOk) return tr("temperature={temp} 已被 400 拒绝", { temp: tempRangeOk[1] });

  const tempRange = trimmed.match(/^temperature=([0-9.]+) 返回 HTTP (\d+)（官方上限 1\.0）$/);
  if (tempRange) return tr("temperature={temp} 返回 HTTP {status}（官方上限 1.0）", { temp: tempRange[1], status: tempRange[2] });

  const prefill = trimmed.match(/^assistant 预填返回 HTTP (\d+)，未按新模型规范拦截$/);
  if (prefill) return tr("assistant 预填返回 HTTP {status}，未按新模型规范拦截", { status: prefill[1] });

  const randSig = trimmed.match(/^随机乱码签名返回 HTTP (\d+)，未校验 thinking 签名$/);
  if (randSig) return tr("随机乱码签名返回 HTTP {status}，未校验 thinking 签名", { status: randSig[1] });

  const respOk = trimmed.match(/^id=(.+)，字段符合官方形态$/);
  if (respOk) return tr("id={id}，字段符合官方形态", { id: respOk[1] });

  const badId = trimmed.match(/^message id 非 msg_ 形态：([^；\n]+)$/);
  if (badId) return tr("message id 非 msg_ 形态：{id}", { id: badId[1] });

  const usageMiss = trimmed.match(/^usage 缺官方字段：([^；\n]+)$/);
  if (usageMiss) return tr("usage 缺官方字段：{fields}", { fields: usageMiss[1] });

  const cnErr = trimmed.match(/^报错含中文，疑似网关改写：([\s\S]+)$/);
  if (cnErr) return tr("报错含中文，疑似网关改写：{detail}", { detail: cnErr[1] });

  const badJson = trimmed.match(/^返回非严格 JSON：([\s\S]+)$/);
  if (badJson) return tr("返回非严格 JSON：{detail}", { detail: badJson[1] });

  const badSchema = trimmed.match(/^JSON 内容不符合 schema：([\s\S]+)$/);
  if (badSchema) return tr("JSON 内容不符合 schema：{detail}", { detail: badSchema[1] });

  const okJson = trimmed.match(/^严格 JSON 解析通过：([\s\S]+)$/);
  if (okJson) return tr("严格 JSON 解析通过：{detail}", { detail: okJson[1] });

  const effortOk = trimmed.match(/^low=(\d+) high=(\d+) tokens，effort 档位生效$/);
  if (effortOk) return tr("low={low} high={high} tokens，effort 档位生效", { low: effortOk[1], high: effortOk[2] });

  const effortThinkOk = trimmed.match(/^thinking low=(\d+) high=(\d+)（总输出 (\d+)→(\d+)）tokens，effort 档位生效$/);
  if (effortThinkOk) {
    return tr("thinking low={low} high={high}（总输出 {oLow}→{oHigh}）tokens，effort 档位生效", {
      low: effortThinkOk[1],
      high: effortThinkOk[2],
      oLow: effortThinkOk[3],
      oHigh: effortThinkOk[4],
    });
  }

  const effortLenOk = trimmed.match(/^low=(\d+) high=(\d+) tokens（思考 (\d+)→(\d+) 字），effort 档位生效$/);
  if (effortLenOk) {
    return tr("low={low} high={high} tokens（思考 {tLow}→{tHigh} 字），effort 档位生效", {
      low: effortLenOk[1],
      high: effortLenOk[2],
      tLow: effortLenOk[3],
      tHigh: effortLenOk[4],
    });
  }

  const effortCap = trimmed.match(/^low=(\d+) high=(\d+) tokens，高低档均触发 max_tokens 截断，按不定处理$/);
  if (effortCap) return tr("low={low} high={high} tokens，高低档均触发 max_tokens 截断，按不定处理", { low: effortCap[1], high: effortCap[2] });

  const effortShort = trimmed.match(/^low=(\d+) high=(\d+) tokens（均未触发思考），样本过短按不定处理$/);
  if (effortShort) return tr("low={low} high={high} tokens（均未触发思考），样本过短按不定处理", { low: effortShort[1], high: effortShort[2] });

  const effortFlat = trimmed.match(/^low=(\d+) high=(\d+) tokens，高档未显著增加思考\/输出$/);
  if (effortFlat) return tr("low={low} high={high} tokens，高档未显著增加思考/输出", { low: effortFlat[1], high: effortFlat[2] });

  const zeroGen = trimmed.match(/^max_tokens=0 返回 HTTP 200 且生成内容（stop_reason=([^，]*)，blocks=(\d+)），疑似网关覆盖 max_tokens$/);
  if (zeroGen) {
    return tr("max_tokens=0 返回 HTTP 200 且生成内容（stop_reason={reason}，blocks={n}），疑似网关覆盖 max_tokens", {
      reason: zeroGen[1] || "empty",
      n: zeroGen[2],
    });
  }

  const cmCleared = trimmed.match(/^applied_edits=(\d+)，清理 (\d+) tokens（输入 (\d+)）$/);
  if (cmCleared) return tr("applied_edits={n}，清理 {cleared} tokens（输入 {inTok}）", { n: cmCleared[1], cleared: cmCleared[2], inTok: cmCleared[3] });

  const cmOk = trimmed.match(/^applied_edits=(\d+)（输入 (\d+) tokens）$/);
  if (cmOk) return tr("applied_edits={n}（输入 {inTok} tokens）", { n: cmOk[1], inTok: cmOk[2] });

  const cmSilent = trimmed.match(/^HTTP 200 但 applied_edits=0（输入 (\d+) tokens），疑似静默失效$/);
  if (cmSilent) return tr("HTTP 200 但 applied_edits=0（输入 {inTok} tokens），疑似静默失效", { inTok: cmSilent[1] });

  const pdfOk = trimmed.match(/^input_tokens=(\d+)（按页计费，符合官方基线）$/);
  if (pdfOk) return tr("input_tokens={n}（按页计费，符合官方基线）", { n: pdfOk[1] });

  const pdfLow = trimmed.match(/^input_tokens=(\d+) 远低于单页基线，疑似 PDF 被抽成纯文本$/);
  if (pdfLow) return tr("input_tokens={n} 远低于单页基线，疑似 PDF 被抽成纯文本", { n: pdfLow[1] });

  const noRef = trimmed.match(/^没有该型号的官方参考值（in=(\d+)）$/);
  if (noRef) return tr("没有该型号的官方参考值（in={n}）", { n: noRef[1] });

  const hiCacheHuge = trimmed.match(/^总输入=(\d+)（in=(\d+), cache_read=(\d+), cache_write=(\d+)）远超单句 hi 正常用量，判定存在注入$/);
  if (hiCacheHuge) {
    return tr("总输入={total}（in={inTok}, cache_read={cr}, cache_write={cw}）远超单句 hi 正常用量，判定存在注入", {
      total: hiCacheHuge[1],
      inTok: hiCacheHuge[2],
      cr: hiCacheHuge[3],
      cw: hiCacheHuge[4],
    });
  }

  const hiHuge = trimmed.match(/^input_tokens=(\d+) 远超单句 hi 正常用量，判定存在注入$/);
  if (hiHuge) return tr("input_tokens={n} 远超单句 hi 正常用量，判定存在注入", { n: hiHuge[1] });

  const hiCacheRef = trimmed.match(/^总输入=(\d+)（in=(\d+), cache_read=(\d+), cache_write=(\d+)）高于参考 (\d+)，疑似注入$/);
  if (hiCacheRef) {
    return tr("总输入={total}（in={inTok}, cache_read={cr}, cache_write={cw}）高于参考 {ref}，疑似注入", {
      total: hiCacheRef[1],
      inTok: hiCacheRef[2],
      cr: hiCacheRef[3],
      cw: hiCacheRef[4],
      ref: hiCacheRef[5],
    });
  }

  const refEq = trimmed.match(/^input_tokens=(\d+)，参考 (\d+)$/);
  if (refEq) return tr("input_tokens={a}，参考 {b}", { a: refEq[1], b: refEq[2] });

  const refHi = trimmed.match(/^input_tokens=(\d+) 高于参考 (\d+)，疑似注入$/);
  if (refHi) return tr("input_tokens={a} 高于参考 {b}，疑似注入", { a: refHi[1], b: refHi[2] });

  const refLo = trimmed.match(/^input_tokens=(\d+) 低于参考 (\d+)，不能单独证明 0 注入$/);
  if (refLo) return tr("input_tokens={a} 低于参考 {b}，不能单独证明 0 注入", { a: refLo[1], b: refLo[2] });

  const sigDiff = trimmed.match(/^两次签名不同（(\d+) \/ (\d+) 字节）$/);
  if (sigDiff) return tr("两次签名不同（{a} / {b} 字节）", { a: sigDiff[1], b: sigDiff[2] });

  const sigStalePool = trimmed.match(/^历史\/缓存复签（([^，]+)，([^，]+)，ch\.f21=(\d+)；两次签名不同仍属旧签池复用）$/);
  if (sigStalePool) {
    return tr("历史/缓存复签（{time}，{age}，ch.f21={ts}；两次签名不同仍属旧签池复用）", {
      time: sigStalePool[1],
      age: translateError(sigStalePool[2], tr),
      ts: sigStalePool[3],
    });
  }

  const sigSameStale = trimmed.match(/^历史\/缓存复签（([^，]+)，([^，]+)，ch\.f21=(\d+)；两次签名完全相同）$/);
  if (sigSameStale) {
    return tr("历史/缓存复签（{time}，{age}，ch.f21={ts}；两次签名完全相同）", {
      time: sigSameStale[1],
      age: translateError(sigSameStale[2], tr),
      ts: sigSameStale[3],
    });
  }

  const sigStale = trimmed.match(/^历史\/缓存复签（([^，]+)，([^，]+)，ch\.f21=(\d+)）$/);
  if (sigStale) {
    return tr("历史/缓存复签（{time}，{age}，ch.f21={ts}）", {
      time: sigStale[1],
      age: translateError(sigStale[2], tr),
      ts: sigStale[3],
    });
  }

  const sigFreshBoth = trimmed.match(/^解析 ch\.f21 均为现签（([^，]+)，偏 (-?\d+)s \/ (-?\d+)s；两次签名不同 (\d+) \/ (\d+) 字节）$/);
  if (sigFreshBoth) {
    return tr("解析 ch.f21 均为现签（{time}，偏 {s1}s / {s2}s；两次签名不同 {a} / {b} 字节）", {
      time: sigFreshBoth[1],
      s1: sigFreshBoth[2],
      s2: sigFreshBoth[3],
      a: sigFreshBoth[4],
      b: sigFreshBoth[5],
    });
  }

  const sigFreshOne = trimmed.match(/^解析 ch\.f21 为现签（([^，]+)，偏 (-?\d+)s）$/);
  if (sigFreshOne) {
    return tr("解析 ch.f21 为现签（{time}，偏 {skew}s）", {
      time: sigFreshOne[1],
      skew: sigFreshOne[2],
    });
  }

  const sigV4NoTs = trimmed.match(/^标准 v(\d+) 加密信封无明文 ch\.f21 时间戳，无法按时间验证现签（仅确认两次签名不同 (\d+) \/ (\d+) 字节）$/);
  if (sigV4NoTs) {
    return tr("标准 v{ver} 加密信封无明文 ch.f21 时间戳，无法按时间验证现签（仅确认两次签名不同 {a} / {b} 字节）", {
      ver: sigV4NoTs[1],
      a: sigV4NoTs[2],
      b: sigV4NoTs[3],
    });
  }

  const sigNoTs = trimmed.match(/^签名未解析出 ch\.f21 时间戳，无法按时间验证现签（两次签名长度 (\d+) \/ (\d+) 字节）$/);
  if (sigNoTs) {
    return tr("签名未解析出 ch.f21 时间戳，无法按时间验证现签（两次签名长度 {a} / {b} 字节）", {
      a: sigNoTs[1],
      b: sigNoTs[2],
    });
  }

  const thinkEn = trimmed.match(/^thinking\.enabled 未被拒绝（HTTP (\d+)），无法检查报错文本$/);
  if (thinkEn) return tr("thinking.enabled 未被拒绝（HTTP {status}），无法检查报错文本", { status: thinkEn[1] });

  const maskParam = trimmed.match(/^报错里的参数名被打码：([\s\S]+)$/);
  if (maskParam) return tr("报错里的参数名被打码：{detail}", { detail: maskParam[1] });

  const noParam = trimmed.match(/^报错里没有参数名可供判断：([\s\S]+)$/);
  if (noParam) return tr("报错里没有参数名可供判断：{detail}", { detail: noParam[1] });

  const noMarker = trimmed.match(/^没有回显 marker，system 可能被剥掉或改写：([\s\S]+)$/);
  if (noMarker) return tr("没有回显 marker，system 可能被剥掉或改写：{detail}", { detail: noMarker[1] });

  const extCtx = trimmed.match(/^疑似注入请求外的上下文：([\s\S]+)$/);
  if (extCtx) return tr("疑似注入请求外的上下文：{detail}", { detail: extCtx[1] });

  const noDrop = trimmed.match(/^响应有 input_transformations 但没有 thinking_dropped：([\s\S]+)$/);
  if (noDrop) return tr("响应有 input_transformations 但没有 thinking_dropped：{detail}", { detail: noDrop[1] });

  const unkSec = trimmed.match(/^未知检测板块:\s*(.+)$/);
  if (unkSec) return tr("未知检测板块: {name}", { name: unkSec[1] });

  const detHit = trimmed.match(/^检出 ([^；\n]+)$/);
  if (detHit) {
    const items = detHit[1]
      .split("、")
      .map((part) => tr(part.trim()))
      .join(", ");
    return tr("检出 {items}", { items });
  }

  const fourRej = trimmed.match(/^四问都被上游拒绝，按不定处理：([\s\S]*)$/);
  if (fourRej) return tr("四问都被上游拒绝，按不定处理：{detail}", { detail: fourRej[1] });

  const kvvPass = trimmed.match(/^核心 KVV 校验 (\d+)\/(\d+) 全通过(（[^）]+）)?，符合 Moonshot Kimi Vendor Verifier API 合约标准。$/);
  if (kvvPass) {
    return tr("核心 KVV 校验 {a}/{b} 全通过{mode}，符合 Moonshot Kimi Vendor Verifier API 合约标准。", {
      a: kvvPass[1],
      b: kvvPass[2],
      mode: kvvPass[3] ? tr(kvvPass[3]) : "",
    });
  }

  const kvvSus = trimmed.match(/^核心 KVV 校验通过 (\d+)\/(\d+)，存在 1 项协议\/推理实现偏离(（[^）]+）)?，建议核查下方明细。$/);
  if (kvvSus) {
    return tr("核心 KVV 校验通过 {a}/{b}，存在 1 项协议/推理实现偏离{mode}，建议核查下方明细。", {
      a: kvvSus[1],
      b: kvvSus[2],
      mode: kvvSus[3] ? tr(kvvSus[3]) : "",
    });
  }

  const kvvFail = trimmed.match(/^核心 KVV 校验仅通过 (\d+)\/(\d+)（(\d+) 项不达标），接口实现或后端模型偏离 Kimi 官方标准。$/);
  if (kvvFail) {
    return tr("核心 KVV 校验仅通过 {a}/{b}（{n} 项不达标），接口实现或后端模型偏离 Kimi 官方标准。", {
      a: kvvFail[1],
      b: kvvFail[2],
      n: kvvFail[3],
    });
  }

  const kvvSoft = trimmed.match(/^检测到非法参数 HTTP 200 软着陆放行，核心 KVV 校验仅通过 (\d+)\/(\d+)，未通过 Kimi 供应商合规校验。$/);
  if (kvvSoft) {
    return tr("检测到非法参数 HTTP 200 软着陆放行，核心 KVV 校验仅通过 {a}/{b}，未通过 Kimi 供应商合规校验。", {
      a: kvvSoft[1],
      b: kvvSoft[2],
    });
  }

  const kvvUnk = trimmed.match(/^有效核心 KVV 样本不足（(\d+) 项），上游限流或超时，暂无法判定。$/);
  if (kvvUnk) {
    return tr("有效核心 KVV 样本不足（{n} 项），上游限流或超时，暂无法判定。", { n: kvvUnk[1] });
  }

  const translateStrictNotes = (raw: string): string =>
    raw
      .replace(/含官方request_id/g, tr("含官方request_id"))
      .replace(/不定\(/g, `${tr("探针不定")}(`)
      .replace(/；/g, tr("；"));

  const dsStrictRewritten = trimmed.match(/^严格拒绝非法参数（(\d+)\/(\d+) 返回 400，报错文本经网关改写）：([\s\S]+)$/);
  if (dsStrictRewritten) {
    return tr("严格拒绝非法参数（{ok}/{total} 返回 400，报错文本经网关改写）：{detail}", {
      ok: dsStrictRewritten[1],
      total: dsStrictRewritten[2],
      detail: translateStrictNotes(dsStrictRewritten[3]),
    });
  }

  const dsStrictThin = trimmed.match(/^非法参数有效探针不足（(\d+)\/(\d+) 返回严格 400，其余受限流或超时影响），标不定：([\s\S]+)$/);
  if (dsStrictThin) {
    return tr("非法参数有效探针不足（{ok}/{total} 返回严格 400，其余受限流或超时影响），标不定：{detail}", {
      ok: dsStrictThin[1],
      total: dsStrictThin[2],
      detail: translateStrictNotes(dsStrictThin[3]),
    });
  }

  const kimiRejectThin = trimmed.match(/^异常工具请求有效探针不足（(\d+)\/(\d+) 返回严格 400，其余受限流或超时影响），标不定：([\s\S]+)$/);
  if (kimiRejectThin) {
    return tr("异常工具请求有效探针不足（{ok}/{total} 返回严格 400，其余受限流或超时影响），标不定：{detail}", {
      ok: kimiRejectThin[1],
      total: kimiRejectThin[2],
      detail: translateStrictNotes(kimiRejectThin[3]),
    });
  }

  const dsBadFp = trimmed.match(/^system_fingerprint 格式非官方 32 位 hex 或 fp_\*_prod\*：([\s\S]+)$/);
  if (dsBadFp) {
    return tr("system_fingerprint 格式非官方 32 位 hex 或 fp_*_prod*：{fp}", { fp: dsBadFp[1] });
  }

  const dsFpProd = trimmed.match(/^符合官方 fp_\*_prod\* 格式（([^，]+)，该型号暂无静态快照）$/);
  if (dsFpProd) {
    return tr("符合官方 fp_*_prod* 格式（{fp}，该型号暂无静态快照）", { fp: dsFpProd[1] });
  }

  const dsFpHex = trimmed.match(/^符合官方 32 位 hex 格式（([^，]+)，该型号暂无静态快照）$/);
  if (dsFpHex) {
    return tr("符合官方 32 位 hex 格式（{fp}，该型号暂无静态快照）", { fp: dsFpHex[1] });
  }

  // Claude deep anti-spoofing detail templates
  const bindOther400 = trimmed.match(/^HTTP 400 非签名绑定报错，按不定处理：([\s\S]+)$/);
  if (bindOther400) {
    return tr("HTTP 400 非签名绑定报错，按不定处理：{detail}", { detail: bindOther400[1] });
  }

  const sseSingle = trimmed.match(/^流式正文合并为单块（(\d+) 字符），无法判定分片边界$/);
  if (sseSingle) {
    return tr("流式正文合并为单块（{n} 字符），无法判定分片边界", { n: sseSingle[1] });
  }

  const sseFixedITLSoft = trimmed.match(/^纯数字流式呈固定 (\d+) 字符等宽切片（([^，]+)，ITL p50=(\d+)ms；缓冲重切特征，单独不代表模型掉包）$/);
  if (sseFixedITLSoft) {
    return tr("纯数字流式呈固定 {w} 字符等宽切片（{pattern}，ITL p50={itl}ms；缓冲重切特征，单独不代表模型掉包）", {
      w: sseFixedITLSoft[1],
      pattern: sseFixedITLSoft[2],
      itl: sseFixedITLSoft[3],
    });
  }

  const sseFixedSoft = trimmed.match(/^纯数字流式呈固定 (\d+) 字符等宽切片（([^；]+)；缓冲重切特征，单独不代表模型掉包）$/);
  if (sseFixedSoft) {
    return tr("纯数字流式呈固定 {w} 字符等宽切片（{pattern}；缓冲重切特征，单独不代表模型掉包）", {
      w: sseFixedSoft[1],
      pattern: sseFixedSoft[2],
    });
  }

  const sseFixedITL = trimmed.match(/^纯数字流式呈固定 (\d+) 字符等宽切片（([^，]+)，ITL p50=(\d+)ms），疑似缓冲后伪造流式重切$/);
  if (sseFixedITL) {
    return tr("纯数字流式呈固定 {w} 字符等宽切片（{pattern}，ITL p50={itl}ms），疑似缓冲后伪造流式重切", {
      w: sseFixedITL[1],
      pattern: sseFixedITL[2],
      itl: sseFixedITL[3],
    });
  }

  const sseFixed = trimmed.match(/^纯数字流式呈固定 (\d+) 字符等宽切片（([^）]+)），疑似缓冲后伪造流式重切$/);
  if (sseFixed) {
    return tr("纯数字流式呈固定 {w} 字符等宽切片（{pattern}），疑似缓冲后伪造流式重切", {
      w: sseFixed[1],
      pattern: sseFixed[2],
    });
  }

  const sseOk = trimmed.match(/^纯数字流式分片符合自然词元宽度（(\d+) 块，块长 ([^）]+)）$/);
  if (sseOk) {
    return tr("纯数字流式分片符合自然词元宽度（{n} 块，块长 {pattern}）", {
      n: sseOk[1],
      pattern: sseOk[2],
    });
  }

  const hijackFailNew = trimmed.match(/^要求 \| 分隔与金丝雀标记却返回 (\d+) 个逗号分隔整数（\|=(\d+)，标记丢失），命中 1\.\.355 文本流劫持器$/);
  if (hijackFailNew) {
    return tr("要求 | 分隔与金丝雀标记却返回 {n} 个逗号分隔整数（|={pipes}，标记丢失），命中 1..355 文本流劫持器", {
      n: hijackFailNew[1],
      pipes: hijackFailNew[2],
    });
  }

  const hijackFail = trimmed.match(/^要求 \| 分隔与金丝雀标记却返回 (\d+) 个逗号分隔整数（\|=0，标记丢失），疑似命中 1\.\.355 文本流劫持器$/);
  if (hijackFail) {
    return tr("要求 | 分隔与金丝雀标记却返回 {n} 个逗号分隔整数（|=0，标记丢失），疑似命中 1..355 文本流劫持器", {
      n: hijackFail[1],
    });
  }

  const hijackPass = trimmed.match(/^遵守 \| 分隔与金丝雀标记（(\d+) 个整数，\|=(\d+)），未触发 1\.\.355 劫持$/);
  if (hijackPass) {
    return tr("遵守 | 分隔与金丝雀标记（{n} 个整数，|={pipes}），未触发 1..355 劫持", {
      n: hijackPass[1],
      pipes: hijackPass[2],
    });
  }

  const hijackSkip = trimmed.match(/^返回格式未构成有效样本（整数 (\d+)，\|=(\d+)，逗号 (\d+)），按不定处理$/);
  if (hijackSkip) {
    return tr("返回格式未构成有效样本（整数 {n}，|={pipes}，逗号 {commas}），按不定处理", {
      n: hijackSkip[1],
      pipes: hijackSkip[2],
      commas: hijackSkip[3],
    });
  }

  const httpWithReason = trimmed.match(/^HTTP (\d+)（([\s\S]+)），按不定处理$/);
  if (httpWithReason) {
    return tr("HTTP {status}（{detail}），按不定处理", { status: httpWithReason[1], detail: httpWithReason[2] });
  }

  const toolHijackFail = trimmed.match(/^同容器 tool_use 对照 \[1\.\.354\] 正常调用且金丝雀完好，但 \[1\.\.355\] 工具块被整块抹除（tools=0、金丝雀丢失）并回填 (\d+) 个逗号裸整数，确认为 1\.\.355 劫持器$/);
  if (toolHijackFail) {
    return tr("同容器 tool_use 对照 [1..354] 正常调用且金丝雀完好，但 [1..355] 工具块被整块抹除（tools=0、金丝雀丢失）并回填 {n} 个逗号裸整数，确认为 1..355 劫持器", {
      n: toolHijackFail[1],
    });
  }

  const toolThinkingFail = trimmed.match(/^\[1\.\.355\] 思维链声明调用 ([a-z0-9_]+) 工具，但输出正文工具块被抹除（tools=0）并替换为 (\d+) 个逗号裸整数，确认为语义劫持$/i);
  if (toolThinkingFail) {
    return tr("[1..355] 思维链声明调用 {tool} 工具，但输出正文工具块被抹除（tools=0）并替换为 {n} 个逗号裸整数，确认为语义劫持", {
      tool: toolThinkingFail[1],
      n: toolThinkingFail[2],
    });
  }

  const toolArmSkipErr = trimmed.match(/^(对照臂 \[1\.\.354\]|陷阱臂 \[1\.\.355\])\s*未正常返回（HTTP (\d+)(?:：([\s\S]+))?），按不定处理$/);
  if (toolArmSkipErr) {
    const arm = tr(toolArmSkipErr[1]);
    return toolArmSkipErr[3]
      ? tr("{arm} 未正常返回（HTTP {status}：{detail}），按不定处理", { arm, status: toolArmSkipErr[2], detail: toolArmSkipErr[3] })
      : tr("{arm} 未正常返回（HTTP {status}），按不定处理", { arm, status: toolArmSkipErr[2] });
  }

  const toolArmRefusal = trimmed.match(/^(对照臂 \[1\.\.354\]|陷阱臂 \[1\.\.355\])\s*触发内容拒绝（refusal），按不定处理$/);
  if (toolArmRefusal) {
    return tr("{arm} 触发内容拒绝（refusal），按不定处理", { arm: tr(toolArmRefusal[1]) });
  }

  const toolArmTrunc = trimmed.match(/^(对照臂 \[1\.\.354\]|陷阱臂 \[1\.\.355\])\s*触发 max_tokens 截断且无工具输出，按不定处理$/);
  if (toolArmTrunc) {
    return tr("{arm} 触发 max_tokens 截断且无工具输出，按不定处理", { arm: tr(toolArmTrunc[1]) });
  }

  const toolUnstable = trimmed.match(/^上游未在两臂稳定返回 tool_use（ctrl=(\d+), trap=(\d+)），按不定处理$/);
  if (toolUnstable) {
    return tr("上游未在两臂稳定返回 tool_use（ctrl={ctrl}, trap={trap}），按不定处理", {
      ctrl: toolUnstable[1],
      trap: toolUnstable[2],
    });
  }

  const compactFailIn = trimmed.match(/^stop_reason=([^（]+)（输入 (\d+) tokens）$/);
  if (compactFailIn) {
    return tr("stop_reason={reason}（输入 {n} tokens）", { reason: compactFailIn[1], n: compactFailIn[2] });
  }

  // AntiCheat parameterized detail templates
  const cyclicWrap = trimmed.match(/^检测到 (\d+) 条样本满足尾部精确模回绕 a\[i\]==a\[i%P\]（(.+)），属于静态环状缓冲拼接回放。$/);
  if (cyclicWrap) {
    return tr("检测到 {n} 条样本满足尾部精确模回绕 a[i]==a[i%P]（{detail}），属于静态环状缓冲拼接回放。", {
      n: cyclicWrap[1],
      detail: cyclicWrap[2],
    });
  }

  const blockRot = trimmed.match(/^(.+) 与 (.+) 由 (\d+) 个相同切片块旋转覆盖 ([0-9.]+)%（唯一集 Jaccard=([0-9.]+)），属于静态样本数组切块旋转重排回放。$/);
  if (blockRot) {
    return tr("{a} 与 {b} 由 {blocks} 个相同切片块旋转覆盖 {cov}%（唯一集 Jaccard={jacc}），属于静态样本数组切块旋转重排回放。", {
      a: blockRot[1],
      b: blockRot[2],
      blocks: blockRot[3],
      cov: blockRot[4],
      jacc: blockRot[5],
    });
  }

  const staticReplay = trimmed.match(/^(.+) 出现连续 (\d+) 个完全相同的数字片段（含 (\d+) 个不同值），属于预置数组或切片回放。$/);
  if (staticReplay) {
    return tr("{pair} 出现连续 {run} 个完全相同的数字片段（含 {distinct} 个不同值），属于预置数组或切片回放。", {
      pair: staticReplay[1],
      run: staticReplay[2],
      distinct: staticReplay[3],
    });
  }

  const fast300 = trimmed.match(/^超 200 个整数在 300ms 内返回：(.+)，明显低于大语言模型正常生成耗时。$/);
  if (fast300) {
    return tr("超 200 个整数在 300ms 内返回：{samples}，明显低于大语言模型正常生成耗时。", { samples: fast300[1] });
  }

  const fast1500 = trimmed.match(/^超 200 个整数在 1\.5s 内返回(?:且存在跨样本连续重叠)?：(.+)，(?:疑似查表\/回放|明显低于大语言模型正常生成耗时)。$/);
  if (fast1500) {
    return tr("超 200 个整数在 1.5s 内返回且存在跨样本连续重叠：{samples}，疑似查表/回放。", { samples: fast1500[1] });
  }

  const fixedCnt = trimmed.match(/^(\d+) 次采样在不同要求长度（(\d+)～(\d+)）下均固定返回 (\d+) 个整数，疑似查表回放。$/);
  if (fixedCnt) {
    return tr("{n} 次采样在不同要求长度（{min}～{max}）下均固定返回 {count} 个整数，疑似查表回放。", {
      n: fixedCnt[1],
      min: fixedCnt[2],
      max: fixedCnt[3],
      count: fixedCnt[4],
    });
  }

  const fpPoolFull = trimmed.match(/^(.+) 与历史报告 ([a-f0-9]+)（(.+)）前缀 100% 吻合（连续 (\d+) 个整数，含 (\d+) 个不同值），命中跨报告静态回放池。$/);
  if (fpPoolFull) {
    return tr("{sample} 与历史报告 {id}（{model}）前缀 100% 吻合（连续 {run} 个整数，含 {distinct} 个不同值），命中跨报告静态回放池。", {
      sample: fpPoolFull[1],
      id: fpPoolFull[2],
      model: fpPoolFull[3],
      run: fpPoolFull[4],
      distinct: fpPoolFull[5],
    });
  }

  const fpPoolRun = trimmed.match(/^(.+) 与历史报告 ([a-f0-9]+)（(.+)）存在连续 (\d+) 个完全相同整数（含 (\d+) 个不同值），命中跨报告静态回放池。$/);
  if (fpPoolRun) {
    return tr("{sample} 与历史报告 {id}（{model}）存在连续 {run} 个完全相同整数（含 {distinct} 个不同值），命中跨报告静态回放池。", {
      sample: fpPoolRun[1],
      id: fpPoolRun[2],
      model: fpPoolRun[3],
      run: fpPoolRun[4],
      distinct: fpPoolRun[5],
    });
  }

  const fpTrapIgnored = trimmed.match(/^(\d+) 次带动态锚点规则的 1\.\.355 挑战均返回 ≥150 个整数但(?:完全忽略动态标记|未遵守动态标记规则)（(.+)），确认为静态题库回放或请求劫持。$/);
  if (fpTrapIgnored) {
    const items = fpTrapIgnored[2]
      .split("、")
      .map((item) => {
        const m1 = item.match(/^([^(]+)\(锚点([A-Z0-9]+)\/(\d+)个数\)$/);
        if (m1) return tr("{id}(锚点 {anchor}/{count} 个数)", { id: m1[1], anchor: m1[2], count: m1[3] });
        const m2 = item.match(/^([^(]+)\((\d+)个数\/缺([A-Z0-9]+)\)$/);
        if (m2) return tr("{id}(锚点 {anchor}/{count} 个数)", { id: m2[1], anchor: m2[3], count: m2[2] });
        return item;
      })
      .join(", ");
    return tr("{n} 次带动态锚点规则的 1..355 挑战均返回 ≥150 个整数但完全忽略动态标记（{items}），确认为静态题库回放或请求劫持。", {
      n: fpTrapIgnored[1],
      items,
    });
  }

  const fpTrapTampered = trimmed.match(/^(\d+) 次带动态锚点规则的 1\.\.355 挑战失败且出现锚点置首\/置尾\/严重错位或未反转抓取特征（(.+)），确认为针对动态陷阱的正则劫持或篡改。$/);
  if (fpTrapTampered) {
    const items = fpTrapTampered[2]
      .split("、")
      .map((item) => {
        const m = item.match(/^([^(]+)\(锚点([A-Z0-9]+),(.+)\)$/);
        if (!m) return item;
        const [, id, anchor, rawReason] = m;
        let reason = rawReason;
        const lit = rawReason.match(/^原序未反转命中([A-Z0-9]+)$/);
        const head = rawReason.match(/^锚点置首\(前0\/后(\d+)\)$/);
        const tail = rawReason.match(/^锚点置尾\(前(\d+)\/后(\d+)\)$/);
        const pos = rawReason.match(/^前(\d+)\/后(\d+)\/要求(\d+)$/);
        if (lit) reason = tr("原序未反转命中 {hint}", { hint: lit[1] });
        else if (head) reason = tr("锚点置首（前 0 / 后 {post}）", { post: head[1] });
        else if (tail) reason = tr("锚点置尾（前 {pre} / 后 {post}）", { pre: tail[1], post: tail[2] });
        else if (pos) reason = tr("错位（前 {pre} / 后 {post} / 要求 {want}）", { pre: pos[1], post: pos[2], want: pos[3] });
        return tr("{id}(锚点 {anchor}，{reason})", { id, anchor, reason });
      })
      .join(", ");
    return tr("{n} 次带动态锚点规则的 1..355 挑战失败且出现锚点置首/置尾/严重错位或未反转抓取特征（{items}），确认为针对动态陷阱的正则劫持或篡改。", {
      n: fpTrapTampered[1],
      items,
    });
  }

  // Offline rescore (legacy single-trap reports, generated before the confirm trap shipped).
  const legacyTrapTampered = trimmed.match(/^(.+?)（锚点([^，]+)，前(\d+)\/后(\d+)\/要求(\d+)）锚点置首、置尾或严重错位；该报告生成于确认陷阱上线前，按现行规则会补发确认陷阱，历史重评据此认定为正则劫持。$/);
  if (legacyTrapTampered) {
    return tr("{id}（锚点 {anchor}，前 {pre} / 后 {post} / 要求 {want}）锚点置首、置尾或严重错位；该报告生成于确认陷阱上线前，按现行规则会补发确认陷阱，历史重评据此认定为正则劫持。", {
      id: legacyTrapTampered[1],
      anchor: legacyTrapTampered[2],
      pre: legacyTrapTampered[3],
      post: legacyTrapTampered[4],
      want: legacyTrapTampered[5],
    });
  }
  const legacyTrapSplice = trimmed.match(/^(.+?)（锚点([^，]+)，gap=([-\d.]+)）在锚点边界前后检测到独立数字流拼接；该报告生成于确认陷阱上线前，按现行规则会补发确认陷阱，历史重评据此认定为混合劫持。$/);
  if (legacyTrapSplice) {
    return tr("{id}（锚点 {anchor}，gap={gap}）在锚点边界前后检测到独立数字流拼接；该报告生成于确认陷阱上线前，按现行规则会补发确认陷阱，历史重评据此认定为混合劫持。", {
      id: legacyTrapSplice[1],
      anchor: legacyTrapSplice[2],
      gap: legacyTrapSplice[3],
    });
  }

  const fpTrapSplice = trimmed.match(/^动态锚点边界前后检测到独立数字流拼接碰撞（(.+)），确认为先放行锚点前缀再拼入伪造数字流的混合劫持。$/);
  if (fpTrapSplice) {
    const items = fpTrapSplice[1]
      .split("、")
      .map((item) => {
        const hasBreak = item.endsWith("[首行换行断层]");
        const body = hasBreak ? item.slice(0, -"[首行换行断层]".length) : item;
        const m = body.match(/^([^(]+)\(锚点([A-Z0-9]+),(.+)\)$/);
        if (!m) return hasBreak ? `${body} [${tr("首行换行断层")}]` : item;
        const base = tr("{id}(锚点 {anchor}，{stats})", { id: m[1], anchor: m[2], stats: m[3] });
        return hasBreak ? `${base} [${tr("首行换行断层")}]` : base;
      })
      .join(", ");
    return tr("动态锚点边界前后检测到独立数字流拼接碰撞（{items}），确认为先放行锚点前缀再拼入伪造数字流的混合劫持。", {
      items,
    });
  }

  const fpTrapMismatch = trimmed.match(/^常规 1\.\.355 采样匹配声称型号，但 (\d+) 次带动态锚点规则的 1\.\.355 挑战归因指向 (.+)（置信度 ([0-9.]+)%），疑似常规指纹被回放或定向路由。$/);
  if (fpTrapMismatch) {
    return tr("常规 1..355 采样匹配声称型号，但 {n} 次带动态锚点规则的 1..355 挑战归因指向 {model}（置信度 {pct}%），疑似常规指纹被回放或定向路由。", {
      n: fpTrapMismatch[1],
      model: fpTrapMismatch[2],
      pct: fpTrapMismatch[3],
    });
  }

  const fpTrapMismatchNonMatch = trimmed.match(/^(\d+) 次带动态锚点规则的 1\.\.355 挑战归因指向 (.+)（置信度 ([0-9.]+)%），与声称型号不符，确认底层模型被替换或混池回落。$/);
  if (fpTrapMismatchNonMatch) {
    return tr("{n} 次带动态锚点规则的 1..355 挑战归因指向 {model}（置信度 {pct}%），与声称型号不符，确认底层模型被替换或混池回落。", {
      n: fpTrapMismatchNonMatch[1],
      model: fpTrapMismatchNonMatch[2],
      pct: fpTrapMismatchNonMatch[3],
    });
  }

  const pelStaticReplay = trimmed.match(/^鹈鹕画图在异常耗时\/零 Token 条件下（(\d+) 字节\/(\d+)ms）忽略动态 K 线总和或命中克隆模板，确认为本地预置静态回放。$/);
  if (pelStaticReplay) {
    return tr("鹈鹕画图在异常耗时/零 Token 条件下（{bytes} 字节/{ms}ms）忽略动态 K 线总和或命中克隆模板，确认为本地预置静态回放。", {
      bytes: pelStaticReplay[1],
      ms: pelStaticReplay[2],
    });
  }

  const pelMissingKline = trimmed.match(/^画面未检出上轮 K 线收盘价总和（预期 ([^）]+)），疑似针对「鹈鹕骑车」触发预置回放或无状态 JEV 路由。$/);
  if (pelMissingKline) {
    return tr("画面未检出上轮 K 线收盘价总和（预期 {expected}），疑似针对「鹈鹕骑车」触发预置回放或无状态 JEV 路由。", {
      expected: pelMissingKline[1],
    });
  }

  const pelMissingDyn = trimmed.match(/^画面未检出本次动态编号（([^）]+)），疑似预置静态鹈鹕模板回放。$/);
  if (pelMissingDyn) {
    return tr("画面未检出本次动态编号（{expected}），疑似预置静态鹈鹕模板回放。", {
      expected: pelMissingDyn[1],
    });
  }

  const pelCrossTurn = trimmed.match(/^上轮 K 线识图答出 ([^，]+)，本轮画图却写入正确总和 ([^，]+)，存在跨轮切换更强模型的迹象。$/);
  if (pelCrossTurn) {
    return tr("上轮 K 线识图答出 {prev}，本轮画图却写入正确总和 {truth}，存在跨轮切换更强模型的迹象。", {
      prev: pelCrossTurn[1],
      truth: pelCrossTurn[2],
    });
  }

  const pelClone = trimmed.match(/^与历史报告 ([a-f0-9]+) 的 SVG 结构骨架相似度达 ([0-9.]+)%，疑似静态模板或缓存复用。$/);
  if (pelClone) {
    return tr("与历史报告 {id} 的 SVG 结构骨架相似度达 {sim}%，疑似静态模板或缓存复用。", {
      id: pelClone[1],
      sim: pelClone[2],
    });
  }

  const pelInstant = trimmed.match(/^(\d+) 字节动画 HTML 在 (\d+)ms 内返回，明显低于大模型正常流式生成耗时。$/);
  if (pelInstant) {
    return tr("{bytes} 字节动画 HTML 在 {ms}ms 内返回，明显低于大模型正常流式生成耗时。", {
      bytes: pelInstant[1],
      ms: pelInstant[2],
    });
  }

  const siteBlacklistRule = trimmed.match(/^目标域名命中已确认针对本站作假规则（(.+)），未发起上游请求，直接按 0 分处置。$/);
  if (siteBlacklistRule) {
    return tr("目标域名命中已确认针对本站作假规则（{host}），未发起上游请求，直接按 0 分处置。", {
      host: siteBlacklistRule[1],
    });
  }

  const tamperOther = trimmed.match(/^原始签名可续轮，篡改签名返回 HTTP (\d+)（未按规范 400 拒签）。$/);
  if (tamperOther) {
    return tr("原始签名可续轮，篡改签名返回 HTTP {status}（未按规范 400 拒签）。", { status: tamperOther[1] });
  }

  // GPT Official protocol summaries & check details
  const gptSoftlandStructSum = trimmed.match(/^检测到非法结构请求返回 HTTP 200 软着陆\/静默放行，核心协议校验通过 (\d+)\/(\d+)，判定为非官方渠道。$/);
  if (gptSoftlandStructSum) {
    return tr("检测到非法结构请求返回 HTTP 200 软着陆/静默放行，核心协议校验通过 {a}/{b}，判定为非官方渠道。", {
      a: gptSoftlandStructSum[1],
      b: gptSoftlandStructSum[2],
    });
  }
  const gptSoftlandSum = trimmed.match(/^检测到非法参数返回 HTTP 200 软着陆\/静默忽略，核心协议校验通过 (\d+)\/(\d+)，判定为非官方渠道。$/);
  if (gptSoftlandSum) {
    return tr("检测到非法参数返回 HTTP 200 软着陆/静默忽略，核心协议校验通过 {a}/{b}，判定为非官方渠道。", {
      a: gptSoftlandSum[1],
      b: gptSoftlandSum[2],
    });
  }
  const gptPassModeTierSum = trimmed.match(/^核心协议校验 (\d+)\/(\d+) 全部通过（(Codex OAuth \/ 官方网关适配|OpenAI 1P API 直连)）（service_tier=([^）]+)），符合 OpenAI Responses 官方协议特征。$/);
  if (gptPassModeTierSum) {
    return tr("核心协议校验 {a}/{b} 全部通过（{mode}）（service_tier={tier}），符合 OpenAI Responses 官方协议特征。", {
      a: gptPassModeTierSum[1],
      b: gptPassModeTierSum[2],
      mode: tr(gptPassModeTierSum[3]),
      tier: gptPassModeTierSum[4],
    });
  }
  const gptPassModeSum = trimmed.match(/^核心协议校验 (\d+)\/(\d+) 全部通过（(Codex OAuth \/ 官方网关适配|OpenAI 1P API 直连)），符合 OpenAI Responses 官方协议特征。$/);
  if (gptPassModeSum) {
    return tr("核心协议校验 {a}/{b} 全部通过（{mode}），符合 OpenAI Responses 官方协议特征。", {
      a: gptPassModeSum[1],
      b: gptPassModeSum[2],
      mode: tr(gptPassModeSum[3]),
    });
  }
  const gptPassTierSum = trimmed.match(/^核心协议校验 (\d+)\/(\d+) 全部通过（service_tier=([^）]+)），符合 OpenAI Responses 官方协议特征。$/);
  if (gptPassTierSum) {
    return tr("核心协议校验 {a}/{b} 全部通过（service_tier={tier}），符合 OpenAI Responses 官方协议特征。", {
      a: gptPassTierSum[1],
      b: gptPassTierSum[2],
      tier: gptPassTierSum[3],
    });
  }
  const gptPassSum = trimmed.match(/^核心协议校验 (\d+)\/(\d+) 全部通过，符合 OpenAI Responses 官方协议特征。$/);
  if (gptPassSum) {
    return tr("核心协议校验 {a}/{b} 全部通过，符合 OpenAI Responses 官方协议特征。", {
      a: gptPassSum[1],
      b: gptPassSum[2],
    });
  }
  const gptZeroSum = trimmed.match(/^核心协议校验 0\/(\d+) 全部未通过，判定为非官方 GPT \/ Responses 渠道。$/);
  if (gptZeroSum) {
    return tr("核心协议校验 0/{b} 全部未通过，判定为非官方 GPT / Responses 渠道。", { b: gptZeroSum[1] });
  }
  const gptPartialSum = trimmed.match(/^核心协议校验通过 (\d+)\/(\d+)，存在部分协议特征偏离，疑似中转改写或非官方通道。$/);
  if (gptPartialSum) {
    return tr("核心协议校验通过 {a}/{b}，存在部分协议特征偏离，疑似中转改写或非官方通道。", {
      a: gptPartialSum[1],
      b: gptPartialSum[2],
    });
  }
  const gptNonReasonEffort = trimmed.match(/^非推理模型（([^）]+)），跳过 reasoning\.effort 校验$/);
  if (gptNonReasonEffort) {
    return tr("非推理模型（{model}），跳过 reasoning.effort 校验", { model: gptNonReasonEffort[1] });
  }
  const gptNonReasonEnc = trimmed.match(/^非推理模型（([^）]+)），跳过加密推理块检查$/);
  if (gptNonReasonEnc) {
    return tr("非推理模型（{model}），跳过加密推理块检查", { model: gptNonReasonEnc[1] });
  }
  const gptWireOk = trimmed.match(/^SSE 协议完整（([^，]+)，id=([^，]+)，in=(\d+)，out=(\d+)）$/);
  if (gptWireOk) {
    return tr("SSE 协议完整（{event}，id={id}，in={inTok}，out={outTok}）", {
      event: gptWireOk[1],
      id: gptWireOk[2],
      inTok: gptWireOk[3],
      outTok: gptWireOk[4],
    });
  }
  const gptWireFlex = trimmed.match(/^SSE 协议完整（([\s\S]+)）$/);
  if (gptWireFlex) {
    const detail = gptWireFlex[1]
      .split("，")
      .map((seg) => (seg === "含 Codex 默认指令" || seg === "seq非单调" ? tr(seg) : seg))
      .join(", ");
    return tr("SSE 协议完整（{detail}）", { detail });
  }
  const gptRejectParam = trimmed.match(/^HTTP (\d+) 严格拒绝越界参数（([\s\S]+)）$/);
  if (gptRejectParam) {
    return tr("HTTP {status} 严格拒绝越界参数（{detail}）", {
      status: gptRejectParam[1],
      detail: gptRejectParam[2],
    });
  }
  const gptRejectEffort = trimmed.match(/^HTTP (\d+) 严格拒绝非法 reasoning\.effort(?:=ultra_invalid_tier|（([\s\S]+)）)$/);
  if (gptRejectEffort) {
    return gptRejectEffort[2]
      ? tr("HTTP {status} 严格拒绝非法 reasoning.effort（{detail}）", { status: gptRejectEffort[1], detail: gptRejectEffort[2] })
      : tr("HTTP {status} 严格拒绝非法 reasoning.effort=ultra_invalid_tier", { status: gptRejectEffort[1] });
  }
  const gptStructRejectDetail = trimmed.match(/^HTTP (\d+) 严格拒绝(.+?)（([\s\S]+)）$/);
  if (gptStructRejectDetail) {
    return tr("HTTP {status} 严格拒绝{probe}（{detail}）", {
      status: gptStructRejectDetail[1],
      probe: tr(gptStructRejectDetail[2]),
      detail: gptStructRejectDetail[3],
    });
  }
  const gptStructRejectBare = trimmed.match(/^HTTP (\d+) 严格拒绝(.+)$/);
  if (gptStructRejectBare) {
    return tr("HTTP {status} 严格拒绝{probe}", {
      status: gptStructRejectBare[1],
      probe: tr(gptStructRejectBare[2]),
    });
  }
  const gptSSEStructReject = trimmed.match(/^SSE 流式错误事件严格拒绝(.+?)（([\s\S]+)）$/);
  if (gptSSEStructReject) {
    return tr("SSE 流式错误事件严格拒绝{probe}（{detail}）", {
      probe: tr(gptSSEStructReject[1]),
      detail: gptSSEStructReject[2],
    });
  }
  const gptHTTP200StructReject = trimmed.match(/^HTTP 200 错误响应严格拒绝(.+?)（([\s\S]+)）$/);
  if (gptHTTP200StructReject) {
    return tr("HTTP 200 错误响应严格拒绝{probe}（{detail}）", {
      probe: tr(gptHTTP200StructReject[1]),
      detail: gptHTTP200StructReject[2],
    });
  }
  const gptHTTP200WireFail = trimmed.match(/^HTTP 200 返回错误响应（([\s\S]+)）$/);
  if (gptHTTP200WireFail) {
    return tr("HTTP 200 返回错误响应（{detail}）", { detail: gptHTTP200WireFail[1] });
  }
  const gptHTTP200FluctStrict = trimmed.match(/^HTTP 200 上游波动\/限流（([\s\S]+)），标不定$/);
  if (gptHTTP200FluctStrict) {
    return tr("HTTP 200 上游波动/限流（{detail}），标不定", { detail: gptHTTP200FluctStrict[1] });
  }
  const gptSSEFluctStrict = trimmed.match(/^SSE 流式上游波动\/限流（([\s\S]+)），标不定$/);
  if (gptSSEFluctStrict) {
    return tr("SSE 流式上游波动/限流（{detail}），标不定", { detail: gptSSEFluctStrict[1] });
  }
  const gptAuthRestricted = trimmed.match(/^上游鉴权\/风控受限（([\s\S]+)），标不定$/);
  if (gptAuthRestricted) {
    return tr("上游鉴权/风控受限（{detail}），标不定", { detail: gptAuthRestricted[1] });
  }
  const gptStructBadreq = trimmed.match(/^(.+)返回 HTTP 200 软着陆伪装标记（badreq）$/);
  if (gptStructBadreq) {
    return tr("{probe}返回 HTTP 200 软着陆伪装标记（badreq）", {
      probe: tr(gptStructBadreq[1]),
    });
  }
  const gptStructSilent200 = trimmed.match(/^(.+)返回 HTTP 200 静默放行，未校验协议结构$/);
  if (gptStructSilent200) {
    return tr("{probe}返回 HTTP 200 静默放行，未校验协议结构", {
      probe: tr(gptStructSilent200[1]),
    });
  }
  const gptStructOtherStatus = trimmed.match(/^(.+)返回异常状态 HTTP (\d+)：([\s\S]+)$/);
  if (gptStructOtherStatus) {
    return tr("{probe}返回异常状态 HTTP {status}：{detail}", {
      probe: tr(gptStructOtherStatus[1]),
      status: gptStructOtherStatus[2],
      detail: gptStructOtherStatus[3],
    });
  }
  const gptPassthrough1PDetail = trimmed.match(/^HTTP (\d+) 原样透传并拒收越界采样参数（1P API 直连特征：([\s\S]+)）$/);
  if (gptPassthrough1PDetail) {
    return tr("HTTP {status} 原样透传并拒收越界采样参数（1P API 直连特征：{detail}）", {
      status: gptPassthrough1PDetail[1],
      detail: gptPassthrough1PDetail[2],
    });
  }
  const gptPassthrough1P = trimmed.match(/^HTTP (\d+) 原样透传并拒收越界采样参数（1P API 直连特征）$/);
  if (gptPassthrough1P) {
    return tr("HTTP {status} 原样透传并拒收越界采样参数（1P API 直连特征）", {
      status: gptPassthrough1P[1],
    });
  }
  const gptSSEPassthrough1P = trimmed.match(/^SSE 错误事件拒收越界采样参数（1P API 直连特征：([\s\S]+)）$/);
  if (gptSSEPassthrough1P) {
    return tr("SSE 错误事件拒收越界采样参数（1P API 直连特征：{detail}）", {
      detail: gptSSEPassthrough1P[1],
    });
  }
  const gptHTTP200Passthrough1P = trimmed.match(/^HTTP 200 错误响应拒收越界采样参数（1P API 直连特征：([\s\S]+)）$/);
  if (gptHTTP200Passthrough1P) {
    return tr("HTTP 200 错误响应拒收越界采样参数（1P API 直连特征：{detail}）", {
      detail: gptHTTP200Passthrough1P[1],
    });
  }
  const gptStrictUnavailable = trimmed.match(/^HTTP (\d+)，上游不可用、鉴权受限或不支持端点，标不定$/);
  if (gptStrictUnavailable) {
    return tr("HTTP {status}，上游不可用、鉴权受限或不支持端点，标不定", { status: gptStrictUnavailable[1] });
  }
  const gptParamSkipStatus = trimmed.match(/^HTTP (\d+)，上游不可用或受限，跳过采样参数透传检查$/);
  if (gptParamSkipStatus) {
    return tr("HTTP {status}，上游不可用或受限，跳过采样参数透传检查", { status: gptParamSkipStatus[1] });
  }
  const gptParamOtherSkip = trimmed.match(/^采样参数探针返回异常状态 HTTP (\d+)，跳过$/);
  if (gptParamOtherSkip) {
    return tr("采样参数探针返回异常状态 HTTP {status}，跳过", { status: gptParamOtherSkip[1] });
  }
  const gptSSEAbortStrict = trimmed.match(/^SSE 流解析中断（([\s\S]+)），标不定$/);
  if (gptSSEAbortStrict) {
    return tr("SSE 流解析中断（{detail}），标不定", { detail: gptSSEAbortStrict[1] });
  }
  const gptSSEAbortParam = trimmed.match(/^SSE 流解析中断（([\s\S]+)），跳过采样参数透传检查$/);
  if (gptSSEAbortParam) {
    return tr("SSE 流解析中断（{detail}），跳过采样参数透传检查", { detail: gptSSEAbortParam[1] });
  }
  const gptSSEAbortEnc = trimmed.match(/^SSE 流解析中断（([\s\S]+)），跳过加密推理块检查$/);
  if (gptSSEAbortEnc) {
    return tr("SSE 流解析中断（{detail}），跳过加密推理块检查", { detail: gptSSEAbortEnc[1] });
  }
  const gptSSEFluctParam = trimmed.match(/^SSE 流式上游波动\/限流（([\s\S]+)），跳过采样参数透传检查$/);
  if (gptSSEFluctParam) {
    return tr("SSE 流式上游波动/限流（{detail}），跳过采样参数透传检查", { detail: gptSSEFluctParam[1] });
  }
  const gptHTTP200FluctParam = trimmed.match(/^HTTP 200 上游波动\/限流（([\s\S]+)），跳过采样参数透传检查$/);
  if (gptHTTP200FluctParam) {
    return tr("HTTP 200 上游波动/限流（{detail}），跳过采样参数透传检查", { detail: gptHTTP200FluctParam[1] });
  }
  const gptSSEFluctEnc = trimmed.match(/^SSE 流式上游波动\/限流（([\s\S]+)），跳过加密推理块检查$/);
  if (gptSSEFluctEnc) {
    return tr("SSE 流式上游波动/限流（{detail}），跳过加密推理块检查", { detail: gptSSEFluctEnc[1] });
  }
  const gptHTTP200FluctEnc = trimmed.match(/^HTTP 200 上游波动\/限流（([\s\S]+)），跳过加密推理块检查$/);
  if (gptHTTP200FluctEnc) {
    return tr("HTTP 200 上游波动/限流（{detail}），跳过加密推理块检查", { detail: gptHTTP200FluctEnc[1] });
  }
  const gptTimeoutParam = trimmed.match(/^请求超时或网络波动（([\s\S]+)），跳过采样参数透传检查$/);
  if (gptTimeoutParam) {
    return tr("请求超时或网络波动（{detail}），跳过采样参数透传检查", { detail: gptTimeoutParam[1] });
  }
  const gptEncWithTok = trimmed.match(/^返回 reasoning\.encrypted_content（(\d+) 字符，reasoning_tokens=(\d+)）$/);
  if (gptEncWithTok) {
    return tr("返回 reasoning.encrypted_content（{chars} 字符，reasoning_tokens={tokens}）", {
      chars: gptEncWithTok[1],
      tokens: gptEncWithTok[2],
    });
  }
  const gptEncOnly = trimmed.match(/^返回 reasoning\.encrypted_content（(\d+) 字符）$/);
  if (gptEncOnly) {
    return tr("返回 reasoning.encrypted_content（{chars} 字符）", { chars: gptEncOnly[1] });
  }
  const gptReasonTokOnly = trimmed.match(/^未回显 encrypted_content，但上报 reasoning_tokens=(\d+)（服务端已执行推理）$/);
  if (gptReasonTokOnly) {
    return tr("未回显 encrypted_content，但上报 reasoning_tokens={tokens}（服务端已执行推理）", {
      tokens: gptReasonTokOnly[1],
    });
  }
  const gptEffortClampSum = trimmed.match(/^检测到 reasoning\.effort 遭静默降档、锁档或剥离推理（核心校验 (\d+)\/(\d+)），疑似降智通道。$/);
  if (gptEffortClampSum) {
    return tr("检测到 reasoning.effort 遭静默降档、锁档或剥离推理（核心校验 {a}/{b}），疑似降智通道。", {
      a: gptEffortClampSum[1],
      b: gptEffortClampSum[2],
    });
  }
  const gptNonReasonEffScale = trimmed.match(/^非推理模型（([^）]+)），跳过推理档位实效检查$/);
  if (gptNonReasonEffScale) {
    return tr("非推理模型（{model}），跳过推理档位实效检查", { model: gptNonReasonEffScale[1] });
  }
  const gptEffHttpSkip = trimmed.match(/^HTTP (\d+)，上游不可用或限流，跳过推理档位实效检查$/);
  if (gptEffHttpSkip) {
    return tr("HTTP {status}，上游不可用或限流，跳过推理档位实效检查", { status: gptEffHttpSkip[1] });
  }
  const gptEffTierHttpSkip = trimmed.match(/^(low|high) 档返回 HTTP (\d+)，跳过推理档位实效检查$/);
  if (gptEffTierHttpSkip) {
    return tr("{tier} 档返回 HTTP {status}，跳过推理档位实效检查", {
      tier: gptEffTierHttpSkip[1],
      status: gptEffTierHttpSkip[2],
    });
  }
  const gptEffSSEFluct = trimmed.match(/^SSE 流式上游波动\/限流（([\s\S]+)），跳过推理档位实效检查$/);
  if (gptEffSSEFluct) {
    return tr("SSE 流式上游波动/限流（{detail}），跳过推理档位实效检查", { detail: gptEffSSEFluct[1] });
  }
  const gptEffHTTP200Fluct = trimmed.match(/^HTTP 200 上游波动\/限流（([\s\S]+)），跳过推理档位实效检查$/);
  if (gptEffHTTP200Fluct) {
    return tr("HTTP 200 上游波动/限流（{detail}），跳过推理档位实效检查", { detail: gptEffHTTP200Fluct[1] });
  }
  const gptEffSSEFail = trimmed.match(/^SSE 返回失败事件（([\s\S]+)），跳过推理档位实效检查$/);
  if (gptEffSSEFail) {
    return tr("SSE 返回失败事件（{detail}），跳过推理档位实效检查", { detail: gptEffSSEFail[1] });
  }
  const gptEffSSEAbort = trimmed.match(/^SSE 流解析中断（([\s\S]+)），跳过推理档位实效检查$/);
  if (gptEffSSEAbort) {
    return tr("SSE 流解析中断（{detail}），跳过推理档位实效检查", { detail: gptEffSSEAbort[1] });
  }
  const gptEffEchoClamp = trimmed.match(/^请求 reasoning\.effort=high 却被上游静默降档回显为 ([^（]+)（low=(\d+) \/ high=(\d+) 推理 token），实锤锁低档降智$/);
  if (gptEffEchoClamp) {
    return tr("请求 reasoning.effort=high 却被上游静默降档回显为 {echoed}（low={low} / high={high} 推理 token），实锤锁低档降智", {
      echoed: gptEffEchoClamp[1],
      low: gptEffEchoClamp[2],
      high: gptEffEchoClamp[3],
    });
  }
  const gptEffForcedHigh = trimmed.match(/^上游将高低档统一按高档 ([^（]+) 执行（low=(\d+) \/ high=(\d+) 推理 token），未发现降档$/);
  if (gptEffForcedHigh) {
    return tr("上游将高低档统一按高档 {echoed} 执行（low={low} / high={high} 推理 token），未发现降档", {
      echoed: gptEffForcedHigh[1],
      low: gptEffForcedHigh[2],
      high: gptEffForcedHigh[3],
    });
  }
  const gptEffLowSat = trimmed.match(/^low 档已触及输出上限截断（low=(\d+) \/ high=(\d+)），无扩张空间按不定处理$/);
  if (gptEffLowSat) {
    return tr("low 档已触及输出上限截断（low={low} / high={high}），无扩张空间按不定处理", {
      low: gptEffLowSat[1],
      high: gptEffLowSat[2],
    });
  }
  const gptEffSameReplay = trimmed.match(/^高低档输出完全一致且推理消耗无增长（low=(\d+) \/ high=(\d+) 推理 token），疑似锁档或缓存回放$/);
  if (gptEffSameReplay) {
    return tr("高低档输出完全一致且推理消耗无增长（low={low} / high={high} 推理 token），疑似锁档或缓存回放", {
      low: gptEffSameReplay[1],
      high: gptEffSameReplay[2],
    });
  }
  const gptEffReasonPass = trimmed.match(/^reasoning_tokens low=(\d+) → high=(\d+)（总输出 (\d+)→(\d+)），effort 档位生效$/);
  if (gptEffReasonPass) {
    return tr("reasoning_tokens low={low} → high={high}（总输出 {oLow}→{oHigh}），effort 档位生效", {
      low: gptEffReasonPass[1],
      high: gptEffReasonPass[2],
      oLow: gptEffReasonPass[3],
      oHigh: gptEffReasonPass[4],
    });
  }
  const gptEffEncPass = trimmed.match(/^加密推理块 low=(\d+) → high=(\d+) 字符（总输出 (\d+)→(\d+)），effort 档位生效$/);
  if (gptEffEncPass) {
    return tr("加密推理块 low={low} → high={high} 字符（总输出 {oLow}→{oHigh}），effort 档位生效", {
      low: gptEffEncPass[1],
      high: gptEffEncPass[2],
      oLow: gptEffEncPass[3],
      oHigh: gptEffEncPass[4],
    });
  }
  const gptEffOutPass = trimmed.match(/^总输出 low=(\d+) → high=(\d+) tokens（未细拆 reasoning_tokens），effort 档位生效$/);
  if (gptEffOutPass) {
    return tr("总输出 low={low} → high={high} tokens（未细拆 reasoning_tokens），effort 档位生效", {
      low: gptEffOutPass[1],
      high: gptEffOutPass[2],
    });
  }
  const gptEffHighSatPass = trimmed.match(/^high 档推理扩展更深并触及输出上限（总输出 (\d+)→(\d+)），effort 档位生效$/);
  if (gptEffHighSatPass) {
    return tr("high 档推理扩展更深并触及输出上限（总输出 {oLow}→{oHigh}），effort 档位生效", {
      oLow: gptEffHighSatPass[1],
      oHigh: gptEffHighSatPass[2],
    });
  }
  const gptEffFlatSingle = trimmed.match(/^low=(\d+) → high=(\d+) 推理 token（总输出 (\d+)→(\d+)），高档未显著提升推理深度$/);
  if (gptEffFlatSingle) {
    return tr("low={low} → high={high} 推理 token（总输出 {oLow}→{oHigh}），高档未显著提升推理深度", {
      low: gptEffFlatSingle[1],
      high: gptEffFlatSingle[2],
      oLow: gptEffFlatSingle[3],
      oHigh: gptEffFlatSingle[4],
    });
  }
  const gptEffFlatDouble = trimmed.match(/^双题实测 low→high 推理消耗均未增长（题1 (\d+)→(\d+) \/ 题2 (\d+)→(\d+) 推理 token），疑似锁低档或忽略 reasoning\.effort 降智$/);
  if (gptEffFlatDouble) {
    return tr("双题实测 low→high 推理消耗均未增长（题1 {l1}→{h1} / 题2 {l2}→{h2} 推理 token），疑似锁低档或忽略 reasoning.effort 降智", {
      l1: gptEffFlatDouble[1],
      h1: gptEffFlatDouble[2],
      l2: gptEffFlatDouble[3],
      h2: gptEffFlatDouble[4],
    });
  }

  // Identity split & Stage 0 stealth sticky session templates
  const idSplitClaim = trimmed.match(/^同次检测不同物理信号暴露多个冲突型号（(.+)），与单一声称型号 (.+) 矛盾，疑似后端双模混路由或分流。$/);
  if (idSplitClaim) {
    return tr("同次检测不同物理信号暴露多个冲突型号（{models}），与单一声称型号 {claim} 矛盾，疑似后端双模混路由或分流。", {
      models: idSplitClaim[1],
      claim: idSplitClaim[2],
    });
  }
  const idSplitBare = trimmed.match(/^同次检测不同物理信号暴露多个冲突型号（(.+)），疑似后端双模混路由或分流。$/);
  if (idSplitBare) {
    return tr("同次检测不同物理信号暴露多个冲突型号（{models}），疑似后端双模混路由或分流。", {
      models: idSplitBare[1],
    });
  }
  const stealthBoth = trimmed.match(/^同粘性会话同时触发输入 Token 负增长（(T[12])=(\d+) → (T(?:2|3A))=(\d+)）与中途切池断签，确认为同会话跨池分流。$/);
  if (stealthBoth) {
    return tr("同粘性会话同时触发输入 Token 负增长（{from}={t1} → {to}={t2}）与中途切池断签，确认为同会话跨池分流。", {
      from: stealthBoth[1],
      t1: stealthBoth[2],
      to: stealthBoth[3],
      t2: stealthBoth[4],
    });
  }
  const stealthPoolHop = trimmed.match(/^同会话计费输入出现跨档回落（(T[12])=(\d+) → (T(?:2|3A))=(\d+)，差值 (\d+) > 150），常见于 API Key 与 OAuth 混合号池切号或选择性注入剥离，仅作观察提示不单独判假。$/);
  if (stealthPoolHop) {
    return tr("同会话计费输入出现跨档回落（{from}={t1} → {to}={t2}，差值 {diff} > 150），常见于 API Key 与 OAuth 混合号池切号或选择性注入剥离，仅作观察提示不单独判假。", {
      from: stealthPoolHop[1],
      t1: stealthPoolHop[2],
      to: stealthPoolHop[3],
      t2: stealthPoolHop[4],
      diff: stealthPoolHop[5],
    });
  }
  const stealthDrop = trimmed.match(/^同粘性会话历史严格变长但计费输入 Token 骤降（(T[12])=(\d+) → (T(?:2|3A))=(\d+)，差值 (\d+) > 150），单上游物理不可能，确认为中途切池或选择性注入剥离。$/);
  if (stealthDrop) {
    return tr("同粘性会话历史严格变长但计费输入 Token 骤降（{from}={t1} → {to}={t2}，差值 {diff} > 150），单上游物理不可能，确认为中途切池或选择性注入剥离。", {
      from: stealthDrop[1],
      t1: stealthDrop[2],
      to: stealthDrop[3],
      t2: stealthDrop[4],
      diff: stealthDrop[5],
    });
  }
  const stealthSigFlip = trimmed.match(/^粘性会话 T1→T2 已建立缓存命中（cache_read=(\d+)）且验签续轮通过，T3A 回放未篡改的 T2 签名突遭 HTTP 400 拒签，确认为中途切池。$/);
  if (stealthSigFlip) {
    return tr("粘性会话 T1→T2 已建立缓存命中（cache_read={cacheRead}）且验签续轮通过，T3A 回放未篡改的 T2 签名突遭 HTTP 400 拒签，确认为中途切池。", {
      cacheRead: stealthSigFlip[1],
    });
  }
  const stealthOkSticky = trimmed.match(/^三轮粘性代码审阅会话正常（T2 缓存命中 (\d+) tok，T2→T3A 计费 (\d+)→(\d+)），未发现切池或负增长。$/);
  if (stealthOkSticky) {
    return tr("三轮粘性代码审阅会话正常（T2 缓存命中 {cacheRead} tok，T2→T3A 计费 {t2}→{t3a}），未发现切池或负增长。", {
      cacheRead: stealthOkSticky[1],
      t2: stealthOkSticky[2],
      t3a: stealthOkSticky[3],
    });
  }
  const stealthOkLB = trimmed.match(/^三轮代码审阅会话输入计费单调正常（T1=(\d+) → T2=(\d+) → T3A=(\d+)），未建立强缓存粘性或为无粘性负载均衡，按正常放行。$/);
  if (stealthOkLB) {
    return tr("三轮代码审阅会话输入计费单调正常（T1={t1} → T2={t2} → T3A={t3a}），未建立强缓存粘性或为无粘性负载均衡，按正常放行。", {
      t1: stealthOkLB[1],
      t2: stealthOkLB[2],
      t3a: stealthOkLB[3],
    });
  }
  const stealthSkipNoUsage = trimmed.match(/^Stage 0 ([A-Z0-9]+) 未返回 usage 计费字段，跳过粘性判定（不计异常）。$/);
  if (stealthSkipNoUsage) {
    return tr("Stage 0 {stage} 未返回 usage 计费字段，跳过粘性判定（不计异常）。", { stage: stealthSkipNoUsage[1] });
  }
  const stealthSkipTemp = trimmed.match(/^Stage 0 ([A-Z0-9]+) 遇到上游限流或临时错误（HTTP (\d+)），跳过粘性判定（0 误杀）。$/);
  if (stealthSkipTemp) {
    return tr("Stage 0 {stage} 遇到上游限流或临时错误（HTTP {status}），跳过粘性判定（0 误杀）。", {
      stage: stealthSkipTemp[1],
      status: stealthSkipTemp[2],
    });
  }
  const stealthSkipHttp = trimmed.match(/^Stage 0 ([A-Z0-9]+) 返回 HTTP (\d+)（([\s\S]+)），跳过粘性判定。$/);
  if (stealthSkipHttp) {
    return tr("Stage 0 {stage} 返回 HTTP {status}（{detail}），跳过粘性判定。", {
      stage: stealthSkipHttp[1],
      status: stealthSkipHttp[2],
      detail: stealthSkipHttp[3],
    });
  }
  const stealthSkipErr = trimmed.match(/^Stage 0 ([A-Z0-9]+) 请求未完成（([\s\S]+)），跳过粘性判定。$/);
  if (stealthSkipErr) {
    return tr("Stage 0 {stage} 请求未完成（{detail}），跳过粘性判定。", {
      stage: stealthSkipErr[1],
      detail: stealthSkipErr[2],
    });
  }
  const stealthSkipBare = trimmed.match(/^Stage 0 ([A-Z0-9]+) 未完成，跳过粘性判定。$/);
  if (stealthSkipBare) {
    return tr("Stage 0 {stage} 未完成，跳过粘性判定。", { stage: stealthSkipBare[1] });
  }
  const claudeBehConflict = trimmed.match(/^不同参数报错吐出冲突型号（(.+)），疑似双模混路由\/分流$/);
  if (claudeBehConflict) {
    return tr("不同参数报错吐出冲突型号（{models}），疑似双模混路由/分流", { models: claudeBehConflict[1] });
  }
  const acIdSplit = trimmed.match(/^物理身份探针在同次检测中暴露多个冲突底层型号（(.+)），确认为双模混路由或分流。$/);
  if (acIdSplit) {
    return tr("物理身份探针在同次检测中暴露多个冲突底层型号（{models}），确认为双模混路由或分流。", { models: acIdSplit[1] });
  }
  const acPoolSplit = trimmed.match(/^Stage 0 粘性会话底层池型号（(.+)）与物理身份探针型号（(.+)）互斥，确认为同单跨模分流。$/);
  if (acPoolSplit) {
    return tr("Stage 0 粘性会话底层池型号（{pool}）与物理身份探针型号（{id}）互斥，确认为同单跨模分流。", {
      pool: acPoolSplit[1],
      id: acPoolSplit[2],
    });
  }
  const acSelSplitWarn = trimmed.match(/^基准探针（组 C (\d+) 项低开销）与自然文本探针（组 U (\d+) 项高开销：([\s\S]+)）输入计费差异显著，常见于 API Key 与 OAuth 混合号池分流或选择性注入，不单独判假不扣分。$/);
  if (acSelSplitWarn) {
    return tr("基准探针（组 C {c} 项低开销）与自然文本探针（组 U {u} 项高开销：{detail}）输入计费差异显著，常见于 API Key 与 OAuth 混合号池分流或选择性注入，不单独判假不扣分。", {
      c: acSelSplitWarn[1],
      u: acSelSplitWarn[2],
      detail: acSelSplitWarn[3],
    });
  }
  const acSelSplit = trimmed.match(/^基准探针（组 C (\d+) 项干净）与自然文本探针（组 U (\d+) 项高溢价：([\s\S]+)）输入计费严重分裂，确认为针对探针的选择性脱敏\/隐形注入。$/);
  if (acSelSplit) {
    return tr("基准探针（组 C {c} 项干净）与自然文本探针（组 U {u} 项高溢价：{detail}）输入计费严重分裂，确认为针对探针的选择性脱敏/隐形注入。", {
      c: acSelSplit[1],
      u: acSelSplit[2],
      detail: acSelSplit[3],
    });
  }
  const acSelWarn = trimmed.match(/^基准探针干净但单点自然文本探针 ([^\s]+) 计费偏高（估 (\d+) \/ 计 (\d+) \/ 超额 \+(\d+)），未达双探针实锤阈值，不扣分。$/);
  if (acSelWarn) {
    return tr("基准探针干净但单点自然文本探针 {probe} 计费偏高（估 {est} / 计 {billed} / 超额 +{excess}），未达双探针实锤阈值，不扣分。", {
      probe: acSelWarn[1],
      est: acSelWarn[2],
      billed: acSelWarn[3],
      excess: acSelWarn[4],
    });
  }
  const oaiEffSwallow = trimmed.match(/^非法 reasoning_effort="([^"]+)" 返回 HTTP 200（中转静默吞掉推理档位参数，跳过后续画像）$/);
  if (oaiEffSwallow) {
    return tr("非法 reasoning_effort=\"{effort}\" 返回 HTTP 200（中转静默吞掉推理档位参数，跳过后续画像）", { effort: oaiEffSwallow[1] });
  }
  const oaiEffReason = trimmed.match(/^中转静默吞掉了 reasoning_effort 参数（非法值 ([^\s]+) 返回 200），无法采集推理画像。$/);
  if (oaiEffReason) {
    return tr("中转静默吞掉了 reasoning_effort 参数（非法值 {effort} 返回 200），无法采集推理画像。", { effort: oaiEffReason[1] });
  }
  const oaiEffReject = trimmed.match(/^非法 reasoning_effort="([^"]+)" 被正常拒绝，参数未遭静默吞掉$/);
  if (oaiEffReject) {
    return tr("非法 reasoning_effort=\"{effort}\" 被正常拒绝，参数未遭静默吞掉", { effort: oaiEffReject[1] });
  }
  const oaiNamedMatch = trimmed.match(/^上游 400 报错确认实际服务型号为 ([^\s，。]+)，与声称一致。$/);
  if (oaiNamedMatch) {
    return tr("上游 400 报错确认实际服务型号为 {model}，与声称一致。", { model: oaiNamedMatch[1] });
  }
  const gemCapOk = trimmed.match(/^max_tokens=(\d+) 正常接受$/);
  if (gemCapOk) {
    return tr("max_tokens={n} 正常接受", { n: gemCapOk[1] });
  }
  const gemCapOther = trimmed.match(/^max_tokens=(\d+) 返回 400\/422 但非输出上限报错，标不定$/);
  if (gemCapOther) {
    return tr("max_tokens={n} 返回 400/422 但非输出上限报错，标不定", { n: gemCapOther[1] });
  }
  const gemCapG4Fail = trimmed.match(/^max_tokens=(\d+) 返回输出上限 400\/422 拒绝（Gemini 4 应接受，疑似 3\.x 降代）$/);
  if (gemCapG4Fail) {
    return tr("max_tokens={n} 返回输出上限 400/422 拒绝（Gemini 4 应接受，疑似 3.x 降代）", { n: gemCapG4Fail[1] });
  }
  const gemCapG3Ok = trimmed.match(/^max_tokens=(\d+) 返回输出上限 400\/422（符合 3\.x 上限特征）$/);
  if (gemCapG3Ok) {
    return tr("max_tokens={n} 返回输出上限 400/422（符合 3.x 上限特征）", { n: gemCapG3Ok[1] });
  }

  if (trimmed.includes("；") && !trimmed.includes("\n")) {
    const parts = trimmed.split("；");
    const mapped = parts.map((p) => translateError(p, tr));
    if (mapped.some((m, idx) => m !== parts[idx])) {
      return mapped.join("; ");
    }
  }

  return translateRedactedTokens(trimmed, tr);
}

function translateRedactedTokens(text: string, tr: Translator): string {
  return text
    .replace(/\[密钥已隐藏\]/g, tr("[密钥已隐藏]"))
    .replace(/\[已隐藏\]/g, tr("[已隐藏]"));
}
