import { state, dom } from './state.js';
import { escapeHTML, ipLook, ipBadge, ipName, certName, renderSubnetTagBadges } from './utils.js';
import { showToast, openModal, closeModal } from './ui.js';
import { openIpModal, openSnmpModal } from './modals.js';
import { loadView, loadInventory } from './navigation.js';
import { fillTagPicker, pickedTags, tagBadges } from './tagpicker.js';
import { inventoryRows, scanSubnet } from './inventory.js';
import { loadEventsPane, trackEventsSubnet } from './events.js';
import { slicePage, pagerHtml, wirePager, wireSelection, selectedIds, PAGE_SIZE } from './tableui.js';

// Remember which object-pane tab is open across re-renders (scan, release, import...)
let subnetTab = 'ips';

// IP list paging; reset whenever another subnet is opened.
let ipOffset = 0;
let listedSubnetId = null;

// Which addresses are listed: those in use until another filter is picked. The
// choice holds for every subnet.
const IP_FILTERS = {
    all: ['All', () => true],
    used: ['In use', ip => ip.status !== 'free'],
    active: ['Online', ip => ipLook(ip).cls === 'active' || ipLook(ip).label === 'reserved, online'],
    offline: ['Offline', ip => ipLook(ip).cls === 'offline'],
    reserved: ['Reserved', ip => ip.status === 'reserved'],
    free: ['Free', ip => ip.status === 'free']
};
let ipFilter = '';
let fullRange = true; // very large subnets list their records only
let scanningId = null; // the page is redrawn while a scan runs, the button must survive it

// Bound once: this view is redrawn on every live update, and a listener per
// redraw piled up for as long as the page stayed open.
window.addEventListener('click', () => {
    const menu = document.getElementById('subnet-switch-menu');
    if (menu) menu.style.display = 'none';
});

// The page title doubles as a list of all subnets once there is more than one.
function subnetTitle(rows) {
    const cidr = s => `${escapeHTML(s.subnet)}/${escapeHTML(s.mask)}`;
    if (state.subnets.length < 2) return `<h2>${cidr(state.activeSubnet)}</h2>`;
    return `
        <div style="position:relative;">
            <h2><button class="vc-switch" id="subnet-switch" title="Switch to another subnet">${cidr(state.activeSubnet)}<i class="fa fa-caret-down"></i></button></h2>
            <div class="dropdown-menu vc-switch-menu" id="subnet-switch-menu" style="display:none;">
                ${rows.map(r => r.subnet
                    ? `<a href="#" class="dropdown-item${r.subnet.id == state.activeSubnet.id ? ' on' : ''}" data-switch-id="${r.subnet.id}" style="padding-left:${16 + r.depth * 18}px;">${escapeHTML(r.subnet.name)} <small>${cidr(r.subnet)}</small></a>`
                    : `<div class="vc-switch-loc">${escapeHTML(r.location)}</div>`).join('')}
            </div>
        </div>`;
}

async function releaseIp(ip) {
    try {
        const res = await fetch('api.php?action=delete_ip', {
            method: 'POST',
            headers: {
                'Content-Type': 'application/json',
                'X-CSRF-Token': state.csrfToken
            },
            body: JSON.stringify({ id: ip.id, subnet_id: ip.subnet_id, ip: ip.ip })
        });
        const data = await res.json();
        if (data.status === 'success') {
            showToast(data.message, 'success');
            renderSubnetDetail(state.activeSubnet.id);
        } else {
            showToast(data.message, 'error');
        }
    } catch (err) {
        showToast('Operation failed', 'error');
    }
}

function shownIps() {
    const used = state.activeIps.some(ip => ip.status !== 'free');
    const current = ipFilter || (used ? 'used' : 'all');
    return { current, ips: state.activeIps.filter(IP_FILTERS[current][1]) };
}

