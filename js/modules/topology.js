import { state, dom } from './state.js';
import { showToast, openModal, closeModal } from './ui.js';
import { escapeHTML } from './utils.js';
import { loadView } from './navigation.js';
import { fillTagPicker, pickedTags, tagBadges } from './tagpicker.js';

export const TYPE_ICONS = {
    switch: 'fa-network-wired',
    router: 'fa-route',
    firewall: 'fa-shield-alt',
    server: 'fa-server',
    storage: 'fa-database',
    ups: 'fa-car-battery',
    patch_panel: 'fa-ethernet',
    other: 'fa-microchip'
};

export const TYPE_LABELS = {
    switch: 'Switch', router: 'Router', firewall: 'Firewall', server: 'Server',
    storage: 'Storage', ups: 'UPS', patch_panel: 'Patch Panel', other: 'Other'
};

const LOC_TYPE_LABELS = { site: 'Location', floor: 'Floor', room: 'Room' };

function isAdmin() {
    return state.userRole === 'admin';
}

export function deviceStatusClass(device) {
    if (!device.ip_id) return 'unknown';
    if (device.ip_status === 'active') return 'active';
    if (Number(device.ip_down) === 1) return 'offline';
    if (Number(device.ip_reachable) === 1) return 'active'; // reserved and answering
    return 'reserved';
}

async function apiGet(action, params = {}) {
    const qs = new URLSearchParams({ action, ...params }).toString();
    const res = await fetch(`api.php?${qs}`);
    return res.json();
}

