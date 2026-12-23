// Small stroke icons built with createElementNS (no innerHTML).
const NS = 'http://www.w3.org/2000/svg';
const P = {
  sidebar: ['M4 5h16v14H4z', 'M9 5v14'],
  note: ['M7 3h7l5 5v13H7z', 'M14 3v5h5', 'M10 13h6', 'M10 17h6'],
  pin: ['M9 4h6l-1 6 3 3v1H7v-1l3-3z', 'M12 14v6'],
  trash: ['M4 7h16', 'M9 7V4h6v3', 'M6 7l1 13h10l1-13'],
  moon: ['M20 14.5A8 8 0 1 1 9.5 4a6.5 6.5 0 0 0 10.5 10.5z'],
  sun: ['M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8z', 'M12 2v2', 'M12 20v2', 'M4.9 4.9l1.4 1.4', 'M17.7 17.7l1.4 1.4', 'M2 12h2', 'M20 12h2', 'M4.9 19.1l1.4-1.4', 'M17.7 6.3l1.4-1.4'],
  search: ['M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14z', 'M20 20l-4-4'],
  plus: ['M12 5v14', 'M5 12h14'],
  template: ['M4 4h16v5H4z', 'M4 13h7v7H4z', 'M15 13h5v7h-5z'],
  back: ['M15 5l-7 7 7 7'],
  chevron: ['M6 9l6 6 6-6'],
  expand: ['M14 4h6v6', 'M10 20H4v-6', 'M20 4l-7 7', 'M4 20l7-7'],
  download: ['M12 4v11', 'M7 10l5 5 5-5', 'M5 20h14'],
  more: ['M12 6h.01', 'M12 12h.01', 'M12 18h.01'],
  link: ['M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1', 'M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1'],
  hash: ['M5 9h14', 'M5 15h14', 'M10 4L8 20', 'M16 4l-2 16'],
  checkbox: ['M5 5h14v14H5z'],
  keyboard: ['M3 6h18v10H3z', 'M7 10h.01', 'M11 10h.01', 'M15 10h.01', 'M8 13h8', 'M9 19l3 2 3-2'],
  tag: ['M3 12V4h8l10 10-8 8z', 'M7.5 7.5h.01'],
  bolt: ['M13 3L5 14h6l-1 7 8-11h-6z'],
  user: ['M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8z', 'M4 20a8 8 0 0 1 16 0'],
  close: ['M6 6l12 12', 'M18 6L6 18'],
  review: ['M4 13l2.5-8h11l2.5 8', 'M4 13v6h16v-6', 'M4 13h5l1.5 2h3l1.5-2h5'],
};

export function icon(name, cls = 'ico') {
  const svg = document.createElementNS(NS, 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('class', `${cls} ico-${name}`);
  svg.setAttribute('aria-hidden', 'true');
  for (const d of P[name] || []) {
    const p = document.createElementNS(NS, 'path');
    p.setAttribute('d', d);
    svg.appendChild(p);
  }
  return svg;
}

export function hydrateIcons(root = document) {
  for (const el of root.querySelectorAll('i[data-icon]')) el.replaceWith(icon(el.dataset.icon));
}
