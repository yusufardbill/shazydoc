# Shazydoc — Phase 2 Tasks (AI Context & Dual MCP)

**Status Dokumen:** Siap Eksekusi (Pasca Phase 1 & Security Gate Phase 1 lulus)  
**Fokus Phase 2:** Mengaktifkan lapisan kecerdasan konteks lintas *role* (`Backend / Rozak`, `Frontend / Kifli`, `Marketing / Andi`) di atas fondasi Phase 1 tanpa merombak skema database maupun format `.md` kanonik.

---

## Peta Eksekusi Phase 2 (Vertical Slices)

### P2.1 — Role Lens Compiler & Filter YAML Frontmatter
* [ ] Aktifkan parser & penyaring blok `<!-- role:backend-only -->` dan `<!-- /role:backend-only -->` di backend Golang (`internal/core/`) dan *client preview* (`web/js/parser.js`) dengan *test vector* JSON bersama.
* [ ] Implementasikan filter dinamis berdasarkan `status` (`verified` vs `draft` vs `needs_review` vs `deprecated`), `roles`, dan flag `ai_safe: true`.
* [ ] **Zero-Trust Server Filtering:** Pastikan API Go memangkas blok internal *sebelum* JSON dikirim ke browser `viewer/marketing` (bukan disembunyikan via CSS/JS).
* [ ] Tampilkan penanda visual `last_verified` dan peringatan otomatis *stale context* jika dokumen sudah lama tidak diverifikasi ulang atau kode sumber berubah.

### P2.2 — AI Context Pack Compiler (Untuk Alat AI Non-MCP)
* [ ] Bangun modal **Compile AI Context Pack** (acuan Layar 4 Stitch) dengan kontrol target lensa (`Backend`, `Frontend`, `Marketing`).
* [ ] Tambahkan toggle: `Verified docs only`, `AI-Safe only`, `Include system header` (instruksi anti-halusinasi), dan `Include freshness date`.
* [ ] Hitung estimasi ukuran bundle (jumlah dokumen, karakter, KB, dan estimasi token).
* [ ] Sediakan aksi **Copy Context Pack**, **Download `.md`**, dan **Read-Only Feed URL** (wajib header `Cache-Control: no-store` dan `X-Robots-Tag: noindex`).

### P2.3 — Automated Secret & PII Scanner (Security Gate)
* [ ] Pasang pemindai otomatis berbasis pola dan entropi pada jalur kompilasi *Context Pack*, *Read-Only Feed URL*, dan `propose_update`.
* [ ] Deteksi potensi kebocoran API key, token JWT, string koneksi DB, atau URL staging internal di luar blok `backend-only`.
* [ ] Jika terdeteksi, tahan ekspor/publikasi otomatis sampai manusia meninjau dan menyetujui.

### P2.4 — AI Review Queue & Diff Viewer (`base_version`)
* [ ] Bangun UI **AI Review Queue** (acuan Layar 3 Stitch) untuk menampung draf `propose_update` dan laporan `flag_mismatch`.
* [ ] Wajibkan pengecekan `base_version` pada setiap penulisan draf (manusia maupun AI) untuk mencegah *silent overwrite*.
* [ ] Terapkan **Human-Only Verify**: kunci keras di server agar permintaan dengan `author_type: ai-agent` selalu ditolak jika mencoba mengubah `draft → verified`, menyalakan `ai_safe: true`, atau menghapus permanen.
* [ ] **Anti Indirect Prompt Injection di Diff:** Tampilkan karakter Unicode tersembunyi (*zero-width* / *bidi override*) pada tampilan *diff* agar *reviewer* manusia tidak tertipu saat menekan *Verify*.

### P2.5 — Dual MCP Server (Read & Feedback vs Two-Way Developer)
* [ ] Pisahkan secara tegas dua endpoint/server MCP:
  * **Read & Feedback MCP** (Marketing / Observer): hanya mengekspos `list_docs`, `get_doc`, `search_context`, dan `flag_mismatch`. Terkunci otomatis pada `verified_only + ai_safe`.
  * **Developer Two-Way MCP** (Backend / Frontend): mengekspos `get_doc`, `propose_update` (wajib `base_version`), dan `flag_mismatch`.
* [ ] Implementasikan **Scoped Role Tokens**: terikat ke `(workspace_id, user_id, role, scope)`, disimpan dalam bentuk **hash** di DB, ditampilkan sekali saat dibuat, punya masa berlaku, dan dilengkapi tombol **Rotate / Revoke** instan.
* [ ] **Anti-Override Role:** Server wajib mengabaikan argumen `role` yang dikirim AI client dan selalu memaksa filter sesuai role yang tertanam pada token.
* [ ] Pasang *rate limit* per token untuk `propose_update` dan `flag_mismatch` agar antrean review tidak kebanjiran.

### P2.6 — CLI Bridge Golang & GitHub One-Way Sync
* [ ] Bangun perintah CLI Golang lokal (`pull --role <role>`, `propose <file.md> --base <ver>`, `pack --role <role>`).
* [ ] **Anti-Path Traversal:** Kunci operasi baca/tulis CLI & MCP lokal hanya di dalam direktori workspace yang diizinkan (tolak `../` dan *symlink* ke luar folder proyek).
* [ ] Implementasikan **GitHub One-Way Sync** (repo/OpenAPI → folder Markdown) menggunakan GitHub App berizin minimal (`Contents: Read-only`), verifikasi signature `X-Hub-Signature-256`, dan proteksi anti-SSRF.

---

## Kriteria Selesai (DoD Phase 2)
* [ ] Satu file `.md` kanonik (`Contract API Checkout`) dapat dikompilasi menjadi irisan konteks berbeda untuk **Rozak (Backend)**, **Kifli (Frontend)**, dan **Andi (Marketing)** tanpa kebocoran blok internal.
* [ ] **Andi** dapat menyalin *AI Context Pack* atau mengakses *Read & Feedback MCP* dengan jaminan hanya konten `verified` + `ai_safe` yang masuk.
* [ ] Coding agent **Rozak/Kifli** dapat mengirim `propose_update` lewat MCP/CLI dengan `base_version`, tetapi **gagal** jika mencoba melakukan *self-verify*.
* [ ] Seluruh poin **Security Gate Phase 2** di `docs/0006_security_base_line.md` lulus uji.