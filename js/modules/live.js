// Live updates over Server-Sent Events (GET /api/events).
// Rack blocks flip to alarm state instantly; other views refresh silently.
import { state } from './state.js';
import { showToast } from './ui.js';
import { escapeHTML } from './utils.js';
import { loadView } from './navigation.js';
import { refreshTopology } from './topology.js';
import { refreshMap } from './map.js';
import { refreshPorts } from './ports.js';
import { refreshMonitors } from './monitors.js';
import { initNotifications, bumpNotifications } from './notifications.js';

let source = null;
let viewRefreshTimer = null;
let topoRefreshTimer = null;
let monitorRefreshTimer = null;
let mapRefreshTimer = null;
let scanBadge = null;

export function initLiveUpdates() {
    // The header bell is part of the live UI and must work even when the
    // browser has no EventSource support, so it is wired before the stream.
    initNotifications();
    refreshMonitors(); // number next to the menu entry
    if (source || typeof EventSource === 'undefined') return;
    source = new EventSource('api/events');

    source.addEventListener('ip_status', (e) => {
        let data;
        try { data = JSON.parse(e.data); } catch (err) { return; }
        applyRackIpStatus(data.ip, data.status);
        if (data.watched) {
            const who = data.hostname ? `${data.hostname} (${data.ip})` : data.ip;
            if (data.status === 'offline') showToast(`${who} stopped answering`, 'error', 10000);
            else if (data.status === 'active') showToast(`${who} is answering again`, 'success', 6000);
        }
        scheduleViewRefresh(data.subnet_id);
        scheduleMapRefresh();
        bumpNotifications();
    });

    source.addEventListener('device_alarm', (e) => {
        let data;
        try { data = JSON.parse(e.data); } catch (err) { return; }
        applyRackDeviceStatus(data.device_id, data.status);
        if (data.status === 'offline' && !data.watched) { // a watched address has its own message
            // showToast escapes the message and renders its own type icon;
            // passing markup here would show raw HTML in the toast.
            showToast(`Alarm: ${data.device_name} is offline`, 'error', 6000);
        }
        bumpNotifications();
    });

    source.addEventListener('topology_changed', () => {
        scheduleMapRefresh();
        if (state.currentView !== 'topology') return;
        clearTimeout(topoRefreshTimer);
        topoRefreshTimer = setTimeout(() => { refreshTopology(); }, 500);
    });

    // A message comes with every change; results without one only move numbers.
    source.addEventListener('monitor', (e) => {
        let data;
        try { data = JSON.parse(e.data); } catch (err) { return; }
        if (data.message) {
            showToast(data.message, data.severity === 'error' ? 'error' : data.severity === 'warn' ? 'warning' : 'success', 10000);
            bumpNotifications();
        }
        if (data.ports) {
            scheduleMapRefresh();
            refreshPorts();
        }
        clearTimeout(monitorRefreshTimer);
        monitorRefreshTimer = setTimeout(refreshMonitors, 500);
    });

    source.addEventListener('scan_progress', (e) => {
        let data;
        try { data = JSON.parse(e.data); } catch (err) { return; }
        renderScanBadge(data);
    });
}

export function stopLiveUpdates() {
    if (source) { source.close(); source = null; }
    clearTimeout(viewRefreshTimer);
    clearTimeout(topoRefreshTimer);
    clearTimeout(monitorRefreshTimer);
    clearTimeout(mapRefreshTimer);
    if (scanBadge) { scanBadge.remove(); scanBadge = null; }
}

function scheduleMapRefresh() {
    clearTimeout(mapRefreshTimer);
    mapRefreshTimer = setTimeout(refreshMap, 400);
}

// Update the open rack elevation + device list without any page refresh.
function applyRackIpStatus(ip, status) {
    if (!ip || state.currentView !== 'topology') return;
    (state.activeRackDevices || []).forEach(d => {
        if (d.ip === ip && d.ip_id) {
            // A manual edit says nothing about reachability: read the real state.
            if (status !== 'active' && status !== 'offline') { refreshTopology(); return; }
            applyRackDeviceStatus(d.id, status);
        }
    });
}

function applyRackDeviceStatus(deviceId, status) {
    const cls = (status === 'active' || status === 'offline') ? status : 'reserved';
    const block = document.querySelector(`.rack-device-block[data-id="${deviceId}"]`);
    if (block) {
        block.classList.remove('status-active', 'status-offline', 'status-reserved', 'status-unknown');
        block.classList.add(`status-${cls}`);
        block.classList.toggle('device-alarm', cls === 'offline');
    }
    const dot = document.querySelector(`.topo-device-row[data-id="${deviceId}"] .topo-status-dot`);
    if (dot) {
        dot.classList.remove('status-active', 'status-offline', 'status-reserved', 'status-unknown');
        dot.classList.add(`status-${cls}`);
    }
}

// Silently reload dashboard / active subnet view (debounced, no spinner flash
// concerns — data lists are small and refresh is infrequent).
function scheduleViewRefresh(subnetId) {
    const view = state.currentView;
    const relevant = view === 'dashboard' ||
        (view === 'subnet' && String(subnetId) === String(state.activeSubnetId));
    if (!relevant) return;
    clearTimeout(viewRefreshTimer);
    viewRefreshTimer = setTimeout(() => {
        // Redrawing would take the filter box away from someone typing in it.
        if (document.activeElement?.id === 'subnet-filter') { scheduleViewRefresh(subnetId); return; }
        if (state.currentView === 'dashboard') loadView('dashboard');
        else if (state.currentView === 'subnet' && state.activeSubnetId) {
            loadView('subnet', { id: state.activeSubnetId });
        }
    }, 600);
}

function renderScanBadge(data) {
    if (data.phase === 'complete') {
        if (scanBadge) {
            scanBadge.innerHTML = '<i class="fa fa-check"></i> Scan complete';
            setTimeout(() => { if (scanBadge) { scanBadge.remove(); scanBadge = null; } }, 2500);
        }
        return;
    }
    if (!scanBadge) {
        scanBadge = document.createElement('div');
        scanBadge.id = 'live-scan-badge';
        scanBadge.style.cssText = 'position:fixed;bottom:16px;left:16px;z-index:9999;background:var(--bg-panel);border:1px solid var(--border-color);color:var(--text-secondary);padding:8px 14px;border-radius:6px;font-size:0.85rem;display:flex;align-items:center;gap:8px;box-shadow:0 4px 12px rgba(0,0,0,0.4);';
        document.body.appendChild(scanBadge);
    }
    scanBadge.innerHTML = `<i class="fa fa-spinner fa-spin" style="color:var(--color-primary);"></i> Scanning ${escapeHTML(data.name || '')} (${data.done}/${data.total})`;
}