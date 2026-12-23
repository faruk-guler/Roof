import { state, dom } from './state.js';
import { escapeHTML, ipBadge, ipName, renderSubnetTagBadges, renderTagBadge } from './utils.js';
import { showToast } from './ui.js';
import { loadView } from './navigation.js';
import { openSubnetModal, openIpModal } from './modals.js';
import { openDevicePanel } from './topology.js';
import { tagBadges } from './tagpicker.js';

// Results for a text, or everything that carries a tag. Empty groups are left out.
export async function renderSearch({ query = '', tag = '' }) {
    try {
        const res = await fetch(`api.php?action=search&${tag ? 'tag' : 'q'}=${encodeURIComponent(tag || query)}`);
        const data = await res.json();
        if (data.status !== 'success') throw new Error(data.message);
        const readOnly = state.userRole === 'readonly';
        const color = (state.tagsData.find(t => t.name === tag) || {}).color;

        dom.contentArea.innerHTML = `
            <div class="animate-fade-in">
                <div class="content-header" style="display: flex; justify-content: space-between; align-items: flex-end; border-bottom: 1px solid var(--border-color); padding-bottom: 16px; margin-bottom: 24px;">
                    <div>
                        <h2 class="content-title">${tag ? 'Tagged Items' : 'Search Results'}</h2>
                        <p class="content-subtitle" style="margin-top: 4px;">${tag ? `Everything with the tag ${renderTagBadge(tag, color)}` : `Search results for "${escapeHTML(query)}"`}</p>
                    </div>
                    <div>
                        <button class="btn btn-secondary" id="btn-back-search" style="padding: 9px 16px;"><i class="fa fa-arrow-left"></i> Back to ${tag ? 'Tags' : 'Overview'}</button>
                    </div>
                </div>
                <div id="search-groups" style="display:flex;flex-direction:column;gap:30px;"></div>
            </div>
        `;

        const groups = document.getElementById('search-groups');
        if (!tag) showDns(query, groups);
        const group = (key, title, headings, rows, fill) => {
            if (!rows || !rows.length) return;
            const panel = document.createElement('div');
            panel.className = 'panel';
            panel.innerHTML = `
                <div class="panel-header"><h3 class="panel-title">${title} (${rows.length})</h3></div>
                <div class="table-container">
                    <table class="custom-table" id="search-${key}-table">
                        <thead><tr>${headings.map(h => `<th>${h}</th>`).join('')}</tr></thead>
                        <tbody></tbody>
                    </table>
                </div>`;
            const tbody = panel.querySelector('tbody');
            rows.forEach(row => {
                const tr = document.createElement('tr');
                fill(tr, row);
                tbody.appendChild(tr);
            });
            groups.appendChild(panel);
        };
        const onClick = (tr, selector, run) => tr.querySelector(selector)?.addEventListener('click', (e) => {
            e.preventDefault();
            run();
        });

        group('subnets', 'Subnets', ['Subnet', 'Type', 'Description', 'Tags', 'VRF', 'Actions'], data.subnets, (tr, s) => {
            tr.innerHTML = `
                <td style="font-weight:600;"><a href="#" class="subnet-link">${escapeHTML(s.name)} (${escapeHTML(s.subnet)}/${escapeHTML(s.mask)})</a></td>
                <td>${s.is_private ? 'Internal' : 'External'}</td>
                <td>${escapeHTML(s.description) || '-'}</td>
                <td>${renderSubnetTagBadges(s)}</td>
                <td>${escapeHTML(s.vrf) || '-'}</td>
                <td>${readOnly ? '-' : '<button class="action-btn edit-subnet-btn" title="Edit"><i class="fa-regular fa-pen-to-square"></i></button>'}</td>`;
            onClick(tr, '.subnet-link', () => loadView('subnet', { id: s.id }));
            onClick(tr, '.edit-subnet-btn', () => openSubnetModal(s));
        });

        group('ips', 'IP Addresses', ['IP Address', 'Subnet', 'Status', 'Hostname', 'MAC Address', 'Description', 'Tags', 'Last Seen', 'Actions'], data.ips, (tr, ip) => {
            tr.innerHTML = `
                <td style="font-weight:600;"><a href="#" class="ip-link">${escapeHTML(ip.ip)}</a></td>
                <td>${escapeHTML(ip.subnet_name)}</td>
                <td style="white-space:nowrap;">${ipBadge(ip)}</td>
                <td>${ipName(ip) || '-'}</td>
                <td style="font-family:monospace;">${escapeHTML(ip.mac) || '-'}</td>
                <td>${escapeHTML(ip.description) || '-'}</td>
                <td>${tagBadges(ip.tags) || '-'}</td>
                <td style="font-size:0.85rem;color:var(--text-secondary);">${escapeHTML(ip.last_seen) || '-'}</td>
                <td><button class="action-btn edit-ip-btn" title="${readOnly ? 'View' : 'Edit'}"><i class="${readOnly ? 'fa-regular fa-eye' : 'fa-regular fa-pen-to-square'}"></i></button></td>`;
            onClick(tr, '.ip-link', () => loadView('subnet', { id: ip.subnet_id }));
            onClick(tr, '.edit-ip-btn', () => openIpModal(ip));
        });

        group('devices', 'Devices', ['Device', 'Type', 'Rack', 'IP Address', 'Model', 'Tags'], data.devices, (tr, d) => {
            tr.innerHTML = `
                <td style="font-weight:600;"><a href="#" class="device-link">${escapeHTML(d.name)}</a></td>
                <td>${escapeHTML(d.type).replace('_', ' ')}</td>
                <td>${escapeHTML(d.rack_name) || '-'}</td>
                <td>${escapeHTML(d.ip) || '-'}</td>
                <td>${escapeHTML(d.model) || '-'}</td>
                <td>${tagBadges(d.tags) || '-'}</td>`;
            onClick(tr, '.device-link', async () => {
                if (d.rack_id) state.activeRackId = d.rack_id;
                await loadView('topology');
                await openDevicePanel(d.id);
            });
        });

        group('monitors', 'Monitoring', ['Name', 'Address', 'Status', 'Tags'], data.monitors, (tr, m) => {
            const badge = m.kind === 'domain' ? '-' : m.state === 'up' ? '<span class="badge badge-active">up</span>'
                : m.state === 'down' ? '<span class="badge badge-offline">down</span>' : '<span class="badge badge-free">not checked</span>';
            tr.innerHTML = `
                <td style="font-weight:600;"><a href="#" class="monitor-link">${escapeHTML(m.name)}</a></td>
                <td>${escapeHTML(m.target)}</td>
                <td>${badge}</td>
                <td>${tagBadges(m.tags) || '-'}</td>`;
            onClick(tr, '.monitor-link', () => loadView('monitors'));
        });

        if (!groups.children.length && !groups.dataset.dns) {
            groups.innerHTML = `<div class="panel vc-empty-search" style="padding:30px;text-align:center;color:var(--text-secondary);">${tag ? 'Nothing carries this tag yet.' : 'Nothing found.'}</div>`;
        }

        document.getElementById('btn-back-search').addEventListener('click', () => {
            if (dom.searchInput) dom.searchInput.value = '';
            loadView(tag ? 'tags' : 'dashboard');
        });
    } catch (err) {
        showToast('Search failed', 'error');
    }
}

