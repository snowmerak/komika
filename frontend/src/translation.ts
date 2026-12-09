export interface BubbleTranslation {
  x: number;
  y: number;
  width: number;
  height: number;
  source: string;
  translation: string;
  backgroundColor?: string;
  textColor?: string;
}

export interface PageTranslationResult {
  pageIndex: number;
  model: string;
  bubbles: BubbleTranslation[] | null;
}

export type TranslationStatus = "idle" | "loading" | "done" | "error";

export type TranslationQueuePriority = "visible" | "prefetch";

export function computeTranslationPrefetchIndices(input: {
  visibleIndices: ReadonlyArray<number>;
  pageCount: number;
  prefetchAhead: number;
  isTranslatable: (index: number) => boolean;
}): number[] {
  const { visibleIndices, pageCount, prefetchAhead, isTranslatable } = input;
  if (pageCount <= 0 || !Number.isFinite(prefetchAhead) || prefetchAhead <= 0 || visibleIndices.length === 0) {
    return [];
  }
  const limit = Math.min(10, Math.floor(prefetchAhead));
  const visibleSet = new Set<number>();
  let maxVisible = -1;
  for (const idx of visibleIndices) {
    if (Number.isInteger(idx) && idx >= 0 && idx < pageCount) {
      visibleSet.add(idx);
      if (idx > maxVisible) maxVisible = idx;
    }
  }
  if (maxVisible < 0) return [];

  const out: number[] = [];
  for (let i = maxVisible + 1; i < pageCount && out.length < limit; i++) {
    if (visibleSet.has(i)) continue;
    if (!isTranslatable(i)) continue;
    out.push(i);
  }
  return out;
}

export function nextTranslationQueueIndex(
  queue: ReadonlyArray<{ priority: TranslationQueuePriority }>
): number {
  if (queue.length === 0) return -1;
  const visibleIdx = queue.findIndex((job) => job.priority === "visible");
  return visibleIdx >= 0 ? visibleIdx : 0;
}

export interface NormalizedRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

const MIN_NORMALIZED_BOX = 0.005;
const DEFAULT_MIN_FONT_PX = 9;
const DEFAULT_MAX_FONT_PX = 42;
const DEFAULT_LINE_HEIGHT = 1.18;

export function isTranslatableImageMime(mime: string): boolean {
  if (typeof mime !== "string") return false;
  const lower = mime.trim().toLowerCase();
  return lower.startsWith("image/") && lower !== "image/gif";
}

export function normalizeBubbleRect(rect: {
  x: number;
  y: number;
  width: number;
  height: number;
}): NormalizedRect | null {
  if (
    !Number.isFinite(rect.x) ||
    !Number.isFinite(rect.y) ||
    !Number.isFinite(rect.width) ||
    !Number.isFinite(rect.height)
  ) {
    return null;
  }
  const x1 = Math.max(0, Math.min(1, rect.x));
  const y1 = Math.max(0, Math.min(1, rect.y));
  const x2 = Math.max(0, Math.min(1, rect.x + rect.width));
  const y2 = Math.max(0, Math.min(1, rect.y + rect.height));
  const width = x2 - x1;
  const height = y2 - y1;
  if (width < MIN_NORMALIZED_BOX || height < MIN_NORMALIZED_BOX) {
    return null;
  }
  return { x: x1, y: y1, width, height };
}

function charWidthWeight(ch: string): number {
  const code = ch.charCodeAt(0);
  // Hangul syllables/jamo, CJK ideographs, Hiragana/Katakana, fullwidth forms
  if (
    (code >= 0x1100 && code <= 0x11ff) ||
    (code >= 0x3000 && code <= 0x9fff) ||
    (code >= 0xac00 && code <= 0xd7af) ||
    (code >= 0xff00 && code <= 0xffef)
  ) {
    return 1.0;
  }
  if (ch === " " || ch === "\t") return 0.35;
  return 0.58;
}

