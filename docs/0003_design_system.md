# Shazydoc — Design System & Acuan Visual

**Filosofi:** *Typography is the UI* — tenang, editorial, tanpa *drop shadow* berat, tanpa gradien mencolok, hanya garis pemisah tipis `1px hairline`.

## 1. Tipografi
Font utama di-host sendiri (paket `@fontsource-variable`, ikut di image Docker), tidak memanggil Google Fonts supaya CSP tetap `font-src 'self'` dan tidak ada request ke pihak ketiga. Font kedua di tiap baris hanya fallback kalau terpasang di perangkat.

* **UI Controls:** `Inter`, `Plus Jakarta Sans`, system-ui, sans-serif
* **Editor Canvas:** `Newsreader`, `Lora`, Georgia, serif (lebar baca optimal `max-width: 680px`)
* **Code, Tags & Meta:** `JetBrains Mono`, ui-monospace, monospace

## 2. Token Warna (`tokens.css`)

### Light Mode (Default — Alabaster + Terracotta)
* `--bg-canvas`: `#FAF9F6`
* `--bg-list`: `#F4F2EC`
* `--bg-sidebar`: `#EFECE5`
* `--border-hairline`: `#E5E2DA`
* `--text-primary`: `#1F1E1C`
* `--text-muted`: `#757169`
* `--accent`: `#C85A3F` (pill bg: `#C85A3F14`)
* `--sage`: `#4F6D56` (status *Verified*)

### Dark Mode (Warm Charcoal — Bukan Hitam Murni)
* `--bg-sidebar`: `#121211`
* `--bg-list`: `#191917`
* `--bg-canvas`: `#1E1E1C`
* `--border-hairline`: `#2B2A27`
* `--text-primary`: `#ECEAE4`
* `--text-muted`: `#8E8A82`
* `--accent`: `#E07A5F` (pill bg: `#E07A5F1F`)
* `--sage`: `#9DB59B`

## 3. Acuan Layar (Dari Google Stitch)
* **Layar 1 (Desktop 3-Kolom):** Sidebar tag (232px) · Note List (296px) · Editor Canvas (fluid, `max-width: 680px`).
* **Layar 6 (Quick Switcher `⌘K`):** Modal terpusat 580px untuk cari catatan, tag, dan pindah aksi keyboard.
* **Layar 7 (Mobile `390×844`):** Fokus satu kolom dengan *bottom accessory bar* (`#`, `B`, `I`, `☐`, `Tag`).
* **Layar 8 (App-as-a-Landing-Page):** Editor live langsung tampil di atas lipatan (*above the fold*) tanpa login, disertai animasi *typewriter* tipis *terracotta* `|` khusus untuk pengunjung baru.