export interface BubbleTranslation {
  x: number;
  y: number;
  width: number;
  height: number;
  source: string;
  translation: string;
  backgroundColor?: string;
  textColor?: string;
  maskX?: number;
  maskY?: number;
  maskWidth?: number;
  maskHeight?: number;
  maskDataUrl?: string;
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
export const MIN_BUBBLE_FONT_PX = 4;
export const MAX_BUBBLE_FONT_PX = 120;
const DEFAULT_MIN_FONT_PX = MIN_BUBBLE_FONT_PX;
const DEFAULT_MAX_FONT_PX = MAX_BUBBLE_FONT_PX;
const DEFAULT_LINE_HEIGHT = 1.18;
const COMPACT_CHECK_WIDTH_PX = 100;
const COMPACT_CHECK_FONT_PX = 14;
const COMPACT_GAIN_PX = 1.5;
const WRAP_GAIN_RATIO = 1.2;
const WRAP_GAIN_MIN_PX = 1.5;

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

const BUBBLE_BG_ALPHA = 0.82;
const BUBBLE_SHADOW_ALPHA = 0.65;

export function hexColorWithAlpha(hex: string, alpha: number): string {
  const a = Number.isFinite(alpha) ? Math.max(0, Math.min(1, alpha)) : 1;
  const clean = sanitizeColor(hex, "#ffffff");
  if (clean.length === 4) {
    const r = Number.parseInt(clean[1]! + clean[1]!, 16);
    const g = Number.parseInt(clean[2]! + clean[2]!, 16);
    const b = Number.parseInt(clean[3]! + clean[3]!, 16);
    return `rgba(${r}, ${g}, ${b}, ${a})`;
  }
  const r = Number.parseInt(clean.slice(1, 3), 16);
  const g = Number.parseInt(clean.slice(3, 5), 16);
  const b = Number.parseInt(clean.slice(5, 7), 16);
  return `rgba(${r}, ${g}, ${b}, ${a})`;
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

export function searchMaxFittingFontSize(
  minPx: number,
  maxPx: number,
  fits: (fontSizePx: number) => boolean,
  stepPx = 0.5
): number | null {
  const step = Number.isFinite(stepPx) && stepPx > 0 ? stepPx : 0.5;
  if (!Number.isFinite(minPx) || !Number.isFinite(maxPx) || maxPx < minPx) {
    return null;
  }
  const loStart = Math.ceil(minPx / step);
  const hiEnd = Math.floor(maxPx / step);
  if (hiEnd < loStart) return null;

  let loIdx = loStart;
  let hiIdx = hiEnd;
  let bestIdx = -1;
  while (loIdx <= hiIdx) {
    const midIdx = Math.floor((loIdx + hiIdx) / 2);
    const candidate = midIdx * step;
    if (fits(candidate)) {
      bestIdx = midIdx;
      loIdx = midIdx + 1;
    } else {
      hiIdx = midIdx - 1;
    }
  }
  return bestIdx >= 0 ? bestIdx * step : null;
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
  textEl: HTMLElement
): void {
  const base = readBaseBubbleRect(bubbleEl);
  if (base) {
    applyBubbleRectStyle(bubbleEl, base);
  }
  bubbleEl.style.padding = "";
  textEl.style.overflowWrap = "";
  textEl.style.wordBreak = "";
  textEl.style.lineHeight = "";

  const boxW = bubbleEl.clientWidth;
  const boxH = bubbleEl.clientHeight;
  if (boxW < 4 || boxH < 4) return;

  const fitsIn = (innerW: number, innerH: number) => (sizePx: number): boolean => {
    textEl.style.fontSize = `${sizePx}px`;
    return textEl.scrollWidth <= innerW + 1 && textEl.scrollHeight <= innerH + 1;
  };

  // Pass 1: Default padding & line-height with natural keep-all word wrapping.
  const { padX, padY } = measurePadding(bubbleEl);
  const innerW = Math.max(4, boxW - padX);
  const innerH = Math.max(4, boxH - padY);
  const maxPx = Math.min(MAX_BUBBLE_FONT_PX, Math.max(MIN_BUBBLE_FONT_PX, Math.floor(innerH)));
  const bestNormalKeepAll = searchMaxFittingFontSize(
    MIN_BUBBLE_FONT_PX,
    maxPx,
    fitsIn(innerW, innerH)
  );

  // Pass 2: Check compact padding & tighter line-height under keep-all for tight or narrow bubbles.
  let keepSize = bestNormalKeepAll;
  let keepCompact = false;
  if (
    bestNormalKeepAll === null ||
    bestNormalKeepAll < COMPACT_CHECK_FONT_PX ||
    boxW < COMPACT_CHECK_WIDTH_PX
  ) {
    bubbleEl.style.padding = "2px 4px";
    textEl.style.lineHeight = "1.14";
    const compactPad = measurePadding(bubbleEl);
    const cInnerW = Math.max(4, boxW - compactPad.padX);
    const cInnerH = Math.max(4, boxH - compactPad.padY);
    const cMaxPx = Math.min(MAX_BUBBLE_FONT_PX, Math.max(MIN_BUBBLE_FONT_PX, Math.floor(cInnerH)));
    const bestCompactKeepAll = searchMaxFittingFontSize(
      MIN_BUBBLE_FONT_PX,
      cMaxPx,
      fitsIn(cInnerW, cInnerH)
    );
    if (
      bestNormalKeepAll === null ||
      (bestCompactKeepAll !== null && bestCompactKeepAll >= bestNormalKeepAll + COMPACT_GAIN_PX)
    ) {
      keepSize = bestCompactKeepAll;
      keepCompact = true;
    } else {
      bubbleEl.style.padding = "";
      textEl.style.lineHeight = "";
    }
  }

  // Pass 3: Compare syllable-level wrapping while keeping punctuation groups (!!, ...) intact via break-word.
  const useCompactForWrap =
    keepCompact ||
    keepSize === null ||
    keepSize < COMPACT_CHECK_FONT_PX ||
    boxW < COMPACT_CHECK_WIDTH_PX;
  bubbleEl.style.padding = useCompactForWrap ? "2px 4px" : "";
  textEl.style.wordBreak = "normal";
  textEl.style.overflowWrap = "break-word";
  textEl.style.lineHeight = useCompactForWrap ? "1.12" : "1.18";
  const wrapPad = measurePadding(bubbleEl);
  const wrapInnerW = Math.max(4, boxW - wrapPad.padX);
  const wrapInnerH = Math.max(4, boxH - wrapPad.padY);
  const wrapMaxPx = Math.min(
    MAX_BUBBLE_FONT_PX,
    Math.max(MIN_BUBBLE_FONT_PX, Math.floor(wrapInnerH))
  );
  const bestWrap = searchMaxFittingFontSize(
    MIN_BUBBLE_FONT_PX,
    wrapMaxPx,
    fitsIn(wrapInnerW, wrapInnerH)
  );

  const preferWrap =
    keepSize === null ||
    (bestWrap !== null &&
      bestWrap >= keepSize * WRAP_GAIN_RATIO &&
      bestWrap >= keepSize + WRAP_GAIN_MIN_PX);

  if (preferWrap) {
    if (bestWrap !== null) {
      textEl.style.fontSize = `${bestWrap}px`;
      return;
    }
    // Pass 4: Extreme fallback only when break-word cannot fit even at 4px.
    textEl.style.overflowWrap = "anywhere";
    const anywhereBest = searchMaxFittingFontSize(
      MIN_BUBBLE_FONT_PX,
      wrapMaxPx,
      fitsIn(wrapInnerW, wrapInnerH)
    );
    textEl.style.fontSize = `${anywhereBest ?? MIN_BUBBLE_FONT_PX}px`;
    return;
  }

  bubbleEl.style.padding = keepCompact ? "2px 4px" : "";
  textEl.style.wordBreak = "";
  textEl.style.overflowWrap = "";
  textEl.style.lineHeight = keepCompact ? "1.14" : "";
  textEl.style.fontSize = `${keepSize}px`;
}

export function fitAllOverlayBubbles(overlay: HTMLElement): void {
  const bubbles = Array.from(overlay.querySelectorAll(".reader__translation-bubble"));
  for (const bubbleEl of bubbles) {
    if (!(bubbleEl instanceof HTMLElement)) continue;
    const textEl = bubbleEl.querySelector(".reader__translation-text");
    if (textEl instanceof HTMLElement) {
      fitBubbleElementText(bubbleEl, textEl);
    }
  }
}

export function clampAdjustedBubbleRect(
  rect: NormalizedRect,
  minSize = 0.025
): NormalizedRect {
  const minDim = Number.isFinite(minSize) && minSize > 0 ? Math.min(1, minSize) : 0.025;
  const rawW = Number.isFinite(rect.width) ? rect.width : minDim;
  const rawH = Number.isFinite(rect.height) ? rect.height : minDim;
  const width = Math.max(minDim, Math.min(1, rawW));
  const height = Math.max(minDim, Math.min(1, rawH));
  const rawX = Number.isFinite(rect.x) ? rect.x : 0;
  const rawY = Number.isFinite(rect.y) ? rect.y : 0;
  const x = Math.max(0, Math.min(1 - width, rawX));
  const y = Math.max(0, Math.min(1 - height, rawY));
  return { x, y, width, height };
}

export interface TranslationOverlayOptions {
  editable?: boolean;
  onBubbleChange?: (bubbleIndex: number, nextRect: NormalizedRect) => void;
}

export function renderTranslationOverlay(
  overlay: HTMLElement,
  translation: PageTranslationResult | null,
  status: TranslationStatus,
  errorMsg?: string,
  opts?: TranslationOverlayOptions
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

  const editable = opts?.editable === true;
  const onBubbleChange = opts?.onBubbleChange;
  const bubbles = translation?.bubbles ?? [];

  for (let bubbleIndex = 0; bubbleIndex < bubbles.length; bubbleIndex++) {
    const bubble = bubbles[bubbleIndex]!;
    const rect = normalizeBubbleRect(bubble);
    if (!rect) continue;
    const text = normalizeBubbleTranslationText(bubble.translation ?? "");
    if (!text) continue;

    const bg = sanitizeColor(bubble.backgroundColor, "#ffffff");
    const fg = sanitizeColor(bubble.textColor, "#111111");

    let hasMask = false;
    let maskImgEl: HTMLImageElement | null = null;
    if (
      typeof bubble.maskDataUrl === "string" &&
      bubble.maskDataUrl.startsWith("data:image/png;base64,") &&
      typeof bubble.maskX === "number" &&
      typeof bubble.maskY === "number" &&
      typeof bubble.maskWidth === "number" &&
      typeof bubble.maskHeight === "number"
    ) {
      const maskRect = normalizeBubbleRect({
        x: bubble.maskX,
        y: bubble.maskY,
        width: bubble.maskWidth,
        height: bubble.maskHeight,
      });
      if (maskRect) {
        const maskImg = document.createElement("img");
        maskImg.className = "reader__translation-mask";
        maskImg.src = bubble.maskDataUrl;
        maskImg.alt = "";
        maskImg.draggable = false;
        maskImg.setAttribute("aria-hidden", "true");
        maskImg.style.left = `${maskRect.x * 100}%`;
        maskImg.style.top = `${maskRect.y * 100}%`;
        maskImg.style.width = `${maskRect.width * 100}%`;
        maskImg.style.height = `${maskRect.height * 100}%`;
        overlay.append(maskImg);
        maskImgEl = maskImg;
        hasMask = true;
      }
    }

    const box = document.createElement("div");
    box.className = hasMask
      ? "reader__translation-bubble reader__translation-bubble--masked"
      : "reader__translation-bubble";
    if (editable) {
      box.classList.add("reader__translation-bubble--editable");
    }
    box.dataset.baseX = String(rect.x);
    box.dataset.baseY = String(rect.y);
    box.dataset.baseW = String(rect.width);
    box.dataset.baseH = String(rect.height);
    applyBubbleRectStyle(box, rect);
    box.style.backgroundColor = hexColorWithAlpha(bg, BUBBLE_BG_ALPHA);
    if (!hasMask) {
      box.style.boxShadow = `0 0 4px 2px ${hexColorWithAlpha(bg, BUBBLE_SHADOW_ALPHA)}`;
    }
    box.style.color = fg;
    if (bubble.source) {
      box.dataset.source = bubble.source;
      box.title = bubble.source;
    }

    const span = document.createElement("span");
    span.className = "reader__translation-text";
    span.textContent = text;
    box.append(span);

    if (editable) {
      const handle = document.createElement("span");
      handle.className = "reader__translation-resize-handle";
      handle.setAttribute("aria-hidden", "true");
      box.append(handle);

      const getCurrentRect = (): NormalizedRect =>
        readBaseBubbleRect(box) ?? { ...rect };

      const commitRect = (nextRect: NormalizedRect): void => {
        box.dataset.baseX = String(nextRect.x);
        box.dataset.baseY = String(nextRect.y);
        box.dataset.baseW = String(nextRect.width);
        box.dataset.baseH = String(nextRect.height);
        applyBubbleRectStyle(box, nextRect);
      };

      let activeMode: "move" | "resize" | null = null;
      let activePointerId: number | null = null;
      let startClientX = 0;
      let startClientY = 0;
      let startRect: NormalizedRect = { ...rect };
      let latestRect: NormalizedRect = { ...rect };
      let didMutate = false;

      const startDrag = (mode: "move" | "resize", e: PointerEvent, targetEl: HTMLElement): void => {
        if (e.button !== 0) return;
        e.preventDefault();
        e.stopPropagation();
        activeMode = mode;
        activePointerId = e.pointerId;
        startClientX = e.clientX;
        startClientY = e.clientY;
        startRect = getCurrentRect();
        latestRect = { ...startRect };
        didMutate = false;
        box.classList.add("reader__translation-bubble--dragging");
        try {
          targetEl.setPointerCapture(e.pointerId);
        } catch {
          // Synthetic test environments may omit setPointerCapture.
        }
      };

      const onDragMove = (e: PointerEvent): void => {
        if (!activeMode || e.pointerId !== activePointerId) return;
        const ovW = overlay.clientWidth;
        const ovH = overlay.clientHeight;
        if (ovW <= 0 || ovH <= 0) return;
        e.preventDefault();
        e.stopPropagation();
        const dx = (e.clientX - startClientX) / ovW;
        const dy = (e.clientY - startClientY) / ovH;
        if (Math.abs(e.clientX - startClientX) >= 1 || Math.abs(e.clientY - startClientY) >= 1) {
          didMutate = true;
          if (maskImgEl) {
            maskImgEl.hidden = true;
          }
        }
        if (activeMode === "move") {
          latestRect = clampAdjustedBubbleRect({
            x: startRect.x + dx,
            y: startRect.y + dy,
            width: startRect.width,
            height: startRect.height,
          });
          commitRect(latestRect);
        } else {
          const maxW = 1 - startRect.x;
          const maxH = 1 - startRect.y;
          latestRect = clampAdjustedBubbleRect({
            x: startRect.x,
            y: startRect.y,
            width: Math.min(maxW, Math.max(0.025, startRect.width + dx)),
            height: Math.min(maxH, Math.max(0.025, startRect.height + dy)),
          });
          commitRect(latestRect);
          fitBubbleElementText(box, span);
        }
      };

      const endDrag = (e: PointerEvent): void => {
        if (!activeMode || e.pointerId !== activePointerId) return;
        e.preventDefault();
        e.stopPropagation();
        const changed = didMutate;
        activeMode = null;
        activePointerId = null;
        box.classList.remove("reader__translation-bubble--dragging");
        if (changed && onBubbleChange) {
          onBubbleChange(bubbleIndex, latestRect);
        }
      };

      box.addEventListener("pointerdown", (e) => {
        if (e.target === handle) return;
        startDrag("move", e, box);
      });
      box.addEventListener("pointermove", onDragMove);
      box.addEventListener("pointerup", endDrag);
      box.addEventListener("pointercancel", endDrag);
      box.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
      });

      handle.addEventListener("pointerdown", (e) => {
        startDrag("resize", e, handle);
      });
      handle.addEventListener("pointermove", onDragMove);
      handle.addEventListener("pointerup", endDrag);
      handle.addEventListener("pointercancel", endDrag);
      handle.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
      });
    }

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