// What is known about an address besides its name: the certificate, and the
// entries of the Monitoring page that lead to it.
function extrasHtml(ip) {
    const cert = ip.hostname && certName(ip) ? `<small title="Domain in its TLS certificate"><i class="fa fa-lock"></i> ${escapeHTML(certName(ip))}</small>` : '';
    const monitors = ip.monitors ? `<small title="Monitored here"><i class="fa fa-heart-pulse"></i> ${escapeHTML(ip.monitors.map(m => m.name).join(', '))}</small>` : '';
    return cert + monitors;
}

function toolbarHtml(current, isReadOnly) {
    const chips = Object.entries(IP_FILTERS).filter(([key]) => key !== 'free' || fullRange).map(([key, [label, match]]) =>
        `<button class="ip-filter${key === current ? ' on' : ''}" data-ip-filter="${key}" aria-pressed="${key === current}">${['active', 'offline', 'reserved', 'free'].includes(key) ? `<i class="ip-dot ip-dot-${key}"></i>` : ''}${label} <b>${state.activeIps.filter(match).length}</b></button>`).join('');
    const scanning = scanningId === state.activeSubnet.id;
    return `
        <div class="vc-toolbar ip-toolbar">
            <div class="ip-filters">${chips}</div>
            ${isReadOnly ? '' : `
            <div class="ip-tools">
                <button class="btn btn-secondary" id="btn-scan-subnet" title="Look for devices in this subnet now"${scanning ? ' disabled' : ''}><i class="fa fa-sync${scanning ? ' fa-spin' : ''}"></i> ${scanning ? 'Scanning...' : 'Scan'}</button>
                <button class="btn btn-secondary" id="btn-snmp-discover" title="Read the addresses and MACs a router or switch knows (SNMP)"><i class="fa fa-bolt"></i> SNMP</button>
            </div>`}
            ${isReadOnly ? '' : `
            <div class="ip-bulk" hidden>
                <span class="vc-toolbar-sel" id="ip-sel-count"></span>
                <button class="btn btn-secondary" id="btn-bulk-active" title="Mark the selected addresses active"><i class="fa fa-circle-check"></i> Active</button>
                <button class="btn btn-secondary" id="btn-bulk-reserved" title="Reserve the selected addresses"><i class="fa fa-bookmark"></i> Reserve</button>
                <button class="btn btn-secondary" id="btn-bulk-tag" title="Add or remove tags on the selected addresses"><i class="fa fa-tag"></i> Tag</button>
                <button class="btn btn-secondary btn-danger" id="btn-bulk-release" title="Release (delete) the selected addresses"><i class="fa-regular fa-trash-can"></i> Release</button>
            </div>`}
        </div>`;
}

