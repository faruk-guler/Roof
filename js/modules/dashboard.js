import { state, dom } from './state.js';
import { escapeHTML, renderSubnetTagBadges } from './utils.js';
import { showToast } from './ui.js';
import { openSubnetModal } from './modals.js';
import { loadView, loadInventory } from './navigation.js';
import { inventoryRows, openSubnetMenu, scanSubnet } from './inventory.js';

// Survives the live refresh, which redraws the whole view.
let filterText = '';

export async function renderDashboard() {
    try {
        const [data] = await Promise.all([
            fetch('api.php?action=get_stats').then(r => r.json()),
            loadInventory()
        ]);
        const rows = inventoryRows();
        const isReadOnly = state.userRole === 'readonly';
        
        if(!dom.contentArea) return;
        
        dom.contentArea.innerHTML = `
            <div class="animate-fade-in">
                <div class="content-header" style="display: flex; justify-content: space-between; align-items: flex-end; border-bottom: 1px solid var(--border-color); padding-bottom: 16px; margin-bottom: 24px;">
                    <div>
                        <h2 class="content-title">Overview</h2>
                        <p class="content-subtitle" style="margin-top: 4px;">IPAM system status summary</p>
                    </div>
                    ${isReadOnly ? '' : '<div><button class="btn" id="btn-new-subnet-dash"><i class="fa fa-plus"></i> Add New Subnet</button></div>'}
                </div>
                <div class="stats-grid">
                    <div class="stat-card"><span class="stat-value">${data.subnets_count || 0}</span><span class="stat-label">Subnets</span></div>
                    <div class="stat-card"><span class="stat-value">${data.ips_active || 0}</span><span class="stat-label">Active IPs</span></div>
                    <div class="stat-card"><span class="stat-value">${data.ips_offline || 0}</span><span class="stat-label">Offline</span></div>
                    <div class="stat-card"><span class="stat-value">${data.ips_reserved || 0}</span><span class="stat-label">Reserved IPs</span></div>
                </div>
                <div>
                    <div class="panel">
                        <div class="panel-header">
                            <h3 class="panel-title">Subnets</h3>
                            ${state.subnets.length > 1 ? `<input type="search" class="form-input vc-filter" id="subnet-filter" placeholder="Filter subnets" aria-label="Filter subnets" value="${escapeHTML(filterText)}">` : ''}
                        </div>
                        <div class="table-container">
                            <table class="custom-table" id="dash-subnets-table">
                                <thead>
                                    <tr>
                                        <th>Subnet</th>
                                        <th>Type</th>
                                        <th>Description</th>
                                        <th>Tag</th>
                                        <th>VRF</th>
                                        <th>Status (Usage)</th>
                                        <th>Actions</th>
                                    </tr>
                                </thead>
                                <tbody></tbody>
                            </table>
                        </div>
                    </div>
                </div>
            </div>
        `;

        const btnNewSubnet = document.getElementById('btn-new-subnet-dash');
        if (btnNewSubnet) btnNewSubnet.addEventListener('click', () => openSubnetModal());

        const tbodySubnets = document.querySelector('#dash-subnets-table tbody');
        if (rows.length === 0) {
            tbodySubnets.innerHTML = '<tr><td colspan="7" class="vc-empty-td">No items to display</td></tr>';
        }
        rows.forEach(row => tbodySubnets.appendChild(row.subnet ? subnetRow(row.subnet, row.depth, isReadOnly) : locationRow(row.location)));

        const filter = document.getElementById('subnet-filter');
        if (filter) {
            filter.addEventListener('input', () => { filterText = filter.value; applyFilter(tbodySubnets); });
            applyFilter(tbodySubnets);
        } else {
            filterText = '';
        }
    } catch (err) {
        showToast('Failed to load overview data', 'error');
    }
}

function locationRow(name) {
    const tr = document.createElement('tr');
    tr.className = 'vc-loc-row';
    tr.innerHTML = `<td colspan="7"><i class="fa-regular fa-building"></i> ${escapeHTML(name)}</td>`;
    return tr;
}

