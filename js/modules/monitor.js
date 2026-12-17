// Object-pane tabs "Monitor" and "Tasks & Events" for a subnet.
// Rendering lives here (not in subnets.js) so the pane markup, its filters and
// the pagination state stay in one place; subnets.js only owns the tab strip.
import { escapeHTML } from './utils.js';
import { showToast } from './ui.js';

// Range of the utilisation chart, kept across re-renders of the object pane.
let monitorHours = 24;

// Tasks & Events paging/filter state. Reset only when another subnet opens,
// otherwise a live SSE refresh would throw the user back to the first page.
let eventsState = { subnetId: null, offset: 0, limit: 25, severity: 'all' };

export function trackEventsSubnet(subnetId) {
    if (String(eventsState.subnetId) !== String(subnetId)) {
        eventsState = { subnetId, offset: 0, limit: eventsState.limit, severity: 'all' };
    }
}

const RANGE_LABELS = { 6: '6 hours', 24: '24 hours', 168: '7 days', 720: '30 days' };

// Local "YYYY-MM-DD HH:MM:SS" stamp, matching the format the backend stores.
function nowStamp() {
    const d = new Date();
    const pad = n => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

// ts arrives as "YYYY-MM-DD HH:MM:SS" (localtime, same format as netutil.Now()).
function fmtTs(ts, hours) {
    if (!ts) return '-';
    const parts = String(ts).split(' ');
    if (parts.length < 2) return ts;
    return hours > 48 ? `${parts[0].slice(5)} ${parts[1].slice(0, 5)}` : parts[1].slice(0, 5);
}

function utilisation(row) {
    const total = Number(row.total) || 0;
    if (total <= 0) return 0;
    const used = (Number(row.active) || 0) + (Number(row.reserved) || 0) + (Number(row.offline) || 0);
    return Math.min(100, (used / total) * 100);
}

// Area chart in a fixed 600x160 box; plot area x 42..584, y 14..132.
function buildChart(points, hours) {
    const x0 = 42, x1 = 584, y0 = 14, y1 = 132;
    const step = points.length > 1 ? (x1 - x0) / (points.length - 1) : 0;
    const px = i => x0 + step * i;
    const py = pct => y1 - (pct / 100) * (y1 - y0);

    const line = points.map((p, i) => `${i === 0 ? 'M' : 'L'} ${px(i).toFixed(1)} ${py(p.util).toFixed(1)}`).join(' ');
    const area = `${line} L ${px(points.length - 1).toFixed(1)} ${y1} L ${x0} ${y1} Z`;
    const dots = points.map((p, i) =>
        `<circle cx="${px(i).toFixed(1)}" cy="${py(p.util).toFixed(1)}" r="2.5" fill="var(--color-primary)"><title>${escapeHTML(p.ts)} — ${p.util.toFixed(1)}% used</title></circle>`).join('');

    return `
        <svg viewBox="0 0 600 160" style="width:100%;height:auto;display:block;">
            <defs>
                <linearGradient id="monGrad" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stop-color="var(--color-primary)" stop-opacity="0.28"/>
                    <stop offset="100%" stop-color="var(--color-primary)" stop-opacity="0"/>
                </linearGradient>
            </defs>
            ${[0, 50, 100].map(pct => `<line x1="${x0}" y1="${py(pct)}" x2="${x1}" y2="${py(pct)}" stroke="var(--border-color)" stroke-width="1" ${pct === 0 ? '' : 'stroke-dasharray="2,2"'}/>`).join('')}
            ${[0, 50, 100].map(pct => `<text x="${x0 - 6}" y="${py(pct) + 3}" fill="var(--text-muted)" font-size="9" text-anchor="end">${pct}%</text>`).join('')}
            <path d="${area}" fill="url(#monGrad)"/>
            <path d="${line}" fill="none" stroke="var(--color-primary)" stroke-width="2"/>
            ${dots}
            <text x="${x0}" y="150" fill="var(--text-muted)" font-size="9" text-anchor="start">${escapeHTML(fmtTs(points[0].ts, hours))}</text>
            <text x="${x1}" y="150" fill="var(--text-muted)" font-size="9" text-anchor="end">${escapeHTML(fmtTs(points[points.length - 1].ts, hours))}</text>
        </svg>`;
}

function healthBar(cur) {
    const total = Number(cur.total) || 0;
    const seg = (n, cls, label) => {
        const v = Number(n) || 0;
        if (!total || v <= 0) return '';
        return `<span class="${cls}" style="width:${((v / total) * 100).toFixed(2)}%" title="${label}: ${v}"></span>`;
    };
    const legend = (cls, label, v) =>
        `<span><i style="background:var(${cls});"></i>${label}: <b>${Number(v) || 0}</b></span>`;
    return `
        <div class="vc-hbar">
            ${seg(cur.active, 'h-active', 'Active')}
            ${seg(cur.reserved, 'h-reserved', 'Reserved')}
            ${seg(cur.offline, 'h-offline', 'Offline')}
            ${seg(cur.free, 'h-free', 'Free')}
        </div>
        <div class="vc-legend">
            ${legend('--color-active', 'Active', cur.active)}
            ${legend('--color-reserved', 'Reserved', cur.reserved)}
            ${legend('--color-offline', 'Offline', cur.offline)}
            ${legend('--color-free', 'Free', cur.free)}
        </div>`;
}

export async function loadMonitorPane(subnetId) {
    const box = document.getElementById('subnet-monitor-pane');
    if (!box) return;
    box.innerHTML = '<div class="vc-empty"><i class="fa fa-spinner fa-spin"></i> Loading utilisation…</div>';

    let data;
    try {
        const res = await fetch(`api.php?action=get_subnet_history&subnet_id=${subnetId}&hours=${monitorHours}`);
        data = await res.json();
    } catch (err) {
        box.innerHTML = '<div class="vc-empty">Could not load utilisation history.</div>';
        return;
    }
    if (data.status !== 'success') {
        showToast(data.message, 'error');
        box.innerHTML = `<div class="vc-empty">${escapeHTML(data.message || 'Could not load utilisation history.')}</div>`;
        return;
    }

    const history = Array.isArray(data.history) ? data.history : [];
    const cur = data.current || {};
    // Stored samples plus a live "now" point, so the chart never ends stale.
    const points = history.map(row => ({ ts: row.ts, util: utilisation(row) }));
    points.push({ ts: nowStamp(), util: utilisation(cur) });

    const used = (Number(cur.active) || 0) + (Number(cur.reserved) || 0) + (Number(cur.offline) || 0);
    const total = Number(cur.total) || 0;
    const pct = total ? Math.min(100, Math.round((used / total) * 100)) : 0;
    const first = points.length > 1 ? points[0].util : pct;
    const delta = pct - first;
    const deltaHtml = points.length > 1
        ? `<span class="vc-pill ${delta > 0 ? 'res' : delta < 0 ? 'info' : ''}">${delta > 0 ? '+' : ''}${delta.toFixed(1)}% over range</span>`
        : '';

    const rangeBtns = Object.keys(RANGE_LABELS).map(h =>
        `<button class="btn btn-secondary${Number(h) === monitorHours ? ' on' : ''}" data-hours="${h}">${RANGE_LABELS[h].split(' ')[0]}${RANGE_LABELS[h].includes('hour') ? 'h' : 'd'}</button>`).join('');

    box.innerHTML = `
        <div class="dashboard-row">
            <div class="panel">
                <div class="panel-header">
                    <h3 class="panel-title">Utilisation — last ${RANGE_LABELS[monitorHours]}</h3>
                    <div class="vc-range">${rangeBtns}</div>
                </div>
                <div style="padding:6px 0 0 0;">
                    ${points.length > 1 ? buildChart(points, monitorHours)
                        : '<div class="vc-empty"><i class="fa fa-chart-area"></i> Not enough history yet.<br>Samples are recorded whenever a scan changes this subnet.</div>'}
                </div>
            </div>
            <div class="panel">
                <div class="panel-header"><h3 class="panel-title">Subnet Health</h3>${deltaHtml}</div>
                <div style="padding:6px 0 0 0;">
                    ${healthBar(cur)}
                    <div class="vc-kv">
                        <div><span>Capacity</span><b>${total} addresses</b></div>
                        <div><span>Used</span><b>${used} (${pct}%)</b></div>
                        <div><span>Samples in range</span><b>${history.length}</b></div>
                        <div><span>Last scan</span><b>${escapeHTML(data.last_scan || '-')}</b></div>
                    </div>
                </div>
            </div>
        </div>`;

    box.querySelectorAll('.vc-range .btn').forEach(btn => {
        btn.addEventListener('click', () => {
            monitorHours = Number(btn.dataset.hours);
            loadMonitorPane(subnetId);
        });
    });
}

const KIND_META = {
    task: { icon: 'fa-gears', label: 'Task' },
    alarm: { icon: 'fa-bell', label: 'Alarm' },
    audit: { icon: 'fa-user-shield', label: 'Audit' },
};

export async function loadEventsPane(subnetId) {
    const box = document.getElementById('subnet-events-pane');
    if (!box) return;
    trackEventsSubnet(subnetId);
    box.innerHTML = '<div class="vc-empty"><i class="fa fa-spinner fa-spin"></i> Loading events…</div>';

    const { offset, limit, severity } = eventsState;
    const sevParam = severity === 'all' ? '' : `&severity=${encodeURIComponent(severity)}`;
    let data;
    try {
        const res = await fetch(`api.php?action=get_events&subnet_id=${subnetId}&limit=${limit}&offset=${offset}${sevParam}`);
        data = await res.json();
    } catch (err) {
        box.innerHTML = '<div class="vc-empty">Could not load events.</div>';
        return;
    }
    if (data.status !== 'success') {
        showToast(data.message, 'error');
        box.innerHTML = `<div class="vc-empty">${escapeHTML(data.message || 'Could not load events.')}</div>`;
        return;
    }

    const rows = Array.isArray(data.events) ? data.events : [];
    const total = Number(data.total) || 0;
    const from = total === 0 ? 0 : offset + 1;
    const to = Math.min(total, offset + rows.length);

    const body = rows.length === 0
        ? '<tr><td colspan="4"><div class="vc-empty">No events recorded for this subnet yet.</div></td></tr>'
        : rows.map(ev => {
            const meta = KIND_META[ev.kind] || { icon: 'fa-circle', label: ev.kind || '-' };
            return `<tr>
                <td style="white-space:nowrap;font-size:0.85rem;color:var(--text-secondary);">${escapeHTML(ev.ts || '-')}</td>
                <td style="white-space:nowrap;"><i class="fa ${meta.icon}" style="color:var(--color-primary);margin-right:6px;"></i>${escapeHTML(meta.label)}</td>
                <td><span class="vc-sev ${escapeHTML(ev.severity || 'info')}">${escapeHTML(ev.severity || 'info')}</span></td>
                <td>${escapeHTML(ev.message || ev.action || '-')}</td>
            </tr>`;
        }).join('');

    box.innerHTML = `
        <div class="ct-table-card">
            <div style="display:flex;align-items:center;gap:8px;padding:8px 12px;border-bottom:1px solid var(--border-color);background:var(--bg-panel-head);">
                <span style="font-size:0.7rem;text-transform:uppercase;letter-spacing:0.05em;color:var(--text-secondary);font-weight:700;">Tasks &amp; Events</span>
                <span style="font-size:0.8rem;color:var(--text-muted);">${total} record</span>
                <span style="margin-left:auto;"></span>
                <select class="form-input" id="events-severity" style="width:auto;padding:4px 8px;font-size:0.8rem;">
                    <option value="all"${severity === 'all' ? ' selected' : ''}>All severities</option>
                    <option value="info"${severity === 'info' ? ' selected' : ''}>Info</option>
                    <option value="warn"${severity === 'warn' ? ' selected' : ''}>Warning</option>
                    <option value="error"${severity === 'error' ? ' selected' : ''}>Error</option>
                </select>
                <button class="btn btn-secondary" id="events-refresh" title="Refresh" style="padding:5px 12px;"><i class="fa fa-rotate"></i></button>
            </div>
            <div class="table-container">
                <table class="custom-table">
                    <thead><tr><th>Time</th><th>Type</th><th>Severity</th><th>Detail</th></tr></thead>
                    <tbody>${body}</tbody>
                </table>
            </div>
            <div class="vc-pager">
                <button class="btn btn-secondary" id="events-prev"${offset <= 0 ? ' disabled' : ''}><i class="fa fa-chevron-left"></i></button>
                <button class="btn btn-secondary" id="events-next"${to >= total ? ' disabled' : ''}><i class="fa fa-chevron-right"></i></button>
                <span class="vc-pager-count">${from}–${to} of ${total}</span>
            </div>
        </div>`;

    const reload = () => loadEventsPane(subnetId);
    box.querySelector('#events-refresh').addEventListener('click', reload);
    box.querySelector('#events-severity').addEventListener('change', (e) => {
        eventsState.severity = e.target.value;
        eventsState.offset = 0;
        reload();
    });
    box.querySelector('#events-prev').addEventListener('click', () => {
        eventsState.offset = Math.max(0, eventsState.offset - eventsState.limit);
        reload();
    });
    box.querySelector('#events-next').addEventListener('click', () => {
        eventsState.offset += eventsState.limit;
        reload();
    });
}
