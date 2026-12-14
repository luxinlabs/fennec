const send = action => window.webkit.messageHandlers.fennec.postMessage(action);
document.addEventListener('keydown', event => {
 if (!event.metaKey && !event.ctrlKey && !event.altKey && !event.isComposing) document.documentElement.dataset.keyboard='true';
}, true);
document.addEventListener('pointerdown', () => { delete document.documentElement.dataset.keyboard; }, true);
const chevron = '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="m6 4 4 4-4 4"/></svg>';
let expandedAgent = null;
let onboardingCloudAgent = null;
let authorized = false;
// A paired self-hosted (BYOC) cloud computer is the principal: no Runta account,
// profile or billing, and the account menu unpairs instead of signing out.
let selfHosted = false;
let takeoverAgents = new Set();
let disabledAgents = new Set();
let cloudEnableConfirmedAgents = new Set();
const PRIMARY_AGENT_IDS = new Set(['codex-desktop', 'codex', 'claude', 'agy', 'pi']);
const TELEMETRY_AGENTS = new Set(['claude', 'codex', 'agy', 'pi', 'kimi', 'cursor', 'opencode', 'grok', 'zcode']);
window.telemetryAgentId = id => {
  const mapped = id === 'codex-desktop' ? 'codex' : id;
  return TELEMETRY_AGENTS.has(mapped) ? mapped : 'other';
};
window.emitTelemetryEvent = (event, fields) => {
  if (!event) return;
  send('telemetry-event:' + JSON.stringify(fields ? {event, fields} : {event}));
};
let showMoreAgents = false;
let takeoverChanging = false;
let takeoverSelectionKnown = false;
let activeTakeoverAgents = new Set();
let entryCoverage = new Map();
let detectedAgents = [];
let routeResults = new Map();
let gatewayModels = [];
// At most once a minute: renderAgents runs on every state poll.
let modelListRefreshedAt = 0;
function refreshModelListOnExpand() {
  if (typeof window.preloadProviderManagement !== 'function' || Date.now() - modelListRefreshedAt < 60000) return;
  modelListRefreshedAt = Date.now();
  window.preloadProviderManagement();
}
let gatewayCatalogByID = new Map();
// 'pending' until the cloud computer reports its models, then 'ready', or
// 'error' when it could not list them (FEN-1182).
let gatewayCatalogState = 'pending';
let gatewayCatalogError = '';
// Agents the cloud computer can sign in by itself (setup.NativeLogin).
const cloudLoginAgents = new Set(['codex','claude','pi','kimi','zcode','cursor','grok']);
window.cloudAgentCanSignIn = agent => cloudLoginAgents.has(agent);
// The cloud computer has no model to offer: picking one is impossible until an
// agent is signed in or a provider added. Undecided while the list is loading.
window.cloudModelsMissing = () => gatewayModels.length === 0 && (gatewayCatalogState !== 'pending' || (!window.isFenbaseServiceActive?.() && ['failed','offline'].includes(window.fennecPreparationStage)));
function cloudModelNotice(configAgent, name, agent) {
  const fenbase = window.isFenbaseServiceActive?.() === true;
  const failed = gatewayCatalogState === 'error' || (gatewayCatalogState === 'pending' && !fenbase && ['failed','offline'].includes(window.fennecPreparationStage));
  const canSignIn = cloudLoginAgents.has(configAgent) && typeof window.startAgentLogin === 'function';
  // Run in cloud is on but this cloud computer has none of the Mac's sign-in:
  // the consent belongs to one cloud computer, so a replacement computer
  // (or an import that failed) needs the same Confirm again (FEN-1264).
  const canImport = !failed && !fenbase && !!agent && takeoverAgents.has(agent.id);
  const box = document.createElement('div'); box.className = 'agent-model-empty'; box.setAttribute('role', 'status');
  const text = document.createElement('p'); text.className = 'agent-model-empty-text';
  const message = failed ? "[[i18n:ui.cloud_models_failed]]" : canImport ? "[[i18n:ui.cloud_models_empty_import]]" : canSignIn ? "[[i18n:ui.cloud_models_empty_sign_in]]" : "[[i18n:ui.cloud_models_empty]]";
  text.textContent = (typeof translate === 'function' ? translate(message) : message).replace('{agent}', name);
  if (failed && gatewayCatalogError) text.title = gatewayCatalogError;
  const actions = document.createElement('div'); actions.className = 'agent-model-empty-actions';
  const button = (label, onclick, primary) => { const b = document.createElement('button'); b.type = 'button'; b.className = 'agent-model-empty-action' + (primary ? ' is-primary' : ''); b.textContent = label; b.onclick = event => { event.stopPropagation(); onclick(b); }; actions.append(b); return b; };
  if (failed) {
    button("[[i18n:ui.retry]]", b => { b.disabled = true; send(fenbase ? 'service-fenbase-refresh' : 'retry-runtime'); }, true);
  } else {
    if (canImport) button("[[i18n:ui.import_from_this_mac]]", () => window.toggleAgentRunInCloud(agent, {confirm: true}), true);
    if (canSignIn) {
      const signIn = button("[[i18n:ui.sign_in_on_cloud]]", () => window.startAgentLogin(configAgent), !canImport);
      signIn.classList.add('native-account-login'); signIn.dataset.agent = configAgent;
      window.configureAgentLoginControl?.(signIn, true);
    }
    button("[[i18n:ui.provider_add]]", () => window.openProviderAdd?.(), !canSignIn && !canImport);
  }
  box.append(text, actions);
  return box;
}
let localGatewayModels = new Map();
let localGatewayPending = new Set();

const OPENAI_KNOT_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3.2a4.4 4.4 0 0 1 4.1 2.8 4.4 4.4 0 0 1 3.7 6.5 4.4 4.4 0 0 1-1.9 6.1 4.4 4.4 0 0 1-5.9 2.2 4.4 4.4 0 0 1-4.1-2.8 4.4 4.4 0 0 1-3.7-6.5 4.4 4.4 0 0 1 1.9-6.1A4.4 4.4 0 0 1 12 3.2Z"/><circle cx="12" cy="12" r="2.3"/></svg>';
const GENERIC_PROVIDER_SVG = '<svg viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="m10 2.5 6.5 3.7v7.6L10 17.5l-6.5-3.7V6.2Z"/><path d="M10 10v7.5M10 10 3.5 6.2M10 10l6.5-3.8"/></svg>';

function createAgentIcon(resource, { className = '', alt = '', title = '' } = {}) {
  const icon = document.createElement('img');
  icon.className = className ? 'agent-icon ' + className : 'agent-icon';
  icon.src = resource.startsWith('icons/') ? resource : 'icons/' + resource;
  icon.alt = alt;
  if (title) icon.title = title;
  icon.draggable = false;
  return icon;
}
window.createAgentIcon = createAgentIcon;

function gatewayProviderIconSpec(provider) {
  const p = String(provider || '').toLowerCase();
  const table = {
    openai: { src: 'icons/openai.svg', mono: true },
    'openai-codex': { src: 'icons/openai.svg', mono: true },
    codex: { src: 'icons/codex-color.svg', mono: false },
    cursor: { src: 'icons/cursor.svg', mono: true },
    anthropic: { src: 'icons/claude-color.svg', mono: false },
    claude: { src: 'icons/claude-color.svg', mono: false },
    google: { src: 'icons/gemini-color.svg', mono: false },
    gemini: { src: 'icons/gemini-color.svg', mono: false },
    zai: { src: 'icons/zai.svg', mono: true },
    zhipu: { src: 'icons/zhipu-color.svg', mono: false },
    deepseek: { src: 'icons/deepseek-color.svg', mono: false },
    qwen: { src: 'icons/qwen-color.svg', mono: false },
    minimax: { src: 'icons/minimax-color.svg', mono: false },
    mistral: { src: 'icons/mistral-color.svg', mono: false },
    openrouter: { src: 'icons/openrouter.svg', mono: true },
    groq: { src: 'icons/groq.svg', mono: true },
    moonshot: { src: 'icons/moonshot.svg', mono: true },
    'kimi-code': { src: 'icons/kimi-color.svg', mono: false },
    kimi: { src: 'icons/kimi-color.svg', mono: false },
    zcode: { src: 'icons/zcode-color.svg', mono: false },
    xai: { src: 'icons/xai.svg', mono: true },
    grok: { src: 'icons/xai.svg', mono: true },
    agy: { src: 'icons/antigravity-color.svg', mono: false },
    devin: { src: 'icons/devin.svg', mono: true },
    copilot: { src: 'icons/copilot-color.svg', mono: false },
    'github-copilot': { src: 'icons/copilot-color.svg', mono: false },
    opencode: { src: 'icons/opencode.svg', mono: true },
    pi: { src: 'icons/pi.svg', mono: true },
    workbuddy: { src: 'icons/workbuddy-color.svg', mono: false },
    commandcode: { src: 'icons/commandcode.svg', mono: true },
    qoder: { src: 'icons/qoder.svg', mono: true },
    zed: { src: 'icons/zed.svg', mono: true },
    factory: { src: 'icons/factory.svg', mono: true },
    mimo: { src: 'icons/mimocode.svg', mono: true },
    kiro: { src: 'icons/kiro-color.svg', mono: false },
    magpie: { src: 'icons/magpie.svg', mono: true },
    group: { src: 'icons/magpie.svg', mono: true },
    auto: { src: 'icons/magpie.svg', mono: true }
  };
  // A China preset (minimax-cn, moonshot-cn, qwen-cn) wears its vendor's icon.
  return table[p] || table[p.replace(/-(?:cn|china)$/, '')] || { svg: GENERIC_PROVIDER_SVG };
}

function describeGatewayModel(id, catalogLookup) {
  const hit = catalogLookup?.get(id);
  const [prefix, ...rest] = String(id || '').split('/');
  const slug = rest.join('/') || String(id || '');
  const groupFallback = {
    group: 'ROUTING',
    auto: 'ROUTING',
    codex: 'CODEX',
    openai: 'OPENAI',
    cursor: 'CURSOR',
    anthropic: 'ANTHROPIC',
    claude: 'ANTHROPIC',
    google: 'GOOGLE GEMINI',
    'kimi-code': 'KIMI CODE',
    kimi: 'KIMI CODE',
    zcode: 'ZCODE',
    xai: 'XAI',
    grok: 'XAI',
    devin: 'DEVIN',
    zai: 'Z.AI'
  }[prefix] || (prefix ? prefix.toUpperCase() : 'MODELS');
  const provider = hit?.provider || (prefix === 'group' || prefix === 'auto' ? 'magpie' : prefix);
  return {
    id,
    name: hit?.name || slug,
    group: hit?.group || groupFallback,
    provider,
    account: hit?.account || ''
  };
}
function loadLocalGatewayModel(agent){if(localGatewayPending.has(agent))return;localGatewayPending.add(agent);send('get-local-model:'+JSON.stringify({agent}));}
let nativeModelStates = new Map();
let nativeAccountStates = new Map();
let nativeAccountPending = new Set();
function loadNativeAccount(agent,location,refresh=false){const key=agent+':'+location;if(nativeAccountPending.has(key))return;nativeAccountPending.add(key);send('get-agent-account:'+JSON.stringify({agent,location,refresh}));}
function closeNativeAccountMenus(){
  document.querySelectorAll('.native-account-menu-list').forEach(list=>{list.hidden=true;});
  document.querySelectorAll('.native-account-menu-button').forEach(button=>button.setAttribute('aria-expanded','false'));
}
// The 44px account card, the agent fold and the panel all clip overflow, so the
// open menu is fixed to the viewport next to its button, as session actions are.
function placeNativeAccountMenu(button,list){
  const anchor=button.getBoundingClientRect(),box=list.getBoundingClientRect();
  list.style.left=Math.max(8,Math.min(anchor.right-box.width,innerWidth-box.width-8))+'px';
  list.style.top=(anchor.bottom+box.height+8<=innerHeight?anchor.bottom+4:Math.max(8,anchor.top-box.height-4))+'px';
}
document.addEventListener('click',()=>closeNativeAccountMenus());
document.addEventListener('scroll',()=>closeNativeAccountMenus(),true);
window.addEventListener('resize',()=>closeNativeAccountMenus());
document.addEventListener('keydown',event=>{
 if(event.key==='Escape'&&document.querySelector('.native-account-menu-list:not([hidden])')){
  event.preventDefault();
  const trigger=document.querySelector('.native-account-menu-button[aria-expanded="true"]');
  closeNativeAccountMenus();trigger?.focus();
 }
});

let nativeModelRequests = new Map();
function loadNativeModel(agent){nativeModelRequests.set(agent,'pending');send('get-model:'+JSON.stringify({agent}));}
let modelSaving = false;
// The agent whose last model or effort choice was refused, '' once another choice starts.
let modelSaveFailed='';
let sessionDetailOpen = false;
let activeSession = null;
let sessionSending = false;

function syncTabIndicator(){
 const navigation=document.querySelector('nav');
 const selected=navigation?.querySelector('[data-tab].selected');
 const indicator=navigation?.querySelector('.tab-indicator');
 if(!indicator)return;
 if(!selected||selected.offsetWidth===0){indicator.hidden=true;return;}
 indicator.hidden=false;
 indicator.style.width=selected.offsetWidth+'px';
 indicator.style.height=selected.offsetHeight+'px';
 indicator.style.transform=`translate(${selected.offsetLeft}px, ${selected.offsetTop}px)`;
}
window.syncTabIndicator=syncTabIndicator;

function tab(name) {
  send("visible-tab:" + name);
  if (name !== 'session-detail' && sessionDetailOpen) {
    window.closeSessionTerminal?.();
    sessionDetailOpen=false;
    send('cancel-session-read');
    document.querySelector('#session-output').textContent='';
  }
  if (name === "account") send("load-billing");
  if (name === "providers") { send("load-providers"); loadProviderManagement(); }
  document.querySelector('.header-login').setAttribute('aria-pressed', String(name === 'account'));
  if (name === "computers") send("load-metrics");
  if (name === "agents") window.onAgentsTabOpened?.();
  if (name === "notifications") window.onNotificationsShown?.();
  document.querySelector('#settings').classList.toggle('active', name === 'preferences');
  document.querySelector('#settings').setAttribute('aria-pressed', String(name === 'preferences'));
  document.querySelector('#bell').classList.toggle('active', name === 'notifications');
  document.querySelector('#bell').setAttribute('aria-pressed', String(name === 'notifications'));
  document.querySelectorAll('main>section').forEach(section => section.hidden = section.id !== name);
  document.querySelectorAll('[data-tab]').forEach(button => {
    button.classList.toggle('selected', button.dataset.tab === name);
    button.setAttribute('aria-selected', String(button.dataset.tab === name));
  });
  syncTabIndicator();
  if (typeof requestAnimationFrame === 'function') requestAnimationFrame(syncTabIndicator);
}
let providerUsage = null;
let providerUsageError = false;
const expandedProviders = new Set();
function renderProvidersSkeleton(list) {
  const specs = [
    [76, 44, 148],
    [94, 58, 126],
    [68, 40, 138],
  ];
  const wrap = document.createElement('div');
  wrap.className = 'provider-skeleton-list';
  wrap.setAttribute('aria-hidden', 'true');
  for (const [nameW, tagW, subW] of specs) {
    const row = document.createElement('div');
    row.className = 'provider-row provider-skeleton-row';
    const icon = document.createElement('span');
    icon.className = 'setting-skeleton provider-skeleton-icon';
    const text = document.createElement('div');
    text.className = 'provider-skeleton-text';
    const top = document.createElement('div');
    top.className = 'provider-skeleton-top';
    const name = document.createElement('span');
    name.className = 'setting-skeleton provider-skeleton-name';
    name.style.width = nameW + 'px';
    const tag = document.createElement('span');
    tag.className = 'setting-skeleton provider-skeleton-tag';
    tag.style.width = tagW + 'px';
    top.append(name, tag);
    const sub = document.createElement('span');
    sub.className = 'setting-skeleton provider-skeleton-sub';
    sub.style.width = subW + 'px';
    text.append(top, sub);
    const arrow = document.createElement('span');
    arrow.className = 'setting-skeleton provider-skeleton-arrow';
    row.append(icon, text, arrow);
    wrap.append(row);
  }
  list.replaceChildren(wrap);
}
window.renderProvidersLoading = () => {
  const hasCached = (providerManagement?.providers?.length || 0) > 0 || (providerUsage?.providers?.length || 0) > 0;
  if (!hasCached && !providerUsageError && !providerManagementError) {
    const status = document.querySelector('#providers-status');
    const list = document.querySelector('#provider-list');
    status.hidden = true;
    status.replaceChildren();
    list.setAttribute('aria-busy', 'true');
    if (!list.querySelector('.provider-skeleton-list')) renderProvidersSkeleton(list);
  }
};
window.renderProviders = value => {
  if (value) providerUsageError = !!value.error;
  if (Array.isArray(value?.providers)) providerUsage = value;
  const providers = providerUsage?.providers || [];
  const status = document.querySelector('#providers-status');
  const list = document.querySelector('#provider-list');
  const focused = list.contains(document.activeElement) ? document.activeElement.closest('[data-provider]')?.dataset.provider : null;
  const addFocus = providerAddSheet?.contains(document.activeElement) ? document.activeElement : null;
  const addSelection = addFocus?.matches('input') ? [addFocus.selectionStart, addFocus.selectionEnd] : null;
  list.replaceChildren();
  const groups = new Map();
  const configured = providerManagement ? new Set(providerManagement.providers.map(provider => provider.id)) : null;
  for (const account of providers) {
    if (configured && !configured.has(account.provider)) continue;
    if (!groups.has(account.provider)) groups.set(account.provider, []);
    groups.get(account.provider).push(account);
  }
  for (const provider of providerManagement?.providers || []) {
    const key = providerUsageKey(provider);
    if (!groups.has(key)) groups.set(key, [{provider:key, name:provider.name, windows:[]}]);
  }
  // FEN-1167: Codex, Claude Code and Gemini first; the rest keep their order
  // (Array.prototype.sort is stable). Accounts stay grouped under their provider.
  const ordered = [...groups].map(([key, accounts], index) => [key, accounts, index, providerRank(key)])
    .sort((a, b) => a[3] - b[3] || a[2] - b[2]);
  groups.clear();
  for (const [key, accounts] of ordered) groups.set(key, accounts);
  // The tab counts distinct models: those switched on across every connected
  // provider, one offered by two providers once (by model id). A disconnected
  // provider's models are not usable. Empty until the account list has loaded,
  // never a guess.
  const pickable = new Set();
  for (const provider of providerManagement?.providers || []) {
    if (provider.off) continue;
    (Array.isArray(provider.models) ? provider.models : []).forEach((model, index) => { if (model.on) pickable.add(model.id || provider.id + '#' + index); });
  }
  document.querySelector('#provider-count').textContent = providerManagement ? String(pickable.size) : '';
  let isProvidersLoading = false;
  if (providerUsageError || providerManagementError) {
    list.setAttribute('aria-busy', 'false');
    status.hidden = false;
    status.className = 'runtime-note';
    status.textContent = typeof providerManagementError === 'string' ? providerManagementError : translate('[[i18n:ui.providers_unavailable]]');
    if (providerManagementError) status.append(' ', providerButton('retry', () => loadProviderManagement()));
  } else if (groups.size === 0 && (!providerManagement || !providerUsage || providerManagementLoading)) {
    isProvidersLoading = true;
    status.hidden = true;
    status.className = 'runtime-note';
    status.replaceChildren();
    list.setAttribute('aria-busy', 'true');
    renderProvidersSkeleton(list);
  } else if (groups.size === 0 && !providerAddOpen) {
    list.setAttribute('aria-busy', 'false');
    status.hidden = true;
    status.className = 'runtime-note';
    status.replaceChildren();
    const empty = document.createElement('div');
    empty.className = 'providers-empty';
    const title = document.createElement('div');
    title.className = 'providers-empty-title';
    title.dataset.i18n = 'ui.providers_empty_title';
    title.textContent = translate('[[i18n:ui.providers_empty_title]]');
    const desc = document.createElement('p');
    desc.className = 'providers-empty-desc';
    desc.dataset.i18n = 'ui.providers_empty';
    desc.textContent = translate('[[i18n:ui.providers_empty]]');
    const action = document.createElement('button');
    action.type = 'button';
    action.className = 'providers-empty-action';
    action.dataset.i18n = 'ui.provider_add';
    action.textContent = translate('[[i18n:ui.provider_add]]');
    action.onclick = () => {
      providerAddOpen = true;
      window.loadLocalProviderImports?.(true);
      window.renderProviders();
      document.querySelector('.provider-add-sheet input.provider-find')?.focus({preventScroll:true});
    };
    empty.append(title, desc, action);
    list.append(empty);
  } else {
    list.setAttribute('aria-busy', 'false');
    status.hidden = true;
    status.className = 'runtime-note';
    status.replaceChildren();
  }
  const remaining = left => translate('[[i18n:ui.provider_remaining]]').replace('{percent}', Math.round(Math.max(0, Math.min(100, left))));
  for (const [provider, accounts] of groups) {
    const row = document.createElement('div');row.className = 'provider-row';
    const head = document.createElement('button');head.type = 'button';head.className = 'agent-head provider-head';head.dataset.provider = provider;
    head.setAttribute('aria-expanded', String(expandedProviders.has(provider)));
    const spec = providerIconSpec(provider);
    let icon;
    if (spec.src) {
      icon = createAgentIcon(spec.src);
    } else {
      icon = document.createElement('span');
      icon.className = 'provider-placeholder';
      icon.innerHTML = GENERIC_PROVIDER_SVG;
    }
    const managed = (providerManagement?.providers || []).filter(item => providerUsageKey(item) === provider);
    const identity = providerRowIdentity(managed[0], accounts[0].name || provider);
    const arrow = document.createElement('span');arrow.className = 'chevron';arrow.innerHTML = chevron;
    head.append(icon, identity, arrow);
    const detail = document.createElement('div');detail.className = 'provider-detail';detail.hidden = !expandedProviders.has(provider);
    for (const account of accounts) {
      // The head already names the provider and who is signed in: name the
      // account here only when there are several to tell apart, or when an
      // API-key provider reports an account the head does not show.
      const accountName = [account.account, providerPlanName(account.plan)].filter(Boolean).join(' · ');
      if (accounts.length > 1 || (accountName && !managed[0]?.account)) {
        const title = document.createElement('div');title.className = 'provider-account';title.textContent = accountName || account.name;detail.append(title);
      }
      // Pay-as-you-go keys have no usage windows to show; only say so for
      // a provider with a plan, or when reading usage failed.
      const keyed = managed.length > 0 && !managed[0].account;
      if (account.error || (!keyed && !(account.windows || []).length)) {
        const message = document.createElement('p');message.className = 'runtime-note';message.textContent = translate(account.error ? '[[i18n:ui.provider_account_unavailable]]' : '[[i18n:ui.provider_unknown]]');detail.append(message);
      }
      for (const window of account.windows || []) {
        if (!Number.isFinite(window.left)) continue;
        // One block per window: its name over when it renews, what is left
        // on the right, and a thin meter of it underneath.
        const left = Math.max(0, Math.min(100, window.left));
        const line = document.createElement('div');line.className = 'provider-window';
        if (left < 15) line.classList.add('low');
        const label = document.createElement('span');label.className = 'provider-window-name';label.textContent = window.name;
        const amount = document.createElement('span');amount.className = 'provider-window-left';amount.textContent = remaining(window.left);line.append(label, amount);
        if (window.resets_at) {
          const date = new Date(window.resets_at);
          if (Number.isFinite(date.getTime()) && date.getFullYear() > 2000) {
            const reset = document.createElement('span');reset.className = 'provider-reset';reset.textContent = translate('[[i18n:ui.provider_resets]]').replace('{time}', date.toLocaleString(language, {month:'short',day:'numeric',hour:'numeric',minute:'2-digit'}));line.append(reset);
          }
        }
        const meter = document.createElement('span');meter.className = 'provider-meter';
        const fill = document.createElement('span');fill.style.width = left + '%';meter.append(fill);line.append(meter);
        detail.append(line);
      }
    }
    appendProviderManagement(detail, provider);
    head.onclick = () => {
      const open = detail.hidden;detail.hidden = !open;head.setAttribute('aria-expanded', String(open));
      if (open) expandedProviders.add(provider);else expandedProviders.delete(provider);
    };
    row.append(head, detail);list.append(row);
    if (focused === provider) head.focus({preventScroll:true});
  }
  if (groups.size > 0 || providerAddOpen) appendProviderAdd(list);
  if (addFocus?.isConnected) {
    addFocus.focus({preventScroll:true});
    if (addSelection) addFocus.setSelectionRange(...addSelection);
  }
};
const tabNavigation=document.querySelector('nav');
const tabIndicator=document.createElement('span');tabIndicator.className='tab-indicator';tabIndicator.setAttribute('aria-hidden','true');
tabIndicator.style.transition='none';tabNavigation.prepend(tabIndicator);
syncTabIndicator();requestAnimationFrame(()=>{tabIndicator.style.transition='';});
const tabResizeObserver=new ResizeObserver(syncTabIndicator);
tabResizeObserver.observe(tabNavigation);
document.querySelectorAll('[data-tab]').forEach(button=>tabResizeObserver.observe(button));
document.querySelectorAll('[data-tab]').forEach(button => button.onclick = () => tab(button.dataset.tab));
document.querySelector('#settings').onclick = () => tab('preferences');
// The header log button (#bell) opens the audit log; pressing it again goes back.
document.querySelector('#bell').onclick = () => tab(document.querySelector('#bell').classList.contains('active') ? 'agents' : 'notifications');
window.renderRefreshing = () => {};
document.querySelector('#refresh')?.remove();
document.addEventListener('dragstart',event=>{
 if(event.target.closest?.('img,svg'))event.preventDefault();
});
const userMenu = document.querySelector('#user-menu');
document.querySelector('#logout').onclick = () => {
  userMenu.hidden = true;
  send('logout');
};
// FEN-588: the Account tab's own Sign out (the account name's menu keeps one too).
document.querySelector('#account-sign-out').onclick = () => {
  userMenu.hidden = true;
  send('logout');
};
document.addEventListener('keydown', event => {
  if (event.key === 'Escape' && !userMenu.hidden) {
    event.preventDefault();userMenu.hidden = true;
    document.querySelector('.header-login.account-link')?.focus();
  }
});
window.addEventListener('keydown', event => {
  if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing || document.querySelector('dialog[open]')) return;
  event.preventDefault();
  send('close-panel');
});
document.addEventListener('click', event => {
  if (event.target.closest('.login')) send('login');
  if (event.target.closest('.header-login.account-link')) {
    userMenu.hidden = true;
    tab('account');
    return;
  }
  if (!event.target.closest('#user-menu')) userMenu.hidden = true;
});

