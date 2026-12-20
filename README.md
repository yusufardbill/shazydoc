# Shazydoc

Catatan Markdown local-first. M1 (MVP) jalan 100% di browser: data di IndexedDB, tanpa akun. Satu binary Go meng-embed frontend statis.

Rencana lengkap: `docs/0001_roadmap.md`, milestone Phase 1: `docs/0004_phase_1_task.md`.

## Jalankan lokal

Butuh Node 22+ dan Go 1.23+.

```sh
npm ci
npm run build          # bundel ke web/dist (wajib sebelum go run/build)
go run ./cmd/shazydoc  # http://localhost:8080
```

`npm run watch` untuk rebuild otomatis saat edit `web/js`. Ganti port lewat `PORT=8099`.

## Tes

```sh
npm test               # parser tag, LWW, export (node --test)
go test ./...          # parser tag Go (vektor sama), server & header keamanan
npm audit
```

Parser tag JS dan Go diuji dengan file yang sama: `shared/test-vectors/tags.json`. Ubah aturan tag di sana dulu.

## Deploy (Dokploy)

1. Di Dokploy buat Application, sumber repo ini, build type **Dockerfile** (path `Dockerfile`).
2. Port container `8080`. Env opsional: `PORT`.
3. Domain `note.shaziadev.id`, aktifkan HTTPS (Let's Encrypt lewat Traefik Dokploy).
4. Deploy. Image sudah punya `HEALTHCHECK` (`/shazydoc healthcheck` → `GET /healthz`).

Build image menjalankan `npm test` dan `go test` sendiri, jadi build gagal kalau tes merah.

Server mengirim HSTS, jadi domain ini harus selalu lewat HTTPS.

## Catatan keamanan

- CSP: `script-src 'self'`, tanpa CDN. Font di-host sendiri.
- CodeMirror menyisipkan `<style>`, jadi `index.html` dilayani dengan nonce acak per respons (`__CSP_NONCE__` diganti server, `Cache-Control: no-store`).
- Mermaid (±5 MB) hanya diunduh saat catatan punya blok ```` ```mermaid ````, dirender di iframe `/mermaid-frame.html` dengan CSP sendiri, `securityLevel: 'strict'`, lalu ditampilkan sebagai `<img>`.
- Markdown dirender `markdown-it` dengan `html: false` lalu DOMPurify.
- Semua versi npm dikunci exact di `package.json` + `package-lock.json`.
