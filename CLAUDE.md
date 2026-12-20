# CLAUDE.md

Shazydoc: catatan Markdown local-first. Go (stdlib, tanpa dependensi) meng-embed `web/`. Frontend Vanilla JS ES modules, tanpa framework, dibundel esbuild ke `web/dist/` (tidak di-commit).

## Perintah
- Build frontend: `npm run build` (wajib sebelum `go run`/`go build`)
- Jalankan: `go run ./cmd/shazydoc` (port dari `PORT`, default 8080)
- Tes: `npm test && go test ./...`

## Aturan
- Rencana kerja ada di `docs/0004_phase_1_task.md` (milestone M1–M6). Keamanan: `docs/0006_security_base_line.md`.
- Jaga CSP: tidak boleh skrip inline, CDN, atau `unsafe-*` di halaman utama. Style yang disuntik runtime pakai nonce (`CSP_NONCE` di `editor.js`). Mermaid hanya di iframe `/mermaid-frame.html`.
- Jangan pakai `innerHTML` untuk teks user. Render Markdown lewat `exporter.js` (markdown-it `html:false` + DOMPurify).
- Aturan tag diubah di `shared/test-vectors/tags.json` dulu; parser JS (`web/js/parser.js`) dan Go (`internal/core/tags.go`) harus lulus vektor yang sama.
- Skema catatan 10 field dan aturan last-write-wins ada di `docs/0002_stack_decision.md` §3. Versi kalah masuk store `history`.
- Versi npm dikunci exact. Jangan tambah dependensi tanpa alasan jelas; user tidak suka over-engineering.
- Teks UI dalam Bahasa Indonesia.
