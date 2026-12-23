// The "Tasks & Events" tab of a subnet. subnets.js only owns the tab strip.
import { escapeHTML } from './utils.js';
import { showToast } from './ui.js';

// Tasks & Events paging/filter state. Reset only when another subnet opens,
// otherwise a live SSE refresh would throw the user back to the first page.
let eventsState = { subnetId: null, offset: 0, limit: 25, severity: 'all' };

export function trackEventsSubnet(subnetId) {
    if (String(eventsState.subnetId) !== String(subnetId)) {
        eventsState = { subnetId, offset: 0, limit: eventsState.limit, severity: 'all' };
    }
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
        <div class="vc-table-card">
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
