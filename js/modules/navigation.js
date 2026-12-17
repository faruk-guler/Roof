import { state, dom } from './state.js';
import { escapeHTML, renderTagBadge } from './utils.js';
import { renderDashboard } from './dashboard.js';
import { renderSubnetDetail } from './subnets.js';
import { renderSettings } from './settings.js';
import { renderUsers } from './users.js';
import { renderAbout, renderTags } from './system.js';
import { renderSearch } from './search.js';
import { renderExternalIPs } from './external_ips.js';
import { renderTopology } from './topology.js';
import { renderActivity } from './activity.js';
import { renderSessions } from './sessions.js';

export async function loadView(view, params = {}) {
    state.currentView = view;
    if(dom.contentArea) dom.contentArea.innerHTML = '<div style="display:flex;justify-content:center;padding:50px;"><i class="fa fa-spinner fa-spin fa-2x" style="color:var(--color-primary)"></i></div>';
    
    try {
        if (view === 'dashboard') {
            await renderDashboard();
        } else if (view === 'external-ips') {
            await renderExternalIPs();
        } else if (view === 'subnet') {
            state.activeSubnetId = params.id;
            await renderSubnetDetail(params.id);
        } else if (view === 'settings') {
            await renderSettings();
        } else if (view === 'users') {
            await renderUsers();
        } else if (view === 'about') {
            await renderAbout();
        } else if (view === 'search') {
            await renderSearch(params.query);
        } else if (view === 'tags') {
            await renderTags();
        } else if (view === 'topology') {
            await renderTopology();
        } else if (view === 'activity') {
            await renderActivity();
        } else if (view === 'sessions') {
            await renderSessions();
        }
        injectCrumb(view);
    } catch (err) {
        console.error('Error rendering view:', err);
        if(dom.contentArea) {
            dom.contentArea.innerHTML = `<div style="padding:40px;text-align:center;color:var(--color-offline);">
                <h3><i class="fa fa-exclamation-triangle"></i> View Render Error</h3>
                <p style="color:var(--text-muted);margin-top:10px;">${escapeHTML(err.message || 'An error occurred while loading this section.')}</p>
                <button class="btn btn-secondary" style="margin-top:15px;" onclick="location.reload()"><i class="fa fa-sync"></i> Refresh Page</button>
            </div>`;
        }
    }
}

// Breadcrumb labels for the views that do not build an object header of their
// own. Group names mirror the inventory panel groups so the trail matches what
// the user clicked. Views listed here are skipped when they already rendered a
// .vc-crumb (Users & Roles, Audit Log, Sessions) and the subnet pane builds its
// own hierarchical trail, so nothing is ever injected twice.
const CRUMB_LABELS = {
    dashboard: ['System', 'Overview'],
    topology: ['Topology', 'Racks & Cabling'],
    tags: ['Management', 'Tags'],
    'external-ips': ['Management', 'External IPs'],
    settings: ['Administration', 'Settings'],
    search: ['Inventory', 'Search Results'],
    about: ['Inventory', 'About']
};

function injectCrumb(view) {
    if (!dom.contentArea || view === 'subnet') return;
    if (dom.contentArea.querySelector('.vc-crumb')) return;
    const parts = CRUMB_LABELS[view];
    if (!parts) return;

    const bar = document.createElement('div');
    bar.className = 'vc-crumb';
    bar.innerHTML = `<a data-crumb-root>Inventory</a> / ${escapeHTML(parts[0])} / <b>${escapeHTML(parts[1])}</b>`;
    bar.querySelector('a[data-crumb-root]')?.addEventListener('click', () => {
        document.querySelectorAll('.sidebar .nav-link').forEach(l => l.classList.remove('active'));
        state.activeSubnetId = null;
        loadView('dashboard');
    });
    dom.contentArea.insertBefore(bar, dom.contentArea.firstChild);
}

export async function fetchTags() {
    try {
        const res = await fetch('api.php?action=get_tags');
        const data = await res.json();
        if (data.status === 'success') state.tagsData = data.tags;
    } catch(e) { console.error(e); }
}

export async function fetchLocations() {
    try {
        const res = await fetch('api.php?action=get_topology_tree');
        const data = await res.json();
        if (data.status === 'success') state.locations = data.locations || [];
    } catch(e) { console.error(e); }
}