let agentFoldTimer = null;
let agentLocationTimer = null;
// Where each row's label last said the agent runs, to show a move to the
// cloud computer as it happens (the row may be folded, unlike the toggle).
const labelLocations = new Map();
let pendingAgentRender = false;
let agentEffortEditing = false;
const finishEffortEditing=()=>{if(!agentEffortEditing)return;agentEffortEditing=false;requestAnimationFrame(()=>{if(pendingAgentRender&&!modelSaving&&!agentEffortEditing){pendingAgentRender=false;window.renderAgents(detectedAgents);}});};
window.addEventListener('pointerup',finishEffortEditing);window.addEventListener('pointercancel',finishEffortEditing);window.addEventListener('keyup',finishEffortEditing);
// Get started (FEN-596) and Desktop (FEN-609) send the user here when an agent
// still needs a model: switch to Agents, open its row (where the model picker
// is), and bring it into view.
window.openAgentDetail = (id, location) => {
  onboardingCloudAgent = location === 'cloud' ? id : null;
  window.renderAgents(detectedAgents);
  if (typeof tab === 'function') tab('agents');
  if (id && !PRIMARY_AGENT_IDS.has(id) && !showMoreAgents) {
    showMoreAgents = true;
    window.renderAgents(detectedAgents);
  }
  const head = document.querySelector(`#agent-list .agent-head[aria-controls="detail-${id}"]`);
  if (!head) return;
  if (expandedAgent !== id) head.click();
  head.scrollIntoView?.({behavior:'smooth',block:'start'});
};
window.openAgentsTab = id => {
  if (typeof tab === 'function') tab('agents');
  if (id) window.openAgentDetail(id);
};

