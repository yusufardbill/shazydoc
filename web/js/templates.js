// Built-in note templates. The text lives in shared/templates, so the MCP
// servers offer the same set; esbuild bundles the .md files as strings.
import index from '../../shared/templates/index.json';
import adr from '../../shared/templates/adr.md';
import prd from '../../shared/templates/prd.md';
import gherkin from '../../shared/templates/gherkin.md';
import hla from '../../shared/templates/hla.md';
import rfc from '../../shared/templates/rfc.md';
import bugReport from '../../shared/templates/bug-report.md';
import meetingNotes from '../../shared/templates/meeting-notes.md';
import apiContract from '../../shared/templates/api-contract.md';
import { titleRange } from './templatetitle.js';

const BODIES = { adr, prd, gherkin, hla, rfc, 'bug-report': bugReport, 'meeting-notes': meetingNotes, 'api-contract': apiContract };

export const TEMPLATES = index.map((t) => ({ id: t.id, name: t.name, description: t.description, body: BODIES[t.id] }));

export { titleRange };
