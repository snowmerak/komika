# Komika marketing site

Static landing page styled with Komika's native **Sumi Darkroom & Persimmon Ink** theme ([src/theme.css](src/theme.css) + [src/site.css](src/site.css)) and brand assets from `build/brand/`.

## Develop

```bash
cd site
npm install
npm run dev      # http://127.0.0.1:5177
npm run build    # → site/dist
npm run preview
```

## Notes

`vite.config.js` sets `base: "./"` and public assets use relative URLs (`./komika-*.png|webp`) so the build works on a domain root (**komika.saturday.ne.kr**) or a future subpath host (e.g. GitHub Pages `/komika/`).

- Self-contained CSS surface (`site/src/theme.css` + `site/src/site.css`) aligned with the desktop app's `frontend/src/theme.css`; no runtime framework dependencies.
- Logo / mark copies live under `site/public/` (source of truth remains `build/brand/`).
- Release CTAs point at GitHub Releases (`snowmerak/komika`).
