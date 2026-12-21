# Shazydoc — Design System & Visual Reference

**Philosophy:** *Typography is the UI* — calm, editorial, no heavy *drop shadows*, no loud gradients, only thin `1px hairline` dividers.

## 1. Typography
The main fonts are self-hosted (`@fontsource-variable` packages, shipped in the Docker image). Google Fonts is not used, so the CSP stays `font-src 'self'` and there are no third-party requests. The second font on each line is only a fallback if it's installed on the device.

* **UI Controls:** `Inter`, `Plus Jakarta Sans`, system-ui, sans-serif
* **Editor Canvas:** `Newsreader`, `Lora`, Georgia, serif (optimal reading width `max-width: 680px`)
* **Code, Tags & Meta:** `JetBrains Mono`, ui-monospace, monospace

## 2. Color Tokens (`tokens.css`)

### Light Mode (Default — Alabaster + Terracotta)
* `--bg-canvas`: `#FAF9F6`
* `--bg-list`: `#F4F2EC`
* `--bg-sidebar`: `#EFECE5`
* `--border-hairline`: `#E5E2DA`
* `--text-primary`: `#1F1E1C`
* `--text-muted`: `#757169`
* `--accent`: `#C85A3F` (pill bg: `#C85A3F14`)
* `--sage`: `#4F6D56` (*Verified* status)

### Dark Mode (Warm Charcoal — Not Pure Black)
* `--bg-sidebar`: `#121211`
* `--bg-list`: `#191917`
* `--bg-canvas`: `#1E1E1C`
* `--border-hairline`: `#2B2A27`
* `--text-primary`: `#ECEAE4`
* `--text-muted`: `#8E8A82`
* `--accent`: `#E07A5F` (pill bg: `#E07A5F1F`)
* `--sage`: `#9DB59B`

## 3. Screen References (from Google Stitch)
* **Screen 1 (Desktop 3-column):** Tag sidebar (232px) · Note list (296px) · Editor canvas (fluid, `max-width: 680px`).
* **Screen 6 (Quick Switcher `⌘K`):** Centered 580px modal to search notes and tags and run keyboard actions.
* **Screen 7 (Mobile `390×844`):** Single-column focus with a *bottom accessory bar* (`#`, `B`, `I`, `☐`, `Tag`).
* **Screen 8 (App-as-a-Landing-Page):** The live editor shows *above the fold* with no login, with a thin *terracotta* `|` *typewriter* animation for first-time visitors only.