function subnetRow(s, depth, isReadOnly) {
    const totalHosts = s.mask >= 31 ? Math.pow(2, 32 - s.mask) : Math.pow(2, 32 - s.mask) - 2;
    const fillPercent = Math.min(100, Math.round((s.total_ips / totalHosts) * 100));
    const offline = Number(s.offline_ips) || 0;

    const tr = document.createElement('tr');
    tr.dataset.subnetId = s.id;
    tr.dataset.depth = depth;
    tr.dataset.find = [s.name, `${s.subnet}/${s.mask}`, s.description, s.vrf, s.location_name, ...(s.all_tags || []).map(t => t.name)].join(' ').toLowerCase();
    tr.innerHTML = `
        <td style="font-weight:600;white-space:nowrap;padding-left:${12 + depth * 22}px;">
            ${depth ? '<i class="fa fa-turn-up fa-rotate-90 vc-child-mark"></i>' : ''}
            <a href="#" class="subnet-link">${escapeHTML(s.name)} (${escapeHTML(s.subnet)}/${escapeHTML(s.mask)})</a>
            ${offline ? `<span class="vc-pill off" title="Addresses that did not answer the last scan">${offline} offline</span>` : ''}
        </td>
        <td><span class="vc-type">${s.is_private ? 'Internal' : 'External'}</span></td>
        <td>${escapeHTML(s.description) || '-'}</td>
        <td>${renderSubnetTagBadges(s)}</td>
        <td>${escapeHTML(s.vrf) || '-'}</td>
        <td>
            <div style="display:flex;align-items:center;gap:10px;">
                <div style="flex-grow:1;background:var(--border-color);height:6px;border-radius:3px;overflow:hidden;min-width:60px;">
                    <div style="width:${fillPercent}%;background:var(--color-primary);height:100%;"></div>
                </div>
                <span style="font-size:0.8rem;color:var(--text-secondary);white-space:nowrap;">${fillPercent}% (${s.total_ips}/${totalHosts})</span>
            </div>
        </td>
        <td>
            ${isReadOnly ? '' : `
            <button class="action-btn scan-subnet-btn" title="Scan now"><i class="fa fa-satellite-dish"></i></button>
            <button class="action-btn edit-subnet-btn" title="Edit"><i class="fa-regular fa-pen-to-square"></i></button>`}
            <button class="action-btn more-subnet-btn" title="More actions" aria-label="More actions"><i class="fa fa-ellipsis-vertical"></i></button>
        </td>`;

    tr.querySelector('.subnet-link').addEventListener('click', (e) => {
        e.preventDefault();
        loadView('subnet', { id: s.id });
    });
    tr.querySelector('.scan-subnet-btn')?.addEventListener('click', () => scanSubnet(s));
    tr.querySelector('.edit-subnet-btn')?.addEventListener('click', () => openSubnetModal(s));
    const more = tr.querySelector('.more-subnet-btn');
    more.addEventListener('click', (e) => {
        e.stopPropagation();
        const box = more.getBoundingClientRect();
        openSubnetMenu(box.right, box.bottom + 4, s.id);
    });
    return tr;
}

// A row stays when it matches or when something below it does, so a hit is
// always shown under its parents and its location.
function applyFilter(tbody) {
    const q = filterText.trim().toLowerCase();
    const keepAbove = new Set(); // depths whose nearest row above must stay
    let keepLocation = false;
    [...tbody.rows].reverse().forEach(tr => {
        if (tr.classList.contains('vc-loc-row')) {
            tr.hidden = !keepLocation;
            keepLocation = false;
            return;
        }
        if (tr.dataset.find === undefined) return;
        const depth = Number(tr.dataset.depth);
        const keep = tr.dataset.find.includes(q) || keepAbove.has(depth);
        keepAbove.delete(depth);
        if (keep && depth > 0) keepAbove.add(depth - 1);
        if (keep) keepLocation = true;
        tr.hidden = !keep;
    });
}
