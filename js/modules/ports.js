// The ports of one switch, live: state, speed, traffic, load and errors.
import { state, dom } from './state.js';
import { escapeHTML } from './utils.js';
import { showToast } from './ui.js';
import { loadView } from './navigation.js';

let filter = 'all';
let shownDevice = null;

const FILTERS = {
    all: { label: 'All ports', keep: () => true },
    up: { label: 'Up', keep: p => p.state === 'up' },
    cabled: { label: 'With a cable in ROOF', keep: p => p.remote },
    problem: { label: 'Problems', keep: p => p.problem }
};

export async function renderPorts(deviceId) {
    if (deviceId !== shownDevice) filter = 'all';
    shownDevice = deviceId;
    dom.contentArea.innerHTML = `
        <div class="vc-crumb"><a data-crumb-root>Overview</a> / <a id="ports-back">Monitoring</a> / <b id="ports-crumb"></b></div>
        <div class="animate-fade-in">
            <div class="content-header">
                <div>
                    <h2 class="content-title" id="ports-title"></h2>
                    <p class="content-subtitle" id="ports-summary"></p>
                </div>
                <div class="map-tools">
                    <select id="ports-filter" class="form-input" aria-label="Show">${Object.entries(FILTERS).map(([key, f]) => `<option value="${key}">${f.label}</option>`).join('')}</select>
                    ${state.userRole === 'admin' ? '<button class="btn btn-secondary" id="ports-check"><i class="fa fa-rotate"></i> Check now</button>' : ''}
                </div>
            </div>
            <div id="ports-note"></div>
            <div class="vc-table-card vc-monitors">
                <div class="table-container">
                    <table class="custom-table" id="ports-table">
                        <thead><tr><th>Port</th><th>Status</th><th>Speed</th><th>In</th><th>Out</th><th>Load</th><th>Errors</th><th>Connected to</th><th>Alarm</th></tr></thead>
                        <tbody></tbody>
                    </table>
                </div>
            </div>
        </div>`;
    document.getElementById('ports-back').addEventListener('click', () => loadView('monitors'));
    const select = document.getElementById('ports-filter');
    select.value = filter;
    select.addEventListener('change', () => { filter = select.value; fill(); });
    document.getElementById('ports-check')?.addEventListener('click', async (e) => {
        const button = e.currentTarget;
        button.disabled = true;
        await post('check_ports', { device_id: deviceId });
        button.disabled = false;
        refreshPorts();
    });
    await fill();
}

export async function refreshPorts() {
    if (state.currentView !== 'ports' || !document.getElementById('ports-table')) return;
    try { await fill(); } catch (err) { /* the next event tries again */ }
}

async function fill() {
    const asked = shownDevice;
    const data = await (await fetch(`api.php?action=get_ports&device_id=${encodeURIComponent(asked)}`)).json();
    if (data.status !== 'success') throw new Error(data.message);
    if (asked !== shownDevice || !document.getElementById('ports-table')) return; // another page by now
    const { device, ports } = data;
    const count = s => ports.filter(p => p.state === s).length;
    const problems = ports.filter(p => p.problem).length;

    document.getElementById('ports-crumb').textContent = device.name;
    document.getElementById('ports-title').textContent = device.name;
    document.getElementById('ports-summary').innerHTML = `${escapeHTML(device.ip || 'no IP address')} &middot; ${ports.length} ports, ${count('up')} up${problems ? `, <b class="map-down">${problems} with a problem</b>` : ''}${device.snmp_checked ? ` &middot; checked ${escapeHTML(device.snmp_checked)}` : ''}`;
    document.getElementById('ports-note').innerHTML = device.snmp_error
        ? `<p class="vc-note"><i class="fa fa-triangle-exclamation"></i> ${escapeHTML(device.snmp_error)}${ports.length ? ' The list shows the last known state.' : ''}</p>` : '';

    const shown = ports.filter(FILTERS[filter].keep);
    const tbody = document.querySelector('#ports-table tbody');
    tbody.innerHTML = shown.map(portRow).join('') || `<tr><td colspan="9" class="vc-empty-td">${ports.length ? 'No port matches.' : Number(device.ports_watch) ? 'The ports have not been read yet.' : 'Port monitoring is off. Tick "Monitor ports" in the form of the device.'}</td></tr>`;
    tbody.querySelectorAll('[data-alert]').forEach(box => box.addEventListener('change', async () => {
        await post('set_port_alert', { id: box.dataset.alert, on: box.checked });
        refreshPorts();
    }));
}

function portRow(p) {
    const load = Number(p.load), up = p.state === 'up', known = up && p.in_bps !== null;
    const alerting = Number(p.alerting) === 1;
    const [tone, word] = {
        up: ['active', 'up'], disabled: ['free', 'disabled'], missing: ['offline', 'missing'],
        down: alerting ? ['offline', 'down'] : ['free', 'not connected']
    }[p.state];
    return `
        <tr>
            <td><b>${escapeHTML(p.name)}</b>${p.alias && p.alias !== p.name ? `<div class="vc-sub">${escapeHTML(p.alias)}</div>` : ''}</td>
            <td><span class="badge badge-${tone}" title="since ${escapeHTML(p.changed_at)}">${word}</span></td>
            <td>${up && Number(p.speed) ? speedText(Number(p.speed) * 1e6) : '-'}</td>
            <td>${known ? speedText(Number(p.in_bps)) : '-'}</td>
            <td>${known && p.out_bps !== null ? speedText(Number(p.out_bps)) : '-'}</td>
            <td>${known && Number(p.speed) ? `<span class="port-load ${load >= 90 ? 'full' : load >= 70 ? 'high' : ''}"><i style="width:${Math.min(100, load)}%"></i></span>${load}%` : '-'}</td>
            <td title="New errors in the last minute">${p.errors === null || !up ? '-' : Number(p.errors) ? `<b class="vc-bad">${escapeHTML(p.errors)}</b>` : '0'}</td>
            <td>${escapeHTML(p.remote) || '-'}</td>
            <td><input type="checkbox" data-alert="${p.id}" aria-label="Alarm for ${escapeHTML(p.name)}" title="Warn when this port goes down or is nearly full" ${alerting ? 'checked' : ''} ${state.userRole === 'admin' ? '' : 'disabled'}></td>
        </tr>`;
}

export function speedText(bps) {
    for (const [size, unit] of [[1e9, 'Gbps'], [1e6, 'Mbps'], [1e3, 'Kbps']]) {
        if (bps >= size) return `${Number((bps / size).toFixed(bps / size < 10 ? 1 : 0))} ${unit}`;
    }
    return `${Math.round(bps)} bps`;
}

async function post(action, payload) {
    let res;
    try {
        res = await (await fetch(`api.php?action=${action}`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(payload)
        })).json();
    } catch (err) {
        res = { status: 'error', message: 'Operation failed' };
    }
    showToast(res.message, res.status === 'success' ? 'success' : 'error');
}
