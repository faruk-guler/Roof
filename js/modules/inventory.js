// Inventory panel extras: the filter box under the panel head and the
// right-click context menu on subnet rows. Kept out of navigation.js so the tree
// renderer stays focused on building nodes, and to avoid an import cycle with
// modals.js (which already imports navigation.js).
import { state } from './state.js';
import { escapeHTML } from './utils.js';
import { showToast } from './ui.js';
import { loadView, loadSubnetsSidebar } from './navigation.js';
import { openSubnetModal } from './modals.js';
import { downloadCsv } from './tableui.js';

let menu = null;

export function setupInventoryExtras() {
    setupFilter();
    setupContextMenu();
}

// Filter hides non-matching rows; a folder stays visible when any of its
// descendants matches, and folders are forced open while a query is active so a
// match nested two levels down is still reachable.
function setupFilter() {
    const box = document.getElementById('sidebar-filter');
    if (!box) return;
    box.addEventListener('input', () => {
        const q = box.value.trim().toLowerCase();
        const items = Array.from(document.querySelectorAll('.side-tree li'));
        const hit = new Map();
        items.forEach(li => {
            const link = li.querySelector(':scope > a');
            hit.set(li, !q || (link ? link.textContent.toLowerCase().includes(q) : false));
        });
        items.forEach(li => {
            const visible = hit.get(li) || Array.from(li.querySelectorAll('li')).some(child => hit.get(child));
            li.style.display = visible ? '' : 'none';
            if (q && visible) li.querySelectorAll('.nested-nav').forEach(n => n.classList.add('open'));
        });
    });
}

function setupContextMenu() {
    document.addEventListener('contextmenu', (e) => {
        const link = e.target.closest('.side-tree a[data-subnet-id]');
        if (!link) { hideMenu(); return; }
        e.preventDefault();
        const subnet = (state.subnets || []).find(s => String(s.id) === String(link.dataset.subnetId));
        if (subnet) openMenu(e.clientX, e.clientY, subnet);
    });
    document.addEventListener('click', hideMenu);
    window.addEventListener('blur', hideMenu);
    document.addEventListener('scroll', hideMenu, true);
    window.addEventListener('resize', hideMenu);
}

function openMenu(x, y, subnet) {
    hideMenu();
    const isAdmin = state.userRole === 'admin';
    const items = [
        { label: 'Open', icon: 'fa fa-arrow-up-right-from-square', run: () => {
            document.querySelectorAll('.sidebar .nav-link').forEach(l => l.classList.remove('active'));
            document.querySelector(`.side-tree a[data-subnet-id="${subnet.id}"]`)?.classList.add('active');
            loadView('subnet', { id: subnet.id });
        } },
        isAdmin ? { label: 'Scan now', icon: 'fa fa-satellite-dish', run: () => api('scan_subnet', { id: subnet.id }, 'Scan started') } : null,
        isAdmin ? { label: 'Add child subnet', icon: 'fa fa-sitemap', run: () => addChild(subnet) } : null,
        { label: 'Export CSV', icon: 'fa fa-file-csv', run: () => exportSubnet(subnet) },
        isAdmin ? { label: 'Delete', icon: 'fa-regular fa-trash-can', danger: true, run: () => remove(subnet) } : null
    ].filter(Boolean);

    menu = document.createElement('div');
    menu.className = 'vc-ctxmenu';
    menu.innerHTML = `<div class="vc-ctxmenu-head">${escapeHTML(subnet.name)} <small>${escapeHTML(subnet.subnet)}/${escapeHTML(subnet.mask)}</small></div>`;
    items.forEach(it => {
        const b = document.createElement('button');
        b.className = 'vc-ctxmenu-item' + (it.danger ? ' danger' : '');
        b.innerHTML = `<i class="${it.icon}"></i> ${escapeHTML(it.label)}`;
        b.addEventListener('click', (e) => { e.stopPropagation(); hideMenu(); it.run(); });
        menu.appendChild(b);
    });
    document.body.appendChild(menu);

    // Clamp to the viewport so the menu never opens off-screen.
    const r = menu.getBoundingClientRect();
    menu.style.left = `${Math.max(4, Math.min(x, window.innerWidth - r.width - 8))}px`;
    menu.style.top = `${Math.max(4, Math.min(y, window.innerHeight - r.height - 8))}px`;
}

function hideMenu() {
    if (menu) { menu.remove(); menu = null; }
}

// The shared Add Subnet modal already handles the master-subnet select, so a
// child is created by opening it with the parent pre-selected.
function addChild(subnet) {
    openSubnetModal(null);
    const parent = document.getElementById('sub-parent');
    if (parent) parent.value = String(subnet.id);
}

async function exportSubnet(subnet) {
    try {
        const res = await fetch(`api.php?action=get_ips&subnet_id=${encodeURIComponent(subnet.id)}`);
        const d = await res.json();
        if (d.status !== 'success') { showToast(d.message || 'Could not export', 'error'); return; }
        const rows = (d.ips || []).filter(ip => ip.id);
        if (!rows.length) { showToast('No stored addresses to export', 'error'); return; }
        downloadCsv(`${subnet.name || 'subnet'}_${subnet.subnet}-${subnet.mask}.csv`,
            ['IP Address', 'Status', 'Hostname', 'MAC Address', 'Description'],
            rows.map(ip => [ip.ip, ip.status, ip.hostname || '', ip.mac || '', ip.description || '']));
    } catch (err) {
        showToast('Export failed', 'error');
    }
}

async function remove(subnet) {
    if (!confirm(`Delete subnet ${subnet.name} (${subnet.subnet}/${subnet.mask}) and every address in it?`)) return;
    if (await api('delete_subnet', { id: subnet.id }, 'Subnet deleted')) {
        if (state.activeSubnetId == subnet.id) state.activeSubnetId = null;
        loadSubnetsSidebar();
        if (state.currentView === 'subnet') loadView('dashboard');
    }
}

async function api(action, payload, okMessage) {
    try {
        const res = await fetch(`api.php?action=${action}`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
            body: JSON.stringify(payload)
        });
        const d = await res.json();
        if (d.status === 'success') {
            showToast(d.message || okMessage, 'success');
            // The scan answer arrives before the poller writes its results.
            if (action === 'scan_subnet') setTimeout(() => loadSubnetsSidebar(), 1200);
            return true;
        }
        showToast(d.message || 'Operation failed', 'error');
    } catch (err) {
        showToast('Operation failed', 'error');
    }
    return false;
}
