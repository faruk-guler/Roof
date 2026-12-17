// Administration > Audit Log — one vCenter "Recent Tasks" style stream over the
// events_log table (kind = task | audit | alarm). Paging is server-side because
// the log can hold thousands of rows; filters map 1:1 onto queryEvents().
import { state, dom } from './state.js';
import { escapeHTML } from './utils.js';
import { showToast } from './ui.js';
import { loadView } from './navigation.js';
import { pagerHtml, wirePager, downloadCsv, PAGE_SIZE } from './tableui.js';

const KIND_TABS = [
    { key: 'all', label: 'All', icon: 'fa-layer-group' },
    { key: 'task', label: 'Tasks', icon: 'fa-tasks' },
    { key: 'audit', label: 'Audit', icon: 'fa-user-pen' },
    { key: 'alarm', label: 'Alarms', icon: 'fa-triangle-exclamation' }
];

const KIND_LABEL = { task: 'Task', audit: 'Audit', alarm: 'Alarm' };

let activityKind = 'all';
let activityOffset = 0;
let activitySeverity = 'all';
let activityUser = '';
let lastEvents = [];
let lastTotal = 0;

export async function renderActivity() {
    dom.contentArea.innerHTML = `
        <div class="animate-fade-in">
            <div class="vc-crumb"><a data-crumb-root>Inventory</a> / Monitoring / <b>Audit Log</b></div>

            <div class="vc-objhead">
                <div>
                    <h2>Tasks &amp; Events</h2>
                    <div class="vc-sub">Every scan, configuration change and alarm recorded by ROOF. Read-Only accounts can browse but not clear history.</div>
                </div>
                <span class="vc-pill info" id="activity-pill-total">Entries: &ndash;</span>
            </div>

            <div class="vc-tabs" id="activity-tabs">
                ${KIND_TABS.map(t => `
                    <button class="vc-tab${t.key === activityKind ? ' on' : ''}" data-kind="${t.key}">
                        <i class="fa ${t.icon}"></i> ${t.label}
                    </button>`).join('')}
            </div>

            <div class="ct-table-card" style="margin-top:14px;">
                <div class="vc-toolbar">
                    <span class="vc-toolbar-label">Events</span>
                    <span class="vc-toolbar-sel" id="activity-count">&ndash;</span>
                    <select class="form-input vc-sel" id="activity-severity" title="Severity filter">
                        <option value="all">All severities</option>
                        <option value="info">Info</option>
                        <option value="warn">Warning</option>
                        <option value="error">Error</option>
                    </select>
                    <input type="text" class="form-input vc-sel" id="activity-user" placeholder="Filter by user" title="Exact username">
                    <button class="btn btn-secondary" id="btn-activity-refresh"><i class="fa fa-rotate"></i> Refresh</button>
                    <button class="btn btn-secondary" id="btn-activity-export" title="Export this page as CSV"><i class="fa fa-file-csv"></i> Export</button>
                    ${state.userRole === 'admin' ? '<button class="btn btn-danger" id="btn-activity-clear" title="Delete stored history"><i class="fa-regular fa-trash-can"></i> Clear</button>' : ''}
                </div>
                <table class="custom-table">
                    <thead>
                        <tr>
                            <th style="width:150px;">Time</th>
                            <th style="width:80px;">Kind</th>
                            <th style="width:150px;">Action</th>
                            <th style="width:90px;">Severity</th>
                            <th style="width:120px;">User</th>
                            <th style="width:110px;">Object</th>
                            <th>Message</th>
                        </tr>
                    </thead>
                    <tbody id="activity-tbody">
                        <tr><td colspan="7" style="text-align:center;padding:20px;"><i class="fa fa-spinner fa-spin"></i> Loading events...</td></tr>
                    </tbody>
                </table>
                <div id="activity-pager"></div>
            </div>
        </div>
    `;

    dom.contentArea.querySelector('.vc-crumb a[data-crumb-root]')?.addEventListener('click', () => {
        document.querySelectorAll('.sidebar .nav-link').forEach(l => l.classList.remove('active'));
        state.activeSubnetId = null;
        loadView('dashboard');
    });

    dom.contentArea.querySelectorAll('#activity-tabs .vc-tab').forEach(tab => {
        tab.addEventListener('click', () => {
            activityKind = tab.dataset.kind;
            activityOffset = 0;
            dom.contentArea.querySelectorAll('#activity-tabs .vc-tab').forEach(t => t.classList.toggle('on', t === tab));
            loadActivityTable();
        });
    });

    const sev = document.getElementById('activity-severity');
    if (sev) { sev.value = activitySeverity; sev.addEventListener('change', () => { activitySeverity = sev.value; activityOffset = 0; loadActivityTable(); }); }

    const userBox = document.getElementById('activity-user');
    if (userBox) {
        userBox.value = activityUser;
        let debounce = null;
        userBox.addEventListener('input', () => {
            clearTimeout(debounce);
            debounce = setTimeout(() => { activityUser = userBox.value.trim(); activityOffset = 0; loadActivityTable(); }, 400);
        });
    }

    document.getElementById('btn-activity-refresh')?.addEventListener('click', () => loadActivityTable());
    document.getElementById('btn-activity-export')?.addEventListener('click', () => {
        downloadCsv('roof_audit_log.csv',
            ['Time', 'Kind', 'Action', 'Severity', 'User', 'Subnet', 'Message'],
            lastEvents.map(e => [e.ts, KIND_LABEL[e.kind] || e.kind || '', e.action || '', e.severity || '', e.username || '', e.subnet_id || '', e.message || '']));
    });
    document.getElementById('btn-activity-clear')?.addEventListener('click', clearHistory);

    await loadActivityTable();
}

