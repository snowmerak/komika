import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, existsSync, writeFileSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { createRequire } from "node:module";

const __dirname = dirname(fileURLToPath(import.meta.url));
const frontendRoot = join(__dirname, "..");
const srcFile = join(frontendRoot, "src", "viewer.ts");
const upscaleSrc = join(frontendRoot, "src", "upscale.ts");
const xbrzSrc = join(frontendRoot, "src", "xbrz.ts");
const translationSrc = join(frontendRoot, "src", "translation.ts");
const require = createRequire(import.meta.url);

function resolveTsc() {
  try {
    return require.resolve("typescript/bin/tsc");
  } catch {
    return join(frontendRoot, "node_modules", "typescript", "bin", "tsc");
  }
}

const outDir = mkdtempSync(join(tmpdir(), "komika-viewer-"));

try {
  const tsc = resolveTsc();
  const args = [
    srcFile,
    upscaleSrc,
    xbrzSrc,
    translationSrc,
    "--target",
    "ES2020",
    "--module",
    "ES2020",
    "--moduleResolution",
    "node",
    "--lib",
    "DOM,ES2020",
    "--strict",
    "--skipLibCheck",
    "--outDir",
    outDir,
  ];
  const result = spawnSync(process.execPath, [tsc, ...args], {
    encoding: "utf8",
    cwd: frontendRoot,
  });
  if (result.status !== 0) {
    console.error(result.stdout);
    console.error(result.stderr);
    throw new Error(`tsc failed with status ${result.status}`);
  }
  // tsc may emit extensionless relative imports; Node ESM needs the .js suffix.
  const upscaleJsPath = join(outDir, "upscale.js");
  if (existsSync(upscaleJsPath)) {
    const js = readFileSync(upscaleJsPath, "utf8");
    writeFileSync(
      upscaleJsPath,
      js.replace(/from\s+["']\.\/xbrz["']/g, 'from "./xbrz.js"')
    );
  }
  const outFile = join(outDir, "viewer.js");
  if (!existsSync(outFile)) {
    throw new Error(`compiled output missing: ${outFile}`);
  }
  // Ensure Node treats compiled output as ESM (temp dir has no package.json).
  writeFileSync(join(outDir, "package.json"), JSON.stringify({ type: "module" }));
  const mod = await import(pathToFileURL(outFile).href);

  // ImageData is DOM-only; polyfill for pure Lanczos tests in Node.
  if (typeof globalThis.ImageData === "undefined") {
    globalThis.ImageData = class ImageData {
      constructor(data, width, height) {
        if (typeof data === "number") {
          this.width = data;
          this.height = width;
          this.data = new Uint8ClampedArray(data * width * 4);
        } else {
          this.data = data;
          this.width = width;
          this.height = height ?? data.length / (4 * width);
        }
      }
    };
  }

  const upscaleOut = join(outDir, "upscale.js");
  if (!existsSync(upscaleOut)) {
    throw new Error(`compiled output missing: ${upscaleOut}`);
  }
  const upscale = await import(pathToFileURL(upscaleOut).href);
  const translationOut = join(outDir, "translation.js");
  if (!existsSync(translationOut)) {
    throw new Error(`compiled output missing: ${translationOut}`);
  }
  const translation = await import(pathToFileURL(translationOut).href);

  const {
    loadViewPreferences,
    saveViewPreferences,
    clampZoom,
    computeBaseScale,
    isPageWithinRadius,
    clampPan,
    spreadForPage,
    cacheIndices,
    nextPageLoadQueueIndex,
    orderPageLoadIndices,
    mediaKindForMime,
  isMeaningfulVideoProgress,
  accumulateVideoProgress,
  decideStallWatchdog,
  toggleDetailsOpen,
  shouldAutoResumeVideo,
  isUserIntentionalPause,
  shouldClickToPlayVideo,
  shouldHardKickPlaybackOnDiagnosticsClose,
  shouldRemountCachedMedia,
  shouldReviveVideoAfterEnded,
  beginEndedRevive,
  applyVideoPlaybackChrome,
  captureVideoPlaybackChrome,
  shouldSoftLoopAfterEnded,
    mediaPlaybackFallbackMessage,
    shouldLoadMediaDelivery,
    shouldRetainCachedMedia,
    shouldKeepWebtoonDomMedia,
    releaseHtmlMediaElement,
    VIEW_PREFERENCES_KEY,
  } = mod;

  assert.equal(isPageWithinRadius(8, 10, 2), true);
  assert.equal(isPageWithinRadius(12, 10, 2), true);
  assert.equal(isPageWithinRadius(13, 10, 2), false);
  assert.equal(isPageWithinRadius(10, 10, -1), false);

  const {
    shouldUpscaleHQ,
    clampTileDest,
    lanczosScaleRegion,
    noHaloScaleRegion,
    xbrzScale,
    pickXbrzFactor,
    scaleRegionForRendering,
    HQ_MAX_TILE_PIXELS,
    HQ_MAX_TILE_SIDE,
  } = upscale;

  // --- fit / stretch ---
  const stage = { width: 800, height: 600 };
  const large = { width: 1600, height: 900 };
  const small = { width: 200, height: 100 };

  assert.equal(
    computeBaseScale(stage, large, "fitWindow", false),
    Math.min(800 / 1600, 600 / 900)
  );
  assert.equal(computeBaseScale(stage, large, "fitWidth", false), 800 / 1600);
  assert.equal(computeBaseScale(stage, large, "fitHeight", false), 600 / 900);
  assert.equal(computeBaseScale(stage, large, "original", false), 1);
  assert.equal(
    computeBaseScale(stage, large, "doubleLTR", false),
    Math.min(800 / 1600, 600 / 900)
  );
  assert.equal(computeBaseScale(stage, large, "webtoon", false), 800 / 1600);

  // stretchSmall=false caps automatic fit at 1
  assert.equal(computeBaseScale(stage, small, "fitWindow", false), 1);
  assert.equal(computeBaseScale(stage, small, "fitWidth", false), 1);
  // stretchSmall=true allows upscale
  assert.equal(computeBaseScale(stage, small, "fitWindow", true), Math.min(800 / 200, 600 / 100));
  assert.equal(computeBaseScale(stage, small, "fitWidth", true), 800 / 200);
  // original always 1 even with stretch
  assert.equal(computeBaseScale(stage, small, "original", true), 1);

  // --- zoom / pan clamps ---
  assert.equal(clampZoom(10), 25);
  assert.equal(clampZoom(1000), 800);
  assert.equal(clampZoom(150), 150);
  assert.equal(clampZoom(250, 200), 200);
  assert.equal(clampZoom(Number.NaN), 100);

  // Fitting content: pan forced to 0
  assert.deepEqual(
    clampPan({ width: 800, height: 600 }, { width: 400, height: 300 }, 50, -20),
    { x: 0, y: 0 }
  );
  // Overflow: half overflow bounds
  assert.deepEqual(
    clampPan({ width: 100, height: 100 }, { width: 200, height: 300 }, 1000, -1000),
    { x: 50, y: -100 }
  );
  assert.deepEqual(
    clampPan({ width: 100, height: 100 }, { width: 200, height: 300 }, -1000, 1000),
    { x: -50, y: 100 }
  );

  // --- spreads / page normalization ---
  assert.deepEqual(spreadForPage(0, 5, "doubleLTR"), [0, 1]);
  assert.deepEqual(spreadForPage(1, 5, "doubleLTR"), [0, 1]);
  assert.deepEqual(spreadForPage(2, 5, "doubleLTR"), [2, 3]);
  assert.deepEqual(spreadForPage(3, 5, "doubleLTR"), [2, 3]);
  assert.deepEqual(spreadForPage(4, 5, "doubleLTR"), [4]);
  assert.deepEqual(spreadForPage(4, 5, "doubleRTL"), [4]);
  assert.deepEqual(spreadForPage(2, 5, "doubleRTL"), [3, 2]);
  assert.deepEqual(spreadForPage(0, 5, "doubleRTL"), [1, 0]);
  assert.deepEqual(spreadForPage(0, 0, "doubleLTR"), []);
  assert.deepEqual(spreadForPage(99, 5, "doubleLTR"), [4]);

  // --- cache boundaries ---
  assert.deepEqual([...cacheIndices(0, 0, "fitWindow")].sort((a, b) => a - b), []);
  assert.deepEqual(
    [...cacheIndices(15, 30, "fitWindow")].sort((a, b) => a - b),
    Array.from({ length: 21 }, (_, i) => i + 5)
  );
  assert.deepEqual([...cacheIndices(0, 5, "fitWidth")].sort((a, b) => a - b), [0, 1, 2, 3, 4]);
  assert.deepEqual([...cacheIndices(4, 5, "original")].sort((a, b) => a - b), [0, 1, 2, 3, 4]);
  // webtoon active±10
  assert.deepEqual(
    [...cacheIndices(15, 30, "webtoon")].sort((a, b) => a - b),
    Array.from({ length: 21 }, (_, i) => i + 5)
  );
  assert.deepEqual([...cacheIndices(0, 3, "webtoon")].sort((a, b) => a - b), [0, 1, 2]);
  // double: complete spreads intersecting current page ±10
  assert.deepEqual(
    [...cacheIndices(10, 30, "doubleLTR")].sort((a, b) => a - b),
    Array.from({ length: 22 }, (_, i) => i)
  );
  assert.deepEqual(
    [...cacheIndices(0, 30, "doubleRTL")].sort((a, b) => a - b),
    Array.from({ length: 12 }, (_, i) => i)
  );

  // --- page load ordering ---
  assert.deepEqual(orderPageLoadIndices([1, 2, 3], 2, new Set([2])), [2, 1, 3]);
  assert.deepEqual(
    orderPageLoadIndices([0, 1, 2, 3, 4], 2, new Set([1, 2])),
    [2, 1, 3, 0, 4]
  );
  assert.deepEqual(orderPageLoadIndices([], 2, new Set()), []);
  assert.deepEqual(orderPageLoadIndices([2, 1, 2, 3, 1], 2, new Set([2])), [2, 1, 3]);

  // Background preload leaves a slot available for newly visible work.
  assert.equal(nextPageLoadQueueIndex([{ priority: "background" }], 0, 2), 0);
  assert.equal(nextPageLoadQueueIndex([{ priority: "background" }], 1, 2), -1);
  assert.equal(
    nextPageLoadQueueIndex(
      [{ priority: "background" }, { priority: "visible" }],
      1,
      2
    ),
    1
  );
  assert.equal(nextPageLoadQueueIndex([{ priority: "visible" }], 2, 2), -1);

  // --- Storage cases ---
  function makeStorage(initial = {}) {
    const map = new Map(Object.entries(initial));
    return {
      getItem(key) {
        return map.has(key) ? map.get(key) : null;
      },
      setItem(key, value) {
        map.set(key, String(value));
      },
      removeItem(key) {
        map.delete(key);
      },
      clear() {
        map.clear();
      },
      key(i) {
        return [...map.keys()][i] ?? null;
      },
      get length() {
        return map.size;
      },
      _map: map,
    };
  }

  // invalid JSON
  {
    const s = makeStorage({ [VIEW_PREFERENCES_KEY]: "{not json" });
    const prefs = loadViewPreferences(s);
    assert.deepEqual(prefs, {
      mode: "fitWindow",
      stretchSmall: false,
      imageRendering: "smooth",
    });
    assert.equal(s.getItem(VIEW_PREFERENCES_KEY), JSON.stringify(prefs));
  }

  // unknown mode
  {
    const s = makeStorage({
      [VIEW_PREFERENCES_KEY]: JSON.stringify({ mode: "nope", stretchSmall: true }),
    });
    const prefs = loadViewPreferences(s);
    assert.deepEqual(prefs, {
      mode: "fitWindow",
      stretchSmall: true,
      imageRendering: "smooth",
    });
  }

  // mixed valid/invalid fields
  {
    const s = makeStorage({
      [VIEW_PREFERENCES_KEY]: JSON.stringify({ mode: "webtoon", stretchSmall: "yes", extra: 1 }),
    });
    const prefs = loadViewPreferences(s);
    assert.deepEqual(prefs, {
      mode: "webtoon",
      stretchSmall: false,
      imageRendering: "smooth",
    });
  }

  // throwing getItem
  {
    const s = {
      getItem() {
        throw new Error("blocked");
      },
      setItem() {},
    };
    assert.deepEqual(loadViewPreferences(s), {
      mode: "fitWindow",
      stretchSmall: false,
      imageRendering: "smooth",
    });
  }

  // throwing setItem
  {
    const s = {
      getItem() {
        return null;
      },
      setItem() {
        throw new Error("quota");
      },
    };
    // should not throw
    saveViewPreferences(s, {
      mode: "fitWidth",
      stretchSmall: true,
      imageRendering: "pixelated",
    });
  }

  // normalized writeback on valid load still rewrites when extra keys present
  {
    const s = makeStorage({
      [VIEW_PREFERENCES_KEY]: JSON.stringify({
        mode: "fitHeight",
        stretchSmall: true,
        imageRendering: "pixelated",
        junk: true,
      }),
    });
    const prefs = loadViewPreferences(s);
    assert.deepEqual(prefs, {
      mode: "fitHeight",
      stretchSmall: true,
      imageRendering: "pixelated",
    });
    assert.equal(s.getItem(VIEW_PREFERENCES_KEY), JSON.stringify(prefs));
  }

  // empty storage returns defaults without write requirement
  {
    const s = makeStorage();
    const prefs = loadViewPreferences(s);
    assert.deepEqual(prefs, {
      mode: "fitWindow",
      stretchSmall: false,
      imageRendering: "smooth",
    });
  }

  // legacy 2-field prefs normalize to smooth imageRendering and rewrite
  {
    const s = makeStorage({
      [VIEW_PREFERENCES_KEY]: JSON.stringify({ mode: "fitWidth", stretchSmall: true }),
    });
    const prefs = loadViewPreferences(s);
    assert.deepEqual(prefs, {
      mode: "fitWidth",
      stretchSmall: true,
      imageRendering: "smooth",
    });
    assert.equal(s.getItem(VIEW_PREFERENCES_KEY), JSON.stringify(prefs));
  }

  // invalid imageRendering falls back to smooth
  {
    const s = makeStorage({
      [VIEW_PREFERENCES_KEY]: JSON.stringify({
        mode: "original",
        stretchSmall: false,
        imageRendering: "crisp",
      }),
    });
    const prefs = loadViewPreferences(s);
    assert.deepEqual(prefs, {
      mode: "original",
      stretchSmall: false,
      imageRendering: "smooth",
    });
  }

  // highQuality imageRendering roundtrip
  {
    const s = makeStorage();
    saveViewPreferences(s, {
      mode: "fitWindow",
      stretchSmall: false,
      imageRendering: "highQuality",
    });
    const prefs = loadViewPreferences(s);
    assert.deepEqual(prefs, {
      mode: "fitWindow",
      stretchSmall: false,
      imageRendering: "highQuality",
    });
    assert.equal(s.getItem(VIEW_PREFERENCES_KEY), JSON.stringify(prefs));
  }

  // noHalo / xbrz imageRendering roundtrip
  for (const mode of ["noHalo", "xbrz"]) {
    const s = makeStorage();
    saveViewPreferences(s, {
      mode: "fitWindow",
      stretchSmall: false,
      imageRendering: mode,
    });
    const prefs = loadViewPreferences(s);
    assert.deepEqual(prefs, {
      mode: "fitWindow",
      stretchSmall: false,
      imageRendering: mode,
    });
    assert.equal(s.getItem(VIEW_PREFERENCES_KEY), JSON.stringify(prefs));
  }

  // --- upscale pure ---
  assert.equal(shouldUpscaleHQ(1, 1), false);
  assert.equal(shouldUpscaleHQ(2, 2), true);

  {
    const capped = clampTileDest(10000, 10000);
    assert.equal(capped.capped, true);
    assert.ok(capped.w <= HQ_MAX_TILE_SIDE);
    assert.ok(capped.h <= HQ_MAX_TILE_SIDE);
    assert.ok(capped.w * capped.h <= HQ_MAX_TILE_PIXELS);
  }

  // 4×4 solid red → 4×4; center pixel R within ±1 of 255
  {
    const w = 4;
    const h = 4;
    const data = new Uint8ClampedArray(w * h * 4);
    for (let i = 0; i < w * h; i++) {
      data[i * 4] = 255;
      data[i * 4 + 1] = 0;
      data[i * 4 + 2] = 0;
      data[i * 4 + 3] = 255;
    }
    const out = lanczosScaleRegion({ data, width: w, height: h }, { x: 0, y: 0, w: 4, h: 4 }, 4, 4);
    assert.equal(out.width, 4);
    assert.equal(out.height, 4);
    const cx = 2;
    const cy = 2;
    const r = out.data[(cy * 4 + cx) * 4];
    assert.ok(Math.abs(r - 255) <= 1, `center R expected ~255, got ${r}`);
  }

  // 2×2 → 4×4 upscale without throw
  {
    const data = new Uint8ClampedArray(2 * 2 * 4);
    for (let i = 0; i < 4; i++) {
      data[i * 4] = 128;
      data[i * 4 + 1] = 64;
      data[i * 4 + 2] = 32;
      data[i * 4 + 3] = 255;
    }
    const out = lanczosScaleRegion({ data, width: 2, height: 2 }, { x: 0, y: 0, w: 2, h: 2 }, 4, 4);
    assert.equal(out.width, 4);
    assert.equal(out.height, 4);
    assert.equal(out.data.length, 4 * 4 * 4);
  }

  // Region crop: 4×4 source, region {1,1,2,2} → dest 2×2
  {
    const data = new Uint8ClampedArray(4 * 4 * 4);
    for (let y = 0; y < 4; y++) {
      for (let x = 0; x < 4; x++) {
        const i = (y * 4 + x) * 4;
        data[i] = x * 40;
        data[i + 1] = y * 40;
        data[i + 2] = 10;
        data[i + 3] = 255;
      }
    }
    const out = lanczosScaleRegion(
      { data, width: 4, height: 4 },
      { x: 1, y: 1, w: 2, h: 2 },
      2,
      2
    );
    assert.equal(out.width, 2);
    assert.equal(out.height, 2);
  }

  // --- NoHalo / xBRZ pure ---
  {
    const data = new Uint8ClampedArray(4 * 4 * 4);
    for (let i = 0; i < 16; i++) {
      data[i * 4] = 200;
      data[i * 4 + 1] = 10;
      data[i * 4 + 2] = 20;
      data[i * 4 + 3] = 255;
    }
    const out = noHaloScaleRegion({ data, width: 4, height: 4 }, { x: 0, y: 0, w: 4, h: 4 }, 8, 8);
    assert.equal(out.width, 8);
    assert.equal(out.height, 8);
  }
  assert.equal(pickXbrzFactor(1, 1), null);
  assert.equal(pickXbrzFactor(2, 2), 2);
  assert.equal(pickXbrzFactor(5.4, 5.4), 5);
  assert.equal(pickXbrzFactor(9, 9), 6);
  {
    const data = new Uint8ClampedArray(2 * 2 * 4);
    for (let i = 0; i < 4; i++) {
      data[i * 4] = 40;
      data[i * 4 + 1] = 50;
      data[i * 4 + 2] = 60;
      data[i * 4 + 3] = 255;
    }
    const out = xbrzScale({ data, width: 2, height: 2 }, 2);
    assert.equal(out.width, 4);
    assert.equal(out.height, 4);
    assert.equal(out.data.length, 64);
    // solid fill must stay uniform (no spurious edge blends)
    for (let i = 0; i < 16; i++) {
      assert.equal(out.data[i * 4], 40);
      assert.equal(out.data[i * 4 + 1], 50);
      assert.equal(out.data[i * 4 + 2], 60);
    }
    assert.throws(() => xbrzScale({ data, width: 2, height: 2 }, 7), /factor must be 2\.\.6/);
  }
  {
    // Plan-fixed distance: pure red vs pure blue is large; near-equal greens are < 96.
    const xbrzOut = join(outDir, "xbrz.js");
    const xbrzMod = await import(pathToFileURL(xbrzOut).href);
    const red = { r: 255, g: 0, b: 0, a: 255 };
    const blue = { r: 0, g: 0, b: 255, a: 255 };
    const g1 = { r: 10, g: 200, b: 10, a: 255 };
    const g2 = { r: 12, g: 201, b: 11, a: 255 };
    assert.ok(xbrzMod.xbrzDist(red, blue) > 96);
    assert.equal(xbrzMod.xbrzEqual(red, blue), false);
    assert.equal(xbrzMod.xbrzEqual(g1, g2), true);
    // dist formula shape: 48*|Δy|+7*|Δu|+6*|Δv|
    const y1 = 0.299 * 255;
    const y2 = 0.114 * 255;
    const u1 = (0 - y1) * 0.565;
    const u2 = (255 - y2) * 0.565;
    const v1 = (255 - y1) * 0.713;
    const v2 = (0 - y2) * 0.713;
    const expected = 48 * Math.abs(y1 - y2) + 7 * Math.abs(u1 - u2) + 6 * Math.abs(v1 - v2);
    assert.ok(Math.abs(xbrzMod.xbrzDist(red, blue) - expected) < 1e-6);
  }
  {
    // Thin horizontal black line on white 3×3 — after 2× the black band must
    // remain contiguous (feature preservation). Axis-aligned hard edges may
    // stay 0/255; that is acceptable for xBRZ.
    const W = [255, 255, 255, 255];
    const K = [0, 0, 0, 255];
    const px = (row) => row.flatMap((c) => c);
    const data = new Uint8ClampedArray(
      px([
        [...W, ...W, ...W],
        [...K, ...K, ...K],
        [...W, ...W, ...W],
      ])
    );
    const out = xbrzScale({ data, width: 3, height: 3 }, 2);
    assert.equal(out.width, 6);
    assert.equal(out.height, 6);
    const at = (x, y) => {
      const i = (y * 6 + x) * 4;
      return [out.data[i], out.data[i + 1], out.data[i + 2]];
    };
    // Source row y=1 maps to out rows 2–3; both should stay near-black across x.
    for (const y of [2, 3]) {
      for (const x of [0, 1, 2, 3, 4, 5]) {
        const p = at(x, y);
        assert.ok(
          p[0] < 40 && p[1] < 40 && p[2] < 40,
          `thin line broken at (${x},${y}): ${p}`
        );
      }
    }
    // White rows above/below must stay near-white (no line thickening into them
    // enough to turn a full white row black).
    for (const y of [0, 5]) {
      for (const x of [0, 1, 2, 3, 4, 5]) {
        const p = at(x, y);
        assert.ok(
          p[0] > 200 && p[1] > 200 && p[2] > 200,
          `line thickened into white at (${x},${y}): ${p}`
        );
      }
    }
  }
  {
    // 3×3 diagonal black line on white. Blends land on white neighbors of the
    // diagonal (not always on the black centers). Keep black centers black and
    // require at least one non-binary sample on the white side of an edge.
    const W = [255, 255, 255, 255];
    const K = [0, 0, 0, 255];
    const px = (row) => row.flatMap((c) => c);
    const data = new Uint8ClampedArray(
      px([
        [...K, ...W, ...W],
        [...W, ...K, ...W],
        [...W, ...W, ...K],
      ])
    );
    const out = xbrzScale({ data, width: 3, height: 3 }, 2);
    assert.equal(out.width, 6);
    assert.equal(out.height, 6);
    const at = (x, y) => {
      const i = (y * 6 + x) * 4;
      return out.data[i];
    };
    // Centers of the three black source pixels (each maps to a 2×2 block).
    assert.equal(at(0, 0), 0, "diag black (0,0) erased");
    assert.equal(at(2, 2), 0, "diag black (1,1) erased");
    assert.equal(at(4, 4), 0, "diag black (2,2) erased");
    // Collect samples around the middle diagonal step (source 1,1 and its
    // white neighbors' 2× blocks).
    const samples = [];
    for (const [x, y] of [
      // white source (1,0) block → out y 0–1, x 2–3
      [2, 0],
      [3, 0],
      [2, 1],
      [3, 1],
      // white source (2,1) block → out y 2–3, x 4–5
      [4, 2],
      [5, 2],
      [4, 3],
      [5, 3],
      // white source (0,1) block → out y 2–3, x 0–1
      [0, 2],
      [1, 2],
      [0, 3],
      [1, 3],
      // interior of middle black 2×2 (should stay black-ish)
      [2, 2],
      [3, 2],
      [2, 3],
      [3, 3],
    ]) {
      samples.push(at(x, y));
    }
    const hasMid = samples.some((r) => r > 0 && r < 255);
    assert.ok(hasMid, `diagonal 2× matrix should produce edge blends, samples=${samples}`);
  }
  {
    const data = new Uint8ClampedArray(2 * 2 * 4);
    for (let i = 0; i < 4; i++) {
      data[i * 4] = 128;
      data[i * 4 + 1] = 64;
      data[i * 4 + 2] = 32;
      data[i * 4 + 3] = 255;
    }
    const out = scaleRegionForRendering(
      "highQuality",
      { data, width: 2, height: 2 },
      { x: 0, y: 0, w: 2, h: 2 },
      4,
      4
    );
    assert.equal(out.width, 4);
    assert.equal(out.height, 4);
  }

  // --- mediaKindForMime ---
  assert.equal(mediaKindForMime("image/gif"), "image");
  assert.equal(mediaKindForMime("image/png"), "image");
  assert.equal(mediaKindForMime("IMAGE/JPEG"), "image");
  assert.equal(mediaKindForMime("video/webm"), "video");
  assert.equal(mediaKindForMime("video/mp4"), "video");
  assert.equal(mediaKindForMime("video/quicktime"), "video");
  assert.equal(mediaKindForMime("audio/mpeg"), "audio");
  assert.equal(mediaKindForMime("audio/mp4"), "audio");
  assert.equal(mediaKindForMime("audio/aac"), "audio");
  assert.equal(mediaKindForMime("audio/ogg"), "audio");
  assert.equal(mediaKindForMime("audio/opus"), "audio");
  assert.equal(mediaKindForMime("audio/wav"), "audio");
  assert.equal(mediaKindForMime("application/pdf"), "pdf");
  assert.equal(mediaKindForMime("text/markdown"), "markdown");
  assert.equal(mediaKindForMime("text/x-markdown"), "markdown");
  assert.equal(mediaKindForMime("audio/flac"), null);
  assert.equal(mediaKindForMime("video/x-msvideo"), null);
  assert.equal(mediaKindForMime("application/octet-stream"), null);
  assert.equal(mediaKindForMime(""), null);

  // --- mediaPlaybackFallbackMessage ---
  assert.match(
    mediaPlaybackFallbackMessage(new Error("ffmpeg not found on PATH"), "video"),
    /gstreamer1\.0-libav|ffmpeg/
  );
  assert.match(
    mediaPlaybackFallbackMessage(new Error("ffmpeg not found on PATH"), "audio"),
    /gstreamer1\.0-libav|ffmpeg/
  );
  assert.match(
    mediaPlaybackFallbackMessage(null, "video"),
    /gstreamer1\.0-libav|not supported/
  );
  assert.equal(
    mediaPlaybackFallbackMessage(new Error("boom"), "audio"),
    "boom"
  );

  // --- shouldLoadMediaDelivery ---
  // small RPC images may prefetch offscreen
  assert.equal(shouldLoadMediaDelivery("rpc", "image", 2, new Set([0])), true);
  // stream images require visibility
  assert.equal(shouldLoadMediaDelivery("stream", "image", 2, new Set([0])), false);
  assert.equal(shouldLoadMediaDelivery("stream", "image", 0, new Set([0])), true);
  // videos require visibility regardless of delivery
  assert.equal(shouldLoadMediaDelivery("rpc", "video", 2, new Set([0])), false);
  assert.equal(shouldLoadMediaDelivery("stream", "video", 2, new Set([0, 1])), false);
  assert.equal(shouldLoadMediaDelivery("rpc", "video", 1, new Set([0, 1])), true);
  assert.equal(shouldLoadMediaDelivery("stream", "video", 1, new Set([0, 1])), true);
  // audio requires visibility regardless of delivery
  assert.equal(shouldLoadMediaDelivery("rpc", "audio", 2, new Set([0])), false);
  assert.equal(shouldLoadMediaDelivery("stream", "audio", 2, new Set([0, 1])), false);
  assert.equal(shouldLoadMediaDelivery("rpc", "audio", 1, new Set([0, 1])), true);
  assert.equal(shouldLoadMediaDelivery("stream", "audio", 1, new Set([0, 1])), true);
  // markdown follows image-like prefetch for rpc
  assert.equal(shouldLoadMediaDelivery("rpc", "markdown", 2, new Set([0])), true);
  assert.equal(shouldLoadMediaDelivery("stream", "markdown", 2, new Set([0])), false);
  assert.equal(shouldLoadMediaDelivery("stream", "markdown", 0, new Set([0])), true);
  // pdf follows image-like prefetch (shared document; neighbors needed for scroll)
  assert.equal(shouldLoadMediaDelivery("rpc", "pdf", 2, new Set([0])), true);
  assert.equal(shouldLoadMediaDelivery("stream", "pdf", 2, new Set([0])), true);
  assert.equal(shouldLoadMediaDelivery("rpc", "pdf", 0, new Set([0])), true);
  assert.equal(shouldLoadMediaDelivery("stream", "pdf", 1, new Set([0, 1])), true);
  // unknown kind never loads
  assert.equal(shouldLoadMediaDelivery("rpc", null, 0, new Set([0])), false);

  // --- shouldRetainCachedMedia / shouldKeepWebtoonDomMedia ---
  {
    const keep = cacheIndices(5, 20, "webtoon"); // 0..15
    const visible = new Set([5]);
    // PDF neighbors stay in the cache window even when only active is "visible".
    assert.equal(shouldRetainCachedMedia("pdf", "rpc", 4, keep, visible), true);
    assert.equal(shouldRetainCachedMedia("pdf", "rpc", 5, keep, visible), true);
    assert.equal(shouldRetainCachedMedia("pdf", "rpc", 6, keep, visible), true);
    assert.equal(shouldRetainCachedMedia("pdf", "stream", 4, keep, visible), true);
    assert.equal(shouldRetainCachedMedia("pdf", "rpc", 16, keep, visible), false);
    // video/audio still visible-only
    assert.equal(shouldRetainCachedMedia("video", "rpc", 4, keep, visible), false);
    assert.equal(shouldRetainCachedMedia("audio", "stream", 5, keep, visible), true);
    // non-PDF streams visible-only; images follow keep
    assert.equal(shouldRetainCachedMedia("image", "stream", 4, keep, visible), false);
    assert.equal(shouldRetainCachedMedia("image", "rpc", 4, keep, visible), true);

    // Webtoon DOM: PDF/image neighbors mount; video only while active.
    assert.equal(shouldKeepWebtoonDomMedia("pdf", 4, 5, keep, true), true);
    assert.equal(shouldKeepWebtoonDomMedia("pdf", 6, 5, keep, true), true);
    assert.equal(shouldKeepWebtoonDomMedia("video", 4, 5, keep, true), false);
    assert.equal(shouldKeepWebtoonDomMedia("video", 5, 5, keep, true), true);
    assert.equal(shouldKeepWebtoonDomMedia("pdf", 5, 5, keep, false), false);
  }

  // --- webtoon PDF load→trim→DOM lifecycle at N / N+1 boundary ---
  {
    const pageCount = 30;
    // setActive(N): loadPages(cacheIndices(N), visible={N})
    const activeN = 15;
    const visibleN = new Set([activeN]);
    const windowN = [...cacheIndices(activeN, pageCount, "webtoon")];
    const loadN = windowN.filter((i) => shouldLoadMediaDelivery("rpc", "pdf", i, visibleN));
    assert.deepEqual(
      loadN.sort((a, b) => a - b),
      Array.from({ length: 21 }, (_, i) => i + 5)
    );

    // nearObserver also passes empty visible — PDF must still prefetch.
    const nearLoad = windowN.filter((i) => shouldLoadMediaDelivery("stream", "pdf", i, new Set()));
    assert.deepEqual(
      nearLoad.sort((a, b) => a - b),
      Array.from({ length: 21 }, (_, i) => i + 5)
    );

    // Simulate pageCache after loads, then trimCache(active=N, visible={N}).
    const cache = new Map(
      loadN.map((i) => [i, { kind: "pdf", delivery: "rpc" }])
    );
    const keepN = cacheIndices(activeN, pageCount, "webtoon");
    for (const key of [...cache.keys()]) {
      const c = cache.get(key);
      if (!shouldRetainCachedMedia(c.kind, c.delivery, key, keepN, visibleN)) {
        cache.delete(key);
      }
    }
    assert.deepEqual(
      [...cache.keys()].sort((a, b) => a - b),
      Array.from({ length: 21 }, (_, i) => i + 5)
    );

    // fillCached DOM keep: N-1, N, N+1 PDF canvases all stay mounted.
    for (const i of [14, 15, 16]) {
      assert.equal(
        shouldKeepWebtoonDomMedia("pdf", i, activeN, keepN, cache.has(i)),
        true,
        `pdf page ${i} should stay mounted at active ${activeN}`
      );
    }

    // Scroll boundary → active becomes N+1; previous page must still retain.
    const activeNext = 16;
    const visibleNext = new Set([activeNext]);
    const windowNext = [...cacheIndices(activeNext, pageCount, "webtoon")];
    const loadNext = windowNext.filter((i) =>
      shouldLoadMediaDelivery("rpc", "pdf", i, visibleNext)
    );
    assert.deepEqual(
      loadNext.sort((a, b) => a - b),
      Array.from({ length: 21 }, (_, i) => i + 6)
    );
    for (const i of loadNext) {
      if (!cache.has(i)) cache.set(i, { kind: "pdf", delivery: "rpc" });
    }
    const keepNext = cacheIndices(activeNext, pageCount, "webtoon");
    for (const key of [...cache.keys()]) {
      const c = cache.get(key);
      if (!shouldRetainCachedMedia(c.kind, c.delivery, key, keepNext, visibleNext)) {
        cache.delete(key);
      }
    }
    // Page 5 drops out; 6..26 remain across the N -> N+1 boundary.
    assert.deepEqual(
      [...cache.keys()].sort((a, b) => a - b),
      Array.from({ length: 21 }, (_, i) => i + 6)
    );
    assert.equal(shouldKeepWebtoonDomMedia("pdf", 15, activeNext, keepNext, true), true);
    assert.equal(shouldKeepWebtoonDomMedia("pdf", 16, activeNext, keepNext, true), true);
    assert.equal(shouldKeepWebtoonDomMedia("pdf", 5, activeNext, keepNext, false), false);
  }

  // --- releaseHtmlMediaElement ---
  {
    const calls = [];
    const el = {
      pause: () => calls.push("pause"),
      removeAttribute: (name) => calls.push(`removeAttribute:${name}`),
      load: () => calls.push("load"),
    };
    releaseHtmlMediaElement(el);
    assert.deepEqual(calls, ["pause", "removeAttribute:src", "load"]);
  }

  // --- isMeaningfulVideoProgress / accumulateVideoProgress ---
  // Black controls with metadata size must NOT count as success.
  assert.equal(isMeaningfulVideoProgress(1280, 0), false);
  assert.equal(isMeaningfulVideoProgress(1280, 0.49), false);
  assert.equal(isMeaningfulVideoProgress(0, 1), false);
  assert.equal(isMeaningfulVideoProgress(1280, 0.5), true);
  // Seek/resume start offset is not progress; only forward deltas count.
  let acc = { lastTime: Number.NaN, progressed: 0 };
  acc = accumulateVideoProgress(acc.lastTime, 12.0, acc.progressed); // seed
  assert.equal(acc.progressed, 0);
  acc = accumulateVideoProgress(acc.lastTime, 12.2, acc.progressed);
  assert.ok(acc.progressed >= 0.19 && acc.progressed <= 0.21);
  acc = accumulateVideoProgress(acc.lastTime, 0.0, acc.progressed); // seek back
  assert.ok(acc.progressed >= 0.19 && acc.progressed <= 0.21);
  acc = accumulateVideoProgress(acc.lastTime, 0.4, acc.progressed);
  assert.ok(acc.progressed >= 0.59);
  assert.equal(isMeaningfulVideoProgress(720, acc.progressed), true);

  // --- decideStallWatchdog (black-controls → remux) ---
  assert.deepEqual(
    decideStallWatchdog({
      disposed: false,
      fallingBack: false,
      hadMeaningfulPlayback: false,
      videoWidth: 1280,
      progressAccum: 0,
      fallbackStage: "none",
    }),
    { action: "remux", openDiagnostics: true }
  );
  assert.deepEqual(
    decideStallWatchdog({
      disposed: false,
      fallingBack: false,
      hadMeaningfulPlayback: false,
      videoWidth: 1280,
      progressAccum: 0,
      fallbackStage: "remux",
    }),
    { action: "reencode", openDiagnostics: true }
  );
  assert.equal(
    decideStallWatchdog({
      disposed: false,
      fallingBack: false,
      hadMeaningfulPlayback: false,
      videoWidth: 1280,
      progressAccum: 0,
      fallbackStage: "reencode",
    }).action,
    "error"
  );
  assert.equal(
    decideStallWatchdog({
      disposed: false,
      fallingBack: false,
      hadMeaningfulPlayback: false,
      videoWidth: 1280,
      progressAccum: 0.6,
      fallbackStage: "none",
    }).action,
    "mark-ok"
  );
  assert.equal(
    decideStallWatchdog({
      disposed: false,
      fallingBack: true,
      hadMeaningfulPlayback: false,
      videoWidth: 1280,
      progressAccum: 0,
      fallbackStage: "none",
    }).action,
    "noop"
  );
  // diagnostics accordion toggle is pure; must not couple to media.paused
  assert.equal(toggleDetailsOpen(false), true);
  assert.equal(toggleDetailsOpen(true), false);
  // Auto-resume policy: unintentional pause only
  const baseResume = {
    disposed: false,
    fallingBack: false,
    userPaused: false,
    isPaused: true,
    ended: false,
    visibilityState: "visible",
  };
  assert.equal(shouldAutoResumeVideo(baseResume), true);
  assert.equal(shouldAutoResumeVideo({ ...baseResume, userPaused: true }), false);
  assert.equal(shouldAutoResumeVideo({ ...baseResume, isPaused: false }), false);
  assert.equal(shouldAutoResumeVideo({ ...baseResume, fallingBack: true }), false);
  assert.equal(shouldAutoResumeVideo({ ...baseResume, visibilityState: "hidden" }), false);
  assert.equal(shouldAutoResumeVideo({ ...baseResume, ended: true }), false);
  // gesture-linked pause window
  assert.equal(isUserIntentionalPause(1000, 1200, 500), true);
  assert.equal(isUserIntentionalPause(1000, 1600, 500), false);
  assert.equal(isUserIntentionalPause(null, 1200, 500), false);
  // one-click play: already paused before gesture
  assert.equal(
    shouldHardKickPlaybackOnDiagnosticsClose({
      disposed: false,
      fallingBack: false,
      ended: false,
    }),
    true
  );
  // ended → user hits play: revive (reload) rather than no-op play()
  assert.equal(
    shouldReviveVideoAfterEnded({ ended: true, userWantsPlay: true }),
    true
  );
  assert.equal(
    shouldReviveVideoAfterEnded({ ended: true, userWantsPlay: false }),
    false
  );
  assert.equal(
    shouldReviveVideoAfterEnded({ ended: false, userWantsPlay: true }),
    false
  );
  // play+click must not double-revive
  assert.equal(beginEndedRevive(false), true);
  assert.equal(beginEndedRevive(true), false);
  assert.equal(
    shouldSoftLoopAfterEnded({
      softLoop: true,
      ended: true,
      disposed: false,
      fallingBack: false,
      reviving: false,
    }),
    true
  );
  assert.equal(
    shouldSoftLoopAfterEnded({
      softLoop: true,
      ended: true,
      disposed: false,
      fallingBack: false,
      reviving: true,
    }),
    false
  );
  assert.equal(
    shouldSoftLoopAfterEnded({
      softLoop: false,
      ended: true,
      disposed: false,
      fallingBack: false,
      reviving: false,
    }),
    false
  );
  {
    const chrome = captureVideoPlaybackChrome({ muted: false, volume: 0.4, playbackRate: 1.25 });
    assert.equal(chrome.muted, false);
    assert.equal(chrome.volume, 0.4);
    assert.equal(chrome.playbackRate, 1.25);
    const el = { muted: true, volume: 1, playbackRate: 1 };
    applyVideoPlaybackChrome(el, chrome);
    assert.equal(el.muted, false);
    assert.equal(el.volume, 0.4);
    assert.equal(el.playbackRate, 1.25);
  }
  // cached hit: same object must not remount (avoids video restart)
  {
    const a = { url: "http://x/1" };
    assert.equal(shouldRemountCachedMedia(null, a), true);
    assert.equal(shouldRemountCachedMedia(a, a), false);
    assert.equal(shouldRemountCachedMedia(a, { url: "http://x/1" }), true);
    // fallback mutates same object url — still no remount
    a.url = "http://x/2";
    assert.equal(shouldRemountCachedMedia(a, a), false);
  }
  // controls may still say "playing" (paused=false) — kick anyway
  assert.equal(
    shouldHardKickPlaybackOnDiagnosticsClose({
      disposed: false,
      fallingBack: false,
      ended: true,
    }),
    false
  );
  assert.equal(
    shouldClickToPlayVideo({
      disposed: false,
      fallingBack: false,
      ended: false,
      wasPausedBeforeGesture: true,
      isPausedNow: true,
    }),
    true
  );
  // click while playing → pause: was not paused before gesture
  assert.equal(
    shouldClickToPlayVideo({
      disposed: false,
      fallingBack: false,
      ended: false,
      wasPausedBeforeGesture: false,
      isPausedNow: true,
    }),
    false
  );
  assert.equal(
    shouldClickToPlayVideo({
      disposed: false,
      fallingBack: false,
      ended: true,
      wasPausedBeforeGesture: true,
      isPausedNow: true,
    }),
    false
  );
  // diagnostics collapse → open then closed leaves pause intent false
  assert.equal(toggleDetailsOpen(true), false);
  // open → closed must not require a play()/pause() side effect in caller
  {
    let paused = false;
    const open1 = true;
    const open2 = toggleDetailsOpen(open1); // user collapses
    assert.equal(open2, false);
    assert.equal(paused, false); // collapsing diagnostics must leave paused untouched
  }
  assert.equal(
    decideStallWatchdog({
      disposed: false,
      fallingBack: false,
      hadMeaningfulPlayback: true,
      videoWidth: 1280,
      progressAccum: 0,
      fallbackStage: "none",
    }).action,
    "noop"
  );
  // mid-play waiting must not remux (progressAccum may look low after buffer)
  assert.equal(
    decideStallWatchdog({
      disposed: false,
      fallingBack: false,
      hadMeaningfulPlayback: true,
      videoWidth: 1280,
      progressAccum: 0.1,
      fallbackStage: "none",
    }).action,
    "noop"
  );
  // already remuxed once: further stall watchdog should not go backwards to remux
  assert.equal(
    decideStallWatchdog({
      disposed: false,
      fallingBack: false,
      hadMeaningfulPlayback: false,
      videoWidth: 1280,
      progressAccum: 0,
      fallbackStage: "remux",
    }).action,
    "reencode"
  );

  // Translation overlay helpers
  assert.equal(translation.isTranslatableImageMime("image/jpeg"), true);
  assert.equal(translation.isTranslatableImageMime("IMAGE/PNG"), true);
  assert.equal(translation.isTranslatableImageMime("image/webp"), true);
  assert.equal(translation.isTranslatableImageMime("image/gif"), false);
  assert.equal(translation.isTranslatableImageMime("video/mp4"), false);
  assert.equal(translation.isTranslatableImageMime("application/pdf"), false);

  assert.deepEqual(
    translation.normalizeBubbleRect({ x: -0.1, y: 0.2, width: 0.5, height: 0.9 }),
    { x: 0, y: 0.2, width: 0.4, height: 0.8 }
  );
  assert.equal(
    translation.normalizeBubbleRect({ x: 0.5, y: 0.5, width: 0.002, height: 0.1 }),
    null
  );
  assert.equal(
    translation.normalizeBubbleRect({ x: Number.NaN, y: 0, width: 0.2, height: 0.2 }),
    null
  );

  const smallBoxFont = translation.estimateBubbleFontSize("안녕하세요 반갑습니다 정말 길고 긴 대사입니다", 60, 80);
  const tightBoxFont = translation.estimateBubbleFontSize("정말이지 믿을 수 없을 만큼 길고 긴 대사입니다만 그래도 말풍선 안에 꼭 맞춰야 해요", 55, 75);
  const largeBoxFont = translation.estimateBubbleFontSize("야!", 180, 220);
  assert.ok(smallBoxFont >= 4 && smallBoxFont <= 120);
  assert.ok(tightBoxFont >= 4 && tightBoxFont < 9);
  assert.ok(largeBoxFont > smallBoxFont);

  assert.equal(
    translation.translationConfigSignature({
      endpoint: "http://macstudio:1234/v1/",
      model: " qwen4-35b-a3b-uncensored ",
      targetLanguage: "Korean",
      reasoningMode: "NONE",
    }),
    "korean"
  );
  assert.equal(
    translation.translationConfigSignature({
      endpoint: "http://other:8080/v1",
      model: "ocr-vlm",
      translationModel: "text-llm",
      targetLanguage: " Korean ",
      reasoningMode: "default",
    }),
    translation.translationConfigSignature({
      endpoint: "http://macstudio:1234/v1",
      model: "gemma4-26b-a4b-qat-uncensored-hauhaucs-balanced-mtp",
      translationModel: "gemma4-26b-a4b-qat-uncensored-hauhaucs-balanced-mtp",
      targetLanguage: "korean",
      reasoningMode: "none",
    })
  );
  assert.notEqual(
    translation.translationConfigSignature({
      endpoint: "http://macstudio:1234/v1",
      model: "ocr-vlm",
      translationModel: "text-llm",
      targetLanguage: "Korean",
      reasoningMode: "none",
    }),
    translation.translationConfigSignature({
      endpoint: "http://macstudio:1234/v1",
      model: "ocr-vlm",
      translationModel: "text-llm",
      targetLanguage: "English",
      reasoningMode: "none",
    })
  );

  // Lookahead prefetch calculation
  assert.deepEqual(
    translation.computeTranslationPrefetchIndices({
      visibleIndices: [0],
      pageCount: 6,
      prefetchAhead: 2,
      isTranslatable: () => true,
    }),
    [1, 2]
  );
  // Double spread (RTL order [3, 2]) skips visible indices and picks next translatable still images
  assert.deepEqual(
    translation.computeTranslationPrefetchIndices({
      visibleIndices: [3, 2],
      pageCount: 9,
      prefetchAhead: 3,
      isTranslatable: (i) => i !== 4 && i !== 6,
    }),
    [5, 7, 8]
  );
  // Clamps at end of comic and respects prefetchAhead=0
  assert.deepEqual(
    translation.computeTranslationPrefetchIndices({
      visibleIndices: [4],
      pageCount: 6,
      prefetchAhead: 5,
      isTranslatable: () => true,
    }),
    [5]
  );
  assert.deepEqual(
    translation.computeTranslationPrefetchIndices({
      visibleIndices: [0],
      pageCount: 6,
      prefetchAhead: 0,
      isTranslatable: () => true,
    }),
    []
  );

  // Priority queue picks visible jobs ahead of prefetch jobs
  assert.equal(translation.nextTranslationQueueIndex([]), -1);
  assert.equal(
    translation.nextTranslationQueueIndex([
      { priority: "prefetch" },
      { priority: "prefetch" },
      { priority: "visible" },
    ]),
    2
  );
  assert.equal(
    translation.nextTranslationQueueIndex([
      { priority: "prefetch" },
      { priority: "prefetch" },
    ]),
    0
  );

  // Translation text normalization & auto-expand clamping
  assert.equal(
    translation.normalizeBubbleTranslationText("  이 자식,\n귀가   먹었냐!?\r\n더  다가오면 \n\n  끝이야  "),
    "이 자식, 귀가 먹었냐!? 더 다가오면\n끝이야"
  );
  assert.equal(translation.normalizeBubbleTranslationText("  \n \r\n "), "");

  // searchMaxFittingFontSize 0.5px binary search accuracy & boundaries
  {
    assert.equal(
      translation.searchMaxFittingFontSize(4, 20, (px) => px <= 11.5),
      11.5
    );
    assert.equal(
      translation.searchMaxFittingFontSize(4, 20, (px) => px <= 4.0),
      4
    );
    assert.equal(
      translation.searchMaxFittingFontSize(4, 20, () => false),
      null
    );
    assert.equal(
      translation.searchMaxFittingFontSize(12, 8, () => true),
      null
    );
  }

  // fitBubbleElementText: shrink font inside fixed base box instead of expanding the bubble
  {
    const prevWindow = globalThis.window;
    const createMockEl = (opts = {}) => {
      const style = {
        left: "",
        top: "",
        width: "",
        height: "",
        padding: "",
        fontSize: "",
        lineHeight: "",
        wordBreak: "",
        overflowWrap: "",
      };
      return {
        dataset: opts.dataset ?? {},
        style,
        clientWidth: opts.clientWidth ?? 0,
        clientHeight: opts.clientHeight ?? 0,
        scrollWidth: 0,
        scrollHeight: 0,
        textContent: opts.textContent ?? "",
      };
    };

    try {
      globalThis.window = {
        getComputedStyle(el) {
          if (el.style.padding === "2px 3px") {
            return { paddingLeft: "3px", paddingRight: "3px", paddingTop: "2px", paddingBottom: "2px" };
          }
          if (el.style.padding === "2px 4px") {
            return { paddingLeft: "4px", paddingRight: "4px", paddingTop: "2px", paddingBottom: "2px" };
          }
          return { paddingLeft: "6px", paddingRight: "6px", paddingTop: "4px", paddingBottom: "4px" };
        },
      };

      // 1) Long dialogue in a small bubble shrinks font (< 9px) while keeping base rect strictly fixed.
      {
        const bubbleEl = createMockEl({
          clientWidth: 80,
          clientHeight: 90,
          dataset: { baseX: "0.2", baseY: "0.3", baseW: "0.08", baseH: "0.09" },
        });
        const textEl = {
          style: {
            fontSize: "",
            lineHeight: "",
            wordBreak: "",
            overflowWrap: "",
          },
          textContent: "엄청나게 길고 긴 대사라서 폰트를 작게 줄여야만 말풍선 안에 들어갑니다",
          get scrollWidth() {
            const fs = parseFloat(this.style.fontSize) || 12;
            const charPx = this.style.overflowWrap === "anywhere" ? fs * 6 : fs * 9;
            return Math.min(74, Math.max(20, Math.round(charPx)));
          },
          get scrollHeight() {
            const fs = parseFloat(this.style.fontSize) || 12;
            const lh = parseFloat(this.style.lineHeight) || 1.22;
            // Fits comfortably once font size <= 7.5px
            const lines = Math.ceil((fs * 8.5) / 7.5) * 4;
            return Math.round(lines * fs * lh * 0.25);
          },
        };
        translation.fitBubbleElementText(bubbleEl, textEl);
        assert.equal(bubbleEl.style.left, "20%");
        assert.equal(bubbleEl.style.top, "30%");
        assert.equal(bubbleEl.style.width, "8%");
        assert.equal(bubbleEl.style.height, "9%");
        const chosenPx = parseFloat(textEl.style.fontSize);
        assert.ok(chosenPx >= 4 && chosenPx < 9, `expected <9px shrink, got ${chosenPx}`);
      }

      // 2) Narrow vertical bubble with long unbroken word switches to compact padding and wrap fallback.
      {
        const bubbleEl = createMockEl({
          clientWidth: 42,
          clientHeight: 110,
          dataset: { baseX: "0.5", baseY: "0.1", baseW: "0.042", baseH: "0.11" },
        });
        const textEl = {
          style: {
            fontSize: "",
            lineHeight: "",
            wordBreak: "",
            overflowWrap: "",
          },
          textContent: "초월적인힘을가진무언가",
          get scrollWidth() {
            const fs = parseFloat(this.style.fontSize) || 12;
            if (this.style.overflowWrap === "break-word" || this.style.overflowWrap === "anywhere") {
              // Wrapping breaks token cleanly at width <= 34px for fs <= 12px
              return Math.ceil(fs * 2.5);
            }
            // keep-all keeps the single long token intact
            return Math.ceil(fs * 9);
          },
          get scrollHeight() {
            const fs = parseFloat(this.style.fontSize) || 12;
            const lh = parseFloat(this.style.lineHeight) || 1.22;
            if (this.style.overflowWrap === "break-word" || this.style.overflowWrap === "anywhere") {
              return Math.ceil(6 * fs * lh);
            }
            return Math.ceil(fs * lh);
          },
        };
        translation.fitBubbleElementText(bubbleEl, textEl);
        assert.equal(bubbleEl.style.left, "50%");
        assert.equal(bubbleEl.style.top, "10%");
        assert.equal(bubbleEl.style.width, "4.2%");
        assert.equal(bubbleEl.style.height, "11%");
        assert.equal(bubbleEl.style.padding, "2px 4px");
        assert.equal(textEl.style.wordBreak, "normal");
        assert.equal(textEl.style.overflowWrap, "break-word");
        const wrapPx = parseFloat(textEl.style.fontSize);
        assert.ok(wrapPx >= 9 && wrapPx <= 14.5, `expected readable wrapped size, got ${wrapPx}`);
      }

      // 3) Short text in a spacious bubble keeps default padding and keep-all and scales past old 42px cap.
      {
        const bubbleEl = createMockEl({
          clientWidth: 160,
          clientHeight: 180,
          dataset: { baseX: "0.1", baseY: "0.2", baseW: "0.16", baseH: "0.18" },
        });
        const textEl = {
          style: {
            fontSize: "",
            lineHeight: "",
            wordBreak: "",
            overflowWrap: "",
          },
          textContent: "야!",
          get scrollWidth() {
            const fs = parseFloat(this.style.fontSize) || 12;
            return Math.ceil(fs * 2.2);
          },
          get scrollHeight() {
            const fs = parseFloat(this.style.fontSize) || 12;
            return Math.ceil(fs * 1.4);
          },
        };
        translation.fitBubbleElementText(bubbleEl, textEl);
        assert.equal(bubbleEl.style.padding, "");
        assert.equal(textEl.style.wordBreak, "");
        assert.equal(textEl.style.overflowWrap, "");
        const spaciousPx = parseFloat(textEl.style.fontSize);
        assert.ok(spaciousPx > 42 && spaciousPx <= 120, `expected >42px in spacious bubble, got ${spaciousPx}`);
      }

      // 4) Narrow tall bubble where keep-all gets trapped small switches to syllable wrap for a much larger font.
      {
        const bubbleEl = createMockEl({
          clientWidth: 60,
          clientHeight: 180,
          dataset: { baseX: "0.2", baseY: "0.1", baseW: "0.06", baseH: "0.18" },
        });
        const textEl = {
          style: {
            fontSize: "",
            lineHeight: "",
            wordBreak: "",
            overflowWrap: "",
          },
          textContent: "엄청긴한글어절 두번째",
          get scrollWidth() {
            const fs = parseFloat(this.style.fontSize) || 12;
            if (this.style.overflowWrap === "break-word" || this.style.overflowWrap === "anywhere") {
              // Syllable wrap uses single-character columns so up to ~55px width fits 2 chars at 25px+
              return Math.ceil(fs * 2.1);
            }
            // keep-all traps the 5-char word width at 5 * fs -> forces <= ~11px
            return Math.ceil(fs * 5.0);
          },
          get scrollHeight() {
            const fs = parseFloat(this.style.fontSize) || 12;
            const lh = parseFloat(this.style.lineHeight) || 1.22;
            if (this.style.overflowWrap === "break-word" || this.style.overflowWrap === "anywhere") {
              return Math.ceil(5 * fs * lh);
            }
            return Math.ceil(2 * fs * lh);
          },
        };
        translation.fitBubbleElementText(bubbleEl, textEl);
        assert.equal(textEl.style.wordBreak, "normal");
        assert.equal(textEl.style.overflowWrap, "break-word");
        const tallWrapPx = parseFloat(textEl.style.fontSize);
        assert.ok(tallWrapPx >= 18, `expected tall narrow bubble to grow via wrap >=18px, got ${tallWrapPx}`);
      }

      // 5) Extreme fallback uses overflowWrap="anywhere" only when break-word cannot fit even at 4px.
      {
        const bubbleEl = createMockEl({
          clientWidth: 24,
          clientHeight: 80,
          dataset: { baseX: "0.1", baseY: "0.1", baseW: "0.024", baseH: "0.08" },
        });
        const textEl = {
          style: {
            fontSize: "",
            lineHeight: "",
            wordBreak: "",
            overflowWrap: "",
          },
          textContent: "SUPERLONGUNBROKEN...",
          get scrollWidth() {
            const fs = parseFloat(this.style.fontSize) || 12;
            if (this.style.overflowWrap === "anywhere") {
              return Math.ceil(fs * 2.5);
            }
            return Math.ceil(fs * 12);
          },
          get scrollHeight() {
            const fs = parseFloat(this.style.fontSize) || 12;
            const lh = parseFloat(this.style.lineHeight) || 1.2;
            return Math.ceil(4 * fs * lh);
          },
        };
        translation.fitBubbleElementText(bubbleEl, textEl);
        assert.equal(textEl.style.wordBreak, "normal");
        assert.equal(textEl.style.overflowWrap, "anywhere");
        const extremePx = parseFloat(textEl.style.fontSize);
        assert.ok(extremePx >= 4 && extremePx <= 12, `expected 4..12px in Pass 4, got ${extremePx}`);
      }
    } finally {
      if (prevWindow === undefined) {
        delete globalThis.window;
      } else {
        globalThis.window = prevWindow;
      }
    }
  }

  // clampAdjustedBubbleRect clamps size >= minSize and keeps box inside [0..1] bounds
  {
    const clampedMove = translation.clampAdjustedBubbleRect({
      x: 0.92,
      y: -0.05,
      width: 0.2,
      height: 0.15,
    });
    assert.ok(Math.abs(clampedMove.x - 0.8) < 1e-6);
    assert.equal(clampedMove.y, 0);
    assert.equal(clampedMove.width, 0.2);
    assert.equal(clampedMove.height, 0.15);

    const clampedTiny = translation.clampAdjustedBubbleRect({
      x: 0.5,
      y: 0.5,
      width: 0.005,
      height: 0.01,
    });
    assert.equal(clampedTiny.width, 0.025);
    assert.equal(clampedTiny.height, 0.025);
  }

  // hexColorWithAlpha preserves RGB channels and applies clamped alpha for #rrggbb and #rgb
  {
    assert.equal(translation.hexColorWithAlpha("#ffffff", 0.82), "rgba(255, 255, 255, 0.82)");
    assert.equal(translation.hexColorWithAlpha("#0f8", 0.5), "rgba(0, 255, 136, 0.5)");
    assert.equal(translation.hexColorWithAlpha("invalid", 0.82), "rgba(255, 255, 255, 0.82)");
    assert.equal(translation.hexColorWithAlpha("#102030", 2), "rgba(16, 32, 48, 1)");
  }


  console.log("test-viewer: ok");
} finally {
  rmSync(outDir, { recursive: true, force: true });
}
