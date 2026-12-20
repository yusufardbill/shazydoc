# Shazydoc — Urutan Tugas Phase 1 (Vertical Slices)

Panduan eksekusi berurutan untuk *coding agent*. Selesaikan dan uji satu *slice* utuh sebelum lanjut ke *slice* berikutnya.

## Slice 1 — App Shell, Design Tokens & Static Server Go
- [ ] Inisialisasi module Go dan static file server lokal yang membungkus folder `web/`.
- [ ] Terapkan `tokens.css` (Light Mode Alabaster & Dark Mode Warm Charcoal) serta font Google (`Inter`, `Newsreader`, `JetBrains Mono`).
- [ ] Bangun layout 3 kolom *collapsible* (Sidebar, Note List, Editor Pane) + tombol *Focus Mode* (`Esc` untuk keluar).
- [ ] Pastikan transisi Light/Dark mulus dan responsif dasar di desktop & mobile.

## Slice 2 — Core Editor (CodeMirror 6)
- [ ] Bundel CodeMirror 6 ringan (`@codemirror/lang-markdown`) via `esbuild` ke dalam `web/js/`.
- [ ] Terapkan *live decoration* (sembunyikan marker `#` saat tidak aktif), kursor vertikal tipis 2px *terracotta* `|`, dan *floating bubble toolbar* (`B`, `I`, `</>`, Link, Tag) saat teks diblok.
- [ ] Pastikan tidak ada toolbar permanen di atas editor.

## Slice 3 — Local Storage (IndexedDB), CRUD & Parser Tag
- [ ] Implementasikan `web/js/db.js` dengan skema 9 field siap-sync (`id`, `title`, `snippet`, `content_md`, `is_pinned`, `is_trashed`, `updated_at`, `deleted_at`, `version`).
- [ ] Buat fitur All Notes, Pinned, Trash, dan pencarian dasar.
- [ ] Bangun parser `#nested/tag` yang mengabaikan `#heading`, *code block*, warna hex, dan URL fragment; uji dengan `shared/test-vectors/`.
- [ ] Tambahkan permintaan *persistent storage* & tombol Export/Import `.md` + Backup/Restore JSON/ZIP.

## Slice 4 — Produktivitas, Quick Switcher (`⌘K`) & Polish
- [ ] Bangun modal Quick Switcher (`⌘K`) untuk cari catatan dan tag dari keyboard.
- [ ] Tambahkan *custom context menu* (dengan fallback `Shift + Klik Kanan`) dan Empty State (`⌘N`).
- [ ] Implementasikan *App-as-a-Landing-Page* (animasi *typewriter* khusus pengunjung baru tanpa catatan lokal).
- [ ] Optimasi tampilan mobile (`390×844`) dengan *bottom accessory bar* (`#`, `B`, `I`, `☐`, `Tag`).

## Slice 5 — RBAC User, Auth Ringan & Pricing UI
- [ ] Bangun endpoint Go (Chi) + migrasi PostgreSQL untuk `users`, `workspaces`, `workspace_members`, dan `devices`.
- [ ] Implementasikan middleware RBAC (`owner`, `editor`, `viewer`) di backend dan guard UI di frontend.
- [ ] Buat modal/halaman **Pricing** (Free Local-First vs Pro Bulanan/Tahunan dengan QRIS/SPayLater) dan drawer *Sync / Account*.
- [ ] Tambahkan alur migrasi satu arah dari IndexedDB lokal ke akun cloud saat user upgrade.

---
**Gerbang Lanjut Phase 2:** Setelah seluruh Slice 1–5 stabil dan lulus uji di desktop/mobile, lanjutkan ke pengembangan *Role Lens Filter*, *AI Context Pack Compiler*, *AI Review Queue*, dan *Dual MCP Server*.