// What DNS says about the text, like nslookup: the addresses of a name, or the
// name of an address. It comes after the inventory, DNS can be slow.
async function showDns(query, groups) {
    const q = query.trim().replace(/\.$/, '');
    if (!/^[\w.-]+\.[\w-]+$/.test(q)) return;
    let data;
    try {
        data = await (await fetch(`api.php?action=dns_lookup&q=${encodeURIComponent(q)}`)).json();
    } catch (err) {
        return;
    }
    if (data.status !== 'success' || !data.answers.length || !groups.isConnected) return;
    groups.querySelector('.vc-empty-search')?.remove();
    groups.dataset.dns = '1';
    const readOnly = state.userRole === 'readonly';
    const panel = document.createElement('div');
    panel.className = 'panel';
    panel.innerHTML = `
        <div class="panel-header"><h3 class="panel-title">DNS</h3></div>
        <div class="table-container">
            <table class="custom-table" id="search-dns-table">
                <thead><tr><th>Name</th><th>IP Address</th><th>Subnet</th><th>In ROOF</th></tr></thead>
                <tbody></tbody>
            </table>
        </div>`;
    const tbody = panel.querySelector('tbody');
    data.answers.forEach(a => {
        const tr = document.createElement('tr');
        const known = a.recorded ? (a.hostname ? escapeHTML(a.hostname) : 'recorded, no name') : a.subnet_id ? 'not recorded' : '-';
        tr.innerHTML = `
            <td style="font-weight:600;">${escapeHTML(a.name)}</td>
            <td>${escapeHTML(a.ip)}</td>
            <td>${a.subnet_id ? `<a href="#" class="subnet-link">${escapeHTML(a.subnet_name)}</a>` : 'none of your subnets'}</td>
            <td>${known}${a.subnet_id && !a.recorded && !readOnly ? ' <button class="btn btn-secondary btn-sm add-dns-btn"><i class="fa fa-plus"></i> Add</button>' : ''}</td>`;
        tr.querySelector('.subnet-link')?.addEventListener('click', (e) => {
            e.preventDefault();
            loadView('subnet', { id: a.subnet_id });
        });
        tr.querySelector('.add-dns-btn')?.addEventListener('click', () => {
            openIpModal({ ip: a.ip, subnet_id: a.subnet_id, status: 'free' });
            document.getElementById('ip-hostname').value = a.name;
        });
        tbody.appendChild(tr);
    });
    groups.prepend(panel);
}