window.renderAgents = agents => {
  const fenbase = window.isFenbaseServiceActive?.() === true;
  const selectedAgents = fenbase ? new Set((agents || []).filter(a => a.location !== 'local').map(a => a.id)) : takeoverAgents;
  const readyAgents = fenbase ? selectedAgents : activeTakeoverAgents;
  agents = (agents || []).filter(agent => agent && agent.cloudSupported);
  detectedAgents = agents;
  if (agentFoldTimer !== null || agentLocationTimer !== null || agentEffortEditing || modelSaving) { pendingAgentRender = true; return; }
  const list = document.querySelector('#agent-list');
  list.replaceChildren();
  if (authorized || fenbase) {
    window.loadLocalProviderImports?.();
  }
  // Agents that are not on this Mac stay out of the list unless they run on
  // the cloud computer: hiding those would hide a switch that is on.
  const shown = agents.filter(agent => fenbase || selectedAgents.has(agent.id) || agent.installed);
  const activeShown = shown.filter(agent => fenbase || !disabledAgents.has(agent.id) || selectedAgents.has(agent.id));
  const disabledShown = fenbase ? [] : shown.filter(agent => disabledAgents.has(agent.id) && !selectedAgents.has(agent.id));
  const signedInLocal = typeof window.getLocalSignedInAgentIds === 'function' ? window.getLocalSignedInAgentIds() : new Set();
  const isEnabled = agent => selectedAgents.has(agent.id);
  const isLocalSignedIn = agent => !fenbase && agent.installed && signedInLocal.has(agent.id);
  const isPrimary = agent => PRIMARY_AGENT_IDS.has(agent.id);
  const topRank = agent => isEnabled(agent) ? 0 : isLocalSignedIn(agent) ? 1 : 2;
  const top = activeShown
    .filter(agent => isEnabled(agent) || isLocalSignedIn(agent) || isPrimary(agent))
    .map((agent, index) => [agent, topRank(agent), index])
    .sort((a, b) => a[1] - b[1] || a[2] - b[2])
    .map(([agent]) => agent);
  const topIds = new Set(top.map(agent => agent.id));
  const extra = activeShown.filter(agent => !topIds.has(agent.id));
  if (extra.some(agent => agent.id === expandedAgent)) showMoreAgents = true;
  const visible = top.length && extra.length && !showMoreAgents ? top : [...top, ...extra];
  document.querySelector('#count').textContent = shown.filter(isEnabled).length;
  // An empty list before discovery reports is still loading, not empty.
  if (!agents.length) {
    const widths = [110, 82, 96, 118, 48];
    const wrap = document.createElement('div');
    wrap.className = 'agent-skeleton-list';
    wrap.setAttribute('aria-hidden', 'true');
    for (const width of widths) {
      const row = document.createElement('div');
      row.className = 'agent agent-skeleton-row';
      const icon = document.createElement('span');
      icon.className = 'setting-skeleton agent-skeleton-icon';
      const name = document.createElement('span');
      name.className = 'setting-skeleton agent-skeleton-name';
      name.style.width = width + 'px';
      const loc = document.createElement('span');
      loc.className = 'setting-skeleton agent-skeleton-loc';
      row.append(icon, name, loc);
      wrap.append(row);
    }
    list.setAttribute('aria-busy', 'true');
    list.append(wrap);
    return;
  }
  list.setAttribute('aria-busy', 'false');
  if (agents.length && !shown.length) {
    const empty = document.createElement('div');
    empty.className = 'runtime-empty';
    empty.textContent = "[[i18n:ui.no_agents_on_mac]]";
    list.append(empty);
  }
  const appendAgentRow = (agent, isDisabled) => {
    const article = document.createElement('article');
    article.className = 'agent' + (isDisabled ? ' is-disabled' : '');
    const head = document.createElement('button');
    head.type = 'button';
    head.className = 'agent-head';
    head.setAttribute('aria-expanded', String(expandedAgent === agent.id));
    head.setAttribute('aria-controls', `detail-${agent.id}`);
    const icon = createAgentIcon(agent.icon);
    const name = document.createElement('span');
    name.className = 'agent-name';
    // "ChatGPT / Codex Desktop" shows as the name ChatGPT followed by a muted
    // "Codex Desktop" label: no separator glyph to align against the text.
    const [primary, ...secondary] = agent.name.split(' / ');
    name.append(primary);
    if (secondary.length) {
      const label = document.createElement('span');
      label.className = 'agent-name-secondary';
      label.textContent = secondary.join(' ');
      name.append(' ', label);
    }
    const state = document.createElement('span');
    state.className = 'detected';
    state.textContent = "[[i18n:ui.this_mac]]";
    const arrow = document.createElement('span');
    arrow.className = 'chevron';
    arrow.innerHTML = chevron;
    head.append(icon, name, state, arrow);
    const desktop = agent.id === 'codex-desktop';
    // ChatGPT (Codex Desktop) shares Codex's Magpie, account and model settings
    // for the computer it runs on.
    const configAgent = desktop ? 'codex' : agent.id;
    // agy only uses its own (the Mac's) Google sign-in: through Magpie it would be a
    // reverse proxy of Google's Gemini service, which can get the account suspended.
    const nativeOnly = configAgent === 'cursor' || configAgent === 'agy';
    const nativeModelPicker = !['cursor','grok','opencode','agy'].includes(configAgent);
    const magpieAvailable = (fenbase || magpieEnabled) && !nativeOnly;
    const agentMagpie = magpieAvailable && (fenbase || !magpieOffAgents.has(configAgent));
    // Both services use the provider-managed presentation and workspace gateway catalog.
    const providerManaged = agentMagpie;
    const detail = document.createElement('div');
    detail.className = 'detail';
    detail.id = `detail-${agent.id}`;
    const fold = document.createElement('div');
    fold.className = 'agent-fold' + (expandedAgent === agent.id ? ' open' : '');
    fold.inert = expandedAgent !== agent.id;
    const clip = document.createElement('div');
    clip.className = 'agent-fold-clip';
    detail.innerHTML = `
      <div class="takeover"><span class="takeover-name" id="run-in-cloud-${agent.id}">[[i18n:ui.run_in_cloud]]</span><button type="button" class="switch" role="switch" aria-checked="false" aria-labelledby="run-in-cloud-${agent.id}" disabled></button></div>
      <div class="takeover-status">[[i18n:ui.sign_in_for_cloud_takeover]]</div>
`;
    if (fenbase && !agent.installed) {
      const install=document.createElement('button');install.type='button';install.className='choice-trigger';
      install.textContent=agent.installing?'[[i18n:ui.installing]]':'[[i18n:ui.install]]';install.disabled=agent.installing;
      install.onclick=()=>{install.disabled=true;send('agent-install:'+agent.id);};detail.append(install);
      if(agent.install_error){const error=document.createElement('p');error.className='agent-model-note is-error';error.textContent=agent.install_error;detail.append(error);}
    }
    if (!agent.installed) state.textContent = "[[i18n:ui.not_installed]]";
    head.onclick = () => {
      expandedAgent = expandedAgent === agent.id ? null : agent.id;
      if(expandedAgent && agentMagpie)refreshModelListOnExpand();
      if(expandedAgent && !providerManaged)loadNativeAccount(configAgent,selectedAgents.has(agent.id)?'cloud':'local');
      if(expandedAgent && !agentMagpie && nativeModelPicker && (fenbase || selectedAgents.has(agent.id)))loadNativeModel(configAgent);
      list.querySelectorAll('.agent-head').forEach(button => {
        const body = document.getElementById(button.getAttribute('aria-controls'));
        if (!body) return;
        const opening = body.id === `detail-${expandedAgent}`;
        button.setAttribute('aria-expanded', String(opening));
        const container = body.closest('.agent-fold');
        container.classList.toggle('open', opening);
        container.inert = !opening;
      });
      clearTimeout(agentFoldTimer);
      // Keep the live DOM stable while the fold moves; consume the newest update once.
      agentFoldTimer = setTimeout(() => {
        agentFoldTimer = null;
        if (pendingAgentRender) { pendingAgentRender = false; window.renderAgents(detectedAgents); }
      }, window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : 360);
    };
    if (authorized || fenbase) {
      const route = routeResults.get(configAgent);
      const toggle = detail.querySelector('.switch');
      const enabled = selectedAgents.has(agent.id);
      const cloudReady = window.fennecCloudSetupReady === true;
      toggle.setAttribute('aria-checked', String(enabled));
      toggle.disabled = takeoverChanging || (!fenbase && !cloudReady) || (!fenbase && !takeoverSelectionKnown && !enabled) || !agent.cloudSupported || (agent.id === 'codex-desktop' && !enabled && !agent.installed);
      toggle.onclick = () => { if (fenbase) { toggle.disabled = true; send('fenbase-agent-location:' + JSON.stringify({agent:agent.id,location:enabled?'local':'cloud'})); } else window.toggleAgentRunInCloud(agent); };
      if (enabled) {
        state.textContent = "[[i18n:ui.cloud_computer]]";
      }
      const labels = {verification_failed:"[[i18n:ui.cloud_configuration_unconfirmed]]", configuration_failed:"[[i18n:ui.cloud_configuration_unconfirmed]]", model_unavailable:"[[i18n:ui.selected_model_unavailable]]", local_gateway_not_found:"[[i18n:ui.local_model_gateway_not_found]]"};
      detail.querySelector('.takeover-status').textContent = !enabled || readyAgents.has(agent.id) ? '' : route && route.status !== 'configured' ? (labels[route.status] || '') : enabled ? "[[i18n:ui.configuring_agent_models]]" : '';

      const statusNode = detail.querySelector('.takeover-status');
      const needsConsent = !fenbase && enabled && route?.status === 'consent_required';
      if (needsConsent) {
        statusNode.textContent = "[[i18n:ui.cloud_provider_confirmation_required]]";
        const confirm = document.createElement('button');
        confirm.type = 'button';
        confirm.className = 'agent-model-empty-action is-primary';
        confirm.textContent = "[[i18n:ui.enable_agent_confirm]]";
        confirm.disabled = takeoverChanging || !!agentToggles.get(agent.id)?.action;
        confirm.onclick = () => window.toggleAgentRunInCloud(agent, {confirm: true});
        const actions = document.createElement('div');
        actions.className = 'agent-model-empty-actions';
        actions.append(confirm);
        detail.append(actions);
      }
      if (!readyAgents.has(agent.id)) {
        const recoveryLabels = {model_authentication_required:"[[i18n:ui.model_credentials_expired_sign_in_again]]", model_access_denied:"[[i18n:ui.model_access_denied_check_your_provider_s_limits]]"};
        if (recoveryLabels[route?.status]) statusNode.textContent = recoveryLabels[route.status];
      }
      const unknown = !fenbase && !takeoverSelectionKnown && agent.cloudSupported && !enabled;
      if(unknown){
        state.textContent='';state.classList.add('agent-location-skeleton','setting-skeleton');state.setAttribute('aria-label',"[[i18n:ui.loading_settings]]");toggle.hidden=true;statusNode.textContent='';
        const placeholder=document.createElement('span');placeholder.className='takeover-loading setting-skeleton';placeholder.setAttribute('aria-label',"[[i18n:ui.loading_settings]]");
        detail.querySelector('.takeover').append(placeholder);
      }
      statusNode.hidden = !statusNode.textContent;
      if(statusNode.textContent==="[[i18n:ui.connecting]]"){statusNode.textContent='';statusNode.hidden=true;if(window.fennecPreparationStage!=='offline')state.classList.add('loading-shimmer');}
      if(takeoverSelectionKnown){
       const was=labelLocations.get(agent.id);
       labelLocations.set(agent.id,enabled);
       if(was===false&&enabled&&!matchMedia('(prefers-reduced-motion: reduce)').matches){
        // Keep one status label throughout the transition.
        article.classList.add('moved-to-cloud');
        if(typeof requestAnimationFrame==='function')requestAnimationFrame(()=>article.scrollIntoView?.({behavior:'smooth',block:'nearest'}));
        clearTimeout(agentLocationTimer);
        agentLocationTimer=setTimeout(()=>{
         agentLocationTimer=null;
         if(pendingAgentRender){pendingAgentRender=false;window.renderAgents(detectedAgents);}
        },1100);
       }
      }
      if (agentMagpie && route?.status === 'model_selection_required') {statusNode.textContent='';statusNode.hidden=true;}
      const failed = agentToggles.get(agent.id);
      // A failure shown here is cleared once the state shows the switch
      // got where it was asked to go (FEN-1264: "offers no model" stayed
      // after the models arrived and the agent ran in the cloud).
      if (failed?.error && (failed.failed === 'disable' ? !enabled : enabled && (readyAgents.has(agent.id) || route?.status === 'configured'))) agentToggles.delete(agent.id);
      const toggling = agentToggles.get(agent.id);
      if (toggling) {
        const note = document.createElement('span');
        note.className = 'takeover-busy' + (toggling.error ? ' is-error' : '');
        note.setAttribute('role', toggling.error ? 'alert' : 'status');
        if (toggling.action) {
          toggle.disabled = true;
          toggle.setAttribute('aria-busy', 'true');
          toggle.classList.add('is-busy');
          note.innerHTML = '<span class="takeover-spinner" aria-hidden="true"></span>';
          note.append(toggling.action === 'enable' ? "[[i18n:ui.agent_turning_on]]" : "[[i18n:ui.agent_turning_off]]");
        } else {
          note.textContent = toggling.error;
          note.title = toggling.error;
        }
        toggle.before(note);
      }
      if(!providerManaged){
        const location=enabled?'cloud':'local';const key=configAgent+':'+location;const account=nativeAccountStates.get(key);
        if(expandedAgent===agent.id&&!account&&!nativeAccountPending.has(key))loadNativeAccount(configAgent,location);
        if (!needsConsent) {statusNode.hidden=true;statusNode.textContent='';}
        const card=document.createElement('div');card.className='native-account-card';card.setAttribute('aria-label',"[[i18n:ui.account]]");
        const entries=account?.status==='signed_in'&&account.accounts?.length?account.accounts:[null];
        for(const identity of entries){
          const accountRow=document.createElement('div');accountRow.className='native-account-row';
          const badge=document.createElement('span');badge.className='native-account-check'+(identity?'':' is-signed-out');badge.setAttribute('aria-hidden','true');
          badge.innerHTML=identity?'<svg viewBox="0 0 20 20"><circle cx="10" cy="10" r="9" fill="currentColor"/><path d="m5.8 10 2.7 2.8 5.7-6" fill="none" stroke="var(--card)" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"/></svg>':'<svg viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.5"><circle cx="10" cy="10" r="8"/><circle cx="10" cy="7" r="2.4"/><path d="M5.4 16v-1.2c0-2 1.9-3.1 4.6-3.1s4.6 1.1 4.6 3.1V16"/></svg>';
          const name=document.createElement('span');name.className='native-account-name';
          if(identity)name.dataset.identity='true';
          name.textContent=identity?(identity.email||({openai:'OpenAI',anthropic:'Anthropic','openai-codex':'ChatGPT',google:'Google'}[identity.provider]||identity.provider)):(account?.status==='signed_out'?"[[i18n:ui.not_signed_in]]":account?"[[i18n:ui.account_unavailable]]":'');
          if(!account)name.classList.add('setting-skeleton');
          // A Google Cloud sign-in (Antigravity CLI) also names its project, as agy does.
          if(identity?.project){const text=document.createElement('span');text.className='native-account-text';const project=document.createElement('span');project.className='native-account-project';project.textContent="[[i18n:ui.gcp_project]]"+': '+identity.project;project.title=project.textContent;text.append(name,project);accountRow.append(badge,text);}
          else accountRow.append(badge,name);
          if(identity){const plan=document.createElement('span');plan.className='native-subscription';plan.textContent=identity.subscription||(identity.auth_type==='api_key'?'API key':'OAuth');accountRow.append(plan);}
          const menu=document.createElement('div');menu.className='native-account-menu';
          const menuButton=document.createElement('button');menuButton.type='button';menuButton.className='native-account-menu-button';menuButton.setAttribute('aria-label',"[[i18n:ui.account_actions]]");menuButton.setAttribute('aria-haspopup','menu');menuButton.setAttribute('aria-expanded','false');menuButton.title="[[i18n:ui.account_actions]]";menuButton.disabled=nativeAccountPending.has(key);
          menuButton.innerHTML='<svg viewBox="0 0 20 20" aria-hidden="true"><circle cx="10" cy="4.5" r="1.5"/><circle cx="10" cy="10" r="1.5"/><circle cx="10" cy="15.5" r="1.5"/></svg>';
          const menuList=document.createElement('div');menuList.className='native-account-menu-list';menuList.hidden=true;menuList.setAttribute('role','menu');
          const refreshItem=document.createElement('button');refreshItem.type='button';refreshItem.className='native-account-menu-item';refreshItem.setAttribute('role','menuitem');refreshItem.textContent="[[i18n:ui.refresh]]";
          refreshItem.onclick=(event)=>{event.stopPropagation();closeNativeAccountMenus();loadNativeAccount(configAgent,location,true);menuButton.disabled=true;};
          menuList.append(refreshItem);
          if(!fenbase&&enabled&&account?.status==='signed_out'){
            const localKey=configAgent+':local';
            if(!nativeAccountStates.get(localKey)&&!nativeAccountPending.has(localKey))loadNativeAccount(configAgent,'local');
            const localAccount=nativeAccountStates.get(localKey);
            const localSignedIn=localAccount?.status==='signed_in';
            // agy only copies from this Mac; other agents can copy or use device-code.
            const showCloudSignIn=configAgent==='agy'?localSignedIn:configAgent!=='opencode'||localSignedIn;
            if(showCloudSignIn){
              const signInCloudItem=document.createElement('button');signInCloudItem.type='button';signInCloudItem.className='native-account-menu-item';signInCloudItem.setAttribute('role','menuitem');signInCloudItem.textContent="[[i18n:ui.sign_in_on_cloud]]";
              signInCloudItem.onclick=(event)=>{
                event.stopPropagation();
                closeNativeAccountMenus();
                const identity=localAccount?.accounts?.[0];
                if(localSignedIn&&identity&&configAgent!=='zcode'){
                  confirmChatGPT({title:"[[i18n:ui.sign_in_on_cloud]]",body:"[[i18n:ui.use_mac_account_on_cloud]]",action:"[[i18n:ui.sign_in_on_cloud]]"},()=>{
                    nativeAccountPending.add(key);
                    send('agent-account-cloud-sign-in:'+JSON.stringify({agent:configAgent}));
                  });
                }else if(configAgent!=='agy'){
                  window.startAgentLogin(configAgent);
                }
              };
              menuList.append(signInCloudItem);
            }
          }
          // A Fenbase server signs the agent in itself: its own sign-in runs there, shown in the browser.
          if(fenbase&&enabled&&account?.status==='signed_out'&&['codex','claude','pi','kimi','zcode','cursor','grok'].includes(configAgent)){
            const signInCloudItem=document.createElement('button');signInCloudItem.type='button';signInCloudItem.className='native-account-menu-item';signInCloudItem.setAttribute('role','menuitem');signInCloudItem.textContent="[[i18n:ui.sign_in_on_cloud]]";
            signInCloudItem.onclick=(event)=>{event.stopPropagation();closeNativeAccountMenus();window.startAgentLogin(configAgent);};
            menuList.append(signInCloudItem);
          }
          if(account?.status==='signed_in'){
            const signOutItem=document.createElement('button');signOutItem.type='button';signOutItem.className='native-account-menu-item';signOutItem.setAttribute('role','menuitem');signOutItem.textContent="[[i18n:ui.sign_out]]";
            signOutItem.onclick=(event)=>{
              event.stopPropagation();
              closeNativeAccountMenus();
              confirmChatGPT({title:"[[i18n:ui.sign_out_agent_title]]",body:"[[i18n:ui.sign_out_agent_body]]",action:"[[i18n:ui.sign_out]]"},()=>{
                nativeAccountPending.add(key);
                send('agent-account-logout:'+JSON.stringify({agent:configAgent,location}));
              });
            };
            menuList.append(signOutItem);
          }
          menuButton.onclick=(event)=>{
            event.stopPropagation();
            const open=!menuList.hidden;
            closeNativeAccountMenus();
            if(!open){menuList.hidden=false;menuButton.setAttribute('aria-expanded','true');placeNativeAccountMenu(menuButton,menuList);}
          };
          menu.append(menuButton,menuList);accountRow.append(menu);
          card.append(accountRow);
        }
        detail.append(card);
        // agy's cloud sign-in is opt-in: sign in on this Mac, then choose Sign in on cloud.
        if(configAgent==='agy'&&account?.status==='signed_out'){const hint=document.createElement('div');hint.className='agent-account-hint';hint.textContent="[[i18n:ui.agy_sign_in_on_mac]]";detail.append(hint);}
      }
      if (agentMagpie || ((enabled || fenbase) && ['codex','claude','pi','kimi','zcode'].includes(configAgent))) {
        const native=nativeModelStates.get(configAgent);
        if(!agentMagpie && !native && expandedAgent===agent.id && !nativeModelRequests.has(configAgent))loadNativeModel(configAgent);
        // Agents rows always show the cloud computer's model list so it matches
        // the Providers tab instead of leaking local ~/.config/magpie models (FEN-1286).
        // A Fenbase workspace adds the models its other providers offer through its own gateway;
        // choosing one routes the agent there, choosing one of the agent's own returns it to its account.
        const routed=fenbase&&Array.isArray(native?.gateway_models)?native.gateway_models.map(m=>({...describeGatewayModel(m.id,new Map([[m.id,m]])),routed:true})):[];
        const models=agentMagpie ? gatewayModels.map(id=>describeGatewayModel(id,gatewayCatalogByID)) : (native?.models || [{id:'',name:"[[i18n:ui.default]]"}]).map(model => fenbase ? {...model, provider:model.provider || configAgent, group:model.group || describeGatewayModel(configAgent+'/'+model.id).group} : model).concat(routed);
        const current=agentMagpie ? route?.model || '' : (fenbase && native?.route_model) || native?.model || '';
        const row=document.createElement('div');row.className='agent-model-row';
        const cloudPending=agentMagpie&&models.length===0&&!window.cloudModelsMissing();
        const select=document.createElement('select');select.hidden=true;select.setAttribute('aria-label',"[[i18n:ui.model]]");
        for(const model of models){
          const option=document.createElement('option');
          option.value=model.id;
          option.textContent=model.name;
          if(model.description)option.dataset.description=model.description;
          if(providerManaged||model.routed){
            if(model.group)option.dataset.group=model.group;
            if(model.account)option.dataset.account=model.account;
            const spec=gatewayProviderIconSpec(model.provider || configAgent);
            if(spec.src){option.dataset.icon=spec.src;if(spec.mono)option.dataset.mono='1';}
            else if(spec.svg){option.dataset.iconSvg=spec.svg;}
          }
          select.append(option);
        }
        select.value=current;
        const trigger=document.createElement('button');trigger.type='button';trigger.className='choice-trigger agent-model-trigger';trigger.setAttribute('aria-haspopup','listbox');trigger.setAttribute('aria-expanded','false');
        trigger.disabled=modelSaving || (!agentMagpie && !native && nativeModelRequests.get(configAgent)!=='failed') || models.length===0;
        const label=document.createElement('span');label.className='field-label';label.textContent="[[i18n:ui.model]]";
        const currentEntry=models.find(m=>m.id===current);
        const value=document.createElement('span');value.className='field-value';value.textContent= !agentMagpie && !native ? (nativeModelRequests.get(configAgent)==='failed'?"[[i18n:ui.retry]]":'') : currentEntry?.name || current || (agentMagpie?"[[i18n:ui.choose_a_model]]":"[[i18n:ui.default]]");
        if(!agentMagpie && !native && nativeModelRequests.get(configAgent)==='pending')value.classList.add('setting-skeleton');
        if(cloudPending){value.textContent='';value.classList.add('setting-skeleton');value.setAttribute('aria-label',"[[i18n:ui.loading_settings]]");}
        let modelIconNode;
        const provider=agentMagpie ? (currentEntry?.provider || current.split('/')[0]) : (currentEntry?.provider || (fenbase ? configAgent : undefined));
        const spec=gatewayProviderIconSpec(provider);
        if(providerManaged && spec.svg){
          modelIconNode=document.createElement('span');
          modelIconNode.className='model-provider-svg';
          modelIconNode.setAttribute('aria-hidden','true');
          modelIconNode.innerHTML=spec.svg;
        }else{
          const modelIcon=icon.cloneNode(true);
          const isMono=spec.src?spec.mono:!String(agent.icon||'').includes('-color');
          modelIcon.className='model-provider-icon'+(isMono?' is-mono':'');
          modelIcon.alt='';
          if(spec.src)modelIcon.src=spec.src;
          modelIconNode=modelIcon;
        }
        const chevron=document.createElementNS('http://www.w3.org/2000/svg','svg');chevron.setAttribute('viewBox','0 0 16 16');chevron.innerHTML='<path d="m5 6 3 3 3-3"/>';
        trigger.append(label,value,modelIconNode,chevron);
        trigger.onclick=()=>{if(!agentMagpie && !native){loadNativeModel(configAgent);window.renderAgents(detectedAgents);}else openChoiceMenu(select,trigger,{optimistic:false});};
        trigger.onkeydown=event=>{if(['ArrowDown','ArrowUp'].includes(event.key)){event.preventDefault();trigger.click();}};
        select.onchange=()=>{window.renderModelSaving(true);send('select-model:'+JSON.stringify({agent:configAgent,model:select.value,location:'cloud'}));};
        row.append(select,trigger);
        // An empty cloud catalog is not a choice: say why and offer the way out (FEN-1182).
        // Opening an agent asks for the model list again, so the picker is not left on the list from the last account change.
        if(agentMagpie&&expandedAgent===agent.id)refreshModelListOnExpand();
        let modelControlShown=false;
        if(agentMagpie&&window.cloudModelsMissing())detail.append(cloudModelNotice(configAgent,agent.name.split(' / ')[0],agent));
        // Without Magpie the picker lists the agent's own models; ZCode has only its default.
        else if(agentMagpie||configAgent!=='zcode'){detail.append(row);modelControlShown=true;}
        const selected=models.find(m=>m.id===current);
        if(!providerManaged && selected?.efforts?.length){
          const levels=['',...selected.efforts];
          const effort=document.createElement('div');effort.className='agent-effort';
          const caption=document.createElement('label');caption.textContent="[[i18n:ui.reasoning_effort]]";
          const result=document.createElement('span');result.textContent=native.effort || "[[i18n:ui.default]]";caption.append(result);
          const slider=document.createElement('input');slider.type='range';slider.min='0';slider.max=String(levels.length-1);slider.step='1';slider.value=String(Math.max(0,levels.indexOf(native.effort||'')));slider.disabled=modelSaving;slider.setAttribute('aria-label','Reasoning effort');slider.setAttribute('aria-valuetext',result.textContent);
          slider.oninput=()=>{result.textContent=levels[Number(slider.value)]||"[[i18n:ui.default]]";slider.setAttribute('aria-valuetext',result.textContent);};
          slider.onpointerdown=()=>{agentEffortEditing=true;};slider.onkeydown=event=>{if(['ArrowLeft','ArrowRight','ArrowUp','ArrowDown','Home','End','PageUp','PageDown'].includes(event.key))agentEffortEditing=true;};
          slider.onchange=()=>{window.renderModelSaving(true);send('select-model:'+JSON.stringify({agent:configAgent,model:current,effort:levels[Number(slider.value)]}));};
          const track=document.createElement('div');track.className='effort-track';
          const ticks=document.createElement('div');ticks.className='effort-ticks';ticks.setAttribute('aria-hidden','true');
          levels.forEach((_,index)=>{const tick=document.createElement('span');tick.style.left=(index/(levels.length-1)*100)+'%';ticks.append(tick);});
          track.append(ticks,slider);effort.append(caption,track);detail.append(effort);modelControlShown=true;
        }
        // The choice is the agent's default for sessions started from now on; Fennec does not change sessions already running.
        if(modelControlShown){const note=document.createElement('p');note.className='agent-model-note';note.textContent="[[i18n:ui.model_applies_to_new_sessions]]";detail.append(note);}
        // A refused choice says so here; the picker alone would look as if nothing had been chosen.
        if(modelControlShown&&modelSaveFailed===configAgent&&!needsConsent){const failed=document.createElement('p');failed.className='agent-model-note is-error';failed.setAttribute('role','status');failed.textContent="[[i18n:ui.cloud_configuration_unconfirmed]]";detail.append(failed);}
      }

    }
    clip.append(detail);
    fold.append(clip);
    article.append(head, fold);
    list.append(article);
  };
  for (const agent of visible) appendAgentRow(agent, false);
  if (top.length && extra.length) {
    const more = document.createElement('button');
    more.type = 'button';
    more.className = 'agents-more-toggle';
    more.setAttribute('aria-expanded', String(showMoreAgents));
    const label = document.createElement('span');
    const tr = text => (typeof translate === 'function' ? translate(text) : text);
    label.textContent = showMoreAgents
      ? tr("[[i18n:ui.show_less_agents]]")
      : tr("[[i18n:ui.show_more_agents]]").replace('{count}', String(extra.length));
    const arrow = document.createElement('span');
    arrow.className = 'agents-more-chevron';
    arrow.setAttribute('aria-hidden', 'true');
    arrow.innerHTML = '<svg viewBox="0 0 16 16"><path d="m4.5 6.25 3.5 3.5 3.5-3.5"/></svg>';
    more.append(label, arrow);
    more.onclick = () => {
      showMoreAgents = !showMoreAgents;
      if (!showMoreAgents && extra.some(agent => agent.id === expandedAgent)) expandedAgent = null;
      window.renderAgents(detectedAgents);
    };
    list.append(more);
  }
  if (disabledShown.length) {
    const heading = document.createElement('div');
    heading.className = 'agents-disabled-heading';
    heading.textContent = "[[i18n:ui.disabled_agents]]";
    list.append(heading);
    for (const agent of disabledShown) appendAgentRow(agent, true);
  }
};
window.renderLogin = (message, busy) => {
  const notice = document.querySelector('#notice');
  const text = (message || '').trim();
  notice.hidden = !text;
  notice.classList.remove('loading-shimmer');
  const label = document.createElement('span');
  label.style.whiteSpace = 'pre-line';
  label.classList.toggle('loading-shimmer', !!busy && !!text);
  label.textContent = busy ? text.replace(/(?:\.{3}|…)$/, '') : text;
  notice.replaceChildren(label);
  document.querySelectorAll('.login').forEach(button => button.disabled = busy);
};
let sessionListConnecting = true;
let visibleSessionCount = 0;
window.renderAuthorized = (isSelfHosted = false) => {
  authorized = true;
  window.preloadProviderManagement();
  selfHosted = isSelfHosted === true;
  window.renderPairingAvailable?.(!selfHosted);
  // iPhone pairing signs in with a Runta account; a self-hosted computer has none.
  window.renderIOSDownload?.();
  window.syncTelemetryID?.();
  document.querySelector('#notice').hidden = true;
  const header = document.querySelector('.header-login');
  const headerKey = selfHosted ? 'ui.your_server' : 'ui.account';
  header.textContent = selfHosted ? "[[i18n:ui.your_server]]" : "[[i18n:ui.account]]";
  header.setAttribute('data-i18n',headerKey);
  header.removeAttribute('title');
  renderAccountMenu();
  document.querySelector('#account-sign-out').hidden = false;
  header.disabled = false;
  header.classList.remove('login');
  header.classList.add('account-link');
  window.renderAgents(detectedAgents);
  document.querySelector('#session-signin').hidden = true;
  document.querySelector('#runtime-panel').hidden = sessionListConnecting && visibleSessionCount === 0;
};
const collapsedSessionParents = new Set();
function orderSessionTree(rows, collapsed = new Set()) {
 const ids=new Set(rows.map(row=>row.address));
 const visited=new Set(),ordered=[];
 const children=new Map();
 for(const row of rows){
  if(row.parent && row.parent!==row.address && ids.has(row.parent)){
   if(!children.has(row.parent))children.set(row.parent,[]);
   children.get(row.parent).push(row);
  }
 }
 function visit(row,depth){
  if(visited.has(row.address))return;
  visited.add(row.address);ordered.push({...row,depth:Math.min(depth,4),hasChildren:!!children.get(row.address)?.length});
  if (!collapsed.has(row.address)) for(const child of children.get(row.address)||[])visit(child,depth+1);
  else {
   const hide = parent => { for(const child of children.get(parent)||[]) { if(visited.has(child.address))continue; visited.add(child.address); hide(child.address); } };
   hide(row.address);
  }
 }
 for(const row of rows)if(!row.parent || row.parent===row.address || !ids.has(row.parent))visit(row,0);
 for(const row of rows)visit(row,0); // Broken/cyclic parent metadata must not hide sessions.
 return ordered;
}