async function apiPost(action, payload) {
    const res = await fetch(`api.php?action=${action}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
        body: JSON.stringify(payload)
    });
    return res.json();
}

// ---------------------------------------------------------------------------
// Main view
// ---------------------------------------------------------------------------

export async function renderTopology() {
    const data = await apiGet('get_topology_tree');
    if (data.status !== 'success') throw new Error(data.message || 'Could not load topology');
    state.topologyTree = { locations: data.locations, racks: data.racks, devices: data.devices };

    // Keep current rack selection if it still exists, otherwise pick the first
    const racks = state.topologyTree.racks;
    if (!state.activeRackId || !racks.some(r => r.id == state.activeRackId)) {
        state.activeRackId = racks.length ? racks[0].id : null;
        state.activeDeviceId = null;
    }

    const adminBtns = isAdmin() ? `
        <button class="btn btn-secondary" data-action="add-location"><i class="fa fa-map-marker-alt"></i> Add Location</button>
        <button class="btn btn-secondary" data-action="add-rack"><i class="fa fa-server"></i> Add Rack</button>
        <button class="btn" data-action="add-device"><i class="fa fa-plus"></i> Add Device</button>
    ` : '';

    dom.contentArea.innerHTML = `
        <div class="app-content" style="padding:20px;">
            <div class="topo-toolbar">
                <div class="topo-breadcrumb" id="topo-breadcrumb"></div>
                <div style="display:flex;gap:8px;flex-wrap:wrap;">${adminBtns}</div>
            </div>
            <div class="topo-layout" id="topology-container">
                <div class="vc-table-card topo-sidebar" id="topo-sidebar"></div>
                <div class="vc-table-card topo-rack-col" id="topo-rack-col"></div>
                <div class="vc-table-card topo-device-col" id="topo-device-col"></div>
            </div>
        </div>
    `;

    const container = document.getElementById('topology-container');
    container.addEventListener('click', handleTopoClick);
    document.querySelector('.topo-toolbar').addEventListener('click', handleTopoClick);

    renderTopoSidebar();
    await refreshRackView();
}

export async function refreshTopology() {
    if (state.currentView !== 'topology') return;
    await renderTopology();
    if (state.activeDeviceId) {
        const stillThere = state.topologyTree.devices.some(d => d.id == state.activeDeviceId);
        if (stillThere) await openDevicePanel(state.activeDeviceId);
        else state.activeDeviceId = null;
    }
}

// ---------------------------------------------------------------------------
// Sidebar: location tree + racks + unplaced devices
// ---------------------------------------------------------------------------

function renderTopoSidebar() {
    const el = document.getElementById('topo-sidebar');
    if (!el) return;
    const { locations, racks, devices } = state.topologyTree;

    const byParent = {};
    locations.forEach(l => {
        const key = l.parent_id || 0;
        (byParent[key] = byParent[key] || []).push(l);
    });

    function locNode(loc) {
        const children = byParent[loc.id] || [];
        const locRacks = racks.filter(r => r.location_id == loc.id);
        const adminIcons = isAdmin() ? `
            <span class="topo-row-icons">
                <i class="fa fa-pen" data-action="edit-location" data-id="${loc.id}" title="Edit"></i>
                <i class="fa-regular fa-trash-can" data-action="delete-location" data-id="${loc.id}" title="Delete"></i>
            </span>` : '';
        return `
            <div class="topo-loc-node">
                <div class="topo-loc-row">
                    <i class="fa ${loc.type === 'site' ? 'fa-building' : loc.type === 'floor' ? 'fa-layer-group' : 'fa-door-open'}"></i>
                    <span class="topo-loc-name">${escapeHTML(loc.name)}</span>
                    <small class="topo-loc-type">${LOC_TYPE_LABELS[loc.type] || ''}</small>
                    ${adminIcons}
                </div>
                <div class="topo-loc-children">
                    ${locRacks.map(rackRow).join('')}
                    ${children.map(locNode).join('')}
                </div>
            </div>
        `;
    }

    function rackRow(r) {
        const adminIcons = isAdmin() ? `
            <span class="topo-row-icons">
                <i class="fa fa-pen" data-action="edit-rack" data-id="${r.id}" title="Edit"></i>
                <i class="fa-regular fa-trash-can" data-action="delete-rack" data-id="${r.id}" title="Delete"></i>
            </span>` : '';
        return `
            <div class="topo-rack-row ${r.id == state.activeRackId ? 'active' : ''}" data-action="select-rack" data-id="${r.id}" data-rack-drop="${r.id}" title="Drag a device here to move it to this rack">
                <i class="fa fa-server"></i>
                <span class="topo-loc-name">${escapeHTML(r.name)}</span>
                <small class="topo-loc-type">${r.u_height}U · ${r.device_count}</small>
                ${adminIcons}
            </div>
        `;
    }

    const roots = byParent[0] || [];
    const orphanRacks = racks.filter(r => !locations.some(l => l.id == r.location_id));
    const unplaced = devices.filter(d => !d.rack_id);

    let html = '<div class="topo-side-title">Locations</div>';
    if (!locations.length && !racks.length) {
        html += '<div class="topo-empty-hint">No locations yet. Start with "Add Location".</div>';
    }
    html += roots.map(locNode).join('');
    html += orphanRacks.map(rackRow).join('');

    if (unplaced.length) {
        html += '<div class="topo-side-title" style="margin-top:14px;">Unplaced Devices</div>';
        html += unplaced.map(d => `
            <div class="topo-rack-row" data-action="open-device" data-id="${d.id}" ${isAdmin() ? `draggable="true" data-drag-device="${d.id}"` : ''}>
                <i class="fa ${TYPE_ICONS[d.type] || TYPE_ICONS.other}"></i>
                <span class="topo-loc-name">${escapeHTML(d.name)}</span>
            </div>
        `).join('');
    }

    el.innerHTML = html;
    bindDragTargets(el);
}

// ---------------------------------------------------------------------------
// Rack elevation + device list
// ---------------------------------------------------------------------------

async function refreshRackView() {
    const rackCol = document.getElementById('topo-rack-col');
    const devCol = document.getElementById('topo-device-col');
    const crumb = document.getElementById('topo-breadcrumb');
    if (!rackCol) return;

    if (!state.activeRackId) {
        if (crumb) crumb.innerHTML = '<span class="topo-crumb-item">Topology</span>';
        rackCol.innerHTML = '<div class="topo-empty-hint" style="padding:30px;">No rack selected. Create a location and a rack to begin.</div>';
        if (devCol) devCol.innerHTML = '';
        state.activeRack = null;
        state.activeRackDevices = [];
        return;
    }

    const data = await apiGet('get_rack_detail', { rack_id: state.activeRackId });
    if (data.status !== 'success') {
        rackCol.innerHTML = `<div class="topo-empty-hint" style="padding:30px;">${escapeHTML(data.message)}</div>`;
        return;
    }
    state.activeRack = data.rack;
    state.activeRackDevices = data.devices;

    if (crumb) {
        const parts = data.location_path.map(l =>
            `<span class="topo-crumb-item"><i class="fa ${l.type === 'site' ? 'fa-map-marker-alt' : l.type === 'floor' ? 'fa-layer-group' : 'fa-door-open'}"></i> ${escapeHTML(l.name)}</span>`);
        parts.push(`<span class="topo-crumb-item topo-crumb-active"><i class="fa fa-server"></i> ${escapeHTML(data.rack.name)} · ${data.rack.u_height}U</span>`);
        crumb.innerHTML = parts.join('<span class="topo-crumb-sep">›</span>');
    }

    renderRackElevation(rackCol, data.rack, data.devices);
    renderDeviceList(devCol, data.devices);
}

function renderRackElevation(container, rack, devices) {
    const height = parseInt(rack.u_height);
    const placed = devices.filter(d => d.u_start);

    let slots = '';
    let labels = '';
    for (let u = height; u >= 1; u--) {
        const row = height - u + 1;
        labels += `<div class="rack-u-label" style="grid-row:${row};">${u}</div>`;
        slots += `<div class="rack-u-slot" style="grid-row:${row};" data-u="${u}"></div>`;
    }

    const blocks = placed.map(d => {
        const uStart = parseInt(d.u_start);
        const uSize = parseInt(d.u_size);
        const row = height - (uStart + uSize - 1) + 1;
        const status = deviceStatusClass(d);
        const alarm = status === 'offline' ? 'device-alarm' : '';
        return `
            <div class="rack-device-block status-${status} ${alarm} ${d.id == state.activeDeviceId ? 'selected' : ''}"
                 style="grid-row:${row} / span ${uSize};"
                 data-action="open-device" data-id="${d.id}"
                 ${isAdmin() ? `draggable="true" data-drag-device="${d.id}"` : ''}
                 title="${escapeHTML(d.name)} — U${uStart}${uSize > 1 ? '-U' + (uStart + uSize - 1) : ''}">
                <span class="rack-device-status-dot"></span>
                <i class="fa ${TYPE_ICONS[d.type] || TYPE_ICONS.other}"></i>
                <span class="rack-device-name">${escapeHTML(d.name)}</span>
                ${d.link_count > 0 ? `<small class="rack-device-links"><i class="fa fa-plug"></i> ${d.link_count}</small>` : ''}
            </div>
        `;
    }).join('');

    container.innerHTML = `
        <div class="topo-panel-title"><i class="fa fa-server"></i> ${escapeHTML(rack.name)} <small>${rack.u_height}U</small></div>
        <div class="rack-frame" style="grid-template-rows:repeat(${height}, 26px);">
            ${labels}
            ${slots}
            ${blocks}
        </div>
    `;
    bindDragTargets(container);
}

function renderDeviceList(container, devices) {
    if (!container) return;
    let html = `<div class="topo-panel-title"><i class="fa fa-microchip"></i> Devices <small>${devices.length}</small></div>`;
    if (!devices.length) {
        html += '<div class="topo-empty-hint">No devices in this rack. Use "Add Device".</div>';
    }
    html += devices.map(d => {
        const status = deviceStatusClass(d);
        const pos = d.u_start ? `U${d.u_start}${d.u_size > 1 ? '-' + (parseInt(d.u_start) + parseInt(d.u_size) - 1) : ''}` : 'unplaced';
        return `
            <div class="topo-device-row ${d.id == state.activeDeviceId ? 'active' : ''}" data-action="open-device" data-id="${d.id}"
                 ${isAdmin() ? `draggable="true" data-drag-device="${d.id}"` : ''}>
                <span class="topo-status-dot status-${status}"></span>
                <i class="fa ${TYPE_ICONS[d.type] || TYPE_ICONS.other}"></i>
                <div class="topo-device-info">
                    <span class="topo-device-name">${escapeHTML(d.name)}</span>
                    <small>${TYPE_LABELS[d.type] || d.type} · ${pos}${d.ip ? ' · ' + escapeHTML(d.ip) : ''}</small>
                </div>
                <small class="topo-device-linkcount" title="Cable connections"><i class="fa fa-plug"></i> ${d.link_count}</small>
            </div>
        `;
    }).join('');
    container.innerHTML = html;
    bindDragTargets(container);
}

// ---------------------------------------------------------------------------
// Device panel: ports + cables
// ---------------------------------------------------------------------------

export async function openDevicePanel(deviceId) {
    state.activeDeviceId = deviceId;
    const devCol = document.getElementById('topo-device-col');
    if (!devCol) return;

    const data = await apiGet('get_device_detail', { device_id: deviceId });
    if (data.status !== 'success') {
        showToast(data.message, 'error');
        return;
    }
    const d = data.device;
    const status = deviceStatusClass(d);
    const admin = isAdmin();

    const portRows = data.ports.map(p => {
        let conn;
        if (p.link_id) {
            conn = `
                <span class="topo-port-conn">
                    <i class="fa fa-arrow-right"></i>
                    <a data-action="open-device" data-id="${p.remote_device_id}">${escapeHTML(p.remote_device_name)}</a>
                    <small>/ port ${escapeHTML(p.remote_port_name)}</small>
                    <span class="badge topo-cable-badge cable-${p.cable_type}">${p.cable_type}</span>
                    ${admin ? `<i class="fa fa-unlink topo-icon-btn" data-action="delete-link" data-id="${p.link_id}" title="Disconnect cable"></i>` : ''}
                </span>`;
        } else {
            conn = admin
                ? `<button class="btn btn-secondary topo-connect-btn" data-action="connect-port" data-id="${p.id}"><i class="fa fa-plug"></i> Connect</button>`
                : '<small style="color:var(--text-muted);">free</small>';
        }
        const portIcons = admin ? `
            <span class="topo-row-icons">
                <i class="fa fa-pen" data-action="edit-port" data-id="${p.id}" title="Edit port"></i>
                <i class="fa-regular fa-trash-can" data-action="delete-port" data-id="${p.id}" title="Delete port"></i>
            </span>` : '';
        return `
            <div class="topo-port-row">
                <span class="topo-port-name" title="${escapeHTML(p.type)}${p.description ? ' — ' + escapeHTML(p.description) : ''}">${escapeHTML(p.name)}</span>
                ${conn}
                ${portIcons}
            </div>
        `;
    }).join('');

    devCol.innerHTML = `
        <div class="topo-panel-title">
            <a data-action="back-to-list" class="topo-back-link" title="Back to device list"><i class="fa fa-arrow-left"></i></a>
            <span class="topo-status-dot status-${status}"></span>
            ${escapeHTML(d.name)}
        </div>
        <div class="topo-device-meta">
            <div><small>Type</small> ${TYPE_LABELS[d.type] || d.type}</div>
            <div><small>Rack</small> ${d.rack_name ? escapeHTML(d.rack_name) + (d.u_start ? ' · U' + d.u_start : '') : 'Unplaced'}</div>
            ${d.ip ? `<div><small>IP</small> ${escapeHTML(d.ip)} (${escapeHTML(d.ip_status || '?')})</div>` : ''}
            ${d.model ? `<div><small>Model</small> ${escapeHTML(d.model)}</div>` : ''}
            ${d.serial ? `<div><small>Serial</small> ${escapeHTML(d.serial)}</div>` : ''}
            ${d.description ? `<div><small>Note</small> ${escapeHTML(d.description)}</div>` : ''}
            ${d.tags && d.tags.length ? `<div style="grid-column:1 / -1;"><small>Tags</small> ${tagBadges(d.tags)}</div>` : ''}
        </div>
        ${admin ? `
        <div style="display:flex;gap:6px;padding:8px 12px;border-bottom:1px solid var(--border-color);flex-wrap:wrap;">
            <button class="btn btn-secondary" data-action="edit-device" data-id="${d.id}"><i class="fa fa-pen"></i> Edit</button>
            <button class="btn btn-secondary" data-action="add-port" data-id="${d.id}"><i class="fa fa-plus"></i> Port</button>
            ${d.ip ? `<button class="btn btn-secondary" data-action="discover-device" data-id="${d.id}" title="Query LLDP neighbors via SNMP"><i class="fa fa-satellite-dish"></i> Discover</button>` : ''}
            <button class="btn btn-secondary" data-action="delete-device" data-id="${d.id}" style="color:var(--color-offline);"><i class="fa-regular fa-trash-can"></i> Delete</button>
        </div>` : ''}
        ${Number(d.ports_watch) ? `<div class="topo-live"><button class="btn btn-secondary" data-action="live-ports" data-id="${d.id}"><i class="fa fa-heart-pulse"></i> Live port status</button></div>` : ''}
        <div class="topo-port-list">
            ${portRows || '<div class="topo-empty-hint">No ports defined. Add ports to connect cables.</div>'}
        </div>
    `;

    // Highlight the selected device in rack + list
    document.querySelectorAll('.rack-device-block').forEach(b => b.classList.toggle('selected', b.dataset.id == deviceId));
}

// ---------------------------------------------------------------------------
// Drag & drop
// ---------------------------------------------------------------------------

function bindDragTargets(root) {
    if (!isAdmin()) return;

    root.querySelectorAll('[data-drag-device]').forEach(el => {
        el.addEventListener('dragstart', (e) => {
            e.dataTransfer.setData('text/plain', el.dataset.dragDevice);
            e.dataTransfer.effectAllowed = 'move';
            el.classList.add('dragging');
        });
        el.addEventListener('dragend', () => el.classList.remove('dragging'));
    });

    root.querySelectorAll('.rack-u-slot').forEach(slot => {
        slot.addEventListener('dragover', (e) => {
            e.preventDefault();
            e.dataTransfer.dropEffect = 'move';
            slot.classList.add('drop-hover');
        });
        slot.addEventListener('dragleave', () => slot.classList.remove('drop-hover'));
        slot.addEventListener('drop', async (e) => {
            e.preventDefault();
            slot.classList.remove('drop-hover');
            const deviceId = e.dataTransfer.getData('text/plain');
            if (!deviceId) return;
            await moveDevice(deviceId, state.activeRackId, parseInt(slot.dataset.u));
        });
    });

    // Rack rows in the sidebar accept drops → move device to that rack (unplaced)
    root.querySelectorAll('[data-rack-drop]').forEach(row => {
        row.addEventListener('dragover', (e) => {
            e.preventDefault();
            row.classList.add('drop-hover');
        });
        row.addEventListener('dragleave', () => row.classList.remove('drop-hover'));
        row.addEventListener('drop', async (e) => {
            e.preventDefault();
            row.classList.remove('drop-hover');
            const deviceId = e.dataTransfer.getData('text/plain');
            if (!deviceId) return;
            await moveDevice(deviceId, parseInt(row.dataset.rackDrop), null);
        });
    });
}

async function moveDevice(deviceId, rackId, uStart) {
    const data = await apiPost('move_device', { id: deviceId, rack_id: rackId, u_start: uStart });
    if (data.status === 'success') {
        showToast(data.message, 'success');
        state.activeRackId = rackId || state.activeRackId;
        await renderTopology();
        if (state.activeDeviceId) await openDevicePanel(state.activeDeviceId);
    } else {
        showToast(data.message, 'error');
        await refreshRackView(); // snap back
    }
}

// ---------------------------------------------------------------------------
// Click delegation
// ---------------------------------------------------------------------------

async function handleTopoClick(e) {
    const target = e.target.closest('[data-action]');
    if (!target) return;
    const action = target.dataset.action;
    const id = target.dataset.id ? parseInt(target.dataset.id) : null;
    e.preventDefault();

    switch (action) {
        case 'select-rack':
            state.activeRackId = id;
            state.activeDeviceId = null;
            renderTopoSidebar();
            await refreshRackView();
            break;
        case 'open-device':
            await openDevicePanel(id);
            break;
        case 'back-to-list':
            state.activeDeviceId = null;
            await refreshRackView();
            break;
        case 'add-location': openLocationModal(); break;
        case 'edit-location': openLocationModal(findLocation(id)); break;
        case 'delete-location': await confirmDelete('delete_location', id, 'Delete this location? All racks inside will be removed.'); break;
        case 'add-rack': openRackModal(); break;
        case 'edit-rack': openRackModal(findRack(id)); break;
        case 'delete-rack': await confirmDelete('delete_rack', id, 'Delete this rack? Devices are kept as unplaced inventory.'); break;
        case 'add-device': openDeviceModal(); break;
        case 'edit-device': await openDeviceModalById(id); break;
        case 'delete-device': await confirmDelete('delete_device', id, 'Delete this device? Its ports and cables will be removed.'); break;
        case 'add-port': openPortModal(null, id); break;
        case 'edit-port': await openPortModalById(id); break;
        case 'delete-port': await confirmDelete('delete_port', id, 'Delete this port? Its cable will be removed.'); break;
        case 'connect-port': await openLinkModal(id); break;
        case 'delete-link': await confirmDelete('delete_link', id, 'Disconnect this cable?'); break;
        case 'discover-device': await runDiscovery(id); break;
        case 'live-ports': await loadView('ports', { id }); break;
    }
}

async function confirmDelete(action, id, message) {
    if (!confirm(message)) return;
    const data = await apiPost(action, { id });
    showToast(data.message, data.status === 'success' ? 'success' : 'error');
    if (data.status === 'success') {
        if (action === 'delete_device' && state.activeDeviceId == id) state.activeDeviceId = null;
        await refreshTopology();
    }
}

function findLocation(id) {
    return state.topologyTree.locations.find(l => l.id == id) || null;
}
function findRack(id) {
    return state.topologyTree.racks.find(r => r.id == id) || null;
}

// ---------------------------------------------------------------------------
// Modal openers
// ---------------------------------------------------------------------------

function openLocationModal(loc = null) {
    const isEdit = !!loc;
    document.getElementById('location-form').reset();
    document.getElementById('location-modal-title').textContent = isEdit ? 'Edit Location' : 'Add Location';
    document.getElementById('loc-id').value = isEdit ? loc.id : '';
    document.getElementById('loc-name').value = isEdit ? loc.name : '';
    document.getElementById('loc-type').value = isEdit ? loc.type : 'site';
    document.getElementById('loc-desc').value = isEdit ? (loc.description || '') : '';

    const parentSel = document.getElementById('loc-parent');
    parentSel.innerHTML = '<option value="">-- None (Root Level) --</option>';
    state.topologyTree.locations.forEach(l => {
        if (isEdit && l.id == loc.id) return;
        const opt = document.createElement('option');
        opt.value = l.id;
        opt.textContent = `${l.name} (${LOC_TYPE_LABELS[l.type] || l.type})`;
        parentSel.appendChild(opt);
    });
    parentSel.value = isEdit ? (loc.parent_id || '') : '';
    openModal(dom.locationModal);
}

function openRackModal(rack = null) {
    const isEdit = !!rack;
    document.getElementById('rack-form').reset();
    document.getElementById('rack-modal-title').textContent = isEdit ? 'Edit Rack' : 'Add Rack';
    document.getElementById('rack-id').value = isEdit ? rack.id : '';
    document.getElementById('rack-name').value = isEdit ? rack.name : '';
    document.getElementById('rack-u-height').value = isEdit ? rack.u_height : 42;
    document.getElementById('rack-desc').value = isEdit ? (rack.description || '') : '';

    const locSel = document.getElementById('rack-location');
    locSel.innerHTML = '';
    if (!state.topologyTree.locations.length) {
        locSel.innerHTML = '<option value="">Create a location first</option>';
    }
    state.topologyTree.locations.forEach(l => {
        const opt = document.createElement('option');
        opt.value = l.id;
        opt.textContent = `${l.name} (${LOC_TYPE_LABELS[l.type] || l.type})`;
        locSel.appendChild(opt);
    });
    locSel.value = isEdit ? rack.location_id : (state.topologyTree.locations[0]?.id || '');
    openModal(dom.rackModal);
}

function fillRackSelect(select, selectedRackId) {
    select.innerHTML = '<option value="">-- Unplaced --</option>';
    state.topologyTree.racks.forEach(r => {
        const loc = findLocation(r.location_id);
        const opt = document.createElement('option');
        opt.value = r.id;
        opt.textContent = `${r.name}${loc ? ' — ' + loc.name : ''} (${r.u_height}U)`;
        select.appendChild(opt);
    });
    select.value = selectedRackId || '';
}

function setDeviceIpSelection(ipId, label) {
    document.getElementById('dev-ip-id').value = ipId || '';
    document.getElementById('dev-ip-selected').innerHTML = ipId
        ? `<i class="fa fa-link"></i> Linked: ${escapeHTML(label)} <a href="#" id="dev-ip-clear" style="color:var(--color-offline);margin-left:6px;">clear</a>`
        : '';
    const clearBtn = document.getElementById('dev-ip-clear');
    if (clearBtn) {
        clearBtn.addEventListener('click', (e) => {
            e.preventDefault();
            setDeviceIpSelection(null, '');
        });
    }
}

function openDeviceModal(device = null, presetRackId = null) {
    const isEdit = !!device;
    document.getElementById('device-form').reset();
    document.getElementById('device-modal-title').textContent = isEdit ? 'Edit Device' : 'Add Device';
    document.getElementById('dev-id').value = isEdit ? device.id : '';
    document.getElementById('dev-name').value = isEdit ? device.name : '';
    document.getElementById('dev-type').value = isEdit ? device.type : 'switch';
    document.getElementById('dev-u-start').value = isEdit ? (device.u_start || '') : '';
    document.getElementById('dev-u-size').value = isEdit ? device.u_size : 1;
    document.getElementById('dev-model').value = isEdit ? (device.model || '') : '';
    document.getElementById('dev-serial').value = isEdit ? (device.serial || '') : '';
    document.getElementById('dev-port-count').value = isEdit ? (device.port_count || 0) : 0;
    document.getElementById('dev-port-count').disabled = isEdit; // ports are managed in the port panel after creation
    document.getElementById('dev-snmp-community').value = isEdit ? (device.snmp_community || '') : '';
    document.getElementById('dev-desc').value = isEdit ? (device.description || '') : '';
    document.getElementById('dev-ports-watch').checked = isEdit && Number(device.ports_watch) === 1;
    document.getElementById('dev-ip-search').value = '';
    document.getElementById('dev-ip-results').style.display = 'none';
    setDeviceIpSelection(isEdit ? device.ip_id : null, isEdit && device.ip ? `${device.ip}${device.hostname ? ' (' + device.hostname + ')' : ''}` : '');

    fillTagPicker('dev-tags', isEdit ? device.tags : []);
    fillRackSelect(document.getElementById('dev-rack'), isEdit ? device.rack_id : (presetRackId || state.activeRackId));
    openModal(dom.deviceModal);
}

async function openDeviceModalById(id) {
    const data = await apiGet('get_device_detail', { device_id: id });
    if (data.status !== 'success') return showToast(data.message, 'error');
    openDeviceModal(data.device);
}

function openPortModal(port = null, deviceId = null) {
    document.getElementById('port-form').reset();
    document.getElementById('port-modal-title').textContent = port ? 'Edit Port' : 'Add Port';
    document.getElementById('port-id').value = port ? port.id : '';
    document.getElementById('port-device-id').value = port ? port.device_id : deviceId;
    document.getElementById('port-name').value = port ? port.name : '';
    document.getElementById('port-type').value = port ? port.type : 'rj45';
    document.getElementById('port-desc').value = port ? (port.description || '') : '';
    openModal(dom.portModal);
}

async function openPortModalById(id) {
    // Find the port from the currently open device panel data
    const data = await apiGet('get_device_detail', { device_id: state.activeDeviceId });
    if (data.status !== 'success') return showToast(data.message, 'error');
    const port = data.ports.find(p => p.id == id);
    if (!port) return showToast('Port not found', 'error');
    port.device_id = state.activeDeviceId;
    openPortModal(port);
}

async function openLinkModal(sourcePortId) {
    const data = await apiGet('get_device_detail', { device_id: state.activeDeviceId });
    if (data.status !== 'success') return showToast(data.message, 'error');
    const port = data.ports.find(p => p.id == sourcePortId);
    if (!port) return showToast('Port not found', 'error');

    document.getElementById('link-form').reset();
    document.getElementById('link-port-a').value = sourcePortId;
    document.getElementById('link-source-label').innerHTML =
        `<i class="fa ${TYPE_ICONS[data.device.type] || TYPE_ICONS.other}"></i> ${escapeHTML(data.device.name)} / port <strong>${escapeHTML(port.name)}</strong>`;

    const devSel = document.getElementById('link-device-b');
    devSel.innerHTML = '<option value="">-- Select device --</option>';
    state.topologyTree.devices.forEach(d => {
        if (d.id == state.activeDeviceId) return;
        const opt = document.createElement('option');
        opt.value = d.id;
        opt.textContent = d.name;
        devSel.appendChild(opt);
    });
    document.getElementById('link-port-b').innerHTML = '<option value="">Select a device first</option>';
    openModal(dom.linkModal);
}

async function loadFreePorts(deviceId) {
    const portSel = document.getElementById('link-port-b');
    portSel.innerHTML = '<option value="">Loading...</option>';
    if (!deviceId) {
        portSel.innerHTML = '<option value="">Select a device first</option>';
        return;
    }
    const data = await apiGet('get_device_detail', { device_id: deviceId });
    if (data.status !== 'success') {
        portSel.innerHTML = '<option value="">Could not load ports</option>';
        return;
    }
    const free = data.ports.filter(p => !p.link_id);
    portSel.innerHTML = free.length
        ? free.map(p => `<option value="${p.id}">${escapeHTML(p.name)} (${escapeHTML(p.type)})</option>`).join('')
        : '<option value="">No free ports on this device</option>';
}

// ---------------------------------------------------------------------------
// LLDP discovery (Phase 2)
// ---------------------------------------------------------------------------

let pendingDiscover = [];

async function runDiscovery(deviceId) {
    const results = document.getElementById('discover-results');
    const fdbWrap = document.getElementById('discover-fdb-wrap');
    const fdbEl = document.getElementById('discover-fdb');
    const applyBtn = document.getElementById('btn-apply-discovered');
    if (!results) return;

    document.getElementById('discover-modal-title').textContent = 'LLDP Discovery';
    results.innerHTML = '<div style="padding:20px;text-align:center;color:var(--text-secondary);"><i class="fa fa-spinner fa-spin"></i> Querying device via SNMP (LLDP + FDB)...</div>';
    fdbWrap.style.display = 'none';
    applyBtn.disabled = true;
    pendingDiscover = [];
    openModal(dom.discoverModal);

    try {
        const data = await apiGet('topology_discover', { device_id: deviceId });
        if (data.status !== 'success') {
            results.innerHTML = `<div style="padding:16px;color:var(--color-offline);font-size:0.85rem;"><i class="fa fa-exclamation-triangle"></i> ${escapeHTML(data.message)}</div>`;
            return;
        }

        document.getElementById('discover-modal-title').textContent = `LLDP Discovery — ${data.device_name}`;
        pendingDiscover = data.suggestions || [];

        if (!pendingDiscover.length) {
            results.innerHTML = '<div class="topo-empty-hint">No LLDP neighbors reported by this device.</div>';
        } else {
            results.innerHTML = pendingDiscover.map((s, i) => {
                const statusBadge = s.ready
                    ? '<span class="badge topo-cable-badge" style="color:var(--color-active);border-color:var(--color-active-border);">ready</span>'
                    : s.occupied
                        ? '<span class="badge topo-cable-badge" style="color:var(--color-reserved);border-color:var(--color-reserved-border);">occupied</span>'
                        : '<span class="badge topo-cable-badge" style="color:var(--color-offline);border-color:var(--color-offline-border);">unmatched</span>';
                return `
                    <label class="topo-port-row" style="cursor:${s.ready ? 'pointer' : 'default'};">
                        <input type="checkbox" class="discover-check" data-index="${i}" ${s.ready ? 'checked' : 'disabled'}>
                        <span class="topo-port-name">${escapeHTML(s.local_port_name)}</span>
                        <span class="topo-port-conn">
                            <i class="fa fa-arrow-right"></i>
                            <strong>${escapeHTML(s.remote_device_name || '?')}</strong>
                            <small>/ port ${escapeHTML(s.remote_port_name || '?')}</small>
                            ${statusBadge}
                        </span>
                    </label>
                `;
            }).join('');
            applyBtn.disabled = !pendingDiscover.some(s => s.ready);
        }

        const fdb = data.fdb_matches || [];
        if (fdb.length) {
            fdbEl.innerHTML = fdb.map(m => `
                <div class="topo-port-row">
                    <span class="topo-port-name">${escapeHTML(m.port)}</span>
                    <span class="topo-port-conn">
                        <strong>${escapeHTML(m.ip)}</strong>
                        <small>${escapeHTML(m.hostname || '')} · ${escapeHTML(m.mac)}</small>
                    </span>
                </div>
            `).join('');
            fdbWrap.style.display = 'block';
        }
    } catch (err) {
        results.innerHTML = '<div style="padding:16px;color:var(--color-offline);font-size:0.85rem;">Discovery request failed.</div>';
    }
}

async function applyDiscoveredLinks() {
    const checked = Array.from(document.querySelectorAll('.discover-check:checked'));
    const links = checked.map(cb => {
        const s = pendingDiscover[parseInt(cb.dataset.index)];
        return { port_a_id: s.local_port_id, port_b_id: s.remote_port_id };
    }).filter(l => l.port_a_id && l.port_b_id);

    if (!links.length) {
        showToast('No suggestions selected', 'warning');
        return;
    }
    const data = await apiPost('topology_apply_links', { links });
    showToast(data.message, data.status === 'success' ? 'success' : 'error');
    if (data.status === 'success') {
        closeModal(dom.discoverModal);
        await refreshTopology();
    }
}

// ---------------------------------------------------------------------------
// Form handlers (bound once at app startup)
// ---------------------------------------------------------------------------

export function setupTopologyForms() {
    const bindForm = (formId, action, collect, afterSave) => {
        const form = document.getElementById(formId);
        if (!form) return;
        form.addEventListener('submit', async (e) => {
            e.preventDefault();
            try {
                const data = await apiPost(action(), collect());
                showToast(data.message, data.status === 'success' ? 'success' : 'error');
                if (data.status === 'success') {
                    closeModal(form.closest('.modal-overlay'));
                    if (afterSave) await afterSave(data);
                    await refreshTopology();
                }
            } catch (err) {
                showToast('Operation failed', 'error');
            }
        });
    };

    bindForm('location-form',
        () => 'save_location',
        () => ({
            id: document.getElementById('loc-id').value || 0,
            name: document.getElementById('loc-name').value,
            type: document.getElementById('loc-type').value,
            parent_id: document.getElementById('loc-parent').value || null,
            description: document.getElementById('loc-desc').value
        }));

    bindForm('rack-form',
        () => 'save_rack',
        () => ({
            id: document.getElementById('rack-id').value || 0,
            name: document.getElementById('rack-name').value,
            location_id: document.getElementById('rack-location').value,
            u_height: document.getElementById('rack-u-height').value,
            description: document.getElementById('rack-desc').value
        }),
        (data) => { if (data.id) state.activeRackId = data.id; });

    bindForm('device-form',
        () => 'save_device',
        () => ({
            id: document.getElementById('dev-id').value || 0,
            name: document.getElementById('dev-name').value,
            type: document.getElementById('dev-type').value,
            rack_id: document.getElementById('dev-rack').value || null,
            u_start: document.getElementById('dev-u-start').value || null,
            u_size: document.getElementById('dev-u-size').value || 1,
            model: document.getElementById('dev-model').value,
            serial: document.getElementById('dev-serial').value,
            ip_id: document.getElementById('dev-ip-id').value || null,
            port_count: document.getElementById('dev-port-count').value || 0,
            snmp_community: document.getElementById('dev-snmp-community').value,
            description: document.getElementById('dev-desc').value,
            ports_watch: document.getElementById('dev-ports-watch').checked,
            tag_ids: pickedTags('dev-tags')
        }),
        (data) => {
            if (data.id) state.activeDeviceId = data.id;
            if (!document.getElementById('dev-ports-watch').checked) return;
            // The first reading tells at once whether SNMP works.
            apiPost('check_ports', { device_id: data.id || document.getElementById('dev-id').value })
                .then(res => showToast(res.message, res.status === 'success' ? 'success' : 'error', 8000))
                .catch(() => {});
        });

    bindForm('port-form',
        () => 'save_port',
        () => ({
            id: document.getElementById('port-id').value || 0,
            device_id: document.getElementById('port-device-id').value,
            name: document.getElementById('port-name').value,
            type: document.getElementById('port-type').value,
            description: document.getElementById('port-desc').value
        }));

    bindForm('link-form',
        () => 'save_link',
        () => ({
            port_a_id: document.getElementById('link-port-a').value,
            port_b_id: document.getElementById('link-port-b').value,
            cable_type: document.getElementById('link-cable-type').value,
            description: document.getElementById('link-desc').value
        }));

    // Target device change → load its free ports
    const devSel = document.getElementById('link-device-b');
    if (devSel) {
        devSel.addEventListener('change', () => loadFreePorts(devSel.value));
    }

    // LLDP discovery apply button
    const applyBtn = document.getElementById('btn-apply-discovered');
    if (applyBtn) {
        applyBtn.addEventListener('click', applyDiscoveredLinks);
    }

    // IPAM link picker in the device modal (debounced live search)
    const ipSearch = document.getElementById('dev-ip-search');
    const ipResults = document.getElementById('dev-ip-results');
    if (ipSearch && ipResults) {
        let timer = null;
        ipSearch.addEventListener('input', () => {
            clearTimeout(timer);
            const q = ipSearch.value.trim();
            if (q.length < 2) {
                ipResults.style.display = 'none';
                return;
            }
            timer = setTimeout(async () => {
                try {
                    const data = await apiGet('search', { q });
                    const ips = (data.ips || []).slice(0, 20);
                    if (!ips.length) {
                        ipResults.innerHTML = '<div style="padding:8px 12px;font-size:0.8rem;color:var(--text-muted);">No matching IP records</div>';
                    } else {
                        ipResults.innerHTML = ips.map(ip => `
                            <div class="topo-ip-result" data-ip-id="${ip.id}" data-ip-label="${escapeHTML(ip.ip)}${ip.hostname ? ' (' + escapeHTML(ip.hostname) + ')' : ''}"
                                 style="padding:7px 12px;font-size:0.85rem;cursor:pointer;border-bottom:1px solid var(--border-color);color:var(--text-primary);">
                                <strong>${escapeHTML(ip.ip)}</strong> ${ip.hostname ? `<small style="color:var(--text-secondary);">${escapeHTML(ip.hostname)}</small>` : ''}
                            </div>
                        `).join('');
                    }
                    ipResults.style.display = 'block';
                } catch (err) { /* ignore search errors */ }
            }, 300);
        });
        ipResults.addEventListener('click', (e) => {
            const row = e.target.closest('.topo-ip-result');
            if (!row) return;
            setDeviceIpSelection(row.dataset.ipId, row.dataset.ipLabel);
            ipSearch.value = '';
            ipResults.style.display = 'none';
        });
    }
}