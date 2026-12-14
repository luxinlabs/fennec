// FEN-1264: a Run in cloud failure ("The cloud computer offers no model
// from this sign-in yet") must not stay next to the switch once the models
// arrive or the agent is running in the cloud.
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const source = fs.readFileSync('native/macos/UI/panel.js', 'utf8');
const toggles = source.slice(source.indexOf('const agentToggles = new Map();'), source.indexOf('window.toggleAgentRunInCloud ='));
const catalog = source.slice(source.indexOf('window.renderModelCatalog ='), source.indexOf('// The cloud computer could not list its models.'));
const settle = source.match(/\n\s*(if \(failed\?\.error &&.*\n)/)[1];

function panel() {
  const context = vm.createContext({
    window: {renderAgents() {}}, detectedAgents: [], pendingAgentRender: false,
    gatewayModels: [], gatewayCatalogState: '', gatewayCatalogError: '', gatewayCatalogByID: new Map(),
    currentMenu: null, closeMenu() {}, modelSaveFailed: '', activeTakeoverAgents: new Set(), readyAgents: new Set(), Map, JSON, Array,
  });
  vm.runInContext(toggles.replace('const agentToggles', 'var agentToggles') + catalog, context);
  return context;
}
const failure = {agent: 'codex', action: 'enable', ok: false, code: 'model_unavailable', error: 'Sign-in imported, but the cloud computer has not listed its models yet. Try again in a minute'};
// The row shows the translated reason for this code (FEN-1285).
const shown = '[[i18n:ui.agent_toggle_models_pending]]';

let p = panel();
p.window.renderAgentToggleResult(failure);
assert.equal(p.agentToggles.get('codex').error, shown);
p.window.renderModelCatalog(['codex/gpt-5.6'], []);
assert.equal(p.agentToggles.has('codex'), false, 'the failure stayed after the models arrived');
console.log('PASS a no-model failure clears when the models arrive');

p = panel();
p.window.renderAgentToggleResult(failure);
Object.assign(p, {agent: {id: 'codex'}, enabled: true, route: {status: 'configured'}});
vm.runInContext('var failed = agentToggles.get(agent.id);\n' + settle, p);
assert.equal(p.agentToggles.has('codex'), false, 'the failure stayed after the agent was configured');
console.log('PASS a failure clears once the agent runs in the cloud');

p = panel();
p.window.renderAgentToggleResult(failure);
Object.assign(p, {agent: {id: 'codex'}, enabled: false, route: undefined});
vm.runInContext('var failed = agentToggles.get(agent.id);\n' + settle, p);
p.window.renderModelCatalog([], []);
assert.equal(p.agentToggles.get('codex').error, shown, 'a real failure must stay until something changed');
console.log('PASS a failure stays while nothing changed');

// Reconfirming provider access repairs a refused model change too. Its old
// generic retry message must not reappear once the consent notice goes away.
p = panel();
p.modelSaveFailed = 'codex';
p.window.renderAgentToggleResult({agent: 'codex', action: 'enable', ok: true});
assert.equal(p.modelSaveFailed, '');
p.modelSaveFailed = 'codex';
p.window.renderAgentToggleResult({agent: 'claude', action: 'enable', ok: true});
assert.equal(p.modelSaveFailed, 'codex');
console.log('PASS confirmed provider access clears only its model failure');
