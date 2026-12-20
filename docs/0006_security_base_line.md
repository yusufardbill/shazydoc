# Shazydoc — Security Baseline & DoD Checklist

**Status Dokumen:** Aktif (Wajib Lulus Sebelum Rilis)
**Berlaku Untuk:** Frontend (Vanilla JS + CodeMirror 6), Backend (Golang + PostgreSQL), CLI, dan Dual MCP Server.

Dokumen ini menjadi acuan wajib bagi *coding agent* maupun *reviewer* manusia. Karena **Auth, RBAC, dan Pricing (QRIS)** sudah ditarik ke **Phase 1**, seluruh kontrol keamanan di Bagian 1 wajib selesai **sebelum Phase 1 rilis publik** (milestone M6). M1 (MVP local-first) cukup lulus Bagian 1A karena belum ada akun maupun pembayaran.

---

## 1. Security Phase 1 — UI, Base Functional, RBAC & Pricing

### A. Frontend, Rendering Markdown & Browser Hardening
* **Anti-XSS Ketat:** Seluruh hasil render Markdown, preview catatan, metadata YAML frontmatter, *Public Share Link* (`/p/<slug>`), dan hasil *Export `.html`* wajib disanitasi dengan *allowlist* ketat. Blokir `<script>`, inline event handler (`onclick`, `onerror`, dll.), serta skema URI `javascript:` dan `data:` berbahaya. Larang penyisipan string user langsung ke DOM mentah (`innerHTML`); gunakan *text node* atau sanitizer terverifikasi.
* **Safe Parser & Anti-ReDoS:** Parser YAML frontmatter, `#nested/tag`, dan blok `<!-- role:... -->` (di JS maupun Go) wajib memakai mode aman tanpa eksekusi tipe kustom, membatasi kedalaman/ukuran input, serta diuji terhadap *YAML anchor bomb* dan input panjang ekstrem.
* **Security Headers & CSP:** Terapkan header berikut pada server produksi:
  * `Content-Security-Policy` ketat: `script-src 'self'` tanpa `unsafe-inline`/`unsafe-eval`. CodeMirror menyisipkan `<style>`, jadi `style-src` memakai nonce acak per respons (bukan `unsafe-inline`). Mermaid dirender di iframe same-origin `/mermaid-frame.html` yang punya CSP sendiri (satu-satunya tempat `style-src 'unsafe-inline'`, tetap tanpa skrip inline), `securityLevel: 'strict'`, SVG disanitasi lalu ditampilkan sebagai `<img>`.
  * `X-Content-Type-Options: nosniff`
  * `Strict-Transport-Security` (HSTS)
  * `Referrer-Policy: no-referrer` atau `strict-origin-when-cross-origin`
  * Halaman publik `/p/<slug>` tidak boleh mengeksekusi konten user yang bisa mencuri cookie sesi pengguna login.
* **Supply Chain:** Kunci versi paket *CodeMirror 6* dan dependensi Go (`go.sum`, lockfile), jalankan audit kerentanan di CI, dan hindari CDN pihak ketiga tanpa verifikasi integritas (SRI).

### B. Autentikasi, Sesi & Batas Perangkat
* **Magic Link & Google OAuth:**
  * Token Magic Link wajib acak kriptografis (minimal 256-bit), *single-use*, kadaluwarsa 10–15 menit, dan **disimpan dalam bentuk hash** di database. Pasang *rate limit* per IP dan email untuk mencegah *email bombing* dan *account enumeration*.
  * Google OAuth wajib memvalidasi parameter `state`, PKCE, dan klaim `id_token` (`iss`, `aud`, `exp`).
* **Cookie Sesi & CSRF:** Gunakan cookie `HttpOnly`, `Secure`, `SameSite=Lax` (minimal). Rotasi ID sesi saat login atau saat role berubah. Terapkan proteksi CSRF pada seluruh endpoint mutasi (`POST`, `PUT`, `PATCH`, `DELETE`).
* **Revocation Perangkat:** Saat user mencabut akses perangkat (maks. 3 perangkat aktif), menghapus anggota, atau mengubah role, sesi/token perangkat tersebut wajib langsung diinvalidasi di server—bukan sekadar menghapus token di browser klien.

### C. Otorisasi & RBAC Server-Side (Zero Trust ke Klien)
* **Filter Wajib di Server:** Catatan `draft` dan blok terbatasi seperti `<!-- role:backend-only -->` **tidak boleh** dikirim oleh API Go ke browser `viewer/marketing` lalu disembunyikan dengan CSS/JS. Pemangkasan harus terjadi di server sebelum JSON dikirim.
* **Anti-IDOR & Isolasi Workspace:** Setiap query PostgreSQL wajib memverifikasi kombinasi `(workspace_id, user_id, role)` di sisi server untuk CRUD catatan, pencarian, tag, ekspor, dan billing. Jangan pernah mempercayai `workspace_id` atau `role` yang dikirim klien.
* **Pemisahan Tier Pricing di Server:** Untuk paket **Pro Individual Contributor** (1 user, tanpa RBAC), server wajib menolak endpoint undang anggota / mutasi role. Untuk **Pro Team**, server wajib membatasi maksimal **10 anggota aktif**.
* **Audit Log RBAC:** Catat perubahan sensitif (undang/hapus anggota, ubah role, ubah visibilitas publik/privat, hapus permanen, cabut perangkat) dalam tabel log *append-only* tanpa menyimpan isi catatan.

