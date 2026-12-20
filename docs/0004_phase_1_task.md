# Shazydoc — Urutan Tugas Phase 1 (Milestone)

Phase 1 tetap besar (app lokal + akun + sync + RBAC + pricing), tapi dipecah jadi milestone yang masing-masing **bisa di-deploy sendiri**. Selesaikan dan uji satu milestone utuh, deploy, baru lanjut.

Aturan umum tiap milestone:
- `npm test` dan `go test ./...` hijau, `npm audit` bersih.
- Image Docker build dari `Dockerfile` dan healthcheck sehat.
- Gate keamanan yang relevan di `docs/0006_security_base_line.md` lulus untuk milestone itu.

---

## M1 — MVP Local-First (deploy pertama ke `note.shaziadev.id`)

Gratis, tanpa akun, semua data di browser. Ini yang pertama naik ke production.

**App shell & server**
- [x] Go static server (stdlib `net/http`, tanpa dependensi) yang meng-embed `web/`, plus `/healthz` dan subcommand `shazydoc healthcheck` untuk Docker.
- [x] Security header dari Go: CSP ketat `script-src 'self'`, nonce per respons untuk `<style>` CodeMirror, HSTS, `nosniff`, `Referrer-Policy`, `Permissions-Policy`, `frame-ancestors 'none'`.
- [x] `tokens.css` Light (Alabaster) & Dark (Warm Charcoal). Font `Inter`, `Newsreader`, `JetBrains Mono` **di-host sendiri** (paket `@fontsource-variable`), bukan Google Fonts.
- [x] Layout 3 kolom *collapsible* + Focus Mode (`Esc` untuk keluar), transisi Light/Dark tanpa kedip.

**Editor**
- [x] CodeMirror 6 (`@codemirror/lang-markdown`) dibundel `esbuild` ke `web/dist/`.
- [x] *Live decoration* (marker `#`, `**`, `_`, link disembunyikan saat baris tidak aktif), kursor 2px terracotta, *floating bubble toolbar* (`B`, `I`, `</>`, Link, Tag). Tanpa toolbar permanen.
- [x] **Mermaid lazy-loaded**: blok ```` ```mermaid ```` dirender jadi diagram di editor, export `.html`, dan PDF. Library Mermaid (±5 MB) **hanya diunduh saat ada blok mermaid**, di-host sendiri, `securityLevel: 'strict'`, dirender di iframe same-origin dengan CSP sendiri, SVG disanitasi DOMPurify lalu ditampilkan sebagai `<img>` (skrip di SVG tidak jalan).

**Storage & data**
- [x] IndexedDB dengan skema 10 field siap-sync (lihat `docs/0002_stack_decision.md` §3A) + store `history`.
- [x] All Notes, Pinned, Trash, pencarian, filter tag.
- [x] Parser `#nested/tag` (abaikan `#heading`, code block/inline code, warna hex, URL fragment). JS dan Go diuji dengan vektor yang sama di `shared/test-vectors/tags.json`.
- [x] Permintaan *persistent storage*, Export `.md`/`.html`/PDF (print), Import `.md`, Backup/Restore JSON & ZIP.
- [x] Restore memakai aturan sync **last-write-wins**; versi yang kalah masuk `history` (sama dengan aturan cloud nanti).

**Produktivitas & polish**
- [x] Quick Switcher `⌘K` / `Ctrl+K` (catatan + tag).
- [x] Context menu kustom (fallback menu browser: `Shift + Klik Kanan`) dan Empty State (`⌘N`; di browser pakai `Ctrl+Alt+N` karena `Ctrl+N` dipakai browser).
- [x] *App-as-a-Landing-Page*: animasi typewriter untuk pengunjung baru tanpa catatan lokal.
- [x] Mobile `390×844` dengan *bottom accessory bar* (`#`, `B`, `I`, `☐`, Tag).

**Deploy**
- [x] Dockerfile multi-stage (Node build → Go build → distroless nonroot), `HEALTHCHECK`, port `8080`. Tes JS dan Go jalan di dalam build.
- [ ] Deploy di Dokploy ke `note.shaziadev.id` (HTTPS via Traefik Dokploy).

---

## M2 — Akun & Sesi

Belum ada sync. Tujuannya user bisa login dan mengelola perangkat.