export async function loadSubnetsSidebar() {
    try {
        await fetchTags();
        await fetchLocations();
        const res = await fetch('api.php?action=get_subnets');
        const data = await res.json();
        if (data.status === 'success') {
            state.subnets = data.subnets;
            const privateMenu = document.getElementById('sidebar-private-subnets-menu');
            const publicMenu = document.getElementById('sidebar-public-subnets-menu');
            if (!privateMenu && !publicMenu) return;
            
            if (privateMenu) privateMenu.innerHTML = '<ul class="nav-menu" id="private-subnets-tree-root"></ul>';
            if (publicMenu) publicMenu.innerHTML = '<ul class="nav-menu" id="public-subnets-tree-root"></ul>';

            const privateRoot = document.getElementById('private-subnets-tree-root');
            const publicRoot = document.getElementById('public-subnets-tree-root');
            
            const subnetMap = {};
            state.subnets.forEach(s => {
                s.children = [];
                subnetMap[s.id] = s;
            });
            
            const privateTree = [];
            const publicTree = [];
            
            state.subnets.forEach(s => {
                if (s.parent_id && subnetMap[s.parent_id]) {
                    subnetMap[s.parent_id].children.push(s);
                } else {
                    if (s.is_private) {
                        privateTree.push(s);
                    } else {
                        publicTree.push(s);
                    }
                }
            });
            
            state.subnetsTree = [...privateTree, ...publicTree];
            
            function renderTree(nodeList, parentUl, depth = 0) {
                if (!parentUl) return;
                if (nodeList.length === 0) {
                    parentUl.innerHTML = '<li class="vc-empty-td" style="padding:12px 8px;">No items to display</li>';
                    return;
                }
                nodeList.forEach(s => {
                    const li = document.createElement('li');
                    const hasChildren = s.children && s.children.length > 0;
                    const indent = depth > 0 ? ` vc-l${Math.min(depth, 3)}` : '';

                    // vCenter inventory tree: caret + node icon + label, indented per depth
                    const toggleHtml = `<span class="folder-toggle"${hasChildren ? '' : ' style="visibility:hidden;"'}><i class="fa fa-caret-right"></i></span>`;

                    // Inline health dot: red when the last scan found offline
                    // addresses, so trouble is visible without opening the subnet.
                    const statusDot = Number(s.offline_ips) > 0
                        ? '<span class="vc-dot off" title="Offline addresses detected"></span>' : '';

                    li.innerHTML = `
                        <a class="nav-link${indent} ${state.activeSubnetId == s.id ? 'active' : ''}" data-subnet-id="${s.id}" title="${escapeHTML(s.name)} (${escapeHTML(s.subnet)}/${escapeHTML(s.mask)})">
                            ${toggleHtml}
                            <i class="ni ${hasChildren ? 'g' : ''} fa ${hasChildren ? 'fa-folder-tree' : 'fa-sitemap'}"></i>
                            ${statusDot}
                            <span class="tlabel">${escapeHTML(s.name)} <small style="opacity:0.7;">(${escapeHTML(s.subnet)}/${escapeHTML(s.mask)})</small></span>
                        </a>
                    `;
                    
                    const a = li.querySelector('a');
                    
                    if (hasChildren) {
                        const toggleBtn = li.querySelector('.folder-toggle');
                        toggleBtn.addEventListener('click', (e) => {
                            e.preventDefault();
                            e.stopPropagation();
                            toggleBtn.classList.toggle('open');
                            const childUl = li.querySelector('.nested-nav');
                            if(childUl) childUl.classList.toggle('open');
                            const caret = toggleBtn.querySelector('i');
                            if(caret) caret.className = toggleBtn.classList.contains('open') ? 'fa fa-caret-down' : 'fa fa-caret-right';
                        });
                    }
                    
                    a.addEventListener('click', (e) => {
                        if (e.target.closest('.folder-toggle')) return; 
                        e.preventDefault();
                        document.querySelectorAll('.sidebar .nav-link').forEach(l => l.classList.remove('active'));
                        a.classList.add('active');
                        loadView('subnet', { id: s.id });
                    });
                    
                    parentUl.appendChild(li);
                    
                    if (hasChildren) {
                        const childUl = document.createElement('ul');
                        childUl.className = 'nested-nav';
                        
                        const checkActive = (nodes) => {
                            for(let n of nodes) {
                                if(n.id == state.activeSubnetId) return true;
                                if(n.children && checkActive(n.children)) return true;
                            }
                            return false;
                        };
                        if (checkActive(s.children)) {
                            childUl.classList.add('open');
                            const toggleBtn = li.querySelector('.folder-toggle');
                            toggleBtn.classList.add('open');
                            const caret = toggleBtn.querySelector('i');
                            if(caret) caret.className = 'fa fa-caret-down';
                        }
                        
                        li.appendChild(childUl);
                        renderTree(s.children, childUl, depth + 1);
                    }
                });
            }
            
            // Site/Location layer: folders only appear once a location exists and
            // at least one subnet of this group is assigned to it, so databases
            // without locations keep the exact same flat tree as before.
            function renderGroup(nodeList, parentUl) {
                if (!parentUl) return;
                const useLocations = state.locations.length > 0 && nodeList.some(s => s.location_id);
                if (!useLocations) { renderTree(nodeList, parentUl); return; }

                const known = new Set(state.locations.map(l => Number(l.id)));
                const buckets = new Map();
                const unassigned = [];
                nodeList.forEach(s => {
                    const lid = s.location_id ? Number(s.location_id) : 0;
                    if (lid && known.has(lid)) {
                        if (!buckets.has(lid)) buckets.set(lid, []);
                        buckets.get(lid).push(s);
                    } else {
                        unassigned.push(s);
                    }
                });

                // Locations in hierarchy order (site before its floors/rooms).
                // Empty ones are skipped so topology-only sites add no noise here.
                const ordered = [];
                const walkLocations = (pid, depth) => {
                    if (depth > 6) return;
                    state.locations
                        .filter(l => (l.parent_id ? Number(l.parent_id) : 0) === pid)
                        .forEach(l => { ordered.push({ loc: l, depth }); walkLocations(Number(l.id), depth + 1); });
                };
                walkLocations(0, 0);

                ordered.forEach(({ loc, depth }) => {
                    const list = buckets.get(Number(loc.id));
                    if (!list || !list.length) return;
                    parentUl.appendChild(locationNode(loc.name, loc.type === 'site' ? 'fa-regular fa-building' : 'fa-regular fa-folder', list, depth));
                });
                if (unassigned.length) {
                    parentUl.appendChild(locationNode('Unassigned', 'fa-regular fa-circle-question', unassigned, 0));
                }
            }

            // A location row is a folder, never an object: clicking it only folds.
            function locationNode(name, icon, subnets, depth) {
                const li = document.createElement('li');
                const indent = depth > 0 ? ` vc-l${Math.min(depth, 3)}` : '';
                li.innerHTML = `
                    <a class="nav-link vc-loc${indent}" title="${escapeHTML(name)}">
                        <span class="folder-toggle open"><i class="fa fa-caret-down"></i></span>
                        <i class="ni g fa ${icon}"></i>
                        <span class="tlabel">${escapeHTML(name)} <small style="opacity:0.7;">(${subnets.length})</small></span>
                    </a>
                `;
                const childUl = document.createElement('ul');
                childUl.className = 'nested-nav open';
                li.appendChild(childUl);
                renderTree(subnets, childUl, 1);

                li.querySelector('a').addEventListener('click', (e) => {
                    e.preventDefault();
                    childUl.classList.toggle('open');
                    const toggle = li.querySelector('.folder-toggle');
                    toggle.classList.toggle('open', childUl.classList.contains('open'));
                    const caret = toggle.querySelector('i');
                    if (caret) caret.className = childUl.classList.contains('open') ? 'fa fa-caret-down' : 'fa fa-caret-right';
                });
                return li;
            }

            if (privateRoot) renderGroup(privateTree, privateRoot);
            if (publicRoot) renderGroup(publicTree, publicRoot);
            renderSideMode();
        }
    } catch (err) {
        console.error(err);
    }
}