let sessionActionMenu=null;
function closeSessionActions(restoreFocus=false){
 if(!sessionActionMenu)return;
 const {menu,trigger,cleanup}=sessionActionMenu;
 sessionActionMenu=null;cleanup();menu.remove();trigger.setAttribute('aria-expanded','false');
 if(restoreFocus&&trigger.isConnected)trigger.focus();
}
function openSessionActions(trigger,row){
 if(sessionActionMenu?.trigger===trigger){closeSessionActions(true);return;}
 closeSessionActions();
 const menu=document.createElement('div');menu.className='session-action-menu';menu.setAttribute('role','menu');
 const stop=document.createElement('button');stop.type='button';stop.className='session-stop';stop.setAttribute('role','menuitem');
 const stopIcon=document.createElement('span');stopIcon.className='session-kill-icon';
 stopIcon.innerHTML='<svg viewBox="0 0 20 20" aria-hidden="true"><rect x="5" y="5" width="10" height="10" rx="1.5" fill="currentColor"/></svg>';
 const stopLabel=document.createElement('span');stopLabel.textContent=typeof translate==='function'?translate("[[i18n:ui.stop_session]]"):"[[i18n:ui.stop_session]]";
 stop.append(stopIcon,stopLabel);
 stop.onclick=()=>{
  if(!row.canStop||stop.disabled)return;
  stop.disabled=true;send('stop-session:'+JSON.stringify({address:row.address,session_id:row.sessionID}));closeSessionActions(true);
 };
 menu.append(stop);document.body.append(menu);
 const anchor=trigger.getBoundingClientRect(),box=menu.getBoundingClientRect();
 menu.style.left=Math.max(8,Math.min(anchor.right-box.width,innerWidth-box.width-8))+'px';
 menu.style.top=(anchor.bottom+box.height+8<=innerHeight?anchor.bottom+4:Math.max(8,anchor.top-box.height-4))+'px';
 const outside=event=>{if(!menu.contains(event.target)&&!trigger.contains(event.target))closeSessionActions();};
 const key=event=>{
  if(event.key==='Escape'){event.preventDefault();closeSessionActions(true);}
  else if(event.key==='Tab')closeSessionActions();
  else if(event.key==='ArrowDown'||event.key==='ArrowUp'){event.preventDefault();stop.focus();}
 };
 const dismiss=()=>closeSessionActions();
 document.addEventListener('pointerdown',outside,true);document.addEventListener('keydown',key);
 document.addEventListener('scroll',dismiss,true);window.addEventListener('resize',dismiss);
 sessionActionMenu={menu,trigger,cleanup:()=>{
  document.removeEventListener('pointerdown',outside,true);document.removeEventListener('keydown',key);
  document.removeEventListener('scroll',dismiss,true);window.removeEventListener('resize',dismiss);
 }};
 trigger.setAttribute('aria-expanded','true');stop.focus();
}

const sessionCopyFeedback = new Map();
function updateSessionCopyButton(button) {
  const feedback = sessionCopyFeedback.get(button.dataset.sessionId);
  const active = feedback && feedback.until > Date.now();
  button.classList.toggle('has-copy-feedback', !!active);
  const result=button.querySelector('.session-copy-result');
  if(active){
    result.textContent=feedback.text;
    if(button.isConnected && document.createRange){
      const range=document.createRange();range.selectNodeContents(result);
      button.style.setProperty('--copy-feedback-width',Math.ceil(range.getBoundingClientRect().width+16)+'px');
    }
  }
}
window.renderRuntimes = (rows, message) => {
  visibleSessionCount = rows.length;
  document.querySelector('#session-count').textContent = String(visibleSessionCount);
  document.querySelector('#runtime-panel').hidden = (!authorized && !window.isFenbaseServiceActive?.()) || (sessionListConnecting && rows.length === 0);
  closeSessionActions();
  const list = document.querySelector('#runtime-list');
  list.replaceChildren();
  const feedback = document.querySelector('#runtime-message');
  feedback.replaceChildren();
  feedback.hidden = rows.length > 0 && !message;
  feedback.className = rows.length ? 'runtime-note' : 'runtime-empty';
  if (!rows.length) {
    const icon = document.createElement('span');
    icon.className = 'runtime-empty-icon';
    icon.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="4" y="4" width="16" height="6" rx="2"/><rect x="4" y="14" width="16" height="6" rx="2"/><path d="M7 7h.01M7 17h.01M11 7h6M11 17h6"/></svg>';
    feedback.append(icon);
  }
  const text = document.createElement('span');
  text.textContent = message || "[[i18n:ui.no_active_sessions]]";
  feedback.append(text);
  list.hidden = false;
  // Sessions waiting on you come first; within a group, newest first.
  const groups = [
    ['blocked',"[[i18n:ui.needs_input]]"],['working',"[[i18n:ui.working]]"],['idle',"[[i18n:ui.idle]]"],['error',"[[i18n:ui.errored]]"]
  ];
  for (const [group,label] of groups) {
   const members=rows.filter(row=>(row.group || 'unknown')===group).sort((a,b)=>(b.created||0)-(a.created||0));
   if (!members.length) continue;
   const section=document.createElement('section');section.className='session-group';
   const heading=document.createElement('div');heading.className='session-group-heading';
   const caption=document.createElement('span');caption.className='runtime-status';caption.textContent=label;
   const count=document.createElement('span');count.className='session-group-count';count.textContent=String(members.length);
   heading.append(caption,count);section.append(heading);
   for (const row of orderSessionTree(members, collapsedSessionParents)) {
    const item = document.createElement('div'); item.className = 'runtime-row';
    item.style.setProperty('--session-depth',String(row.depth));
    if(row.depth) item.classList.add('session-child');
    const info = document.createElement('div'); info.className = 'runtime-info';
    const name = document.createElement('span'); name.className='session-title'; name.textContent = row.name; name.title=row.name;
    if(row.untitled)name.setAttribute('data-i18n','ui.untitled_session');
    const status = document.createElement('span'); status.className = 'runtime-status';
    status.classList.add('session-state-dot');status.dataset.state=group;
    status.setAttribute('aria-label',row.displayStatus || row.status);
    if(row.hasChildren){
      const disclosure=document.createElement('button');disclosure.className='session-disclosure';
      disclosure.innerHTML=chevron;
      disclosure.setAttribute('aria-label',row.name);
      disclosure.setAttribute('aria-expanded',String(!collapsedSessionParents.has(row.address)));
      disclosure.onclick=()=>{
        if(collapsedSessionParents.has(row.address))collapsedSessionParents.delete(row.address);
        else collapsedSessionParents.add(row.address);
        window.renderRuntimes(rows,message);
      };
      item.append(disclosure);
    }
    info.append(name);
    const agentIcons={claude:"claudecode-color.svg",codex:"codex-color.svg",pi:"pi.svg",opencode:"opencode.svg",zcode:"zcode-color.svg",kimi:"kimi-color.svg",grok:"xai.svg",cursor:"cursor.svg",agy:"antigravity-color.svg"};
    const identity=document.createElement('span');identity.className='session-agent-identity';
    if(agentIcons[row.agent]){identity.append(createAgentIcon(agentIcons[row.agent],{className:'session-agent-icon',alt:row.agent,title:row.agent}));}
    else{identity.innerHTML='<svg class="session-agent-fallback" viewBox="0 0 20 20" aria-hidden="true"><rect x="2" y="3" width="16" height="14" rx="3"/><path d="m5 7 3 3-3 3m6 0h4"/></svg>';}
    identity.append(status);item.append(identity);
    item.append(info);
    if(row.sessionID){
      const actions=document.createElement('div');actions.className='session-actions';
      const payload=JSON.stringify({address:row.address,session_id:row.sessionID});
      const copy=document.createElement('button');copy.className='session-copy';copy.type='button';
      copy.dataset.sessionId=row.sessionID;
      copy.setAttribute('aria-label',"[[i18n:ui.copy_attach_command_2]]");
      const terminalIcon=document.createElement('span');terminalIcon.className='session-terminal-icon';
      terminalIcon.innerHTML='<svg viewBox="0 0 20 20" aria-hidden="true"><rect x="7" y="7" width="10" height="10" rx="2"/><path d="M13 7V5a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2h2"/></svg>';
      const copyLabel=document.createElement('span');copyLabel.className='session-copy-label';copyLabel.textContent="[[i18n:ui.copy_attach_command_2]]";
      copy.append(terminalIcon,copyLabel);
      const copyResult=document.createElement('span');copyResult.className='session-copy-result';
      copyResult.setAttribute('role','status');copyResult.setAttribute('aria-live','polite');
      copy.append(copyResult);
      updateSessionCopyButton(copy);
      copy.onclick=()=>send('copy-attach:'+payload);
      actions.append(copy);
      const browser=document.createElement('button');browser.className='session-more session-browser';browser.type='button';
      browser.setAttribute('aria-label',"[[i18n:ui.open_in_browser]]");browser.title="[[i18n:ui.open_in_browser]]";
      browser.innerHTML='<svg viewBox="0 0 20 20" aria-hidden="true"><path d="M11 3h6v6m0-6-9 9M8 5H5a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h8a2 2 0 0 0 2-2v-3"/></svg>';
      browser.onclick=()=>send('browser-attach:'+payload);
      actions.append(browser);
      if(row.canStop){
       const more=document.createElement('button');more.className='session-more';more.type='button';
       more.setAttribute('aria-label',"[[i18n:ui.session_actions]]");more.setAttribute('aria-haspopup','menu');more.setAttribute('aria-expanded','false');
       more.innerHTML='<svg viewBox="0 0 20 20" aria-hidden="true"><circle cx="4" cy="10" r="1"/><circle cx="10" cy="10" r="1"/><circle cx="16" cy="10" r="1"/></svg>';
       more.onclick=()=>openSessionActions(more,row);actions.append(more);
      }
      item.append(actions);
    }
    section.append(item);
   }
   list.append(section);
  }
};
function renderAccountMenu() {
  // A Runta account can switch to a server of its own; a paired server unpairs first.
  const own = document.querySelector('#use-own-server');
  if (own) own.hidden = selfHosted;
  const key = selfHosted ? 'ui.unpair_server' : 'ui.sign_out';
  for (const label of document.querySelectorAll('#logout span,#account-sign-out span')) {
    label.setAttribute('data-i18n',key);
    label.textContent = selfHosted ? "[[i18n:ui.unpair_server]]" : "[[i18n:ui.sign_out]]";
  }
}
let currentProfileName = '';
window.renderIOSDownload = hasUsedIOS => {
  document.querySelector('#app-footer').hidden = !authorized || selfHosted || hasUsedIOS !== false;
};
window.renderProfile = (name, fallback = false) => {
  if (selfHosted) return;
  currentProfileName = fallback ? '' : (name || '');
  const button = document.querySelector('.header-login');
  if(fallback){button.setAttribute('data-i18n','ui.account');button.textContent='[[i18n:ui.account]]';button.removeAttribute('title');}
  else{button.removeAttribute('data-i18n');button.textContent=name;button.title=name;}
  const acctEl = document.querySelector('#billing-account-label');
  if(acctEl){
    if(currentProfileName){acctEl.removeAttribute('data-i18n');acctEl.textContent=currentProfileName;acctEl.title=currentProfileName;}
    else{acctEl.setAttribute('data-i18n','ui.account');acctEl.textContent='[[i18n:ui.account]]';acctEl.removeAttribute('title');}
  }
};
window.renderSignedOut = () => {
  window.resetSessionList?.();
  resetProviderManagement();
  window.resetLocalProviderImports?.();
  disabledAgents.clear();
  cloudEnableConfirmedAgents.clear();
  expandedProviders.clear();
  currentProfileName = '';
  window.renderProviders?.({providers: []});
  selfHosted = false;
  renderAccountMenu();
  document.querySelector('#account-sign-out').hidden = true;
  document.querySelector('#app-footer').hidden = true;
  window.resetAgentLogin?.();
  authorized = false;
  window.fennecCloudSetupReady = false;
  window.syncTelemetryID?.();
  window.renderPairingAvailable?.(false);
  sessionListConnecting = true;
  visibleSessionCount = 0;
  routeResults.clear();
  takeoverAgents.clear();activeTakeoverAgents.clear();takeoverChanging=false;takeoverSelectionKnown=false;
  gatewayModels = [];gatewayCatalogState='pending';gatewayCatalogError='';if(typeof gatewayCatalogByID!=='undefined')gatewayCatalogByID.clear();localGatewayModels.clear();localGatewayPending.clear();
  nativeModelStates.clear();nativeModelRequests.clear();nativeAccountStates.clear();nativeAccountPending.clear();
  modelSaving = false;
  window.renderBilling({error:"[[i18n:ui.sign_in_first]]"});
  window.renderRuntimeMetrics?.({ready:false});
  userMenu.hidden = true;
  document.querySelector('#runtime-panel').hidden = true;
  document.querySelector('#runtime-list').replaceChildren();
  document.querySelector('#session-signin').hidden = false;
  const header = document.querySelector('.header-login');
  header.classList.remove('account-link');
  header.classList.add('login');
  header.textContent = "[[i18n:ui.sign_in_to_runta]]";
  header.setAttribute('data-i18n','ui.sign_in_to_runta');
  header.removeAttribute('title');
  header.disabled = false;
  document.querySelector('#notice').hidden = true;
  tab('agents');
  send('refresh');
};
// FEN-793: the menu bar follows the system until an Appearance choice is saved.
const appearance = {value:'system'};
let appearanceSaved = false;
try {
  const saved = localStorage.getItem('appearance');
  if (saved) { appearance.value = saved; appearanceSaved = true; }
} catch (_) {}
function applyAppearance() {
  document.documentElement.dataset.theme = appearance.value;
  document.querySelectorAll('[data-theme-choice]').forEach(button=>{
    const selected=button.dataset.themeChoice===appearance.value;
    button.setAttribute('aria-checked',String(selected));button.tabIndex=selected?0:-1;
  });
}
appearance.onchange = applyAppearance;
applyAppearance();
const themeButtons=[...document.querySelectorAll('[data-theme-choice]')];
themeButtons.forEach((button,index)=>{
 const select=()=>{appearance.value=button.dataset.themeChoice;appearanceSaved=true;try{localStorage.setItem('appearance',appearance.value);}catch(_){}applyAppearance();send('settings:'+JSON.stringify({theme:appearance.value}));};
 button.onclick=select;
 button.onkeydown=event=>{
  let next;
  if(event.key==='ArrowRight'||event.key==='ArrowDown')next=(index+1)%3;
  else if(event.key==='ArrowLeft'||event.key==='ArrowUp')next=(index+2)%3;
  else if(event.key==='Home')next=0;
  else if(event.key==='End')next=2;
  else return;
  event.preventDefault();themeButtons[next].click();themeButtons[next].focus();
 };
});
// Imported once by a daemon that has no settings yet. Appearance and language
// are sent only when saved here, so defaults do not become explicit choices.
window.exportLocalPreferences = () => {
 const value={};
 if(appearanceSaved)value.theme=appearance.value;
 try{const saved=localStorage.getItem('language');if(saved==='system'||supportedLanguages.includes(saved))value.language=saved;}catch(_){}
 return value;
};
window.renderMagpiePreference = enabled => {
 if(magpieEnabled!==enabled){nativeModelStates.clear();nativeModelRequests.clear();nativeAccountStates.clear();nativeAccountPending.clear();localGatewayModels.clear();localGatewayPending.clear();}
 // Magpie has no switch (FEN-843), but it is on only where it is installed
 // (FEN-828). The panel follows the service: with Magpie off the service
 // takes an agent's own model names and refuses Magpie's.
 magpieEnabled=enabled===true;


};
window.renderMagpieAgents = agents => {
 const next=new Set();
 const changed=[...next].filter(id=>!magpieOffAgents.has(id)).concat([...magpieOffAgents].filter(id=>!next.has(id)));
 for(const id of changed){
  nativeModelStates.delete(id);nativeModelRequests.delete(id);localGatewayModels.delete(id);localGatewayPending.delete(id);
  for(const key of [...nativeAccountStates.keys()])if(key.startsWith(id+':'))nativeAccountStates.delete(key);
  for(const key of [...nativeAccountPending])if(key.startsWith(id+':'))nativeAccountPending.delete(key);
 }
 magpieOffAgents=next;
};
window.renderPreferences = value => {
 window.renderFennecDesktopPreference(value.fennec_desktop === true);

 window.renderMagpiePreference(value.magpie === true);
 window.renderMagpieAgents(value.magpie_off_agents);
 disabledAgents = new Set(Array.isArray(value.disabled_agents) ? value.disabled_agents : []);
 cloudEnableConfirmedAgents = new Set(Array.isArray(value.cloud_enable_confirmed_agents) ? value.cloud_enable_confirmed_agents : []);
 window.renderUpdatePreferences?.(value);
 window.renderTelemetryPreference(value);
 window.renderDeveloperPreferences?.(value);
 window.renderAgentsWrapped?.(value);
 window.renderSandboxPreferences?.(value);
 window.renderAgents(detectedAgents);
 if(['system','light','dark'].includes(value.theme)){
  appearance.value=value.theme;
  if(value.theme_set===true){appearanceSaved=true;try{localStorage.setItem('appearance',appearance.value);}catch(_){}}
  applyAppearance();
 }
 // FEN-588: the one language setting, shared with the Desktop window.
 if(typeof supportedLanguages!=='undefined' && (value.language==='system'||supportedLanguages.includes(value.language)) && languageSetting!==value.language){
  languageSetting=value.language;language=shownLanguage(languageSetting);languageSelect.value=languageSetting;
  try{localStorage.setItem('language',languageSetting);}catch(_){}
  localize();
  window.rerenderUpdater?.();
  window.rerenderDeveloper?.();
  window.rerenderSandboxAudit?.();
  if(providerUsage) window.renderProviders();
   window.rerenderRuntimeMetrics?.();window.rerenderHostMetrics?.();window.rerenderCloudComputers?.();window.rerenderTailnet?.();
  const trigger=languageSelect.nextElementSibling;
  if(trigger?.classList.contains('choice-trigger')){const label=trigger.querySelector('span');if(label)label.textContent=languageSelect.selectedOptions[0].textContent;}
 }
};
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', applyAppearance);

// Fennec Desktop (FEN-320): whether the desktop window runs. Its switch lives
// in the developer options (Ctrl + 5 clicks on the avatar, FEN-602), not in
// Settings, and shows only in builds that carry the window; off by default. A
// change waits for the saved setting to come back before the switch moves.
let fennecDesktopAvailable = false;
let fennecDesktopEnabled = false;
const fennecDesktopOn = () => fennecDesktopAvailable && fennecDesktopEnabled;
window.syncFennecDesktopSwitch = () => {
  const row = document.querySelector('#fennec-desktop-row');
  if (row) row.hidden = !fennecDesktopAvailable;
  const toggle = document.querySelector('#fennec-desktop');
  if (!toggle) return;
  toggle.setAttribute('aria-checked', String(fennecDesktopEnabled));
  toggle.disabled = false;
};
window.renderFennecDesktopAvailable = available => {
  fennecDesktopAvailable = available === true;
  window.syncFennecDesktopSwitch();
};
window.renderFennecDesktopPreference = enabled => {
  fennecDesktopEnabled = enabled === true;
  window.syncFennecDesktopSwitch();
};
window.toggleFennecDesktop = () => {
  const toggle = document.querySelector('#fennec-desktop');
  if (toggle) toggle.disabled = true;
  send('settings:' + JSON.stringify({fennec_desktop: !fennecDesktopEnabled}));
};