async function loadActivityTable() {
    const tbody = document.getElementById('activity-tbody');
    if (!tbody) return;

    const params = new URLSearchParams({
        kind: activityKind,
        severity: activitySeverity,
        limit: String(PAGE_SIZE),
        offset: String(activityOffset)
    });
    if (activityUser) params.set('username', activityUser);

    try {
        const res = await fetch(`api.php?action=get_events&${params.toString()}`);
        const d = await res.json();
        if (d.status !== 'success') { tbody.innerHTML = emptyRow(d.message || 'Could not load events'); return; }

        lastEvents = d.events || [];
        lastTotal = d.total || 0;

        const pill = document.getElementById('activity-pill-total');
        if (pill) pill.innerHTML = `Entries: ${lastTotal}`;
        const count = document.getElementById('activity-count');
        if (count) count.textContent = lastTotal === 0 ? 'No entries' : `${lastTotal} entr${lastTotal === 1 ? 'y' : 'ies'}`;

        if (!lastEvents.length) {
            tbody.innerHTML = emptyRow('No events match this filter');
        } else {
            tbody.innerHTML = lastEvents.map(rowHtml).join('');
            tbody.querySelectorAll('[data-subnet]').forEach(a => a.addEventListener('click', (e) => {
                e.preventDefault();
                document.querySelectorAll('.sidebar .nav-link').forEach(l => l.classList.remove('active'));
                loadView('subnet', { id: Number(a.dataset.subnet) });
            }));
        }

        const host = document.getElementById('activity-pager');
        if (host) {
            host.innerHTML = lastTotal > PAGE_SIZE ? pagerHtml(lastTotal, activityOffset, PAGE_SIZE) : '';
            wirePager(host, activityOffset, PAGE_SIZE, lastTotal, next => { activityOffset = next; loadActivityTable(); });
        }
    } catch (err) {
        tbody.innerHTML = emptyRow('Network error while loading events');
    }
}

function rowHtml(ev) {
    const sev = ev.severity === 'error' || ev.severity === 'warn' ? ` vc-sev ${ev.severity}` : ' vc-sev';
    const obj = ev.subnet_id
        ? `<a href="#" data-subnet="${escapeHTML(ev.subnet_id)}" class="vc-link">subnet #${escapeHTML(ev.subnet_id)}</a>`
        : '<span style="color:var(--text-muted);">&ndash;</span>';
    return `
        <tr>
            <td class="mono">${escapeHTML(ev.ts || '')}</td>
            <td><span class="vc-pill">${escapeHTML(KIND_LABEL[ev.kind] || ev.kind || '')}</span></td>
            <td class="mono">${escapeHTML(ev.action || '')}</td>
            <td><span class="${sev}">${escapeHTML(ev.severity || 'info')}</span></td>
            <td>${escapeHTML(ev.username || '')}</td>
            <td>${obj}</td>
            <td>${escapeHTML(ev.message || '')}</td>
        </tr>`;
}

function emptyRow(text) {
    return `<tr><td colspan="7"><div class="vc-empty"><i class="fa fa-inbox"></i> ${escapeHTML(text)}</div></td></tr>`;
}

async function clearHistory() {
    const scope = activityKind === 'all' ? 'all recorded history' : `all "${activityKind}" entries`;
    if (!confirm(`Delete ${scope}? This cannot be undone.`)) return;
    try {
        const res = await fetch('api.php?action=clear_events', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
            body: JSON.stringify({ kind: activityKind })
        });
        const d = await res.json();
        if (d.status === 'success') {
            showToast(d.message || 'History cleared', 'success');
            activityOffset = 0;
            loadActivityTable();
        } else {
            showToast(d.message || 'Could not clear history', 'error');
        }
    } catch (err) {
        showToast('Operation failed', 'error');
    }
}