// Inventory type tabs (the vSphere icon row above the tree). 'all' keeps the
// grouped site/location/subnet tree; the other tabs render a flat list of that
// object type into #side-flat-root and hide the grouped sections.
export function initSideTabs() {
    const tabs = document.getElementById('sidebar-tabs');
    if (!tabs) return;
    tabs.querySelectorAll('button').forEach(b => {
        b.addEventListener('click', () => {
            state.sideTab = b.dataset.stab;
            tabs.querySelectorAll('button').forEach(x => x.classList.toggle('on', x === b));
            renderSideMode();
        });
    });
    renderSideMode();
}

function renderSideMode() {
    const flat = document.getElementById('side-flat-root');
    const tree = document.querySelector('.side-tree');
    if (!flat || !tree) return;
    const mode = state.sideTab || 'all';
    [...tree.children].forEach(ch => {
        if (ch === flat) return;
        if (ch.dataset.origDisplay === undefined) ch.dataset.origDisplay = ch.style.display;
        ch.style.display = mode === 'all' ? ch.dataset.origDisplay : 'none';
    });
    if (mode === 'all') { flat.style.display = 'none'; flat.innerHTML = ''; return; }
    flat.style.display = '';
    flat.innerHTML = '';

    const rows = [];
    if (mode === 'subnets') {
        (state.subnets || []).forEach(s => rows.push({
            icon: 'fa fa-sitemap',
            label: `${s.name} (${s.subnet}/${s.mask})`,
            view: 'subnet', params: { id: s.id },
            active: state.activeSubnetId == s.id
        }));
    } else if (mode === 'locations') {
        (state.locations || []).forEach(l => rows.push({
            icon: 'fa-regular fa-building',
            label: l.name,
            view: 'topology', params: {}
        }));
    } else if (mode === 'tags') {
        (state.tagsData || []).forEach(t => {
            const name = typeof t === 'string' ? t : (t.name || t.tag || '');
            if (name) rows.push({ icon: 'fa fa-tags', label: name, view: 'search', params: { query: name } });
        });
    }

    if (rows.length === 0) {
        flat.innerHTML = '<li class="vc-empty-td">No items to display</li>';
        return;
    }
    rows.forEach(r => {
        const li = document.createElement('li');
        li.innerHTML = `<a class="nav-link${r.active ? ' active' : ''}" title="${escapeHTML(r.label)}">
            <i class="ni g ${r.icon}"></i><span class="tlabel">${escapeHTML(r.label)}</span>
        </a>`;
        li.querySelector('a').addEventListener('click', (e) => {
            e.preventDefault();
            loadView(r.view, r.params);
        });
        flat.appendChild(li);
    });
}