// FEN-785: analytics, on by default (docs/telemetry.md). The switch is the
// only setting; turning it off stops all sending at once.
const telemetrySwitch = document.querySelector('#telemetry');
let telemetryEnabled = true;
let telemetryInstallID = '';
// The install ID is only for matching a report to events that carry no
// account: signed out, or a self-hosted computer. Signed in to a Runta
// account, events carry the account ID and the row stays hidden (#3481).
window.syncTelemetryID = () => {
  const row = document.querySelector('#telemetry-id-row');
  const id = telemetryEnabled && !(authorized && !selfHosted) ? telemetryInstallID : '';
  if (row) row.hidden = !id;
  const code = document.querySelector('#telemetry-id');
  if (code && code.textContent !== id) code.textContent = id;
};
window.renderTelemetryPreference = value => {
  if (!telemetrySwitch || !value) return;
  telemetryEnabled = value.telemetry !== false;
  telemetrySwitch.setAttribute('aria-checked', String(telemetryEnabled));
  telemetrySwitch.disabled = value.telemetry_forced_off === true;
  telemetryInstallID = typeof value.telemetry_install_id === 'string' ? value.telemetry_install_id : '';
  window.syncTelemetryID();
};
const telemetryCopy = document.querySelector('#telemetry-id-copy');
if (telemetryCopy) telemetryCopy.onclick = () => {
  const id = document.querySelector('#telemetry-id')?.textContent || '';
  if (!id) return;
  const say = token => (typeof translate === 'function' ? translate(token) : token);
  send('copy-text:' + id);
  telemetryCopy.textContent = say('[[i18n:ui.gs_copied]]');
  setTimeout(() => { telemetryCopy.textContent = say('[[i18n:ui.gs_copy]]'); }, 1500);
};
if (telemetrySwitch) telemetrySwitch.onclick = () => {
  telemetryEnabled = !telemetryEnabled;
  telemetrySwitch.setAttribute('aria-checked', String(telemetryEnabled));
  send('settings:' + JSON.stringify({telemetry: telemetryEnabled}));
};

const loginItemSwitch = document.querySelector('#launch-at-login');
let magpieEnabled = true;
let magpieOffAgents = new Set();
const loginItemApproval = document.querySelector('#login-item-approval');
window.renderLoginItem = value => {
  if (!loginItemSwitch || !loginItemApproval) return;
  loginItemSwitch.disabled = !value.supported;
  loginItemSwitch.setAttribute('aria-checked', String(!!value.enabled));
  loginItemApproval.hidden = !value.approvalRequired;
  if (value.error) showFeedbackToast("[[i18n:ui.could_not_update_login_item_try_again]]");
};
if (loginItemSwitch) loginItemSwitch.onclick = () => {
  loginItemSwitch.disabled = true;
  send('login-item:' + (loginItemSwitch.getAttribute('aria-checked') === 'true' ? 'off' : 'on'));
};
if (loginItemApproval) loginItemApproval.onclick = () => send('login-item:settings');
window.addEventListener('focus', () => send('login-item:status'));
// Accounts and keys also change outside this panel, in Magpie's own page or on
// the cloud computer, so read them again each time the panel comes back.
window.addEventListener('focus', () => {
  if (!authorized || document.querySelector('#providers').hidden) return;
  send('load-providers');
  loadProviderManagement();
});

document.querySelectorAll(".license-link").forEach(button => { button.onclick = () => send("open-license:" + button.dataset.license); });

window.renderApprovals = requests => {
  const region = document.querySelector('#approvals');
  region.replaceChildren(); region.hidden = !requests.length;
  for (const request of requests) {
    const card = document.createElement('div'); card.className = 'approval-card';
    const heading = document.createElement('strong'); heading.textContent = "[[i18n:ui.request_to_run_a_local_command]]";
    const source = document.createElement('p'); source.textContent = request.fingerprint;
    const command = document.createElement('pre'); command.textContent = request.command;
    const warning = document.createElement('p'); warning.textContent = "[[i18n:ui.runs_as_you_with_access_to_your_files_and_network]]";
    const deny = document.createElement('button'); deny.textContent = "[[i18n:ui.deny]]"; deny.onclick = () => send('deny:' + request.id);
    const approve = document.createElement('button'); approve.textContent = "[[i18n:ui.allow_once]]"; approve.onclick = () => send('approve:' + request.id);
    card.append(heading, source, command, warning, deny, approve); region.append(card);
  }
};

window.renderPreparation = state => {
  window.lastPreparationPayload = state;
  window.renderPlanRecovery?.(state);
  const previousStage = window.fennecPreparationStage || '';
  window.fennecPreparationStage = state.stage || '';
  if (lastBillingPayload) window.renderCreditNotice?.(lastBillingPayload);
  const sessionServiceReady = state.session_service_ready === 'true' || state.session_service_ready === true;
  const prepFailed = ['failed', 'offline', 'disabled', 'credentials_required', 'unreachable'].includes(state.stage);
  const prevCloudReady = window.fennecCloudSetupReady === true;
  // A pass opens with allocating (also the one enabling an agent starts); that
  // says nothing about a computer that is already ready, so keep its switches.
  const nextCloudReady = !prepFailed && state.stage !== 'starting' && (state.stage !== 'allocating' || prevCloudReady) && sessionServiceReady;
  window.fennecCloudSetupReady = nextCloudReady;
  if (nextCloudReady !== prevCloudReady && typeof window.renderAgents === 'function') window.renderAgents(detectedAgents);
  sessionListConnecting = !sessionServiceReady && !['agents_installed', 'disabled'].includes(state.stage);
  document.querySelector('#runtime-panel').hidden = !authorized || state.stage === 'disabled' || (sessionListConnecting && visibleSessionCount === 0);
  const panel = document.querySelector('#preparation');
  panel.replaceChildren();
  if (state.stage !== 'offline' && ['manual', 'payment_failed', 'exhausted', 'plan_exhausted'].includes(lastBillingPayload?.billing_notice)) {
    panel.hidden = true;
    window.fennecPreparationVisible = false;
    return;
  }
	if(state.stage==='disabled'){
	 window.fennecPreparationVisible=true;
	 document.querySelector('#runtime-panel').hidden=true;panel.hidden=false;panel.setAttribute('aria-busy','false');
	 const row=document.createElement('div');row.className='preparation-row';
	 const title=document.createElement('span');title.className='preparation-title';title.textContent='[[i18n:ui.cloud_computer_is_not_ready]]';
	 row.append(title);panel.append(row);return;
	}
  // Completed infrastructure is not a global error when individual agents
  // still need sign-in or model selection; those actions belong to their cards.
  panel.hidden = sessionServiceReady || !state.stage || ['waiting_credentials', 'credentials_required', 'agents_installed'].includes(state.stage);
  window.fennecPreparationVisible = !panel.hidden;
  if (!panel.hidden) {
    const runtimeNote = document.querySelector('#runtime-message');
    if (runtimeNote && runtimeNote.className === 'runtime-note') {
      runtimeNote.hidden = true;
      runtimeNote.replaceChildren();
    }
  }
  if (previousStage === 'offline' && state.stage !== 'offline' && typeof nativeAccountStates !== 'undefined') {
    let cleared = false;
    for (const [key, value] of nativeAccountStates) {
      if (key.endsWith(':cloud') && value?.status === 'unavailable') { nativeAccountStates.delete(key); cleared = true; }
    }
    if (typeof nativeModelRequests !== 'undefined') {
      for (const [agent, status] of nativeModelRequests) {
        if (status === 'failed') { nativeModelRequests.delete(agent); cleared = true; }
      }
    }
    if (cleared && typeof window.renderAgents === 'function') window.renderAgents(detectedAgents);
  } else if ((previousStage === 'offline') !== (state.stage === 'offline') && typeof window.renderAgents === 'function') {
    window.renderAgents(detectedAgents);
  }
  if (panel.hidden) return;
  const titles = {checking_resources:"[[i18n:ui.verifying_cloud_computer_resources]]", installing_session_service:"[[i18n:ui.preparing_session_service]]", restoring_model_accounts:"[[i18n:ui.restoring_model_accounts]]", configuring_routes:"[[i18n:ui.finishing_cloud_computer_setup]]", installing_model_plugins:"[[i18n:ui.configuring_model_plugins]]", migrating_credentials:"[[i18n:ui.migrating_model_credentials]]", discovering_providers:"[[i18n:ui.loading_model_configuration]]", waiting_credentials:"[[i18n:ui.reading_sign_in_credentials]]", credentials_required:"[[i18n:ui.sign_in_again_to_continue_setup]]", installing_pi:"[[i18n:ui.installing_pi]]",installing_kimi:"[[i18n:ui.installing_kimi]]", installing_opencode:"[[i18n:ui.installing_opencode]]", starting_magpie:"[[i18n:ui.starting_model_gateway]]", installing_node:"[[i18n:ui.installing_runtime_tools]]", installing_magpie:"[[i18n:ui.installing_model_gateway]]", detecting_versions:"[[i18n:ui.discovering_available_agents]]", syncing_versions:"[[i18n:ui.checking_cloud_agents]]", installing_claude:"[[i18n:ui.installing_claude_code]]", installing_codex:"[[i18n:ui.installing_codex]]", agents_installed:"[[i18n:ui.waiting_for_model_gateway_configuration]]", allocating:"[[i18n:ui.allocating_cloud_computer]]", starting:"[[i18n:ui.starting_cloud_computer]]", connecting:"[[i18n:ui.connecting_to_cloud_computer]]", runtime_ready:"[[i18n:ui.environment_started_agent_installation_pending]]", offline:"[[i18n:ui.offline_waiting_for_network]]", failed:"[[i18n:ui.environment_preparation_failed]]"};
  const row = document.createElement('div'); row.className = 'preparation-row';
  const title = document.createElement('span'); title.className = 'preparation-title';
  const updateRequired = state.status === 'fennec_update_required';
  const reasons = {network_offline:"[[i18n:ui.offline_waiting_for_network]]", cloud_unreachable:"[[i18n:ui.cant_reach_cloud_computer]]", server_unreachable:"[[i18n:ui.cant_reach_your_server]]", native_credentials_need_attention:"[[i18n:ui.sign_in_to_the_agents_you_want_to_use_on_your_mac_then_retry]]",model_routes_need_attention:"[[i18n:ui.some_agent_models_need_configuration]]", routes_configured_inference_pending:"[[i18n:ui.models_configured_verification_pending]]", no_local_model_credentials:"[[i18n:ui.no_local_model_credentials_configured]]", no_model_providers:"[[i18n:ui.no_model_providers_configured]]", no_compatible_model_providers:"[[i18n:ui.no_compatible_model_configuration]]", provider_catalog_unavailable:"[[i18n:ui.unable_to_load_model_configuration]]", provider_selection_required:"[[i18n:ui.waiting_for_model_provider_selection]]", billing_restricted:"[[i18n:ui.choose_plan_or_add_credits_to_create_cloud_computer]]"};
  title.textContent = state.stage === 'setup_retrying' ? "[[i18n:ui.retrying_setup]]" : state.stage === 'session_unavailable' ? "[[i18n:ui.sessions_connection_unavailable]]" : reasons[state.status] || titles[state.stage] || "[[i18n:ui.preparing_2]]";
  if (updateRequired) title.textContent = "[[i18n:ui.cloud_requires_fennec_update]]";
  const indicator = document.createElement('span'); indicator.className = 'preparation-indicator';
  const billing = (state.stage === 'failed' || state.stage === 'unreachable') && state.status === 'billing_restricted';
  // Unreachable reads like offline: nothing to do but wait, and no progress.
  const isUnreachable = (state.stage === 'unreachable' && !billing) || state.stage === 'session_unavailable';
  const isOffline = state.stage === 'offline' || isUnreachable;
  const needsAction = ['failed', 'credentials_required', 'agents_installed'].includes(state.stage) || billing;
  panel.setAttribute('aria-busy', String(!needsAction && !isOffline));
  if (isOffline) {
    indicator.innerHTML = '<svg viewBox="0 0 20 20" aria-hidden="true"><path d="M3 3l14 14M16.7 13.5A4 4 0 0 0 15 6.1h-.7A5.5 5.5 0 0 0 4.6 4.7M3.5 8.1A4.5 4.5 0 0 0 5.5 16h8"/></svg>';
  } else if (needsAction) {
    indicator.innerHTML = '<svg viewBox="0 0 20 20" aria-hidden="true"><circle cx="10" cy="10" r="7.5"/><path d="M10 6v5m0 3h.01"/></svg>';
  } else {
    title.classList.add('loading-shimmer');
    indicator.classList.add('working');
    indicator.setAttribute('role', 'progressbar');
    indicator.setAttribute('aria-label', "[[i18n:ui.setup_progress]]");
    indicator.innerHTML = '<svg viewBox="0 0 20 20" aria-hidden="true"><circle class="progress-track" cx="10" cy="10" r="7.5"/><path d="M10 2.5a7.5 7.5 0 0 1 7.5 7.5"/></svg>';
  }
  row.append(title, indicator); panel.append(row);
  if (!needsAction && !isOffline) {
    const stageWeights = {
      allocating: 14,
      starting: 26,
      connecting: 38,
      checking_resources: 48,
      syncing_versions: 54,
      installing_node: 64,
      installing_session_service: 72,
      installing_magpie: 76,
      starting_magpie: 80,
      migrating_credentials: 86,
      installing_claude: 92,
      installing_codex: 94,
      installing_pi: 96,
      installing_kimi: 97
    };
    const pct = stageWeights[state.stage] || 30;
    const bar = document.createElement('div');
    bar.className = 'preparation-progress';
    const fill = document.createElement('div');
    fill.className = 'preparation-progress-fill';
    if (fill.style) fill.style.width = pct + '%';
    else fill.setAttribute?.('style', 'width:' + pct + '%');
    bar.append(fill);
    panel.append(bar);
    const note = document.createElement('p');
    note.textContent = "[[i18n:ui.cloud_setup_no_sign_ins_copied]]";
    panel.append(note);
  }
  if (isOffline) {
    const detail = document.createElement('p');
    detail.textContent = isUnreachable ? "[[i18n:ui.reconnects_automatically]]" : "[[i18n:ui.reconnects_automatically_when_back_online]]";
    panel.append(detail);
  }
  if (state.stage === 'failed' && !billing && !updateRequired) {
    const failureStepMessages = {
      resolve: "[[i18n:ui.setup_failed_connecting]]",
      shell_check: "[[i18n:ui.setup_failed_connecting]]",
      capacity: "[[i18n:ui.setup_failed_resources]]",
      terminal_binary: "[[i18n:ui.setup_failed_session_service]]",
      herdr: "[[i18n:ui.setup_failed_session_service]]",
      start_resident: "[[i18n:ui.setup_failed_session_service]]",
      manifest: "[[i18n:ui.setup_failed_tools]]",
      install_node: "[[i18n:ui.setup_failed_tools]]",
      install_agents: "[[i18n:ui.setup_failed_tools]]",
      sync_accounts: "[[i18n:ui.setup_failed_accounts]]",
      install_magpie: "[[i18n:ui.setup_failed_accounts]]",
      start_magpie: "[[i18n:ui.setup_failed_accounts]]",
      recover_routes: "[[i18n:ui.setup_failed_accounts]]"
    };
    const detail = document.createElement('p');
    detail.textContent = failureStepMessages[state.failure_step] || "[[i18n:ui.unable_to_finish_setup_please_retry]]";
    panel.append(detail);
  }
  if (billing) {
    // Out of credits: retrying alone cannot succeed, so lead with topping up.
    const topUp = document.createElement('button');
    // Someone who has a plan and used up its hours needs credits, not a plan.
    topUp.textContent = lastBillingPayload && lastBillingPayload.plan ? "[[i18n:ui.add_credits]]" : "[[i18n:ui.choose_a_plan]]";
    topUp.onclick = () => send(lastBillingPayload?.plan ? 'open-billing' : 'open-plans');
    panel.append(topUp);
  }
  if (updateRequired) {
    const update = document.createElement('button');
    update.textContent = "[[i18n:ui.check_for_updates]]";
    update.onclick = () => send('update-check');
    panel.append(update);
  }
  if (needsAction && !updateRequired) {
    const retry = document.createElement('button');
    const loginRequired = state.stage === 'credentials_required';
    retry.textContent = loginRequired ? "[[i18n:ui.sign_in]]" : "[[i18n:ui.retry]]";
    retry.onclick = () => send(loginRequired ? 'login' : 'retry-runtime');
    panel.append(retry);
  }
};

send('ready');

window.renderProviderCatalog = candidates => {
  // Preserve a typed candidate list for the upcoming configuration control.
  window.fennecProviderCandidates = candidates.map(({id,name,model,compatible}) => ({id,name,model,compatible}));
};