function estimateWrappedLines(text: string, fontSizePx: number, innerWidthPx: number): number {
  const paragraphs = text.split(/\r?\n/);
  const maxUnits = Math.max(1, innerWidthPx / Math.max(1, fontSizePx));
  let totalLines = 0;

  for (const para of paragraphs) {
    const trimmed = para.trim();
    if (trimmed === "") {
      totalLines += 1;
      continue;
    }
    let unitsOnLine = 0;
    let linesInPara = 1;
    for (const ch of trimmed) {
      const w = charWidthWeight(ch);
      if (unitsOnLine > 0 && unitsOnLine + w > maxUnits) {
        linesInPara += 1;
        unitsOnLine = w;
      } else {
        unitsOnLine += w;
      }
    }
    totalLines += linesInPara;
  }
  return Math.max(1, totalLines);
}

export function estimateBubbleFontSize(
  text: string,
  boxWidthPx: number,
  boxHeightPx: number,
  opts?: { minPx?: number; maxPx?: number; lineHeight?: number }
): number {
  const minPx = opts?.minPx ?? DEFAULT_MIN_FONT_PX;
  const maxPx = opts?.maxPx ?? DEFAULT_MAX_FONT_PX;
  const lineHeight = opts?.lineHeight ?? DEFAULT_LINE_HEIGHT;

  if (!Number.isFinite(boxWidthPx) || !Number.isFinite(boxHeightPx) || boxWidthPx <= 0 || boxHeightPx <= 0) {
    return minPx;
  }

  const innerW = Math.max(8, boxWidthPx * 0.88);
  const innerH = Math.max(8, boxHeightPx * 0.88);
  const cleanText = text.trim();
  if (cleanText === "") return minPx;

  let lo = minPx;
  let hi = Math.min(maxPx, Math.max(minPx, Math.floor(innerH)));
  let best = minPx;

  while (lo <= hi) {
    const mid = Math.floor((lo + hi) / 2);
    const lines = estimateWrappedLines(cleanText, mid, innerW);
    const neededH = lines * mid * lineHeight;
    if (neededH <= innerH && mid <= innerW) {
      best = mid;
      lo = mid + 1;
    } else {
      hi = mid - 1;
    }
  }
  return Math.max(minPx, Math.min(maxPx, best));
}

export function translationConfigSignature(settings: {
  endpoint: string;
  model: string;
  translationModel?: string;
  targetLanguage: string;
  reasoningMode: string;
}): string {
  const ocrModel = settings.model.trim();
  const trModel = (settings.translationModel ?? "").trim();
  const modelKey = trModel && trModel !== ocrModel ? `${ocrModel}->${trModel}` : ocrModel;
  return [
    settings.endpoint.trim().replace(/\/+$/, ""),
    modelKey,
    settings.targetLanguage.trim(),
    settings.reasoningMode.trim().toLowerCase(),
  ].join("|");
}

function sanitizeColor(value: string | undefined, fallback: string): string {
  if (typeof value !== "string") return fallback;
  const trimmed = value.trim();
  if (/^#[0-9a-fA-F]{6}$/.test(trimmed) || /^#[0-9a-fA-F]{3}$/.test(trimmed)) {
    return trimmed;
  }
  return fallback;
}

const PARAGRAPH_BREAK_TOKEN = "\u0000";

export function normalizeBubbleTranslationText(raw: string): string {
  if (typeof raw !== "string") return "";
  const normalized = raw.replace(/\r\n?/g, "\n").trim();
  if (normalized === "") return "";
  const withMarkers = normalized.replace(/\n{2,}/g, PARAGRAPH_BREAK_TOKEN);
  const singleLinesCollapsed = withMarkers.replace(/[ \t]*\n[ \t]*/g, " ");
  const spacesCollapsed = singleLinesCollapsed.replace(/[ \t]+/g, " ");
  return spacesCollapsed
    .split(PARAGRAPH_BREAK_TOKEN)
    .map((part) => part.trim())
    .filter((part) => part.length > 0)
    .join("\n");
}