function renderIpsList() {
    const container = document.getElementById('subnet-ips-container');
    if (!container) return;

    const isReadOnly = state.userRole === 'readonly';
    const { current, ips } = shownIps();
    container.innerHTML = toolbarHtml(current, isReadOnly);
    container.querySelectorAll('[data-ip-filter]').forEach(btn => btn.addEventListener('click', () => {
        ipFilter = btn.dataset.ipFilter;
        ipOffset = 0;
        renderIpsList();
    }));
    container.querySelector('#btn-snmp-discover')?.addEventListener('click', () => openSnmpModal());
    container.querySelector('#btn-scan-subnet')?.addEventListener('click', async () => {
        const subnet = state.activeSubnet;
        scanningId = subnet.id;
        renderIpsList();
        await scanSubnet(subnet);
        scanningId = null;
        if (state.currentView === 'subnet' && state.activeSubnet.id === subnet.id) renderSubnetDetail(subnet.id);
    });

    if (ips.length === 0) {
        container.insertAdjacentHTML('beforeend', '<div class="vc-empty">No addresses to show here.</div>');
        return;
    }

    const page = slicePage(ips, ipOffset, PAGE_SIZE);
    ipOffset = page.offset;
    const panel = document.createElement('div');
    panel.innerHTML = `
        <div class="table-container">
            <table class="custom-table ip-table">
                <thead>
                    <tr>
                        ${isReadOnly ? '' : '<th class="vc-checkcol"><input type="checkbox" class="vc-check" data-check-all title="Select every row on this page"></th>'}
                        <th>IP Address</th>
                        <th>Status</th>
                        <th>Name</th>
                        <th>MAC</th>
                        <th>Open Ports</th>
                        <th>Tags</th>
                        <th>Last Seen</th>
                        ${isReadOnly ? '' : '<th></th>'}
                    </tr>
                </thead>
                <tbody></tbody>
            </table>
        </div>
        ${page.total > PAGE_SIZE ? pagerHtml(page.total, page.offset, PAGE_SIZE) : ''}`;

    const tbody = panel.querySelector('tbody');
    page.rows.forEach(ip => {
        const tr = document.createElement('tr');
        tr.innerHTML = `
            ${isReadOnly ? '' : `<td class="vc-checkcol">${ip.id
                ? `<input type="checkbox" class="vc-check" data-id="${ip.id}" title="Select ${escapeHTML(ip.ip)}">`
                : '<input type="checkbox" class="vc-check" disabled title="Free addresses have no record to select">'}</td>`}
            <td><b>${escapeHTML(ip.ip)}</b></td>
            <td style="white-space:nowrap;">${ipBadge(ip)}</td>
            <td>${ipName(ip)}${extrasHtml(ip)}${ip.description && ip.description !== 'Auto Discovered' ? `<small>${escapeHTML(ip.description)}</small>` : ''}</td>
            <td class="mono">${escapeHTML(ip.mac || '')}</td>
            <td class="mono">${escapeHTML((ip.ports || '').split(',').join(', '))}</td>
            <td>${tagBadges(ip.tags)}</td>
            <td class="ip-seen">${escapeHTML(ip.last_seen)}</td>
            ${isReadOnly ? '' : `
            <td style="white-space: nowrap; text-align: right;">
                <button class="action-btn edit-ip-btn" title="${ip.status === 'free' ? 'Define' : 'Edit'}"><i class="fa-regular fa-pen-to-square"></i></button>
                ${ip.status !== 'free' ? `
                    <button class="action-btn action-btn-danger release-ip-btn" title="Release"><i class="fa-regular fa-trash-can"></i></button>
                ` : ''}
            </td>`}
        `;

        // The whole row opens the form; its buttons, box and tags keep their own job.
        tr.addEventListener('click', (e) => {
            if (e.target.closest('.edit-ip-btn') || !e.target.closest('button, .vc-checkcol, .tag-badge-clickable')) openIpModal(ip);
        });

        const releaseBtn = tr.querySelector('.release-ip-btn');
        if (releaseBtn) releaseBtn.addEventListener('click', () => {
            if (confirm(`${escapeHTML(ip.ip)} address to be released. Are you sure?`)) {
                releaseIp(ip);
            }
        });

        tbody.appendChild(tr);
    });
    container.appendChild(panel);

    wirePager(panel, page.offset, PAGE_SIZE, page.total, next => {
        ipOffset = next;
        renderIpsList();
    });

    if (!isReadOnly) {
        const filters = container.querySelector('.ip-filters');
        const tools = container.querySelector('.ip-tools');
        const bulk = container.querySelector('.ip-bulk');
        wireSelection(panel, count => {
            bulk.querySelector('#ip-sel-count').textContent = `${count} selected`;
            bulk.hidden = count === 0;
            filters.hidden = tools.hidden = count > 0;
        });

        const runBulk = (op, question) => () => {
            const ids = selectedIds(panel);
            if (ids.length === 0) return;
            if (confirm(question.replace('{n}', ids.length))) sendBulk({ ids, op });
        };
        const sendBulk = async (payload) => {
            try {
                const res = await fetch('api.php?action=bulk_update_ips', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
                    body: JSON.stringify(payload)
                });
                const data = await res.json();
                if (data.status === 'success') {
                    showToast(data.message, 'success');
                    renderSubnetDetail(state.activeSubnet.id);
                    return true;
                }
                showToast(data.message, 'error');
            } catch (err) {
                showToast('Operation failed', 'error');
            }
            return false;
        };
        bulk.querySelector('#btn-bulk-tag').addEventListener('click', () => {
            const ids = selectedIds(panel); // a live update may redraw the table meanwhile
            const modal = document.getElementById('bulk-tag-modal');
            document.getElementById('bulk-tag-title').textContent = `Tag ${ids.length} address${ids.length === 1 ? '' : 'es'}`;
            fillTagPicker('bulk-tags');
            modal.querySelectorAll('[data-bulk-tag]').forEach(btn => {
                btn.disabled = !state.tagsData.length;
                btn.onclick = async () => {
                    if (await sendBulk({ ids, op: btn.dataset.bulkTag, tag_ids: pickedTags('bulk-tags') })) closeModal(modal);
                };
            });
            openModal(modal);
        });
        bulk.querySelector('#btn-bulk-active').addEventListener('click', runBulk('active', 'Mark {n} selected address(es) as active?'));
        bulk.querySelector('#btn-bulk-reserved').addEventListener('click', runBulk('reserved', 'Reserve {n} selected address(es)?'));
        bulk.querySelector('#btn-bulk-release').addEventListener('click', runBulk('release', 'Release (delete) {n} selected address(es)? This cannot be undone.'));
    }
}