let lastBillingPayload = {};
const billingFields = [
 ['balance',"[[i18n:ui.available_balance]]",'<path d="M4 6h12a2 2 0 0 1 2 2v8H4a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h11v2M18 10h-5v4h5"/><path d="M15 12h.01"/>'],
 ['spend',"[[i18n:ui.last_30_days_spend]]",'<rect x="3" y="4" width="14" height="14" rx="2"/><path d="M6 2v4m8-4v4M3 8h14m-11 6 3-3 2 2 3-3"/>'],
 ['cpu','CPU','<rect x="5" y="5" width="10" height="10" rx="2"/><rect x="8" y="8" width="4" height="4" rx=".5"/><path d="M7 2v3m6-3v3M7 15v3m6-3v3M2 7h3m-3 6h3m10-6h3m-3 6h3"/>'],
 ['memory',"[[i18n:ui.memory]]",'<rect x="2" y="5" width="16" height="10" rx="2"/><path d="M5 8v4m3-4v4m4-4v4m3-4v4M5 15v2m5-2v2m5-2v2"/>'],
 ['disk',"[[i18n:ui.disk]]",'<path d="m4 4-2 8v4a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-4l-2-8Z"/><path d="M2 12h16m-4 3h.01m-3 0h.01"/>']
];
function renderBillingRows(payload,loading){
 const content=document.querySelector('#billing-content');content.replaceChildren();
 content.setAttribute('aria-busy',String(loading));
 const planHeader=document.querySelector('.billing-card>.billing-plan');
 if(planHeader)planHeader.hidden=true;
 const planRow=document.createElement('div');planRow.className='billing-row billing-plan-row';
 const planTitle=document.createElement('span');planTitle.className='billing-field-label';
 const planIcon=document.createElement('span');planIcon.className='billing-field-icon';planIcon.setAttribute('aria-hidden','true');
 planIcon.innerHTML='<svg viewBox="0 0 20 20"><circle cx="10" cy="6.8" r="3.2"/><path d="M4.2 16.8c.7-2.9 3-4.6 5.8-4.6s5.1 1.7 5.8 4.6"/></svg>';
 const planLabel=document.createElement('span');planLabel.id='billing-account-label';planLabel.className='billing-account-name';
 if(currentProfileName){planLabel.textContent=currentProfileName;planLabel.title=currentProfileName;}
 else{planLabel.setAttribute('data-i18n','ui.account');planLabel.textContent="[[i18n:ui.account]]";}
 planTitle.append(planIcon,planLabel);
 const planBadge=document.createElement('span');planBadge.className='billing-plan-badge';planBadge.textContent=planName(payload.plan)||"[[i18n:ui.pay_as_you_go]]";
 planRow.append(planTitle,planBadge);
 content.append(planRow);
 const resources=document.createElement('div');resources.className='billing-resources';
 let missing=false;
 for(const [key,label,path] of billingFields){
  const raw=payload[key];
  const money=key==='balance'||key==='spend';
  const valid=money?typeof raw==='number'&&Number.isFinite(raw):raw!==null&&raw!==undefined&&raw!=='';
  missing ||= !valid;
  const row=document.createElement('div');row.className='billing-row';
  const title=document.createElement('span');title.className='billing-field-label';
  const icon=document.createElement('span');icon.className='billing-field-icon';icon.setAttribute('aria-hidden','true');
  icon.innerHTML=`<svg viewBox="0 0 20 20">${path}</svg>`;
  const text=document.createElement('span');text.textContent=label;title.append(icon,text);
  const value=document.createElement('span');value.className='billing-value';
  if(loading&&!valid){value.classList.add('setting-skeleton','billing-skeleton-value');value.setAttribute('aria-label',"[[i18n:ui.loading]]");}
  else value.textContent=valid?(money?new Intl.NumberFormat(document.documentElement.lang,{style:'currency',currency:payload.currency||'USD'}).format(raw/100):String(raw)):'—';
  // Hours the Fennec plan covers cost nothing: mark them, so they don't read as charged.
  const included=!money&&valid&&!loading?payload[`${key}_included`]:null;
  if(included){
   const tr=token=>(typeof translate==='function'?translate(token):token);
   const note=document.createElement('span');note.className='billing-included';
   note.textContent=payload[`${key}_fully_included`]===true?tr("[[i18n:ui.included_in_plan]]"):tr("[[i18n:ui.included_in_plan_amount]]").replace('{amount}',String(included));
   value.append(note);
  }
  row.append(title,value);
  if(money)content.append(row);else resources.append(row);
 }
 content.append(resources);
 let planSection=document.querySelector('#account-plan');
 if(!planSection){planSection=document.createElement('div');planSection.id='account-plan';document.querySelector('#account .billing-card').after(planSection);}
 if(!loading){planSection.replaceChildren();renderPlanRows(planSection,payload);}
 const reauthRequired=payload.reauth_required===true;
 const webOnly=payload.web_only===true;
 const offline=payload.offline===true;
 // payload.stale only means the billing ledger lags a little behind; the numbers
 // shown are still valid and Retry cannot make them fresher, so it gets no footer.
 const showFooter=!loading&&(reauthRequired||webOnly||offline||missing||payload.error);
 if(showFooter){
  const footer=document.createElement('div');footer.className='billing-footer';
  const status=document.createElement('span');status.className='billing-status';
  status.textContent=offline?"[[i18n:ui.offline_waiting_for_network]]":reauthRequired?"[[i18n:ui.sign_in_again_to_enable_billing_access]]":webOnly?"[[i18n:ui.view_billing_in_runta_dashboard]]":(payload.error||'');
  const retry=document.createElement('button');retry.type='button';retry.textContent="[[i18n:ui.retry]]";
  if(reauthRequired){
   retry.textContent="[[i18n:ui.sign_in]]";
   retry.onclick=()=>send('reauthenticate');
  }else if(webOnly){
   retry.textContent="[[i18n:ui.open_in_browser]]";
   retry.onclick=()=>send('open-dashboard');
  }else{
   retry.style.visibility=!offline?'visible':'hidden';
   retry.onclick=()=>{window.renderBillingLoading();send('load-billing');};
  }
  footer.append(status,retry);content.append(footer);
 }
}
function planName(plan){return plan==='starter'?"[[i18n:ui.plan_starter]]":plan==='pro'?"[[i18n:ui.plan_pro]]":'';}
// The Fennec plan: what is left of this month's hours and a way to change the
// plan in the Runta dashboard. Hidden when the environment has no plans
// (payload.plan is absent).
function renderPlanRows(content,payload){
 if(typeof payload.plan!=='string')return;
 const plan=document.createElement('div');plan.className='card plan-account-card';
 const title=document.createElement('div');title.className='billing-field-label plan-account-heading';title.textContent=payload.plan?planName(payload.plan):"[[i18n:ui.saving_plan_title]]";content.append(title);
 const formatDate=value=>{const date=new Date(value);return Number.isNaN(date.getTime())?'':new Intl.DateTimeFormat(document.documentElement.lang,{month:'short',day:'numeric'}).format(date);};
 if(!payload.plan)window.renderPlanOverview?.(plan);
 if(payload.plan){
  const date=formatDate(payload.plan_period_end);
  const status=document.createElement('div');status.className='billing-status';
  // Translate before filling placeholders: the token is replaced as a whole.
  const tr=token=>(typeof translate==='function'?translate(token):token);
  status.textContent=payload.plan_next?tr("[[i18n:ui.plan_changes_on]]").replace('{plan}',tr(planName(payload.plan_next))).replace('{date}',date)
   :payload.plan_cancel_at_period_end?tr("[[i18n:ui.plan_ends_on]]").replace('{date}',date)
   :tr("[[i18n:ui.plan_renews_on]]").replace('{date}',date);
  if(date)title.append(document.createTextNode(' · '+status.textContent));
  const allowances=Array.isArray(payload.plan_allowances)?payload.plan_allowances:[];
  if(allowances.length){
   const number=value=>{const parsed=Number(value);return Number.isFinite(parsed)?new Intl.NumberFormat(document.documentElement.lang,{maximumFractionDigits:0}).format(parsed):String(value);};
   const labels={cpu:'CPU',memory:"[[i18n:ui.memory]]",storage:"[[i18n:ui.disk]]"};
   for(const allowance of allowances){
    const row=document.createElement('div');row.className='billing-row';
    const label=document.createElement('span');label.className='billing-field-label';label.textContent=labels[allowance.resource]||allowance.resource;
    const value=document.createElement('span');value.className='billing-value';
    value.classList.add('plan-allowance');
    value.textContent=translate('[[i18n:ui.plans_allowance]]').replace('{used}',number(Math.max(0,Number(allowance.included)-Number(allowance.remaining)))).replace('{total}',number(allowance.included)).replace('{remaining}',number(allowance.remaining)).replace('{unit}',allowance.unit||'');
    row.append(label,value);plan.append(row);
   }
  }
 }
 if(payload.plan){
  const action=document.createElement('button');action.type='button';action.className='billing-plan-action';
  action.textContent="[[i18n:ui.plan_change_cancel]]";
  action.onclick=()=>send('open-billing');
  plan.append(action);
 }
 content.append(plan);
}
window.renderBillingLoading = () => { if (!selfHosted) renderBillingRows(lastBillingPayload,true); };
window.renderBilling = payload => {lastBillingPayload=payload;if(!selfHosted){renderBillingRows(payload,false);window.renderCreditNotice?.(payload);if(window.lastPreparationPayload)window.renderPreparation(window.lastPreparationPayload);}};
// The Account tab of a paired self-hosted computer: where it is and how this Mac
// recognizes it, using the billing card's rows.
window.renderSelfHosted = status => {
 if(!selfHosted)return;
 const content=document.querySelector('#billing-content');content.replaceChildren();
 content.setAttribute('aria-busy','false');
 const planHeader=document.querySelector('.billing-card>.billing-plan');
 if(planHeader)planHeader.hidden=true;
 const row=(label,iconPath,value,className)=>{
  const element=document.createElement('div');element.className=className||'billing-row';
  const title=document.createElement('span');title.className='billing-field-label';
  const icon=document.createElement('span');icon.className='billing-field-icon';icon.setAttribute('aria-hidden','true');
  icon.innerHTML=`<svg viewBox="0 0 20 20">${iconPath}</svg>`;
  const text=document.createElement('span');text.textContent=label;title.append(icon,text);
  element.append(title,value);return element;
 };
 const field=text=>{const value=document.createElement('span');value.className='billing-value self-hosted-value';value.textContent=text||'—';if(text)value.title=text;return value;};
 const badge=document.createElement('span');badge.className='billing-plan-badge';badge.textContent="[[i18n:ui.self_hosted]]";
 content.append(row("[[i18n:ui.your_server]]",'<rect x="3" y="3" width="14" height="6" rx="1.5"/><rect x="3" y="11" width="14" height="6" rx="1.5"/><path d="M6 6h.01M6 14h.01"/>',badge,'billing-row billing-plan-row'));
 if(!status||status.paired!==true){
  const footer=document.createElement('div');footer.className='billing-footer';
  const message=document.createElement('span');message.className='billing-status';message.textContent="[[i18n:ui.server_details_unavailable]]";
  footer.append(message);content.append(footer);return;
 }
 const address=status.host?(String(status.host).includes(':')?`[${status.host}]`:status.host)+(status.port&&status.port!==22?`:${status.port}`:''):'';
 content.append(
  row("[[i18n:ui.server_address]]",'<circle cx="10" cy="10" r="7"/><path d="M3 10h14M10 3c2.5 2.5 2.5 11.5 0 14M10 3c-2.5 2.5-2.5 11.5 0 14"/>',field(address)),
  row("[[i18n:ui.machine_id]]",'<rect x="4" y="4" width="12" height="12" rx="2"/><path d="M7.5 8h5M7.5 12h3"/>',field(status.machine_id)),
  row("[[i18n:ui.host_key]]",'<circle cx="7" cy="12" r="3"/><path d="m9 10 6-6m-2 2 2 2"/>',field(status.host_key_fingerprint))
 );
};

let lastMetricsPayload = { ready: false };
const METRIC_HISTORY_LEN = 24;
const cpuHistory = [];
const memHistory = [];
const cpuScaleState = { lo: null, hi: null };
const memScaleState = { lo: null, hi: null };
let metricsRuntimeKey = '';

function ensureRuntimeMetricsCard() {
 let card = document.querySelector('#runtime-metrics-card');
 if (card) return card;
 const computersSection = document.querySelector('#computers');
 if (!computersSection) return null;
 card = document.createElement('div');
 card.id = 'runtime-metrics-card';
 card.className = 'card runtime-metrics-card';
 computersSection.prepend(card);
 return card;
}
function formatTrafficBytes(bytes) {
 if (typeof bytes !== 'number' || !Number.isFinite(bytes) || bytes < 0) return '0 B';
 if (bytes >= 1073741824) return (bytes / 1073741824).toFixed(2) + ' GB';
 if (bytes >= 1048576) return (bytes / 1048576).toFixed(1) + ' MB';
 if (bytes >= 1024) return Math.round(bytes / 1024) + ' KB';
 return bytes + ' B';
}
function formatMemoryMiB(mib) {
 if (typeof mib !== 'number' || !Number.isFinite(mib) || mib < 0) return '0 MB';
 if (mib >= 1024) return (mib / 1024).toFixed(1) + ' GB';
 return Math.round(mib) + ' MB';
}
function diskUsage(payload) {
 const used = payload.disk_used_bytes;
 const total = payload.disk_total_bytes;
 if (typeof used !== 'number' || !Number.isFinite(used) || used < 0 ||
     typeof total !== 'number' || !Number.isFinite(total) || total <= 0 || used > total) return null;
 return { text: formatMemoryMiB(used / 1048576) + ' / ' + formatMemoryMiB(total / 1048576), percent: used / total * 100 };
}
function sparklinePaths(samples, opts = {}) {
 const width = opts.width || 112;
 const height = opts.height || 24;
 const fullMax = Math.max(1, Number(opts.fullMax) || 100);
 const minSpan = Math.max(0.05, Number(opts.minSpan) || 0.4);
 const scaleState = opts.scaleState || null;
 const rawPts = samples.length >= 2 ? samples : (samples.length === 1 ? [samples[0], samples[0]] : [0, 0]);
 const pts = rawPts.map(v => Math.max(0, Math.min(fullMax, Number(v) || 0)));
 let rawMin = pts[0];
 let rawMax = pts[0];
 for (let i = 1; i < pts.length; i++) {
  if (pts[i] < rawMin) rawMin = pts[i];
  if (pts[i] > rawMax) rawMax = pts[i];
 }
 const span = rawMax - rawMin;
 const effSpan = Math.max(span, minSpan);
 const pad = effSpan * 0.35;
 const mid = (rawMin + rawMax) / 2;
 let zoomLo = mid - effSpan / 2 - pad;
 let zoomHi = mid + effSpan / 2 + pad;
 if (zoomLo < 0) {
  zoomHi = Math.min(fullMax, Math.max(rawMax + pad, effSpan + pad * 1.4));
  zoomLo = 0;
 }
 if (zoomHi > fullMax) {
  zoomLo = Math.max(0, zoomLo - (zoomHi - fullMax));
  zoomHi = fullMax;
 }
 const ratio = Math.min(1, span / (fullMax * 0.55));
 const blend = ratio * ratio * (3 - 2 * ratio);
 let targetLo = Math.min(rawMin, zoomLo * (1 - blend));
 let targetHi = Math.max(rawMax, zoomHi * (1 - blend) + fullMax * blend);
 if (targetHi - targetLo < minSpan) {
  targetHi = Math.min(fullMax, targetLo + minSpan);
  if (targetHi - targetLo < minSpan) targetLo = Math.max(0, targetHi - minSpan);
 }
 let lo = targetLo;
 let hi = targetHi;
 if (scaleState) {
  if (scaleState.lo === null || scaleState.hi === null) {
   scaleState.lo = targetLo;
   scaleState.hi = targetHi;
  } else {
   scaleState.lo = targetLo <= scaleState.lo ? targetLo : scaleState.lo + (targetLo - scaleState.lo) * 0.38;
   scaleState.hi = targetHi >= scaleState.hi ? targetHi : scaleState.hi + (targetHi - scaleState.hi) * 0.38;
  }
  lo = Math.min(rawMin, scaleState.lo);
  hi = Math.max(rawMax, scaleState.hi);
 }
 const denom = Math.max(1e-6, hi - lo);
 const topPad = 2.5;
 const botPad = 3.5;
 const usableH = Math.max(4, height - topPad - botPad);
 const step = width / Math.max(1, METRIC_HISTORY_LEN - 1);
 const startX = width - (pts.length - 1) * step;
 const coords = pts.map((val, idx) => {
  const norm = Math.max(0, Math.min(1, (val - lo) / denom));
  const x = (startX + idx * step).toFixed(1);
  const y = (height - botPad - norm * usableH).toFixed(1);
  return [x, y];
 });
 const line = 'M' + coords.map(([x, y]) => x + ',' + y).join(' L');
 const firstX = coords[0][0];
 const lastX = coords[coords.length - 1][0];
 const area = line + ` L${lastX},${height} L${firstX},${height} Z`;
 return { line, area, lo, hi };
}
function drawRuntimeMetrics() {
 const card = ensureRuntimeMetricsCard();
 if (!card) return;
 const payload = lastMetricsPayload || {};
 const t = token => (typeof translate === 'function' ? translate(token) : token);
 const ready = payload.ready === true;
 const cloudIconSVG = '<svg viewBox="0 0 20 20"><path d="M5.8 15.2h8.6a3.4 3.4 0 0 0 .35-6.78A4.9 4.9 0 0 0 5.1 7.2a3.9 3.9 0 0 0 .7 8Z"/></svg>';
 const cpuIconSVG = '<svg viewBox="0 0 20 20"><rect x="5" y="5" width="10" height="10" rx="2"/><rect x="8" y="8" width="4" height="4" rx=".5"/><path d="M7 2v3m6-3v3M7 15v3m6-3v3M2 7h3m-3 6h3m10-6h3m-3 6h3"/></svg>';
 const memIconSVG = '<svg viewBox="0 0 20 20"><rect x="2" y="5" width="16" height="10" rx="2"/><path d="M5.5 8v4m3-4v4m3-4v4m3-4v4M6 15v2m4-2v2m4-2v2"/></svg>';
 const netIconSVG = '<svg viewBox="0 0 20 20"><circle cx="10" cy="10" r="7.2"/><path d="M2.8 10h14.4M10 2.8c2.4 2.3 2.4 12.1 0 14.4-2.4-2.3-2.4-12.1 0-14.4Z"/></svg>';

 if (!ready) {
  card.dataset.mode = 'inactive';
  card.replaceChildren();
  const head = document.createElement('div');
  head.className = 'runtime-metrics-head';
  const titleWrap = document.createElement('span');
  titleWrap.className = 'runtime-metrics-title-wrap';
  const headIcon = document.createElement('span');
  headIcon.className = 'billing-field-icon';
  headIcon.setAttribute('aria-hidden', 'true');
  headIcon.innerHTML = cloudIconSVG;
  const title = document.createElement('span');
  title.className = 'runtime-metrics-title';
  title.textContent = t('[[i18n:ui.cloud_computer]]');
  titleWrap.append(headIcon, title);
  const spec = document.createElement('span');
  spec.className = 'runtime-metrics-spec is-inactive';
  const st = payload.status || 'checking';
  spec.textContent = st === 'creating'
   ? t('[[i18n:ui.creating]]')
   : st === 'offline'
    ? t('[[i18n:ui.offline]]')
    : st === 'not_created' ? t('[[i18n:ui.not_created]]')
    : (st === 'checking' || st === 'unknown') ? t('[[i18n:ui.checking]]')
    : st === 'connecting' ? t('[[i18n:ui.connecting]]')
    : st === 'setup_failed' ? t('[[i18n:ui.environment_preparation_failed]]')
    : t('[[i18n:ui.cloud_temporarily_unavailable]]');
  head.append(titleWrap, spec);
  const emptyRow = document.createElement('div');
  emptyRow.className = 'runtime-metrics-empty';
  const msg = document.createElement('span');
  msg.textContent = st === 'billing_restricted'
   ? t('[[i18n:ui.choose_plan_or_add_credits_to_create_cloud_computer]]')
   : st === 'creating'
    ? t('[[i18n:ui.preparing_cloud_computer]]')
    : st === 'offline'
     ? t('[[i18n:ui.offline_waiting_for_network]]')
     : st === 'not_created' ? t('[[i18n:ui.no_cloud_computer_created_yet]]')
     : (st === 'checking' || st === 'unknown') ? t('[[i18n:ui.cloud_status_checking]]')
     : st === 'connecting' ? t('[[i18n:ui.connecting_to_cloud_computer]]')
     : st === 'setup_failed' ? t('[[i18n:ui.unable_to_finish_setup_please_retry]]')
     : t('[[i18n:ui.cloud_waiting_for_recovery]]');
  emptyRow.append(msg);
  if (st === 'not_created' || st === 'billing_restricted' || st === 'setup_failed') {
   const btn = document.createElement('button');
   btn.type = 'button';
   btn.className = 'version-action';
   if (st === 'billing_restricted') {
    btn.textContent = lastBillingPayload && lastBillingPayload.plan ? t('[[i18n:ui.add_credits]]') : t('[[i18n:ui.choose_a_plan]]');
    btn.onclick = () => lastBillingPayload?.plan ? send('open-billing') : window.openPlans();
   } else if (st === 'setup_failed') {
    btn.textContent = t('[[i18n:ui.retry]]');
    btn.onclick = () => {
     lastMetricsPayload = { ready: false, status: 'connecting' };
     drawRuntimeMetrics();
     send('retry-runtime');
    };
   } else {
    btn.textContent = t('[[i18n:ui.create]]');
    btn.onclick = () => {
     lastMetricsPayload = { ready: false, status: 'creating' };
     drawRuntimeMetrics();
     send('retry-runtime');
    };
   }
   emptyRow.append(btn);
  }
  card.append(head, emptyRow);
  return;
 }

 if (card.dataset.mode !== 'live') {
  card.dataset.mode = 'live';
 card.replaceChildren();
  card.innerHTML =
   '<div class="runtime-metrics-head">' +
   '<span class="runtime-metrics-title-wrap"><span class="billing-field-icon" aria-hidden="true">' + cloudIconSVG + '</span><span class="runtime-metrics-title" id="rt-card-title"></span></span>' +
   '<span class="runtime-metrics-spec" id="rt-card-spec"></span>' +
   '</div>' +
   '<div class="runtime-metrics-grid">' +
   '<div class="runtime-metric-cell">' +
   '<div class="runtime-metric-top"><span class="runtime-metric-label"><span class="metric-mini-icon" aria-hidden="true">' + cpuIconSVG + '</span><span>CPU</span></span><strong class="runtime-metric-value" id="rt-cpu-val"></strong></div>' +
   '<svg class="metric-sparkline" viewBox="0 0 112 24" preserveAspectRatio="none" aria-hidden="true"><defs><linearGradient id="spark-cpu-grad" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="#f38d25" stop-opacity="0.28"/><stop offset="100%" stop-color="#f38d25" stop-opacity="0.0"/></linearGradient></defs><path class="metric-spark-area" id="rt-cpu-area" fill="url(#spark-cpu-grad)"/><path class="metric-spark-line" id="rt-cpu-line"/></svg>' +
   '</div>' +
   '<div class="runtime-metric-cell">' +
   '<div class="runtime-metric-top"><span class="runtime-metric-label"><span class="metric-mini-icon" aria-hidden="true">' + memIconSVG + '</span><span id="rt-mem-lbl"></span></span><strong class="runtime-metric-value" id="rt-mem-val"></strong></div>' +
   '<svg class="metric-sparkline" viewBox="0 0 112 24" preserveAspectRatio="none" aria-hidden="true"><defs><linearGradient id="spark-mem-grad" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="#f38d25" stop-opacity="0.28"/><stop offset="100%" stop-color="#f38d25" stop-opacity="0.0"/></linearGradient></defs><path class="metric-spark-area" id="rt-mem-area" fill="url(#spark-mem-grad)"/><path class="metric-spark-line" id="rt-mem-line"/></svg>' +
   '</div>' +
   '<div class="runtime-metric-cell runtime-metric-net-cell">' +
   '<div class="runtime-metric-top"><span class="runtime-metric-label"><span class="metric-mini-icon" aria-hidden="true">' + netIconSVG + '</span><span id="rt-net-lbl"></span></span></div>' +
   '<div class="runtime-net-rows"><div class="runtime-net-row"><span class="net-dir">↑</span><strong id="rt-net-up"></strong></div><div class="runtime-net-row"><span class="net-dir">↓</span><strong id="rt-net-down"></strong></div></div>' +
   '</div>' +
   '</div>' +
   '<div class="runtime-disk-row">' +
   '<div class="runtime-metric-top"><span class="runtime-metric-label"><span class="metric-mini-icon" aria-hidden="true"><svg viewBox="0 0 20 20"><path d="m4 4-2 8v4a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-4l-2-8Z"/><path d="M2 12h16m-4 3h.01m-3 0h.01"/></svg></span><span id="rt-disk-lbl"></span></span><span class="runtime-metric-value" id="rt-disk-val"></span></div>' +
   '<div class="runtime-disk-track" id="rt-disk-meter" role="meter" aria-labelledby="rt-disk-lbl" aria-valuemin="0" aria-valuemax="100"><div id="rt-disk-fill"></div></div>' +
   '</div>';
 }

 const vcpus = payload.vcpus || 2;
 const minGiB = Math.max(1, Math.round((payload.memory_min_mib || 4096) / 1024));
 const maxGiB = Math.max(minGiB, Math.round((payload.memory_max_mib || 16384) / 1024));
 card.querySelector('#rt-card-title').textContent = payload.name || t('[[i18n:ui.cloud_computer]]');
 // GB like This Mac and every meter on the page (FEN-705).
 // A plan's new size is configured before the restart that applies it; the
 // guest's own vCPU count shows what is running now.
 const sizePending = payload.guest_vcpus > 0 && payload.configured_vcpus > 0 && payload.guest_vcpus !== payload.configured_vcpus;
 card.querySelector('#rt-card-spec').textContent = vcpus + ' vCPU · ' + maxGiB + ' GB' + (sizePending ? ' · ' + t('[[i18n:ui.new_size_after_idle_restart]]') : '');
 card.querySelector('#rt-mem-lbl').textContent = t('[[i18n:ui.memory]]');
 card.querySelector('#rt-net-lbl').textContent = t('[[i18n:ui.network]]');
 card.querySelector('#rt-disk-lbl').textContent = t('[[i18n:ui.disk]]');
 const disk = diskUsage(payload);
 card.querySelector('#rt-disk-val').textContent = disk ? disk.text : '—';
 const diskMeter = card.querySelector('#rt-disk-meter');
 diskMeter.style.visibility = disk ? 'visible' : 'hidden';
 if (disk) {
  diskMeter.setAttribute('aria-valuenow', disk.percent.toFixed(1));
  diskMeter.setAttribute('aria-valuetext', disk.text);
 } else {
  diskMeter.removeAttribute('aria-valuenow');
  diskMeter.removeAttribute('aria-valuetext');
 }
 card.querySelector('#rt-disk-fill').style.width = (disk ? disk.percent : 0) + '%';

 const cpuNum = typeof payload.cpu_percent === 'number' ? payload.cpu_percent : 0;
 const curMiB = payload.memory_current_mib || payload.memory_min_mib || 4096;
 const maxMiB = Math.max(curMiB, payload.memory_max_mib || 16384);
 const usedBytes = Number(payload.memory_used_bytes) || 0;
 const usedMiB = payload.memory_used_mib || 0;
 const exactUsedMiB = usedBytes > 0 ? usedBytes / 1048576 : usedMiB;
 card.querySelector('#rt-cpu-val').textContent = cpuNum.toFixed(1) + '%';
 card.querySelector('#rt-mem-val').textContent = formatMemoryMiB(exactUsedMiB);

 const cpuPaths = sparklinePaths(cpuHistory, { fullMax: 100, minSpan: 0.25, scaleState: cpuScaleState });
 card.querySelector('#rt-cpu-area').setAttribute('d', cpuPaths.area);
 card.querySelector('#rt-cpu-line').setAttribute('d', cpuPaths.line);

 const memFullMax = Math.min(maxMiB, Math.max(curMiB, exactUsedMiB * 1.15));
 const memPaths = sparklinePaths(memHistory, { fullMax: memFullMax, minSpan: 0.05, scaleState: memScaleState });
 card.querySelector('#rt-mem-area').setAttribute('d', memPaths.area);
 card.querySelector('#rt-mem-line').setAttribute('d', memPaths.line);

 const upEl = card.querySelector('#rt-net-up');
 const downEl = card.querySelector('#rt-net-down');
 upEl.textContent = formatTrafficBytes(payload.net_tx_bytes || 0);
 downEl.textContent = formatTrafficBytes(payload.net_rx_bytes || 0);
 const netCell = card.querySelector('.runtime-metric-net-cell');
 if (netCell) {
  netCell.title = (payload.net_tx_bps > 0 || payload.net_rx_bps > 0)
   ? '↑ ' + formatTrafficBytes(payload.net_tx_bps || 0) + '/s   ↓ ' + formatTrafficBytes(payload.net_rx_bps || 0) + '/s'
   : '';
 }
}
window.renderRuntimeMetrics = payload => {
 lastMetricsPayload = payload || { ready: false };
 if (lastMetricsPayload.ready === true) {
  const rtKey = lastMetricsPayload.runtime_id || 'default';
  if (rtKey !== metricsRuntimeKey) {
   metricsRuntimeKey = rtKey;
   cpuHistory.length = 0;
   memHistory.length = 0;
   cpuScaleState.lo = null;
   cpuScaleState.hi = null;
   memScaleState.lo = null;
   memScaleState.hi = null;
  }
  if (Array.isArray(lastMetricsPayload.cpu_history) && lastMetricsPayload.cpu_history.length > 0) {
   cpuHistory.length = 0;
   cpuHistory.push(...lastMetricsPayload.cpu_history.slice(-METRIC_HISTORY_LEN).map(v => Number(v) || 0));
  } else {
   cpuHistory.push(Number(lastMetricsPayload.cpu_percent) || 0);
   if (cpuHistory.length > METRIC_HISTORY_LEN) cpuHistory.shift();
  }
  const usedBytes = Number(lastMetricsPayload.memory_used_bytes) || 0;
  const memSampleMiB = usedBytes > 0 ? usedBytes / 1048576 : (Number(lastMetricsPayload.memory_used_mib) || 0);
  if (Array.isArray(lastMetricsPayload.mem_history) && lastMetricsPayload.mem_history.length > 0) {
   memHistory.length = 0;
   memHistory.push(...lastMetricsPayload.mem_history.slice(-METRIC_HISTORY_LEN).map(v => Number(v) || 0));
  } else {
   memHistory.push(memSampleMiB);
   if (memHistory.length > METRIC_HISTORY_LEN) memHistory.shift();
  }
 } else {
  cpuHistory.length = 0;
  memHistory.length = 0;
  cpuScaleState.lo = null;
  cpuScaleState.hi = null;
  memScaleState.lo = null;
  memScaleState.hi = null;
 }
 drawRuntimeMetrics();
 window.updateComputerCount();
};
// Computers tab count: this Mac, the cloud computer while it is connected, and
// computers added over Tailscale (tailnet.js sets tailnetComputerCount).
window.updateComputerCount = () => {
 const computerCount = document.querySelector('#computer-count');
 if (computerCount) computerCount.textContent = String(1 + (lastMetricsPayload?.ready === true ? 1 : 0) + (window.tailnetComputerCount || 0));
};
window.resetServiceData = () => {
 window.resetNativeAccountViews();
 routeResults.clear();
 gatewayModels = [];
 gatewayCatalogState = 'pending';
 gatewayCatalogError = '';
 gatewayCatalogByID.clear();
 modelListRefreshedAt = 0;
 resetProviderManagement();
 window.resetLocalProviderImports?.();
 window.resetTailnetService?.();
 metricsRuntimeKey = '';
 window.renderRuntimeMetrics({ready:false});
 window.renderAgents([]);
 window.renderProviders();
};
window.restoreFennecServiceView = () => {
 if (typeof window.renderAgents === 'function') window.renderAgents(detectedAgents);
 if (typeof window.renderProviders === 'function') window.renderProviders();
 window.updateComputerCount();
 document.querySelector('#session-signin').hidden = authorized;
 document.querySelector('#runtime-panel').hidden = !authorized || (sessionListConnecting && visibleSessionCount === 0);
};
window.rerenderRuntimeMetrics = drawRuntimeMetrics;
drawRuntimeMetrics();