export function computeExpandedBubbleRect(input: {
  base: NormalizedRect;
  targetWidthPx: number;
  targetHeightPx: number;
  overlayWidthPx: number;
  overlayHeightPx: number;
  maxWidthFraction?: number;
  maxHeightFraction?: number;
  edgeMargin?: number;
}): NormalizedRect {
  const { base, targetWidthPx, targetHeightPx, overlayWidthPx, overlayHeightPx } = input;
  if (overlayWidthPx <= 0 || overlayHeightPx <= 0) {
    return base;
  }
  const edgeMargin = input.edgeMargin ?? 0.005;
  const maxAllowedW = Math.max(base.width, Math.min(1 - edgeMargin * 2, input.maxWidthFraction ?? 0.48));
  const maxAllowedH = Math.max(base.height, Math.min(1 - edgeMargin * 2, input.maxHeightFraction ?? 0.45));

  const desiredW = Number.isFinite(targetWidthPx) ? targetWidthPx / overlayWidthPx : base.width;
  const desiredH = Number.isFinite(targetHeightPx) ? targetHeightPx / overlayHeightPx : base.height;

  const width = Math.max(base.width, Math.min(maxAllowedW, desiredW));
  const height = Math.max(base.height, Math.min(maxAllowedH, desiredH));

  const cx = base.x + base.width / 2;
  const cy = base.y + base.height / 2;
  const maxX = Math.max(edgeMargin, 1 - edgeMargin - width);
  const maxY = Math.max(edgeMargin, 1 - edgeMargin - height);
  const x = Math.max(edgeMargin, Math.min(maxX, cx - width / 2));
  const y = Math.max(edgeMargin, Math.min(maxY, cy - height / 2));

  return { x, y, width, height };
}

function readBaseBubbleRect(bubbleEl: HTMLElement): NormalizedRect | null {
  const bx = Number.parseFloat(bubbleEl.dataset.baseX ?? "");
  const by = Number.parseFloat(bubbleEl.dataset.baseY ?? "");
  const bw = Number.parseFloat(bubbleEl.dataset.baseW ?? "");
  const bh = Number.parseFloat(bubbleEl.dataset.baseH ?? "");
  if (!Number.isFinite(bx) || !Number.isFinite(by) || !Number.isFinite(bw) || !Number.isFinite(bh)) {
    return null;
  }
  return { x: bx, y: by, width: bw, height: bh };
}

function applyBubbleRectStyle(bubbleEl: HTMLElement, rect: NormalizedRect): void {
  bubbleEl.style.left = `${rect.x * 100}%`;
  bubbleEl.style.top = `${rect.y * 100}%`;
  bubbleEl.style.width = `${rect.width * 100}%`;
  bubbleEl.style.height = `${rect.height * 100}%`;
}

function measurePadding(bubbleEl: HTMLElement): { padX: number; padY: number } {
  const style = window.getComputedStyle(bubbleEl);
  return {
    padX: (parseFloat(style.paddingLeft) || 0) + (parseFloat(style.paddingRight) || 0),
    padY: (parseFloat(style.paddingTop) || 0) + (parseFloat(style.paddingBottom) || 0),
  };
}