export async function renderSubnetDetail(id) {
    try {
        const res = await fetch(`api.php?action=get_ips&subnet_id=${id}`);
        const data = await res.json();

        if (data.status !== 'success') {
            showToast(data.message, 'error');
            loadView('dashboard');
            return;
        }

        // After a page reload or a link from the audit log the list may be missing.
        if (!state.subnets.some(s => s.id == data.subnet.id)) await loadInventory();
        const switchRows = inventoryRows(); // also links every subnet to its children
        state.activeSubnet = data.subnet;
        state.activeIps = data.ips;
        fullRange = !!data.is_full_range;
        if (String(listedSubnetId) !== String(state.activeSubnet.id)) {
            listedSubnetId = state.activeSubnet.id;
            ipOffset = 0;
        }
        trackEventsSubnet(id); // resets Tasks & Events paging when the subnet changes
        const isReadOnly = state.userRole === 'readonly';

        const rawTotal = state.activeSubnet.mask >= 31 ? Math.pow(2, 32 - state.activeSubnet.mask) : Math.pow(2, 32 - state.activeSubnet.mask) - 2;
        const totalHosts = Math.max(1, data.is_full_range ? Number(data.hosts) : rawTotal);
        // Reserved addresses that stopped answering count as offline too, so the
        // numbers can overlap; the total in use is counted on its own.
        const offlineCount = state.activeIps.filter(ip => Number(ip.down) === 1).length;
        const inUseCount = state.activeIps.filter(ip => ip.status !== 'free').length;
        const fillPercent = isNaN(inUseCount / totalHosts) ? 0 : Math.min(100, Math.round((inUseCount / totalHosts) * 100));

        const stateSubnet = (Array.isArray(state.subnets)) ? state.subnets.find(s => s.id == state.activeSubnet.id) : null;
        const children = (stateSubnet && stateSubnet.children) ? stateSubnet.children : [];
        const childrenHtml = children.length === 0 ? '' : `
            <div class="ip-children">Child subnets ${children.map(c =>
                `<button class="btn btn-secondary btn-sm" data-open-subnet="${c.id}">${escapeHTML(c.name)} <small>${escapeHTML(c.subnet)}/${escapeHTML(c.mask)}</small></button>`).join('')}</div>`;

        // Breadcrumb chain: walk up the inventory tree from the active subnet
        const byId = {};
        (Array.isArray(state.subnets) ? state.subnets : []).forEach(s => { byId[s.id] = s; });
        const crumbs = [];
        let cur = byId[state.activeSubnet.id];
        let guard = 0;
        while (cur && guard++ < 10) {
            crumbs.unshift(cur);
            cur = cur.parent_id ? byId[cur.parent_id] : null;
        }
        const crumbHtml = `<a data-crumb-root>Overview</a>`
            + crumbs.slice(0, -1).map(c => ` / <a data-crumb-id="${c.id}">${escapeHTML(c.name)}</a>`).join('')
            + ` / <b>${escapeHTML(state.activeSubnet.subnet)}/${escapeHTML(state.activeSubnet.mask)}</b>`;

        dom.contentArea.innerHTML = `
            <div class="animate-fade-in">
                <div class="vc-crumb">${crumbHtml}</div>
                <div class="vc-objhead">
                    ${subnetTitle(switchRows)}
                    <span class="vc-sub">${escapeHTML([state.activeSubnet.name, state.activeSubnet.description].filter(Boolean).join(' — '))}</span>
                    <span class="vc-pill info">${fillPercent}% used</span>
                    <span class="vc-pill info">${state.activeSubnet.is_private ? 'Private' : 'Public'}</span>
                    ${state.activeSubnet.vrf ? `<span class="vc-pill info">VRF ${escapeHTML(state.activeSubnet.vrf)}</span>` : ''}
                    ${offlineCount > 0 ? `<span class="vc-pill off">${offlineCount} offline</span>` : '<span class="vc-pill">None offline</span>'}
                    ${state.activeSubnet.all_tags?.length ? renderSubnetTagBadges(state.activeSubnet) : ''}
                    <div class="vc-obj-actions">
                        ${isReadOnly ? '' : '<button class="btn" id="btn-add-ip"><i class="fa fa-plus"></i> Add IP</button>'}
                    </div>
                </div>
                <div class="vc-tabs">
                    <button class="vc-tab ${subnetTab === 'ips' ? 'on' : ''}" data-tab="ips">IP Addresses (${state.activeIps.length})</button>
                    <button class="vc-tab ${subnetTab === 'events' ? 'on' : ''}" data-tab="events">Tasks &amp; Events</button>
                </div>

                <div class="vc-pane ${subnetTab === 'ips' ? 'on' : ''}" data-pane="ips">
                    ${childrenHtml}
                    <div class="vc-table-card" id="subnet-ips-container"></div>
                </div>

                <div class="vc-pane ${subnetTab === 'events' ? 'on' : ''}" data-pane="events">
                    <div id="subnet-events-pane"></div>
                </div>
            </div>
        `;

        // The events are fetched when their tab is opened and again after a
        // re-render if it is still the one being shown.
        const activatePane = () => {
            if (subnetTab === 'events') loadEventsPane(state.activeSubnet.id);
        };

        // Object-pane tab switching
        dom.contentArea.querySelectorAll('.vc-tab').forEach(tab => {
            tab.addEventListener('click', () => {
                subnetTab = tab.dataset.tab;
                dom.contentArea.querySelectorAll('.vc-tab').forEach(t => t.classList.toggle('on', t === tab));
                dom.contentArea.querySelectorAll('.vc-pane').forEach(p => p.classList.toggle('on', p.dataset.pane === subnetTab));
                activatePane();
            });
        });

        // Breadcrumb navigation back up the inventory tree
        dom.contentArea.querySelectorAll('.vc-crumb a[data-crumb-id]').forEach(a => {
            a.addEventListener('click', () => loadView('subnet', { id: a.dataset.crumbId }));
        });
        dom.contentArea.querySelectorAll('[data-open-subnet]').forEach(btn => {
            btn.addEventListener('click', () => loadView('subnet', { id: btn.dataset.openSubnet }));
        });
        // Jump straight to another subnet without going back to the Overview
        const switchBtn = document.getElementById('subnet-switch');
        const switchMenu = document.getElementById('subnet-switch-menu');
        if (switchBtn && switchMenu) {
            switchBtn.addEventListener('click', (e) => {
                e.stopPropagation();
                switchMenu.style.display = switchMenu.style.display === 'none' ? 'block' : 'none';
            });
            switchMenu.querySelectorAll('[data-switch-id]').forEach(a => a.addEventListener('click', (e) => {
                e.preventDefault();
                loadView('subnet', { id: a.dataset.switchId });
            }));
        }

        renderIpsList();
        activatePane();

        const btnAddIp = document.getElementById('btn-add-ip');
        if (btnAddIp) btnAddIp.addEventListener('click', () => openIpModal());
    } catch (err) {
        showToast('Failed to load subnet details', 'error');
    }
}