// Computers › This Mac: the Mac the panel runs on, below the cloud computer.
// Swift sends a sample (window.renderHostMetrics) every second while the tab is open.
let lastHostPayload = null;
const hostCpuHistory = [];
const hostMemHistory = [];
const hostCpuScale = { lo: null, hi: null };
const hostMemScale = { lo: null, hi: null };
const appleLogoSVG = '<svg viewBox="0 0 20 20" class="os-logo"><path d="M13.6 10.7c0-1.9 1.6-2.8 1.6-2.9-.9-1.3-2.2-1.5-2.7-1.5-1.2-.1-2.2.7-2.8.7-.6 0-1.5-.7-2.4-.6-1.3 0-2.4.7-3.1 1.9-1.3 2.3-.3 5.6.9 7.5.6.9 1.3 1.9 2.3 1.8.9 0 1.3-.6 2.4-.6s1.4.6 2.4.6c1 0 1.6-.9 2.2-1.8.7-1 1-2 1-2.1 0 0-1.8-.7-1.8-3ZM11.8 5c.5-.6.8-1.4.7-2.3-.7 0-1.6.5-2.1 1.1-.5.5-.9 1.4-.8 2.2.8.1 1.6-.4 2.2-1Z"/></svg>';
function formatBytesGiB(bytes) {
 return formatMemoryMiB((Number(bytes) || 0) / 1048576);
}
function drawHostMetrics() {
 const card = document.querySelector('#host-metrics-card');
 if (!card) return;
 const t = token => (typeof translate === 'function' ? translate(token) : token);
 const payload = lastHostPayload;
 const cpuIcon = '<svg viewBox="0 0 20 20"><rect x="5" y="5" width="10" height="10" rx="2"/><rect x="8" y="8" width="4" height="4" rx=".5"/><path d="M7 2v3m6-3v3M7 15v3m6-3v3M2 7h3m-3 6h3m10-6h3m-3 6h3"/></svg>';
 const memIcon = '<svg viewBox="0 0 20 20"><rect x="2" y="5" width="16" height="10" rx="2"/><path d="M5.5 8v4m3-4v4m3-4v4m3-4v4M6 15v2m4-2v2m4-2v2"/></svg>';
 const diskIcon = '<svg viewBox="0 0 20 20"><path d="m4 4-2 8v4a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-4l-2-8Z"/><path d="M2 12h16m-4 3h.01m-3 0h.01"/></svg>';
 const sparkCell = (id, label, icon) =>
  '<div class="runtime-metric-cell">' +
  '<div class="runtime-metric-top"><span class="runtime-metric-label"><span class="metric-mini-icon" aria-hidden="true">' + icon + '</span><span>' + label + '</span></span><strong class="runtime-metric-value" id="host-' + id + '-val"></strong></div>' +
  '<svg class="metric-sparkline" viewBox="0 0 112 24" preserveAspectRatio="none" aria-hidden="true"><path class="metric-spark-area" id="host-' + id + '-area" fill="url(#spark-host-grad)"/><path class="metric-spark-line" id="host-' + id + '-line"/></svg>' +
  '</div>';
 if (card.dataset.mode !== 'live') {
  card.dataset.mode = 'live';
  card.innerHTML =
   '<svg width="0" height="0" style="position:absolute" aria-hidden="true"><defs><linearGradient id="spark-host-grad" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="#f38d25" stop-opacity="0.28"/><stop offset="100%" stop-color="#f38d25" stop-opacity="0.0"/></linearGradient></defs></svg>' +
   '<div class="runtime-metrics-head">' +
   '<span class="runtime-metrics-title-wrap"><span class="billing-field-icon host-os-icon" aria-hidden="true">' + appleLogoSVG + '</span><span class="runtime-metrics-title" id="host-title"></span><span class="host-local-tag" id="host-local-tag"></span></span>' +
   '<span class="runtime-metrics-spec" id="host-spec"></span>' +
   '</div>' +
   '<div class="runtime-metrics-grid host-metrics-grid">' + sparkCell('cpu', 'CPU', cpuIcon) + sparkCell('mem', '<span id="host-mem-lbl"></span>', memIcon) + '</div>' +
   '<div class="runtime-disk-row">' +
   '<div class="runtime-metric-top"><span class="runtime-metric-label"><span class="metric-mini-icon" aria-hidden="true">' + diskIcon + '</span><span id="host-disk-lbl"></span></span><span class="runtime-metric-value" id="host-disk-val"></span></div>' +
   '<div class="runtime-disk-track" id="host-disk-meter" role="meter" aria-labelledby="host-disk-lbl" aria-valuemin="0" aria-valuemax="100"><div id="host-disk-fill"></div></div>' +
   '</div>';
 }
 const p = payload || {};
 const title = card.querySelector('#host-title');
 title.textContent = p.name || t('[[i18n:ui.this_mac]]');
 const os = [p.os_name || 'macOS', p.os_version].filter(Boolean).join(' ');
 const cores = Number(p.cpu_count) > 0 ? p.cpu_count + ' ' + t('[[i18n:ui.cpu_cores]]') : '';
 const ram = Number(p.memory_total_bytes) > 0 ? formatBytesGiB(p.memory_total_bytes) : '';
 // The badge stays as short as the cloud computer's; the chip and cores are in the tooltip.
 const spec = card.querySelector('#host-spec');
 spec.textContent = [os, ram].filter(Boolean).join(' · ');
 spec.title = title.title = [title.textContent, os, p.chip, cores, ram].filter(Boolean).join(' · ');
 // This Mac is the first worker computer in the Worker computers card (FEN-104).
 card.querySelector('#host-local-tag').textContent = t('[[i18n:ui.this_mac]]');
 card.querySelector('#host-mem-lbl').textContent = t('[[i18n:ui.memory]]');
 card.querySelector('#host-disk-lbl').textContent = t('[[i18n:ui.disk]]');
 const has = payload !== null;
 const cpu = Number(p.cpu_percent);
 card.querySelector('#host-cpu-val').textContent = has && Number.isFinite(cpu) ? cpu.toFixed(1) + '%' : '—';
 const memUsed = Number(p.memory_used_bytes) || 0;
 const memTotal = Number(p.memory_total_bytes) || 0;
 card.querySelector('#host-mem-val').textContent = has && memUsed > 0 ? formatBytesGiB(memUsed) : '—';
 const cpuPaths = sparklinePaths(hostCpuHistory, { fullMax: 100, minSpan: 0.25, scaleState: hostCpuScale });
 card.querySelector('#host-cpu-area').setAttribute('d', cpuPaths.area);
 card.querySelector('#host-cpu-line').setAttribute('d', cpuPaths.line);
 const memPaths = sparklinePaths(hostMemHistory, { fullMax: Math.max(1, memTotal / 1048576), minSpan: 0.05, scaleState: hostMemScale });
 card.querySelector('#host-mem-area').setAttribute('d', memPaths.area);
 card.querySelector('#host-mem-line').setAttribute('d', memPaths.line);
 const disk = diskUsage(p);
 card.querySelector('#host-disk-val').textContent = disk ? disk.text : '—';
 const meter = card.querySelector('#host-disk-meter');
 meter.style.visibility = disk ? 'visible' : 'hidden';
 if (disk) { meter.setAttribute('aria-valuenow', disk.percent.toFixed(1)); meter.setAttribute('aria-valuetext', disk.text); }
 else { meter.removeAttribute('aria-valuenow'); meter.removeAttribute('aria-valuetext'); }
 card.querySelector('#host-disk-fill').style.width = (disk ? disk.percent : 0) + '%';
}
window.renderHostMetrics = payload => {
 if (!payload || typeof payload !== 'object') return;
 lastHostPayload = payload;
 if (typeof payload.cpu_percent === 'number') {
  hostCpuHistory.push(payload.cpu_percent);
  if (hostCpuHistory.length > METRIC_HISTORY_LEN) hostCpuHistory.shift();
 }
 if (Number(payload.memory_used_bytes) > 0) {
  hostMemHistory.push(payload.memory_used_bytes / 1048576);
  if (hostMemHistory.length > METRIC_HISTORY_LEN) hostMemHistory.shift();
 }
 drawHostMetrics();
};
window.rerenderHostMetrics = drawHostMetrics;
drawHostMetrics();

window.renderRouteResults = results => {
  const previous=routeResults;
  routeResults = new Map(results.map(result => [result.agent, result]));
  for(const result of results){const key=result.agent+':cloud';if(nativeAccountStates.get(key)?.status==='unavailable'||previous.get(result.agent)?.status!==result.status){nativeAccountStates.delete(key);if(nativeModelRequests.get(result.agent)==='failed')nativeModelRequests.delete(result.agent);}}
  // Preparation records which providers the cloud agents use: ask again.
  window.renderAgents(detectedAgents);
};

window.renderNativeAccount = state => {if(!state?.agent||!state?.location)return;const key=state.agent+':'+state.location;nativeAccountPending.delete(key);nativeAccountStates.set(key,state);window.renderAgents(detectedAgents);};
window.resetNativeAccountViews = () => {modelSaving=false;agentEffortEditing=false;nativeAccountStates.clear();nativeAccountPending.clear();nativeModelStates.clear();nativeModelRequests.clear();};
window.renderLocalModel = state => {if(!state?.agent)return;localGatewayPending.delete(state.agent);localGatewayModels.set(state.agent,{...localGatewayModels.get(state.agent),...state});window.renderAgents(detectedAgents);};
window.renderNativeModelFailure = agent => {nativeModelRequests.set(agent,'failed');window.renderAgents(detectedAgents);};
window.renderNativeModels = state => { if(!state || (!window.isFenbaseServiceActive?.() && magpieEnabled && !magpieOffAgents.has(state.agent) && state.agent!=='cursor') || !Array.isArray(state.models))return;nativeModelStates.set(state.agent,state);window.renderAgents(detectedAgents); };
window.renderModelCatalog = (models, catalog) => {
  if (JSON.stringify(gatewayModels) !== JSON.stringify(models) && currentMenu?.trigger?.classList.contains('agent-model-trigger')) closeMenu();
  const arrived = Array.isArray(models) && models.some(m => !gatewayModels.includes(m));
  gatewayModels = Array.isArray(models) ? models : [];
  // "The cloud computer offers no model from this sign-in yet" is stale as
  // soon as new models arrive (FEN-1264).
  if (arrived) for (const [id, toggle] of agentToggles) if (toggle.error && toggle.code === 'model_unavailable') agentToggles.delete(id);
  gatewayCatalogState = 'ready'; gatewayCatalogError = '';
  if (Array.isArray(catalog)) {
    gatewayCatalogByID = new Map(catalog.filter(m => m?.id && gatewayModels.includes(m.id)).map(m => [m.id, m]));
  }
  window.renderAgents(detectedAgents);
};

// The cloud computer could not list its models. A list already shown stays.
window.renderModelCatalogError = error => {
  if (gatewayModels.length) return;
  gatewayCatalogState = 'error'; gatewayCatalogError = typeof error === 'string' ? error : '';
  window.renderAgents(detectedAgents);
};

window.renderModelSaveFailed = agent => { modelSaveFailed=typeof agent==='string'?agent:''; };
window.renderModelSaving = busy => {
  if(busy)modelSaveFailed='';
  modelSaving=busy;
  document.querySelectorAll('.agent-model-trigger,.agent-effort input').forEach(control=>{control.disabled=busy;});
  if(!busy)window.renderAgents(detectedAgents);
};

