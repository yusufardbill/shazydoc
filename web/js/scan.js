// Secret and PII scanner, mirroring internal/core/scan.go (same rules, same
// order, same shared/test-vectors/scan.json). The browser uses it to warn
// before a context pack is copied; the server's scan is the one enforced.
// Fingerprints are server-only, so findings here carry none.

import { fenceOf } from './parser.js';
import { roleMarker } from './lens.js';

const S = ' \\t\\n\\f\\r'; // Go's \s
const RULES = [
  ['private_key', 'Private key', /-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----/dg],
  ['aws_access_key', 'AWS access key', /\b(?:AKIA|ASIA)[0-9A-Z]{16}\b/dg],
  ['github_token', 'GitHub token', /\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36,}|\bgithub_pat_[A-Za-z0-9_]{22,}/dg],
  ['slack_token', 'Slack token', /\bxox[abposr]-[A-Za-z0-9-]{10,}/dg],
  ['stripe_key', 'Stripe key', /\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}/dg],
  ['google_api_key', 'Google API key', /\bAIza[0-9A-Za-z_-]{35}/dg],
  ['ai_api_key', 'AI provider API key', /\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}/dg],
  ['shazydoc_token', 'Shazydoc token', /\bshz_[a-z]+_[A-Za-z0-9_-]{43}/dg],
  ['jwt', 'JWT', /\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}/dg],
  [
    'connection_string',
    'Connection string with password',
    new RegExp(`\\b(?:postgres(?:ql)?|mysql|mariadb|mongodb(?:\\+srv)?|rediss?|amqps?|mssql|sqlserver)://[^${S}:/@]+:[^${S}@/]+@[^${S}/]+`, 'dg'),
  ],
  ['internal_url', 'Internal or staging URL', new RegExp(`\\bhttps?://[^${S}/:?#<>"'\`)\\]]+`, 'dg'), internalURL],
  [
    'generic_secret',
    'Secret assignment',
    /\b(?:api[_-]?key|secret[_-]?key|client[_-]?secret|access[_-]?token|auth[_-]?token|secret|token|password|passwd|pwd)\b["']?[ \t\n\f\r]*[:=][ \t\n\f\r]*["']?([A-Za-z0-9_+/=.-]{12,})/dgi,
    highEntropy,
    1,
  ],
  ['email', 'Email address', /\b[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}\b/dg, realEmail],
  ['card_number', 'Card number', /\b\d(?:[ -]?\d){12,18}\b/dg, luhn],
];
const MAX_FINDINGS = 100;

function ipv4(host) {
  const parts = host.split('.');
  if (parts.length !== 4) return null;
  const n = [];
  for (const p of parts) {
    if (!/^(0|[1-9][0-9]{0,2})$/.test(p) || Number(p) > 255) return null;
    n.push(Number(p));
  }
  return n;
}

function internalURL(v) {
  let host = v.slice(v.indexOf('://') + 3).toLowerCase();
  if (host.endsWith('.')) host = host.slice(0, -1);
  const ip = ipv4(host);
  if (ip) {
    const [a, b] = ip;
    return a === 10 || a === 127 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 169 && b === 254) || ip.every((x) => x === 0);
  }
  if (host === 'localhost') return true;
  if (['.localhost', '.local', '.internal', '.lan', '.corp', '.intranet', '.home.arpa'].some((s) => host.endsWith(s))) return true;
  return host.split('.').some((label) =>
    ['staging', 'stg', 'preprod', 'uat', 'internal', 'intranet'].some((w) => label === w || label.startsWith(`${w}-`) || label.endsWith(`-${w}`)),
  );
}

function entropy(s) {
  const counts = new Map();
  let n = 0;
  for (const ch of s) {
    counts.set(ch, (counts.get(ch) || 0) + 1);
    n++;
  }
  let h = 0;
  for (const c of counts.values()) {
    const p = c / n;
    h -= p * Math.log2(p);
  }
  return h;
}

function highEntropy(v) {
  return entropy(v) >= 3.5 && /[0-9+/_\-=]/.test(v);
}

function realEmail(v) {
  const d = v.slice(v.lastIndexOf('@') + 1).toLowerCase();
  if (['example.com', 'example.org', 'example.net'].some((x) => d === x || d.endsWith(`.${x}`))) return false;
  return !['.example', '.test', '.invalid', '.localhost'].some((s) => d.endsWith(s));
}

function luhn(v) {
  const digits = [...v].filter((c) => c >= '0' && c <= '9').map(Number);
  if (digits.length < 13 || digits.length > 19) return false;
  let sum = 0;
  for (let i = digits.length - 1; i >= 0; i--) {
    let d = digits[i];
    if ((digits.length - 1 - i) % 2 === 1) {
      d *= 2;
      if (d > 9) d -= 9;
    }
    sum += d;
  }
  return sum % 10 === 0;
}

function mask(v) {
  const r = Array.from(v);
  return `${r.slice(0, r.length <= 8 ? 1 : 4).join('')}… (${r.length} chars)`;
}

// scan returns [{ rule, label, line, excerpt }] in line order.
export function scan(text) {
  const out = [];
  const stack = [];
  let open = null;
  const lines = String(text ?? '').split('\n');
  for (let i = 0; i < lines.length; i++) {
    const bare = lines[i].replace(/\r$/, '');
    const mk = open === null ? roleMarker(bare) : null;
    if (mk) {
      if (mk.open) stack.push(mk.name);
      else {
        const j = stack.lastIndexOf(mk.name);
        if (j !== -1) stack.length = j;
      }
      continue;
    }
    const f = fenceOf(bare);
    if (f) {
      if (open === null) {
        if (!(f.ch === '`' && f.rest.includes('`'))) open = f;
      } else if (f.ch === open.ch && f.n >= open.n && f.rest.trim() === '') {
        open = null;
      }
    }
    if (stack.includes('backend')) continue;
    const spans = [];
    for (const [rule, label, re, check, group = 0] of RULES) {
      re.lastIndex = 0;
      for (const m of bare.matchAll(re)) {
        const [s, e] = m.indices[0];
        if (spans.some(([a, b]) => s < b && a < e)) continue;
        const [vs, ve] = m.indices[group];
        const v = bare.slice(vs, ve);
        if (check && !check(v)) continue;
        spans.push([s, e]);
        out.push({ rule, label, line: i + 1, excerpt: mask(v) });
        if (out.length >= MAX_FINDINGS) return out;
      }
    }
  }
  return out;
}
