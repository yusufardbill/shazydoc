// Images in notes: ![alt](img:<id>), where id is the SHA-256 of the stored
// bytes. A pasted or dropped picture is resized in the browser (longest side
// 1600 px, WebP), kept in IndexedDB, and uploaded by sync (sync.js) to the
// note's space. The same picture is stored once.
export const MAX_SIDE = 1600;
export const QUALITY = 0.82;
export const MAX_INPUT = 25 * 1024 * 1024; // what we'll try to read
export const MAX_STORED = 2 * 1024 * 1024; // after resizing; the server's limit too
const INPUT_TYPES = /^image\/(?:png|jpeg|webp|gif|bmp|avif)$/;

const IMAGE_URL = /^img:([0-9a-f]{64})$/;
export const imageId = (url) => IMAGE_URL.exec(String(url).trim())?.[1] ?? null;

// Every image id a note's Markdown refers to.
export function imageIds(text) {
  const ids = new Set();
  for (const m of String(text).matchAll(/\]\(img:([0-9a-f]{64})[\s)]/g)) ids.add(m[1]);
  return [...ids];
}

// Scale (w, h) down so the longer side is at most max.
export function fitSize(w, h, max = MAX_SIDE) {
  const s = Math.min(1, max / Math.max(w, h, 1));
  return { width: Math.max(1, Math.round(w * s)), height: Math.max(1, Math.round(h * s)) };
}

// Alt text from a file name: "release-plan_v2.png" -> "release plan v2".
// Pasted screenshots are called image.png, which says nothing.
export function altFromName(name) {
  const base = String(name || '').replace(/\.[a-z0-9]{1,5}$/i, '').replace(/[-_]+/g, ' ').replace(/\s+/g, ' ').trim();
  const alt = /^(image|img|screenshot|untitled|)$/i.test(base) ? 'Image' : base.slice(0, 80);
  return alt.replace(/[\\[\]]/g, (c) => `\\${c}`);
}

export const imageMarkdown = (alt, id) => `![${alt}](img:${id})`;

export const extOf = (type) => ({ 'image/webp': 'webp', 'image/jpeg': 'jpg', 'image/png': 'png', 'image/gif': 'gif' })[type] || null;
export const typeOfExt = (ext) => ({ webp: 'image/webp', jpg: 'image/jpeg', jpeg: 'image/jpeg', png: 'image/png', gif: 'image/gif' })[String(ext).toLowerCase()] || null;

export async function sha256Hex(bytes) {
  const d = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes));
  return Array.from(d, (b) => b.toString(16).padStart(2, '0')).join('');
}

const toBlob = (canvas, type, q) => new Promise((resolve) => canvas.toBlob(resolve, type, q));

// File -> { id, type, blob, size } ready to store. Throws with a message for
// the user. A small GIF is kept as it is, so it stays animated.
export async function prepareImage(file) {
  if (!INPUT_TYPES.test(file.type)) throw new Error("Only PNG, JPEG, WebP and GIF images can be added.");
  if (file.size > MAX_INPUT) throw new Error('This image is too large (max 25 MB).');
  let blob = file;
  if (!(file.type === 'image/gif' && file.size <= MAX_STORED)) {
    let bmp;
    try { bmp = await createImageBitmap(file); } catch (_) { throw new Error("This image couldn't be read."); }
    const { width, height } = fitSize(bmp.width, bmp.height);
    const canvas = document.createElement('canvas');
    canvas.width = width;
    canvas.height = height;
    const ctx = canvas.getContext('2d');
    ctx.drawImage(bmp, 0, 0, width, height);
    blob = await toBlob(canvas, 'image/webp', QUALITY);
    if (!blob || blob.type !== 'image/webp') {
      // No WebP encoder (older Safari): JPEG on white, since JPEG has no
      // transparency.
      ctx.globalCompositeOperation = 'destination-over';
      ctx.fillStyle = '#fff';
      ctx.fillRect(0, 0, width, height);
      blob = await toBlob(canvas, 'image/jpeg', QUALITY);
    }
    bmp.close?.();
    for (let q = 0.65; blob && blob.size > MAX_STORED && q > 0.3; q -= 0.15) blob = await toBlob(canvas, blob.type, q);
    if (!blob) throw new Error("This image couldn't be read.");
    if (blob.size > MAX_STORED) throw new Error('This image is too large even after resizing.');
  }
  const bytes = new Uint8Array(await blob.arrayBuffer());
  return { id: await sha256Hex(bytes), type: blob.type, blob, size: blob.size };
}
