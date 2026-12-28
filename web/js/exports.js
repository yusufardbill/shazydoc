// Exports and backups with the libraries they need (markdown-it, DOMPurify,
// fflate). app.js loads this after the first screen; import it only through
// import(), or all of it moves back into the first download.
import DOMPurify from 'dompurify';
import { setPurifier } from './exporter.js';

setPurifier(DOMPurify);

export { DOMPurify };
export * from './exporter.js';
