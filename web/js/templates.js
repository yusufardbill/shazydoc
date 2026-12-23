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
import feIntegration from '../../shared/templates/fe-integration.md';
import specState from '../../shared/templates/spec-state.md';
import specDiscovery from '../../shared/templates/spec-discovery.md';
import specRecon from '../../shared/templates/spec-recon.md';
import specBrd from '../../shared/templates/spec-brd.md';
import specSrd from '../../shared/templates/spec-srd.md';
import specPlan from '../../shared/templates/spec-plan.md';
import specVerification from '../../shared/templates/spec-verification.md';
import specHandoff from '../../shared/templates/spec-handoff.md';
import { titleRange } from './templatetitle.js';

const BODIES = {
  adr, prd, gherkin, hla, rfc, 'bug-report': bugReport, 'meeting-notes': meetingNotes, 'api-contract': apiContract,
  'fe-integration': feIntegration,
  'spec-state': specState, 'spec-discovery': specDiscovery, 'spec-recon': specRecon, 'spec-brd': specBrd,
  'spec-srd': specSrd, 'spec-plan': specPlan, 'spec-verification': specVerification, 'spec-handoff': specHandoff,
};

// pack groups templates used together; the menu shows each pack as a submenu.
export const PACKS = { spec: 'Spec before code' };

export const TEMPLATES = index.map((t) => ({ id: t.id, name: t.name, description: t.description, pack: t.pack || '', body: BODIES[t.id] }));

export { titleRange };
