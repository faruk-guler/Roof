import { state } from './state.js';
import { escapeHTML } from './utils.js';

// vSphere-style bottom tray: a collapsible "Recent Tasks / Alarms" drawer
// pinned to the viewport bottom. It reads the same events_log rows that back
// the Audit Log view (kind=task / kind=alarm), so no backend change was needed.
let trayTab = 'task';
let trayOpen = false;

export function initTaskTray() {
    if (document.getElementById('vc-tray')) return;
    const wrap = document.createElement('div');
    wrap.id = 'vc-tray';
    wrap.className = 'vc-tray';
    wrap.innerHTML = `
        <div class="vc-tray-panel" id="vc-tray-panel" style="display:none;">
            <table class="custom-table">
                <thead><tr><th style="width:170px;">Time</th><th style="width:120px;">Severity</th><th>Message</th></tr></thead>
                <tbody id="vc-tray-body"></tbody>
            </table>
        </div>
        <div class="vc-tray-bar">
            <button class="vc-tray-tab on" data-ttab="task">Recent Tasks</button>
            <button class="vc-tray-tab" data-ttab="alarm">Alarms</button>
            <button class="vc-tray-toggle" id="vc-tray-toggle" title="Expand / collapse"><i class="fa fa-angles-up"></i></button>
        </div>
    `;
    document.body.appendChild(wrap);

    wrap.querySelectorAll('.vc-tray-tab').forEach(b => {
        b.addEventListener('click', () => {
            trayTab = b.dataset.ttab;
            wrap.querySelectorAll('.vc-tray-tab').forEach(x => x.classList.toggle('on', x === b));
            if (trayOpen) loadTray();
        });
    });
    document.getElementById('vc-tray-toggle').addEventListener('click', () => {
        trayOpen = !trayOpen;
        document.getElementById('vc-tray-panel').style.display = trayOpen ? '' : 'none';
        document.querySelector('#vc-tray-toggle i').className = trayOpen ? 'fa fa-angles-down' : 'fa fa-angles-up';
        if (trayOpen) loadTray();
    });

    // Keep an open tray fresh without a full view reload.
    setInterval(() => { if (trayOpen && state.isAuthed) loadTray(); }, 60000);
}

async function loadTray() {
    const body = document.getElementById('vc-tray-body');
    if (!body) return;
    try {
        const res = await fetch(`api.php?action=get_events&kind=${trayTab}&limit=30`);
        const data = await res.json();
        const rows = data.status === 'success' ? (data.events || []) : [];
        if (rows.length === 0) {
            body.innerHTML = '<tr><td colspan="3" class="vc-empty-td">No items to display</td></tr>';
            return;
        }
        body.innerHTML = rows.map(e => {
            const sev = e.severity || 'info';
            const pill = sev === 'error' ? 'off' : sev === 'warn' ? 'res' : 'info';
            return `<tr>
                <td style="white-space:nowrap;color:var(--text-secondary);font-size:0.8rem;">${escapeHTML(e.ts || '')}</td>
                <td><span class="vc-pill ${pill}">${escapeHTML(sev)}</span></td>
                <td style="font-size:0.85rem;">${escapeHTML(e.message || e.action || '')}</td>
            </tr>`;
        }).join('');
    } catch (err) {
        console.error('Tray refresh failed:', err);
    }
}
