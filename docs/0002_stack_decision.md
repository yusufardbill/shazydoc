# Shazydoc — Arsitektur Teknis & Skema Data

## 1. Tech Stack (Ringan & Cepat)
* **Frontend (Browser):** HTML + CSS Variables murni + **Vanilla JS (ES Modules)** (tanpa React/TypeScript agar *footprint* tipis).
* **Core Editor:** **CodeMirror 6** (`@codemirror/lang-markdown` + *live decoration* + *floating bubble toolbar*), dibundel `esbuild`.
* **Render & Export:** `markdown-it` (`html: false`) + DOMPurify, Mermaid di-load hanya saat ada blok ```` ```mermaid ````, ZIP via `fflate`. Semua versi dikunci di `package-lock.json`, font di-host sendiri.
* **Local Storage (Phase 1):** IndexedDB (dengan permintaan *persistent storage* API).
* **Backend & CLI (Single Binary):** **Golang** + **PostgreSQL** (untuk Cloud Sync, Auth, RBAC, Billing, dan nanti MCP/CLI). M1 cukup stdlib `net/http` tanpa dependensi; Chi dipertimbangkan lagi saat API M2 mulai butuh banyak middleware.
* **Deployment:** Satu image Docker (distroless, nonroot) di VPS lewat **Dokploy**, domain `note.shaziadev.id`.

## 2. Struktur Folder Proyek
Yang ditandai *(M2+)* belum ada di M1.
```text
shazydoc/
├─ cmd/shazydoc/             # Entry point: server + subcommand healthcheck
├─ internal/
│  ├─ core/                  # Pure Go: parser tag (nanti YAML frontmatter, RBAC logic)
│  ├─ server/                # Static server, security header, CSP nonce
│  ├─ api/                   # (M2+) Handler REST: Auth, Notes Sync, Billing, RBAC
│  └─ db/                    # (M2+) Query PostgreSQL & migrasi
├─ web/                      # Frontend statis, di-embed ke binary
│  ├─ index.html             # App Shell + Landing Page
│  ├─ mermaid-frame.html     # Iframe render Mermaid (CSP sendiri)
│  ├─ styles/                # tokens.css, app.css
│  ├─ js/                    # app, db, editor, notes, parser, exporter, mermaid, ...
│  └─ dist/                  # Hasil esbuild (tidak di-commit)
├─ scripts/build.mjs         # Bundel esbuild + salin font
├─ shared/test-vectors/      # Vektor tes bersama: parser JS == Go
└─ docs/
```

## 3. Skema Data Siap-Phase-2

### A. Tabel `notes` (IndexedDB & PostgreSQL)
Menjaga 10 field wajib agar migrasi dari lokal ke cloud mulus tanpa perubahan besar:
* `id` (UUID client)
* `workspace_id` (UUID, nullable saat mode lokal)
* `title` (string)
* `snippet` (string, 2 baris preview)
* `content_md` (text — *canonical Markdown* + opsional YAML frontmatter)
* `is_pinned` (boolean)
* `is_trashed` (boolean)
* `updated_at` (ISO-8601 / server timestamp)
* `deleted_at` (timestamp, nullable untuk *soft delete*)
* `version` (integer, mulai dari `1`, wajib dikirim sebagai `base_version` saat update)

### B. Kontrak YAML Frontmatter (Jangkar Phase 2)
Parser sudah membaca struktur ini sejak Phase 1 (disimpan murni di dalam `content_md`):
```yaml
---
id: api-checkout-v1
title: Contract API Checkout
owner: rozak
status: verified          # draft | needs_review | verified | deprecated
roles: [backend, frontend, marketing]
ai_safe: true
last_verified: 2026-12-20
---
```

### C. Tabel RBAC & Billing (Phase 1 Cloud)
* `users`: `id`, `email`, `name`, `created_at`
* `workspaces`: `id`, `name`, `owner_id`, `plan` (`free` | `pro_individual` | `pro_team` | `enterprise`)
* `workspace_members`: `workspace_id`, `user_id`, `role` (`owner` | `editor` | `viewer`)
* `devices`: `id`, `user_id`, `device_name`, `last_seen_at` (maks. 3 perangkat aktif)
* `subscriptions`: `workspace_id`, `plan`, `billing_period` (`monthly` | `yearly`), `status`, `period_end`, `payment_method` (`qris`; metode lain seperti SPayLater nanti setelah Phase 1)
* `orders`: `id`, `order_code`, `workspace_id`, `plan`, `billing_period`, `base_amount`, `unique_code`, `total_amount`, `qr_string`, `status` (`pending` | `paid` | `expired` | `cancelled`), `expires_at`, `paid_at`, `provider_delivery_id` (unik, untuk idempotensi callback). Alur sama dengan `shaziadev-toolbox`, lihat `docs/0004_phase_1_task.md` M5.

### D. Aturan Sync & Konflik (Last-Write-Wins)
Dipakai sama persis di Restore backup lokal (M1) dan Cloud Sync (M3):
1. Versi dengan `updated_at` lebih baru menang.
2. Kalau `updated_at` sama, `version` lebih tinggi menang.
3. Kalau masih sama, salinan yang sudah ada dipertahankan.
4. Versi yang kalah **disimpan ke history** kalau isinya beda, tidak pernah dibuang diam-diam. Hapus dicatat sebagai tombstone (`deleted_at`).

Store `history` (IndexedDB) / tabel `note_history` (PostgreSQL): `id`, `note_id`, `title`, `content_md`, `version`, `updated_at`, `saved_at`, `reason` (`conflict` | `restore`).