### D. Pricing, Payment Webhook & Anti-Abuse
* **Callback Pembayaran QRIS** (alur sama dengan `shaziadev-toolbox`):
  * Callback `transaction.paid` dari qr-notifier wajib diverifikasi HMAC-SHA256 (`X-QRN-Signature` atas `timestamp + "." + body`, `X-QRN-Timestamp` maks. selisih 5 menit, perbandingan *constant-time*). Jalur notifikasi DANA mentah wajib Bearer token terpisah.
  * Wajib mencocokkan nominal & mata uang terhadap harga paket di database server (abaikan harga dari klien).
  * Wajib menerapkan **idempotency key** (`X-QRN-Delivery`, unik di database) agar callback berulang tidak memperpanjang masa aktif dua kali.
* **Aktivasi Berbasis Server-State:** Status langganan hanya aktif dari callback `transaction.paid` yang lolos verifikasi di backend, bukan dari halaman *redirect* sukses browser. Saat langganan berakhir, mode baca & ekspor data tetap berjalan (*graceful downgrade*).
* **Rate Limiting & Kuota Payload:** Pasang *rate limit* per IP dan akun pada endpoint login, sinkronisasi, ekspor, *report abuse*, dan `/p/<slug>`. Batasi ukuran maksimal per catatan dan kuota total workspace.

### E. Infrastruktur, Backup & Privasi
* **Backup Terenkripsi & Least Privilege:** Wajib HTTPS di semua jalur, enkripsi arsip backup PostgreSQL sebelum disimpan di luar VPS, uji *restore* berkala, dan pisahkan akun DB runtime aplikasi dari akun migrasi/admin.
* **Secret Management & Error Hygiene:** Larang `.env` dan kredensial masuk repo (pasang *secret scanning*). Gunakan *allowlist* CORS spesifik dan sembunyikan *stack trace* / SQL error pada respons produksi.
* **Kejujuran Privasi & Hak Data:** Nyatakan tegas bahwa mode Cloud **bukan E2E encrypted**, serta beri peringatan risiko perangkat bersama (*shared browser*) di mode lokal. Sediakan fitur ekspor seluruh data dan hapus akun permanen.

---

## 2. Security Phase 2 — AI Context, Role Lens Compiler, Dual MCP & Git Bridge

* **Automated Secret & PII Scanner sebelum `ai_safe`:** Tambahkan pemindai otomatis berbasis pola dan entropi pada jalur kompilasi *Context Pack*, *Read-Only Feed URL*, dan `propose_update`. Jika terdeteksi API key, token JWT, string koneksi DB, atau URL staging internal, tahan proses sampai manusia meninjau.
* **Pertahanan *Indirect Prompt Injection*:**
  * Bungkus output MCP dan *Context Pack* dengan pembatas tegas yang memisahkan instruksi sistem dari isi dokumen.
  * Bersihkan komentar HTML asing saat kompilasi (izinkan hanya penanda blok role resmi).
  * Pada *AI Review Queue*, tampilkan karakter Unicode tersembunyi (*zero-width* atau *bidi override*) di tampilan *diff* agar manusia tidak tertipu saat menekan *Verify*.
* **Scoped Role Tokens & Dual MCP:**
  * Token MCP, CLI, dan *Feed URL* wajib terikat ke `(workspace_id, user_id, role, scope)`, disimpan dalam bentuk **hash**, ditampilkan sekali saat dibuat, punya masa berlaku, serta tombol **Rotate / Revoke** instan.
  * Server wajib mengabaikan argumen `role` dari AI client dan selalu memaksa filter sesuai role yang tertanam pada token.
  * Kunci keras di server: permintaan dengan `author_type: ai-agent` otomatis ditolak saat mencoba mengubah status `draft → verified`, menyalakan `ai_safe: true`, atau menghapus permanen. Batasi laju `propose_update` dan `flag_mismatch` per token.
* **Anti-Path Traversal & Anti-SSRF:**
  * CLI & MCP lokal wajib mengunci operasi file hanya di dalam direktori workspace yang diizinkan (tolak `../` dan *symlink* ke luar folder proyek).
  * *GitHub One-Way Sync* wajib memverifikasi `X-Hub-Signature-256`, memakai izin minimal (`Contents: Read-only`), dan memblokir akses jaringan keluar ke IP lokal/metadata internal.
* **Keamanan *Read-Only Context Feed URL*:** Kirim header `Cache-Control: no-store` dan `X-Robots-Tag: noindex`, catat log akses per token tanpa menyimpan isi dokumen, dan utamakan header `Authorization: Bearer`.

---

## 3. Security Gate Checklist (Wajib Lulus Sebelum Rilis)

| Area | Gate Wajib Phase 1 | Gate Wajib Phase 2 |
| :--- | :--- | :--- |
| **Input & Web** | Sanitasi Markdown/HTML, CSP ketat, *safe* YAML/regex parser | Sanitasi komentar HTML asing & deteksi Unicode tersembunyi di *diff* |
| **Auth & Akses** | Token auth ter-hash, CSRF, *device revoke*, RBAC & filter blok di server, batas 1 vs 10 user, anti-IDOR | *Scoped token* MCP/CLI ter-hash + rotasi, larang override parameter `role` oleh AI |
| **Billing & Abuse** | Verifikasi signature + nominal + idempotency callback QRIS, *rate limit* | *Rate limit* `propose_update`/`flag_mismatch`, kuota *Feed URL*, `no-store` |
| **Data & Rahasia** | HTTPS, backup DB terenkripsi + uji *restore*, *secret scanning* repo, hapus akun | *Automated secret/PII scanner* sebelum `ai_safe`/Context Pack/MCP |
| **Integrasi & Audit** | Audit log RBAC *append-only*, *error hygiene*, disclosure non-E2E | Anti-path traversal (CLI/MCP lokal), webhook signature & *read-only* GitHub App, anti-SSRF |