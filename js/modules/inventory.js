// Subnet inventory shared by the Overview table and the subnet switcher: the
// display order (locations, parents above children) and the row actions menu.
import { state } from './state.js';
import { escapeHTML } from './utils.js';
import { showToast } from './ui.js';
import { loadView } from './navigation.js';
import { openSubnetModal } from './modals.js';

const ipNumber = ip => String(ip).split('.').reduce((n, part) => n * 256 + Number(part), 0);

// Rows in display order: { subnet, depth } or { location } for a heading.
// Internal networks come first, then by address; children follow their parent.
// Headings appear only when at least one subnet has a location.
export function inventoryRows() {
    const byId = new Map(state.subnets.map(s => [String(s.id), s]));
    const sorted = [...state.subnets].sort((a, b) =>
        Number(b.is_private) - Number(a.is_private) || ipNumber(a.subnet) - ipNumber(b.subnet) || a.mask - b.mask);
    const roots = [];
    sorted.forEach(s => { s.children = []; });
    sorted.forEach(s => {
        const parent = byId.get(String(s.parent_id));
        (parent ? parent.children : roots).push(s);
    });

    const rows = [];
    const addTree = (s, depth) => {
        rows.push({ subnet: s, depth });
        s.children.forEach(child => addTree(child, depth + 1));
    };

    const locations = new Map(state.locations.map(l => [String(l.id), l]));
    const pathOf = id => {
        const names = [];
        for (let l = locations.get(String(id)); l && names.length < 10; l = locations.get(String(l.parent_id))) names.unshift(l.name);
        return names.join(' / ');
    };
    const groups = new Map();
    roots.forEach(s => {
        const path = pathOf(s.location_id);
        if (!groups.has(path)) groups.set(path, []);
        groups.get(path).push(s);
    });
    const useHeadings = [...groups.keys()].some(Boolean);
    [...groups.keys()].sort((a, b) => (!a - !b) || a.localeCompare(b)).forEach(path => {
        if (useHeadings) rows.push({ location: path || 'No location' });
        groups.get(path).forEach(s => addTree(s, 0));
    });
    return rows;
}

// ---------------------------------------------------------------------------
// Row actions: the "..." button and right-click open the same menu
// ---------------------------------------------------------------------------

let menu = null;

export function setupInventoryMenu() {
    document.addEventListener('contextmenu', (e) => {
        const row = e.target.closest('tr[data-subnet-id]');
        if (!row) { hideMenu(); return; }
        e.preventDefault();
        openSubnetMenu(e.clientX, e.clientY, row.dataset.subnetId);
    });
    document.addEventListener('click', hideMenu);
    window.addEventListener('blur', hideMenu);
    document.addEventListener('scroll', hideMenu, true);
    window.addEventListener('resize', hideMenu);
}

export function openSubnetMenu(x, y, id) {
    hideMenu();
    const subnet = state.subnets.find(s => String(s.id) === String(id));
    if (!subnet) return;
    const isAdmin = state.userRole === 'admin';
    const items = [
        { label: 'Open', icon: 'fa fa-arrow-up-right-from-square', run: () => loadView('subnet', { id: subnet.id }) },
        isAdmin ? { label: 'Scan now', icon: 'fa fa-satellite-dish', run: () => scanSubnet(subnet) } : null,
        isAdmin ? { label: 'Edit', icon: 'fa-regular fa-pen-to-square', run: () => openSubnetModal(subnet) } : null,
        isAdmin ? { label: 'Add child subnet', icon: 'fa fa-sitemap', run: () => addChild(subnet) } : null,
        isAdmin ? { label: 'Delete', icon: 'fa-regular fa-trash-can', danger: true, run: () => removeSubnet(subnet) } : null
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

async function removeSubnet(subnet) {
    if (!confirm(`Delete subnet ${subnet.name} (${subnet.subnet}/${subnet.mask}) and every address in it?`)) return;
    if (await api('delete_subnet', { id: subnet.id }, 'Subnet deleted')) loadView('dashboard');
}

// scan_subnet reads its target from the query string and answers when the scan
// is finished, so the start is announced here.
export async function scanSubnet(subnet) {
    showToast(`Scanning ${subnet.name}...`, 'info');
    const done = await api('scan_subnet', {}, 'Scan complete', `&subnet_id=${encodeURIComponent(subnet.id)}`);
    if (done && state.currentView === 'dashboard') loadView('dashboard');
}

async function api(action, payload, okMessage, query = '') {
    try {
        const res = await fetch(`api.php?action=${action}${query}`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
            body: JSON.stringify(payload)
        });
        const d = await res.json();
        if (d.status === 'success') {
            showToast(d.message || okMessage, 'success');
            return true;
        }
        showToast(d.message || 'Operation failed', 'error');
    } catch (err) {
        showToast('Operation failed', 'error');
    }
    return false;
}
