# Shazydoc — Product Requirements & Roadmap

**Status Dokumen:** Aktif (Siap Eksekusi Phase 1)
**Payung Domain:** `note.shaziadev.id`
**Target Infrastruktur:** VPS mandiri via Dokploy (satu image Docker)
**Model Produk:** Open-Core (Local-First Gratis + Cloud Workspace Berbayar)

## 1. Ringkasan Produk

**Shazydoc** adalah platform catatan Markdown kolaboratif lintas peran (*role*) yang dirancang untuk menjembatani anggota tim teknis (Backend, Frontend) dan non-teknis (Marketing, Product) dalam satu *source of truth* berformat `.md`.

### Masalah yang Diselesaikan
* Developer nyaman di GitHub/repo, tetapi tim non-teknis (misalnya Marketing) kesulitan mengakses informasi terbaru tanpa friksi Git.
* Dokumentasi yang disalin manual ke Google Docs atau chat cepat basi.
* Pada Phase 2 nanti, setiap anggota tim dapat menggunakan AI dengan konteks yang selaras (*Role Lens*) tanpa saling berbeda fakta atau membocorkan catatan internal.

## 2. Pembagian Fase Pengembangan

### Phase 1 — Core App, UI, Pricing, RBAC & Security Baseline (Tanpa AI Collaboration)
**Tujuan:** Membangun aplikasi catatan Markdown lokal-first yang tenang dan ringan, dilengkapi fondasi akun, RBAC, sistem *pricing* 4 tier, serta **Security Baseline** sebelum rilis.
Dikerjakan bertahap dalam milestone M1–M6 yang masing-masing bisa di-deploy (detail di `docs/0004_phase_1_task.md`). **M1 = MVP local-first** yang naik ke production lebih dulu.
* **UI & Editor:** Layout 3 kolom *collapsible*, Light/Dark mode, Focus Mode, *App-as-a-Landing-Page*, editor **CodeMirror 6** (*live decoration* + *floating bubble toolbar*), dan renderer **Mermaid** yang di-load hanya saat dibutuhkan.
* **Base Functional:** CRUD catatan, *Pinned*, *Trash*, parser `#nested/tag` otomatis, Quick Switcher (`⌘K`), Export (`.md`, `.html`, PDF), Import `.md`, dan Backup/Restore JSON/ZIP.
* **Local-First Storage:** IndexedDB dengan skema siap-sync + peringatan backup berkala. Konflik sync memakai *last-write-wins*; versi yang kalah masuk history.
* **RBAC User & Workspace:** Autentikasi ringan (Magic Link / Google OAuth), manajemen anggota workspace, dan pembagian peran (`Owner/Admin`, `Editor`, `Viewer`) untuk paket **Pro Team** dan **Enterprise**.
* **Pricing & Billing:** 4 tier paket (Gratis, Pro Individual Contributor, Pro Team maks. 10 user, Enterprise) dengan pembayaran **QRIS** (alur sama dengan `shaziadev-toolbox`) per periode, tanpa *auto-debit* jebakan. SPayLater dipertimbangkan setelah Phase 1.
* **Security Gate Phase 1:** Wajib lulus sanitasi XSS, CSP ketat, filter RBAC di server, anti-IDOR, verifikasi webhook pembayaran, *rate limiting*, dan audit log sesuai `docs/0006_security_base_line.md`.

### Phase 2 — AI Context Integration & Dual MCP
**Tujuan:** Mengaktifkan lapisan kecerdasan konteks lintas *role* di atas fondasi Phase 1.
* **Role Lens & YAML Frontmatter:** Penyaringan blok `<!-- role:backend-only -->`, `status: verified`, dan `ai_safe: true` secara dinamis per peran.
* **AI Context Pack Compiler:** Ekspor satu klik bundel `.md` siap tempel (dengan *system header* & estimasi token) untuk alat AI non-MCP (misal tim Marketing).
* **AI Review Queue:** Antrean draf usulan AI (`propose_update` dan `flag_mismatch`) dengan pengecekan `base_version` (*human-only verify*).
* **Dual MCP Server:** Memisahkan **Read & Feedback MCP** (Marketing/Observer) dari **Developer Two-Way MCP** (Backend/Frontend).
* **GitHub One-Way Sync & CLI Bridge:** Sinkronisasi satu arah repo/OpenAPI ke folder Markdown dan CLI Golang (`pull`, `propose`, `pack`).
* **Security Gate Phase 2:** Wajib lulus *secret/PII scanner*, proteksi *indirect prompt injection*, *scoped token* MCP ter-hash, anti-path traversal, dan anti-SSRF.

## 3. Matriks RBAC User (Berlaku di Pro Team & Enterprise)

| Role | Hak Akses Phase 1 (Base App) | Kesiapan Phase 2 (AI Collaboration) |
| :--- | :--- | :--- |
| **Owner / Backend** *(mis. Rozak)* | Baca, Tulis, Hapus, Kelola Member & Billing | Full access, **Human-Only Verify**, Two-Way MCP |
| **Editor / Frontend** *(mis. Kifli)* | Baca, Tulis, Usulkan Perubahan, Kelola Tag | Draft preview, `propose_update`, `flag_mismatch`, Two-Way MCP |
| **Viewer / Marketing** *(mis. Andi)* | Baca-saja (*Read-Only*), Export `.md`/PDF | Hanya `verified` + `ai_safe`, Context Pack, Read & Feedback MCP |

## 4. Strategi Pricing & Monetisasi (4 Tier)

| Tier | Target & Kapasitas | Fitur Utama | Skema Harga / Metode |
| :--- | :--- | :--- | :--- |
| **Free (Local-First)** | Semua orang, 100% lokal di browser | Unlimited notes, `#nested/tag`, pencarian lokal, Export `.md`/`.html`/PDF, Backup/Restore JSON/ZIP | **Rp0** selamanya |
| **Pro Individual Contributor** | **1 user** (tanpa RBAC) | Cloud Sync (maks. 3 perangkat), *Public Share Link*, akses fitur personal Phase 2 (*AI Context Pack* & MCP personal) | Bulanan / Tahunan via **QRIS** *(validasi: ~Rp15rb–20rb/bln atau ~Rp120rb–149rb/thn)* |
| **Pro Team** | **Sampai 10 user** | Semua fitur Pro + Shared Workspace, **RBAC penuh** (`Owner`, `Editor`, `Viewer`), Audit Log RBAC, fitur kolaborasi Phase 2 | Paket Tim Bulanan / Tahunan via **QRIS** *(harga ditetapkan saat validasi)* |
| **Enterprise** | **>10 user / kebutuhan khusus** | Kustomisasi kuota, dukungan prioritas, opsi *self-host* / SLA / integrasi khusus | **Chat Admin** |

*Catatan pemasaran:* Hindari janji "Lifetime / sekali bayar selamanya" demi keberlanjutan biaya VPS mandiri.