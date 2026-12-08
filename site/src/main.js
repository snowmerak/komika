import "./theme.css";
import "./site.css";

const GH = "https://github.com/snowmerak/komika";
const RELEASE_V051 = `${GH}/releases/tag/v0.5.1`;
const RELEASE_V050 = `${GH}/releases/tag/v0.5.0`;
const RELEASES = `${GH}/releases`;
const DOCS_V051 = `${GH}/blob/main/docs/releases/v0.5.1.md`;

document.querySelector("#app").innerHTML = `
<a class="site-skip" href="#main">Skip to content</a>

<header class="site-nav">
  <a class="site-nav__brand" href="#top" aria-label="Komika home">
    <img class="site-nav__mark" src="./komika-mark.png" width="36" height="36" alt="" />
    <span class="site-nav__name">Komika</span>
  </a>
  <nav class="site-nav__links" aria-label="Primary">
    <a href="#features">Features</a>
    <a href="#formats">Formats</a>
    <a href="#release">Release</a>
    <a href="#get">Get</a>
  </nav>
  <div class="site-nav__actions mp-button-row">
    <a class="mp-button mp-button--ghost mp-button--sm" href="${GH}">GitHub</a>
    <a class="mp-button mp-button--primary mp-button--sm" href="${RELEASES}">Download</a>
  </div>
</header>

<main id="main">
  <section class="site-hero" id="top" aria-labelledby="hero-title">
    <div class="site-hero__copy">
      <p class="mp-eyebrow">Local-first · Wails v3 · Go + TypeScript</p>
      <h1 id="hero-title">Read comics, media, and documents without the cloud.</h1>
      <p class="site-hero__lead mp-text--secondary">
        Komika is a cross-platform reader for archives, folders, video, audio, PDF, and Markdown —
        with comic-focused view modes, high-quality upscaling, optional AI speech-bubble translation
        overlays, and playback that recovers when the host WebView cannot decode a clip.
      </p>
      <div class="mp-badge-row site-hero__badges">
        <span class="mp-badge mp-badge--sm mp-badge--type">v0.5.1</span>
        <span class="mp-badge mp-badge--sm mp-badge--sealed">Windows · Linux · macOS</span>
        <span class="mp-badge mp-badge--sm mp-badge--partial">amd64 · arm64</span>
      </div>
      <div class="mp-button-row">
        <a class="mp-button mp-button--primary" href="${RELEASE_V051}">Get v0.5.1</a>
        <a class="mp-button mp-button--secondary" href="${GH}">View source</a>
        <a class="mp-button mp-button--ghost" href="#features">Explore features</a>
      </div>
    </div>
    <div class="site-hero__brand" aria-hidden="true">
      <div class="site-hero__glow"></div>
      <img
        class="site-hero__logo"
        src="./komika-logo.webp"
        width="560"
        height="560"
        alt=""
        decoding="async"
      />
    </div>
  </section>

  <section class="site-section" id="features" aria-labelledby="features-title">
    <div class="mp-section-heading">
      <p class="mp-eyebrow">Product</p>
      <h2 id="features-title">Built for long reading sessions</h2>
      <p class="mp-text--secondary">
        View modes, scaling filters, optional VLM typesetting, and a local library that remembers
        where you left off.
      </p>
    </div>
    <div class="mp-grid">
      <article class="mp-card">
        <div class="mp-card__header">
          <div>
            <p class="mp-card__eyebrow">View modes</p>
            <h3 class="mp-card__title">Comic-first layout</h3>
          </div>
        </div>
        <p class="mp-card__body mp-text--secondary">
          Fit window, width, height, original 100%, double-page LTR/RTL, continuous webtoon strip,
          stretch small images, and manual zoom 25–800% with pan.
        </p>
      </article>
      <article class="mp-card mp-card--oracle">
        <div class="mp-card__header">
          <div>
            <p class="mp-card__eyebrow">AI translation</p>
            <h3 class="mp-card__title">Typesetting overlay &amp; batch queue</h3>
          </div>
        </div>
        <p class="mp-card__body mp-text--secondary">
          OpenAI-compatible Vision LLM bubble detection and translation with separate
          <code class="site-code">Show</code> (<code class="site-code">O</code>) and
          <code class="site-code">Auto</code> toggles, <code class="site-code">0–10</code> lookahead,
          a <code class="site-code">1 GiB / 100k</code> sharded cache, and a disk-persisted multi-archive
          queue (<code class="site-code">Shift+O</code>).
        </p>
      </article>
      <article class="mp-card">
        <div class="mp-card__header">
          <div>
            <p class="mp-card__eyebrow">Scaling</p>
            <h3 class="mp-card__title">Settled-tile HQ filters</h3>
          </div>
        </div>
        <p class="mp-card__body mp-text--secondary">
          Smooth, Lanczos-3, NoHalo, pure TypeScript xBRZ (2–6×), and pixelated. HQ runs on settled
          viewport tiles; animated GIFs stay live and skip canvas filters.
        </p>
      </article>
      <article class="mp-card">
        <div class="mp-card__header">
          <div>
            <p class="mp-card__eyebrow">Library</p>
            <h3 class="mp-card__title">Resume locally</h3>
          </div>
        </div>
        <p class="mp-card__body mp-text--secondary">
          Up to 20 recent works with per-work progress, retention windows, and settings stored under
          <code class="site-code">\${os.UserConfigDir()}/komika/</code>.
        </p>
      </article>
      <article class="mp-card mp-card--trace">
        <div class="mp-card__header">
          <div>
            <p class="mp-card__eyebrow">Playback</p>
            <h3 class="mp-card__title">Beyond host codecs</h3>
          </div>
        </div>
        <p class="mp-card__body mp-text--secondary">
          Host ffmpeg and ffmpeg.wasm fallbacks, WebKitGTK Range streams, MP4 faststart remux,
          stall recovery, soft-loop, and in-reader diagnostics when something still fails.
        </p>
      </article>
      <article class="mp-card mp-card--gate">
        <div class="mp-card__header">
          <div>
            <p class="mp-card__eyebrow">Desktop &amp; Docs</p>
            <h3 class="mp-card__title">Open with Komika · PDF &amp; Markdown</h3>
          </div>
        </div>
        <p class="mp-card__body mp-text--secondary">
          File associations, Linux XDG integration, pdf.js reader pages, and styled Markdown articles
          rendered natively inside the Sumi Darkroom UI.
        </p>
      </article>
    </div>
  </section>

  <section class="site-section" id="formats" aria-labelledby="formats-title">
    <div class="mp-section-heading">
      <p class="mp-eyebrow">Formats</p>
      <h2 id="formats-title">One reader, many sources</h2>
      <p class="mp-text--secondary">
        Drag and drop a single file or folder to read, or drop multiple archives to enqueue batch
        translation.
      </p>
    </div>
    <div class="mp-grid site-format-grid">
      ${formatCard("Archives", "CBZ / ZIP, CBR / RAR, CB7 / 7z")}
      ${formatCard("Images", "PNG, JPEG, WebP, animated GIF · folders")}
      ${formatCard("Video", "WebM, MP4, MOV")}
      ${formatCard("Audio", "MP3, M4A, AAC, OGG, Opus, WAV")}
      ${formatCard("Documents", "PDF · Markdown")}
      ${formatCard("Delivery", "RPC ≤32 MiB · stream larger · translation cache 1 GiB")}
    </div>
  </section>

  <section class="site-section" id="release" aria-labelledby="release-title">
    <div class="mp-section-heading">
      <p class="mp-eyebrow">Release</p>
      <h2 id="release-title">What’s new in v0.5.1</h2>
      <p class="mp-text--secondary">
        Since
        <a href="${RELEASE_V050}">v0.5.0</a>
        — custom Sumi Darkroom UI theme and disk-persisted batch queue auto-resume.
      </p>
    </div>
    <div class="mp-grid mp-grid--wide mp-grid--start">
      <article class="mp-card">
        <div class="mp-card__header">
          <div>
            <p class="mp-card__eyebrow">Highlights</p>
            <h3 class="mp-card__title">Darkroom UI · Persistent Queue · Cache</h3>
          </div>
        </div>
        <ul class="site-list mp-text--secondary">
          <li>Bespoke Sumi Darkroom &amp; Persimmon Ink theme replacing external CSS (~3× smaller CSS bundle)</li>
          <li>
            Atomic queue persistence (<code class="site-code">translation-queue.json</code>) with
            automatic startup resumption
          </li>
          <li>
            Separate <code class="site-code">Show</code> (<code class="site-code">O</code>) overlay and
            <code class="site-code">Auto</code> VLM toggles + on-demand page translation
          </li>
          <li>1 GiB / 100,000-entry 2-char hex-sharded disk translation cache</li>
          <li>Multi-archive FIFO queue via picker, selection, drop, or <code class="site-code">Shift+O</code></li>
        </ul>
        <div class="mp-card__actions mp-button-row">
          <a class="mp-button mp-button--primary mp-button--sm" href="${RELEASE_V051}">GitHub Release</a>
          <a class="mp-button mp-button--secondary mp-button--sm" href="${DOCS_V051}">Full notes</a>
        </div>
      </article>
      <aside class="mp-card mp-card--relic">
        <div class="mp-card__header">
          <div>
            <p class="mp-card__eyebrow">Installers &amp; Codecs</p>
            <h3 class="mp-card__title">Linux &amp; Windows packages</h3>
          </div>
        </div>
        <p class="mp-card__body mp-text--secondary">
          GitHub Releases attach Windows NSIS installers (<code class="site-code">amd64</code> /
          <code class="site-code">arm64</code>) and Linux <code class="site-code">.AppImage</code>,
          <code class="site-code">.deb</code>, <code class="site-code">.rpm</code>, and
          <code class="site-code">.pkg.tar.zst</code> packages. Native Linux packages depend on
          GStreamer <strong>libav + plugins-good</strong>; AppImages bundle codec plugins cleanly.
        </p>
      </aside>
    </div>
  </section>

  <section class="site-section site-section--get" id="get" aria-labelledby="get-title">
    <div class="site-get mp-card">
      <div class="site-get__copy">
        <p class="mp-eyebrow">Get Komika</p>
        <h2 id="get-title">Download installers or build from source</h2>
        <p class="mp-text--secondary">
          Prebuilt Linux and Windows installers are published on GitHub Releases. Developers can
          package locally with the root Taskfile or Debian 13
          <code class="site-code">komika-package</code> Docker images.
        </p>
        <div class="mp-button-row">
          <a class="mp-button mp-button--primary" href="${RELEASES}">All releases</a>
          <a class="mp-button mp-button--secondary" href="${GH}#task-workflow">Build docs</a>
        </div>
      </div>
      <pre class="site-terminal" tabindex="0"><code># Package on the host
wails3 task package

# Or multi-arch packaging images (Debian 13)
wails3 task package:docker:setup ARCH=amd64
wails3 task package:docker GOOS=linux ARCH=amd64
wails3 task package:docker GOOS=windows ARCH=amd64</code></pre>
    </div>
  </section>
</main>

<footer class="site-footer">
  <div class="site-footer__brand">
    <img src="./komika-mark.png" width="28" height="28" alt="" />
    <span>Komika</span>
  </div>
  <p class="mp-text--muted site-footer__meta">
    Local-first comic reader · Styled with Komika Sumi Darkroom UI
  </p>
  <div class="site-footer__links">
    <a href="${GH}">GitHub</a>
    <a href="${RELEASES}">Releases</a>
    <a href="${GH}/blob/main/README.md">README</a>
  </div>
</footer>
`;

function formatCard(title, body) {
  return `
    <article class="mp-card site-format-card">
      <div class="mp-card__header">
        <div>
          <p class="mp-card__eyebrow">Support</p>
          <h3 class="mp-card__title">${title}</h3>
        </div>
      </div>
      <p class="mp-card__body mp-text--secondary">${body}</p>
    </article>
  `;
}