export function fitBubbleElementText(
  bubbleEl: HTMLElement,
  textEl: HTMLElement,
  overlayEl?: HTMLElement | null
): void {
  const base = readBaseBubbleRect(bubbleEl);
  if (base) {
    applyBubbleRectStyle(bubbleEl, base);
  }
  bubbleEl.classList.remove("reader__translation-bubble--expanded");
  textEl.style.overflowWrap = "";

  const boxW = bubbleEl.clientWidth;
  const boxH = bubbleEl.clientHeight;
  if (boxW < 4 || boxH < 4) return;

  const { padX, padY } = measurePadding(bubbleEl);
  const innerW = Math.max(6, boxW - padX);
  const innerH = Math.max(6, boxH - padY);

  const parentEl = overlayEl ?? bubbleEl.parentElement;
  const ovW = parentEl?.clientWidth ?? 0;
  const ovH = parentEl?.clientHeight ?? 0;
  const minReadablePx = ovW > 0 ? Math.max(9, Math.min(12, Math.round(ovW * 0.015))) : 10;

  const text = textEl.textContent ?? "";
  let lo = minReadablePx;
  let hi = Math.min(
    42,
    Math.max(
      lo,
      Math.ceil(estimateBubbleFontSize(text, boxW, boxH, { minPx: minReadablePx, maxPx: 42 }) * 1.45)
    )
  );
  let best = -1;

  for (let step = 0; step < 7 && lo <= hi; step++) {
    const mid = Math.floor((lo + hi) / 2);
    textEl.style.fontSize = `${mid}px`;
    const fitsW = textEl.scrollWidth <= innerW + 1;
    const fitsH = textEl.scrollHeight <= innerH + 1;
    if (fitsW && fitsH) {
      best = mid;
      lo = mid + 1;
    } else {
      hi = mid - 1;
    }
  }

  if (best >= minReadablePx) {
    textEl.style.fontSize = `${best}px`;
    return;
  }

  // Step B: Auto-expand bubble box so text stays at a readable size without clipping.
  if (ovW > 0 && ovH > 0 && base) {
    bubbleEl.classList.add("reader__translation-bubble--expanded");
    textEl.style.fontSize = `${minReadablePx}px`;

    const basePxW = base.width * ovW;
    const basePxH = base.height * ovH;
    const minWrapW = Math.min(ovW * 0.34, Math.max(basePxW, minReadablePx * 7));
    const rawCandidates = [
      basePxW,
      minWrapW,
      basePxW * 1.3,
      basePxW * 1.65,
      basePxW * 2.0,
      basePxW * 2.4,
      ovW * 0.48,
    ];
    const candidates: number[] = [];
    for (const w of rawCandidates) {
      const clamped = Math.max(basePxW, Math.min(ovW * 0.48, w));
      if (!candidates.some((prev) => Math.abs(prev - clamped) < 2)) {
        candidates.push(clamped);
      }
    }
    candidates.sort((a, b) => a - b);

    const expPad = measurePadding(bubbleEl);
    let fitted = false;
    for (let i = 0; i < candidates.length; i++) {
      const candW = candidates[i]!;
      const widthRect = computeExpandedBubbleRect({
        base,
        targetWidthPx: candW,
        targetHeightPx: basePxH,
        overlayWidthPx: ovW,
        overlayHeightPx: ovH,
      });
      applyBubbleRectStyle(bubbleEl, widthRect);
      const neededH = Math.ceil(textEl.scrollHeight + expPad.padY + 4);
      const finalRect = computeExpandedBubbleRect({
        base,
        targetWidthPx: candW,
        targetHeightPx: Math.max(basePxH, neededH),
        overlayWidthPx: ovW,
        overlayHeightPx: ovH,
      });
      applyBubbleRectStyle(bubbleEl, finalRect);

      const curInnerW = Math.max(6, bubbleEl.clientWidth - expPad.padX);
      const curInnerH = Math.max(6, bubbleEl.clientHeight - expPad.padY);
      const fitsNow = textEl.scrollWidth <= curInnerW + 1 && textEl.scrollHeight <= curInnerH + 1;
      const tooTallStrip = neededH > candW * 1.9 && i + 1 < candidates.length;
      if (fitsNow && !tooTallStrip) {
        fitted = true;
        break;
      }
      if (fitsNow && i === candidates.length - 1) {
        fitted = true;
        break;
      }
    }
    if (fitted) return;
  }

  // Step C: Extreme fallback — shrink down to 7px and allow arbitrary word break so nothing clips.
  textEl.style.overflowWrap = "anywhere";
  const curPad = measurePadding(bubbleEl);
  const curInnerW = Math.max(6, bubbleEl.clientWidth - curPad.padX);
  const curInnerH = Math.max(6, bubbleEl.clientHeight - curPad.padY);
  let fLo = 7;
  let fHi = minReadablePx;
  let fBest = fLo;
  for (let step = 0; step < 5 && fLo <= fHi; step++) {
    const mid = Math.floor((fLo + fHi) / 2);
    textEl.style.fontSize = `${mid}px`;
    if (textEl.scrollWidth <= curInnerW + 1 && textEl.scrollHeight <= curInnerH + 1) {
      fBest = mid;
      fLo = mid + 1;
    } else {
      fHi = mid - 1;
    }
  }
  textEl.style.fontSize = `${fBest}px`;
}