window.renderGatewayState = value => {
 const notice=document.querySelector('#gateway-notice');
 if(!notice)return;
 const status=value?.status;
 notice.style.visibility=(status==='recovering'||status==='failed')?'visible':'hidden';
 notice.querySelector('span').textContent=status==='failed'?"[[i18n:ui.model_connection_failed]]":"[[i18n:ui.model_connection_recovering]]";
 const retry=notice.querySelector('button');retry.hidden=status!=='failed';
 retry.onclick=()=>send('retry-runtime');
};
let sessionRenderGeneration=0;
let sessionListLoaded=false;
window.resetSessionList=()=>{
 sessionRenderGeneration++;
 sessionListLoaded=false;
 lastSessionTerminals=[];
 confirmedStoppedSessions.clear();
 visibleSessionCount=0;
 document.querySelector('#session-count').textContent='0';
 document.querySelector('#runtime-list').replaceChildren();
};
window.renderSessionListLoading=loading=>{
 const list=document.querySelector('#runtime-list');
 list.setAttribute('aria-busy',String(!!loading&&!sessionListLoaded));
 if(!loading||sessionListLoaded)return;
 if(list.querySelector('.session-list-skeleton'))return;
 const placeholder=document.createElement('div');placeholder.className='session-list-skeleton';placeholder.setAttribute('aria-hidden','true');
 for(let i=0;i<3;i++){
  const row=document.createElement('div');row.className='session-loading-row';
  const icon=document.createElement('span');icon.className='setting-skeleton session-loading-icon';
  const title=document.createElement('span');title.className='setting-skeleton session-loading-title';
  row.append(icon,title);placeholder.append(row);
 }
 list.replaceChildren(placeholder);
 document.querySelector('#runtime-message').hidden=true;
};
window.renderSessionSnapshot=terminals=>{
 const generation=++sessionRenderGeneration;
 requestAnimationFrame(()=>{
  if(generation!==sessionRenderGeneration||(!authorized&&!window.isFenbaseServiceActive?.()))return;
  sessionListLoaded=true;
  window.renderHerdrSessions(terminals);
  window.renderSessionListLoading(false);
 });
};
let lastSessionTerminals=[];
const confirmedStoppedSessions=new Set();
window.renderSessionStopped = sessionID => {
 confirmedStoppedSessions.add(sessionID);
 window.renderHerdrSessions(lastSessionTerminals);
};
window.renderHerdrSessions = terminals => {
 sessionListLoaded=true;
 lastSessionTerminals=terminals.filter(terminal=>!confirmedStoppedSessions.has(terminal.labels?.['fennec.session']));
 terminals=lastSessionTerminals;
 const labels={working:"[[i18n:ui.working]]",blocked:"[[i18n:ui.needs_input]]",idle:"[[i18n:ui.idle]]",error:"[[i18n:ui.errored]]"};
 const readableName=(value,sessionID,agent)=>{
  if(typeof value!=='string')return '';
  let title=value.trim();
  // Codex includes an animated terminal spinner before its OSC title.
  if(agent==='codex')title=title.replace(/^[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏](?:\s+|$)/u,'').trim();
  // Pi puts "π - " before its title; the row's icon already says it is Pi.
  if(agent==='pi')title=title.replace(/^π(?:\s*[-–—:·|]\s*|\s+|$)/u,'').trim();
  if(typeof sessionID==='string' && sessionID){
   const esc=sessionID.replace(/[.*+?^${}()|[\]\\]/g,'\\$&');
   title=title.replace(new RegExp('\\s*[|·]\\s*'+esc+'\\s*$','i'),'').trim();
   // Before its first message a Pi session has only its name ("petal-attic"),
   // which still tells sessions apart better than "Untitled".
   if(title.toLowerCase()===sessionID.toLowerCase())return agent==='pi'?sessionID:'';
  }
  title=title.replace(/\s*[|·]\s*(?:[a-f0-9]{24,64}|[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}|[a-f0-9][a-f0-9-]{7,63}(?:\.{3}|…))\s*$/i,'').trim();
  return /^(?:[a-f0-9]{24,64}|[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}|[a-f0-9][a-f0-9-]{7,63}(?:\.{3}|…))$/i.test(title)?'':title;
 };
 // FEN-773: a run nobody is at (fennec.background) is not a session.
 const rows=terminals.filter(terminal=>terminal.state==='live' && !terminal.labels?.['fennec.background']).map(terminal=>{
   const raw=typeof terminal.status==='string'?terminal.status:terminal.status?.state;
   const group=Object.hasOwn(labels,raw)?raw:'idle';
   const displayStatus=labels[group];
   const sessionID=terminal.labels?.['fennec.session'];
   const agent=terminal.labels?.['fennec.agent'] || terminal.agent;
   const name=readableName(terminal.title,sessionID,agent)||readableName(terminal.name,sessionID,agent);
   const created=Number(terminal.created_ms)||0;
   return {agent,name:name||"[[i18n:ui.untitled_session]]",untitled:!name,group,status:raw||'',displayStatus,created,address:terminal.address,parent:typeof terminal.parent==='string'?terminal.parent:null,sessionID,canStop:terminal.state==='live' && /^(?:[a-z]{3,12}-[a-z]{3,12}|[a-f0-9]{32})$/.test(sessionID||'')};
 });
 window.renderRuntimes(rows,'');
};

window.renderLaunchStatus = (agent,message) => {
 for(const status of document.querySelectorAll('[data-launch-agent]')){
  if(status.dataset.launchAgent===agent)status.textContent=message;
 }
};

window.renderSessionRefreshError = () => {
 if (window.fennecPreparationVisible) return;
 const note=document.querySelector('#runtime-message');
 note.replaceChildren();
 note.hidden=false;
 note.className='runtime-note';
 note.textContent="[[i18n:ui.session_status_unavailable_refresh_to_retry]]";
 // Existing rows remain visible; absence of a response is not an empty list.
};

function showFeedbackToast(message){
 const localize=text=>typeof translate==='function'?translate(text):text;
 let toast=document.querySelector('#session-toast');
 if(!toast){
  toast=document.createElement('div');toast.id='session-toast';
  toast.setAttribute('role','status');toast.setAttribute('aria-live','polite');toast.setAttribute('aria-atomic','true');
  document.body.append(toast);
 }
 clearTimeout(toast.hideTimer);
 toast.textContent=localize(message);
 toast.hidden=false;
 toast.hideTimer=setTimeout(()=>{toast.hidden=true;},2200);
}
window.renderAttachCopyResult = (sessionID,success) => {
  const feedback = {text:success?'Copied':'Failed',until:Date.now()+1800};
  sessionCopyFeedback.set(sessionID,feedback);
  const update = () => document.querySelectorAll('.session-copy').forEach(button => {
    if(button.dataset.sessionId===sessionID) updateSessionCopyButton(button);
  });
  update();
  setTimeout(() => {
    if(sessionCopyFeedback.get(sessionID)!==feedback) return;
    sessionCopyFeedback.delete(sessionID);
    update();
  },1800);
};

window.renderSessionActionError = () => {
 const note=document.querySelector('#runtime-message');note.hidden=false;note.textContent="[[i18n:ui.session_action_unconfirmed_refresh_and_retry]]";
 document.querySelectorAll('.session-stop').forEach(button=>{
  if(button.dataset.canStop==='true')button.disabled=false;
 });
};

window.renderSessionDetail = result => {
 if(!result){sessionDetailOpen=true;tab('session-detail');}
 else if(!sessionDetailOpen)return;
 const output=document.querySelector('#session-output');
 const terminalElement=document.querySelector('#session-terminal');
 if(terminalElement){
  const live=!!result && !result.error && result.terminal?.state==='live';
  terminalElement.hidden=!live;output.hidden=live;
  if(live && activeSession){
   document.querySelector('#session-detail-status').textContent='';
   window.openSessionTerminal(terminalElement,activeSession);
   document.querySelector('#session-input-form').hidden=true;
   return;
  }
  window.closeSessionTerminal?.();
 }
 const form=document.querySelector('#session-input-form');
 form.hidden=!result || !!result.error || result.terminal?.state!=='live';
 const note=document.querySelector('#session-detail-status');
 if(!result){output.textContent='';note.textContent="[[i18n:ui.loading]]";return;}
 if(result.error){output.textContent='';note.textContent="[[i18n:ui.could_not_read_session_retry]]";return;}
 output.textContent=result.screen?.text || '';
 note.textContent=result.screen?.complete===false?"[[i18n:ui.current_screen_only_history_is_incomplete]]":'';
};
document.querySelector('#session-back').onclick=()=>tab('sessions');

document.querySelector('#session-input-form').onsubmit = event => {
 event.preventDefault();
 const input=document.querySelector('#session-input');
 if(!activeSession||sessionSending||!input.value.trim())return;
 sessionSending=true;document.querySelector('#session-send').disabled=true;
 document.querySelector('#session-send-status').textContent="[[i18n:ui.submitting]]";
 send('send-session:'+JSON.stringify({...activeSession,text:input.value}));
};
window.renderSessionSent = (sessionID,success) => {
 sessionSending=false;document.querySelector('#session-send').disabled=false;
 if(!sessionDetailOpen||activeSession?.session_id!==sessionID)return;
 document.querySelector('#session-send-status').textContent=success?"[[i18n:ui.submitted]]":"[[i18n:ui.submission_unconfirmed_inspect_session_before_retrying]]";
 if(success)document.querySelector('#session-input').value='';
};

// Moving Codex Desktop restarts ChatGPT.app, which interrupts its running
// conversations, so every switch asks first.
function confirmCodexDesktopRestart(toCloud, proceed) {
  confirmChatGPT({title: "[[i18n:ui.codex_desktop_restart_title]]", body: toCloud ? "[[i18n:ui.codex_desktop_restart_to_cloud]]" : "[[i18n:ui.codex_desktop_restart_to_local]]", action: "[[i18n:ui.restart_chatgpt]]"}, proceed);
}

// Closing a modal dialog returns focus to its opener, which WebKit paints as
// keyboard focus. Keep that ring only when the keyboard opened the dialog.
let chatgptDialogPointer = false;
document.addEventListener('pointerdown', () => { chatgptDialogPointer = true; }, true);
document.addEventListener('keydown', () => { chatgptDialogPointer = false; }, true);

function agentCommandLabel(id) {
  if (id === 'cursor') return 'cursor-agent';
  if (id === 'codex-desktop') return 'ChatGPT';
  return id;
}

// FEN-1264: turning an agent on or off waits for the cloud (import, model
// setup, stopping sessions, removing credentials). The row shows it is busy
// from Confirm until the real result arrives and ignores clicks meanwhile;
// state polls never clear it. A failure leaves the reason and the switch
// usable again for a retry.
const agentToggles = new Map();
function startAgentToggle(agent, action) {
  agentToggles.set(agent.id, {action});
  if (typeof window.renderAgents === 'function') window.renderAgents(detectedAgents);
}
window.renderAgentToggleResult = result => {
  const id = result?.agent;
  if (!id) return;
  const key = id;
  const action = agentToggles.get(key)?.action || result.action;
  if (result.ok) {
    agentToggles.delete(key);
    if (modelSaveFailed === (key === 'codex-desktop' ? 'codex' : key)) modelSaveFailed = '';
  }
  else {
    const reasons = {credentials_required: "[[i18n:ui.agent_toggle_sign_in_first]]", provider_import_unsupported: "[[i18n:ui.agent_toggle_import_unsupported]]", not_ready: "[[i18n:ui.agent_toggle_not_ready]]", provider_remove_failed: "[[i18n:ui.agent_toggle_remove_failed]]", model_unavailable: "[[i18n:ui.agent_toggle_models_pending]]"};
    agentToggles.set(key, {error: reasons[result.code] || result.error || "[[i18n:ui.agent_toggle_failed]]", failed: action, code: result.code});
  }
  pendingAgentRender = false;
  if (typeof window.renderAgents === 'function') window.renderAgents(detectedAgents);
};

window.toggleAgentRunInCloud = (agent, options = {}) => {
  if (!agent) return;
  if (agentToggles.get(agent.id)?.action) return;
  closeMenu();
  const enabled = takeoverAgents.has(agent.id);
  const telemetryAgent = window.telemetryAgentId(agent.id);
  if (!enabled || options.confirm || routeResults.get(agent.id)?.status === 'consent_required') {
    confirmEnableAgent(agent, () => {
      window.emitTelemetryEvent('agent_cloud_toggle', {agent: telemetryAgent, action: 'enable', result: 'confirm'});
      startAgentToggle(agent, 'enable');
      send('enable-agent:' + agent.id);
    }, () => {
      window.emitTelemetryEvent('agent_cloud_toggle', {agent: telemetryAgent, action: 'enable', result: 'cancel'});
    });
    return;
  }
  confirmDisableAgent(
    agent,
    () => {
      window.emitTelemetryEvent('agent_cloud_toggle', {agent: telemetryAgent, action: 'disable', result: 'confirm'});
      startAgentToggle(agent, 'disable');
      send('disable-agent:' + agent.id);
    },
    () => {
      window.emitTelemetryEvent('agent_cloud_toggle', {agent: telemetryAgent, action: 'disable', result: 'cancel'});
    }
  );
};

function confirmEnableAgent(agent, proceed, onCancel) {
  const tr = text => (typeof translate === 'function' ? translate(text) : text);
  const name = agent.name.split(' / ')[0];
  const cmd = agentCommandLabel(agent.id);
  confirmChatGPT({
    title: tr("[[i18n:ui.enable_agent_title]]").replace('{agent}', name),
    body: '',
    items: [
      tr("[[i18n:ui.enable_agent_effect_sync]]").replace('{agent}', name),
      tr("[[i18n:ui.enable_agent_effect_sessions]]").replace('{command}', cmd).replace('{agent}', name),
    ],
    action: tr("[[i18n:ui.enable_agent_confirm]]"),
    danger: false,
    onCancel,
  }, proceed);
}

function confirmDisableAgent(agent, proceed, onCancel) {
  const tr = text => (typeof translate === 'function' ? translate(text) : text);
  const name = agent.name.split(' / ')[0];
  // Disabling always removes the agent's provider credentials from the cloud computer.
  confirmChatGPT({
    title: tr("[[i18n:ui.disable_agent_title]]").replace('{agent}', name),
    body: tr("[[i18n:ui.disable_agent_body]]").replace('{agent}', name),
    action: tr("[[i18n:ui.disable_agent_confirm]]"),
    danger: true,
    onCancel,
  }, proceed);
}

function confirmChatGPT(copy, proceed) {
  let dialog = document.querySelector('#codex-desktop-dialog');
  const opener = document.activeElement;
  const pointer = chatgptDialogPointer;
  if (!dialog) {
    dialog = document.createElement('dialog');
    dialog.id = 'codex-desktop-dialog';
    dialog.className = 'confirmation-dialog';
    dialog.setAttribute('aria-labelledby', 'codex-desktop-dialog-title');
    dialog.setAttribute('aria-describedby', 'codex-desktop-dialog-description');
    dialog.tabIndex = -1;
    dialog.setAttribute('autofocus', '');
    dialog.innerHTML = '<div class="confirmation-dialog-head"><strong id="codex-desktop-dialog-title"></strong></div><p id="codex-desktop-dialog-description" class="confirmation-dialog-hint"></p><ol class="confirmation-dialog-list" hidden></ol><div class="confirmation-dialog-actions"><button type="button" class="confirmation-dialog-cancel">[[i18n:ui.cloud_cancel]]</button><button type="button" class="confirmation-dialog-confirm"></button></div>';
    document.body.append(dialog);
  }
  let confirmed = false;
  dialog.querySelector('.confirmation-dialog-cancel').onclick = () => dialog.close();
  dialog.onclose = () => {
    if (!confirmed && typeof copy.onCancel === 'function') copy.onCancel();
    if (pointer && opener && opener !== document.body) requestAnimationFrame(() => { if (document.activeElement === opener) opener.blur(); });
  };
  dialog.querySelector('#codex-desktop-dialog-title').textContent = copy.title;
  const hint = dialog.querySelector('.confirmation-dialog-hint');
  hint.textContent = copy.body || '';
  hint.hidden = !copy.body;
  const list = dialog.querySelector('.confirmation-dialog-list');
  list.replaceChildren();
  if (Array.isArray(copy.items) && copy.items.length) {
    for (const item of copy.items) {
      const li = document.createElement('li');
      li.textContent = item;
      list.append(li);
    }
    list.hidden = false;
  } else {
    list.hidden = true;
  }
  const confirm = dialog.querySelector('.confirmation-dialog-confirm');
  confirm.textContent = copy.action;
  confirm.classList.toggle('is-danger', !!copy.danger);
  confirm.onclick = () => { confirmed = true; dialog.close(); proceed(); };
  if (!dialog.open) dialog.showModal();
  dialog.focus();
}

window.renderTakeover = value => {
  takeoverSelectionKnown=value.selectionKnown===true;
 takeoverAgents=new Set(value.agents||[]);activeTakeoverAgents=new Set(value.activeAgents||[]);takeoverChanging=!!value.changing;
 window.renderAgents(detectedAgents);
};

window.renderEntryCoverage = value => {
 entryCoverage.set(value.agent,value.coverage);
 window.renderAgents(detectedAgents);
};

let foxMotionFrame = null;
let foxMotionPending = false;
let foxReadyFrame = null;
window.requestFoxMotion = () => {
 foxMotionPending=true;
 cancelAnimationFrame(foxReadyFrame);
 if(document.hidden) return;
 foxReadyFrame=requestAnimationFrame(()=>{
  foxReadyFrame=requestAnimationFrame(()=>{
   if(document.hidden || !foxMotionPending) return;
   foxMotionPending=false;
   send('fox-motion-ready');
  });
 });
};
document.addEventListener('visibilitychange',()=>{
 if(!document.hidden && foxMotionPending) window.requestFoxMotion();
});
window.animateFox = motion => {
 const fox=document.querySelector('.brand .fennec-mark');
 if(!fox || !motion) return;
 cancelAnimationFrame(foxMotionFrame);
 const draw=(left,right,eye,body)=>{
  fox.style.transform=body?`rotate(${body}deg)`:'';
  const lx=left*4.27,ly=left*4.98,rx=right*4.27,ry=right*4.98;
  fox.querySelector('path:first-of-type')?.setAttribute('d',`M5 39L${5+lx} ${9+ly}C${5+lx} ${6+ly} ${7+lx} ${5+ly} ${9+lx} ${7+ly}L32 22L${55-rx} ${7+ry}C${57-rx} ${5+ry} ${59-rx} ${6+ry} ${59-rx} ${9+ry}L59 39L34 57c-1.2.9-2.8.9-4 0Z`);
  fox.querySelector('.fox-ear-left')?.setAttribute('d',`M${8+lx} ${6+ly} 32 22 20 31Z`);
  fox.querySelector('.fox-ear-right')?.setAttribute('d',`M${56-rx} ${6+ry} 32 22 44 31Z`);
  fox.querySelectorAll('.fox-eye').forEach(node=>node.style.transform=`scaleY(${eye})`);
 };
 const tick=()=>{
  const progress=(Date.now()-motion.started)/motion.duration;
  if(progress>=1 || document.hidden || matchMedia('(prefers-reduced-motion: reduce)').matches){draw(0,0,1,0);foxMotionFrame=null;return;}
  const index=Math.max(1,motion.frames.findIndex(frame=>frame[0]>=progress));
  const a=motion.frames[index-1],b=motion.frames[index];
  const t=Math.max(0,Math.min(1,(progress-a[0])/(b[0]-a[0])));
  let low=0,high=1;
  for(let i=0;i<16;i++){const u=(low+high)/2,v=1-u,x=.9*v*v*u+.9*v*u*u+u*u*u;if(x<t)low=u;else high=u;}
  const u=(low+high)/2,ease=t===0?0:t===1?1:3*(1-u)*u*u+u*u*u;
  draw(...[1,2,3,4].map(i=>a[i]+(b[i]-a[i])*ease));
  foxMotionFrame=requestAnimationFrame(tick);
 };
 tick();
};


document.querySelector('#export-logs').onclick=()=>{
 const button=document.querySelector('#export-logs');
 if(button.getAttribute('aria-busy')==='true')return;
 button.disabled=true;button.setAttribute('aria-busy','true');
 document.querySelector('#export-logs-status').textContent="[[i18n:ui.export_logs_collecting]]";
 send('export-logs');
};
// Swift reports saved, cancelled or failed once the save panel closes.
window.renderLogExportResult=outcome=>{
 const button=document.querySelector('#export-logs');
 button.disabled=false;button.setAttribute('aria-busy','false');
 document.querySelector('#export-logs-status').textContent=outcome==='saved'?"[[i18n:ui.export_logs_saved]]":outcome==='failed'?"[[i18n:ui.export_logs_retry]]":'';
};
const reportIssueURL='https://discord.com/channels/1511895462859509860/1576052196133310464';
document.querySelector('#report-issue').onclick=()=>send('update-open-url:'+JSON.stringify({url:reportIssueURL}));
