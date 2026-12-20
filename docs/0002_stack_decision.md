# Shazydoc — Arsitektur Teknis & Skema Data

## 1. Tech Stack (Ringan & Cepat)
* **Frontend (Browser):** HTML + CSS Variables murni + **Vanilla JS (ES Modules)** (tanpa React/TypeScript agar *footprint* tipis).
* **Core Editor:** **CodeMirror 6** (`@codemirror/lang-markdown` + *live decoration* + *floating bubble toolbar*).
* **Local Storage (Phase 1):** IndexedDB (dengan permintaan *persistent storage* API).
* **Backend & CLI (Single Binary):** **Golang** (Chi router) + **PostgreSQL** (untuk Cloud Sync, Auth, RBAC, Billing, dan nanti MCP/CLI).
* **Deployment:** Static hosting gratis di awal; VPS mandiri (Dokploy) sebelum **Juli 2027**.

## 2. Struktur Folder Proyek
```text
shazydoc/
├─ cmd/
│  └─ shazydoc/              # Entry point Golang (static server + API + embed web/)
├─ internal/
│  ├─ core/                  # Pure Go: parser tag, YAML frontmatter, RBAC logic
│  ├─ api/                   # Handler REST API (Auth, Notes Sync, Billing, RBAC)
│  └─ db/                    # Query PostgreSQL & migrasi
├─ web/                      # Frontend statis (tanpa React/TS)
│  ├─ index.html             # App Shell + Landing Page
│  ├─ styles/
│  │  ├─ tokens.css          # Design token Light/Dark & tipografi
│  │  └─ app.css             # Layout 3 kolom, komponen, responsif mobile
│  ├─ js/
│  │  ├─ app.js              # Inisialisasi & state UI
│  │  ├─ db.js               # IndexedDB wrapper + Backup/Restore JSON/ZIP
│  │  ├─ editor.js           # Setup CodeMirror 6 + bubble toolbar
│  │  ├─ parser.js           # Parser #nested/tag & YAML frontmatter (test vector JSON)
│  │  └─ rbac.js             # Guard UI berdasarkan role user
├─ shared/
│  └─ test-vectors/          # Test vector JSON bersama untuk menjamin parser JS == Go
└─ docs/                     # Dokumentasi arsitektur & task list ini
```

## 3. Skema Data Siap-Phase-2

### A. Tabel `notes` (IndexedDB & PostgreSQL)
Menjaga 9 field wajib agar migrasi dari lokal ke cloud mulus tanpa perubahan besar:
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
* `workspaces`: `id`, `name`, `owner_id`, `plan` (`free` | `pro_monthly` | `pro_yearly`)
* `workspace_members`: `workspace_id`, `user_id`, `role` (`owner` | `editor` | `viewer`)
* `devices`: `id`, `user_id`, `device_name`, `last_seen_at` (maks. 3 perangkat aktif)
* `subscriptions`: `workspace_id`, `status`, `period_end`, `payment_method` (`qris` | `spaylater`)