- [ ] PostgreSQL + migrasi: `users`, `sessions`, `magic_links`, `devices`.
- [ ] Login Magic Link (token 256-bit, di-hash, single-use, kadaluwarsa 15 menit, rate limit per IP & email). Google OAuth (state + PKCE + validasi `id_token`) boleh menyusul di milestone ini juga.
- [ ] Cookie sesi `HttpOnly; Secure; SameSite=Lax`, rotasi sesi saat login, CSRF untuk semua mutasi.
- [ ] Maks. 3 perangkat aktif, cabut perangkat menginvalidasi sesi di server.
- [ ] Drawer *Account* di UI. Mode lokal tetap jalan tanpa login.
- [ ] Router: stdlib `net/http` (pattern Go 1.22+) cukup untuk API ini. Pindah ke Chi hanya kalau middleware-nya mulai repot.

## M3 — Cloud Sync (Pro Individual)

- [ ] Tabel `notes` dan `note_history` di PostgreSQL (kolom sama dengan IndexedDB).
- [ ] Endpoint pull (perubahan sejak `updated_at` terakhir) dan push (dengan `base_version`).
- [ ] Konflik: **last-write-wins** (lihat `docs/0002_stack_decision.md` §3D). Versi yang kalah disimpan ke `note_history`, tidak pernah dibuang diam-diam.
- [ ] Hapus = tombstone (`deleted_at`) supaya penghapusan ikut tersinkron.
- [ ] Migrasi satu arah dari IndexedDB lokal ke akun cloud saat upgrade, dengan backup otomatis dulu.
- [ ] Kuota ukuran per catatan dan total, rate limit endpoint sync.

## M4 — Workspace & RBAC (Pro Team)

- [ ] Tabel `workspaces`, `workspace_members`, `audit_log` (append-only, tanpa isi catatan).
- [ ] Middleware RBAC (`owner`, `editor`, `viewer`) di server; guard UI hanya untuk tampilan.
- [ ] Setiap query memeriksa `(workspace_id, user_id, role)` di server (anti-IDOR).
- [ ] Batas tier di server: Pro Individual menolak undang anggota, Pro Team maks. 10 anggota aktif.
- [ ] Undang/hapus anggota, ubah role, cabut sesi anggota yang dihapus.

## M5 — Pricing & Pembayaran QRIS

Alur pembayaran **sama dengan `shaziadev-toolbox`**. SPayLater dipikirkan nanti, di luar Phase 1.

- [ ] Halaman/modal Pricing 4 tier (lihat `docs/0001_roadmap.md` §4).
- [ ] Order langganan: QRIS dinamis EMVCo dari QRIS statis DANA (tag `54` nominal, CRC16-CCITT-FALSE dihitung ulang), nominal unik per order supaya pembayaran bisa dicocokkan, TTL order, halaman bayar dengan hitung mundur dan polling status.
- [ ] Konfirmasi lewat callback `transaction.paid` dari qr-notifier yang ditandatangani HMAC (`X-QRN-Signature`, `X-QRN-Timestamp` maks. selisih 5 menit, idempotensi `X-QRN-Delivery`), atau notifikasi DANA mentah dengan Bearer token (mode lokal).
- [ ] Nominal dicocokkan dengan harga paket di database server, bukan dari klien. Callback yang sama tidak boleh memperpanjang langganan dua kali.
- [ ] Langganan per periode (bulanan/tahunan), tanpa auto-debit. Saat habis: baca & ekspor tetap jalan (*graceful downgrade*).
- [ ] Enterprise: tombol Chat Admin, tanpa checkout.

## M6 — Share Link & Gate Rilis Publik

- [ ] *Public Share Link* `/p/<slug>` untuk Pro (render tersanitasi, tanpa skrip, `noindex` opsional, rate limit).
- [ ] Seluruh **Security Gate Phase 1** di `docs/0006_security_base_line.md` lulus.
- [ ] Backup PostgreSQL terenkripsi + uji restore.

---
**Gerbang Lanjut Phase 2:** Setelah M1–M6 stabil di desktop/mobile, lanjut ke *Role Lens Filter*, *AI Context Pack Compiler*, *AI Review Queue*, dan *Dual MCP Server*.