export function fitAllOverlayBubbles(overlay: HTMLElement): void {
  const bubbles = Array.from(overlay.querySelectorAll(".reader__translation-bubble"));
  for (const bubbleEl of bubbles) {
    if (!(bubbleEl instanceof HTMLElement)) continue;
    const textEl = bubbleEl.querySelector(".reader__translation-text");
    if (textEl instanceof HTMLElement) {
      fitBubbleElementText(bubbleEl, textEl, overlay);
    }
  }
}

export function renderTranslationOverlay(
  overlay: HTMLElement,
  translation: PageTranslationResult | null,
  status: TranslationStatus,
  errorMsg?: string
): void {
  overlay.replaceChildren();

  if (status === "loading" && !translation) {
    const badge = document.createElement("div");
    badge.className = "reader__translation-badge";
    const spinner = document.createElement("span");
    spinner.className = "mp-spinner mp-spinner--sm";
    spinner.setAttribute("aria-hidden", "true");
    const label = document.createElement("span");
    label.textContent = "Translating…";
    badge.append(spinner, label);
    overlay.append(badge);
    return;
  }

  if (status === "error" && !translation) {
    const badge = document.createElement("div");
    badge.className = "reader__translation-badge reader__translation-badge--error";
    badge.textContent = "Translation failed";
    if (errorMsg) {
      badge.title = errorMsg;
    }
    overlay.append(badge);
    return;
  }

  const bubbles = translation?.bubbles ?? [];
  for (const bubble of bubbles) {
    const rect = normalizeBubbleRect(bubble);
    if (!rect) continue;
    const text = normalizeBubbleTranslationText(bubble.translation ?? "");
    if (!text) continue;

    const bg = sanitizeColor(bubble.backgroundColor, "#ffffff");
    const fg = sanitizeColor(bubble.textColor, "#111111");

    const box = document.createElement("div");
    box.className = "reader__translation-bubble";
    box.dataset.baseX = String(rect.x);
    box.dataset.baseY = String(rect.y);
    box.dataset.baseW = String(rect.width);
    box.dataset.baseH = String(rect.height);
    applyBubbleRectStyle(box, rect);
    box.style.backgroundColor = bg;
    box.style.color = fg;
    box.style.boxShadow = `0 0 4px 2px ${bg}`;
    if (bubble.source) {
      box.dataset.source = bubble.source;
      box.title = bubble.source;
    }

    const span = document.createElement("span");
    span.className = "reader__translation-text";
    span.textContent = text;
    box.append(span);
    overlay.append(box);
  }

  if (status === "loading") {
    const badge = document.createElement("div");
    badge.className = "reader__translation-badge";
    const spinner = document.createElement("span");
    spinner.className = "mp-spinner mp-spinner--sm";
    spinner.setAttribute("aria-hidden", "true");
    const label = document.createElement("span");
    label.textContent = "Updating…";
    badge.append(spinner, label);
    overlay.append(badge);
  }

  fitAllOverlayBubbles(overlay);
}