export function setupNavigationListeners() {
    initSideTabs();

    // Inventory panel collapse (vCenter-style), persisted across sessions
    const COLLAPSE_KEY = 'iproof_sidebar_collapsed';
    const applySidebarState = (collapsed) => {
        document.body.classList.toggle('sidebar-collapsed', collapsed);
        const icon = document.querySelector('#sidebar-collapse-btn i');
        if (icon) icon.className = collapsed ? 'fa fa-angles-right' : 'fa fa-angles-left';
    };
    applySidebarState(localStorage.getItem(COLLAPSE_KEY) === '1');

    const toggleSidebar = () => {
        const collapsed = !document.body.classList.contains('sidebar-collapsed');
        localStorage.setItem(COLLAPSE_KEY, collapsed ? '1' : '0');
        applySidebarState(collapsed);
    };
    document.getElementById('sidebar-toggle-btn')?.addEventListener('click', toggleSidebar);
    document.getElementById('sidebar-collapse-btn')?.addEventListener('click', toggleSidebar);

    const brandLogoLink = document.querySelector('.brand-logo');
    if (brandLogoLink) {
        brandLogoLink.addEventListener('click', (e) => {
            e.preventDefault();
            document.querySelectorAll('.sidebar .nav-link').forEach(l => l.classList.remove('active'));
            state.activeSubnetId = null;
            loadView('dashboard');
        });
    }

    // vSphere "Menu ⌄" dropdown in the top bar (replaces the old hamburger):
    // main views + the inventory panel toggle live here.
    const menuBtn = document.getElementById('vc-menu-btn');
    const menuDrop = document.getElementById('vc-menu-drop');
    if (menuBtn && menuDrop) {
        menuBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            // Role check on open: readonly accounts never see admin entries.
            // 'block' (not '') so the inline display of visible items survives.
            menuDrop.querySelectorAll('[data-admin-only]').forEach(el => {
                el.style.display = (state.userRole === 'readonly') ? 'none' : 'block';
            });
            menuDrop.style.display = menuDrop.style.display === 'none' ? '' : 'none';
        });
        document.addEventListener('click', (e) => {
            if (!menuDrop.contains(e.target)) menuDrop.style.display = 'none';
        });
        menuDrop.querySelectorAll('[data-view]').forEach(a => {
            a.addEventListener('click', (e) => {
                e.preventDefault();
                menuDrop.style.display = 'none';
                document.querySelectorAll('.sidebar .nav-link').forEach(l => l.classList.remove('active'));
                state.activeSubnetId = null;
                loadView(a.dataset.view);
            });
        });
        document.getElementById('vc-menu-sidebar')?.addEventListener('click', (e) => {
            e.preventDefault();
            menuDrop.style.display = 'none';
            toggleSidebar();
        });
    }

    document.addEventListener('click', (e) => {
        const badge = e.target.closest('.tag-badge-clickable');
        if (badge) {
            e.preventDefault();
            const tagName = badge.getAttribute('data-tag-name');
            if (tagName) {
                document.querySelectorAll('.sidebar .nav-link').forEach(l => l.classList.remove('active'));
                state.activeSubnetId = null;
                loadView('search', { query: tagName });
            }
        }
    });
}
