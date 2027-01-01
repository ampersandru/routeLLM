import { api, setCSRF, getCSRF } from './api.ts';
import { sparklineSVG, slotHexGridSVG } from './charts.ts';

type Tab = 'overview' | 'system' | 'requests' | 'stats' | 'apps' | 'endpoints' | 'aliases' | 'simulator' | 'settings' | 'audit';

const LOGO_SVG = `<svg class="brand-logo" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32" aria-hidden="true">
  <rect width="32" height="32" rx="8" fill="#0b0d10" stroke="var(--border)" stroke-width="1"/>
  <path d="M7 22h5l4-12h5l4 12" fill="none" stroke="#f07c36" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round"/>
  <circle cx="7" cy="22" r="3" fill="#f07c36"/>
  <circle cx="16" cy="10" r="3" fill="#34d399"/>
  <circle cx="25" cy="22" r="3" fill="#f07c36"/>
</svg>`;

const MONTH_LABELS = ['J', 'F', 'M', 'A', 'M', 'J', 'J', 'A', 'S', 'O', 'N', 'D'];

export class RouteLLMApp {
  private root: HTMLElement;
  private tab: Tab = 'overview';
  private user: { username: string; role: string } | null = null;
  private needsBootstrap = false;
  private message = '';
  private messageErr = false;
  private refreshTimer: number | null = null;
  private lastCreatedKey = '';
  private statsRange = localStorage.getItem('routellm_stats_range') || '24h';
  private sysRange = localStorage.getItem('routellm_sys_range') || '24h';
  private reqRange = localStorage.getItem('routellm_req_range') || '24h';
  private appSearch = '';
  private recentLimit = Number(localStorage.getItem('routellm_recent_limit')) || 20;
  private refreshSec = Number(localStorage.getItem('routellm_refresh_sec')) || 5;
  private showRevoked = false;
  private selectedReq: any = null;
  private renderedReqById: Map<string, any> = new Map();
  private lastLatestReqID = '';
  private backupFilter: 'all' | 'auto' | 'manual' | 'ai' | 'config-edit' = 'all';
  private ovLatestHiddenGroups: Record<string, boolean> = (() => { try { return JSON.parse(localStorage.getItem('routellm_ov_latest_hide_grp') || '{}'); } catch { return {}; } })();
  private ovRecentHiddenGroups: Record<string, boolean> = (() => { try { return JSON.parse(localStorage.getItem('routellm_ov_recent_hide_grp') || '{}'); } catch { return {}; } })();
  private showLatestGrpMenu = false;
  private showRecentGrpMenu = false;
  private selfMemMiB = 0;
  private selfCPUPct = 0;
  private aiOpen = false;
  private aiBusy = false;
  private aiSize: 'small' | 'large' | 'max' = (localStorage.getItem('routellm_ai_size') as 'small' | 'large' | 'max') || 'small';
  private aiModel = localStorage.getItem('routellm_ai_model') || '';
  private aiMessages: Array<{ role: 'user' | 'assistant'; content: string; tools?: string[]; backup?: string; steps?: Array<{ label: string; ok: boolean }> }> = [];
  private aiLiveSteps: Array<{ label: string; status: 'run' | 'ok' | 'err' }> = [];
  private aiAbort: AbortController | null = null;
  private selectedAliases: Set<string> = new Set();
  private detectedModels: Array<{ id: string; context_window?: number; max_output_tokens?: number }> = [];
  private reqLimit = Number(localStorage.getItem('routellm_req_limit')) || 50;
  private reqPage = 0;
  private reqSearch = '';
  private statsFrom = '';
  private statsTo = '';
  private sysFrom = '';
  private sysTo = '';
  private reqFrom = '';
  private reqTo = '';
  private editingApp: any = null;
  private editingRule: any = null;
  private editingGroup: any = null;
  private editingNotif: any = null;
  private editingHelper: any = null;
  private openSettingsSec: string | null = null;
  private rulePicker: 'trigger' | 'condition' | 'action' | null = null;
  private simDraft: any = null;
  private hiddenCols: Record<string, boolean> = JSON.parse(localStorage.getItem('routellm_hidden_cols') || '{}');
  private showColPicker = false;
  private showPowerSettings = false;
  private layoutEdit = false;
  private appVersion = '1.16.3';
  private customSections: Array<{ id: string; name: string; widgets: string[] }> = JSON.parse(localStorage.getItem('routellm_custom_sections') || '[]');
  private tabOrder: string[] = JSON.parse(localStorage.getItem('routellm_tab_order') || '[]');
  private cardLayouts: Record<string, { order: string[]; spans: Record<string, number>; hidden: string[]; min: string[] }> = (() => {
    try {
      const raw = JSON.parse(localStorage.getItem('routellm_card_layouts_v4') || '{}');
      return raw && typeof raw === 'object' ? raw : {};
    } catch { return {}; }
  })();
  private layoutBackup = '';
  private showWidgetPicker: string | null = null; // custom section id
  private dragKey: string | null = null;
  private touDraft: any[] | null = null;
  private origEditID = '';
  private simResult: any = null;
  private discoverResult: any = null;
  private configDraft = '';
  private configVersion = 0;
  private oidcEnabled = false;
  private editingEndpoint: any = null;
  private editingModel: any = null;
  private editingAlias: any = null;
  private editingVirtual: any = null;
  private cachedSnap: any = null;
  private revealedKeys: Record<string, string> = {};

  constructor(root: HTMLElement) {
    this.root = root;
    const savedTheme = localStorage.getItem('routellm_theme') || 'dark';
    this.applyTheme(savedTheme);
  }

  private applyTheme(mode: string) {
    localStorage.setItem('routellm_theme', mode);
    const actual = mode === 'system'
      ? (window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark')
      : mode;
    document.documentElement.setAttribute('data-theme', actual);
  }

  private notify(msg: string, isErr = false) {
    this.message = msg;
    this.messageErr = isErr;
  }

  private parseHashTab(): Tab | null {
    const raw = (window.location.hash || '').replace(/^#\/?/, '').trim();
    if (!raw) return null;
    if (raw === 'statistics') return 'stats';
    if (raw === 'rules' || raw === 'rule-engine') return 'simulator';
    if (raw === 'models') return 'aliases';
    const valid = new Set(['overview', 'system', 'requests', 'stats', 'apps', 'endpoints', 'aliases', 'simulator', 'settings', 'audit']);
    if (valid.has(raw) || raw.startsWith('cs:')) return raw as Tab;
    return null;
  }

  async start() {
    const ht = this.parseHashTab();
    if (ht) this.tab = ht;
    window.addEventListener('hashchange', () => {
      const next = this.parseHashTab();
      if (next && next !== this.tab) {
        this.tab = next;
        this.message = '';
        void this.render();
      }
    });
    try {
      const live = await fetch('/health/live').then((r) => r.ok ? r.json() : null).catch(() => null);
      if (live && live.version) this.appVersion = String(live.version);
      const st = await api('/api/v1/auth/status');
      this.needsBootstrap = !!st.needs_bootstrap;
      this.oidcEnabled = !!st.oidc_enabled;
      if (st.logged_in && st.user) {
        this.user = { username: st.user.username, role: st.user.role };
        setCSRF(st.user.csrf_token);
        await this.render();
        this.startAutoRefresh();
        return;
      }
    } catch {
      // show login
    }
    this.renderLogin();
  }

  private startAutoRefresh() {
    if (this.refreshTimer) window.clearInterval(this.refreshTimer);
    const ms = Math.max(1, Math.min(300, this.refreshSec || 5)) * 1000;
    const pollSelf = async () => {
      try {
        const ps = await api('/api/v1/self/stats');
        if (ps && typeof ps.mem_mib === 'number') {
          this.selfMemMiB = ps.mem_mib;
          this.selfCPUPct = Number(ps.cpu_pct || 0);
          const el = this.root.querySelector('#sb-self-stats');
          if (el) el.textContent = ` · MEM ${this.selfMemMiB.toFixed(1)} MiB · CPU ${this.selfCPUPct.toFixed(1)}%`;
        }
      } catch {}
    };
    void pollSelf();
    this.refreshTimer = window.setInterval(() => {
      if (!this.user) return;
      void pollSelf();
      // Avoid clobbering form inputs while the user is typing on System/Settings.
      const tag = document.activeElement?.tagName;
      if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return;
      if (this.selectedReq || this.aiOpen || this.aiBusy || this.layoutEdit) return;
      if (this.tab === 'overview' || this.tab === 'system') void this.render();
    }, ms);
  }

  private renderLogin() {
    const title = this.needsBootstrap ? 'Initial Admin Setup' : 'Sign in to routeLLM';
    const btn = this.needsBootstrap ? 'Create Admin Account' : 'Sign In';
    this.root.innerHTML = `
      <div class="login-wrap">
        <div class="card login-card">
          <div class="brand mb">${LOGO_SVG}<span>routeLLM</span></div>
          <h3 style="margin:0 0 12px 0;">${title}</h3>
          ${this.message ? `<div class="toast ${this.messageErr ? 'err' : ''}">${esc(this.message)}</div>` : ''}
          <form id="login-form">
            <div class="field"><label>Username</label><input id="u" required autocomplete="username" value="${this.needsBootstrap ? 'admin' : ''}" /></div>
            <div class="field"><label>Password ${this.needsBootstrap ? '(min 8 chars)' : ''}</label><input id="p" type="password" required autocomplete="current-password" /></div>
            <button class="btn primary" style="width:100%" type="submit">${btn}</button>
          </form>
          ${this.oidcEnabled && !this.needsBootstrap ? `<div class="mt"><a class="btn" style="display:block;text-align:center;" href="/api/v1/auth/oidc/login">Sign in with OIDC / Authelia</a></div>` : ''}
          <p class="muted" style="font-size:11px;margin-top:12px;">
            API traffic uses Bearer app keys on <code>/v1/*</code> independently of dashboard login.
          </p>
        </div>
      </div>`;
    this.root.querySelector('#login-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const username = (this.root.querySelector('#u') as HTMLInputElement).value.trim();
      const password = (this.root.querySelector('#p') as HTMLInputElement).value;
      try {
        const endpoint = this.needsBootstrap ? '/api/v1/auth/bootstrap' : '/api/v1/auth/login';
        const res = await api(endpoint, { method: 'POST', body: JSON.stringify({ username, password }) });
        this.user = { username: res.username, role: res.role };
        setCSRF(res.csrf_token);
        this.needsBootstrap = false;
        this.message = '';
        await this.render();
        this.startAutoRefresh();
      } catch (err: any) {
        this.notify(err.message || 'Login failed', true);
        this.renderLogin();
      }
    });
  }

  private async render() {
    const defaultTabs: Array<[string, string]> = [
      ['overview', 'Overview'],
      ['system', 'System'],
      ['requests', 'Requests'],
      ['stats', 'Statistics'],
      ['apps', 'Apps & Keys'],
      ['endpoints', 'Endpoints & Groups'],
      ['aliases', 'Models'],
      ['simulator', 'Rule Engine'],
      ['settings', 'Settings'],
      ['audit', 'Audit'],
      ...this.customSections.map((cs): [string, string] => ['cs:' + cs.id, cs.name]),
    ];
    const tabMap = new Map(defaultTabs);
    const orderedIds = [
      ...this.tabOrder.filter((id) => tabMap.has(id)),
      ...defaultTabs.map(([id]) => id).filter((id) => !this.tabOrder.includes(id)),
    ];
    const tabs: Array<[string, string]> = orderedIds.map((id) => [id, tabMap.get(id)!]);

    let bodyHTML = '<div class="muted">Loading...</div>';
    let statusText = 'ready';
    try {
      const curTab = this.tab as string;
      if (curTab === 'overview') bodyHTML = await this.viewOverview();
      else if (curTab === 'system') bodyHTML = await this.viewSystem();
      else if (curTab === 'requests') bodyHTML = await this.viewRequests();
      else if (curTab === 'stats') bodyHTML = await this.viewStats();
      else if (curTab === 'apps') bodyHTML = await this.viewApps();
      else if (curTab === 'endpoints') bodyHTML = await this.viewEndpoints();
      else if (curTab === 'aliases') bodyHTML = await this.viewAliases();
      else if (curTab === 'simulator') bodyHTML = await this.viewSimulator();
      else if (curTab === 'settings') bodyHTML = await this.viewSettings();
      else if (curTab === 'audit') bodyHTML = await this.viewAudit();
      else if (curTab.startsWith('cs:')) bodyHTML = await this.viewCustomSection(curTab.slice(3));
      statusText = `signed in as ${this.user?.username} (${this.user?.role})`;
    } catch (err: any) {
      bodyHTML = `<div class="toast err">${esc(err.message || String(err))}</div>`;
    }

    const theme = localStorage.getItem('routellm_theme') || 'dark';
    const curTabStr = this.tab as string;
    const pickerHTML = this.showWidgetPicker ? this.renderWidgetPickerModal(this.showWidgetPicker) : '';
    this.root.innerHTML = `
      <header class="topbar">
        <div class="brand">
          ${LOGO_SVG}
          <a href="https://github.com/ampersandru/routeLLM" target="_blank" rel="noopener noreferrer" style="color:inherit;text-decoration:none;">routeLLM</a>
        </div>
        <div class="row">
          <select id="theme-sel" aria-label="Theme">
            <option value="dark" ${theme === 'dark' ? 'selected' : ''}>Dark</option>
            <option value="light" ${theme === 'light' ? 'selected' : ''}>Light</option>
            <option value="system" ${theme === 'system' ? 'selected' : ''}>System</option>
          </select>
          <span class="pill">${esc(this.user?.username || '')} · ${esc(this.user?.role || '')}</span>
          <button class="btn sm" id="logout-btn">Logout</button>
        </div>
      </header>
      <nav class="nav">
        ${tabs.map(([id, label], idx) => {
          const isActive = curTabStr === id;
          const leftBtn = (this.layoutEdit && isActive && idx > 0) ? `<button class="nav-move" data-move-tab="${esc(id)}:-1" title="Move section left">&lt;</button>` : '';
          const rightBtn = (this.layoutEdit && isActive && idx < tabs.length - 1) ? `<button class="nav-move" data-move-tab="${esc(id)}:1" title="Move section right">&gt;</button>` : '';
          return `${leftBtn}<button data-tab="${esc(id)}" class="${isActive ? 'active' : ''}">${esc(label)}</button>${rightBtn}`;
        }).join('')}
        <button id="add-custom-sec-btn" title="Add custom section" style="color:var(--accent);">+ Section</button>
      </nav>
      <main class="container" id="main-container">
        ${this.message ? `<div class="toast ${this.messageErr ? 'err' : ''}">${esc(this.message)}</div>` : ''}
        ${bodyHTML}
        <div class="layout-bar">
          ${this.layoutEdit
            ? `<button class="btn sm" id="layout-reset-btn">Reset Layout</button><button class="btn sm" id="layout-cancel-btn">Cancel</button><button class="btn primary sm" id="layout-done-btn">Save Layout</button>`
            : `<button class="btn sm" id="layout-edit-btn">Edit Layout</button>`}
        </div>
      </main>
      ${pickerHTML}
      ${this.selectedReq ? (() => {
        const sr = this.selectedReq;
        let decObj: any = null;
        try { decObj = sr.route_reason_json ? JSON.parse(sr.route_reason_json) : null; } catch {}
        const matchedRules: string[] = Array.isArray(decObj?.matched_rules) ? decObj.matched_rules : [];
        const ruleSummary = matchedRules.length ? matchedRules.join(', ') : 'Default tier (no rule override)';
        return `<div class="modal-backdrop" id="req-modal-backdrop"><div class="modal-box" style="max-width:680px;width:95%;">
          <div class="space-between mb">
            <strong>Request Detail: <code>${esc(sr.id)}</code></strong>
            <button class="btn sm" id="close-req-detail">Close</button>
          </div>
          <div class="grid-3 mb" style="gap:8px;font-size:12px;">
            <div><span class="muted">App:</span> <strong>${esc(sr.app_name || '—')}</strong></div>
            <div><span class="muted">Status:</span> <span class="pill ${sr.status_code >= 500 ? 'err' : sr.status_code >= 400 ? 'warn' : 'ok'}">${sr.status_code || sr.state}</span></div>
            <div><span class="muted">Time:</span> ${esc(shortDate(sr.started_at))} ${esc(shortTime(sr.started_at))}</div>
            <div><span class="muted">Requested:</span> <code>${esc(sr.public_model || '—')}</code></div>
            <div><span class="muted">Resolved:</span> <code>${esc(sr.resolved_alias || '—')}</code></div>
            <div><span class="muted">Endpoint:</span> <code>${esc(sr.endpoint_id || '—')}</code></div>
          </div>
          <div class="timing-strip mb">
            <span>queue=${sr.queue_ms ?? 0}ms</span>
            <span>connect=${sr.connect_ms ?? 0}ms</span>
            <span>prefill=${sr.prefill_ms ?? 0}ms</span>
            <span>decode=${sr.decode_ms ?? 0}ms</span>
            <span>total=${sr.total_ms ?? 0}ms</span>
            <span>usage=${esc(sr.usage_source || '—')}</span>
            <span>finish=${esc(sr.finish_reason || '—')}</span>
          </div>
          ${renderFlowChart({
            app: sr.app_name || '—',
            requested: sr.public_model || '—',
            rules: matchedRules,
            routedTo: sr.resolved_alias || '—',
            endpoint: sr.endpoint_id || '—',
            upstreamModel: sr.upstream_model || '—',
            isError: (sr.status_code || 0) >= 400,
            evaluations: decObj?.evaluations || [],
            retryCount: sr.retry_count || 0,
            staticCls: '',
            marginStyle: 'margin:6px 0 12px 0;',
            allRules: this.cachedSnap?.routing_rules || [],
          })}
          <div class="mb" style="padding:10px;border:1px solid var(--border);border-radius:6px;background:var(--surface-2);">
            <div class="muted" style="font-size:10px;text-transform:uppercase;letter-spacing:0.06em;margin-bottom:4px;">Rule Output</div>
            <div style="font-size:12px;"><strong>${esc(ruleSummary)}</strong>${decObj?.chosen_group ? ` <span class="pill">group: ${esc(decObj.chosen_group)}</span>` : ''}${decObj?.pinned ? ` <span class="pill accent">pinned</span>` : ''}</div>
          </div>
          <details>
            <summary class="muted" style="cursor:pointer;font-size:12px;">Show Full Decision JSON</summary>
            <div class="code-box mt" style="max-height:260px;overflow:auto;">${esc(prettyJSON(sr.route_reason_json))}</div>
          </details>
        </div></div>`;
      })() : ''}
      <footer class="statusbar">
        <span style="display:inline-flex;align-items:center;gap:6px;flex-wrap:wrap;"><a href="https://github.com/ampersandru/routeLLM" target="_blank" rel="noopener noreferrer" style="color:inherit;text-decoration:none;">routeLLM v${esc(this.appVersion)}</a><span id="sb-self-stats">${this.selfMemMiB > 0 ? ` · MEM ${this.selfMemMiB.toFixed(1)} MiB · CPU ${this.selfCPUPct.toFixed(1)}%` : ''}</span><span style="opacity:0.6;">·</span><code class="mono" style="font-size:11px;color:inherit;" title="routeLLM OpenAI-compatible API endpoint">${esc(`${window.location.origin}/v1`)}</code><button type="button" id="copy-base-url" data-url="${esc(`${window.location.origin}/v1`)}" title="Copy API endpoint URL" aria-label="Copy API endpoint URL" style="background:none;border:none;color:inherit;padding:2px;cursor:pointer;display:inline-flex;align-items:center;opacity:0.85;"><svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"></rect><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"></path></svg></button></span>
        <span>${esc(statusText)}</span>
      </footer>
      ${this.user?.role === 'admin' ? (() => {
        const aiSnap = this.cachedSnap || {};
        const aiModels: string[] = Array.from(new Set([
          ...(aiSnap.virtual_models || []).filter((v: any) => v.enabled !== false).map((v: any) => v.name),
          ...(aiSnap.aliases || []).filter((a: any) => a.enabled !== false).map((a: any) => a.name),
        ]));
        if (!this.aiModel && aiModels.length) this.aiModel = aiModels[0];
        const sparkleSVG = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M12 4.5c.8 4 2.5 5.7 6.5 6.5-4 .8-5.7 2.5-6.5 6.5-.8-4-2.5-5.7-6.5-6.5 4-.8 5.7-2.5 6.5-6.5Z"/>
          <path d="M18.5 3v3M17 4.5h3M5.5 16.5v3M4 18h3"/>
        </svg>`;
        const enlargeIcon = this.aiSize === 'large'
          ? `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="4 14 10 14 10 20"/><polyline points="20 10 14 10 14 4"/><line x1="14" y1="10" x2="21" y2="3"/><line x1="3" y1="21" x2="10" y2="14"/></svg>`
          : `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="15 3 21 3 21 9"/><polyline points="9 21 3 21 3 15"/><line x1="21" y1="3" x2="14" y2="10"/><line x1="3" y1="21" x2="10" y2="14"/></svg>`;
        const maxIcon = this.aiSize === 'max'
          ? `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="7" y="7" width="12" height="12" rx="1"/><path d="M5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1"/></svg>`
          : `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="4" width="16" height="16" rx="1"/></svg>`;
        const minIcon = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><line x1="5" y1="12" x2="19" y2="12"/></svg>`;
        const trashIcon = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"/><path d="M10 11v6"/><path d="M14 11v6"/><path d="M9 6V4a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2"/></svg>`;
        const sizeCls = this.aiSize === 'max' ? ' max' : this.aiSize === 'large' ? ' large' : '';
        const popupHTML = this.aiOpen ? `<div class="ai-popup${sizeCls}" id="ai-popup">
          <div class="ai-popup-head">
            <div class="row" style="gap:6px;flex:1;min-width:0;">
              <strong style="white-space:nowrap;">routeLLM AI</strong>
              <select id="ai-model-sel" style="max-width:190px;padding:3px 6px;font-size:11px;">
                ${aiModels.length ? aiModels.map((m) => `<option value="${esc(m)}" ${this.aiModel === m ? 'selected' : ''}>${esc(m)}</option>`).join('') : `<option value="">No models</option>`}
              </select>
            </div>
            <div class="row" style="gap:4px;">
              <button class="btn sm ai-icon-btn" type="button" id="ai-enlarge-btn" title="${this.aiSize === 'large' ? 'Restore size' : 'Enlarge (2×)'}" aria-label="${this.aiSize === 'large' ? 'Restore size' : 'Enlarge'}">${enlargeIcon}</button>
              <button class="btn sm ai-icon-btn" type="button" id="ai-max-btn" title="${this.aiSize === 'max' ? 'Restore size' : 'Maximize'}" aria-label="${this.aiSize === 'max' ? 'Restore size' : 'Maximize'}">${maxIcon}</button>
              <button class="btn sm ai-icon-btn" type="button" id="ai-close-btn" title="Minimize" aria-label="Minimize">${minIcon}</button>
            </div>
          </div>
          <div class="ai-popup-msgs" id="ai-msgs">
            ${this.aiMessages.length ? this.aiMessages.map((m) => `<div class="ai-msg ${m.role}">${m.steps?.length ? `<div class="ai-steps" style="margin-bottom:6px;">${m.steps.map((s) => `<div class="ai-step-row ${s.ok ? 'ok' : 'err'}"><span>${s.ok ? '✓' : '✗'}</span><span>${esc(s.label)}</span></div>`).join('')}</div>` : ''}${m.role === 'assistant' ? renderMarkdown(m.content) : esc(m.content)}${(m.tools?.length || m.backup) ? `<div class="ai-msg-meta">${(m.tools || []).map((t) => `<span class="pill">${esc(t)}</span>`).join('')}${m.backup ? `<span class="pill ok">backup before edit: ${esc(m.backup)}</span>` : ''}</div>` : ''}</div>`).join('') : `<div class="muted" style="font-size:12px;">Ask anything about routeLLM stats, savings, health, GPUs, or request changes to aliases, rules, endpoints, models, groups, apps, or helpers. Mutating actions automatically create a backup <strong>before</strong> editing.<br><br>Runs internally as app <strong>routeLLM</strong> (no API key needed).</div>`}
            ${this.aiBusy ? `<div class="ai-msg assistant" style="width:92%;"><div class="ai-steps">${this.aiLiveSteps.length ? this.aiLiveSteps.map((s) => `<div class="ai-step-row ${s.status === 'ok' ? 'ok' : s.status === 'err' ? 'err' : ''}">${s.status === 'run' ? '<span class="ai-spinner"></span>' : `<span>${s.status === 'ok' ? '✓' : '✗'}</span>`}<span>${esc(s.label)}</span></div>`).join('') : `<div class="ai-step-row"><span class="ai-spinner"></span><span>Starting…</span></div>`}</div></div>` : ''}
          </div>
          <form class="ai-popup-foot" id="ai-form" style="align-items:center;">
            <button class="btn sm ai-icon-btn" type="button" id="ai-clear-btn" title="Clear chat" aria-label="Clear chat">${trashIcon}</button>
            <textarea id="ai-input" placeholder="Ask routeLLM AI…" ${this.aiBusy ? 'disabled' : ''}></textarea>
            ${this.aiBusy ? `<button class="btn danger sm" type="button" id="ai-cancel-btn">Cancel</button>` : `<button class="btn primary sm" type="submit">Send</button>`}
          </form>
        </div>` : '';
        return `${popupHTML}<button type="button" class="ai-fab" id="ai-fab" title="routeLLM AI Assistant">${sparkleSVG}</button>`;
      })() : ''}`;

    this.bindChrome();
    this.bindTabHandlers();
    this.applyCardLayout();
    this.bindSparklineTooltips();
  }

  private bindSparklineTooltips() {
    this.root.querySelectorAll('.spark-wrap').forEach((el) => {
      const wrap = el as HTMLElement;
      const tip = wrap.querySelector('.spark-tip') as HTMLElement | null;
      const cur = wrap.querySelector('.spark-cursor') as HTMLElement | null;
      if (!tip || !cur) return;
      let pts: Array<{ l: string; v: number }> = [];
      try { pts = JSON.parse(wrap.dataset.sparkPts || '[]'); } catch { return; }
      if (!pts.length) return;
      const update = (clientX: number) => {
        const rect = wrap.getBoundingClientRect();
        if (rect.width <= 0) return;
        const frac = Math.max(0, Math.min(1, (clientX - rect.left) / rect.width));
        const idx = pts.length > 1 ? Math.round(frac * (pts.length - 1)) : 0;
        const p = pts[idx];
        const xPct = pts.length > 1 ? (idx / (pts.length - 1)) * 100 : 50;
        cur.style.display = 'block';
        cur.style.left = `${xPct}%`;
        tip.style.display = 'block';
        tip.style.left = `${Math.max(12, Math.min(88, xPct))}%`;
        tip.style.top = '0px';
        tip.textContent = `${p.l}: ${Number(p.v).toLocaleString()}`;
      };
      wrap.addEventListener('mousemove', (e) => update((e as MouseEvent).clientX));
      wrap.addEventListener('mouseenter', (e) => update((e as MouseEvent).clientX));
      wrap.addEventListener('mouseleave', () => {
        cur.style.display = 'none';
        tip.style.display = 'none';
      });
    });
  }

  private bindChrome() {
    this.root.querySelectorAll('.nav button[data-tab]').forEach((btn) => {
      btn.addEventListener('click', () => {
        this.tab = (btn as HTMLElement).dataset.tab as Tab;
        const hashName = this.tab === 'stats' ? 'statistics' : this.tab === 'simulator' ? 'rules' : this.tab;
        if (window.location.hash !== `#${hashName}`) window.location.hash = `#${hashName}`;
        this.message = '';
        void this.render();
      });
    });
    this.root.querySelector('#theme-sel')?.addEventListener('change', (e) => {
      this.applyTheme((e.target as HTMLSelectElement).value);
    });
    this.root.querySelector('#logout-btn')?.addEventListener('click', async () => {
      await api('/api/v1/auth/logout', { method: 'POST' });
      this.user = null;
      if (this.refreshTimer) window.clearInterval(this.refreshTimer);
      this.renderLogin();
    });
    this.root.querySelector('#ai-fab')?.addEventListener('click', async () => {
      this.aiOpen = !this.aiOpen;
      if (this.aiOpen && !this.cachedSnap) {
        try { this.cachedSnap = await api('/api/v1/config'); } catch {}
      }
      await this.render();
      if (this.aiOpen) {
        const msgs = this.root.querySelector('#ai-msgs');
        if (msgs) msgs.scrollTop = msgs.scrollHeight;
        (this.root.querySelector('#ai-input') as HTMLTextAreaElement | null)?.focus();
      }
    });
    this.root.querySelector('#ai-enlarge-btn')?.addEventListener('click', () => {
      this.aiSize = this.aiSize === 'large' ? 'small' : 'large';
      localStorage.setItem('routellm_ai_size', this.aiSize);
      void this.render();
    });
    this.root.querySelector('#ai-max-btn')?.addEventListener('click', () => {
      this.aiSize = this.aiSize === 'max' ? 'small' : 'max';
      localStorage.setItem('routellm_ai_size', this.aiSize);
      void this.render();
    });
    this.root.querySelector('#ai-close-btn')?.addEventListener('click', () => { this.aiOpen = false; void this.render(); });
    this.root.querySelector('#ai-clear-btn')?.addEventListener('click', () => {
      if (this.aiAbort) { this.aiAbort.abort(); this.aiAbort = null; }
      this.aiBusy = false;
      this.aiLiveSteps = [];
      this.aiMessages = [];
      void this.render();
    });
    this.root.querySelector('#ai-cancel-btn')?.addEventListener('click', () => {
      if (this.aiAbort) { this.aiAbort.abort(); this.aiAbort = null; }
    });
    this.root.querySelector('#ai-model-sel')?.addEventListener('change', (e) => {
      this.aiModel = (e.target as HTMLSelectElement).value;
      localStorage.setItem('routellm_ai_model', this.aiModel);
    });
    this.root.querySelector('#ai-input')?.addEventListener('keydown', (e) => {
      const ke = e as KeyboardEvent;
      if (ke.key === 'Enter' && !ke.shiftKey) {
        ke.preventDefault();
        (this.root.querySelector('#ai-form') as HTMLFormElement | null)?.requestSubmit();
      }
    });
    this.root.querySelector('#ai-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      if (this.aiBusy) return;
      const inputEl = this.root.querySelector('#ai-input') as HTMLTextAreaElement | null;
      const text = (inputEl?.value || '').trim();
      const model = (this.root.querySelector('#ai-model-sel') as HTMLSelectElement | null)?.value || this.aiModel;
      if (!text) return;
      if (!model) { this.notify('Select a model or alias for routeLLM AI.', true); return; }
      this.aiModel = model;
      localStorage.setItem('routellm_ai_model', model);
      this.aiMessages.push({ role: 'user', content: text });
      this.aiBusy = true;
      this.aiLiveSteps = [{ label: 'Sending request…', status: 'run' }];
      const ctrl = new AbortController();
      this.aiAbort = ctrl;
      await this.render();
      const scrollMsgs = () => {
        const msgsEl = this.root.querySelector('#ai-msgs');
        if (msgsEl) msgsEl.scrollTop = msgsEl.scrollHeight;
      };
      scrollMsgs();
      const finishedSteps: Array<{ label: string; ok: boolean }> = [];
      let backupCreated = '';
      try {
        const csrf = getCSRF();
        const resp = await fetch('/api/v1/chat', {
          method: 'POST',
          credentials: 'same-origin',
          headers: {
            'Content-Type': 'application/json',
            ...(csrf ? { 'X-CSRF-Token': csrf } : {}),
          },
          body: JSON.stringify({
            model,
            messages: this.aiMessages.map((m) => ({ role: m.role, content: m.content })),
          }),
          signal: ctrl.signal,
        });
        if (!resp.ok || !resp.body) {
          const errText = await resp.text();
          throw new Error(errText || `HTTP ${resp.status}`);
        }
        const reader = resp.body.getReader();
        const dec = new TextDecoder();
        let buf = '';
        let gotDone = false;
        while (true) {
          const { value, done } = await reader.read();
          if (done) break;
          buf += dec.decode(value, { stream: true });
          let idx: number;
          while ((idx = buf.indexOf('\n\n')) >= 0) {
            const chunk = buf.slice(0, idx);
            buf = buf.slice(idx + 2);
            let evtName = 'message';
            let dataLine = '';
            for (const line of chunk.split('\n')) {
              if (line.startsWith('event:')) evtName = line.slice(6).trim();
              else if (line.startsWith('data:')) dataLine += line.slice(5).trim();
            }
            if (!dataLine) continue;
            const payload = JSON.parse(dataLine);
            if (evtName === 'step') {
              if (payload.kind === 'thinking' || payload.kind === 'tool_start' || payload.kind === 'backup_start') {
                this.aiLiveSteps = this.aiLiveSteps.map((s) => s.status === 'run' ? { ...s, status: 'ok' } : s);
                this.aiLiveSteps.push({ label: payload.label || 'Working…', status: 'run' });
              } else if (payload.kind === 'tool_done' || payload.kind === 'backup_done') {
                this.aiLiveSteps = this.aiLiveSteps.map((s) => s.status === 'run' ? { label: payload.label || s.label, status: payload.ok === false ? 'err' : 'ok' } : s);
                finishedSteps.push({ label: payload.label || payload.name || 'done', ok: payload.ok !== false });
                if (payload.kind === 'backup_done' && payload.name) backupCreated = payload.name;
              }
              await this.render();
              scrollMsgs();
            } else if (evtName === 'done') {
              gotDone = true;
              this.aiMessages.push({
                role: 'assistant',
                content: payload.reply || '(empty response)',
                tools: payload.tool_calls || [],
                backup: payload.backup_created || backupCreated,
                steps: finishedSteps,
              });
              if (payload.backup_created || backupCreated) {
                this.cachedSnap = await api('/api/v1/config').catch(() => this.cachedSnap);
              }
            } else if (evtName === 'error') {
              throw new Error(payload.error || 'chat error');
            }
          }
        }
        if (!gotDone && !ctrl.signal.aborted) {
          this.aiMessages.push({ role: 'assistant', content: '(stream ended unexpectedly)', steps: finishedSteps });
        }
      } catch (err: any) {
        if (err?.name === 'AbortError') {
          this.aiMessages.push({ role: 'assistant', content: 'Cancelled.', steps: finishedSteps });
        } else {
          this.aiMessages.push({ role: 'assistant', content: `Error: ${err.message || err}`, steps: finishedSteps });
        }
      } finally {
        this.aiBusy = false;
        this.aiAbort = null;
        this.aiLiveSteps = [];
        await this.render();
        scrollMsgs();
        (this.root.querySelector('#ai-input') as HTMLTextAreaElement | null)?.focus();
      }
    });
  }

  private async viewOverview(): Promise<string> {
    const ovq = new URLSearchParams({ limit: String(this.recentLimit) });
    const recExcl = Object.keys(this.ovRecentHiddenGroups).filter((k) => this.ovRecentHiddenGroups[k]);
    const latExcl = Object.keys(this.ovLatestHiddenGroups).filter((k) => this.ovLatestHiddenGroups[k]);
    if (recExcl.length) ovq.set('exclude_groups', recExcl.join(','));
    if (latExcl.length) ovq.set('latest_exclude_groups', latExcl.join(','));
    const ov = await api(`/api/v1/overview?${ovq.toString()}`);
    const rec: any[] = ov.recent_requests || [];
    const decodeVals = rec.map((r) => r.decode_tps || 0).reverse();
    const prefillVals = rec.map((r) => r.prefill_tps || 0).reverse();
    const groups: any[] = ov.groups || [];
    const totalActive = groups.reduce((a, g) => a + g.active, 0);
    const totalCap = groups.reduce((a, g) => a + g.capacity, 0);
    const st = ov.stats_24h || {};
    const tel = ov.telemetry || {};
    const sys = ov.system || {};
    const host = sys.system || {};
    const gpus: any[] = sys.gpus || [];
    const helperHosts: any[] = ov.helpers || [];
    const memPct = host.mem_total_mib ? Math.round((host.mem_used_mib / host.mem_total_mib) * 100) : 0;
    const cpuPct = Math.min(100, Math.round(host.cpu_pct || 0));

    return `
      <div class="grid-3">
        <div class="card">
          <div class="card-title"><span>DECODE (median 24h)</span><span class="pill">${st.total_requests || 0} req</span></div>
          <div class="hero-value">${st.decode_tps_median != null ? st.decode_tps_median.toFixed(1) : '—'}<span class="hero-unit">tok/s</span></div>
          <div class="hero-sub">p50 ${Math.round(st.duration_p50_ms || 0)}ms · p95 ${Math.round(st.duration_p95_ms || 0)}ms</div>
          ${sparklineSVG(decodeVals, 'var(--accent)')}
        </div>
        <div class="card">
          <div class="card-title"><span>PREFILL (median 24h)</span><span class="pill">${fmtTok(st.input_tokens || 0)} in</span></div>
          <div class="hero-value">${st.prefill_tps_median != null ? Math.round(st.prefill_tps_median).toLocaleString() : '—'}<span class="hero-unit">tok/s</span></div>
          <div class="hero-sub">${fmtTok(st.cached_tokens || 0)} cached · ${fmtTok(st.output_tokens || 0)} output</div>
          ${sparklineSVG(prefillVals, 'var(--green)')}
        </div>
        <div class="card">
          <div class="card-title"><span>SLOTS & VRAM</span><span class="pill ${tel.mode === 'disabled' ? '' : tel.fresh ? 'ok' : 'warn'}">tel: ${esc(tel.mode)}</span></div>
          <div class="hero-value">${totalActive} / ${totalCap}<span class="hero-unit">active</span></div>
          <div class="hero-sub">${tel.reading ? `${tel.reading.free_vram_mib} MiB free · loaded=${tel.reading.model_loaded}` : (gpus.length ? `${gpus.length} GPU(s) active` : 'GPU telemetry optional')}</div>
          ${slotHexGridSVG(totalCap ? totalActive / totalCap : 0)}
        </div>
      </div>

      <div class="grid-3 mt">
        ${gpus.map((g: any) => {
          const vPct = g.mem_total_mib ? Math.round((g.mem_used_mib / g.mem_total_mib) * 100) : 0;
          const pPct = g.power_limit_w ? Math.min(100, Math.round((g.power_w / g.power_limit_w) * 100)) : 0;
          const tPct = Math.min(100, Math.round(((g.temp_c || 0) / 95) * 100));
          const tColor = g.temp_c >= 80 ? 'var(--red)' : g.temp_c >= 70 ? 'var(--yellow)' : 'var(--green)';
          return `<div class="card${g.offline ? ' card-offline' : ''}">
            <div class="space-between mb"><strong>${esc(g.name || 'GPU ' + g.index)}</strong><span class="pill ${g.offline ? 'err' : ''}">${g.offline ? 'offline' : `${g.temp_c}°C · ${Math.round(g.power_w || 0)}W`}</span></div>
            <div class="space-between" style="font-size:11px;"><span class="muted">GPU Load</span><span class="mono">${g.util_pct}%</span></div>
            <div class="slot-bar"><div class="slot-fill" style="width:${g.util_pct || 0}%"></div></div>
            <div class="space-between" style="font-size:11px;"><span class="muted">Temp</span><span class="mono">${g.temp_c}°C</span></div>
            <div class="slot-bar"><div class="slot-fill" style="width:${tPct}%;background:${tColor}"></div></div>
            <div class="space-between" style="font-size:11px;"><span class="muted">Power</span><span class="mono">${(g.power_w || 0).toFixed(0)} / ${(g.power_limit_w || 0).toFixed(0)} W</span></div>
            <div class="slot-bar"><div class="slot-fill" style="width:${pPct}%;background:var(--accent)"></div></div>
            <div class="space-between" style="font-size:11px;"><span class="muted">VRAM</span><span class="mono">${(g.mem_used_mib / 1024).toFixed(1)} / ${(g.mem_total_mib / 1024).toFixed(1)} GiB</span></div>
            <div class="slot-bar"><div class="slot-fill" style="width:${vPct}%;background:var(--purple)"></div></div>
          </div>`;
        }).join('')}
        <div class="card">
          <div class="space-between mb"><strong>Host CPU & System Memory</strong><span class="pill">${host.cpu_cores || '—'} cores</span></div>
          <div class="space-between" style="font-size:11px;"><span class="muted">CPU Usage</span><span class="mono">${host.cpu_pct != null ? host.cpu_pct.toFixed(1) : '0.0'}%</span></div>
          <div class="slot-bar"><div class="slot-fill" style="width:${cpuPct}%;background:var(--green)"></div></div>
          <div class="hero-sub mb">load ${host.load_1 != null ? `${host.load_1.toFixed(2)} / ${host.load_5.toFixed(2)} / ${host.load_15.toFixed(2)}` : '—'} · up ${fmtUptime(host.uptime_sec || 0)}</div>
          <div class="space-between" style="font-size:11px;"><span class="muted">System Memory</span><span class="mono">${host.mem_used_mib ? (host.mem_used_mib / 1024).toFixed(1) : '—'} / ${host.mem_total_mib ? (host.mem_total_mib / 1024).toFixed(1) : '—'} GiB</span></div>
          <div class="slot-bar"><div class="slot-fill" style="width:${memPct}%;background:var(--purple)"></div></div>
          <div class="hero-sub">${host.mem_avail_mib ? (host.mem_avail_mib / 1024).toFixed(1) + ' GiB available' : '—'} · ${esc(host.hostname || '')}</div>
        </div>
        ${helperHosts.map((hh: any) => {
          const hs = hh.system || {};
          const hMemPct = hs.mem_total_mib ? Math.round((hs.mem_used_mib / hs.mem_total_mib) * 100) : 0;
          const hCpuPct = Math.min(100, Math.round(hs.cpu_pct || 0));
          return `<div class="card${hh.offline ? ' card-offline' : ''}">
            <div class="space-between mb"><strong>[${esc(hh.name)}] CPU & System Memory</strong><span class="pill ${hh.offline ? 'err' : ''}">${hh.offline ? 'offline' : `${hs.cpu_cores || '—'} cores`}</span></div>
            <div class="space-between" style="font-size:11px;"><span class="muted">CPU Usage</span><span class="mono">${hs.cpu_pct != null ? hs.cpu_pct.toFixed(1) : '0.0'}%</span></div>
            <div class="slot-bar"><div class="slot-fill" style="width:${hCpuPct}%;background:var(--green)"></div></div>
            <div class="hero-sub mb">load ${hs.load_1 != null ? `${hs.load_1.toFixed(2)} / ${hs.load_5.toFixed(2)} / ${hs.load_15.toFixed(2)}` : '—'} · up ${fmtUptime(hs.uptime_sec || 0)}</div>
            <div class="space-between" style="font-size:11px;"><span class="muted">System Memory</span><span class="mono">${hs.mem_used_mib ? (hs.mem_used_mib / 1024).toFixed(1) : '—'} / ${hs.mem_total_mib ? (hs.mem_total_mib / 1024).toFixed(1) : '—'} GiB</span></div>
            <div class="slot-bar"><div class="slot-fill" style="width:${hMemPct}%;background:var(--purple)"></div></div>
            <div class="hero-sub">${hs.mem_avail_mib ? (hs.mem_avail_mib / 1024).toFixed(1) + ' GiB available' : '—'} · ${esc(hs.hostname || hh.url || '')}</div>
          </div>`;
        }).join('')}
      </div>

      <div class="grid-2 mt">
        ${groups.map((g) => `
          <div class="card">
            <div class="space-between">
              <strong>${esc(g.name)}</strong>
              <span class="pill ${g.circuit_open ? 'err' : g.active > 0 ? 'accent' : 'ok'}">${g.circuit_open ? 'circuit open' : g.active > 0 ? `${g.active}/${g.capacity} busy` : 'idle'}</span>
            </div>
            <div class="slot-bar"><div class="slot-fill" style="width:${g.capacity ? Math.round((g.active / g.capacity) * 100) : 0}%"></div></div>
            <div class="hero-sub">group=${esc(g.id)} · queued=${g.queued}/${g.max_queue} · failures=${g.consecutive_failures}</div>
          </div>`).join('')}
      </div>

      ${(() => {
        const allGrpIDs: string[] = Array.from(new Set([...groups.map((g: any) => g.id), ...rec.map((r: any) => r.backend_group)].filter(Boolean)));
        const lr = ov.latest_request || null;
        const recentRec = rec;
        const latestHiddenCnt = allGrpIDs.filter((gid) => this.ovLatestHiddenGroups[gid]).length;
        const recentHiddenCnt = allGrpIDs.filter((gid) => this.ovRecentHiddenGroups[gid]).length;
        const latestCard = lr ? (() => {
          const isNewLatest = lr.id && lr.id !== this.lastLatestReqID;
          if (lr.id) this.lastLatestReqID = lr.id;
          const stCls = isNewLatest ? '' : ' static';
          let decObj: any = null;
          try { decObj = lr.route_reason_json ? JSON.parse(lr.route_reason_json) : null; } catch {}
          const matchedRules: string[] = Array.isArray(decObj?.matched_rules) ? decObj.matched_rules : [];
          return `<div class="card mt">
            <div class="card-title">
              <span>Latest Request</span>
              <div class="row" style="gap:6px;position:relative;">
                <button class="btn sm" type="button" id="ov-latest-grp-btn" title="Filter Latest Request by concurrency group">Groups${latestHiddenCnt ? ` (${allGrpIDs.length - latestHiddenCnt}/${allGrpIDs.length})` : ''}</button>
                <span class="pill ${lr.status_code >= 500 ? 'err' : lr.status_code >= 400 ? 'warn' : 'ok'}">${lr.status_code || lr.state}</span>
              </div>
            </div>
            ${this.showLatestGrpMenu ? `<div class="row mb" style="padding:8px;border:1px solid var(--border);border-radius:6px;flex-wrap:wrap;gap:10px;justify-content:space-between;">
              <div class="row" style="flex-wrap:wrap;gap:10px;">
                <span class="muted" style="font-size:11px;">Show groups:</span>
                ${allGrpIDs.map((gid) => `<label style="font-size:11px;"><input type="checkbox" data-ov-latest-grp="${esc(gid)}" ${this.ovLatestHiddenGroups[gid] ? '' : 'checked'} /> ${esc(gid)}</label>`).join('')}
              </div>
              <button class="btn sm" type="button" id="ov-latest-grp-cancel">Cancel</button>
            </div>` : ''}
            <div class="grid-3 mb" style="gap:8px;font-size:12px;">
              <div><span class="muted">App:</span> <strong>${esc(lr.app_name || '—')}</strong></div>
              <div><span class="muted">Status:</span> <span class="pill ${lr.status_code >= 500 ? 'err' : lr.status_code >= 400 ? 'warn' : 'ok'}">${lr.status_code || lr.state}</span></div>
              <div><span class="muted">Time:</span> ${esc(shortDate(lr.started_at))} ${esc(shortTime(lr.started_at))}</div>
              <div><span class="muted">Requested:</span> <strong>${esc(lr.public_model || '—')}</strong></div>
              <div><span class="muted">Resolved:</span> <strong>${esc(lr.resolved_alias || '—')}</strong></div>
              <div><span class="muted">Endpoint:</span> <strong>${esc(lr.endpoint_id || '—')}</strong></div>
            </div>
            <div class="timing-strip mb">
              <span>queue=${lr.queue_ms ?? 0}ms</span>
              <span>connect=${lr.connect_ms ?? 0}ms</span>
              <span>prefill=${lr.prefill_ms ?? 0}ms</span>
              <span>decode=${lr.decode_ms ?? 0}ms</span>
              <span>total=${lr.total_ms ?? 0}ms</span>
              <span>usage=${esc(lr.usage_source || '—')}</span>
              <span>finish=${esc(lr.finish_reason || '—')}</span>
            </div>
            ${renderFlowChart({
              app: lr.app_name || '—',
              requested: lr.public_model || '—',
              rules: matchedRules,
              routedTo: lr.resolved_alias || '—',
              endpoint: lr.endpoint_id || '—',
              upstreamModel: lr.upstream_model || '—',
              isError: (lr.status_code || 0) >= 400,
              evaluations: decObj?.evaluations || [],
              retryCount: lr.retry_count || 0,
              staticCls: stCls,
              marginStyle: 'margin:6px 0 0 0;',
              allRules: this.cachedSnap?.routing_rules || [],
            })}
          </div>`;
        })() : ((rec.length || latestHiddenCnt > 0) ? `<div class="card mt">
          <div class="card-title">
            <span>Latest Request</span>
            <button class="btn sm" type="button" id="ov-latest-grp-btn">Groups (${allGrpIDs.length - latestHiddenCnt}/${allGrpIDs.length})</button>
          </div>
          ${this.showLatestGrpMenu ? `<div class="row mb" style="padding:8px;border:1px solid var(--border);border-radius:6px;flex-wrap:wrap;gap:10px;justify-content:space-between;">
            <div class="row" style="flex-wrap:wrap;gap:10px;">
              <span class="muted" style="font-size:11px;">Show groups:</span>
              ${allGrpIDs.map((gid) => `<label style="font-size:11px;"><input type="checkbox" data-ov-latest-grp="${esc(gid)}" ${this.ovLatestHiddenGroups[gid] ? '' : 'checked'} /> ${esc(gid)}</label>`).join('')}
            </div>
            <button class="btn sm" type="button" id="ov-latest-grp-cancel">Cancel</button>
          </div>` : ''}
          <div class="muted" style="font-size:12px;">No recent requests match the selected groups.</div>
        </div>` : '');
        return `${latestCard}

      <div class="card mt">
        <div class="space-between mb">
          <span class="muted" style="font-size:11px;text-transform:uppercase;letter-spacing:0.08em;">Recent Requests</span>
          <div class="row">
            <span class="muted" style="font-size:11px;">Show:</span>
            <select id="recent-limit-sel" aria-label="Recent requests count">
              ${[20, 50, 100].map((n) => `<option value="${n}" ${this.recentLimit === n ? 'selected' : ''}>${n}</option>`).join('')}
            </select>
            <button class="btn sm" type="button" id="ov-recent-grp-btn" title="Filter Recent Requests by concurrency group">Groups${recentHiddenCnt ? ` (${allGrpIDs.length - recentHiddenCnt}/${allGrpIDs.length})` : ''}</button>
            <button class="btn sm" id="col-picker-btn">Columns</button>
            <span class="pill">policy v${ov.policy_version} · storage ${ov.storage?.ok ? 'ok' : 'degraded'}</span>
          </div>
        </div>
        ${this.showRecentGrpMenu ? `<div class="row mb" style="padding:8px;border:1px solid var(--border);border-radius:6px;flex-wrap:wrap;gap:10px;justify-content:space-between;">
          <div class="row" style="flex-wrap:wrap;gap:10px;">
            <span class="muted" style="font-size:11px;">Show groups:</span>
            ${allGrpIDs.map((gid) => `<label style="font-size:11px;"><input type="checkbox" data-ov-recent-grp="${esc(gid)}" ${this.ovRecentHiddenGroups[gid] ? '' : 'checked'} /> ${esc(gid)}</label>`).join('')}
          </div>
          <button class="btn sm" type="button" id="ov-recent-grp-cancel">Cancel</button>
        </div>` : ''}
        ${this.showColPicker ? `<div class="row mb" style="padding:8px;border:1px solid var(--border);border-radius:6px;">
          <span class="muted" style="font-size:11px;">Visible columns:</span>
          ${['resolved', 'model', 'endpoint', 'cache', 'ttft', 'decode', 'draft', 'experts'].map((c) => `<label style="font-size:11px;"><input type="checkbox" data-col-toggle="${c}" ${this.hiddenCols[c] ? '' : 'checked'} /> ${c}</label>`).join('')}
        </div>` : ''}
        ${this.renderRequestTable(recentRec, true)}
      </div>`;
      })()}`;
  }

  private async viewSystem(): Promise<string> {
    const syq = new URLSearchParams({ range: this.sysRange });
    if (this.sysFrom) syq.set('from', new Date(this.sysFrom + 'T00:00:00Z').toISOString());
    if (this.sysTo) syq.set('to', new Date(this.sysTo + 'T23:59:59Z').toISOString());
    const data = await api(`/api/v1/system?${syq.toString()}`);
    const snap = await api('/api/v1/config');
    this.cachedSnap = snap;
    const cur = data.current || {};
    const host = cur.system || {};
    const helperHosts: any[] = data.helpers || [];
    const gpus: any[] = cur.gpus || [];
    const samples: any[] = data.samples || [];
    const ps = data.power_summary || {};
    const pc = data.power_config || snap.power || {};
    const tel = data.telemetry || snap.telemetry || {};
    const isAdmin = this.user?.role === 'admin';

    const powerHist = samples.map((s) => s.total_power_w || 0);
    const cpuHist = samples.map((s) => s.cpu_pct || 0);
    const memHist = samples.map((s) => s.mem_total_mib ? Math.round((s.mem_used_mib / s.mem_total_mib) * 100) : 0);
    const maxTierCost = Math.max(0.0001, ...(ps.by_tier || []).map((t: any) => t.cost || 0));

    return `
      <div class="space-between mb">
        <div class="row">
          <strong>System & GPU Telemetry</strong>
          <span class="pill ${gpus.length ? 'ok' : 'warn'}">${gpus.length} GPU${gpus.length === 1 ? '' : 's'} · source=${esc(cur.source || tel.mode || 'disabled')}</span>
          <span class="muted" style="font-size:11px;">(precise last 24h)</span>
        </div>
      </div>

      <div class="grid-3">
        <div class="card">
          <div class="card-title"><span>HOST CPU</span><span class="pill">${host.cpu_cores || '—'} cores</span></div>
          <div class="hero-value">${host.cpu_pct != null ? host.cpu_pct.toFixed(1) : '—'}<span class="hero-unit">%</span></div>
          <div class="hero-sub">load ${host.load_1 != null ? `${host.load_1.toFixed(2)} / ${host.load_5.toFixed(2)} / ${host.load_15.toFixed(2)}` : '—'} · up ${fmtUptime(host.uptime_sec || 0)}</div>
          ${sparklineSVG(cpuHist, 'var(--green)')}
        </div>
        <div class="card">
          <div class="card-title"><span>SYSTEM MEMORY</span><span class="pill">${host.mem_total_mib ? (host.mem_total_mib / 1024).toFixed(1) + ' GiB' : '—'}</span></div>
          <div class="hero-value">${host.mem_used_mib ? (host.mem_used_mib / 1024).toFixed(1) : '—'}<span class="hero-unit">GiB</span></div>
          <div class="hero-sub">${host.mem_avail_mib ? (host.mem_avail_mib / 1024).toFixed(1) + ' GiB free' : '—'} · ${esc(host.hostname || '')}</div>
          ${sparklineSVG(memHist, 'var(--purple)')}
        </div>
        <div class="card">
          <div class="card-title"><span>TOTAL GPU POWER</span><span class="pill accent">${esc(ps.current_tier || 'Flat')} · ${esc(ps.currency || '$')}${(ps.current_rate_per_kwh ?? 0).toFixed(2)}/kWh</span></div>
          <div class="hero-value">${(cur.total_power_w || 0).toFixed(1)}<span class="hero-unit">W</span></div>
          <div class="hero-sub">avg ${(ps.avg_power_w || 0).toFixed(1)}W · peak ${(ps.peak_power_w || 0).toFixed(1)}W · ${(ps.total_kwh || 0).toFixed(3)} kWh</div>
          ${sparklineSVG(powerHist, 'var(--accent)')}
        </div>
      </div>

      ${helperHosts.length ? `<div class="grid-2 mt">${helperHosts.map((hh: any) => {
        const hs = hh.system || {};
        const hMemPct = hs.mem_total_mib ? Math.round((hs.mem_used_mib / hs.mem_total_mib) * 100) : 0;
        const hCpuPct = Math.min(100, Math.round(hs.cpu_pct || 0));
        return `<div class="card${hh.offline ? ' card-offline' : ''}">
          <div class="space-between mb"><strong>[${esc(hh.name)}] CPU & System Memory</strong><span class="pill ${hh.offline ? 'err' : ''}">${hh.offline ? 'offline' : `${hs.cpu_cores || '—'} cores`}</span></div>
          <div class="space-between" style="font-size:11px;"><span class="muted">CPU Usage</span><span class="mono">${hs.cpu_pct != null ? hs.cpu_pct.toFixed(1) : '0.0'}%</span></div>
          <div class="slot-bar"><div class="slot-fill" style="width:${hCpuPct}%;background:var(--green)"></div></div>
          <div class="hero-sub mb">load ${hs.load_1 != null ? `${hs.load_1.toFixed(2)} / ${hs.load_5.toFixed(2)} / ${hs.load_15.toFixed(2)}` : '—'} · up ${fmtUptime(hs.uptime_sec || 0)}</div>
          <div class="space-between" style="font-size:11px;"><span class="muted">System Memory</span><span class="mono">${hs.mem_used_mib ? (hs.mem_used_mib / 1024).toFixed(1) : '—'} / ${hs.mem_total_mib ? (hs.mem_total_mib / 1024).toFixed(1) : '—'} GiB</span></div>
          <div class="slot-bar"><div class="slot-fill" style="width:${hMemPct}%;background:var(--purple)"></div></div>
          <div class="hero-sub">${hs.mem_avail_mib ? (hs.mem_avail_mib / 1024).toFixed(1) + ' GiB free' : '—'} · ${esc(hs.hostname || hh.url || '')}</div>
        </div>`;
      }).join('')}</div>` : ''}

      ${gpus.length ? `<div class="grid-2 mt">${gpus.map((g: any) => {
        const pct = g.mem_total_mib ? Math.round((g.mem_used_mib / g.mem_total_mib) * 100) : 0;
        const pPct = g.power_limit_w ? Math.min(100, Math.round(((g.power_w || 0) / g.power_limit_w) * 100)) : 0;
        const smPct = Math.min(100, Math.round(((g.sm_clock_mhz || 0) / 3100) * 100));
        return `<div class="card${g.offline ? ' card-offline' : ''}">
          <div class="space-between">
            <strong>GPU ${g.index} · ${esc(g.name)}</strong>
            ${g.offline
              ? `<span class="pill err" title="${esc(g.offline_error || 'Helper unreachable')}">offline</span>`
              : `<span class="pill ${g.temp_c >= 80 ? 'err' : g.temp_c >= 70 ? 'warn' : 'ok'}" title="Current: Gen${esc(g.pcie_gen || '?')} x${esc(g.pcie_width || '?')}${g.pcie_gen_max ? ` · Max: Gen${esc(g.pcie_gen_max)} x${esc(g.pcie_width_max || g.pcie_width || '?')}` : ''}">${g.temp_c}°C · PCIe Gen${esc(g.pcie_gen_max || g.pcie_gen || '?')} x${esc(g.pcie_width || g.pcie_width_max || '?')}</span>`}
          </div>
          <div class="grid-3 mt" style="gap:10px;">
            <div>
              <div class="space-between" style="font-size:10px;"><span class="muted">LOAD</span><span class="mono">${g.util_pct}%</span></div>
              <div class="slot-bar"><div class="slot-fill" style="width:${g.util_pct || 0}%"></div></div>
            </div>
            <div>
              <div class="space-between" style="font-size:10px;"><span class="muted">POWER</span><span class="mono">${(g.power_w || 0).toFixed(0)}/${(g.power_limit_w || 0).toFixed(0)}W</span></div>
              <div class="slot-bar"><div class="slot-fill" style="width:${pPct}%;background:var(--accent)"></div></div>
            </div>
            <div>
              <div class="space-between" style="font-size:10px;"><span class="muted">CLOCKS</span><span class="mono">${g.sm_clock_mhz}/${g.mem_clock_mhz}</span></div>
              <div class="slot-bar"><div class="slot-fill" style="width:${smPct}%;background:var(--green)"></div></div>
            </div>
          </div>
          <div class="space-between mt" style="font-size:11px;">
            <span class="muted">VRAM</span>
            <span class="mono">${(g.mem_used_mib / 1024).toFixed(1)} / ${(g.mem_total_mib / 1024).toFixed(1)} GiB (${(g.mem_free_mib / 1024).toFixed(1)} GiB free)</span>
          </div>
          <div class="slot-bar"><div class="slot-fill" style="width:${pct}%;background:var(--purple)"></div></div>
          ${Array.isArray(g.processes) && g.processes.length ? `<div class="gpu-procs">
            <div class="muted" style="font-size:10px;text-transform:uppercase;letter-spacing:0.06em;">VRAM Processes (${g.processes.length})</div>
            ${g.processes.map((p: any) => {
              const pName = String(p.name || 'process').split(/[\\/]/).pop() || String(p.name || 'process');
              const pRatio = g.mem_total_mib ? Math.min(100, Math.round(((p.used_mib || 0) / g.mem_total_mib) * 100)) : 0;
              const pMem = p.used_mib >= 1024 ? `${(p.used_mib / 1024).toFixed(1)} GiB` : `${p.used_mib || 0} MiB`;
              return `<div class="gpu-proc-row">
                <span class="gpu-proc-name" title="${esc(p.name || '')} (PID ${p.pid || '—'})">${esc(pName)} <span class="muted">(${p.pid || '—'})</span></span>
                <div class="gpu-proc-bar"><div class="gpu-proc-fill" style="width:${pRatio}%;"></div></div>
                <span class="gpu-proc-val">${esc(pMem)}</span>
              </div>`;
            }).join('')}
          </div>` : ''}
          <div class="hero-sub">UUID: ${esc(g.uuid || '—')} · Bus: ${esc(g.pci_address || '—')}</div>
        </div>`;
      }).join('')}</div>` : `<div class="card mt"><div class="card-title">GPU Telemetry</div><p class="muted" style="margin:0;">${esc(cur.gpu_error || 'No nvidia-smi GPU data detected. Run routeLLM telemetryagent on your GPU host and point telemetry.agent_url to it below.')}</p></div>`}

      <div class="grid-2 mt">
        <div class="card" data-card-key="electricity-cost">
          <div class="card-title"><span>Electricity Cost (${esc(this.sysRange)})</span><div class="row"><span class="pill ok">${esc(ps.currency || '$')}${(ps.total_cost || 0).toFixed(3)}</span><button class="btn sm" id="toggle-power-settings">⚙ Settings</button></div></div>
          <div class="row mb" style="gap:6px;flex-wrap:wrap;">
            ${['24h', '7d', '30d', '365d', 'all'].map((r) => `<button class="btn sm ${this.sysRange === r && !this.sysFrom ? 'primary' : ''}" data-sysrange="${r}">${r}</button>`).join('')}
            <input id="sys-from" type="date" value="${esc(this.sysFrom || rangeDates(this.sysRange)[0])}" title="Custom from date" />
            <input id="sys-to" type="date" value="${esc(this.sysTo || rangeDates(this.sysRange)[1])}" title="Custom to date" />
            <button class="btn sm" id="sys-apply-dates">Apply</button>
          </div>
          <div class="hero-value" style="color:var(--green)">${esc(ps.currency || '$')}${(ps.total_cost || 0).toFixed(2)}</div>
          <div class="hero-sub">${(ps.total_kwh || 0).toFixed(4)} kWh across ${ps.sample_count || 0} samples · tz=${esc(ps.timezone || 'UTC')}</div>
          ${(ps.by_gpu || []).length ? `<div class="mt" style="padding-top:8px;border-top:1px solid var(--border);">
            <div class="muted" style="font-size:10px;text-transform:uppercase;letter-spacing:0.06em;margin-bottom:4px;">Per-GPU Cost Breakdown</div>
            ${[...(ps.by_gpu || [])].sort((a: any, b: any) => (b.cost || 0) - (a.cost || 0)).map((g: any) => `<div class="space-between" style="font-size:12px;margin:3px 0;">
              <span>${esc(g.name || g.uuid)} <span class="muted">(avg ${Math.round(g.avg_power_w || 0)}W · ${(g.kwh || 0).toFixed(4)} kWh)</span></span>
              <strong class="mono">${esc(ps.currency || '$')}${(g.cost || 0).toFixed(4)}</strong>
            </div>`).join('')}
          </div>` : ''}
          <div class="mt">
            ${[...(ps.by_tier || [])].sort((a: any, b: any) => (b.cost || 0) - (a.cost || 0)).map((t: any) => `
              <div class="bar-row">
                <span>${esc(t.name)} <span class="muted">(${esc(ps.currency || '$')}${t.rate_per_kwh.toFixed(2)})</span></span>
                <div class="bar-track"><div class="bar-fill amber" style="width:${Math.round(((t.cost || 0) / maxTierCost) * 100)}%"></div></div>
                <span class="bar-val">${esc(ps.currency || '$')}${t.cost.toFixed(3)}</span>
              </div>`).join('') || '<p class="muted">No power samples yet.</p>'}
          </div>
        </div>

        ${this.showPowerSettings ? `
        <div class="card">
          <div class="card-title"><span>Electricity & TOU Tariff Settings</span><button class="btn sm" id="close-power-settings">Close</button></div>
          <form id="power-form">
            <div class="grid-3" style="gap:8px;">
              <div class="field"><label>Currency</label><input id="pw-cur" value="${esc(pc.currency || '$')}" /></div>
              <div class="field"><label>Flat Rate (/kWh)</label><input id="pw-flat" type="number" step="0.01" value="${pc.flat_rate_per_kwh ?? 0.18}" /></div>
              <div class="field"><label>Timezone (IANA)</label><input id="pw-tz" value="${esc(pc.timezone || 'America/Los_Angeles')}" /></div>
            </div>
            <label class="row mb"><input id="pw-tou-on" type="checkbox" ${pc.tou_enabled ? 'checked' : ''} /> Enable Time-of-Use (TOU) schedule</label>
            <div class="field mb">
              <label>GPUs Included in Electricity Cost (all selected = include future GPUs automatically)</label>
              <div class="row" style="flex-wrap:wrap;gap:10px;padding:8px;border:1px solid var(--border);border-radius:6px;">
                ${(() => {
                  const sel: string[] = Array.isArray(pc.included_gpus) ? pc.included_gpus : [];
                  const allSelected = sel.length === 0;
                  const knownList: any[] = Array.isArray(data.known_gpus) && data.known_gpus.length ? data.known_gpus : gpus;
                  if (!knownList.length) return `<span class="muted" style="font-size:11px;">No GPUs detected yet.</span>`;
                  return knownList.map((g: any) => {
                    const key = g.uuid || g.name;
                    const checked = allSelected || sel.includes(key) || sel.includes(g.name);
                    return `<label style="font-size:12px;"><input type="checkbox" data-pw-gpu="${esc(key)}" ${checked ? 'checked' : ''} /> ${esc(g.name || key)}</label>`;
                  }).join('');
                })()}
              </div>
            </div>
            <div class="tou-bar" title="Visual 24h TOU schedule">
              ${(this.touDraft || pc.tou_rates || []).slice(0, 4).map((tr: any) => {
                const dur = tr.end_hour > tr.start_hour ? tr.end_hour - tr.start_hour : (24 - tr.start_hour + tr.end_hour);
                const pct = Math.max(4, Math.round((dur / 24) * 100));
                const col = /off/i.test(tr.name) ? 'var(--green)' : /mid|part/i.test(tr.name) ? 'var(--yellow)' : 'var(--red)';
                return `<div class="tou-seg" style="width:${pct}%;background:${col};" title="${esc(tr.name)} (${tr.start_hour}:00-${tr.end_hour}:00 @ ${tr.rate_per_kwh})"></div>`;
              }).join('')}
            </div>
            <div class="mb">
              <div class="space-between mb"><span class="muted" style="font-size:11px;">TOU Windows (updates JSON below)</span><button class="btn sm" type="button" id="add-tou-row">+ Add Window</button></div>
              ${(this.touDraft || pc.tou_rates || []).map((tr: any, i: number) => `
              <div style="border:1px solid var(--border);border-radius:6px;padding:6px;margin-bottom:6px;">
                <div class="row" style="gap:6px;">
                  <input data-tou-idx="${i}" data-tou-k="name" value="${esc(tr.name || '')}" style="flex:1;min-width:110px;" placeholder="Tier name" />
                  <input data-tou-idx="${i}" data-tou-k="rate_per_kwh" type="number" step="0.001" value="${tr.rate_per_kwh ?? 0.31}" style="width:74px;" title="$/kWh" />
                  <input data-tou-idx="${i}" data-tou-k="start_hour" type="number" min="0" max="23" value="${tr.start_hour ?? 0}" style="width:52px;" title="Start hour" />
                  <span class="muted">→</span>
                  <input data-tou-idx="${i}" data-tou-k="end_hour" type="number" min="1" max="24" value="${tr.end_hour ?? 24}" style="width:52px;" title="End hour" />
                  <button class="btn sm danger" type="button" data-tou-del="${i}">×</button>
                </div>
                <div class="month-chips mt">
                  ${MONTH_LABELS.map((ml, mi) => {
                    const mn = mi + 1;
                    const active = Array.isArray(tr.months) && tr.months.includes(mn);
                    return `<button type="button" class="month-chip ${active ? 'on' : ''}" data-tou-month="${i}:${mn}">${ml}</button>`;
                  }).join('')}
                </div>
              </div>`).join('')}
            </div>
            <div class="field">
              <label>TOU Windows JSON (synced with visual editor above)</label>
              <textarea id="pw-tou-json" class="code-box" style="width:100%;min-height:90px;">${esc(JSON.stringify(this.touDraft || pc.tou_rates || [], null, 2))}</textarea>
            </div>
            <div class="grid-2" style="gap:8px;">
              <div class="field"><label>Telemetry Mode</label><select id="tel-mode">
                ${['disabled', 'local', 'http', 'mock'].map((m) => `<option value="${m}" ${(tel.mode || 'disabled') === m ? 'selected' : ''}>${m}</option>`).join('')}
              </select></div>
              <div class="field"><label>Telemetry Agent URL</label><input id="tel-url" value="${esc(tel.agent_url || '')}" placeholder="http://192.168.29.235:18035/telemetry" /></div>
            </div>
            <div class="field"><label>Telemetry Token Ref (env:TELEMETRY_TOKEN)</label><input id="tel-tok" value="${esc(tel.token_ref || '')}" placeholder="env:TELEMETRY_TOKEN" /></div>
            ${isAdmin ? `<div class="row"><button class="btn primary sm" type="submit">Save Power & Telemetry Settings</button><button class="btn sm" type="button" id="cancel-power-settings">Cancel</button></div>` : '<span class="muted">Admin role required to edit.</span>'}
          </form>
        </div>` : ''}
      </div>`;
  }

  private async viewRequests(): Promise<string> {
    const effLimit = this.reqLimit === -1 ? 500 : this.reqLimit;
    const offset = this.reqLimit === -1 ? 0 : this.reqPage * effLimit;
    const q = new URLSearchParams({ limit: String(effLimit), offset: String(offset) });
    if (this.reqSearch) q.set('q', this.reqSearch);
    const [autoFrom, autoTo] = rangeDates(this.reqRange);
    const effFrom = this.reqFrom || autoFrom;
    const effTo = this.reqTo || autoTo;
    if (this.reqFrom) q.set('from', new Date(this.reqFrom + 'T00:00:00Z').toISOString());
    else if (this.reqRange !== 'all') q.set('from', new Date(Date.now() - rangeMs(this.reqRange)).toISOString());
    if (this.reqTo) q.set('to', new Date(this.reqTo + 'T23:59:59Z').toISOString());
    const res = await api(`/api/v1/requests?${q.toString()}`);
    const total = Number(res.total || 0);
    const totalPages = this.reqLimit === -1 ? 1 : Math.max(1, Math.ceil(total / effLimit));
    const curPage = Math.min(this.reqPage, totalPages - 1);
    const allCols = ['resolved', 'model', 'endpoint', 'cache', 'ttft', 'decode', 'draft', 'experts'];
    return `
      <div class="space-between mb">
        <div class="row">
          <strong>Requests</strong>
          <span class="pill">${total} total</span>
        </div>
        <div class="row">
          ${['24h', '7d', '30d', '365d', 'all'].map((r) => `<button class="btn sm ${this.reqRange === r && !this.reqFrom ? 'primary' : ''}" data-reqrange="${r}">${r}</button>`).join('')}
          <input id="req-from" type="date" value="${esc(effFrom)}" title="From date" />
          <input id="req-to" type="date" value="${esc(effTo)}" title="To date" />
          <button class="btn sm" id="req-apply-dates">Apply</button>
        </div>
      </div>
      <div class="card">
        <div class="space-between mb">
          <div class="row">
            <input id="req-search" placeholder="Filter app, model, endpoint, alias, ID... (Enter)" value="${esc(this.reqSearch)}" style="min-width:260px;" title="Search by app name, requested model, resolved alias, upstream model, virtual model, endpoint ID, group, or request ID." />
            <button class="btn sm" id="req-filter-btn" title="Apply search filter">Filter</button>
            <button class="btn sm" id="req-clear-btn" title="Clear search filter">Clear</button>
          </div>
          <div class="row">
            <select id="req-limit-sel">
              <option value="20" ${this.reqLimit === 20 ? 'selected' : ''}>20</option>
              <option value="50" ${this.reqLimit === 50 ? 'selected' : ''}>50</option>
              <option value="100" ${this.reqLimit === 100 ? 'selected' : ''}>100</option>
              <option value="-1" ${this.reqLimit === -1 ? 'selected' : ''}>All (500)</option>
            </select>
            <button class="btn sm" id="col-picker-btn">Columns</button>
            <a class="btn sm" href="/api/v1/requests/export" target="_blank">CSV</a>
          </div>
        </div>
        ${this.showColPicker ? `<div class="row mb" style="padding:8px;border:1px solid var(--border);border-radius:6px;">
          <span class="muted" style="font-size:11px;">Visible columns:</span>
          ${allCols.map((c) => `<label style="font-size:11px;"><input type="checkbox" data-col-toggle="${c}" ${this.hiddenCols[c] ? '' : 'checked'} /> ${c}</label>`).join('')}
        </div>` : ''}
        ${this.renderRequestTable(res.items || [], true)}
        ${totalPages > 1 ? `
        <div class="space-between mt">
          <span class="muted mono" style="font-size:11px;">Page ${curPage + 1} of ${totalPages}</span>
          <div class="row">
            <button class="btn sm" id="req-prev" ${curPage <= 0 ? 'disabled' : ''}>← Prev</button>
            <button class="btn sm" id="req-next" ${curPage >= totalPages - 1 ? 'disabled' : ''}>Next →</button>
          </div>
        </div>` : ''}
      </div>`;
  }

  private renderRequestTable(items: any[], clickable = false): string {
    if (!items.length) return `<p class="muted">No requests recorded yet.</p>`;
    for (const r of items) {
      if (r && r.id) this.renderedReqById.set(String(r.id), r);
    }
    const show = (c: string) => !clickable || !this.hiddenCols[c];
    return `<div class="table-wrap"><table>
      <thead><tr>
        <th>Date</th><th>Time</th><th>App</th><th>Requested</th>
        ${show('resolved') ? '<th>Resolved</th>' : ''}
        ${show('model') ? '<th>Model</th>' : ''}
        ${show('endpoint') ? '<th>Endpoint</th>' : ''}
        <th>Status</th><th class="num">Dur</th><th class="num">Prompt</th>
        ${show('cache') ? '<th class="num">Cache</th>' : ''}
        ${show('ttft') ? '<th class="num">TTFT</th>' : ''}
        <th class="num">Output</th>
        ${show('decode') ? '<th class="num">Decode t/s</th>' : ''}
        ${show('draft') ? '<th class="num">Draft</th>' : ''}
        ${show('experts') ? '<th class="num">Experts</th>' : ''}
      </tr></thead>
      <tbody>${items.map((r) => {
        const cls = r.status_code >= 500 ? 'err' : r.status_code >= 400 ? 'warn' : r.status_code >= 200 ? 'ok' : '';
        const cachePct = r.input_tokens && r.cached_tokens != null ? `${Math.round((r.cached_tokens / r.input_tokens) * 100)}%` : '—';
        return `<tr ${clickable ? `data-req-id="${esc(r.id)}" style="cursor:pointer;"` : ''}>
          <td>${esc(shortDate(r.started_at))}</td>
          <td>${esc(shortTime(r.started_at))}</td>
          <td>${esc(r.app_name || '—')}</td>
          <td>${esc(r.public_model)}</td>
          ${show('resolved') ? `<td>${esc(r.resolved_alias || '—')}</td>` : ''}
          ${show('model') ? `<td>${esc(r.upstream_model || '—')}</td>` : ''}
          ${show('endpoint') ? `<td>${esc(r.endpoint_id || '—')}</td>` : ''}
          <td><span class="pill ${cls}">${r.status_code || r.state}</span></td>
          <td class="num">${(r.total_ms / 1000).toFixed(2)}s</td>
          <td class="num">${r.input_tokens != null ? r.input_tokens.toLocaleString() : '—'}</td>
          ${show('cache') ? `<td class="num">${cachePct}</td>` : ''}
          ${show('ttft') ? `<td class="num">${r.ttft_router_ms != null ? `${(r.ttft_router_ms / 1000).toFixed(2)}s` : '—'}</td>` : ''}
          <td class="num">${r.output_tokens != null ? r.output_tokens.toLocaleString() : '—'}</td>
          ${show('decode') ? `<td class="num">${r.decode_tps != null ? r.decode_tps.toFixed(1) : '—'}</td>` : ''}
          ${show('draft') ? `<td class="num">${r.draft_acceptance != null ? `${Math.round(r.draft_acceptance * 100)}%` : '—'}</td>` : ''}
          ${show('experts') ? `<td class="num">${r.expert_vram_pct != null ? `${r.expert_vram_pct.toFixed(1)}%` : '—'}</td>` : ''}
        </tr>`;
      }).join('')}</tbody>
    </table></div>`;
  }

  private async viewStats(): Promise<string> {
    const sq = new URLSearchParams({ range: this.statsRange });
    if (this.statsFrom) sq.set('from', new Date(this.statsFrom + 'T00:00:00Z').toISOString());
    if (this.statsTo) sq.set('to', new Date(this.statsTo + 'T23:59:59Z').toISOString());
    const st = await api(`/api/v1/stats?${sq.toString()}`);
    const cur = st.currency || '$';
    const elec = Number(st.electricity_cost || 0);
    const kwh = Number(st.electricity_kwh || 0);
    const sav = Number(st.estimated_cost_usd || 0);
    const net = Number(st.net_savings ?? (sav - elec));
    const maxApp = Math.max(1, ...(st.by_app || []).map((x: any) => x.input_tokens + x.output_tokens));
    const maxVirt = Math.max(1, ...(st.by_virtual_model || []).map((x: any) => x.input_tokens + x.output_tokens));
    const maxAlias = Math.max(1, ...(st.by_alias || []).map((x: any) => x.input_tokens + x.output_tokens));
    const maxEP = Math.max(1, ...(st.by_endpoint || []).map((x: any) => x.input_tokens + x.output_tokens));
    const maxMod = Math.max(1, ...(st.by_model || []).map((x: any) => x.input_tokens + x.output_tokens));
    const barCard = (title: string, rows: any[], maxVal: number, fillCls = '') => `
      <div class="card">
        <div class="card-title">${title}</div>
        ${rows.map((g: any) => {
          const tot = g.input_tokens + g.output_tokens;
          return `<div class="bar-row"><span>${esc(g.key)} <span class="muted">(${g.requests})</span></span><div class="bar-track"><div class="bar-fill ${fillCls}" style="width:${Math.round((tot / maxVal) * 100)}%"></div></div><span class="bar-val">${fmtTok(tot)}</span></div>`;
        }).join('') || '<p class="muted">No data yet.</p>'}
      </div>`;
    return `
      <div class="space-between mb">
        <div class="row">
          ${['24h', '7d', '30d', '365d', 'all'].map((r) => `<button class="btn sm ${this.statsRange === r && !this.statsFrom ? 'primary' : ''}" data-range="${r}">${r}</button>`).join('')}
          <input id="st-from" type="date" value="${esc(this.statsFrom || rangeDates(this.statsRange)[0])}" title="Custom from date" />
          <input id="st-to" type="date" value="${esc(this.statsTo || rangeDates(this.statsRange)[1])}" title="Custom to date" />
          <button class="btn sm" id="st-apply-dates">Apply</button>
        </div>
        <span class="pill">unknown usage rows: ${st.unknown_usage_count || 0}</span>
      </div>
      <div class="grid-3">
        <div class="card">
          <div class="card-title"><span>Total Tokens</span><span class="pill">${(st.time_series || []).length} pts</span></div>
          <div class="hero-value">${fmtTok((st.input_tokens || 0) + (st.output_tokens || 0))}</div>
          <div class="hero-sub">in ${fmtTok(st.input_tokens || 0)} · out ${fmtTok(st.output_tokens || 0)} · cached ${fmtTok(st.cached_tokens || 0)}</div>
          ${sparklineSVG((st.time_series || []).map((b: any) => (b.input_tokens || 0) + (b.output_tokens || 0)), 'var(--accent)', 64, (st.time_series || []).map((b: any) => b.bucket))}
        </div>
        <div class="card">
          <div class="card-title"><span>Requests</span><span class="pill">${st.total_requests || 0} req</span></div>
          <div class="hero-value">${st.total_requests || 0}</div>
          <div class="hero-sub">ok ${st.success_count || 0} · err ${st.error_count || 0} · cancel ${st.canceled_count || 0} · interrupted ${st.interrupted_count || 0}</div>
          ${sparklineSVG((st.time_series || []).map((b: any) => b.requests || 0), 'var(--green)', 64, (st.time_series || []).map((b: any) => b.bucket))}
        </div>
        <div class="card">
          <div class="card-title">Estimated Cost Savings</div>
          <div class="space-between" style="font-size:13px;">
            <span class="muted">API Savings (per-model)</span><strong class="mono" style="color:var(--green)">${esc(cur)}${sav.toFixed(2)}</strong>
          </div>
          ${[...(st.savings_by_endpoint || [])].sort((a: any, b: any) => (b.savings_usd || 0) - (a.savings_usd || 0)).map((ep: any) => `
          <div class="space-between" style="font-size:11px;margin-top:2px;padding-left:10px;gap:8px;">
            <span class="muted">↳ ${esc(ep.key)} (${fmtTok((ep.input_tokens || 0) + (ep.output_tokens || 0))} tok · avg ${esc(cur)}${Number(ep.price_in_per_mtok || 0).toFixed(2)}/${esc(cur)}${Number(ep.price_out_per_mtok || 0).toFixed(2)}/1M)</span><span class="mono">${esc(cur)}${Number(ep.savings_usd || 0).toFixed(3)}</span>
          </div>`).join('')}
          <div class="space-between" style="font-size:13px;margin-top:6px;">
            <span class="muted">Electricity (${kwh.toFixed(3)} kWh)</span><strong class="mono" style="color:var(--yellow)">${esc(cur)}${elec.toFixed(2)}</strong>
          </div>
          <div class="space-between" style="font-size:14px;margin-top:6px;padding-top:6px;border-top:1px solid var(--border);">
            <span>Net Savings</span><strong class="mono" style="color:${net >= 0 ? 'var(--green)' : 'var(--red)'}">${esc(cur)}${net.toFixed(2)}</strong>
          </div>
        </div>
      </div>
      <div class="grid-2 mt">
        ${barCard('Token Usage per Application', st.by_app || [], maxApp)}
        ${barCard('Token Usage per Endpoint', st.by_endpoint || [], maxEP, 'amber')}
      </div>
      <div class="grid-2 mt">
        ${barCard('Token Usage per Virtual Model (LLM:*)', st.by_virtual_model || [], maxVirt, 'amber')}
        ${barCard('Token Usage per Real Alias / Model (3090:*, 5060ti:*)', st.by_alias || [], maxAlias)}
      </div>
      <div class="mt">
        ${barCard('Token Usage per Model (Upstream)', st.by_model || [], maxMod, 'amber')}
      </div>
      <div class="card mt">
        <div class="card-title">Latency & Throughput Percentiles</div>
        <div class="row mono" style="gap:24px;">
          <span>Duration p50/p95/p99: ${Math.round(st.duration_p50_ms || 0)} / ${Math.round(st.duration_p95_ms || 0)} / ${Math.round(st.duration_p99_ms || 0)} ms</span>
          <span>TTFT p50/p95/p99: ${st.ttft_p50_ms != null ? `${Math.round(st.ttft_p50_ms)} / ${Math.round(st.ttft_p95_ms)} / ${Math.round(st.ttft_p99_ms)} ms` : '—'}</span>
        </div>
      </div>`;
  }

  private async viewApps(): Promise<string> {
    const res = await api('/api/v1/apps');
    const apps: any[] = res.items || [];
    const credLists = await Promise.all(apps.map((a) => api(`/api/v1/apps/${a.id}/credentials`).catch(() => ({ items: [] }))));
    return `
      ${this.lastCreatedKey ? `<div class="toast"><strong>Copy this API key now (shown once only):</strong> <code>${esc(this.lastCreatedKey)}</code></div>` : ''}
      <div class="card mb">
        <div class="card-title">Create App (optional: set an existing API key immediately)</div>
        <form id="app-form" class="row">
          <input id="app-name" placeholder="e.g. Hermes, Home Assistant" required title="Display name for this client application (shown in requests, stats, and rule selectors)." />
          <input id="app-allowed" placeholder="Allowed models (* or comma list)" value="*" style="min-width:220px" title="Comma-separated list of models/aliases/virtual models this app can call, or * for all." />
          <input id="app-key" type="password" placeholder="Optional existing API key" style="min-width:200px" title="Optional: import an existing API key instead of generating a new random one." />
          <input id="app-rpm" type="number" min="0" placeholder="RPM (0=∞)" title="Requests per minute limit for this app (0 = unlimited)." style="width:105px" />
          <input id="app-tpm" type="number" min="0" placeholder="TPM (0=∞)" title="Tokens per minute limit for this app (0 = unlimited)." style="width:105px" />
          <input id="app-daily" type="number" min="0" placeholder="Daily tok (0=∞)" title="Maximum total tokens per day for this app (0 = unlimited)." style="width:125px" />
          <input id="app-exp" type="number" placeholder="Expiry days (0=never)" title="Number of days until the initial API key expires (0 = never expires)." style="width:140px" />
          <button class="btn primary sm" type="submit" title="Create this app and issue its initial API key.">Add App</button>
        </form>
      </div>
      <div class="card">
        <div class="space-between mb">
          <strong>Apps & Credentials (${apps.length})</strong>
          <div class="row">
            <input id="app-search" placeholder="Search app, ID, model, key..." value="${esc(this.appSearch)}" style="min-width:220px;" />
            <label class="muted" style="font-size:11px;"><input id="toggle-revoked" type="checkbox" ${this.showRevoked ? 'checked' : ''} /> Show revoked keys</label>
          </div>
        </div>
        <div class="table-wrap"><table>
          <thead><tr><th>App</th><th>Allowed Models</th><th>Keys</th><th>Actions</th></tr></thead>
          <tbody>${apps.map((a, i) => {
            const allCreds: any[] = credLists[i]?.items || [];
            const q = this.appSearch.trim().toLowerCase();
            if (q) {
              const hay = [a.name, a.id, ...(a.allowed_models || []), ...allCreds.map((c: any) => c.prefix || '')].join(' ').toLowerCase();
              if (!hay.includes(q)) return '';
            }
            const creds = this.showRevoked ? allCreds : allCreds.filter((c) => !c.revoked_at);
            const isEd = this.editingApp && this.editingApp.id === a.id;
            return `<tr>
              <td><strong>${esc(a.name)}</strong><div class="muted">${esc(a.id)}${(a.rpm_limit || a.tpm_limit || a.daily_token_limit) ? ` · limits: ${a.rpm_limit || '∞'} rpm / ${a.tpm_limit || '∞'} tpm / ${a.daily_token_limit || '∞'} day` : ''}</div></td>
              <td>${esc((a.allowed_models || []).join(', '))}</td>
              <td>${creds.map((c) => {
                const shown = this.revealedKeys[c.id];
                const canShow = !c.revoked_at && this.user?.role === 'admin';
                const eyeBtn = canShow
                  ? `<button class="btn sm" data-reveal="${c.id}" style="${c.has_reveal ? '' : 'opacity:0.45;'}" title="${c.has_reveal ? (shown ? 'Hide key' : 'Reveal key') : 'Legacy key created before v0.2.2 — rotate/re-import to enable reveal'}">${shown ? '🙈' : '👁'}</button>`
                  : '';
                const copyBtn = canShow
                  ? `<button class="btn sm" data-copy-cred="${c.id}" style="${c.has_reveal ? '' : 'opacity:0.45;'}" title="Copy API key">📋</button>`
                  : '';
                return `<div class="row" style="margin:2px 0;">
                  <code>${esc(shown || c.prefix)}</code>
                  ${eyeBtn}${copyBtn}
                  ${c.revoked_at ? '<span class="pill err">revoked</span>' : `<button class="btn sm" data-revoke="${c.id}">Revoke</button>`}
                  <button class="btn sm danger" data-del-cred="${c.id}" title="Permanently delete key">Delete</button>
                </div>`;
              }).join('') || '—'}</td>
              <td><div class="row">
                <button class="btn sm" data-edit-app="${a.id}">Edit</button>
                <button class="btn sm" data-newkey="${a.id}">Generate Key</button>
                <button class="btn sm danger" data-del-app="${a.id}" data-del-app-name="${esc(a.name)}">Delete App</button>
              </div></td>
            </tr>${isEd ? `<tr class="inline-edit-row"><td colspan="4">
              <form id="edit-app-form">
                <div class="grid-2">
                  <div class="field"><label>Allowed Models (* or comma-separated)</label><input id="ea-allowed" value="${esc((this.editingApp.allowed_models || ['*']).join(', '))}" placeholder="* or comma-separated models" title="Comma-separated models/aliases/virtual models this app may call, or * for all." /></div>
                  <div class="field"><label>Requests / Minute (RPM, 0 = unlimited)</label><input id="ea-rpm" type="number" min="0" value="${this.editingApp.rpm_limit || 0}" title="Max requests per minute allowed for this app (0 = unlimited)." /></div>
                  <div class="field"><label>Tokens / Minute (TPM, 0 = unlimited)</label><input id="ea-tpm" type="number" min="0" value="${this.editingApp.tpm_limit || 0}" title="Max tokens per minute allowed for this app (0 = unlimited)." /></div>
                  <div class="field"><label>Daily Token Limit (0 = unlimited)</label><input id="ea-daily" type="number" min="0" value="${this.editingApp.daily_token_limit || 0}" title="Max total tokens per day allowed for this app (0 = unlimited)." /></div>
                </div>
                <div class="row mt">
                  <label title="Uncheck to temporarily disable all API keys belonging to this app."><input id="ea-enabled" type="checkbox" ${this.editingApp.enabled !== false ? 'checked' : ''} /> Enabled</label>
                  <button class="btn primary sm" type="submit">Save App</button>
                  <button class="btn sm" type="button" id="ea-cancel">Cancel</button>
                </div>
              </form>
            </td></tr>` : ''}`;
          }).join('') || '<tr><td colspan="4" class="muted">No apps configured yet.</td></tr>'}</tbody>
        </table></div>
      </div>`;
  }

  private async saveSnapshot(snap: any, note: string, rename?: { kind: string; old_key: string; new_key: string }) {
    const payload: any = { expected_version: snap.version, note, snapshot: snap };
    if (rename && rename.old_key && rename.new_key && rename.old_key !== rename.new_key) {
      payload.rename = rename;
    }
    const saved = await api('/api/v1/config', {
      method: 'PUT',
      body: JSON.stringify(payload),
    });
    this.cachedSnap = saved;
    this.configVersion = saved.version;
    this.configDraft = JSON.stringify(saved, null, 2);
    return saved;
  }

  private async viewEndpoints(): Promise<string> {
    const [snap, hres] = await Promise.all([
      api('/api/v1/config'),
      api('/api/v1/endpoints/health').catch(() => ({ items: [] })),
    ]);
    const healthMap: Record<string, any> = {};
    for (const h of hres.items || []) healthMap[h.id] = h;
    this.cachedSnap = snap;
    const isAdmin = this.user?.role === 'admin';
    const eps: any[] = snap.endpoints || [];
    const mods: any[] = snap.models || [];
    const groups: any[] = snap.groups || [];
    const ee = this.editingEndpoint;
    const em = this.editingModel;

    return `
      ${isAdmin ? `
      <div class="space-between mb">
        <strong>Concurrency Groups (${groups.length})</strong>
        <button class="btn primary sm" id="new-group-btn">+ Add Group</button>
      </div>
      ${(() => {
        const buildGroupForm = (g: any) => `<div class="muted mb" style="font-size:11.5px;padding:7px 10px;border-left:3px solid var(--accent);background:var(--bg);border-radius:4px;"><strong>Concurrency Group:</strong> Controls how many simultaneous requests can run on the endpoints assigned to it, plus queueing and circuit-breaker behavior. <em>Example:</em> Set <code>rtx3090</code> to capacity <code>1</code> so your 3090 processes one request at a time and queues or overflows the rest.</div><form id="group-form" class="grid-3">
          <div class="field"><label>ID</label><input id="g-id" required value="${esc(g.id || '')}" placeholder="embed" title="Unique short identifier referenced by endpoints (e.g. rtx3090, rtx5060Ti, embed)." /></div>
          <div class="field"><label>Name</label><input id="g-name" required value="${esc(g.name || '')}" title="Human-friendly name shown on dashboards and rule selectors." /></div>
          <div class="field"><label>Capacity (slots)</label><input id="g-cap" type="number" min="1" value="${g.capacity ?? 1}" title="Maximum number of in-flight requests allowed at once on this group." /></div>
          <div class="field"><label>Max Queue Global</label><input id="g-qglob" type="number" value="${g.max_queue_global ?? 32}" title="Maximum total requests waiting in queue across all apps before returning 503." /></div>
          <div class="field"><label>Max Queue Per App</label><input id="g-qapp" type="number" value="${g.max_queue_per_app ?? 16}" title="Maximum queued requests allowed from any single app." /></div>
          <div class="field"><label>Queue Policy</label><select id="g-pol" title="Ordering used when releasing queued requests: FIFO or weighted fairness across apps.">
            <option value="fifo" ${(g.queue_policy || 'fifo') === 'fifo' ? 'selected' : ''}>fifo</option>
            <option value="weighted" ${g.queue_policy === 'weighted' ? 'selected' : ''}>weighted (fairness)</option>
          </select></div>
          <div class="field"><label>Circuit Fail Threshold</label><input id="g-cf" type="number" value="${g.circuit_fail_threshold ?? 3}" title="Consecutive upstream failures required to open the circuit breaker and trigger failover." /></div>
          <div class="field"><label>Circuit Cooldown (sec)</label><input id="g-cc" type="number" value="${g.circuit_cooldown_sec ?? 20}" title="Seconds to keep the circuit breaker open before probing the backend again." /></div>
          <div class="row" style="align-items:flex-end;padding-bottom:10px;">
            <button class="btn primary sm" type="submit">Save Group</button>
            ${groups.some((x: any) => x.id === g.id) ? `<button class="btn sm" type="button" id="dup-group-btn">Duplicate</button>` : ''}
            <button class="btn sm" type="button" id="g-cancel">Cancel</button>
          </div>
        </form>`;
        return `${this.editingGroup && !groups.some((x: any) => x.id === this.editingGroup.id) ? `<div class="card mb"><div class="card-title"><span>Add Group</span></div>${buildGroupForm(this.editingGroup)}</div>` : ''}
      <div class="card mb">
        <div class="table-wrap"><table>
          <thead><tr><th>ID</th><th>Name</th><th>Capacity</th><th>Queue (Global/App)</th><th>Policy</th><th>Circuit (Fail/Cooldown)</th><th>Actions</th></tr></thead>
          <tbody>${groups.map((g: any) => {
            const isEd = this.editingGroup && this.editingGroup.id === g.id;
            return `<tr>
              <td><code>${esc(g.id)}</code></td><td>${esc(g.name)}</td><td>${g.capacity}</td>
              <td>${g.max_queue_global} / ${g.max_queue_per_app}</td><td>${esc(g.queue_policy || 'fifo')}</td>
              <td>${g.circuit_fail_threshold} / ${g.circuit_cooldown_sec}s</td>
              <td><div class="row"><button class="btn sm" data-edit-group="${esc(g.id)}">Edit</button> <button class="btn sm danger" data-del-group="${esc(g.id)}">Delete</button></div></td>
            </tr>${isEd ? `<tr class="inline-edit-row"><td colspan="7">${buildGroupForm(this.editingGroup)}</td></tr>` : ''}`;
          }).join('')}</tbody>
        </table></div>
      </div>`;
      })()}` : ''}
      <div class="space-between mb">
        <strong>Endpoints (${eps.length})</strong>
        <div class="row">
          ${isAdmin ? `<button class="btn sm" id="ep-check-all-btn">Check All Health</button>` : ''}
          ${isAdmin ? `<button class="btn primary sm" id="new-ep-btn">+ Add Endpoint</button>` : ''}
        </div>
      </div>
      ${(() => {
        const buildEpForm = (item: any) => `<div class="muted mb" style="font-size:11.5px;padding:7px 10px;border-left:3px solid var(--accent);background:var(--bg);border-radius:4px;"><strong>Endpoint:</strong> A backend inference server URL and API adapter assigned to a concurrency group. <em>Example:</em> Point <code>strata</code> at <code>http://192.168.29.235:18020/v1</code> using the OpenAI Compatible adapter in group <code>rtx3090</code>.</div><form id="ep-form" class="grid-3">
          <div class="field"><label>ID</label><input id="ep-id" required value="${esc(item.id || '')}" placeholder="ep-custom" title="Unique endpoint ID referenced by Endpoint Models and logs." /></div>
          <div class="field"><label>Name</label><input id="ep-name" required value="${esc(item.name || '')}" placeholder="My Backend" title="Friendly display name shown in dashboards and alerts." /></div>
          <div class="field"><label>Base URL</label><input id="ep-url" required value="${esc(item.base_url || '')}" placeholder="http://192.168.29.235:18020/v1" title="Base HTTP URL of the backend inference server (include /v1 for OpenAI-compatible servers)." /></div>
          <div class="field"><label>Type / Adapter</label><select id="ep-adapter" title="Protocol adapter used to proxy requests to this backend.">
            <option value="openai" ${!['embedding', 'rerank', 'passthrough'].includes(item.adapter) ? 'selected' : ''}>OpenAI Compatible</option>
            <option value="embedding" ${item.adapter === 'embedding' ? 'selected' : ''}>Embedding (llama.cpp / OpenAI)</option>
            <option value="rerank" ${item.adapter === 'rerank' ? 'selected' : ''}>Rerank (Hindsight / TEI)</option>
            <option value="passthrough" ${item.adapter === 'passthrough' ? 'selected' : ''}>Passthrough (decisions / custom)</option>
          </select></div>
          <div class="field"><label>Concurrency Group</label><select id="ep-group" title="Concurrency group that limits slots, queueing, and circuit breaking for this endpoint.">${groups.map((g) => `<option value="${esc(g.id)}" ${item.group_id === g.id ? 'selected' : ''}>${esc(g.id)} (${g.capacity})</option>`).join('')}</select></div>
          <div class="field"><label>API Key (saved encrypted in DB — optional)</label><input id="ep-apikey" type="password" value="" placeholder="${item.has_api_key ? '•••••••• (saved; enter new to replace)' : 'Paste upstream API key here'}" title="Upstream bearer API key stored encrypted in SQLite (never returned in plaintext)." /></div>
          <div class="field"><label>API Key Ref fallback (env:VAR or file:/path)</label><input id="ep-keyref" value="${esc(item.api_key_ref || '')}" placeholder="optional fallback" title="Optional env:VAR or file:/path fallback if no inline encrypted API key is saved." /></div>
          <div class="field" id="ep-vram-wrap" style="${item.require_vram_to_wake ? '' : 'display:none;'}"><label>Min Free VRAM MiB (wake guard)</label><input id="ep-vram" type="number" value="${item.min_free_vram_mib ?? 15360}" title="Minimum free GPU VRAM (MiB) required before waking this secondary endpoint." /></div>
          <div class="field" id="ep-hc-min-wrap" style="${item.health_check_enabled ? '' : 'display:none;'}"><label>Health Check Interval (min)</label><input id="ep-hc-min" type="number" min="1" value="${item.health_check_min || 5}" title="How often (in minutes) routeLLM probes this endpoint's health URL." /></div>
          <div class="field" id="ep-unload-path-wrap" style="${item.supports_unload ? '' : 'display:none;'}"><label>Unload Path</label><input id="ep-unload-path" value="${esc(item.unload_path || '')}" placeholder="/v1/unload" /></div>
          <div class="field" id="ep-unload-sec-wrap" style="${item.supports_unload ? '' : 'display:none;'}"><label>Unload Idle Time (sec)</label><input id="ep-unload-sec" type="number" min="0" value="${item.unload_idle_sec ?? 0}" placeholder="e.g. 300" /></div>
          <div class="row" style="align-items:flex-end;padding-bottom:10px;grid-column:1 / -1;">
            <label><input id="ep-enabled" type="checkbox" ${item.enabled !== false ? 'checked' : ''} /> Enabled</label>
            <label><input id="ep-hc-enabled" type="checkbox" ${item.health_check_enabled ? 'checked' : ''} /> Health Check (alive alert)</label>
            <label><input id="ep-req-vram" type="checkbox" ${item.require_vram_to_wake ? 'checked' : ''} /> Require VRAM</label>
            <label><input id="ep-unload" type="checkbox" ${item.supports_unload ? 'checked' : ''} /> Unload</label>
            <label id="ep-keyless-wrap" style="${item.adapter === 'rerank' ? '' : 'display:none;'}" title="Allow keyless POST /rerank from private LAN IPs (e.g. Hindsight TEI)"><input id="ep-keyless" type="checkbox" ${item.allow_keyless_lan ? 'checked' : ''} /> Keyless LAN (rerank)</label>
          </div>
          <div class="row" style="grid-column:1 / -1;">
            <button class="btn primary sm" type="submit">Save Endpoint</button>
            ${!item._isNew && eps.some((x: any) => x.id === item.id) ? `<button class="btn sm" type="button" id="dup-ep-btn">Duplicate</button>` : ''}
            <button class="btn sm" type="button" id="cancel-ep-btn">Cancel</button>
          </div>
        </form>`;
        return `${ee && ee._isNew ? `<div class="card mb"><div class="card-title"><span>Add Endpoint</span></div>${buildEpForm(ee)}</div>` : ''}
      <div class="grid-2">
        ${eps.map((ep: any) => {
          const isEd = ee && !ee._isNew && ee.id === ep.id;
          return `<div class="card">
            <div class="space-between">
              <strong>${esc(ep.name)}</strong>
              <div class="row">
                ${ep.health_check_enabled ? (() => {
                  const hs = healthMap[ep.id];
                  if (!hs) return `<span class="pill">unchecked</span>`;
                  return hs.up
                    ? `<span class="pill ok" title="Checked ${esc(hs.checked_at)}">UP · ${hs.latency_ms}ms</span>`
                    : `<span class="pill err" title="${esc(hs.error || 'down')} (${esc(hs.checked_at)})">DOWN</span>`;
                })() : ''}
                <span class="pill ${ep.enabled ? 'ok' : 'err'}">${ep.enabled ? 'enabled' : 'disabled'}</span>
                <span class="pill">${esc(ep.adapter)}</span>
              </div>
            </div>
            <div class="hero-sub mt">ID: ${esc(ep.id)} · Base URL: ${esc(ep.base_url)}</div>
            <div class="hero-sub">Group: ${esc(ep.group_id)} · Key: ${ep.has_api_key ? '<span class="pill ok">saved (encrypted)</span>' : esc(ep.api_key_ref || 'none')} · VRAM guard: ${ep.require_vram_to_wake ? `on (${ep.min_free_vram_mib || 15360} MiB)` : 'off'} · Check: ${ep.health_check_enabled ? `every ${ep.health_check_min || 5}m` : 'off'}${ep.supports_unload && ep.unload_idle_sec ? ` · Unload: ${ep.unload_idle_sec}s` : ''}</div>
            <div class="row mt">
              ${ep.supports_unload ? `<button class="btn sm danger" data-unload="${esc(ep.id)}">Unload</button>` : ''}
              ${isAdmin ? `<button class="btn sm" data-edit-ep="${esc(ep.id)}">Edit</button>` : ''}
              ${isAdmin ? `<button class="btn sm danger" data-del-ep="${esc(ep.id)}">Delete</button>` : ''}
            </div>
          </div>${isEd ? `<div class="card" style="grid-column:1 / -1;background:var(--surface-2);"><div class="card-title"><span>Edit Endpoint: ${esc(ep.id)}</span></div>${buildEpForm(ee)}</div>` : ''}`;
        }).join('')}
      </div>`;
      })()}
      ${this.discoverResult ? `<div class="card mt"><div class="card-title">Read-only Discovery Preview</div><div class="code-box">${esc(JSON.stringify(this.discoverResult, null, 2))}</div></div>` : ''}`;
  }

  private async viewAliases(): Promise<string> {
    const snap = await api('/api/v1/config');
    this.cachedSnap = snap;
    const isAdmin = this.user?.role === 'admin';
    const eps: any[] = snap.endpoints || [];
    const mods: any[] = snap.models || [];
    const aliases: any[] = snap.aliases || [];
    const virtuals: any[] = snap.virtual_models || [];
    const em = this.editingModel;
    const ev = this.editingVirtual;
    const ea = this.editingAlias;

    return `
      <div class="space-between mb">
        <strong>Endpoint Models (${mods.length})</strong>
        ${isAdmin ? `<button class="btn primary sm" id="new-mod-btn">+ Add Model</button>` : ''}
      </div>
      ${(() => {
        const buildModForm = (m: any) => {
          const trackCosts = m.track_costs ?? (Number(m.price_in_per_mtok || 0) > 0 || Number(m.price_out_per_mtok || 0) > 0 || Boolean(m.openrouter_model));
          const orNote = m.openrouter_last_error
            ? `<div style="font-size:10.5px;color:var(--red);margin-top:2px;">${esc(m.openrouter_last_error)}</div>`
            : (m.openrouter_last_synced_at ? `<div class="muted" style="font-size:10.5px;margin-top:2px;">Last synced: ${esc(shortDate(m.openrouter_last_synced_at))} ${esc(shortTime(m.openrouter_last_synced_at))}</div>` : '');
          return `<div class="muted mb" style="font-size:11.5px;padding:7px 10px;border-left:3px solid var(--accent);background:var(--bg);border-radius:4px;"><strong>Endpoint Model:</strong> Maps a real upstream model served by an endpoint along with its context window, capabilities, and optional pricing. <em>Example:</em> Register <code>qwen3.8-flash-next</code> on endpoint <code>strata</code> with 262k context, vision + tools enabled, and $/1M rates for API savings.</div><form id="mod-form" class="grid-3">
          <div class="field"><label>ID</label><input id="mod-id" required value="${esc(m.id || '')}" title="Unique model ID referenced by Aliases (e.g. strata, basalt, embed)." /></div>
          <div class="field"><label>Endpoint</label><select id="mod-ep" title="Backend endpoint serving this upstream model.">${eps.map((e) => `<option value="${esc(e.id)}" ${m.endpoint_id === e.id ? 'selected' : ''}>${esc(e.id)}</option>`).join('')}</select></div>
          <div class="field"><label>Upstream Model ID (select or type)</label><input id="mod-up" list="mod-up-list" required value="${esc(m.upstream_model || '')}" placeholder="Detect or type model ID" title="Exact model name expected by the upstream backend API." /><datalist id="mod-up-list">${this.detectedModels.map((dm) => `<option value="${esc(dm.id)}"></option>`).join('')}</datalist></div>
          <div class="field"><label>Display Name</label><input id="mod-disp" value="${esc(m.display_name || '')}" title="Human-friendly label shown in dropdowns and tables." /></div>
          <div class="field"><label>Context Window</label><input id="mod-ctx" type="number" required value="${m.context_window ?? 262144}" title="Maximum total context length (input + output tokens) supported by this model." /></div>
          <div class="field"><label>Max Output Tokens</label><input id="mod-out" type="number" required value="${m.max_output_tokens ?? 32768}" title="Maximum output tokens the model can generate in a single response." /></div>
          <div class="field" style="justify-content:center;"><label style="display:flex;align-items:center;gap:6px;cursor:pointer;" title="Enable cost tracking for API savings and spend rules using OpenRouter auto-sync or manual $/1M rates."><input id="mod-track-costs" type="checkbox" ${trackCosts ? 'checked' : ''} /> Track Costs</label></div>
          <div class="field" style="justify-content:center;"><label style="display:flex;align-items:center;gap:6px;cursor:pointer;" title="Enable monthly billing cycle tracking (typically for paid cloud models)."><input id="mod-bc-en" type="checkbox" ${m.billing_cycle_enabled ? 'checked' : ''} /> Enable Billing Cycle (cloud models)</label></div>
          <div></div>
          <div class="field mod-cost-field" style="grid-column:span 2;${trackCosts ? '' : 'display:none;'}"><label>OpenRouter Model or URL (optional)</label><div class="row" style="gap:6px;"><input id="mod-or-model" style="flex:1;" value="${esc(m.openrouter_model || '')}" placeholder="qwen/qwen4-35b-a3b or https://openrouter.ai/qwen/qwen4-35b-a3b" title="Enter an OpenRouter model ID or URL to automatically pull input/output pricing. Leave blank to set costs manually." /><button class="btn sm" type="button" id="mod-or-fetch-btn" title="Fetch current $/1M input and output prices from OpenRouter now.">Fetch</button></div>${orNote}</div>
          <div class="field mod-cost-field" style="${trackCosts ? '' : 'display:none;'}"><label>OpenRouter Refresh (hours)</label><input id="mod-or-hours" type="number" min="1" max="720" value="${m.openrouter_refresh_hours || 24}" title="How often routeLLM pulls updated pricing from OpenRouter (default: 24 hours)." /></div>
          <div class="field mod-cost-field" style="${trackCosts ? '' : 'display:none;'}"><label>Price In ($/1M tokens)</label><input id="mod-pin" type="number" step="0.0001" min="0" value="${m.price_in_per_mtok ?? 0}" title="Comparable cloud API input cost per 1M tokens (auto-filled from OpenRouter or entered manually)." /></div>
          <div class="field mod-cost-field" style="${trackCosts ? '' : 'display:none;'}"><label>Price Out ($/1M tokens)</label><input id="mod-pout" type="number" step="0.0001" min="0" value="${m.price_out_per_mtok ?? 0}" title="Comparable cloud API output cost per 1M tokens (auto-filled from OpenRouter or entered manually)." /></div>
          <div class="field mod-cost-field" style="${trackCosts ? '' : 'display:none;'}">
            <label>Price Change History</label>
            <div style="max-height:110px;overflow-y:auto;border:1px solid var(--border);border-radius:6px;padding:6px 8px;background:var(--bg);font-size:11px;">
              ${Array.isArray(m.price_history) && m.price_history.length
                ? [...m.price_history].reverse().map((ev: any) => `<div class="space-between" style="gap:8px;padding:2px 0;border-bottom:1px solid var(--border);">
                    <span class="muted mono">${esc(shortDate(ev.date))} ${esc(shortTime(ev.date))}</span>
                    <span class="mono">$${Number(ev.price_in_per_mtok || 0).toFixed(4)} / $${Number(ev.price_out_per_mtok || 0).toFixed(4)}${ev.source === 'openrouter' ? ' <span class="pill" style="font-size:9px;padding:0 4px;">OR</span>' : ''}</span>
                  </div>`).join('')
                : `<span class="muted">No price changes recorded yet.</span>`}
            </div>
          </div>
          <div class="field mod-bc-field" style="${m.billing_cycle_enabled ? '' : 'display:none;'}"><label>Billing Reset Date (optional)</label><input id="mod-bdate" type="date" value="${esc(m.billing_reset_date || '')}" title="Explicit start date (YYYY-MM-DD) for counting this model's current cycle spend." /></div>
          <div class="field mod-bc-field" style="${m.billing_cycle_enabled ? '' : 'display:none;'}"><label>Billing Cycle Day (1–31)</label><input id="mod-bday" type="number" min="0" max="31" value="${m.billing_cycle_day ?? 1}" title="Day of the month when this model's spend counter resets (1 = 1st of each month)." /></div>
          <div class="space-between" style="grid-column:1 / -1;gap:12px;flex-wrap:wrap;">
            <div class="row" style="gap:10px;flex-wrap:wrap;">
              <button class="btn sm" type="button" id="mod-detect-btn" title="Query the selected endpoint to auto-detect served model ID and context size.">Detect Models</button>
              <label title="Supports standard text/chat completions."><input id="cap-text" type="checkbox" ${m.capabilities?.text !== false ? 'checked' : ''} /> Text</label>
              <label title="Supports image/vision inputs (required when routing image requests)."><input id="cap-vision" type="checkbox" ${m.capabilities?.vision ? 'checked' : ''} /> Vision</label>
              <label title="Supports OpenAI tool/function calling."><input id="cap-tools" type="checkbox" ${m.capabilities?.tools ? 'checked' : ''} /> Tools</label>
              <label title="Supports thinking/reasoning output tokens."><input id="cap-reason" type="checkbox" ${m.capabilities?.reasoning ? 'checked' : ''} /> Reasoning</label>
              <label title="Supports JSON schema / structured output mode."><input id="cap-struct" type="checkbox" ${m.capabilities?.structured_output ? 'checked' : ''} /> Structured</label>
            </div>
            <div class="row">
              <button class="btn primary sm" type="submit">Save Model</button>
              ${!m._isNew && mods.some((x: any) => x.id === m.id) ? `<button class="btn sm" type="button" id="dup-mod-btn">Duplicate</button>` : ''}
              <button class="btn sm" type="button" id="cancel-mod-btn">Cancel</button>
            </div>
          </div>
        </form>`;
        };
        return `${em && em._isNew ? `<div class="card mb"><div class="card-title"><span>Add Endpoint Model</span></div>${buildModForm(em)}</div>` : ''}
      <div class="card mb">
        <div class="table-wrap"><table>
          <thead><tr><th>ID</th><th>Endpoint</th><th>Upstream Model</th><th>Context</th><th>Max Out</th><th>$/1M In / Out</th><th>Billing</th><th>Capabilities</th>${isAdmin ? '<th>Actions</th>' : ''}</tr></thead>
          <tbody>${mods.map((m: any) => {
            const c = m.capabilities || {};
            const caps = ['text', 'vision', 'tools', 'reasoning', 'structured_output'].filter((k) => c[k]).map((k) => k === 'structured_output' ? 'json' : k).join(', ');
            const billingLbl = m.billing_cycle_enabled ? (m.billing_reset_date ? `From ${esc(m.billing_reset_date)}` : `Day ${m.billing_cycle_day || 1}`) : '—';
            const isEd = em && !em._isNew && em.id === m.id;
            return `<tr>
              <td><strong>${esc(m.id)}</strong></td><td>${esc(m.endpoint_id)}</td><td>${esc(m.upstream_model)}</td>
              <td>${(m.context_window || 0).toLocaleString()}</td><td>${(m.max_output_tokens || 0).toLocaleString()}</td>
              <td>${(m.track_costs ?? (Number(m.price_in_per_mtok || 0) > 0 || Number(m.price_out_per_mtok || 0) > 0 || Boolean(m.openrouter_model))) ? `$${Number(m.price_in_per_mtok ?? 0).toFixed(2)} / $${Number(m.price_out_per_mtok ?? 0).toFixed(2)}${m.openrouter_model ? ` <span class="pill" title="Synced from OpenRouter: ${esc(m.openrouter_model)}">OR</span>` : ''}` : '—'}</td>
              <td>${billingLbl}</td>
              <td>${esc(caps || '—')}</td>
              ${isAdmin ? `<td><div class="row"><button class="btn sm" data-edit-mod="${esc(m.id)}">Edit</button> <button class="btn sm danger" data-del-mod="${esc(m.id)}">Delete</button></div></td>` : ''}
            </tr>${isEd ? `<tr class="inline-edit-row"><td colspan="${isAdmin ? 9 : 8}">${buildModForm(em)}</td></tr>` : ''}`;
          }).join('')}</tbody>
        </table></div>
      </div>`;
      })()}

      <div class="space-between mb">
        <strong>Virtual Models (${virtuals.length})</strong>
        ${isAdmin ? `<button class="btn primary sm" id="new-virt-btn">+ Add Virtual Model</button>` : ''}
      </div>
      ${(() => {
        const buildVirtForm = (v: any) => `<div class="muted mb" style="font-size:11.5px;padding:7px 10px;border-left:3px solid var(--accent);background:var(--bg);border-radius:4px;"><strong>Virtual Model:</strong> A single public model name that automatically routes across an ordered list of aliases or direct Endpoint Models with failover/overflow. <em>Example:</em> Apps call <code>LLM:vision</code>, which tries <code>3090:vision</code> first and overflows to <code>5060ti:vision</code> (or directly to Endpoint Model <code>basalt</code> using its configured defaults).</div><form id="virt-form" class="grid-2">
          <div class="field"><label>Public Name</label><input id="v-name" required value="${esc(v.name || '')}" placeholder="LLM:custom" title="Public model name apps send in API requests (e.g. LLM:thinking-tools)." /></div>
          <div class="field"><label>Candidates (aliases or endpoint models, comma-separated)</label><input id="v-cands" required value="${esc((v.candidates || []).join(', '))}" placeholder="3090:instruct, 5060ti:instruct, basalt" title="Ordered list of alias names OR Endpoint Model IDs/upstream names to try from primary to fallback. Endpoint Models use their own configured defaults." /></div>
          <div class="field"><label>Auto Max Bytes</label><input id="v-bytes" type="number" min="0" value="${v.auto_max_bytes ?? 0}" title="Raw HTTP JSON payload size cutoff (bytes) for secondary candidates. Includes base64 images. 0 = unlimited." /><span class="muted" style="font-size:10px;">Raw HTTP JSON payload bytes (includes base64 images). 0 = unlimited.</span></div>
          <div class="field"><label>Auto Max Tokens (est.)</label><input id="v-tokens" type="number" min="0" value="${v.auto_max_tokens ?? 0}" title="Estimated text-only prompt token cutoff (~4 chars/token, ignores base64 images) for secondary candidates. 0 = unlimited." /><span class="muted" style="font-size:10px;">Text-only estimate (~4 chars/tok, ignores base64 images). 0 = unlimited.</span></div>
          <div class="field" style="grid-column:1 / -1;"><label>Description</label><input id="v-desc" value="${esc(v.description || '')}" title="Optional short note displayed underneath the virtual model name." /></div>
          <div class="row" style="grid-column:1 / -1;">
            <label title="Allow clients to route requests to this virtual model."><input id="v-enabled" type="checkbox" ${v.enabled !== false ? 'checked' : ''} /> Enabled</label>
            <label title="When checked, this virtual model is hidden from GET /v1/models discovery but can still be called directly by entering its name manually."><input id="v-hidden-models" type="checkbox" ${v.hidden_from_models ? 'checked' : ''} /> Hide from /v1/models</label>
            <label title="When all candidates are busy, wait in the primary candidate's queue instead of returning 503."><input id="v-queue" type="checkbox" ${v.queue_on_primary !== false ? 'checked' : ''} /> Queue on Primary</label>
            <label title="Only consider candidate models with Vision capability enabled."><input id="v-vis" type="checkbox" ${v.require_vision ? 'checked' : ''} /> Require Vision</label>
            <label title="Only consider candidate models with Tools capability enabled."><input id="v-tools" type="checkbox" ${v.require_tools ? 'checked' : ''} /> Require Tools</label>
            <label title="Only consider candidate models with Reasoning capability enabled."><input id="v-reason" type="checkbox" ${v.require_reasoning ? 'checked' : ''} /> Require Reasoning</label>
            <button class="btn primary sm" type="submit">Save Virtual Model</button>
            ${!v._isNew && virtuals.some((x: any) => x.id === v.id) ? `<button class="btn sm" type="button" id="dup-virt-btn">Duplicate</button>` : ''}
            <button class="btn sm" type="button" id="cancel-virt-btn">Cancel</button>
          </div>
        </form>`;
        return `${ev && ev._isNew ? `<div class="card mb"><div class="card-title"><span>Add Virtual Model</span></div>${buildVirtForm(ev)}</div>` : ''}
      <div class="card mb">
        <div class="table-wrap"><table>
          <thead><tr><th>Name</th><th>Candidates</th><th>Overflow Limits</th><th>Queue Primary</th><th>Status</th>${isAdmin ? '<th>Actions</th>' : ''}</tr></thead>
          <tbody>${virtuals.map((v: any) => {
            const isEd = ev && !ev._isNew && ev.id === v.id;
            const limParts: string[] = [];
            if (v.auto_max_bytes > 0) limParts.push(`${(v.auto_max_bytes || 0).toLocaleString()} B`);
            if (v.auto_max_tokens > 0) limParts.push(`~${(v.auto_max_tokens || 0).toLocaleString()} tok`);
            const limText = limParts.length ? limParts.join(' · ') : 'unlimited';
            return `<tr>
              <td><strong>${esc(v.name)}</strong>${v.hidden_from_models ? ' <span class="pill" title="Hidden from GET /v1/models discovery">hidden</span>' : ''}${v.description ? `<div class="muted" style="font-size:10.5px;white-space:normal;">${esc(v.description)}</div>` : ''}</td>
              <td>${esc((v.candidates || []).join(' → '))}</td>
              <td>${esc(limText)}</td>
              <td>${v.queue_on_primary ? 'yes' : 'no'}</td>
              <td><span class="pill ${v.enabled ? 'ok' : 'err'}">${v.enabled ? 'on' : 'off'}</span></td>
              ${isAdmin ? `<td><div class="row"><button class="btn sm" data-edit-virt="${esc(v.id)}">Edit</button> <button class="btn sm danger" data-del-virt="${esc(v.id)}">Delete</button></div></td>` : ''}
            </tr>${isEd ? `<tr class="inline-edit-row"><td colspan="${isAdmin ? 6 : 5}">${buildVirtForm(ev)}</td></tr>` : ''}`;
          }).join('')}
          </tbody>
        </table></div>
      </div>`;
      })()}

      <div class="space-between mb">
        <strong>Aliases (${aliases.length})${this.selectedAliases.size ? ` <span class="pill accent">${this.selectedAliases.size} selected</span>` : ''}</strong>
        ${isAdmin ? `<div class="row"><button class="btn sm" id="save-alias-prof-btn">Save Profile</button><button class="btn primary sm" id="new-alias-btn">+ Add Alias</button></div>` : ''}
      </div>
      ${isAdmin && (snap.alias_profiles || []).length ? (() => {
        const profs: any[] = snap.alias_profiles || [];
        const activeID: string = snap.active_alias_profile || '';
        const activeProf = profs.find((p: any) => p.id === activeID);
        const normEntry = (a: any) => JSON.stringify({
          name: a.alias_name ?? a.name ?? '',
          model_id: a.model_id ?? '',
          max_out: a.max_output_tokens ?? 0,
          defaults: a.defaults ?? {},
          ap: a.additional_params ?? null,
          ap_mode: a.additional_params_mode ?? '',
        });
        const activeDirty = (() => {
          if (!activeProf) return false;
          const entries: any[] = activeProf.entries || [];
          const liveByKey = new Map<string, any>();
          for (const a of aliases) liveByKey.set(a.id, a);
          if (entries.length !== aliases.length) return true;
          for (const e of entries) {
            const cur = liveByKey.get(e.alias_id) || aliases.find((x: any) => x.name === e.alias_name);
            if (!cur) return true;
            if (normEntry(cur) !== normEntry(e)) return true;
          }
          return false;
        })();
        return `<div class="card mb" style="padding:10px 12px;">
        <div class="space-between mb" style="gap:8px;flex-wrap:wrap;">
          <div class="row" style="gap:8px;">
            <span class="muted" style="font-size:11px;text-transform:uppercase;letter-spacing:0.06em;">Active Profile:</span>
            <strong style="font-size:12.5px;">${activeProf ? esc(activeProf.name) : 'None'}</strong>
            ${activeProf ? (activeDirty ? `<span class="pill warn">unsaved changes</span>` : `<span class="pill ok">in sync</span>`) : ''}
          </div>
        </div>
        <div class="row" style="flex-wrap:wrap;gap:8px;align-items:center;">
          ${profs.map((pf: any) => {
            const isAct = pf.id === activeID;
            return `<span class="row" style="gap:4px;border:1px solid ${isAct ? 'var(--accent)' : 'var(--border)'};border-radius:6px;padding:3px 6px;">
              <strong style="font-size:12px;">${esc(pf.name)}</strong> <span class="muted" style="font-size:10px;">(${(pf.entries || []).length})</span>
              ${!isAct ? `<button class="btn sm primary" type="button" data-apply-prof="${esc(pf.id)}">Apply</button>` : (activeDirty ? `<button class="btn sm primary" type="button" data-update-prof="${esc(pf.id)}" title="Overwrite active profile with current edits">Update</button><button class="btn sm" type="button" data-apply-prof="${esc(pf.id)}" title="Revert aliases back to saved profile">Revert</button>` : `<span class="pill ok" style="font-size:10px;">active</span>`)}
              <button class="btn sm" type="button" data-rename-prof="${esc(pf.id)}" title="Rename profile">Rename</button>
              <button class="btn sm danger" type="button" data-del-prof="${esc(pf.id)}" title="Delete profile">×</button>
            </span>`;
          }).join('')}
        </div>
      </div>`;
      })() : ''}
      ${isAdmin && this.selectedAliases.size ? `<div class="card mb" style="border-color:var(--accent);background:var(--surface-2);">
        <div class="space-between mb">
          <strong>Batch Edit ${this.selectedAliases.size} Selected Alias${this.selectedAliases.size === 1 ? '' : 'es'}</strong>
          <span class="muted" style="font-size:11px;">Only filled fields will be updated</span>
        </div>
        <form id="batch-alias-form" class="grid-3" style="gap:8px;">
          <div class="field"><label>Model: ID (Upstream Model)</label><select id="ba-model"><option value="">— keep unchanged —</option>${mods.map((m: any) => `<option value="${esc(m.id)}">${esc(m.id)} (${esc(m.upstream_model)})</option>`).join('')}</select></div>
          <div class="field"><label>Max Output</label><input id="ba-maxout" type="number" placeholder="keep" /></div>
          <div class="field"><label>Temperature</label><input id="ba-temp" type="number" step="0.05" placeholder="keep" /></div>
          <div class="field"><label>Top P</label><input id="ba-topp" type="number" step="0.05" placeholder="keep" /></div>
          <div class="field"><label>Reasoning Effort</label><select id="ba-effort"><option value="">— keep —</option>${['none','low','medium','high','xhigh','max'].map((e) => `<option value="${e}">${e}</option>`).join('')}</select></div>
          <div class="field"><label>Reasoning Budget</label><input id="ba-budget" type="number" placeholder="keep" /></div>
          <div class="field"><label>Presence Penalty</label><input id="ba-pres" type="number" step="0.1" placeholder="keep" /></div>
          <div class="field"><label>Top K</label><input id="ba-topk" type="number" step="1" placeholder="keep" /></div>
          <div class="field"><label>Min P</label><input id="ba-minp" type="number" step="0.01" placeholder="keep" /></div>
          <div class="field"><label>Repetition Penalty</label><input id="ba-rep" type="number" step="0.05" placeholder="keep" /></div>
          <div class="field"><label>Enabled</label><select id="ba-enabled"><option value="">— keep —</option><option value="true">Enable</option><option value="false">Disable</option></select></div>
          <div class="field"><label>Hide from /v1/models</label><select id="ba-hidden-models"><option value="">— keep —</option><option value="true">Hide</option><option value="false">Show (discoverable)</option></select></div>
          <div class="row" style="grid-column:span 3;align-items:flex-end;padding-bottom:8px;">
            <button class="btn primary sm" type="submit">Apply to ${this.selectedAliases.size} Selected</button>
            <button class="btn sm" type="button" id="ba-dup-btn">Duplicate</button>
            <button class="btn sm" type="button" id="ba-clear-btn">Cancel</button>
          </div>
        </form>
      </div>` : ''}
      ${(() => {
        const modById: Record<string, any> = {};
        for (const m of mods) modById[m.id] = m;
        const modelLabel = (id: string) => {
          const m = modById[id];
          return m ? `${m.id} (${m.upstream_model})` : id;
        };
        const buildAliasForm = (item: any) => {
          const d = item.defaults || {};
          const ap = item.additional_params || {};
          const liveJSON = JSON.stringify({
            model: modelLabel(item.model_id),
            max_tokens: item.max_output_tokens ?? 16384,
            ...d,
            ...(Object.keys(ap).length ? ap : {}),
          }, null, 2);
          return `<div class="muted mb" style="font-size:11.5px;padding:7px 10px;border-left:3px solid var(--accent);background:var(--bg);border-radius:4px;"><strong>Alias:</strong> A named preset bound directly to one Endpoint Model with custom sampling, reasoning, and output token settings. <em>Example:</em> Create <code>3090:thinking-coding</code> with <code>reasoning_effort=xhigh</code> and <code>max_output_tokens=65536</code>.</div><form id="alias-form" class="grid-3">
            <div class="field"><label>Public Alias Name</label><input id="a-name" required value="${esc(item.name || '')}" placeholder="3090:custom" title="Public alias name clients can call directly or reference in Virtual Models." /></div>
            <div class="field"><label>Model: ID (Upstream Model)</label><select id="a-model" title="Endpoint Model that serves requests sent to this alias.">${mods.map((m) => `<option value="${esc(m.id)}" ${item.model_id === m.id ? 'selected' : ''}>${esc(m.id)} (${esc(m.upstream_model)})</option>`).join('')}</select></div>
            <div class="field"><label>Max Output Tokens</label><input id="a-maxout" type="number" value="${item.max_output_tokens ?? 16384}" title="Default max completion tokens (reasoning + answer combined)." /></div>
            <div class="field"><label>Temperature</label><input id="a-temp" type="number" step="0.05" value="${d.temperature ?? 0.7}" title="Sampling randomness (lower = more deterministic, higher = more creative)." /></div>
            <div class="field"><label>Top P</label><input id="a-topp" type="number" step="0.05" value="${d.top_p ?? 0.8}" title="Nucleus sampling probability cutoff (0.0–1.0)." /></div>
            <div class="field"><label>Reasoning Effort</label><select id="a-effort" title="Reasoning effort passed to thinking-capable backends.">
              ${['none', 'low', 'medium', 'high', 'xhigh', 'max'].map((e) => `<option value="${e}" ${(d.reasoning_effort || 'none') === e ? 'selected' : ''}>${e}</option>`).join('')}
            </select></div>
            <div class="field"><label>Reasoning Budget Tokens</label><input id="a-budget" type="number" value="${d.reasoning_budget_tokens ?? 0}" title="Maximum tokens allocated to internal thinking/reasoning (0 = backend default)." /></div>
            <div class="field"><label>Presence Penalty</label><input id="a-pres" type="number" step="0.1" value="${d.presence_penalty ?? 0}" title="Penalizes repeating tokens already present in the response." /></div>
            <div class="field"><label>Top K</label><input id="a-topk" type="number" step="1" value="${d.top_k ?? ''}" placeholder="e.g. 20" title="Limits sampling to the top K most likely next tokens." /></div>
            <div class="field"><label>Min P</label><input id="a-minp" type="number" step="0.01" value="${d.min_p ?? ''}" placeholder="e.g. 0.0" title="Minimum probability relative to the top token to remain eligible." /></div>
            <div class="field"><label>Repetition Penalty</label><input id="a-rep" type="number" step="0.05" value="${d.repetition_penalty ?? ''}" placeholder="e.g. 1.0" title="Multiplicative penalty for repeating recent tokens (1.0 = off)." /></div>
            <div class="field"><label>Additional Params Mode</label><select id="a-add-mode" title="Defaults let client request values win; Override enforces alias values.">
              <option value="defaults" ${(item.additional_params_mode || 'defaults') === 'defaults' ? 'selected' : ''}>Defaults (client values win)</option>
              <option value="override" ${item.additional_params_mode === 'override' ? 'selected' : ''}>Enforced override (alias values win)</option>
            </select></div>
            <div class="field" style="grid-column:1 / -1;"><label>Additional Parameters (JSON object — supports nested objects, ESP, chat_template_kwargs, false/0/null)</label>
              <textarea id="a-add-params" class="code-box" style="width:100%;min-height:76px;" placeholder='{"chat_template_kwargs": {"enable_thinking": false}}'>${esc(Object.keys(ap).length ? JSON.stringify(ap, null, 2) : '')}</textarea>
            </div>
            <div class="field" style="grid-column:1 / -1;"><label>Live Effective Request JSON (auto-updates from fields above; edit & save directly for custom engine shapes)</label>
              <textarea id="a-live-json" class="code-box" style="width:100%;min-height:110px;">${esc(liveJSON)}</textarea>
            </div>
            <div class="row" style="grid-column:1 / -1;">
              <label><input id="a-enabled" type="checkbox" ${item.enabled !== false ? 'checked' : ''} /> Enabled</label>
              <label title="When checked, this alias is hidden from GET /v1/models discovery but can still be called directly or via Virtual Models."><input id="a-hidden-models" type="checkbox" ${item.hidden_from_models ? 'checked' : ''} /> Hide from /v1/models</label>
              <button class="btn primary sm" type="submit">Save Alias</button>
              ${!item._isNew ? `<button class="btn sm" type="button" id="dup-alias-btn">Duplicate</button>` : ''}
              <button class="btn sm" type="button" id="cancel-alias-btn">Cancel</button>
            </div>
          </form>`;
        };
        return `
        ${ea && ea._isNew ? `<div class="card mb"><div class="card-title"><span>Add Alias</span></div>${buildAliasForm(ea)}</div>` : ''}
        <div class="card">
          <div class="table-wrap"><table>
            <thead><tr>${isAdmin ? `<th style="width:32px;"><input type="checkbox" id="alias-sel-all" ${aliases.length && aliases.every((a: any) => this.selectedAliases.has(a.id)) ? 'checked' : ''} title="Select all aliases" /></th>` : ''}<th>Name</th><th>Model: ID (Upstream Model)</th><th>Max Out</th><th>Reasoning Budget</th><th>Parameters</th>${isAdmin ? '<th>Actions</th>' : ''}</tr></thead>
            <tbody>${aliases.map((a: any) => {
              const d = a.defaults || {};
              const ap = a.additional_params || {};
              const espTag = 'experimental_speed_projection' in ap
                ? ` · <span class="pill ${ap.experimental_speed_projection ? 'ok' : 'warn'}">ESP=${String(ap.experimental_speed_projection)}</span>`
                : '';
              const extraTag = Object.keys(ap).length && !('experimental_speed_projection' in ap)
                ? ` · <span class="pill">+${Object.keys(ap).length} param</span>`
                : '';
              const isEditing = ea && !ea._isNew && ea.id === a.id;
              return `<tr>
                ${isAdmin ? `<td><input type="checkbox" data-sel-alias="${esc(a.id)}" ${this.selectedAliases.has(a.id) ? 'checked' : ''} /></td>` : ''}
                <td><strong>${esc(a.name)}</strong>${a.hidden_from_models ? ' <span class="pill" title="Hidden from GET /v1/models discovery">hidden</span>' : ''}</td>
                <td>${esc(modelLabel(a.model_id))}</td>
                <td>${a.max_output_tokens || '—'}</td>
                <td>${d.reasoning_budget_tokens ?? '—'}</td>
                <td>t=${d.temperature ?? '—'} p=${d.top_p ?? '—'} k=${d.top_k ?? '—'} eff=${d.reasoning_effort ?? '—'}${espTag}${extraTag}</td>
                ${isAdmin ? `<td><div class="row"><button class="btn sm" data-edit-alias="${esc(a.id)}">Edit</button> <button class="btn sm danger" data-del-alias="${esc(a.id)}">Delete</button></div></td>` : ''}
              </tr>${isEditing ? `<tr class="inline-edit-row"><td colspan="${isAdmin ? 7 : 5}">${buildAliasForm(ea)}</td></tr>` : ''}`;
            }).join('')}</tbody>
          </table></div>
        </div>`;
      })()}`;
  }

  private async viewSimulator(): Promise<string> {
    const [snap, appsRes] = await Promise.all([
      api('/api/v1/config'),
      api('/api/v1/apps').catch(() => ({ items: [] })),
    ]);
    this.cachedSnap = snap;
    const names = [...(snap.virtual_models || []).map((v: any) => v.name), ...(snap.aliases || []).map((a: any) => a.name)];
    const aliasNames: string[] = (snap.aliases || []).map((a: any) => a.name);
    const groupIds: string[] = (snap.groups || []).map((g: any) => g.id);
    const appNames: string[] = (appsRes.items || []).map((a: any) => a.name);
    const now = new Date();
    const curDate = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`;
    const curTime = `${String(now.getHours()).padStart(2, '0')}:${String(now.getMinutes()).padStart(2, '0')}`;
    const rules: any[] = [...(snap.routing_rules || [])].sort((a: any, b: any) => (a.priority ?? 50) - (b.priority ?? 50));

    const buildRuleForm = (r: any) => {
      const trigs: any[] = Array.isArray(r._triggers) ? r._triggers : [];
      const conds: any[] = Array.isArray(r._conds) ? r._conds : [];
      const acts: any[] = Array.isArray(r._actions) ? r._actions : [];
      const renderBlock = (kind: 'trigger' | 'cond' | 'act', b: any, i: number) => {
        const cls = kind === 'cond' ? 'ha-block cond' : kind === 'act' ? 'ha-block act' : 'ha-block';
        let body = '';
        if (b.type === 'app') {
          body = `<strong>App</strong> <select data-rb-kind="${kind}" data-rb-idx="${i}" data-rb-key="value"><option value="">Select app...</option>${appNames.map((n) => `<option value="${esc(n)}" ${b.value === n ? 'selected' : ''}>${esc(n)}</option>`).join('')}</select>`;
        } else if (b.type === 'model') {
          body = `<strong>Model prefix</strong> <input data-rb-kind="${kind}" data-rb-idx="${i}" data-rb-key="value" value="${esc(b.value || '')}" placeholder="e.g. LLM: or 3090:thinking" />`;
        } else if (b.type === 'time') {
          body = `<strong>Time window</strong> <input type="time" data-rb-kind="${kind}" data-rb-idx="${i}" data-rb-key="from" value="${esc(b.from || '17:00')}" /> to <input type="time" data-rb-kind="${kind}" data-rb-idx="${i}" data-rb-key="to" value="${esc(b.to || '21:00')}" />`;
        } else if (b.type === 'days') {
          const curVal = String(b.value || 'weekdays');
          const daySet = new Set(curVal === 'weekdays' ? ['mon','tue','wed','thu','fri'] : curVal === 'weekends' ? ['sat','sun'] : curVal.split(',').map((s) => s.trim().toLowerCase()).filter(Boolean));
          const chips = [['mon','Mon'],['tue','Tue'],['wed','Wed'],['thu','Thu'],['fri','Fri'],['sat','Sat'],['sun','Sun']].map(([k, lbl]) =>
            `<button type="button" class="month-chip ${daySet.has(k) ? 'on' : ''}" data-rb-day="${kind}:${i}:${k}">${lbl}</button>`
          ).join('');
          body = `<strong>Days</strong> <button type="button" class="btn sm ${curVal === 'weekdays' ? 'primary' : ''}" data-rb-daypreset="${kind}:${i}:weekdays">Weekdays</button> <button type="button" class="btn sm ${curVal === 'weekends' ? 'primary' : ''}" data-rb-daypreset="${kind}:${i}:weekends">Weekends</button> <div class="month-chips">${chips}</div>`;
        } else if (b.type === 'request_type') {
          body = `<strong>Request type</strong> <select data-rb-kind="${kind}" data-rb-idx="${i}" data-rb-key="value">${[['chat','Chat'],['image','Image / Vision'],['tools','Tools'],['embed','Embedding'],['rerank','Rerank'],['decision','Decision']].map(([k, lbl]) => `<option value="${k}" ${b.value === k ? 'selected' : ''}>${lbl}</option>`).join('')}</select>`;
        } else if (b.type === 'bytes') {
          body = `<strong>Min payload bytes</strong> <input type="number" min="0" data-rb-kind="${kind}" data-rb-idx="${i}" data-rb-key="value" value="${b.value ?? 65536}" style="width:120px;" />`;
        } else if (b.type === 'group_busy') {
          body = `<strong>Group is busy</strong> <select data-rb-kind="${kind}" data-rb-idx="${i}" data-rb-key="value">${groupIds.map((g) => `<option value="${esc(g)}" ${b.value === g ? 'selected' : ''}>${esc(g)}</option>`).join('')}</select>`;
        } else if (b.type === 'on_failure') {
          body = `<strong>On failure / 503</strong> <span class="pill warn">triggers during failover</span>`;
        } else if (b.type === 'cost_threshold') {
          const allModels: any[] = this.cachedSnap?.models || [];
          const mOpts = allModels.map((m) => {
            const lbl = m.upstream_model ? `${m.id} (${m.upstream_model})` : m.id;
            return `<option value="${esc(m.id)}" ${b.model === m.id ? 'selected' : ''}>${esc(lbl)}</option>`;
          }).join('');
          body = `<strong>Total cost ≥</strong> <select data-rb-kind="${kind}" data-rb-idx="${i}" data-rb-key="model"><option value="">Select model...</option>${mOpts}</select> <span class="muted">$</span> <input type="number" min="0" step="0.01" data-rb-kind="${kind}" data-rb-idx="${i}" data-rb-key="value" value="${b.value ?? 10}" style="width:90px;" /> <span class="muted" style="font-size:11px;">during billing cycle</span>`;
        } else if (b.type === 'route_alias') {
          body = `<strong>Route to Alias</strong> <select data-rb-kind="${kind}" data-rb-idx="${i}" data-rb-key="value">${aliasNames.map((n) => `<option value="${esc(n)}" ${b.value === n ? 'selected' : ''}>${esc(n)}</option>`).join('')}</select>`;
        } else if (b.type === 'route_group') {
          body = `<strong>Route to Group</strong> <select data-rb-kind="${kind}" data-rb-idx="${i}" data-rb-key="value">${groupIds.map((g) => `<option value="${esc(g)}" ${b.value === g ? 'selected' : ''}>${esc(g)}</option>`).join('')}</select>`;
        } else {
          body = `<strong>Action</strong> <span class="pill">${esc(b.type)}</span>`;
        }
        return `<div class="${cls}"><div class="row">${body}</div><button class="btn sm danger" type="button" data-rb-del="${kind}:${i}" title="Remove">×</button></div>`;
      };
      const pickerModal = this.rulePicker ? (() => {
        const opts: Array<[string, string, string]> = this.rulePicker === 'trigger' ? [
          ['app', 'App', 'Trigger on requests from a specific app'],
          ['model', 'Model', 'Trigger on model name or prefix'],
          ['request_type', 'Request type', 'Trigger on chat, image, tools, embed, rerank, or decision'],
          ['group_busy', 'Group busy', 'Trigger when a concurrency group is full'],
          ['on_failure', 'On failure / 503', 'Trigger during upstream error or circuit-open failover'],
          ['cost_threshold', 'Total cost (billing cycle)', 'Trigger when a model hits a USD spend threshold in its billing cycle'],
        ] : this.rulePicker === 'condition' ? [
          ['app', 'App equals', 'Only match a specific app'],
          ['model', 'Model prefix', 'Only match a model prefix'],
          ['request_type', 'Request type', 'Match chat, image, tools, embed, rerank, or decision'],
          ['group_busy', 'Group busy', 'Only match when a group is busy'],
          ['on_failure', 'On failure / 503', 'Only match during upstream failure or failover'],
          ['cost_threshold', 'Total cost (billing cycle)', 'Only match when a model reaches a USD spend threshold'],
          ['time', 'Time window', 'Between start and end HH:MM'],
          ['days', 'Days', 'Weekdays, weekends, or specific days'],
          ['bytes', 'Min payload bytes', 'Payload size threshold'],
        ] : [
          ['route_alias', 'Route to Alias', 'Send directly to a specific alias'],
          ['route_group', 'Route to Group', 'Send directly to a specific group'],
          ['prefer_primary', 'Prefer primary', 'Keep traffic on primary GPU'],
          ['prefer_secondary', 'Prefer secondary', 'Send traffic to secondary GPU'],
          ['pin_primary', 'Pin primary', 'Never overflow to secondary'],
          ['skip_secondary', 'Skip secondary', 'Do not use secondary backend'],
        ];
        return `<div class="modal-backdrop" id="rp-backdrop"><div class="modal-box">
          <div class="space-between mb"><strong>Add ${this.rulePicker}</strong><button class="btn sm" type="button" id="rp-cancel">Cancel</button></div>
          <div class="ha-picker-grid">
            ${opts.map(([type, title, desc]) => `<button class="ha-picker-item" type="button" data-rp-pick="${this.rulePicker}:${type}"><strong>${title}</strong><span class="muted" style="font-size:11px;">${desc}</span></button>`).join('')}
          </div>
        </div></div>`;
      })() : '';
      return `<form id="rule-form">
        <div class="grid-3 mb">
          <div class="field"><label>Name</label><input id="rl-name" required value="${esc(r.name || '')}" placeholder="e.g. Hermes Evening 5060 Ti" /></div>
          <div class="field"><label>Rule ID</label><input id="rl-id" required value="${esc(r.id || '')}" placeholder="rule-hermes-evening" /></div>
          <div class="field"><label>Priority (lower runs first)</label><input id="rl-prio" type="number" value="${r.priority ?? 10}" /></div>
        </div>
        <div class="ha-section">
          <div class="ha-section-title">When <span class="muted">(triggers)</span></div>
          ${trigs.length ? trigs.map((b, i) => renderBlock('trigger', b, i)).join('') : `<div class="muted mb" style="font-size:11px;">No triggers added yet.</div>`}
          <button class="btn sm ha-add-btn" type="button" data-rp-open="trigger">+ Add trigger</button>
        </div>
        <div class="ha-section">
          <div class="ha-section-title">And if <span class="muted">(optional conditions)</span></div>
          ${conds.length ? conds.map((b, i) => renderBlock('cond', b, i)).join('') : `<div class="muted mb" style="font-size:11px;">No conditions added yet.</div>`}
          <button class="btn sm ha-add-btn" type="button" data-rp-open="condition">+ Add condition</button>
        </div>
        <div class="ha-section">
          <div class="ha-section-title">Then do <span class="muted">(actions)</span></div>
          ${acts.length ? acts.map((b, i) => renderBlock('act', b, i)).join('') : `<div class="muted mb" style="font-size:11px;">No actions added yet.</div>`}
          <button class="btn sm ha-add-btn" type="button" data-rp-open="action">+ Add action</button>
        </div>
        <div class="row mt">
          <label><input id="rl-en" type="checkbox" ${r.enabled !== false ? 'checked' : ''} /> Enabled</label>
          <button class="btn primary sm" type="submit">Save Rule</button>
          <button class="btn sm" type="button" id="rl-cancel">Cancel</button>
        </div>
      </form>${pickerModal}`;
    };

    const ruleFlowHTML = (r: any) => {
      const conds: string[] = [];
      if (r.match_app) conds.push(`App = ${r.match_app}`);
      if (r.match_model) conds.push(`Model ~ ${r.match_model}`);
      if (r.match_request_type) conds.push(`Type = ${r.match_request_type}`);
      if (r.match_group_busy) conds.push(`${r.match_group_busy} busy`);
      if (r.match_on_failure) conds.push('on failure/503');
      if (r.match_cost_model && r.match_cost_usd > 0) conds.push(`Cost(${r.match_cost_model}) ≥ $${Number(r.match_cost_usd).toFixed(2)}`);
      if (r.time_from && r.time_to) conds.push(`${r.time_from}–${r.time_to}`);
      if (r.days) conds.push(r.days);
      if (r.min_bytes > 0) conds.push(`>= ${r.min_bytes.toLocaleString()} B`);
      if (!conds.length) conds.push('Any request');
      let dest = r.action;
      if (r.action === 'route_alias' && r.target_alias) dest = r.target_alias;
      if (r.action === 'route_group' && r.target_group) dest = `group:${r.target_group}`;
      return `<div class="rule-flow">
        <span class="rule-node if">IF ${esc(conds.join(' & '))}</span>
        <span class="rule-arrow" title="Animated active route"></span>
        <span class="rule-node then">THEN ${esc(dest)}</span>
      </div>`;
    };

    const simDec = this.simResult?.decision;
    const simAnimHTML = simDec ? renderFlowChart({
      app: this.simDraft?.app_name || 'Any app',
      requested: simDec.public_model,
      rules: simDec.matched_rules || [],
      routedTo: `${simDec.chosen_alias || '—'} (${simDec.chosen_group || '—'})`,
      endpoint: simDec.chosen_endpoint || '—',
      upstreamModel: simDec.upstream_model || '—',
      isError: false,
      evaluations: simDec.evaluations || [],
      retryCount: this.simDraft?.on_failure ? 1 : 0,
      staticCls: '',
      marginStyle: 'margin:10px 0;',
      allRules: rules,
    }) : '';

    return `
      <div class="card mb">
        <div class="card-title"><span>Route Simulator (Test Any Condition)</span></div>
        <form id="sim-form" class="grid-3">
          <div class="field"><label>Public Model</label><select id="sim-model">${names.map((n) => `<option ${this.simDraft?.model === n ? 'selected' : ''}>${esc(n)}</option>`).join('')}</select></div>
          <div class="field"><label>App</label><select id="sim-app"><option value="">Any app</option>${appNames.map((n) => `<option value="${esc(n)}" ${this.simDraft?.app_name === n ? 'selected' : ''}>${esc(n)}</option>`).join('')}</select></div>
          <div class="field"><label>Payload Size (bytes)</label><input id="sim-bytes" type="number" value="${this.simDraft?.payload_bytes ?? 1024}" /></div>
          <div class="field"><label>Date</label><input id="sim-date" type="date" value="${esc(this.simDraft?.date || curDate)}" /></div>
          <div class="field"><label>Time (24h)</label><input id="sim-time" type="time" value="${esc(this.simDraft?.time || curTime)}" /></div>
          <div class="field"><label>Request Type</label><select id="sim-reqtype">
            ${[['chat','Chat'],['image','Image / Vision'],['tools','Tools'],['embed','Embedding'],['rerank','Rerank'],['decision','Decision']].map(([k, lbl]) => `<option value="${k}" ${(this.simDraft?.request_type || 'chat') === k ? 'selected' : ''}>${lbl}</option>`).join('')}
          </select></div>
          <div class="row" style="grid-column:1 / -1;gap:12px;flex-wrap:wrap;align-items:center;">
            <span class="muted" style="font-size:11px;">Simulate Busy Groups:</span>
            ${groupIds.map((g) => `<label style="font-size:12px;"><input type="checkbox" data-sim-busy="${esc(g)}" ${(this.simDraft?.busy_groups || []).includes(g) ? 'checked' : ''} /> ${esc(g)}</label>`).join('') || '<span class="muted">none</span>'}
            <div class="row" style="gap:6px;margin-left:8px;align-items:center;">
              <label style="font-size:12px;"><input type="checkbox" id="sim-failure" ${this.simDraft?.on_failure ? 'checked' : ''} /> Simulate Failure / 503</label>
              <select id="sim-fail-scope" style="${this.simDraft?.on_failure ? '' : 'display:none;'}">
                <option value="any" ${(this.simDraft?.failed_scope || 'any') === 'any' ? 'selected' : ''}>Any</option>
                <option value="group" ${this.simDraft?.failed_scope === 'group' ? 'selected' : ''}>Group</option>
                <option value="endpoint" ${this.simDraft?.failed_scope === 'endpoint' ? 'selected' : ''}>Endpoint</option>
                <option value="model" ${this.simDraft?.failed_scope === 'model' ? 'selected' : ''}>Model / Alias</option>
              </select>
              <select id="sim-fail-target" style="${this.simDraft?.on_failure && this.simDraft?.failed_scope && this.simDraft?.failed_scope !== 'any' ? '' : 'display:none;'}">
                ${(this.simDraft?.failed_scope === 'group' ? groupIds
                  : this.simDraft?.failed_scope === 'endpoint' ? (this.cachedSnap?.endpoints || []).map((e: any) => e.id)
                  : this.simDraft?.failed_scope === 'model' ? Array.from(new Set([...(this.cachedSnap?.models || []).map((m: any) => m.id), ...aliasNames]))
                  : []).map((v: string) => `<option value="${esc(v)}" ${this.simDraft?.failed_target === v ? 'selected' : ''}>${esc(v)}</option>`).join('')}
              </select>
            </div>
            <div class="row" style="gap:6px;margin-left:8px;align-items:center;">
              <label style="font-size:12px;"><input type="checkbox" id="sim-cost-en" ${this.simDraft?.sim_cost_enabled ? 'checked' : ''} /> Simulate Spend</label>
              <select id="sim-cost-model" style="${this.simDraft?.sim_cost_enabled ? '' : 'display:none;'}">${(this.cachedSnap?.models || []).map((m: any) => `<option value="${esc(m.id)}" ${this.simDraft?.sim_cost_model === m.id ? 'selected' : ''}>${esc(m.id)}</option>`).join('')}</select>
              <span id="sim-cost-wrap" style="${this.simDraft?.sim_cost_enabled ? 'display:inline-flex;align-items:center;gap:4px;' : 'display:none;'}">$ <input id="sim-cost-usd" type="number" step="0.01" min="0" value="${this.simDraft?.sim_cost_usd ?? ''}" placeholder="10.00" style="width:76px;" /></span>
            </div>
            <button class="btn primary sm" type="submit" style="margin-left:auto;">Simulate</button>
          </div>
        </form>
        ${simAnimHTML}
        ${this.simResult ? `<details class="mt"><summary class="muted" style="cursor:pointer;">Show Full Decision & Effective JSON</summary><div class="code-box mt">${esc(JSON.stringify(this.simResult, null, 2))}</div></details>` : ''}
      </div>

      <div class="space-between mb">
        <div><strong>Automations / Tiered Routing Rules (${rules.length})</strong> <span class="muted" style="font-size:11px;">(Higher rows run first and override general group rules below)</span></div>
        <button class="btn primary sm" id="new-rule-btn">+ Add Automation</button>
      </div>
      ${this.editingRule && !this.editingRule._existing ? `<div class="card mb"><div class="card-title"><span>New Automation (IF → THEN)</span></div>${buildRuleForm(this.editingRule)}</div>` : ''}
      <div class="card">
        <div class="table-wrap"><table>
          <thead><tr><th>Tier</th><th>Name</th><th>Rule Flow (IF → THEN)</th><th>Status</th><th>Actions</th></tr></thead>
          <tbody>${rules.map((r: any, idx: number) => {
            const isEd = this.editingRule && this.editingRule._existing && this.editingRule.id === r.id;
            return `<tr>
              <td><div class="row" style="gap:3px;">
                <span class="pill">${r.priority}</span>
                <button class="btn sm" type="button" data-move-rule="${esc(r.id)}:-1" ${idx === 0 ? 'disabled' : ''} title="Move higher priority">↑</button>
                <button class="btn sm" type="button" data-move-rule="${esc(r.id)}:1" ${idx === rules.length - 1 ? 'disabled' : ''} title="Move lower priority">↓</button>
              </div></td>
              <td><strong>${esc(r.name)}</strong></td>
              <td>${ruleFlowHTML(r)}</td>
              <td><button class="btn sm ${r.enabled ? 'ok' : ''}" data-toggle-rule="${esc(r.id)}">${r.enabled ? 'on' : 'off'}</button></td>
              <td><div class="row"><button class="btn sm" data-edit-rule="${esc(r.id)}">Edit</button> <button class="btn sm danger" data-del-rule="${esc(r.id)}">Delete</button></div></td>
            </tr>${isEd ? `<tr class="inline-edit-row"><td colspan="5">${buildRuleForm(this.editingRule)}</td></tr>` : ''}`;
          }).join('') || '<tr><td colspan="5" class="muted">No automations yet. Click <strong>+ Add Automation</strong> to create an IF → THEN rule.</td></tr>'}</tbody>
        </table></div>
      </div>`;
  }

  private async viewSettings(): Promise<string> {
    const [snap, hlpRes, bkpRes] = await Promise.all([
      api('/api/v1/config'),
      api('/api/v1/helpers').catch(() => ({ items: [] })),
      api('/api/v1/backups').catch(() => ({ dir: '', items: [] })),
    ]);
    const backupItems: any[] = bkpRes.items || [];
    const backupDir: string = bkpRes.dir || '';
    const helperItems: any[] = hlpRes.items || [];
    const hlpMap: Record<string, any> = {};
    for (const hi of helperItems) hlpMap[hi.id] = hi;
    this.cachedSnap = snap;
    if (!this.configDraft || this.configVersion !== snap.version) {
      this.configDraft = JSON.stringify(snap, null, 2);
      this.configVersion = snap.version;
    }
    const oidc = snap.security?.oidc || {};
    const srv = snap.server || {};
    const sec = snap.security || {};
    const sto = snap.storage || {};
    const groups: any[] = snap.groups || [];
    const eg = this.editingGroup;
    const secOpen = (key: string) => this.openSettingsSec === key;
    const hls: any[] = snap.helpers || [];
    const eh = this.editingHelper;
    const buildHlpForm = (h: any) => `<form id="helper-form" class="grid-2">
          <div class="field"><label>Name</label><input id="hlp-name" required value="${esc(h.name || '')}" placeholder="e.g. gpu-docker (N305)" /></div>
          <div class="field"><label>Helper URL</label><input id="hlp-url" required value="${esc(h.url || '')}" placeholder="http://192.168.29.100:18030" /></div>
          <div class="field" style="grid-column:1 / -1;"><label>API Key (from helper UI — stored encrypted)</label><input id="hlp-key" type="password" value="" placeholder="${h.has_api_key ? '•••••••• (saved; enter new to replace)' : 'Paste rlm-hlp-... key'}" /></div>
          <div class="row" style="grid-column:1 / -1;gap:14px;">
            <label><input id="hlp-en" type="checkbox" ${h.enabled !== false ? 'checked' : ''} /> Enabled</label>
            <label><input id="hlp-ov" type="checkbox" ${h.show_in_overview !== false ? 'checked' : ''} /> Show in Overview</label>
            <label><input id="hlp-sys" type="checkbox" ${h.show_in_system !== false ? 'checked' : ''} /> Show in System</label>
            <button class="btn primary sm" type="submit">Save Helper</button>
            <button class="btn sm" type="button" id="hlp-cancel">Cancel</button>
          </div>
        </form>`;

    const sections: Array<{ key: string; title: string; summary: string; body: () => string }> = [
      {
        key: 'server',
        title: 'Server & Timeouts',
        summary: `${Math.round((srv.max_body_bytes || 33554432) / 1048576)} MiB body · ${srv.total_timeout_sec ?? 900}s total · ${srv.queue_timeout_sec ?? 840}s queue`,
        body: () => `<form id="server-form" class="grid-3">
          <div class="field"><label>Max Body (MiB)</label><input id="sv-maxbody" type="number" value="${Math.round((srv.max_body_bytes || 33554432) / 1048576)}" /></div>
          <div class="field"><label>Max SSE Event (MiB)</label><input id="sv-maxsse" type="number" value="${Math.round((srv.max_sse_event_bytes || 4194304) / 1048576)}" /></div>
          <div class="field"><label>Queue Timeout (sec)</label><input id="sv-qt" type="number" value="${srv.queue_timeout_sec ?? 840}" /></div>
          <div class="field"><label>Connect Timeout (sec)</label><input id="sv-ct" type="number" value="${srv.connect_timeout_sec ?? 15}" /></div>
          <div class="field"><label>Header Timeout (sec)</label><input id="sv-ht" type="number" value="${srv.header_timeout_sec ?? 120}" /></div>
          <div class="field"><label>Stream Idle Timeout (sec)</label><input id="sv-sit" type="number" value="${srv.stream_idle_timeout_sec ?? 120}" /></div>
          <div class="field"><label>Total Timeout (sec)</label><input id="sv-tt" type="number" value="${srv.total_timeout_sec ?? 900}" /></div>
          <div class="field"><label>Heartbeat Interval (sec)</label><input id="sv-hb" type="number" value="${srv.heartbeat_interval_sec ?? 15}" /></div>
          <div class="field"><label>Shutdown Grace (sec)</label><input id="sv-sg" type="number" value="${srv.shutdown_grace_sec ?? 30}" /></div>
          <div class="row" style="grid-column:1 / -1;">
            <label><input id="sv-mauth" type="checkbox" ${srv.metrics_require_auth !== false ? 'checked' : ''} /> Require auth for /metrics</label>
            <label><input id="sv-ahealth" type="checkbox" ${srv.allow_unauthed_health !== false ? 'checked' : ''} /> Allow unauthed /health</label>
            <label><input id="sv-fclosed" type="checkbox" ${srv.fail_closed_accounting ? 'checked' : ''} /> Fail-closed accounting</label>
            <button class="btn primary sm" type="submit">Save Server Settings</button>
            <button class="btn sm" type="button" data-close-sec>Cancel</button>
          </div>
        </form>`,
      },
      {
        key: 'security',
        title: 'Security & Retention',
        summary: `${sec.session_ttl_hours ?? 24}h session · ${sto.retention_days ?? 90}d retention · ${(sto.max_requests ?? 500000).toLocaleString()} max req`,
        body: () => `<form id="sec-sto-form" class="grid-3">
          <div class="field"><label>Session TTL (hours)</label><input id="ss-ttl" type="number" value="${sec.session_ttl_hours ?? 24}" /></div>
          <div class="field"><label>Trusted Proxy CIDRs (CSV)</label><input id="ss-cidrs" value="${esc((sec.trusted_proxy_cidrs || []).join(', '))}" /></div>
          <div class="field"><label>Request History Retention</label><select id="st-req-ret" title="How long raw request rows are kept. Older raw rows are purged, while overall token counts, costs, and breakdown statistics remain safely preserved in historic hourly rollups.">
            ${[[24,'24 hours'],[168,'1 week'],[720,'1 month'],[2160,'3 months'],[4320,'6 months'],[8760,'1 year'],[0,'All (no purge)']].map(([h, lbl]) => `<option value="${h}" ${(sto.request_retention_hours ?? 0) === h ? 'selected' : ''}>${lbl}</option>`).join('')}
          </select></div>
          <div class="field"><label>Retention Days (fallback)</label><input id="st-ret" type="number" value="${sto.retention_days ?? 90}" title="Fallback retention in days when Request History Retention is set to All." /></div>
          <div class="field"><label>Max Requests</label><input id="st-maxr" type="number" value="${sto.max_requests ?? 500000}" /></div>
          <div class="field"><label>Checkpoint Interval (sec)</label><input id="st-cp" type="number" value="${sto.checkpoint_interval_sec ?? 60}" /></div>
          <div class="field"><label>Backup Dir</label><input id="st-bdir" value="${esc(sto.backup_dir || '/data/backups')}" /></div>
          <div class="row" style="grid-column:1 / -1;">
            <label><input id="ss-csec" type="checkbox" ${sec.cookie_secure ? 'checked' : ''} /> Secure Cookie (HTTPS)</label>
            <label><input id="ss-th" type="checkbox" ${sec.trusted_header_sso ? 'checked' : ''} /> Trusted-Header SSO</label>
            <button class="btn primary sm" type="submit">Save Security & Storage</button>
            <button class="btn sm" type="button" data-close-sec>Cancel</button>
          </div>
        </form>`,
      },
      {
        key: 'helpers',
        title: 'Helper Nodes',
        summary: `<span class="pill">${hls.length} configured</span>`,
        body: () => `
        <div class="space-between mb">
          <span class="muted" style="font-size:12px;">Connect remote routeLLM containers running with <code>HELPER=true</code>.</span>
          <button class="btn primary sm" type="button" id="hlp-add-btn">+ Add Helper Node</button>
        </div>
        ${eh && eh._isNew ? `<div class="mb" style="padding:10px;border:1px solid var(--accent);border-radius:6px;">${buildHlpForm(eh)}</div>` : ''}
        <div class="table-wrap"><table>
          <thead><tr><th>Name</th><th>URL</th><th>Status</th><th>Options</th><th>Actions</th></tr></thead>
          <tbody>${hls.map((h: any) => {
            const st = hlpMap[h.id];
            const pill = !h.enabled ? `<span class="pill">disabled</span>`
              : st?.up ? `<span class="pill ok">UP · ${st.gpu_count || 0} GPU${st.gpu_count === 1 ? '' : 's'}</span>`
              : st?.error ? `<span class="pill err" title="${esc(st.error)}">DOWN</span>`
              : `<span class="pill">pending</span>`;
            const opts = [h.show_in_overview !== false ? 'overview' : '', h.show_in_system !== false ? 'system' : ''].filter(Boolean).join(', ') || 'none';
            const isEd = eh && !eh._isNew && eh.id === h.id;
            return `<tr>
              <td><strong>${esc(h.name)}</strong><div class="muted">${esc(h.id)}</div></td>
              <td><code>${esc(h.url)}</code></td>
              <td>${pill}</td>
              <td>${esc(opts)}</td>
              <td><div class="row">
                <button class="btn sm" type="button" data-edit-hlp="${esc(h.id)}">Edit</button>
                <button class="btn sm danger" type="button" data-del-hlp="${esc(h.id)}">Delete</button>
              </div></td>
            </tr>${isEd ? `<tr class="inline-edit-row"><td colspan="5">${buildHlpForm(eh)}</td></tr>` : ''}`;
          }).join('') || `<tr><td colspan="5" class="muted">No helper nodes yet. Deploy a routeLLM container with <code>HELPER=true</code> and add it here.</td></tr>`}</tbody>
        </table></div>`,
      },
      {
        key: 'mcp',
        title: 'MCP',
        summary: `<span class="pill ${snap.mcp?.enabled ? 'ok' : ''}">${snap.mcp?.enabled ? 'enabled' : 'disabled'}</span> <span class="muted">POST ${esc(window.location.origin)}/mcp</span>`,
        body: () => `<form id="mcp-form">
          <div class="field"><label><input id="mcp-enabled" type="checkbox" ${snap.mcp?.enabled ? 'checked' : ''} /> Allow read and write agent access</label></div>
          <div class="field"><label><input id="mcp-lan" type="checkbox" ${snap.mcp?.allow_lan !== false ? 'checked' : ''} /> Allow 0.0.0.0 / local-network connections</label></div>
          <div class="field"><label><input id="mcp-auth" type="checkbox" ${snap.mcp?.require_auth !== false ? 'checked' : ''} /> Require HTTP bearer authentication</label></div>
          <div class="field">
            <label>Bearer token</label>
            <input id="mcp-token" type="password" value="${esc(snap.mcp?.token || '')}" placeholder="Click Generate token or paste your own" style="max-width:440px;" />
          </div>
          <div class="row mt">
            <button class="btn sm" type="button" id="mcp-gen-btn">Generate token</button>
            <button class="btn sm" type="button" id="mcp-copy-btn">Copy MCP connection</button>
            <button class="btn primary sm" type="submit">Save MCP Settings</button>
            <button class="btn sm" type="button" data-close-sec>Cancel</button>
          </div>
          <div class="muted mt" style="font-size:11px;">LAN HTTP is unencrypted. Use trusted clients and keep authentication enabled.</div>
        </form>`,
      },
      {
        key: 'oidc',
        title: 'OIDC',
        summary: `<span class="pill ${oidc.enabled ? 'ok' : ''}">${oidc.enabled ? 'enabled' : 'disabled'}</span>${oidc.issuer_url ? ` <span class="muted">${esc(oidc.issuer_url)}</span>` : ''}`,
        body: () => `<form id="oidc-form" class="grid-2">
          <div class="field"><label>Issuer URL</label><input id="o-issuer" value="${esc(oidc.issuer_url || '')}" placeholder="https://auth.example.com" /></div>
          <div class="field"><label>Client ID</label><input id="o-client-id" value="${esc(oidc.client_id || '')}" placeholder="routellm" /></div>
          <div class="field"><label>Client Secret Ref (env:VAR or file:/path)</label><input id="o-secret-ref" value="${esc(oidc.client_secret_ref || '')}" placeholder="env:OIDC_CLIENT_SECRET" /></div>
          <div class="field"><label>Redirect / Callback URL</label><input id="o-redirect" value="${esc(oidc.redirect_url || '')}" placeholder="https://llm.example.com/api/v1/auth/oidc/callback" /></div>
          <div class="field"><label>Scopes (comma-separated)</label><input id="o-scopes" value="${esc((oidc.scopes || ['openid', 'profile', 'email', 'groups']).join(', '))}" /></div>
          <div class="field"><label>Group Claim</label><input id="o-claim" value="${esc(oidc.group_claim || 'groups')}" /></div>
          <div class="field"><label>Admin Groups (comma-separated)</label><input id="o-admin-groups" value="${esc((oidc.admin_groups || []).join(', '))}" placeholder="admins, llm-admins" /></div>
          <div class="field"><label>Viewer Groups (comma-separated)</label><input id="o-viewer-groups" value="${esc((oidc.viewer_groups || []).join(', '))}" placeholder="users, llm-viewers" /></div>
          <div class="row" style="grid-column:1 / -1;">
            <label><input id="o-enabled" type="checkbox" ${oidc.enabled ? 'checked' : ''} /> Enable OIDC / Authelia login</label>
            <button class="btn primary sm" type="submit">Save OIDC Settings</button>
            <button class="btn sm" type="button" data-close-sec>Cancel</button>
          </div>
        </form>`,
      },
      {
        key: 'notifications',
        title: 'Notifications',
        summary: `<span class="pill">${(snap.notifications?.channels || []).length} channels</span>`,
        body: () => `
        <div class="space-between mb">
          <span class="muted" style="font-size:12px;">Discord, ntfy, Gotify, Apprise, and Matrix alert channels.</span>
          <button class="btn primary sm" type="button" id="nt-add-btn">+ Add Notification</button>
        </div>
        ${this.editingNotif ? `
        <form id="notif-ch-form" class="mb" style="padding:12px;border:1px solid var(--accent);border-radius:6px;">
          <div class="space-between mb"><strong>${this.editingNotif.id ? `Edit Notification: ${esc(this.editingNotif.name)}` : 'Add Notification'}</strong><button class="btn sm" type="button" id="nc-cancel">Cancel</button></div>
          <div class="grid-2">
            <div class="field"><label>Name</label><input id="nc-name" value="${esc(this.editingNotif.name || '')}" placeholder="e.g. Homelab Discord" required /></div>
            <div class="field"><label>Server / Provider</label>
              <select id="nc-provider">
                ${['discord', 'ntfy', 'gotify', 'apprise', 'matrix'].map((p) => `<option value="${p}" ${(this.editingNotif.provider || 'discord') === p ? 'selected' : ''}>${p}</option>`).join('')}
              </select>
            </div>
            <div class="field"><label>URL / Homeserver / Webhook</label><input id="nc-url" value="${esc(this.editingNotif.url || '')}" placeholder="https://..." required /></div>
            <div class="field"><label>Token / Access Token (optional)</label><input id="nc-token" type="password" value="${esc(this.editingNotif.token || '')}" placeholder="Bearer / App / Matrix token" /></div>
            <div class="field"><label>Room ID (Matrix only)</label><input id="nc-room" value="${esc(this.editingNotif.room_id || '')}" placeholder="!roomid:matrix.org" /></div>
            <div class="field"><label>Targets (Apprise only, optional)</label><input id="nc-targets" value="${esc(this.editingNotif.targets || '')}" placeholder="tgram://..., slack://..." /></div>
            <div class="field"><label>GPU Temp Alert (°C, 0 = off)</label><input id="nc-temp" type="number" min="0" value="${this.editingNotif.on_gpu_temp_c || 0}" /></div>
          </div>
          <div class="row mt" style="gap:14px;">
            <label><input id="nc-enabled" type="checkbox" ${this.editingNotif.enabled !== false ? 'checked' : ''} /> Enabled</label>
            <label><input id="nc-cb" type="checkbox" ${this.editingNotif.on_circuit_open ? 'checked' : ''} /> Circuit Open</label>
            <label><input id="nc-vram" type="checkbox" ${this.editingNotif.on_vram_block ? 'checked' : ''} /> VRAM Block</label>
            <label><input id="nc-ep-down" type="checkbox" ${this.editingNotif.on_endpoint_down ? 'checked' : ''} /> Endpoint Down</label>
            <label><input id="nc-ep-up" type="checkbox" ${this.editingNotif.on_endpoint_up ? 'checked' : ''} /> Endpoint Up</label>
            <label title="Send a notification with previous and new $/1M rates whenever a model's price changes (OpenRouter sync or manual edit)."><input id="nc-price" type="checkbox" ${this.editingNotif.on_price_change ? 'checked' : ''} /> Price Change</label>
            <button class="btn primary sm" type="submit">Save Notification</button>
          </div>
        </form>` : ''}
        <div class="table-wrap"><table>
          <thead><tr><th>Name</th><th>Provider</th><th>Notify On</th><th>Status</th><th>Actions</th></tr></thead>
          <tbody>${(snap.notifications?.channels || []).map((ch: any) => {
            const evs: string[] = [];
            if (ch.on_endpoint_down) evs.push('down');
            if (ch.on_endpoint_up) evs.push('up');
            if (ch.on_circuit_open) evs.push('circuit');
            if (ch.on_vram_block) evs.push('vram');
            if (ch.on_price_change) evs.push('price');
            if (ch.on_gpu_temp_c > 0) evs.push(`${ch.on_gpu_temp_c}°C`);
            return `<tr>
              <td><strong>${esc(ch.name)}</strong><div class="muted" style="max-width:260px;overflow:hidden;text-overflow:ellipsis;">${esc(ch.url)}</div></td>
              <td><span class="pill">${esc(ch.provider)}</span></td>
              <td>${evs.length ? esc(evs.join(', ')) : '<span class="muted">none</span>'}</td>
              <td><span class="pill ${ch.enabled !== false ? 'ok' : ''}">${ch.enabled !== false ? 'enabled' : 'disabled'}</span></td>
              <td><div class="row">
                <button class="btn sm" type="button" data-edit-notif="${esc(ch.id)}">Edit</button>
                <button class="btn sm" type="button" data-test-notif="${esc(ch.id)}">Test</button>
                <button class="btn sm danger" type="button" data-del-notif="${esc(ch.id)}">Delete</button>
              </div></td>
            </tr>`;
          }).join('') || `<tr><td colspan="5" class="muted">No notifications configured yet. Click <strong>+ Add Notification</strong> to add Discord, ntfy, Gotify, Apprise, or Matrix.</td></tr>`}</tbody>
        </table></div>`,
      },
      {
        key: 'backups',
        title: 'Backups',
        summary: `${backupItems.length} backup(s) · Auto-backup ${sto.auto_backup_enabled ? (sto.auto_backup_schedule || 'daily') : 'off'}${sto.backup_keep_count ? ` · keep ${sto.backup_keep_count}` : ''}`,
        body: () => `
        <div class="space-between mb">
          <div><strong>Server Backups</strong> <span class="muted mono" style="font-size:11px;">${esc(backupDir)}</span></div>
          <div class="row">
            <button class="btn primary sm" type="button" id="backup-btn">Create Backup</button>
            <a class="btn sm" href="/api/v1/config/export" target="_blank">Export Config</a>
          </div>
        </div>
        <form id="backup-cfg-form" class="mb" style="display:flex;flex-direction:column;gap:10px;padding:10px;border:1px solid var(--border);border-radius:6px;background:var(--surface-2);">
          <div class="row" style="gap:12px;flex-wrap:wrap;align-items:center;">
            <label title="Automatically create scheduled full DB + JSON config backups."><input id="bk-auto-en" type="checkbox" ${sto.auto_backup_enabled ? 'checked' : ''} /> Auto-backup (DB + Config)</label>
            <label class="muted">Schedule: <select id="bk-sched" title="How often scheduled auto-backups run.">
              <option value="hourly" ${(sto.auto_backup_schedule || 'daily') === 'hourly' ? 'selected' : ''}>Hourly</option>
              <option value="daily" ${(sto.auto_backup_schedule || 'daily') === 'daily' ? 'selected' : ''}>Daily</option>
              <option value="weekly" ${(sto.auto_backup_schedule || 'daily') === 'weekly' ? 'selected' : ''}>Weekly</option>
            </select></label>
            <label class="muted">Time: <input id="bk-time" type="time" value="${esc(sto.auto_backup_time || '03:00')}" title="Time of day to run daily/weekly auto-backups." /></label>
          </div>
          <div class="row" style="gap:12px;flex-wrap:wrap;align-items:center;">
            <label class="muted">Keep Scheduled (auto): <input id="bk-keep" type="number" min="0" max="500" value="${sto.backup_keep_count ?? 20}" style="width:66px;" title="Max scheduled auto-backup pairs (DB+Config) to keep. 0 = unlimited." /></label>
            <label class="muted">Keep Manual: <input id="bk-keep-manual" type="number" min="0" max="500" value="${sto.backup_keep_manual ?? 0}" style="width:66px;" title="Max manual backup pairs (DB+Config) to keep. 0 = unlimited." /></label>
            <label class="muted">Keep User Edits: <input id="bk-keep-edit" type="number" min="0" max="500" value="${sto.backup_keep_edit ?? 0}" style="width:66px;" title="Max config-edit JSON backups to keep. 0 = unlimited." /></label>
            <label class="muted">Keep AI Edits: <input id="bk-keep-ai" type="number" min="0" max="500" value="${sto.backup_keep_ai ?? 0}" style="width:66px;" title="Max AI edit JSON backups to keep. 0 = unlimited." /></label>
            <span class="muted" style="font-size:10px;">(0 = keep all)</span>
            <button class="btn primary sm" type="submit" style="margin-left:auto;">Save Backup Policy</button>
          </div>
        </form>
        <div class="row mb" style="gap:6px;flex-wrap:wrap;align-items:center;">
          <span class="muted" style="font-size:11px;">Filter:</span>
          ${([['all','All'],['auto','Scheduled'],['manual','Manual'],['ai','AI'],['config-edit','Config Edit']] as const).map(([k, lbl]) =>
            `<button class="btn sm ${this.backupFilter === k ? 'primary' : ''}" type="button" data-bk-filter="${k}">${lbl}</button>`
          ).join('')}
        </div>
        ${(() => {
          const filteredItems = this.backupFilter === 'all' ? backupItems : backupItems.filter((b: any) => (b.kind || 'legacy') === this.backupFilter);
          if (!filteredItems.length) return `<div class="muted" style="padding:10px;">No backups match this filter.</div>`;
          const grpMap = new Map<string, { base: string; kind: string; mod: string; items: any[] }>();
          for (const b of filteredItems) {
            const base = String(b.name).replace(/\.(db|json)$/i, '');
            let g = grpMap.get(base);
            if (!g) {
              g = { base, kind: b.kind || 'legacy', mod: b.modified_at, items: [] };
              grpMap.set(base, g);
            }
            if (b.modified_at > g.mod) g.mod = b.modified_at;
            g.items.push(b);
          }
          const groupsList = Array.from(grpMap.values()).sort((a, b) => (b.mod || '').localeCompare(a.mod || ''));
          return groupsList.map((g) => {
            const kindCls = g.kind === 'auto' ? 'ok' : g.kind === 'ai' ? 'accent' : g.kind === 'config-edit' ? 'warn' : '';
            const sorted = [...g.items].sort((a, b) => (a.format === 'json' ? -1 : 1) - (b.format === 'json' ? -1 : 1));
            return `<div class="backup-group">
              <div class="backup-group-head">
                <div class="row" style="gap:8px;">
                  <span class="pill ${kindCls}">${esc(g.kind)}</span>
                  <strong class="mono">${esc(g.base)}</strong>
                  <span class="muted" style="font-size:11px;">${sorted.length === 2 ? 'Config + DB' : (sorted[0]?.format === 'json' ? 'Config only' : 'DB only')}</span>
                </div>
                <span class="muted" style="font-size:11px;">${esc(shortDate(g.mod))} ${esc(shortTime(g.mod))}</span>
              </div>
              ${sorted.map((b: any) => {
                const mb = b.size_bytes >= 1048576 ? `${(b.size_bytes / 1048576).toFixed(2)} MB` : `${Math.round((b.size_bytes || 0) / 1024)} KB`;
                const isJSON = (b.format || (String(b.name).endsWith('.json') ? 'json' : 'db')) === 'json';
                return `<div class="backup-group-row">
                  <div class="row" style="gap:8px;min-width:0;">
                    <span class="pill">${isJSON ? 'Config' : 'DB'}</span>
                    <span class="mono" style="overflow-wrap:anywhere;">${esc(b.name)}</span>
                  </div>
                  <div class="row" style="gap:8px;">
                    <span class="mono muted">${mb}</span>
                    <a class="btn sm" href="/api/v1/backups/download/${encodeURIComponent(b.name)}" download="${esc(b.name)}">Download</a>
                    <button class="btn sm" type="button" data-restore-backup="${esc(b.name)}">Restore</button>
                    <button class="btn sm danger" type="button" data-del-backup="${esc(b.name)}">Delete</button>
                  </div>
                </div>`;
              }).join('')}
            </div>`;
          }).join('');
        })()}`,
      },
      {
        key: 'config',
        title: 'Configuration',
        summary: `Snapshot v${snap.version} · Raw JSON editor (auto-backs up on save)`,
        body: () => `
        <div class="space-between mb">
          <strong>Configuration Snapshot (v${snap.version})</strong>
          <div class="row">
            <button class="btn sm" id="cancel-cfg-btn">Cancel</button>
            <button class="btn primary sm" id="save-cfg-btn">Validate & Save Snapshot</button>
          </div>
        </div>
        <textarea id="cfg-json" class="code-box" style="width:100%;min-height:340px;">${esc(this.configDraft)}</textarea>`,
      },
    ];

    return `
      <div class="card mb">
        <div class="card-title"><span>System & Overview Refresh Rate</span><span class="pill">v${esc(this.appVersion)} · ${snap.power?.refresh_interval_sec || this.refreshSec}s</span></div>
        <form id="refresh-form" class="row">
          <label class="muted">Auto-refresh interval (seconds, 1–300): <input id="set-refresh" type="number" min="1" max="300" value="${snap.power?.refresh_interval_sec || this.refreshSec}" style="width:90px;" /></label>
          <button class="btn primary sm" type="submit">Save Refresh Rate</button>
        </form>
      </div>
      <div class="card">
        <div class="table-wrap"><table>
          <thead><tr><th>Setting</th><th>Summary</th><th style="width:100px;">Action</th></tr></thead>
          <tbody>
            ${sections.map((secItem) => {
              const isOpen = secOpen(secItem.key);
              return `<tr>
                <td><strong>${esc(secItem.title)}</strong></td>
                <td class="muted">${secItem.summary}</td>
                <td><button class="btn sm ${isOpen ? 'primary' : ''}" type="button" data-toggle-sec="${secItem.key}">${isOpen ? 'Close' : 'Edit'}</button></td>
              </tr>${isOpen ? `<tr class="inline-edit-row"><td colspan="3" style="padding:14px;">${secItem.body()}</td></tr>` : ''}`;
            }).join('')}
          </tbody>
        </table></div>
      </div>`;
  }

  private async viewCustomSection(id: string): Promise<string> {
    const cs = this.customSections.find((x) => x.id === id);
    if (!cs) return `<div class="toast err">Custom section not found.</div>`;
    const widgets = cs.widgets || [];
    const blocks: string[] = [];
    let ovCache: any = null;
    let sysCache: any = null;
    let stCache: any = null;
    let reqCache: any = null;
    const getOv = async () => ovCache || (ovCache = await api(`/api/v1/overview?limit=${this.recentLimit}`));
    const getSys = async () => sysCache || (sysCache = await api(`/api/v1/system?range=${encodeURIComponent(this.sysRange)}`));
    const getSt = async () => stCache || (stCache = await api(`/api/v1/stats?range=${encodeURIComponent(this.statsRange)}`));
    const getReqs = async () => reqCache || (reqCache = await api('/api/v1/requests?limit=10'));
    const barMini = (title: string, rows: any[], color = 'var(--green)') => {
      const max = Math.max(...rows.map((r: any) => r.total_tokens || ((r.input_tokens || 0) + (r.output_tokens || 0)) || 0), 1);
      return `<div class="card"><div class="card-title"><span>${esc(title)}</span></div>${rows.length ? rows.map((r: any) => {
        const tot = r.total_tokens || ((r.input_tokens || 0) + (r.output_tokens || 0)) || 0;
        return `<div class="bar-row"><span class="muted">${esc(r.key)} (${r.requests || 0})</span><div class="bar-track"><div class="bar-fill" style="width:${Math.round((tot / max) * 100)}%;background:${color}"></div></div><span class="bar-val">${fmtTok(tot)}</span></div>`;
      }).join('') : `<div class="muted">No data</div>`}</div>`;
    };
    for (const w of widgets) {
      if (w === 'overview:slots') {
        const ov = await getOv();
        blocks.push(`<div class="card"><div class="card-title"><span>Backend Slots</span></div>${(ov.groups || []).map((g: any) => `<div class="space-between" style="margin:4px 0;"><strong>${esc(g.name)}</strong><span class="pill">${g.active}/${g.capacity} active · q=${g.queued}</span></div>`).join('')}</div>`);
      } else if (w === 'overview:gpus') {
        const ov = await getOv();
        const gpus: any[] = ov.system?.gpus || [];
        for (const g of gpus) {
          const vPct = g.mem_total_mib ? Math.round((g.mem_used_mib / g.mem_total_mib) * 100) : 0;
          blocks.push(`<div class="card"><div class="space-between"><strong>${esc(g.name)}</strong><span class="pill">${g.temp_c}°C · ${Math.round(g.power_w || 0)}W</span></div><div class="hero-sub mt">Load ${g.util_pct}% · VRAM ${(g.mem_used_mib/1024).toFixed(1)}/${(g.mem_total_mib/1024).toFixed(1)} GiB</div><div class="slot-bar"><div class="slot-fill" style="width:${vPct}%;background:var(--purple)"></div></div></div>`);
        }
      } else if (w === 'overview:throughput') {
        const ov = await getOv();
        const rec: any[] = ov.recent_requests || [];
        const dec = rec.map((r) => r.decode_tps || 0).reverse();
        const pre = rec.map((r) => r.prefill_tps || 0).reverse();
        blocks.push(`<div class="card"><div class="card-title"><span>Decode Throughput</span></div>${sparklineSVG(dec, 'var(--accent)', 56, rec.map((r) => fmtTime(r.started_at)).reverse())}</div>`);
        blocks.push(`<div class="card"><div class="card-title"><span>Prefill Throughput</span></div>${sparklineSVG(pre, 'var(--green)', 56, rec.map((r) => fmtTime(r.started_at)).reverse())}</div>`);
      } else if (w === 'system:host') {
        const sys = await getSys();
        const h = sys.current?.system || {};
        blocks.push(`<div class="card"><div class="card-title"><span>Host CPU & Memory</span><span class="pill">${h.cpu_cores || '—'} cores</span></div><div class="hero-value">${(h.cpu_pct || 0).toFixed(1)}<span class="hero-unit">% CPU</span></div><div class="hero-sub">RAM ${h.mem_used_mib ? (h.mem_used_mib/1024).toFixed(1) : '—'} / ${h.mem_total_mib ? (h.mem_total_mib/1024).toFixed(1) : '—'} GiB</div></div>`);
      } else if (w === 'system:cpu') {
        const sys = await getSys();
        const h = sys.current?.system || {};
        const pts = (sys.history || []).map((s: any) => s.cpu_pct || 0);
        const lbls = (sys.history || []).map((s: any) => fmtTime(s.ts));
        blocks.push(`<div class="card"><div class="card-title"><span>Host CPU</span><span class="pill">${h.cpu_cores || '—'} cores</span></div><div class="hero-value">${(h.cpu_pct || 0).toFixed(1)}<span class="hero-unit">%</span></div>${sparklineSVG(pts, 'var(--green)', 56, lbls)}</div>`);
      } else if (w === 'system:mem') {
        const sys = await getSys();
        const h = sys.current?.system || {};
        const pts = (sys.history || []).map((s: any) => s.mem_used_mib ? s.mem_used_mib / 1024 : 0);
        const lbls = (sys.history || []).map((s: any) => fmtTime(s.ts));
        blocks.push(`<div class="card"><div class="card-title"><span>System Memory</span><span class="pill">${h.mem_total_mib ? (h.mem_total_mib/1024).toFixed(1) : '—'} GiB</span></div><div class="hero-value">${h.mem_used_mib ? (h.mem_used_mib/1024).toFixed(1) : '—'}<span class="hero-unit">GiB</span></div>${sparklineSVG(pts, 'var(--purple)', 56, lbls)}</div>`);
      } else if (w === 'system:total_power') {
        const sys = await getSys();
        const ps = sys.power_summary || {};
        const pts = (sys.history || []).map((s: any) => s.total_power_w || 0);
        const lbls = (sys.history || []).map((s: any) => fmtTime(s.ts));
        blocks.push(`<div class="card"><div class="card-title"><span>Total GPU Power</span><span class="pill">${esc(ps.current_tier || '')}</span></div><div class="hero-value">${(sys.current?.total_power_w || 0).toFixed(1)}<span class="hero-unit">W</span></div>${sparklineSVG(pts, 'var(--accent)', 56, lbls)}</div>`);
      } else if (w === 'system:power') {
        const sys = await getSys();
        const ps = sys.power_summary || {};
        blocks.push(`<div class="card"><div class="card-title"><span>Electricity Cost</span><span class="pill">${esc(ps.current_tier || '')}</span></div><div class="hero-value" style="color:var(--green)">${esc(ps.currency || '$')}${(ps.total_cost || 0).toFixed(2)}</div><div class="hero-sub">${(ps.total_kwh || 0).toFixed(4)} kWh · avg ${(ps.avg_power_w || 0).toFixed(1)} W</div></div>`);
      } else if (w === 'stats:summary') {
        const st = await getSt();
        blocks.push(`<div class="card" data-card-key="tokens-requests"><div class="card-title"><span>Tokens & Requests (${esc(this.statsRange)})</span></div><div class="hero-value">${fmtTok((st.input_tokens || 0) + (st.output_tokens || 0))}</div><div class="hero-sub">${st.total_requests || 0} requests · Net $${(st.net_savings || 0).toFixed(2)}</div></div>`);
      } else if (w === 'stats:tokens') {
        const st = await getSt();
        const ts = st.time_series || [];
        blocks.push(`<div class="card"><div class="card-title"><span>Total Tokens</span><span class="pill">${ts.length} pts</span></div><div class="hero-value">${fmtTok((st.input_tokens || 0) + (st.output_tokens || 0))}</div>${sparklineSVG(ts.map((b: any) => (b.input_tokens || 0) + (b.output_tokens || 0)), 'var(--accent)', 64, ts.map((b: any) => b.bucket))}</div>`);
      } else if (w === 'stats:requests') {
        const st = await getSt();
        const ts = st.time_series || [];
        blocks.push(`<div class="card"><div class="card-title"><span>Requests</span><span class="pill">${st.total_requests || 0} req</span></div><div class="hero-value">${st.total_requests || 0}</div>${sparklineSVG(ts.map((b: any) => b.requests || 0), 'var(--green)', 64, ts.map((b: any) => b.bucket))}</div>`);
      } else if (w === 'stats:savings') {
        const st = await getSt();
        const cur = st.currency || '$';
        const sav = Number(st.estimated_cost_usd || 0);
        const elec = Number(st.electricity_cost_usd || 0);
        const net = sav - elec;
        blocks.push(`<div class="card"><div class="card-title"><span>Estimated Cost Savings</span></div><div class="space-between"><span class="muted">API Savings</span><strong class="mono" style="color:var(--green)">${esc(cur)}${sav.toFixed(2)}</strong></div><div class="space-between mt"><span class="muted">Electricity</span><strong class="mono" style="color:var(--yellow)">${esc(cur)}${elec.toFixed(2)}</strong></div><div class="space-between mt" style="border-top:1px solid var(--border);padding-top:6px;"><span>Net Savings</span><strong class="mono">${esc(cur)}${net.toFixed(2)}</strong></div></div>`);
      } else if (w === 'stats:by_app') {
        const st = await getSt();
        blocks.push(barMini('Token Usage per Application', st.by_app || [], 'var(--green)'));
      } else if (w === 'stats:by_endpoint') {
        const st = await getSt();
        blocks.push(barMini('Token Usage per Endpoint', st.by_endpoint || [], 'var(--accent)'));
      } else if (w === 'stats:by_virtual') {
        const st = await getSt();
        blocks.push(barMini('Token Usage per Virtual Model', st.by_virtual_model || [], 'var(--accent)'));
      } else if (w === 'stats:by_alias') {
        const st = await getSt();
        blocks.push(barMini('Token Usage per Real Alias / Model', st.by_alias || [], 'var(--green)'));
      } else if (w === 'stats:latency') {
        const st = await getSt();
        blocks.push(`<div class="card span-3"><div class="card-title"><span>Latency & Throughput Percentiles</span></div><div class="row mono" style="gap:24px;"><span>Duration p50/p95/p99: ${Math.round(st.duration_p50_ms || 0)} / ${Math.round(st.duration_p95_ms || 0)} / ${Math.round(st.duration_p99_ms || 0)} ms</span><span>TTFT p50/p95/p99: ${st.ttft_p50_ms != null ? `${Math.round(st.ttft_p50_ms)} / ${Math.round(st.ttft_p95_ms)} / ${Math.round(st.ttft_p99_ms)} ms` : '—'}</span></div></div>`);
      } else if (w === 'requests:recent') {
        const res = await getReqs();
        blocks.push(`<div class="card span-3"><div class="card-title"><span>Recent Requests</span></div>${this.renderRequestTable(res.items || [], true)}</div>`);
      }
    }
    return `
      <div class="space-between mb">
        <strong>${esc(cs.name)}</strong>
        <div class="row">
          <button class="btn primary sm" id="open-widget-picker" data-cs-id="${esc(cs.id)}">+ Add / Edit Boxes</button>
          <button class="btn sm danger" id="delete-custom-sec" data-cs-id="${esc(cs.id)}" data-cs-name="${esc(cs.name)}">Delete Section</button>
        </div>
      </div>
      ${blocks.length ? `<div class="grid-2">${blocks.join('')}</div>` : `<div class="card"><p class="muted">No boxes added yet. Click <strong>+ Add / Edit Boxes</strong> to choose cards from any section.</p></div>`}`;
  }

  private renderWidgetPickerModal(csId: string): string {
    const cs = this.customSections.find((x) => x.id === csId);
    const chosen = new Set(cs?.widgets || []);
    const groups: Array<[string, Array<[string, string]>]> = [
      ['Overview', [
        ['overview:slots', 'Backend Slots (Strata / Basalt / Embed / Rerank / Decision)'],
        ['overview:gpus', 'Per-GPU Live Cards (Load / Temp / Power / VRAM)'],
        ['overview:throughput', 'Decode & Prefill Throughput Sparklines'],
        ['requests:recent', 'Recent Requests Table (10 rows)'],
      ]],
      ['System', [
        ['system:host', 'Host CPU & System Memory (Combined)'],
        ['system:cpu', 'Host CPU Chart'],
        ['system:mem', 'System Memory Chart'],
        ['system:total_power', 'Total GPU Power Chart'],
        ['system:power', 'Electricity Cost, Per-GPU Breakdown & TOU Tier'],
      ]],
      ['Statistics', [
        ['stats:summary', 'Tokens, Requests & Net Savings Summary'],
        ['stats:tokens', 'Total Tokens Over Time'],
        ['stats:requests', 'Requests Over Time'],
        ['stats:savings', 'Estimated Cost Savings (per-model & electricity)'],
        ['stats:by_app', 'Token Usage per Application'],
        ['stats:by_endpoint', 'Token Usage per Endpoint'],
        ['stats:by_virtual', 'Token Usage per Virtual Model (LLM:*)'],
        ['stats:by_alias', 'Token Usage per Real Alias / Model'],
        ['stats:latency', 'Latency & Throughput Percentiles'],
      ]],
    ];
    return `<div class="modal-backdrop" id="wp-backdrop">
      <div class="modal-box">
        <div class="space-between mb"><strong>Add Boxes to "${esc(cs?.name || 'Custom')}"</strong><button class="btn sm" id="wp-cancel">Cancel</button></div>
        <form id="wp-form">
          <div class="wp-scroll">
          ${groups.map(([sec, items]) => `
            <div class="muted" style="font-size:10px;text-transform:uppercase;letter-spacing:0.08em;margin:10px 0 4px 0;">${sec}</div>
            ${items.map(([id, label]) => `
              <label class="row" style="padding:7px 9px;border:1px solid var(--border);border-radius:6px;margin-bottom:5px;cursor:pointer;">
                <input type="checkbox" name="w" value="${id}" ${chosen.has(id) ? 'checked' : ''} />
                <span>${label}</span>
              </label>`).join('')}
          `).join('')}
          </div>
          <div class="row mt" style="justify-content:flex-end;">
            <button class="btn sm" type="button" id="wp-cancel-2">Cancel</button>
            <button class="btn primary sm" type="submit">Save Boxes</button>
          </div>
        </form>
      </div>
    </div>`;
  }

  private deriveCardKey(card: HTMLElement, seen: Map<string, number>): string {
    const explicit = card.dataset.cardKey;
    if (explicit) return explicit;
    const subText = card.querySelector('.hero-sub')?.textContent || '';
    const grpMatch = subText.match(/\bgroup=([A-Za-z0-9_.:-]+)/);
    let base = '';
    if (grpMatch) {
      base = `group:${grpMatch[1]}`;
    } else {
      // Check selectors in strict priority order: .card-title (with pill/btn/row stripped) must come before body strong/span elements.
      const heading =
        card.querySelector('.card-title > span:not(.pill)') ||
        card.querySelector('.card-title') ||
        card.querySelector('.space-between > strong') ||
        card.querySelector('.space-between > span:not(.pill)') ||
        card.querySelector('strong');
      let raw = '';
      if (heading) {
        const clone = heading.cloneNode(true) as HTMLElement;
        clone.querySelectorAll('.pill, .btn, .row').forEach((el) => el.remove());
        raw = (clone.textContent || '').trim().toLowerCase();
      }
      base = raw.replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '') || 'card';
    }
    const n = (seen.get(base) || 0) + 1;
    seen.set(base, n);
    return n === 1 ? base : `${base}-${n}`;
  }

  private applyCardLayout() {
    const container = this.root.querySelector('#main-container') as HTMLElement | null;
    if (!container) return;
    const key = this.tab as string;
    const cfg = this.cardLayouts[key] || { order: [], spans: {}, hidden: [], min: [] };
    const cards = Array.from(container.querySelectorAll('.card')) as HTMLElement[];
    if (!cards.length) return;

    // Assign stable semantic key (survives adding/removing GPUs, helpers, or UI cards)
    // AND capture each card's natural width inside a 6-column grid.
    const seen = new Map<string, number>();
    const cardByKey = new Map<string, HTMLElement>();
    const defaultSpans = new Map<string, number>();
    cards.forEach((card) => {
      const ck = this.deriveCardKey(card, seen);
      card.dataset.cardKey = ck;
      cardByKey.set(ck, card);
      const p = card.parentElement;
      let nat = 6;
      if (card.classList.contains('span-3')) nat = 6;
      else if (card.classList.contains('span-2')) nat = 4;
      else if (p?.classList.contains('grid-3')) nat = 2;
      else if (p?.classList.contains('grid-2')) nat = 3;
      defaultSpans.set(ck, nat);
    });

    const normalizeSpan = (raw: number | undefined, fallback: number): number => {
      if (raw == null) return fallback;
      if (raw === 1) return 2;
      if (raw === 2 || raw === 3 || raw === 4 || raw === 6) return raw;
      return fallback;
    };

    const hasCustomOrder = Array.isArray(cfg.order) && cfg.order.length > 0;
    const hasCustomSpans = Object.keys(cfg.spans || {}).length > 0;
    if (this.layoutEdit || hasCustomOrder || hasCustomSpans) {
      const grid = document.createElement('div');
      grid.className = 'grid-6 mt';
      grid.id = 'unified-layout-grid';
      const layoutBar = container.querySelector('.layout-bar');
      const orderedCards = hasCustomOrder
        ? cfg.order.map((ck) => cardByKey.get(ck)).filter((c): c is HTMLElement => Boolean(c))
        : [];
      for (const c of cards) {
        if (!orderedCards.includes(c)) orderedCards.push(c);
      }
      const oldWrappers = new Set<HTMLElement>();
      for (const c of orderedCards) {
        if (c.parentElement && c.parentElement !== container) oldWrappers.add(c.parentElement);
        c.classList.remove('span-1', 'span-2', 'span-3', 'col-span-2', 'col-span-3', 'col-span-4', 'col-span-6');
        const ck = c.dataset.cardKey || '';
        const effSpan = normalizeSpan(cfg.spans[ck], defaultSpans.get(ck) || 6);
        c.classList.add(`col-span-${effSpan}`);
        grid.appendChild(c);
      }
      for (const ow of oldWrappers) {
        if (ow.children.length === 0) ow.remove();
      }
      if (layoutBar) container.insertBefore(grid, layoutBar);
      else container.appendChild(grid);
    }

    const activeCards = Array.from(container.querySelectorAll('.card')) as HTMLElement[];
    activeCards.forEach((card) => {
      const ck = card.dataset.cardKey || '';
      const effSpan = normalizeSpan(cfg.spans[ck], defaultSpans.get(ck) || 6);
      const isHidden = (cfg.hidden || []).includes(ck) || (cfg.min || []).includes(ck);
      if (isHidden && !this.layoutEdit) {
        card.style.display = 'none';
      } else {
        card.style.display = '';
      }
      if (this.layoutEdit) {
        card.draggable = true;
        card.style.opacity = isHidden ? '0.5' : '';
        const bar = document.createElement('div');
        bar.className = 'card-handle-bar';
        bar.innerHTML = `<span class="drag-grip" title="Drag to reorder anywhere">⋮⋮ Drag</span>
          <div class="row" style="gap:3px;">
            <button class="btn sm ${effSpan === 2 ? 'primary' : ''}" type="button" data-cspan="${esc(ck)}|2" title="1/3 row">1/3</button>
            <button class="btn sm ${effSpan === 3 ? 'primary' : ''}" type="button" data-cspan="${esc(ck)}|3" title="1/2 row">1/2</button>
            <button class="btn sm ${effSpan === 4 ? 'primary' : ''}" type="button" data-cspan="${esc(ck)}|4" title="2/3 row">2/3</button>
            <button class="btn sm ${effSpan === 6 ? 'primary' : ''}" type="button" data-cspan="${esc(ck)}|6" title="Full row">Full</button>
            <button class="btn sm ${isHidden ? 'primary' : ''}" type="button" data-chide="${esc(ck)}">${isHidden ? 'Restore' : 'Hide'}</button>
          </div>`;
        card.prepend(bar);
        card.addEventListener('dragstart', (e) => {
          this.dragKey = ck;
          card.classList.add('dragging');
          e.dataTransfer?.setData('text/plain', ck);
          if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move';
        });
        card.addEventListener('dragend', () => { card.classList.remove('dragging'); this.dragKey = null; });
        card.addEventListener('dragover', (e) => { e.preventDefault(); card.classList.add('drag-over'); });
        card.addEventListener('dragleave', () => card.classList.remove('drag-over'));
        card.addEventListener('drop', (e) => {
          e.preventDefault();
          card.classList.remove('drag-over');
          if (!this.dragKey || this.dragKey === ck) return;
          const grid = card.parentElement!;
          const src = Array.from(grid.querySelectorAll('.card')).find((el) => (el as HTMLElement).dataset.cardKey === this.dragKey);
          if (!src) return;
          const children = Array.from(grid.children);
          if (children.indexOf(src) < children.indexOf(card)) card.after(src);
          else card.before(src);
          const newOrder = Array.from(grid.querySelectorAll('.card')).map((el) => (el as HTMLElement).dataset.cardKey || '').filter(Boolean);
          const c = this.cardLayouts[key] || { order: [], spans: {}, hidden: [], min: [] };
          c.order = newOrder;
          this.cardLayouts[key] = c;
        });
      }
    });
    if (this.layoutEdit) {
      container.querySelectorAll('button[data-cspan]').forEach((b) => b.addEventListener('click', () => {
        const raw = (b as HTMLElement).dataset.cspan || '';
        const sep = raw.lastIndexOf('|');
        const ck = sep >= 0 ? raw.slice(0, sep) : raw;
        const ss = Number(sep >= 0 ? raw.slice(sep + 1) : 6);
        const c = this.cardLayouts[key] || { order: [], spans: {}, hidden: [], min: [] };
        c.spans[ck] = ss;
        this.cardLayouts[key] = c;
        void this.render();
      }));
      container.querySelectorAll('button[data-chide]').forEach((b) => b.addEventListener('click', () => {
        const ck = (b as HTMLElement).dataset.chide || '';
        const c = this.cardLayouts[key] || { order: [], spans: {}, hidden: [], min: [] };
        const wasHidden = (c.hidden || []).includes(ck) || (c.min || []).includes(ck);
        c.hidden = wasHidden ? (c.hidden || []).filter((x) => x !== ck) : [...(c.hidden || []), ck];
        c.min = (c.min || []).filter((x) => x !== ck);
        this.cardLayouts[key] = c;
        void this.render();
      }));
    }
  }

  private async viewAudit(): Promise<string> {
    const res = await api('/api/v1/audit?limit=100');
    const items: any[] = res.items || [];
    return `
      <div class="card">
        <div class="card-title">Audit Log</div>
        <div class="table-wrap"><table>
          <thead><tr><th>Time</th><th>Actor</th><th>Action</th><th>Target</th><th>Summary</th></tr></thead>
          <tbody>${items.map((e) => `<tr>
            <td>${esc(shortTime(e.created_at))}</td>
            <td>${esc(e.actor)}</td>
            <td><span class="pill">${esc(e.action)}</span></td>
            <td>${esc(e.target_type)}:${esc(e.target_id)}</td>
            <td>${esc(e.summary)}</td>
          </tr>`).join('') || '<tr><td colspan="5" class="muted">No audit events yet.</td></tr>'}</tbody>
        </table></div>
      </div>`;
  }

  private bindTabHandlers() {
    this.root.querySelector('#copy-base-url')?.addEventListener('click', async (e) => {
      const url = (e.currentTarget as HTMLElement).dataset.url || '';
      try { await navigator.clipboard.writeText(url); this.notify(`Copied ${url}`); } catch { this.notify(url); }
      void this.render();
    });
    this.root.querySelector('#req-limit-sel')?.addEventListener('change', (e) => {
      const n = Number((e.target as HTMLSelectElement).value);
      this.reqLimit = isNaN(n) ? 50 : n;
      this.reqPage = 0;
      localStorage.setItem('routellm_req_limit', String(this.reqLimit));
      void this.render();
    });
    this.root.querySelector('#req-prev')?.addEventListener('click', () => {
      if (this.reqPage > 0) this.reqPage--;
      void this.render();
    });
    this.root.querySelector('#req-next')?.addEventListener('click', () => {
      this.reqPage++;
      void this.render();
    });
    this.root.querySelector('#st-apply-dates')?.addEventListener('click', () => {
      this.statsFrom = (this.root.querySelector('#st-from') as HTMLInputElement).value;
      this.statsTo = (this.root.querySelector('#st-to') as HTMLInputElement).value;
      void this.render();
    });
    this.root.querySelectorAll('button[data-edit-app]').forEach((b) => {
      b.addEventListener('click', async () => {
        const id = (b as HTMLElement).dataset.editApp!;
        if (this.editingApp && this.editingApp.id === id) { this.editingApp = null; void this.render(); return; }
        const appsRes = await api('/api/v1/apps');
        this.editingApp = (appsRes.items || []).find((x: any) => x.id === id) || null;
        void this.render();
      });
    });
    this.root.querySelector('#ea-cancel')?.addEventListener('click', () => { this.editingApp = null; void this.render(); });
    this.root.querySelector('#edit-app-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      if (!this.editingApp) return;
      const allowed = csvList((this.root.querySelector('#ea-allowed') as HTMLInputElement).value);
      const rpm_limit = Math.max(0, Number((this.root.querySelector('#ea-rpm') as HTMLInputElement).value) || 0);
      const tpm_limit = Math.max(0, Number((this.root.querySelector('#ea-tpm') as HTMLInputElement).value) || 0);
      const daily_token_limit = Math.max(0, Number((this.root.querySelector('#ea-daily') as HTMLInputElement).value) || 0);
      const enabled = (this.root.querySelector('#ea-enabled') as HTMLInputElement).checked;
      try {
        await api(`/api/v1/apps/${this.editingApp.id}`, {
          method: 'PUT',
          body: JSON.stringify({ ...this.editingApp, allowed_models: allowed.length ? allowed : ['*'], rpm_limit, tpm_limit, daily_token_limit, enabled }),
        });
        this.notify(`Updated app ${this.editingApp.name}.`);
        this.editingApp = null;
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelectorAll('button[data-copy-cred]').forEach((b) => {
      b.addEventListener('click', async () => {
        const id = (b as HTMLElement).dataset.copyCred!;
        try {
          let key = this.revealedKeys[id];
          if (!key) {
            const res = await api(`/api/v1/credentials/${id}/reveal`);
            key = res.api_key;
          }
          await navigator.clipboard.writeText(key);
          this.notify('API key copied to clipboard.');
        } catch (err: any) { this.notify(err.message, true); }
        void this.render();
      });
    });
    this.root.querySelectorAll('button[data-del-cred]').forEach((b) => {
      b.addEventListener('click', async () => {
        const id = (b as HTMLElement).dataset.delCred!;
        if (!confirm('Permanently delete this API key? This cannot be undone.')) return;
        try {
          await api(`/api/v1/credentials/${id}`, { method: 'DELETE' });
          delete this.revealedKeys[id];
          this.notify('API key permanently deleted.');
        } catch (err: any) { this.notify(err.message, true); }
        void this.render();
      });
    });
    this.root.querySelectorAll('button[data-toggle-rule]').forEach((b) => {
      b.addEventListener('click', async () => {
        const id = (b as HTMLElement).dataset.toggleRule!;
        const snap = structuredClone(this.cachedSnap);
        for (const r of snap.routing_rules || []) {
          if (r.id === id) r.enabled = !r.enabled;
        }
        try { await this.saveSnapshot(snap, `Toggle rule ${id}`); } catch (err: any) { this.notify(err.message, true); }
        void this.render();
      });
    });
    this.root.querySelectorAll('button[data-del-rule]').forEach((b) => {
      b.addEventListener('click', async () => {
        const id = (b as HTMLElement).dataset.delRule!;
        if (!confirm(`Delete routing rule "${id}"?`)) return;
        const snap = structuredClone(this.cachedSnap);
        snap.routing_rules = (snap.routing_rules || []).filter((r: any) => r.id !== id);
        try { await this.saveSnapshot(snap, `Delete rule ${id}`); } catch (err: any) { this.notify(err.message, true); }
        void this.render();
      });
    });
    this.root.querySelector('#toggle-revoked')?.addEventListener('change', (e) => {
      this.showRevoked = (e.target as HTMLInputElement).checked;
      void this.render();
    });
    this.root.querySelector('#refresh-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const val = Math.max(1, Math.min(300, Number((this.root.querySelector('#set-refresh') as HTMLInputElement).value) || 5));
      this.refreshSec = val;
      localStorage.setItem('routellm_refresh_sec', String(val));
      this.startAutoRefresh();
      if (this.cachedSnap && this.user?.role === 'admin') {
        const snap = structuredClone(this.cachedSnap);
        snap.power = { ...(snap.power || {}), refresh_interval_sec: val };
        try {
          await this.saveSnapshot(snap, `Set refresh rate to ${val}s`);
        } catch (err: any) { this.notify(err.message, true); }
      }
      this.notify(`System & Overview refresh rate set to ${val}s.`);
      void this.render();
    });
    this.root.querySelectorAll('tr[data-req-id]').forEach((tr) => {
      tr.addEventListener('click', () => {
        const id = (tr as HTMLElement).dataset.reqId || '';
        this.selectedReq = this.renderedReqById.get(id) || null;
        void this.render();
      });
    });
    this.root.querySelector('#close-req-detail')?.addEventListener('click', () => {
      this.selectedReq = null;
      void this.render();
    });
    this.root.querySelector('#req-modal-backdrop')?.addEventListener('click', (e) => {
      if ((e.target as HTMLElement).id === 'req-modal-backdrop') {
        this.selectedReq = null;
        void this.render();
      }
    });
    this.root.querySelector('#recent-limit-sel')?.addEventListener('change', (e) => {
      const n = Number((e.target as HTMLSelectElement).value) || 20;
      this.recentLimit = n;
      localStorage.setItem('routellm_recent_limit', String(n));
      void this.render();
    });
    this.root.querySelector('#toggle-power-settings')?.addEventListener('click', () => {
      this.showPowerSettings = !this.showPowerSettings;
      if (this.showPowerSettings) this.touDraft = structuredClone(this.cachedSnap?.power?.tou_rates || []);
      void this.render();
    });
    this.root.querySelector('#close-power-settings')?.addEventListener('click', () => {
      this.showPowerSettings = false;
      this.touDraft = null;
      void this.render();
    });
    this.root.querySelector('#add-tou-row')?.addEventListener('click', () => {
      if (!this.touDraft) this.touDraft = structuredClone(this.cachedSnap?.power?.tou_rates || []);
      this.touDraft!.push({ name: 'Off-Peak', rate_per_kwh: 0.31, start_hour: 0, end_hour: 15, days: 'all', months: [1,2,3,4,5,10,11,12] });
      void this.render();
    });
    this.root.querySelectorAll('button[data-tou-del]').forEach((b) => {
      b.addEventListener('click', () => {
        const i = Number((b as HTMLElement).dataset.touDel);
        if (!this.touDraft) this.touDraft = structuredClone(this.cachedSnap?.power?.tou_rates || []);
        this.touDraft!.splice(i, 1);
        void this.render();
      });
    });
    this.root.querySelectorAll('button[data-tou-month]').forEach((b) => {
      b.addEventListener('click', () => {
        const [is, ms] = ((b as HTMLElement).dataset.touMonth || '').split(':');
        const i = Number(is);
        const mn = Number(ms);
        if (!this.touDraft) this.touDraft = structuredClone(this.cachedSnap?.power?.tou_rates || []);
        const row = this.touDraft![i];
        row.months = Array.isArray(row.months) ? row.months : [];
        if (row.months.includes(mn)) row.months = row.months.filter((x: number) => x !== mn);
        else row.months.push(mn);
        row.months.sort((a: number, c: number) => a - c);
        void this.render();
      });
    });
    this.root.querySelectorAll('[data-tou-idx]').forEach((inp) => {
      inp.addEventListener('change', (e) => {
        const el = e.target as HTMLInputElement;
        const i = Number(el.dataset.touIdx);
        const k = el.dataset.touK!;
        if (!this.touDraft) this.touDraft = structuredClone(this.cachedSnap?.power?.tou_rates || []);
        this.touDraft![i][k] = k === 'name' ? el.value : Number(el.value);
        const ta = this.root.querySelector('#pw-tou-json') as HTMLTextAreaElement | null;
        if (ta) ta.value = JSON.stringify(this.touDraft, null, 2);
      });
    });
    this.root.querySelector('#layout-edit-btn')?.addEventListener('click', () => {
      this.layoutBackup = JSON.stringify({ layouts: this.cardLayouts, tabs: this.tabOrder, sections: this.customSections });
      this.layoutEdit = true;
      this.notify('Layout Edit Mode active: drag cards by ⋮⋮, resize with 1/2/Full, or move the active tab with < >.');
      void this.render();
    });
    this.root.querySelector('#layout-cancel-btn')?.addEventListener('click', () => {
      if (this.layoutBackup) {
        const prev = JSON.parse(this.layoutBackup);
        this.cardLayouts = prev.layouts || {};
        this.tabOrder = prev.tabs || [];
        this.customSections = prev.sections || [];
      }
      this.layoutEdit = false;
      this.notify('Layout changes canceled and reverted.');
      void this.render();
    });
    this.root.querySelector('#layout-done-btn')?.addEventListener('click', () => {
      const grid = this.root.querySelector('#unified-layout-grid');
      if (grid) {
        const key = this.tab as string;
        const c = this.cardLayouts[key] || { order: [], spans: {}, hidden: [], min: [] };
        c.order = Array.from(grid.querySelectorAll(':scope > .card')).map((el) => (el as HTMLElement).dataset.cardKey || '').filter(Boolean);
        this.cardLayouts[key] = c;
      }
      localStorage.setItem('routellm_card_layouts_v4', JSON.stringify(this.cardLayouts));
      localStorage.setItem('routellm_tab_order', JSON.stringify(this.tabOrder));
      localStorage.setItem('routellm_custom_sections', JSON.stringify(this.customSections));
      this.layoutEdit = false;
      this.notify('Layout saved.');
      void this.render();
    });
    this.root.querySelector('#layout-reset-btn')?.addEventListener('click', () => {
      const key = this.tab as string;
      delete this.cardLayouts[key];
      localStorage.setItem('routellm_card_layouts_v4', JSON.stringify(this.cardLayouts));
      this.layoutEdit = false;
      this.notify(`Reset layout for "${key}" section only.`);
      void this.render();
    });
    this.root.querySelectorAll('button[data-move-tab]').forEach((b) => b.addEventListener('click', () => {
      const [id, dirStr] = ((b as HTMLElement).dataset.moveTab || '').split(':');
      const dir = Number(dirStr);
      const navBtns = Array.from(this.root.querySelectorAll('.nav button[data-tab]')) as HTMLElement[];
      const curOrder = navBtns.map((el) => el.dataset.tab!);
      const idx = curOrder.indexOf(id);
      const target = idx + dir;
      if (idx >= 0 && target >= 0 && target < curOrder.length) {
        [curOrder[idx], curOrder[target]] = [curOrder[target], curOrder[idx]];
        this.tabOrder = curOrder;
        localStorage.setItem('routellm_tab_order', JSON.stringify(this.tabOrder));
        void this.render();
      }
    }));
    this.root.querySelector('#add-custom-sec-btn')?.addEventListener('click', () => {
      const name = prompt('New custom section name (e.g. GPU Ops):');
      if (!name || !name.trim()) return;
      const id = 'sec_' + Math.random().toString(36).slice(2, 7);
      this.customSections.push({ id, name: name.trim(), widgets: [] });
      localStorage.setItem('routellm_custom_sections', JSON.stringify(this.customSections));
      this.tab = ('cs:' + id) as Tab;
      this.showWidgetPicker = id;
      void this.render();
    });
    this.root.querySelector('#open-widget-picker')?.addEventListener('click', (e) => {
      this.showWidgetPicker = (e.currentTarget as HTMLElement).dataset.csId || null;
      void this.render();
    });
    this.root.querySelector('#delete-custom-sec')?.addEventListener('click', (e) => {
      const id = (e.currentTarget as HTMLElement).dataset.csId!;
      const name = (e.currentTarget as HTMLElement).dataset.csName || id;
      if (!confirm(`Delete custom section "${name}"?`)) return;
      this.customSections = this.customSections.filter((x) => x.id !== id);
      localStorage.setItem('routellm_custom_sections', JSON.stringify(this.customSections));
      this.tab = 'overview';
      this.notify(`Deleted custom section "${name}".`);
      void this.render();
    });
    const closeWP = () => { this.showWidgetPicker = null; void this.render(); };
    this.root.querySelector('#wp-cancel')?.addEventListener('click', closeWP);
    this.root.querySelector('#wp-cancel-2')?.addEventListener('click', closeWP);
    this.root.querySelector('#wp-form')?.addEventListener('submit', (e) => {
      e.preventDefault();
      const checked = Array.from(this.root.querySelectorAll('#wp-form input[name="w"]:checked')).map((el) => (el as HTMLInputElement).value);
      const cs = this.customSections.find((x) => x.id === this.showWidgetPicker);
      if (cs) cs.widgets = checked;
      localStorage.setItem('routellm_custom_sections', JSON.stringify(this.customSections));
      this.showWidgetPicker = null;
      this.notify('Updated custom section boxes.');
      void this.render();
    });
    this.root.querySelector('#cancel-power-settings')?.addEventListener('click', () => {
      this.showPowerSettings = false;
      this.touDraft = null;
      void this.render();
    });
    this.root.querySelector('#cancel-cfg-btn')?.addEventListener('click', () => {
      this.configDraft = '';
      this.notify('Reverted unsaved config JSON edits.');
      void this.render();
    });
    this.root.querySelector('#sys-apply-dates')?.addEventListener('click', () => {
      this.sysFrom = (this.root.querySelector('#sys-from') as HTMLInputElement).value;
      this.sysTo = (this.root.querySelector('#sys-to') as HTMLInputElement).value;
      void this.render();
    });
    this.root.querySelectorAll('button[data-sysrange]').forEach((b) => {
      b.addEventListener('click', () => {
        this.sysRange = (b as HTMLElement).dataset.sysrange || '24h';
        localStorage.setItem('routellm_sys_range', this.sysRange);
        this.sysFrom = '';
        this.sysTo = '';
        void this.render();
      });
    });
    this.root.querySelector('#col-picker-btn')?.addEventListener('click', () => {
      this.showColPicker = !this.showColPicker;
      void this.render();
    });
    this.root.querySelectorAll('input[data-col-toggle]').forEach((inp) => {
      inp.addEventListener('change', (e) => {
        const col = (e.target as HTMLElement).dataset.colToggle!;
        this.hiddenCols[col] = !(e.target as HTMLInputElement).checked;
        localStorage.setItem('routellm_hidden_cols', JSON.stringify(this.hiddenCols));
        void this.render();
      });
    });
    this.root.querySelectorAll('button[data-del-app]').forEach((b) => {
      b.addEventListener('click', async () => {
        const id = (b as HTMLElement).dataset.delApp!;
        const name = (b as HTMLElement).dataset.delAppName || id;
        if (!confirm(`Delete app "${name}" and ALL its API keys? This cannot be undone.`)) return;
        try {
          await api(`/api/v1/apps/${id}`, { method: 'DELETE' });
          this.notify(`Deleted app ${name}.`);
        } catch (err: any) { this.notify(err.message, true); }
        void this.render();
      });
    });
    this.root.querySelector('#new-rule-btn')?.addEventListener('click', () => {
      this.editingRule = { _existing: false, _triggers: [], _conds: [], _actions: [], id: 'rule-' + Math.random().toString(36).slice(2, 7), name: '', priority: 10, enabled: true };
      this.rulePicker = null;
      void this.render();
    });
    this.root.querySelector('#rl-cancel')?.addEventListener('click', () => { this.editingRule = null; this.rulePicker = null; void this.render(); });
    this.root.querySelectorAll('button[data-edit-rule]').forEach((b) => b.addEventListener('click', () => {
      const id = (b as HTMLElement).dataset.editRule!;
      if (this.editingRule && this.editingRule._existing && this.editingRule.id === id) { this.editingRule = null; this.rulePicker = null; void this.render(); return; }
      const found = (this.cachedSnap?.routing_rules || []).find((x: any) => x.id === id);
      if (found) {
        const conds: any[] = [];
        if (found.match_app) conds.push({ type: 'app', value: found.match_app });
        if (found.match_model) conds.push({ type: 'model', value: found.match_model });
        if (found.match_request_type) conds.push({ type: 'request_type', value: found.match_request_type });
        if (found.match_group_busy) conds.push({ type: 'group_busy', value: found.match_group_busy });
        if (found.match_on_failure) conds.push({ type: 'on_failure', value: 'true' });
        if (found.match_cost_model && found.match_cost_usd > 0) conds.push({ type: 'cost_threshold', model: found.match_cost_model, value: found.match_cost_usd });
        if (found.time_from && found.time_to) conds.push({ type: 'time', from: found.time_from, to: found.time_to });
        if (found.days) conds.push({ type: 'days', value: found.days });
        if (found.min_bytes > 0) conds.push({ type: 'bytes', value: found.min_bytes });
        const acts: any[] = [];
        if (found.action === 'route_alias') acts.push({ type: 'route_alias', value: found.target_alias || '' });
        else if (found.action === 'route_group') acts.push({ type: 'route_group', value: found.target_group || '' });
        else if (found.action) acts.push({ type: found.action, value: '' });
        this.editingRule = { ...structuredClone(found), _existing: true, _triggers: [], _conds: conds, _actions: acts };
        this.rulePicker = null;
      }
      void this.render();
    }));
    const syncRuleHeader = () => {
      if (!this.editingRule) return;
      const n = this.root.querySelector('#rl-name') as HTMLInputElement | null;
      const id = this.root.querySelector('#rl-id') as HTMLInputElement | null;
      const p = this.root.querySelector('#rl-prio') as HTMLInputElement | null;
      const en = this.root.querySelector('#rl-en') as HTMLInputElement | null;
      if (n) this.editingRule.name = n.value;
      if (id) this.editingRule.id = id.value;
      if (p) this.editingRule.priority = Number(p.value) || 10;
      if (en) this.editingRule.enabled = en.checked;
    };
    ['#rl-name', '#rl-id', '#rl-prio', '#rl-en'].forEach((sel) => {
      this.root.querySelector(sel)?.addEventListener('input', syncRuleHeader);
      this.root.querySelector(sel)?.addEventListener('change', syncRuleHeader);
    });
    this.root.querySelectorAll('button[data-rp-open]').forEach((b) => b.addEventListener('click', () => {
      syncRuleHeader();
      this.rulePicker = (b as HTMLElement).dataset.rpOpen as 'trigger' | 'condition' | 'action';
      void this.render();
    }));
    this.root.querySelector('#rp-cancel')?.addEventListener('click', () => { this.rulePicker = null; void this.render(); });
    this.root.querySelectorAll('button[data-rp-pick]').forEach((b) => b.addEventListener('click', () => {
      const [kind, type] = ((b as HTMLElement).dataset.rpPick || '').split(':');
      if (this.editingRule) {
        const blk: any = { type };
        if (type === 'time') { blk.from = '17:00'; blk.to = '21:00'; }
        else if (type === 'days') blk.value = 'weekdays';
        else if (type === 'request_type') blk.value = 'chat';
        else if (type === 'bytes') blk.value = 65536;
        else if (type === 'cost_threshold') { blk.model = (this.cachedSnap?.models?.[0]?.id) || ''; blk.value = 10; }
        else blk.value = '';
        if (kind === 'trigger') (this.editingRule._triggers ||= []).push(blk);
        else if (kind === 'condition') (this.editingRule._conds ||= []).push(blk);
        else (this.editingRule._actions ||= []).push(blk);
      }
      this.rulePicker = null;
      void this.render();
    }));
    this.root.querySelectorAll('button[data-rb-del]').forEach((b) => b.addEventListener('click', () => {
      syncRuleHeader();
      const [kind, idxS] = ((b as HTMLElement).dataset.rbDel || '').split(':');
      const idx = Number(idxS);
      if (this.editingRule) {
        const arr = kind === 'trigger' ? this.editingRule._triggers : kind === 'cond' ? this.editingRule._conds : this.editingRule._actions;
        if (Array.isArray(arr)) arr.splice(idx, 1);
      }
      void this.render();
    }));
    this.root.querySelectorAll('button[data-rb-daypreset]').forEach((b) => b.addEventListener('click', () => {
      syncRuleHeader();
      const [kind, idxS, preset] = ((b as HTMLElement).dataset.rbDaypreset || '').split(':');
      const arr = kind === 'trigger' ? this.editingRule?._triggers : kind === 'cond' ? this.editingRule?._conds : this.editingRule?._actions;
      if (Array.isArray(arr) && arr[Number(idxS)]) arr[Number(idxS)].value = preset;
      void this.render();
    }));
    this.root.querySelectorAll('button[data-rb-day]').forEach((b) => b.addEventListener('click', () => {
      syncRuleHeader();
      const [kind, idxS, day] = ((b as HTMLElement).dataset.rbDay || '').split(':');
      const arr = kind === 'trigger' ? this.editingRule?._triggers : kind === 'cond' ? this.editingRule?._conds : this.editingRule?._actions;
      if (Array.isArray(arr) && arr[Number(idxS)]) {
        const cur = String(arr[Number(idxS)].value || '');
        const base = cur === 'weekdays' ? ['mon','tue','wed','thu','fri'] : cur === 'weekends' ? ['sat','sun'] : cur.split(',').map((s) => s.trim().toLowerCase()).filter(Boolean);
        const set = new Set(base);
        if (set.has(day)) set.delete(day); else set.add(day);
        arr[Number(idxS)].value = Array.from(set).join(',');
      }
      void this.render();
    }));
    this.root.querySelectorAll('[data-rb-kind]').forEach((el) => el.addEventListener('change', () => {
      const d = (el as HTMLElement).dataset;
      const arr = d.rbKind === 'trigger' ? this.editingRule?._triggers : d.rbKind === 'cond' ? this.editingRule?._conds : this.editingRule?._actions;
      if (Array.isArray(arr) && arr[Number(d.rbIdx)]) {
        const val = (el as HTMLInputElement).value;
        arr[Number(d.rbIdx)][d.rbKey!] = (el as HTMLInputElement).type === 'number' ? Number(val) || 0 : val;
      }
    }));
    this.root.querySelectorAll('button[data-move-rule]').forEach((b) => b.addEventListener('click', async () => {
      const [id, dirStr] = ((b as HTMLElement).dataset.moveRule || '').split(':');
      const dir = Number(dirStr);
      const snap = structuredClone(this.cachedSnap);
      const list: any[] = [...(snap.routing_rules || [])].sort((a: any, c: any) => (a.priority ?? 50) - (c.priority ?? 50));
      const idx = list.findIndex((x) => x.id === id);
      const target = idx + dir;
      if (idx >= 0 && target >= 0 && target < list.length) {
        [list[idx], list[target]] = [list[target], list[idx]];
        list.forEach((r, i) => { r.priority = (i + 1) * 10; });
        snap.routing_rules = list;
        try { await this.saveSnapshot(snap, `Reorder rule ${id}`); } catch (err: any) { this.notify(err.message, true); }
        void this.render();
      }
    }));
    this.root.querySelector('#rule-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      const r = this.editingRule || {};
      const item: any = {
        id: (this.root.querySelector('#rl-id') as HTMLInputElement).value.trim(),
        name: (this.root.querySelector('#rl-name') as HTMLInputElement).value.trim(),
        priority: Number((this.root.querySelector('#rl-prio') as HTMLInputElement).value) || 10,
        enabled: (this.root.querySelector('#rl-en') as HTMLInputElement).checked,
        match_app: '',
        match_model: '',
        match_request_type: '',
        match_group_busy: '',
        match_on_failure: false,
        match_cost_model: '',
        match_cost_usd: 0,
        days: '',
        time_from: '',
        time_to: '',
        min_bytes: 0,
        action: 'prefer_primary',
        target_alias: '',
        target_group: '',
      };
      for (const b of [...(r._triggers || []), ...(r._conds || [])]) {
        if (b.type === 'app' && b.value) item.match_app = b.value;
        if (b.type === 'model' && b.value) item.match_model = b.value;
        if (b.type === 'request_type' && b.value) item.match_request_type = b.value;
        if (b.type === 'group_busy' && b.value) item.match_group_busy = b.value;
        if (b.type === 'on_failure') item.match_on_failure = true;
        if (b.type === 'cost_threshold' && b.model && Number(b.value) > 0) { item.match_cost_model = b.model; item.match_cost_usd = Number(b.value); }
        if (b.type === 'time') { item.time_from = b.from || ''; item.time_to = b.to || ''; }
        if (b.type === 'days' && b.value) item.days = b.value;
        if (b.type === 'bytes' && b.value) item.min_bytes = Number(b.value) || 0;
      }
      const firstAct = (r._actions || [])[0];
      if (firstAct) {
        item.action = firstAct.type;
        if (firstAct.type === 'route_alias') item.target_alias = firstAct.value || '';
        if (firstAct.type === 'route_group') item.target_group = firstAct.value || '';
      }
      snap.routing_rules = snap.routing_rules || [];
      const idx = snap.routing_rules.findIndex((x: any) => x.id === item.id);
      if (idx >= 0) snap.routing_rules[idx] = { ...snap.routing_rules[idx], ...item };
      else snap.routing_rules.push(item);
      try {
        await this.saveSnapshot(snap, `Save rule ${item.id}`);
        this.editingRule = null;
        this.rulePicker = null;
        this.notify(`Saved routing rule ${item.name}.`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelector('#new-group-btn')?.addEventListener('click', () => {
      this.editingGroup = { _isNew: true, id: '', name: '', capacity: 1, max_queue_global: 32, max_queue_per_app: 16, queue_policy: 'fifo', circuit_fail_threshold: 3, circuit_cooldown_sec: 20 };
      void this.render();
    });
    this.root.querySelector('#g-cancel')?.addEventListener('click', () => { this.editingGroup = null; void this.render(); });
    this.root.querySelector('#dup-group-btn')?.addEventListener('click', () => {
      if (!this.editingGroup) return;
      const g = structuredClone(this.editingGroup);
      const existing = new Set((this.cachedSnap?.groups || []).map((x: any) => x.id));
      let n = 1;
      let newID = `${g.id}-copy-${n}`;
      while (existing.has(newID)) { n++; newID = `${g.id}-copy-${n}`; }
      g.id = newID;
      g.name = `${g.name || g.id} Copy ${n}`;
      this.origEditID = '';
      this.editingGroup = g;
      void this.render();
    });
    this.root.querySelectorAll('button[data-edit-group]').forEach((b) => b.addEventListener('click', () => {
      const id = (b as HTMLElement).dataset.editGroup!;
      if (this.editingGroup && this.editingGroup.id === id) { this.editingGroup = null; this.origEditID = ''; void this.render(); return; }
      this.origEditID = id;
      this.editingGroup = structuredClone((this.cachedSnap?.groups || []).find((x: any) => x.id === id));
      void this.render();
    }));
    this.root.querySelectorAll('button[data-del-group]').forEach((b) => b.addEventListener('click', async () => {
      const id = (b as HTMLElement).dataset.delGroup!;
      if (!confirm(`Delete concurrency group "${id}"?`)) return;
      const snap = structuredClone(this.cachedSnap);
      snap.groups = (snap.groups || []).filter((x: any) => x.id !== id);
      try { await this.saveSnapshot(snap, `Delete group ${id}`); this.notify(`Deleted group ${id}.`); } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    }));
    this.root.querySelector('#group-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      const item: any = {
        id: (this.root.querySelector('#g-id') as HTMLInputElement).value.trim(),
        name: (this.root.querySelector('#g-name') as HTMLInputElement).value.trim(),
        capacity: Number((this.root.querySelector('#g-cap') as HTMLInputElement).value) || 1,
        max_queue_global: Number((this.root.querySelector('#g-qglob') as HTMLInputElement).value) || 32,
        max_queue_per_app: Number((this.root.querySelector('#g-qapp') as HTMLInputElement).value) || 16,
        queue_policy: (this.root.querySelector('#g-pol') as HTMLSelectElement).value,
        circuit_fail_threshold: Number((this.root.querySelector('#g-cf') as HTMLInputElement).value) || 3,
        circuit_cooldown_sec: Number((this.root.querySelector('#g-cc') as HTMLInputElement).value) || 20,
      };
      snap.groups = snap.groups || [];
      const idx = snap.groups.findIndex((x: any) => x.id === (this.origEditID || item.id));
      let rename: any = undefined;
      if (idx >= 0) {
        if (this.origEditID && this.origEditID !== item.id) {
          rename = { kind: 'group', old_key: this.origEditID, new_key: item.id };
        }
        snap.groups[idx] = { ...snap.groups[idx], ...item };
      } else {
        snap.groups.push(item);
      }
      try { await this.saveSnapshot(snap, `Save group ${item.id}`, rename); this.editingGroup = null; this.origEditID = ''; this.notify(`Saved group ${item.id}.`); } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelector('#server-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      snap.server = {
        ...(snap.server || {}),
        max_body_bytes: (Number((this.root.querySelector('#sv-maxbody') as HTMLInputElement).value) || 32) * 1048576,
        max_sse_event_bytes: (Number((this.root.querySelector('#sv-maxsse') as HTMLInputElement).value) || 4) * 1048576,
        queue_timeout_sec: Number((this.root.querySelector('#sv-qt') as HTMLInputElement).value) || 840,
        connect_timeout_sec: Number((this.root.querySelector('#sv-ct') as HTMLInputElement).value) || 15,
        header_timeout_sec: Number((this.root.querySelector('#sv-ht') as HTMLInputElement).value) || 120,
        stream_idle_timeout_sec: Number((this.root.querySelector('#sv-sit') as HTMLInputElement).value) || 120,
        total_timeout_sec: Number((this.root.querySelector('#sv-tt') as HTMLInputElement).value) || 900,
        heartbeat_interval_sec: Number((this.root.querySelector('#sv-hb') as HTMLInputElement).value) || 15,
        shutdown_grace_sec: Number((this.root.querySelector('#sv-sg') as HTMLInputElement).value) || 30,
        metrics_require_auth: (this.root.querySelector('#sv-mauth') as HTMLInputElement).checked,
        allow_unauthed_health: (this.root.querySelector('#sv-ahealth') as HTMLInputElement).checked,
        fail_closed_accounting: (this.root.querySelector('#sv-fclosed') as HTMLInputElement).checked,
      };
      try { await this.saveSnapshot(snap, 'Update server settings'); this.notify('Server settings saved.'); } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelector('#sec-sto-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      snap.security = {
        ...(snap.security || {}),
        session_ttl_hours: Number((this.root.querySelector('#ss-ttl') as HTMLInputElement).value) || 24,
        trusted_proxy_cidrs: csvList((this.root.querySelector('#ss-cidrs') as HTMLInputElement).value),
        cookie_secure: (this.root.querySelector('#ss-csec') as HTMLInputElement).checked,
        trusted_header_sso: (this.root.querySelector('#ss-th') as HTMLInputElement).checked,
      };
      const newReqRet = Number((this.root.querySelector('#st-req-ret') as HTMLSelectElement | null)?.value) || 0;
      const prevReqRet = Number(snap.storage?.request_retention_hours ?? 0);
      if (newReqRet > 0 && newReqRet !== prevReqRet) {
        const lbl = (this.root.querySelector('#st-req-ret') as HTMLSelectElement)?.selectedOptions?.[0]?.text || `${newReqRet}h`;
        if (!confirm(`Changing Request History Retention to "${lbl}" will permanently purge older raw request rows.\n\nOverall token counts, requests, and frozen costs will remain safely preserved in historic hourly rollups.\n\nContinue?`)) {
          return;
        }
      }
      snap.storage = {
        ...(snap.storage || {}),
        request_retention_hours: newReqRet,
        retention_days: Number((this.root.querySelector('#st-ret') as HTMLInputElement).value) || 90,
        max_requests: Number((this.root.querySelector('#st-maxr') as HTMLInputElement).value) || 500000,
        checkpoint_interval_sec: Number((this.root.querySelector('#st-cp') as HTMLInputElement).value) || 60,
        backup_dir: (this.root.querySelector('#st-bdir') as HTMLInputElement).value.trim() || '/data/backups',
      };
      try { await this.saveSnapshot(snap, 'Update security & storage settings'); this.notify('Security & storage settings saved.'); } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelector('#power-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      if (!this.cachedSnap) return;
      let touRates: any[] = [];
      try {
        touRates = JSON.parse((this.root.querySelector('#pw-tou-json') as HTMLTextAreaElement).value || '[]');
        if (!Array.isArray(touRates)) throw new Error('TOU rates must be a JSON array');
      } catch (err: any) {
        this.notify(`Invalid TOU JSON: ${err.message}`, true);
        void this.render();
        return;
      }
      const gpuBoxes = Array.from(this.root.querySelectorAll('input[data-pw-gpu]')) as HTMLInputElement[];
      const checkedGPUs = gpuBoxes.filter((cb) => cb.checked).map((cb) => cb.dataset.pwGpu!);
      const includedGPUs = (gpuBoxes.length > 0 && checkedGPUs.length < gpuBoxes.length) ? checkedGPUs : [];
      const snap = structuredClone(this.cachedSnap);
      snap.power = {
        ...(snap.power || {}),
        currency: (this.root.querySelector('#pw-cur') as HTMLInputElement).value.trim() || '$',
        flat_rate_per_kwh: Number((this.root.querySelector('#pw-flat') as HTMLInputElement).value) || 0,
        timezone: (this.root.querySelector('#pw-tz') as HTMLInputElement).value.trim() || 'UTC',
        tou_enabled: (this.root.querySelector('#pw-tou-on') as HTMLInputElement).checked,
        sample_interval_sec: snap.power?.sample_interval_sec || 30,
        included_gpus: includedGPUs,
        tou_rates: touRates,
      };
      snap.telemetry = {
        ...(snap.telemetry || {}),
        mode: (this.root.querySelector('#tel-mode') as HTMLSelectElement).value,
        agent_url: (this.root.querySelector('#tel-url') as HTMLInputElement).value.trim(),
        token_ref: (this.root.querySelector('#tel-tok') as HTMLInputElement).value.trim(),
      };
      try {
        await this.saveSnapshot(snap, 'Update power/TOU & telemetry settings');
        this.notify('Power, TOU tariff, and telemetry settings saved atomically.');
      } catch (err: any) {
        this.notify(err.message, true);
      }
      void this.render();
    });
    const applyReqFilter = () => {
      this.reqSearch = (this.root.querySelector('#req-search') as HTMLInputElement).value.trim();
      this.reqFrom = (this.root.querySelector('#req-from') as HTMLInputElement).value;
      this.reqTo = (this.root.querySelector('#req-to') as HTMLInputElement).value;
      this.reqPage = 0;
      void this.render();
    };
    this.root.querySelector('#req-filter-btn')?.addEventListener('click', applyReqFilter);
    this.root.querySelector('#req-clear-btn')?.addEventListener('click', () => {
      this.reqSearch = '';
      this.reqPage = 0;
      void this.render();
    });
    this.root.querySelector('#ov-latest-grp-btn')?.addEventListener('click', () => { this.showLatestGrpMenu = !this.showLatestGrpMenu; void this.render(); });
    this.root.querySelector('#ov-latest-grp-cancel')?.addEventListener('click', () => { this.showLatestGrpMenu = false; void this.render(); });
    this.root.querySelector('#ov-recent-grp-btn')?.addEventListener('click', () => { this.showRecentGrpMenu = !this.showRecentGrpMenu; void this.render(); });
    this.root.querySelector('#ov-recent-grp-cancel')?.addEventListener('click', () => { this.showRecentGrpMenu = false; void this.render(); });
    this.root.querySelectorAll('input[data-ov-latest-grp]').forEach((el) => el.addEventListener('change', (e) => {
      const inp = e.target as HTMLInputElement;
      const gid = inp.dataset.ovLatestGrp!;
      if (inp.checked) delete this.ovLatestHiddenGroups[gid]; else this.ovLatestHiddenGroups[gid] = true;
      localStorage.setItem('routellm_ov_latest_hide_grp', JSON.stringify(this.ovLatestHiddenGroups));
      void this.render();
    }));
    this.root.querySelectorAll('input[data-ov-recent-grp]').forEach((el) => el.addEventListener('change', (e) => {
      const inp = e.target as HTMLInputElement;
      const gid = inp.dataset.ovRecentGrp!;
      if (inp.checked) delete this.ovRecentHiddenGroups[gid]; else this.ovRecentHiddenGroups[gid] = true;
      localStorage.setItem('routellm_ov_recent_hide_grp', JSON.stringify(this.ovRecentHiddenGroups));
      void this.render();
    }));
    this.root.querySelectorAll('button[data-bk-filter]').forEach((b) => b.addEventListener('click', () => {
      this.backupFilter = ((b as HTMLElement).dataset.bkFilter || 'all') as any;
      void this.render();
    }));
    this.root.querySelector('#req-apply-dates')?.addEventListener('click', applyReqFilter);
    this.root.querySelector('#req-search')?.addEventListener('keydown', (e) => {
      if ((e as KeyboardEvent).key === 'Enter') { e.preventDefault(); applyReqFilter(); }
    });
    this.root.querySelectorAll('button[data-reqrange]').forEach((b) => {
      b.addEventListener('click', () => {
        this.reqRange = (b as HTMLElement).dataset.reqrange || '24h';
        localStorage.setItem('routellm_req_range', this.reqRange);
        this.reqFrom = '';
        this.reqTo = '';
        this.reqPage = 0;
        void this.render();
      });
    });
    this.root.querySelector('#app-search')?.addEventListener('input', (e) => {
      this.appSearch = (e.target as HTMLInputElement).value;
      void this.render().then(() => {
        const inp = this.root.querySelector('#app-search') as HTMLInputElement | null;
        if (inp) { inp.focus(); inp.setSelectionRange(inp.value.length, inp.value.length); }
      });
    });
    this.root.querySelectorAll('button[data-range]').forEach((b) => {
      b.addEventListener('click', () => {
        this.statsRange = (b as HTMLElement).dataset.range || '24h';
        localStorage.setItem('routellm_stats_range', this.statsRange);
        this.statsFrom = '';
        this.statsTo = '';
        void this.render();
      });
    });
    this.root.querySelector('#hc-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      snap.notifications = snap.notifications || {};
      snap.notifications.health_check_enabled = (this.root.querySelector('#hc-enabled') as HTMLInputElement).checked;
      snap.notifications.health_check_min = Math.max(1, Number((this.root.querySelector('#hc-min') as HTMLInputElement).value) || 5);
      snap.notifications.cooldown_sec = Math.max(10, Number((this.root.querySelector('#nt-cooldown') as HTMLInputElement).value) || 300);
      try { await this.saveSnapshot(snap, 'Update endpoint health check settings'); } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelector('#hc-check-now')?.addEventListener('click', async () => {
      try {
        const res = await api('/api/v1/endpoints/health/check', { method: 'POST' });
        const items: any[] = res.items || [];
        const down = items.filter((x) => !x.up).map((x) => x.name);
        if (down.length) this.notify(`Checked ${items.length} endpoints — DOWN: ${down.join(', ')}`, true);
        else this.notify(`All ${items.length} endpoints are UP.`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelector('#nt-add-btn')?.addEventListener('click', () => {
      this.editingNotif = { id: '', name: '', provider: 'discord', enabled: true, url: '', token: '', targets: '', room_id: '', on_circuit_open: true, on_vram_block: false, on_endpoint_down: true, on_endpoint_up: true, on_price_change: false, on_gpu_temp_c: 0 };
      void this.render();
    });
    this.root.querySelector('#nc-cancel')?.addEventListener('click', () => { this.editingNotif = null; void this.render(); });
    this.root.querySelector('#notif-ch-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      snap.notifications = snap.notifications || {};
      const chs: any[] = Array.isArray(snap.notifications.channels) ? snap.notifications.channels : [];
      const id = this.editingNotif?.id || `nt_${Date.now().toString(36)}`;
      const entry = {
        id,
        name: (this.root.querySelector('#nc-name') as HTMLInputElement).value.trim(),
        provider: (this.root.querySelector('#nc-provider') as HTMLSelectElement).value,
        url: (this.root.querySelector('#nc-url') as HTMLInputElement).value.trim(),
        token: (this.root.querySelector('#nc-token') as HTMLInputElement).value.trim(),
        room_id: (this.root.querySelector('#nc-room') as HTMLInputElement).value.trim(),
        targets: (this.root.querySelector('#nc-targets') as HTMLInputElement).value.trim(),
        on_gpu_temp_c: Math.max(0, Number((this.root.querySelector('#nc-temp') as HTMLInputElement).value) || 0),
        enabled: (this.root.querySelector('#nc-enabled') as HTMLInputElement).checked,
        on_circuit_open: (this.root.querySelector('#nc-cb') as HTMLInputElement).checked,
        on_vram_block: (this.root.querySelector('#nc-vram') as HTMLInputElement).checked,
        on_endpoint_down: (this.root.querySelector('#nc-ep-down') as HTMLInputElement).checked,
        on_endpoint_up: (this.root.querySelector('#nc-ep-up') as HTMLInputElement).checked,
        on_price_change: (this.root.querySelector('#nc-price') as HTMLInputElement).checked,
      };
      const idx = chs.findIndex((x) => x.id === id);
      if (idx >= 0) chs[idx] = entry; else chs.push(entry);
      snap.notifications.channels = chs;
      snap.notifications.enabled = chs.some((x) => x.enabled);
      try {
        await this.saveSnapshot(snap, `Save notification ${entry.name}`);
        this.editingNotif = null;
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelectorAll('button[data-edit-notif]').forEach((b) => b.addEventListener('click', () => {
      const id = (b as HTMLElement).dataset.editNotif!;
      if (this.editingNotif && this.editingNotif.id === id) { this.editingNotif = null; void this.render(); return; }
      const ch = (this.cachedSnap?.notifications?.channels || []).find((x: any) => x.id === id);
      if (ch) { this.editingNotif = structuredClone(ch); void this.render(); }
    }));
    this.root.querySelectorAll('button[data-test-notif]').forEach((b) => b.addEventListener('click', async () => {
      const id = (b as HTMLElement).dataset.testNotif!;
      try {
        const res = await api('/api/v1/notifications/test', { method: 'POST', body: JSON.stringify({ channel_id: id }) });
        if (res.ok) this.notify('Test notification sent.');
        else this.notify(`Test failed: ${(res.errors || []).join('; ')}`, true);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    }));
    this.root.querySelectorAll('button[data-del-notif]').forEach((b) => b.addEventListener('click', async () => {
      const id = (b as HTMLElement).dataset.delNotif!;
      if (!confirm(`Delete notification channel "${id}"?`)) return;
      const snap = structuredClone(this.cachedSnap);
      snap.notifications = snap.notifications || {};
      snap.notifications.channels = (snap.notifications.channels || []).filter((x: any) => x.id !== id);
      try { await this.saveSnapshot(snap, `Delete notification ${id}`); } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    }));
    this.root.querySelector('#app-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const name = (this.root.querySelector('#app-name') as HTMLInputElement).value.trim();
      const allowed = (this.root.querySelector('#app-allowed') as HTMLInputElement).value.split(',').map((s) => s.trim()).filter(Boolean);
      const existingKey = (this.root.querySelector('#app-key') as HTMLInputElement).value.trim();
      const rpm_limit = Math.max(0, Number((this.root.querySelector('#app-rpm') as HTMLInputElement).value) || 0);
      const tpm_limit = Math.max(0, Number((this.root.querySelector('#app-tpm') as HTMLInputElement).value) || 0);
      const daily_token_limit = Math.max(0, Number((this.root.querySelector('#app-daily') as HTMLInputElement).value) || 0);
      const expDays = Number((this.root.querySelector('#app-exp') as HTMLInputElement).value) || 0;
      try {
        const saved = await api('/api/v1/apps', { method: 'POST', body: JSON.stringify({ name, enabled: true, allowed_models: allowed, rpm_limit, tpm_limit, daily_token_limit }) });
        if (existingKey) {
          await api(`/api/v1/apps/${saved.id}/credentials`, {
            method: 'POST',
            body: JSON.stringify({ label: 'initial', existing_key: existingKey, weak_ack: true, expires_days: expDays }),
          });
          this.notify(`Created app ${name} with your supplied API key.`);
        } else {
          this.notify(`Created app ${name}`);
        }
      } catch (err: any) {
        this.notify(err.message, true);
      }
      void this.render();
    });
    this.root.querySelectorAll('button[data-newkey]').forEach((b) => {
      b.addEventListener('click', async () => {
        const id = (b as HTMLElement).dataset.newkey!;
        try {
          const res = await api(`/api/v1/apps/${id}/credentials`, { method: 'POST', body: JSON.stringify({ label: 'generated' }) });
          this.lastCreatedKey = res.api_key;
          this.notify('Generated new API key (shown once above).');
        } catch (err: any) {
          this.notify(err.message, true);
        }
        void this.render();
      });
    });
    this.root.querySelector('#savings-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      if (!this.cachedSnap) return;
      const snap = structuredClone(this.cachedSnap);
      snap.power = snap.power || {};
      snap.power.savings_in_per_mtok = Number((this.root.querySelector('#sav-in') as HTMLInputElement).value) || 0;
      snap.power.savings_out_per_mtok = Number((this.root.querySelector('#sav-out') as HTMLInputElement).value) || 0;
      try {
        await this.saveSnapshot(snap, 'Update estimated API savings rates');
        this.notify('Updated estimated API savings rates.');
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelectorAll('button[data-reveal]').forEach((b) => {
      b.addEventListener('click', async () => {
        const id = (b as HTMLElement).dataset.reveal!;
        if (this.revealedKeys[id]) {
          delete this.revealedKeys[id];
          void this.render();
          return;
        }
        try {
          const res = await api(`/api/v1/credentials/${id}/reveal`);
          this.revealedKeys[id] = res.api_key;
        } catch (err: any) {
          this.notify(err.message, true);
        }
        void this.render();
      });
    });
    this.root.querySelectorAll('button[data-revoke]').forEach((b) => {
      b.addEventListener('click', async () => {
        const id = (b as HTMLElement).dataset.revoke!;
        try {
          await api(`/api/v1/credentials/${id}/revoke`, { method: 'POST' });
          this.notify('Credential revoked immediately for new requests.');
        } catch (err: any) {
          this.notify(err.message, true);
        }
        void this.render();
      });
    });
    this.root.querySelectorAll('button[data-discover]').forEach((b) => {
      b.addEventListener('click', async () => {
        const id = (b as HTMLElement).dataset.discover!;
        try {
          this.discoverResult = await api(`/api/v1/endpoints/${id}/models`);
          this.notify(`Discovered models from ${id} (read-only preview).`);
        } catch (err: any) {
          this.notify(err.message, true);
        }
        void this.render();
      });
    });
    this.root.querySelectorAll('button[data-unload]').forEach((b) => {
      b.addEventListener('click', async () => {
        const id = (b as HTMLElement).dataset.unload!;
        try {
          await api(`/api/v1/endpoints/${id}/unload`, { method: 'POST' });
          this.notify(`Unloaded model on ${id}.`);
        } catch (err: any) {
          this.notify(err.message, true);
        }
        void this.render();
      });
    });
    this.root.querySelector('#sim-failure')?.addEventListener('change', (e) => {
      const checked = (e.target as HTMLInputElement).checked;
      const scopeEl = this.root.querySelector('#sim-fail-scope') as HTMLSelectElement | null;
      const targetEl = this.root.querySelector('#sim-fail-target') as HTMLSelectElement | null;
      if (scopeEl) scopeEl.style.display = checked ? '' : 'none';
      if (targetEl) targetEl.style.display = checked && scopeEl && scopeEl.value !== 'any' ? '' : 'none';
    });
    this.root.querySelector('#sim-fail-scope')?.addEventListener('change', (e) => {
      const scope = (e.target as HTMLSelectElement).value;
      const targetEl = this.root.querySelector('#sim-fail-target') as HTMLSelectElement | null;
      if (!targetEl) return;
      if (scope === 'any') { targetEl.style.display = 'none'; targetEl.innerHTML = ''; return; }
      const snap = this.cachedSnap || {};
      const opts: string[] = scope === 'group' ? (snap.groups || []).map((g: any) => g.id)
        : scope === 'endpoint' ? (snap.endpoints || []).map((ep: any) => ep.id)
        : Array.from(new Set([...(snap.models || []).map((m: any) => m.id), ...(snap.aliases || []).map((a: any) => a.name)]));
      targetEl.innerHTML = opts.map((v) => `<option value="${esc(v)}">${esc(v)}</option>`).join('');
      targetEl.style.display = '';
    });
    this.root.querySelector('#sim-cost-en')?.addEventListener('change', (e) => {
      const checked = (e.target as HTMLInputElement).checked;
      const mEl = this.root.querySelector('#sim-cost-model') as HTMLElement | null;
      const wEl = this.root.querySelector('#sim-cost-wrap') as HTMLElement | null;
      if (mEl) mEl.style.display = checked ? '' : 'none';
      if (wEl) wEl.style.display = checked ? 'inline-flex' : 'none';
    });
    this.root.querySelector('#sim-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      try {
        const reqType = (this.root.querySelector('#sim-reqtype') as HTMLSelectElement).value;
        const busyGroups = Array.from(this.root.querySelectorAll('input[data-sim-busy]:checked')).map((el) => (el as HTMLInputElement).dataset.simBusy!);
        const onFailure = !!(this.root.querySelector('#sim-failure') as HTMLInputElement | null)?.checked;
        const failedScope = onFailure ? ((this.root.querySelector('#sim-fail-scope') as HTMLSelectElement | null)?.value || 'any') : 'any';
        const failedTarget = onFailure && failedScope !== 'any' ? ((this.root.querySelector('#sim-fail-target') as HTMLSelectElement | null)?.value || '') : '';
        const simCostEnabled = !!(this.root.querySelector('#sim-cost-en') as HTMLInputElement | null)?.checked;
        const simCostModel = simCostEnabled ? ((this.root.querySelector('#sim-cost-model') as HTMLSelectElement | null)?.value || '') : '';
        const simCostRaw = (this.root.querySelector('#sim-cost-usd') as HTMLInputElement | null)?.value.trim() || '';
        const simCostVal = simCostRaw !== '' ? Number(simCostRaw) : NaN;
        const modelSpendOverride = simCostEnabled && simCostModel && !Number.isNaN(simCostVal) ? { [simCostModel]: simCostVal } : undefined;
        this.simDraft = {
          model: (this.root.querySelector('#sim-model') as HTMLSelectElement).value,
          app_name: (this.root.querySelector('#sim-app') as HTMLSelectElement).value,
          date: (this.root.querySelector('#sim-date') as HTMLInputElement).value,
          time: (this.root.querySelector('#sim-time') as HTMLInputElement).value,
          payload_bytes: Number((this.root.querySelector('#sim-bytes') as HTMLInputElement).value) || 0,
          request_type: reqType,
          busy_groups: busyGroups,
          on_failure: onFailure,
          failed_scope: failedScope,
          failed_target: failedTarget,
          failed_group: failedScope === 'group' ? failedTarget : '',
          failed_endpoint: failedScope === 'endpoint' ? failedTarget : '',
          failed_model: failedScope === 'model' ? failedTarget : '',
          sim_cost_enabled: simCostEnabled,
          sim_cost_model: simCostModel,
          sim_cost_usd: simCostRaw,
          model_spend_usd: modelSpendOverride,
          has_media: reqType === 'image',
          has_tools: reqType === 'tools',
        };
        this.simResult = await api('/api/v1/simulate', {
          method: 'POST',
          body: JSON.stringify(this.simDraft),
        });
      } catch (err: any) {
        this.notify(err.message, true);
      }
      void this.render();
    });
    this.root.querySelector('#mock-vram-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      try {
        await api('/api/v1/telemetry/mock', {
          method: 'POST',
          body: JSON.stringify({
            free_vram_mib: Number((this.root.querySelector('#mv-free') as HTMLInputElement).value) || 0,
            model_loaded: (this.root.querySelector('#mv-loaded') as HTMLInputElement).checked,
            stale: (this.root.querySelector('#mv-stale') as HTMLInputElement).checked,
          }),
        });
        this.notify('Updated mock GPU telemetry.');
      } catch (err: any) {
        this.notify(err.message, true);
      }
      void this.render();
    });
    this.root.querySelector('#backup-btn')?.addEventListener('click', async () => {
      try {
        const res = await api('/api/v1/backup', { method: 'POST' });
        this.notify(`Backup created: ${res.name || res.path}`);
      } catch (err: any) {
        this.notify(err.message, true);
      }
      void this.render();
    });
    this.root.querySelector('#backup-cfg-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      snap.storage = snap.storage || {};
      snap.storage.auto_backup_enabled = !!(this.root.querySelector('#bk-auto-en') as HTMLInputElement | null)?.checked;
      snap.storage.auto_backup_schedule = (this.root.querySelector('#bk-sched') as HTMLSelectElement | null)?.value || 'daily';
      snap.storage.auto_backup_time = (this.root.querySelector('#bk-time') as HTMLInputElement | null)?.value || '03:00';
      snap.storage.backup_keep_count = Math.max(0, Number((this.root.querySelector('#bk-keep') as HTMLInputElement | null)?.value) || 0);
      snap.storage.backup_keep_manual = Math.max(0, Number((this.root.querySelector('#bk-keep-manual') as HTMLInputElement | null)?.value) || 0);
      snap.storage.backup_keep_edit = Math.max(0, Number((this.root.querySelector('#bk-keep-edit') as HTMLInputElement | null)?.value) || 0);
      snap.storage.backup_keep_ai = Math.max(0, Number((this.root.querySelector('#bk-keep-ai') as HTMLInputElement | null)?.value) || 0);
      try {
        await this.saveSnapshot(snap, 'Update auto-backup policy');
        this.notify('Saved backup policy.');
      } catch (err: any) {
        this.notify(err.message, true);
      }
      void this.render();
    });
    this.root.querySelectorAll('button[data-restore-backup]').forEach((b) => b.addEventListener('click', async () => {
      const name = (b as HTMLElement).dataset.restoreBackup!;
      if (!confirm(`Restore backup "${name}"? A pre-restore safety backup will be created first.`)) return;
      try {
        await api('/api/v1/backups/restore', { method: 'POST', body: JSON.stringify({ name }) });
        this.configDraft = '';
        this.notify(`Restored backup: ${name}`);
      } catch (err: any) {
        this.notify(err.message, true);
      }
      void this.render();
    }));
    this.root.querySelectorAll('button[data-del-backup]').forEach((b) => b.addEventListener('click', async () => {
      const name = (b as HTMLElement).dataset.delBackup!;
      if (!confirm(`Delete backup "${name}"?`)) return;
      try {
        await api(`/api/v1/backups/${encodeURIComponent(name)}`, { method: 'DELETE' });
        this.notify(`Deleted backup: ${name}`);
      } catch (err: any) {
        this.notify(err.message, true);
      }
      void this.render();
    }));
    this.root.querySelector('#save-cfg-btn')?.addEventListener('click', async () => {
      try {
        const raw = (this.root.querySelector('#cfg-json') as HTMLTextAreaElement).value;
        const snapshot = JSON.parse(raw);
        await api('/api/v1/config', {
          method: 'PUT',
          body: JSON.stringify({ expected_version: this.configVersion, note: 'UI edit', snapshot }),
        });
        this.notify('Configuration validated and applied atomically.');
        this.configDraft = '';
      } catch (err: any) {
        this.notify(err.message, true);
      }
      void this.render();
    });

    // --- OIDC / Authelia settings ---
    this.root.querySelector('#mcp-gen-btn')?.addEventListener('click', () => {
      const bytes = new Uint8Array(24);
      crypto.getRandomValues(bytes);
      const hex = Array.from(bytes).map((b) => b.toString(16).padStart(2, '0')).join('');
      const inp = this.root.querySelector('#mcp-token') as HTMLInputElement | null;
      if (inp) { inp.value = `rlm-mcp-${hex}`; inp.type = 'text'; }
    });
    this.root.querySelector('#mcp-copy-btn')?.addEventListener('click', async () => {
      const tok = (this.root.querySelector('#mcp-token') as HTMLInputElement)?.value.trim() || '';
      const snippet = JSON.stringify({
        mcpServers: {
          routellm: {
            url: `${window.location.origin}/mcp`,
            headers: tok ? { Authorization: `Bearer ${tok}` } : {},
          },
        },
      }, null, 2);
      try {
        await navigator.clipboard.writeText(snippet);
        this.notify('Copied MCP connection JSON to clipboard.');
      } catch {
        this.notify('Copy failed — check browser clipboard permissions.', true);
      }
      void this.render();
    });
    this.root.querySelectorAll('button[data-toggle-sec]').forEach((b) => b.addEventListener('click', () => {
      const key = (b as HTMLElement).dataset.toggleSec!;
      this.openSettingsSec = this.openSettingsSec === key ? null : key;
      void this.render();
    }));
    this.root.querySelectorAll('button[data-close-sec]').forEach((b) => b.addEventListener('click', () => {
      this.openSettingsSec = null;
      void this.render();
    }));
    this.root.querySelector('#hlp-add-btn')?.addEventListener('click', () => {
      this.editingHelper = { _isNew: true, id: '', name: '', url: '', enabled: true, show_in_overview: true, show_in_system: true };
      void this.render();
    });
    this.root.querySelector('#hlp-cancel')?.addEventListener('click', () => { this.editingHelper = null; void this.render(); });
    this.root.querySelectorAll('button[data-edit-hlp]').forEach((b) => b.addEventListener('click', () => {
      const id = (b as HTMLElement).dataset.editHlp!;
      if (this.editingHelper && !this.editingHelper._isNew && this.editingHelper.id === id) { this.editingHelper = null; void this.render(); return; }
      const h = (this.cachedSnap?.helpers || []).find((x: any) => x.id === id);
      if (h) this.editingHelper = { ...structuredClone(h), _isNew: false };
      void this.render();
    }));
    this.root.querySelectorAll('button[data-del-hlp]').forEach((b) => b.addEventListener('click', async () => {
      const id = (b as HTMLElement).dataset.delHlp!;
      if (!confirm(`Delete helper node "${id}"?`)) return;
      const snap = structuredClone(this.cachedSnap);
      snap.helpers = (snap.helpers || []).filter((x: any) => x.id !== id);
      try { await this.saveSnapshot(snap, `Delete helper ${id}`); } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    }));
    this.root.querySelector('#helper-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      snap.helpers = snap.helpers || [];
      const id = this.editingHelper?.id || ('hlp-' + Math.random().toString(36).slice(2, 8));
      const item: any = {
        id,
        name: (this.root.querySelector('#hlp-name') as HTMLInputElement).value.trim(),
        url: (this.root.querySelector('#hlp-url') as HTMLInputElement).value.trim().replace(/\/+$/, ''),
        api_key: (this.root.querySelector('#hlp-key') as HTMLInputElement).value.trim(),
        enabled: (this.root.querySelector('#hlp-en') as HTMLInputElement).checked,
        show_in_overview: (this.root.querySelector('#hlp-ov') as HTMLInputElement).checked,
        show_in_system: (this.root.querySelector('#hlp-sys') as HTMLInputElement).checked,
      };
      const idx = snap.helpers.findIndex((x: any) => x.id === id);
      if (idx >= 0) snap.helpers[idx] = { ...snap.helpers[idx], ...item };
      else snap.helpers.push(item);
      try {
        await this.saveSnapshot(snap, `Save helper ${item.name}`);
        this.editingHelper = null;
        this.notify(`Saved helper node ${item.name}.`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelector('#mcp-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      snap.mcp = {
        enabled: (this.root.querySelector('#mcp-enabled') as HTMLInputElement).checked,
        allow_lan: (this.root.querySelector('#mcp-lan') as HTMLInputElement).checked,
        require_auth: (this.root.querySelector('#mcp-auth') as HTMLInputElement).checked,
        token: (this.root.querySelector('#mcp-token') as HTMLInputElement).value.trim(),
      };
      try { await this.saveSnapshot(snap, 'Update MCP settings'); } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelector('#oidc-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      if (!this.cachedSnap) return;
      const snap = structuredClone(this.cachedSnap);
      snap.security = snap.security || {};
      snap.security.oidc = {
        enabled: (this.root.querySelector('#o-enabled') as HTMLInputElement).checked,
        issuer_url: (this.root.querySelector('#o-issuer') as HTMLInputElement).value.trim(),
        client_id: (this.root.querySelector('#o-client-id') as HTMLInputElement).value.trim(),
        client_secret_ref: (this.root.querySelector('#o-secret-ref') as HTMLInputElement).value.trim(),
        redirect_url: (this.root.querySelector('#o-redirect') as HTMLInputElement).value.trim(),
        scopes: csvList((this.root.querySelector('#o-scopes') as HTMLInputElement).value),
        group_claim: (this.root.querySelector('#o-claim') as HTMLInputElement).value.trim() || 'groups',
        admin_groups: csvList((this.root.querySelector('#o-admin-groups') as HTMLInputElement).value),
        viewer_groups: csvList((this.root.querySelector('#o-viewer-groups') as HTMLInputElement).value),
      };
      try {
        await this.saveSnapshot(snap, 'Update OIDC settings');
        this.notify('OIDC settings saved atomically.');
      } catch (err: any) {
        this.notify(err.message, true);
      }
      void this.render();
    });

    // --- Endpoints CRUD ---
    this.root.querySelector('#new-ep-btn')?.addEventListener('click', () => {
      this.editingEndpoint = { _isNew: true, adapter: 'openai', group_id: this.cachedSnap?.groups?.[0]?.id || 'strata', enabled: true, require_vram_to_wake: false, min_free_vram_mib: 15360 };
      void this.render();
    });
    this.root.querySelector('#cancel-ep-btn')?.addEventListener('click', () => { this.editingEndpoint = null; void this.render(); });
    this.root.querySelector('#dup-ep-btn')?.addEventListener('click', () => {
      if (!this.editingEndpoint) return;
      const item = structuredClone(this.editingEndpoint);
      const existing = new Set((this.cachedSnap?.endpoints || []).map((x: any) => x.id));
      let n = 1;
      let newID = `${item.id}-copy-${n}`;
      while (existing.has(newID)) { n++; newID = `${item.id}-copy-${n}`; }
      item.id = newID;
      item.name = `${item.name || item.id} Copy ${n}`;
      item._isNew = true;
      delete item.has_api_key;
      this.origEditID = '';
      this.editingEndpoint = item;
      void this.render();
    });
    this.root.querySelectorAll('button[data-edit-ep]').forEach((b) => b.addEventListener('click', () => {
      const id = (b as HTMLElement).dataset.editEp!;
      if (this.editingEndpoint && !this.editingEndpoint._isNew && this.editingEndpoint.id === id) { this.editingEndpoint = null; this.origEditID = ''; void this.render(); return; }
      this.origEditID = id;
      this.editingEndpoint = structuredClone((this.cachedSnap?.endpoints || []).find((x: any) => x.id === id));
      void this.render();
    }));
    this.root.querySelectorAll('button[data-del-ep]').forEach((b) => b.addEventListener('click', async () => {
      const id = (b as HTMLElement).dataset.delEp!;
      if (!confirm(`Delete endpoint "${id}"?`)) return;
      const snap = structuredClone(this.cachedSnap);
      snap.endpoints = (snap.endpoints || []).filter((x: any) => x.id !== id);
      try {
        await this.saveSnapshot(snap, `Delete endpoint ${id}`);
        this.notify(`Deleted endpoint ${id}.`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    }));
    this.root.querySelector('#ep-check-all-btn')?.addEventListener('click', async () => {
      try {
        const res = await api('/api/v1/endpoints/health/check', { method: 'POST' });
        const items: any[] = res.items || [];
        const down = items.filter((x) => !x.up).map((x) => x.name);
        if (down.length) this.notify(`Health check complete — DOWN: ${down.join(', ')}`, true);
        else this.notify(`Health check complete — ${items.length} enabled endpoint${items.length === 1 ? '' : 's'} UP.`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelector('#ep-unload')?.addEventListener('change', (e) => {
      const on = (e.target as HTMLInputElement).checked;
      const pw = this.root.querySelector('#ep-unload-path-wrap') as HTMLElement | null;
      const sw = this.root.querySelector('#ep-unload-sec-wrap') as HTMLElement | null;
      if (pw) pw.style.display = on ? '' : 'none';
      if (sw) sw.style.display = on ? '' : 'none';
    });
    this.root.querySelector('#ep-req-vram')?.addEventListener('change', (e) => {
      const vw = this.root.querySelector('#ep-vram-wrap') as HTMLElement | null;
      if (vw) vw.style.display = (e.target as HTMLInputElement).checked ? '' : 'none';
    });
    this.root.querySelector('#ep-hc-enabled')?.addEventListener('change', (e) => {
      const hw = this.root.querySelector('#ep-hc-min-wrap') as HTMLElement | null;
      if (hw) hw.style.display = (e.target as HTMLInputElement).checked ? '' : 'none';
    });
    this.root.querySelector('#ep-adapter')?.addEventListener('change', (e) => {
      const kw = this.root.querySelector('#ep-keyless-wrap') as HTMLElement | null;
      if (kw) kw.style.display = (e.target as HTMLSelectElement).value === 'rerank' ? '' : 'none';
    });
    this.root.querySelector('#ep-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      const item: any = {
        id: (this.root.querySelector('#ep-id') as HTMLInputElement).value.trim(),
        name: (this.root.querySelector('#ep-name') as HTMLInputElement).value.trim(),
        base_url: (this.root.querySelector('#ep-url') as HTMLInputElement).value.trim(),
        adapter: (this.root.querySelector('#ep-adapter') as HTMLSelectElement).value,
        group_id: (this.root.querySelector('#ep-group') as HTMLSelectElement).value,
        api_key: (this.root.querySelector('#ep-apikey') as HTMLInputElement).value.trim(),
        api_key_ref: (this.root.querySelector('#ep-keyref') as HTMLInputElement).value.trim(),
        min_free_vram_mib: Number((this.root.querySelector('#ep-vram') as HTMLInputElement).value) || 0,
        unload_path: (this.root.querySelector('#ep-unload-path') as HTMLInputElement).value.trim(),
        unload_idle_sec: Math.max(0, Number((this.root.querySelector('#ep-unload-sec') as HTMLInputElement).value) || 0),
        enabled: (this.root.querySelector('#ep-enabled') as HTMLInputElement).checked,
        require_vram_to_wake: (this.root.querySelector('#ep-req-vram') as HTMLInputElement).checked,
        supports_unload: (this.root.querySelector('#ep-unload') as HTMLInputElement).checked,
        allow_keyless_lan: (this.root.querySelector('#ep-keyless') as HTMLInputElement).checked,
        health_check_enabled: (this.root.querySelector('#ep-hc-enabled') as HTMLInputElement).checked,
        health_check_min: Math.max(1, Number((this.root.querySelector('#ep-hc-min') as HTMLInputElement).value) || 5),
        health_path: '/v1/models',
      };
      snap.endpoints = snap.endpoints || [];
      const idx = snap.endpoints.findIndex((x: any) => x.id === (this.origEditID || item.id));
      let rename: any = undefined;
      if (idx >= 0) {
        if (this.origEditID && this.origEditID !== item.id) {
          rename = { kind: 'endpoint', old_key: this.origEditID, new_key: item.id };
        }
        snap.endpoints[idx] = { ...snap.endpoints[idx], ...item };
      } else {
        snap.endpoints.push(item);
      }
      try {
        await this.saveSnapshot(snap, `Save endpoint ${item.id}`, rename);
        this.editingEndpoint = null;
        this.origEditID = '';
        this.notify(`Saved endpoint ${item.id}.`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });

    // --- Real Models CRUD ---
    this.root.querySelector('#new-mod-btn')?.addEventListener('click', () => {
      this.editingModel = { _isNew: true, endpoint_id: this.cachedSnap?.endpoints?.[0]?.id || '', context_window: 262144, max_output_tokens: 32768, capabilities: { text: true, vision: false, tools: true, reasoning: true, structured_output: true } };
      void this.render();
    });
    this.root.querySelector('#cancel-mod-btn')?.addEventListener('click', () => { this.editingModel = null; void this.render(); });
    this.root.querySelector('#dup-mod-btn')?.addEventListener('click', () => {
      if (!this.editingModel) return;
      const item = structuredClone(this.editingModel);
      const existing = new Set((this.cachedSnap?.models || []).map((x: any) => x.id));
      let n = 1;
      let newID = `${item.id}-copy-${n}`;
      while (existing.has(newID)) { n++; newID = `${item.id}-copy-${n}`; }
      item.id = newID;
      item.display_name = `${item.display_name || item.id} Copy ${n}`;
      item._isNew = true;
      this.origEditID = '';
      this.editingModel = item;
      void this.render();
    });
    this.root.querySelector('#mod-detect-btn')?.addEventListener('click', async () => {
      const epID = (this.root.querySelector('#mod-ep') as HTMLSelectElement)?.value;
      if (!epID) return;
      try {
        const res = await api(`/api/v1/endpoints/${encodeURIComponent(epID)}/models`);
        const rawList: any[] = res?.data || res?.models || (Array.isArray(res) ? res : []);
        this.detectedModels = rawList.map((d: any) => {
          // Prefer serving n_ctx / context_length over n_ctx_train (which is the theoretical training max, e.g. 262144 vs 8192).
          const ctx = d.meta?.n_ctx || d.context_length || d.max_context_length || d.max_model_len || d.limit?.context || d.meta?.n_ctx_train || undefined;
          const out = d.limit?.output || d.meta?.llamaswap?.max_output_tokens || d.max_output_tokens || d.max_tokens || d.top_provider?.max_completion_tokens || undefined;
          return { id: String(d.id || d.name || ''), context_window: ctx ? Number(ctx) : undefined, max_output_tokens: out ? Number(out) : undefined };
        }).filter((d) => d.id);
        const dl = this.root.querySelector('#mod-up-list');
        if (dl) dl.innerHTML = this.detectedModels.map((dm) => `<option value="${esc(dm.id)}"></option>`).join('');
        const first = this.detectedModels[0];
        if (first) {
          const upEl = this.root.querySelector('#mod-up') as HTMLInputElement;
          const idEl = this.root.querySelector('#mod-id') as HTMLInputElement;
          const dispEl = this.root.querySelector('#mod-disp') as HTMLInputElement;
          const ctxEl = this.root.querySelector('#mod-ctx') as HTMLInputElement;
          const outEl = this.root.querySelector('#mod-out') as HTMLInputElement;
          upEl.value = first.id;
          if (first.context_window && ctxEl) ctxEl.value = String(first.context_window);
          if (first.max_output_tokens && outEl) outEl.value = String(first.max_output_tokens);
          const friendly = first.id.replace(/^.*\//, '').replace(/\.gguf$/i, '');
          if (!dispEl.value.trim()) dispEl.value = friendly;
          if (!idEl.value.trim()) idEl.value = friendly.toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^-+|-+$/g, '');
          this.notify(`Detected ${this.detectedModels.length} model(s) from ${epID}. Selected "${first.id}".`);
        } else {
          this.notify(`No models returned by ${epID}.`, true);
        }
      } catch (err: any) {
        this.notify(`Detect failed: ${err.message}`, true);
      }
    });
    this.root.querySelectorAll('button[data-edit-mod]').forEach((b) => b.addEventListener('click', () => {
      const id = (b as HTMLElement).dataset.editMod!;
      if (this.editingModel && !this.editingModel._isNew && this.editingModel.id === id) { this.editingModel = null; this.origEditID = ''; void this.render(); return; }
      this.origEditID = id;
      this.editingModel = structuredClone((this.cachedSnap?.models || []).find((x: any) => x.id === id));
      void this.render();
    }));
    this.root.querySelectorAll('button[data-del-mod]').forEach((b) => b.addEventListener('click', async () => {
      const id = (b as HTMLElement).dataset.delMod!;
      if (!confirm(`Delete real model "${id}"?`)) return;
      const snap = structuredClone(this.cachedSnap);
      snap.models = (snap.models || []).filter((x: any) => x.id !== id);
      try {
        await this.saveSnapshot(snap, `Delete model ${id}`);
        this.notify(`Deleted model ${id}.`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    }));
    this.root.querySelector('#mod-track-costs')?.addEventListener('change', (e) => {
      const show = (e.target as HTMLInputElement).checked;
      this.root.querySelectorAll('.mod-cost-field').forEach((el) => { (el as HTMLElement).style.display = show ? '' : 'none'; });
    });
    this.root.querySelector('#mod-or-fetch-btn')?.addEventListener('click', async () => {
      const inp = this.root.querySelector('#mod-or-model') as HTMLInputElement | null;
      const raw = (inp?.value || '').trim();
      if (!raw) { this.notify('Enter an OpenRouter model ID or URL first.', true); void this.render(); return; }
      const btn = this.root.querySelector('#mod-or-fetch-btn') as HTMLButtonElement | null;
      if (btn) { btn.disabled = true; btn.textContent = 'Fetching…'; }
      try {
        const res = await api('/api/v1/models/openrouter-sync', {
          method: 'POST',
          body: JSON.stringify({ openrouter_model: raw }),
        });
        if (inp) inp.value = res.openrouter_model || raw;
        const pin = this.root.querySelector('#mod-pin') as HTMLInputElement | null;
        const pout = this.root.querySelector('#mod-pout') as HTMLInputElement | null;
        if (pin) pin.value = Number(res.price_in_per_mtok || 0).toFixed(4);
        if (pout) pout.value = Number(res.price_out_per_mtok || 0).toFixed(4);
        if (this.editingModel) {
          this.editingModel.openrouter_model = res.openrouter_model || raw;
          this.editingModel.price_in_per_mtok = Number(res.price_in_per_mtok || 0);
          this.editingModel.price_out_per_mtok = Number(res.price_out_per_mtok || 0);
          this.editingModel.openrouter_last_synced_at = res.synced_at || new Date().toISOString();
          this.editingModel.openrouter_last_error = '';
        }
        this.notify(`Fetched OpenRouter pricing for ${res.openrouter_model}: $${Number(res.price_in_per_mtok || 0).toFixed(4)} / $${Number(res.price_out_per_mtok || 0).toFixed(4)} per 1M.`);
      } catch (err: any) {
        this.notify(err.message || 'OpenRouter fetch failed', true);
      } finally {
        if (btn) { btn.disabled = false; btn.textContent = 'Fetch'; }
      }
    });
    this.root.querySelector('#mod-bc-en')?.addEventListener('change', (e) => {
      const show = (e.target as HTMLInputElement).checked;
      this.root.querySelectorAll('.mod-bc-field').forEach((el) => { (el as HTMLElement).style.display = show ? '' : 'none'; });
    });
    this.root.querySelector('#mod-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      const item: any = {
        id: (this.root.querySelector('#mod-id') as HTMLInputElement).value.trim(),
        endpoint_id: (this.root.querySelector('#mod-ep') as HTMLSelectElement).value,
        upstream_model: (this.root.querySelector('#mod-up') as HTMLInputElement).value.trim(),
        display_name: (this.root.querySelector('#mod-disp') as HTMLInputElement).value.trim(),
        context_window: Number((this.root.querySelector('#mod-ctx') as HTMLInputElement).value) || 262144,
        max_input_tokens: Number((this.root.querySelector('#mod-ctx') as HTMLInputElement).value) || 225000,
        max_output_tokens: (() => {
          const v = (this.root.querySelector('#mod-out') as HTMLInputElement).value.trim();
          return v === '' ? 0 : Math.max(0, Number(v) || 0);
        })(),
        track_costs: Boolean((this.root.querySelector('#mod-track-costs') as HTMLInputElement | null)?.checked),
        openrouter_model: (() => {
          const tc = Boolean((this.root.querySelector('#mod-track-costs') as HTMLInputElement | null)?.checked);
          if (!tc) return '';
          return (this.root.querySelector('#mod-or-model') as HTMLInputElement | null)?.value.trim() || '';
        })(),
        openrouter_refresh_hours: Math.max(1, Math.min(720, Number((this.root.querySelector('#mod-or-hours') as HTMLInputElement | null)?.value) || 24)),
        price_in_per_mtok: (() => {
          const tc = Boolean((this.root.querySelector('#mod-track-costs') as HTMLInputElement | null)?.checked);
          if (!tc) return 0;
          return Number((this.root.querySelector('#mod-pin') as HTMLInputElement).value) || 0;
        })(),
        price_out_per_mtok: (() => {
          const tc = Boolean((this.root.querySelector('#mod-track-costs') as HTMLInputElement | null)?.checked);
          if (!tc) return 0;
          return Number((this.root.querySelector('#mod-pout') as HTMLInputElement).value) || 0;
        })(),
        billing_cycle_enabled: !!(this.root.querySelector('#mod-bc-en') as HTMLInputElement | null)?.checked,
        billing_reset_date: (this.root.querySelector('#mod-bdate') as HTMLInputElement)?.value.trim() || '',
        billing_cycle_day: Math.min(31, Math.max(0, Number((this.root.querySelector('#mod-bday') as HTMLInputElement)?.value) || 0)),
        capabilities: {
          text: (this.root.querySelector('#cap-text') as HTMLInputElement).checked,
          vision: (this.root.querySelector('#cap-vision') as HTMLInputElement).checked,
          tools: (this.root.querySelector('#cap-tools') as HTMLInputElement).checked,
          reasoning: (this.root.querySelector('#cap-reason') as HTMLInputElement).checked,
          structured_output: (this.root.querySelector('#cap-struct') as HTMLInputElement).checked,
        },
      };
      snap.models = snap.models || [];
      const idx = snap.models.findIndex((x: any) => x.id === (this.origEditID || item.id));
      let rename: any = undefined;
      if (item.track_costs) {
        const prev = idx >= 0 ? snap.models[idx] : null;
        const hist: any[] = Array.isArray(prev?.price_history) ? [...prev.price_history] : [];
        const priceChanged = !prev || hist.length === 0 || Number(prev.price_in_per_mtok || 0) !== item.price_in_per_mtok || Number(prev.price_out_per_mtok || 0) !== item.price_out_per_mtok;
        if (priceChanged) {
          hist.push({
            date: new Date().toISOString(),
            price_in_per_mtok: item.price_in_per_mtok,
            price_out_per_mtok: item.price_out_per_mtok,
            source: item.openrouter_model ? 'openrouter' : 'manual',
          });
          item.price_history = hist.slice(-200);
        } else {
          item.price_history = hist;
        }
      }
      if (idx >= 0) {
        if (this.origEditID && this.origEditID !== item.id) {
          rename = { kind: 'model', old_key: this.origEditID, new_key: item.id };
        }
        snap.models[idx] = { ...snap.models[idx], ...item };
      } else {
        snap.models.push(item);
      }
      try {
        await this.saveSnapshot(snap, `Save model ${item.id}`, rename);
        this.editingModel = null;
        this.origEditID = '';
        this.notify(`Saved model ${item.id}.`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });

    // --- Virtual Models CRUD ---
    this.root.querySelector('#new-virt-btn')?.addEventListener('click', () => {
      this.editingVirtual = { _isNew: true, id: 'v-' + Math.random().toString(36).slice(2, 8), candidates: [], auto_max_bytes: 262144, queue_on_primary: true, enabled: true };
      void this.render();
    });
    this.root.querySelector('#cancel-virt-btn')?.addEventListener('click', () => { this.editingVirtual = null; void this.render(); });
    this.root.querySelector('#dup-virt-btn')?.addEventListener('click', () => {
      if (!this.editingVirtual) return;
      const item = structuredClone(this.editingVirtual);
      const existing = new Set((this.cachedSnap?.virtual_models || []).map((x: any) => x.name));
      let n = 1;
      let newName = `${item.name}-copy-${n}`;
      while (existing.has(newName)) { n++; newName = `${item.name}-copy-${n}`; }
      item.id = 'v-' + Math.random().toString(36).slice(2, 8);
      item.name = newName;
      item._isNew = true;
      this.origEditID = '';
      this.editingVirtual = item;
      void this.render();
    });
    this.root.querySelectorAll('button[data-edit-virt]').forEach((b) => b.addEventListener('click', () => {
      const id = (b as HTMLElement).dataset.editVirt!;
      if (this.editingVirtual && !this.editingVirtual._isNew && this.editingVirtual.id === id) { this.editingVirtual = null; void this.render(); return; }
      this.editingVirtual = structuredClone((this.cachedSnap?.virtual_models || []).find((x: any) => x.id === id));
      void this.render();
    }));
    this.root.querySelectorAll('button[data-del-virt]').forEach((b) => b.addEventListener('click', async () => {
      const id = (b as HTMLElement).dataset.delVirt!;
      if (!confirm(`Delete virtual model "${id}"?`)) return;
      const snap = structuredClone(this.cachedSnap);
      snap.virtual_models = (snap.virtual_models || []).filter((x: any) => x.id !== id);
      try {
        await this.saveSnapshot(snap, `Delete virtual model ${id}`);
        this.notify(`Deleted virtual model ${id}.`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    }));
    this.root.querySelector('#virt-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      const item: any = {
        id: this.editingVirtual.id || ('v-' + Math.random().toString(36).slice(2, 8)),
        name: (this.root.querySelector('#v-name') as HTMLInputElement).value.trim(),
        candidates: csvList((this.root.querySelector('#v-cands') as HTMLInputElement).value),
        auto_max_bytes: Number((this.root.querySelector('#v-bytes') as HTMLInputElement).value) || 0,
        auto_max_tokens: Number((this.root.querySelector('#v-tokens') as HTMLInputElement | null)?.value) || 0,
        description: (this.root.querySelector('#v-desc') as HTMLInputElement).value.trim(),
        enabled: (this.root.querySelector('#v-enabled') as HTMLInputElement).checked,
        hidden_from_models: (this.root.querySelector('#v-hidden-models') as HTMLInputElement).checked,
        queue_on_primary: (this.root.querySelector('#v-queue') as HTMLInputElement).checked,
        require_vision: (this.root.querySelector('#v-vis') as HTMLInputElement).checked,
        require_tools: (this.root.querySelector('#v-tools') as HTMLInputElement).checked,
        require_reasoning: (this.root.querySelector('#v-reason') as HTMLInputElement).checked,
      };
      snap.virtual_models = snap.virtual_models || [];
      const idx = snap.virtual_models.findIndex((x: any) => x.id === item.id);
      if (idx >= 0) snap.virtual_models[idx] = { ...snap.virtual_models[idx], ...item };
      else snap.virtual_models.push(item);
      try {
        await this.saveSnapshot(snap, `Save virtual model ${item.name}`);
        this.editingVirtual = null;
        this.notify(`Saved virtual model ${item.name}.`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });

    // --- Aliases CRUD ---
    this.root.querySelector('#new-alias-btn')?.addEventListener('click', () => {
      this.editingAlias = { _isNew: true, id: 'a-' + Math.random().toString(36).slice(2, 8), model_id: this.cachedSnap?.models?.[0]?.id || '', enabled: true, max_output_tokens: 16384, defaults: { temperature: 0.7, top_p: 0.8, reasoning_effort: 'none', reasoning_budget_tokens: 0, presence_penalty: 0 } };
      void this.render();
    });
    this.root.querySelector('#cancel-alias-btn')?.addEventListener('click', () => { this.editingAlias = null; void this.render(); });
    this.root.querySelector('#dup-alias-btn')?.addEventListener('click', async () => {
      const a = this.editingAlias;
      if (!a || a._isNew) return;
      if (!confirm(`Duplicate alias "${a.name}"?`)) return;
      const snap = structuredClone(this.cachedSnap);
      snap.aliases = snap.aliases || [];
      const existingNames = new Set<string>(snap.aliases.map((x: any) => String(x.name || '')));
      const base = String(a.name || 'alias').replace(/\s+Copy\s+\d+$/i, '');
      let n = 1;
      while (existingNames.has(`${base} Copy ${n}`)) n++;
      const nextName = `${base} Copy ${n}`;
      snap.aliases.push({
        ...structuredClone(a),
        id: 'a-' + Math.random().toString(36).slice(2, 8),
        name: nextName,
      });
      try {
        await this.saveSnapshot(snap, `Duplicate alias ${a.name}`);
        this.editingAlias = null;
        this.notify(`Duplicated alias as "${nextName}".`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelectorAll('button[data-edit-alias]').forEach((b) => b.addEventListener('click', () => {
      const id = (b as HTMLElement).dataset.editAlias!;
      if (this.editingAlias && !this.editingAlias._isNew && this.editingAlias.id === id) { this.editingAlias = null; void this.render(); return; }
      this.editingAlias = structuredClone((this.cachedSnap?.aliases || []).find((x: any) => x.id === id));
      void this.render();
    }));
    this.root.querySelector('#alias-sel-all')?.addEventListener('change', (e) => {
      const checked = (e.target as HTMLInputElement).checked;
      if (checked) for (const a of this.cachedSnap?.aliases || []) this.selectedAliases.add(a.id);
      else this.selectedAliases.clear();
      void this.render();
    });
    this.root.querySelectorAll('input[data-sel-alias]').forEach((cb) => cb.addEventListener('change', (e) => {
      const id = (cb as HTMLElement).dataset.selAlias!;
      if ((e.target as HTMLInputElement).checked) this.selectedAliases.add(id);
      else this.selectedAliases.delete(id);
      void this.render();
    }));
    this.root.querySelector('#ba-clear-btn')?.addEventListener('click', () => { this.selectedAliases.clear(); void this.render(); });
    this.root.querySelector('#ba-dup-btn')?.addEventListener('click', async () => {
      const count = this.selectedAliases.size;
      if (!count) return;
      if (!confirm(`Duplicate ${count} selected alias(es)?`)) return;
      const snap = structuredClone(this.cachedSnap);
      snap.aliases = snap.aliases || [];
      const existingNames = new Set<string>(snap.aliases.map((a: any) => String(a.name || '')));
      for (const a of [...snap.aliases]) {
        if (!this.selectedAliases.has(a.id)) continue;
        const base = String(a.name || 'alias').replace(/\s+Copy\s+\d+$/i, '');
        let n = 1;
        while (existingNames.has(`${base} Copy ${n}`)) n++;
        const nextName = `${base} Copy ${n}`;
        existingNames.add(nextName);
        snap.aliases.push({
          ...structuredClone(a),
          id: 'a-' + Math.random().toString(36).slice(2, 8),
          name: nextName,
        });
      }
      try {
        await this.saveSnapshot(snap, `Duplicate ${count} aliases`);
        this.selectedAliases.clear();
        this.notify(`Duplicated ${count} alias(es).`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelector('#save-alias-prof-btn')?.addEventListener('click', async () => {
      const name = prompt('Profile name (e.g. "Qwen Flash" or "Nemochonk"):')?.trim();
      if (!name) return;
      const snap = structuredClone(this.cachedSnap);
      const targets = (snap.aliases || []).filter((a: any) => this.selectedAliases.size === 0 || this.selectedAliases.has(a.id));
      if (!targets.length) { this.notify('No aliases to save.', true); void this.render(); return; }
      snap.alias_profiles = snap.alias_profiles || [];
      const prof = {
        id: 'prof-' + Math.random().toString(36).slice(2, 8),
        name,
        entries: targets.map((a: any) => ({
          alias_id: a.id,
          alias_name: a.name,
          description: a.description || '',
          model_id: a.model_id,
          max_input_tokens: a.max_input_tokens || 0,
          max_output_tokens: a.max_output_tokens || 0,
          hidden_from_models: Boolean(a.hidden_from_models),
          enabled: a.enabled !== false,
          defaults: structuredClone(a.defaults || {}),
          additional_params: a.additional_params ? structuredClone(a.additional_params) : undefined,
          additional_params_mode: a.additional_params_mode || '',
        })),
      };
      snap.alias_profiles.push(prof);
      snap.active_alias_profile = prof.id;
      try {
        await this.saveSnapshot(snap, `Save alias profile ${name}`);
        this.notify(`Saved profile "${name}" (${targets.length} aliases).`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelectorAll('button[data-apply-prof]').forEach((b) => b.addEventListener('click', async () => {
      const id = (b as HTMLElement).dataset.applyProf!;
      const snap = structuredClone(this.cachedSnap);
      const pf = (snap.alias_profiles || []).find((x: any) => x.id === id);
      if (!pf) return;
      if (!confirm(`Apply profile "${pf.name}" (${(pf.entries || []).length} aliases)? Aliases not in this profile will be removed.`)) return;
      snap.aliases = (pf.entries || []).map((e: any) => {
        const a: any = {
          id: e.alias_id || ('a-' + Math.random().toString(36).slice(2, 8)),
          name: e.alias_name || e.alias_id,
          description: e.description || '',
          model_id: e.model_id || '',
          max_input_tokens: e.max_input_tokens || 0,
          max_output_tokens: e.max_output_tokens || 0,
          hidden_from_models: Boolean(e.hidden_from_models),
          enabled: e.enabled !== false,
          defaults: structuredClone(e.defaults || {}),
        };
        if (e.additional_params) a.additional_params = structuredClone(e.additional_params);
        if (e.additional_params_mode) a.additional_params_mode = e.additional_params_mode;
        return a;
      });
      snap.active_alias_profile = pf.id;
      try {
        await this.saveSnapshot(snap, `Apply alias profile ${pf.name}`);
        this.notify(`Applied profile "${pf.name}".`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    }));
    this.root.querySelectorAll('button[data-update-prof]').forEach((b) => b.addEventListener('click', async () => {
      const id = (b as HTMLElement).dataset.updateProf!;
      const snap = structuredClone(this.cachedSnap);
      const pf = (snap.alias_profiles || []).find((x: any) => x.id === id);
      if (!pf) return;
      const targets = (snap.aliases || []).filter((a: any) => this.selectedAliases.size === 0 || this.selectedAliases.has(a.id));
      if (!targets.length) { this.notify('No aliases to update profile from.', true); void this.render(); return; }
      if (!confirm(`Update profile "${pf.name}" with current ${targets.length} alias(es)?`)) return;
      pf.entries = targets.map((a: any) => ({
        alias_id: a.id,
        alias_name: a.name,
        description: a.description || '',
        model_id: a.model_id,
        max_input_tokens: a.max_input_tokens || 0,
        max_output_tokens: a.max_output_tokens || 0,
        hidden_from_models: Boolean(a.hidden_from_models),
        enabled: a.enabled !== false,
        defaults: structuredClone(a.defaults || {}),
        additional_params: a.additional_params ? structuredClone(a.additional_params) : undefined,
        additional_params_mode: a.additional_params_mode || '',
      }));
      try {
        await this.saveSnapshot(snap, `Update alias profile ${pf.name}`);
        this.notify(`Updated profile "${pf.name}" (${targets.length} aliases).`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    }));
    this.root.querySelectorAll('button[data-rename-prof]').forEach((b) => b.addEventListener('click', async () => {
      const id = (b as HTMLElement).dataset.renameProf!;
      const snap = structuredClone(this.cachedSnap);
      const pf = (snap.alias_profiles || []).find((x: any) => x.id === id);
      if (!pf) return;
      const next = prompt(`Rename profile "${pf.name}" to:`, pf.name)?.trim();
      if (!next || next === pf.name) return;
      pf.name = next;
      try {
        await this.saveSnapshot(snap, `Rename alias profile to ${next}`);
        this.notify(`Renamed profile to "${next}".`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    }));
    this.root.querySelectorAll('button[data-del-prof]').forEach((b) => b.addEventListener('click', async () => {
      const id = (b as HTMLElement).dataset.delProf!;
      const snap = structuredClone(this.cachedSnap);
      const pf = (snap.alias_profiles || []).find((x: any) => x.id === id);
      if (!confirm(`Delete alias profile "${pf?.name || id}"?`)) return;
      snap.alias_profiles = (snap.alias_profiles || []).filter((x: any) => x.id !== id);
      if (snap.active_alias_profile === id) snap.active_alias_profile = '';
      try {
        await this.saveSnapshot(snap, `Delete alias profile ${id}`);
        this.notify(`Deleted profile "${pf?.name || id}".`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    }));
    this.root.querySelector('#batch-alias-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const count = this.selectedAliases.size;
      if (!count) return;
      const modelID = (this.root.querySelector('#ba-model') as HTMLSelectElement).value;
      const maxOutRaw = (this.root.querySelector('#ba-maxout') as HTMLInputElement).value.trim();
      const tempRaw = (this.root.querySelector('#ba-temp') as HTMLInputElement).value.trim();
      const topPRaw = (this.root.querySelector('#ba-topp') as HTMLInputElement).value.trim();
      const effort = (this.root.querySelector('#ba-effort') as HTMLSelectElement).value;
      const budgetRaw = (this.root.querySelector('#ba-budget') as HTMLInputElement).value.trim();
      const presRaw = (this.root.querySelector('#ba-pres') as HTMLInputElement).value.trim();
      const topKRaw = (this.root.querySelector('#ba-topk') as HTMLInputElement).value.trim();
      const minPRaw = (this.root.querySelector('#ba-minp') as HTMLInputElement).value.trim();
      const repRaw = (this.root.querySelector('#ba-rep') as HTMLInputElement).value.trim();
      const enabledSel = (this.root.querySelector('#ba-enabled') as HTMLSelectElement).value;
      const hiddenSel = (this.root.querySelector('#ba-hidden-models') as HTMLSelectElement).value;
      const changed: string[] = [];
      if (modelID) changed.push(`model=${modelID}`);
      if (maxOutRaw !== '') changed.push(`max_out=${maxOutRaw}`);
      if (tempRaw !== '') changed.push(`temp=${tempRaw}`);
      if (topPRaw !== '') changed.push(`top_p=${topPRaw}`);
      if (effort) changed.push(`effort=${effort}`);
      if (budgetRaw !== '') changed.push(`budget=${budgetRaw}`);
      if (presRaw !== '') changed.push(`presence=${presRaw}`);
      if (topKRaw !== '') changed.push(`top_k=${topKRaw}`);
      if (minPRaw !== '') changed.push(`min_p=${minPRaw}`);
      if (repRaw !== '') changed.push(`rep_penalty=${repRaw}`);
      if (enabledSel !== '') changed.push(`enabled=${enabledSel}`);
      if (hiddenSel !== '') changed.push(`hidden_from_models=${hiddenSel}`);
      if (!changed.length) { this.notify('Fill at least one field to batch update.', true); void this.render(); return; }
      if (!confirm(`Update ${count} selected alias(es) with: ${changed.join(', ')}?`)) return;
      const snap = structuredClone(this.cachedSnap);
      for (const a of snap.aliases || []) {
        if (!this.selectedAliases.has(a.id)) continue;
        if (modelID) a.model_id = modelID;
        if (maxOutRaw !== '') a.max_output_tokens = Number(maxOutRaw) || 0;
        if (enabledSel !== '') a.enabled = enabledSel === 'true';
        if (hiddenSel !== '') a.hidden_from_models = hiddenSel === 'true';
        a.defaults = a.defaults || {};
        if (tempRaw !== '') a.defaults.temperature = Number(tempRaw);
        if (topPRaw !== '') a.defaults.top_p = Number(topPRaw);
        if (effort) a.defaults.reasoning_effort = effort;
        if (budgetRaw !== '') a.defaults.reasoning_budget_tokens = Number(budgetRaw) || 0;
        if (presRaw !== '') a.defaults.presence_penalty = Number(presRaw);
        if (topKRaw !== '') a.defaults.top_k = Number(topKRaw);
        if (minPRaw !== '') a.defaults.min_p = Number(minPRaw);
        if (repRaw !== '') a.defaults.repetition_penalty = Number(repRaw);
      }
      try {
        await this.saveSnapshot(snap, `Batch update ${count} aliases`);
        this.selectedAliases.clear();
        this.notify(`Updated ${count} alias(es).`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
    this.root.querySelectorAll('button[data-del-alias]').forEach((b) => b.addEventListener('click', async () => {
      const id = (b as HTMLElement).dataset.delAlias!;
      if (!confirm(`Delete alias "${id}"?`)) return;
      const snap = structuredClone(this.cachedSnap);
      snap.aliases = (snap.aliases || []).filter((x: any) => x.id !== id);
      try {
        await this.saveSnapshot(snap, `Delete alias ${id}`);
        this.notify(`Deleted alias ${id}.`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    }));
    this.root.querySelector('#alias-form')?.addEventListener('input', () => {
      const ta = this.root.querySelector('#a-live-json') as HTMLTextAreaElement | null;
      if (!ta) return;
      const d: Record<string, any> = {
        temperature: Number((this.root.querySelector('#a-temp') as HTMLInputElement).value),
        top_p: Number((this.root.querySelector('#a-topp') as HTMLInputElement).value),
        reasoning_effort: (this.root.querySelector('#a-effort') as HTMLSelectElement).value,
        reasoning_budget_tokens: Number((this.root.querySelector('#a-budget') as HTMLInputElement).value) || 0,
        presence_penalty: Number((this.root.querySelector('#a-pres') as HTMLInputElement).value),
      };
      const tk = (this.root.querySelector('#a-topk') as HTMLInputElement).value.trim();
      const mp = (this.root.querySelector('#a-minp') as HTMLInputElement).value.trim();
      const rp = (this.root.querySelector('#a-rep') as HTMLInputElement).value.trim();
      if (tk !== '') d.top_k = Number(tk);
      if (mp !== '') d.min_p = Number(mp);
      if (rp !== '') d.repetition_penalty = Number(rp);
      let extra: Record<string, any> = {};
      const addRaw = (this.root.querySelector('#a-add-params') as HTMLTextAreaElement).value.trim();
      if (addRaw) { try { const p = JSON.parse(addRaw); if (p && typeof p === 'object' && !Array.isArray(p)) extra = p; } catch {} }
      const modSel = this.root.querySelector('#a-model') as HTMLSelectElement;
      const modLbl = modSel?.options[modSel.selectedIndex]?.text || '';
      ta.value = JSON.stringify({ model: modLbl, max_tokens: Number((this.root.querySelector('#a-maxout') as HTMLInputElement).value) || 0, ...d, ...extra }, null, 2);
    });
    this.root.querySelector('#alias-form')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const snap = structuredClone(this.cachedSnap);
      const prevDefaults = this.editingAlias.defaults || {};
      const effort = (this.root.querySelector('#a-effort') as HTMLSelectElement).value;
      const budget = Number((this.root.querySelector('#a-budget') as HTMLInputElement).value) || 0;
      const addRaw = (this.root.querySelector('#a-add-params') as HTMLTextAreaElement).value.trim();
      const addMode = (this.root.querySelector('#a-add-mode') as HTMLSelectElement).value;
      let additionalParams: any = undefined;
      if (addRaw !== '') {
        try {
          const parsed = JSON.parse(addRaw);
          if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
            this.notify('Additional parameters must be a JSON object (e.g. {"experimental_speed_projection": true}).', true);
            void this.render();
            return;
          }
          additionalParams = parsed;
        } catch (parseErr: any) {
          this.notify(`Invalid Additional parameters JSON: ${parseErr.message}`, true);
          void this.render();
          return;
        }
      }
      const nextDefaults: Record<string, any> = {
        ...prevDefaults,
        temperature: Number((this.root.querySelector('#a-temp') as HTMLInputElement).value),
        top_p: Number((this.root.querySelector('#a-topp') as HTMLInputElement).value),
        reasoning_effort: effort,
        reasoning_budget_tokens: budget,
        presence_penalty: Number((this.root.querySelector('#a-pres') as HTMLInputElement).value),
      };
      const tk = (this.root.querySelector('#a-topk') as HTMLInputElement).value.trim();
      const mp = (this.root.querySelector('#a-minp') as HTMLInputElement).value.trim();
      const rp = (this.root.querySelector('#a-rep') as HTMLInputElement).value.trim();
      if (tk !== '') nextDefaults.top_k = Number(tk); else delete nextDefaults.top_k;
      if (mp !== '') nextDefaults.min_p = Number(mp); else delete nextDefaults.min_p;
      if (rp !== '') nextDefaults.repetition_penalty = Number(rp); else delete nextDefaults.repetition_penalty;
      const item: any = {
        id: this.editingAlias.id || ('a-' + Math.random().toString(36).slice(2, 8)),
        name: (this.root.querySelector('#a-name') as HTMLInputElement).value.trim(),
        model_id: (this.root.querySelector('#a-model') as HTMLSelectElement).value,
        max_output_tokens: Number((this.root.querySelector('#a-maxout') as HTMLInputElement).value) || 0,
        enabled: (this.root.querySelector('#a-enabled') as HTMLInputElement).checked,
        hidden_from_models: (this.root.querySelector('#a-hidden-models') as HTMLInputElement).checked,
        additional_params_mode: addMode,
        defaults: nextDefaults,
      };
      if (additionalParams !== undefined) {
        item.additional_params = additionalParams;
      } else {
        delete item.additional_params;
      }
      snap.aliases = snap.aliases || [];
      const idx = snap.aliases.findIndex((x: any) => x.id === item.id);
      if (idx >= 0) {
        const merged = { ...snap.aliases[idx], ...item };
        if (additionalParams === undefined) {
          delete merged.additional_params;
        }
        snap.aliases[idx] = merged;
      } else {
        snap.aliases.push(item);
      }
      try {
        await this.saveSnapshot(snap, `Save alias ${item.name}`);
        this.editingAlias = null;
        this.notify(`Saved alias ${item.name}.`);
      } catch (err: any) { this.notify(err.message, true); }
      void this.render();
    });
  }
}

function prettyJSON(raw: string): string {
  if (!raw) return '{}';
  try { return JSON.stringify(JSON.parse(raw), null, 2); } catch { return raw; }
}

function fmtUptime(sec: number): string {
  if (!sec || sec <= 0) return '—';
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}

function csvList(s: string): string[] {
  return s.split(',').map((x) => x.trim()).filter(Boolean);
}

function esc(s: unknown): string {
  return String(s ?? '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

function renderMarkdown(raw: string): string {
  const codeBlocks: string[] = [];
  let text = String(raw ?? '').replace(/\r\n/g, '\n');
  // Extract fenced code blocks before escaping so their inner text is escaped once.
  text = text.replace(/```[^\n]*\n([\s\S]*?)```/g, (_m, code) => {
    const idx = codeBlocks.push(`<pre><code>${esc(code.replace(/\n$/, ''))}</code></pre>`) - 1;
    return `\u0000CB${idx}\u0000`;
  });
  const inlineFmt = (line: string): string => {
    let s = esc(line);
    s = s.replace(/`([^`]+)`/g, (_m, c) => `<code>${c}</code>`);
    s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
    s = s.replace(/\*([^*\n]+)\*/g, '<em>$1</em>');
    return s;
  };
  const lines = text.split('\n');
  const out: string[] = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    const trim = line.trim();
    if (!trim) { i++; continue; }
    const cbMatch = trim.match(/^\u0000CB(\d+)\u0000$/);
    if (cbMatch) { out.push(codeBlocks[Number(cbMatch[1])]); i++; continue; }
    if (/^---+$/.test(trim)) { out.push('<hr>'); i++; continue; }
    const hMatch = trim.match(/^(#{1,3})\s+(.+)$/);
    if (hMatch) {
      const lvl = hMatch[1].length;
      out.push(`<h${lvl}>${inlineFmt(hMatch[2])}</h${lvl}>`);
      i++; continue;
    }
    // Markdown table
    if (trim.startsWith('|') && i + 1 < lines.length && /^\|[\s:|-]+\|/.test(lines[i + 1].trim())) {
      const parseRow = (r: string) => r.trim().replace(/^\|/, '').replace(/\|$/, '').split('|').map((c) => c.trim());
      const headers = parseRow(trim);
      i += 2;
      const bodyRows: string[][] = [];
      while (i < lines.length && lines[i].trim().startsWith('|')) {
        bodyRows.push(parseRow(lines[i]));
        i++;
      }
      out.push(`<table><thead><tr>${headers.map((h) => `<th>${inlineFmt(h)}</th>`).join('')}</tr></thead><tbody>${bodyRows.map((r) => `<tr>${r.map((c) => `<td>${inlineFmt(c)}</td>`).join('')}</tr>`).join('')}</tbody></table>`);
      continue;
    }
    // Unordered list
    if (/^[-*]\s+/.test(trim)) {
      const items: string[] = [];
      while (i < lines.length && /^[-*]\s+/.test(lines[i].trim())) {
        items.push(`<li>${inlineFmt(lines[i].trim().replace(/^[-*]\s+/, ''))}</li>`);
        i++;
      }
      out.push(`<ul>${items.join('')}</ul>`);
      continue;
    }
    // Ordered list
    if (/^\d+\.\s+/.test(trim)) {
      const items: string[] = [];
      while (i < lines.length && /^\d+\.\s+/.test(lines[i].trim())) {
        items.push(`<li>${inlineFmt(lines[i].trim().replace(/^\d+\.\s+/, ''))}</li>`);
        i++;
      }
      out.push(`<ol>${items.join('')}</ol>`);
      continue;
    }
    // Paragraph (join contiguous non-blank plain lines)
    const pLines: string[] = [];
    while (i < lines.length) {
      const t = lines[i].trim();
      if (!t || /^\u0000CB\d+\u0000$/.test(t) || /^#{1,3}\s+/.test(t) || /^---+$/.test(t) || /^[-*]\s+/.test(t) || /^\d+\.\s+/.test(t) || t.startsWith('|')) break;
      pLines.push(inlineFmt(lines[i]));
      i++;
    }
    out.push(`<p>${pLines.join('<br>')}</p>`);
  }
  return out.join('');
}

function renderFlowChart(opts: {
  app: string;
  requested: string;
  rules: string[];
  routedTo: string;
  endpoint: string;
  upstreamModel: string;
  isError: boolean;
  evaluations: any[];
  retryCount: number;
  staticCls: string;
  marginStyle: string;
  allRules?: any[];
}): string {
  const stCls = opts.staticCls || '';
  const evals = Array.isArray(opts.evaluations) ? opts.evaluations : [];
  const chosenBase = String(opts.routedTo || '').split(' (')[0];
  const chosenIdx = evals.findIndex((e: any) => e && e.alias_name === chosenBase);
  // Only show a red X branch when a candidate BEFORE the chosen one was rejected/failed (or on retry/rule override).
  const rejected = evals.filter((e: any, idx: number) => e && e.eligible === false && e.alias_name && e.alias_name !== chosenBase && (chosenIdx < 0 || idx < chosenIdx));
  const hasRuleOverride = opts.rules.length > 0 && evals.some((e: any) => String(e?.reason || '').startsWith('rule'));
  const hasBranch = rejected.length > 0 || opts.retryCount > 0 || hasRuleOverride;

  const resolveRuleName = (entry: string): string => {
    const idPart = String(entry || '').split(':')[0];
    if (Array.isArray(opts.allRules)) {
      const found = opts.allRules.find((x: any) => x && x.id === idPart);
      if (found && found.name) return String(found.name);
    }
    return idPart || entry;
  };
  const ruleNames = opts.rules.map(resolveRuleName).filter(Boolean);
  const rulesLabel = ruleNames.length ? ruleNames.join(', ') : 'Default tier';

  const step1 = `<div class="sim-step${stCls}">1. App<br><strong>${esc(opts.app)}</strong></div>`;
  const step2 = `<div class="sim-step${stCls}">2. Request<br><strong>${esc(opts.requested)}</strong></div>`;
  const step3 = `<div class="sim-step accent${stCls}">3. Rules<br><strong>${esc(rulesLabel)}</strong></div>`;
  const step4 = `<div class="sim-step ${opts.isError ? 'err' : 'ok'}${stCls}">4. Routed To<br><strong>${esc(opts.routedTo)}</strong></div>`;
  const step5 = `<div class="sim-step${stCls}">5. Upstream<br><strong>${esc(opts.endpoint)}</strong></div>`;
  const step6 = `<div class="sim-step accent${stCls}">6. Model<br><strong>${esc(opts.upstreamModel)}</strong></div>`;

  if (!hasBranch) {
    return `<div class="sim-stage" style="${opts.marginStyle}">
      <div class="sim-flow-row">
        ${step1}<span class="rule-arrow"></span>
        ${step2}<span class="rule-arrow"></span>
        ${step3}<span class="rule-arrow"></span>
        ${step4}<span class="rule-arrow"></span>
        ${step5}<span class="rule-arrow"></span>
        ${step6}
      </div>
    </div>`;
  }

  let blockedText = 'primary skipped';
  if (rejected.length > 0) {
    const r0 = rejected[0];
    const reason = String(r0.reason || 'unavailable').replace(/_/g, ' ');
    blockedText = `${r0.alias_name} (${reason})`;
  } else if (opts.retryCount > 0) {
    blockedText = `failover after ${opts.retryCount} retry`;
  } else if (hasRuleOverride) {
    blockedText = ruleNames.length ? `rule override (${ruleNames.join(', ')})` : 'rule override';
  }

  return `<div class="sim-stage" style="${opts.marginStyle}">
    <div class="sim-flow-row">
      ${step1}<span class="rule-arrow"></span>
      ${step2}<span class="rule-arrow"></span>
      ${step3}<span class="rule-arrow"></span>
      <div class="sim-step blocked${stCls}"><span class="sim-x-badge">✕</span>${esc(blockedText)}</div>
    </div>
    <div class="sim-branch-row">
      <span class="sim-branch-elbow" aria-hidden="true"></span>
      ${step4}<span class="rule-arrow"></span>
      ${step5}<span class="rule-arrow"></span>
      ${step6}
    </div>
  </div>`;
}

function fmtTok(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return String(n);
}

function rangeMs(r: string): number {
  switch (r) {
    case '7d': return 7 * 86400_000;
    case '30d': return 30 * 86400_000;
    case '365d': return 365 * 86400_000;
    default: return 86400_000;
  }
}

function rangeDates(r: string): [string, string] {
  if (r === 'all') return ['', ''];
  const to = new Date();
  const from = new Date(to.getTime() - rangeMs(r));
  const fmt = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
  return [fmt(from), fmt(to)];
}

function shortDate(iso: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '—';
  return d.toLocaleDateString([], { month: '2-digit', day: '2-digit' });
}

function shortTime(iso: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  return d.toLocaleTimeString([], { hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit' });
}
