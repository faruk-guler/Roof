import { state, dom } from './state.js';
import { escapeHTML } from './utils.js';
import { renderDashboard } from './dashboard.js';
import { renderSubnetDetail } from './subnets.js';
import { renderSettings } from './settings.js';
import { renderUsers } from './users.js';
import { renderAbout, renderTags } from './system.js';
import { renderSearch } from './search.js';
import { renderTopology } from './topology.js';
import { renderMap } from './map.js';
import { renderPorts } from './ports.js';
import { renderMonitors } from './monitors.js';
import { renderActivity } from './activity.js';
import { renderSessions } from './sessions.js';

export async function loadView(view, params = {}) {
    state.currentView = view;
    markNav(view);
    if(dom.contentArea) dom.contentArea.innerHTML = '<div style="display:flex;justify-content:center;padding:50px;"><i class="fa fa-spinner fa-spin fa-2x" style="color:var(--color-primary)"></i></div>';
    
    try {
        if (view === 'dashboard') {
            await renderDashboard();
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
            state.lastSearch = params; // forms opened from the results return here
            await renderSearch(params);
        } else if (view === 'tags') {
            await renderTags();
        } else if (view === 'topology') {
            await renderTopology();
        } else if (view === 'map') {
            await renderMap();
        } else if (view === 'ports') {
            await renderPorts(params.id);
        } else if (view === 'monitors') {
            await renderMonitors();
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

// Highlights the current page. A subnet belongs to the Overview, the
// ports of a switch to Monitoring; the search results belong to no entry. Read-only accounts do not see the admin pages.
function markNav(view) {
    const page = { subnet: 'dashboard', ports: 'monitors' }[view] || view;
    document.querySelectorAll('#main-nav [data-view]').forEach(a => {
        if (a.dataset.view === page) a.setAttribute('aria-current', 'page');
        else a.removeAttribute('aria-current');
    });
    document.getElementById('nav-admin').hidden = state.userRole !== 'admin';
}

// Breadcrumb for the views that do not build a header of their own. The
// Overview is the root, so it has none.
const CRUMB_LABELS = {
    topology: 'Racks & Cabling',
    map: 'Network Map',
    monitors: 'Monitoring',
    tags: 'Tags',
    settings: 'Settings',
    search: 'Search Results',
    about: 'About'
};

function injectCrumb(view) {
    const label = CRUMB_LABELS[view];
    if (!dom.contentArea || !label || dom.contentArea.querySelector('.vc-crumb')) return;

    const bar = document.createElement('div');
    bar.className = 'vc-crumb';
    bar.innerHTML = `<a data-crumb-root>Overview</a> / <b>${escapeHTML(label)}</b>`;
    dom.contentArea.insertBefore(bar, dom.contentArea.firstChild);
}

export async function fetchTags() {
    try {
        const res = await fetch('api.php?action=get_tags');
        const data = await res.json();
        if (data.status === 'success') state.tagsData = data.tags;
    } catch(e) { console.error(e); }
}

async function fetchLocations() {
    try {
        const res = await fetch('api.php?action=get_topology_tree');
        const data = await res.json();
        if (data.status === 'success') state.locations = data.locations || [];
    } catch(e) { console.error(e); }
}

// Subnets, locations and tags feed the Overview table, the subnet switcher and
// the select boxes of the forms.
export async function loadInventory() {
    const subnets = fetch('api.php?action=get_subnets').then(res => res.json());
    await Promise.all([fetchTags(), fetchLocations()]);
    const data = await subnets;
    if (data.status === 'success') state.subnets = data.subnets;
}

export function setupNavigationListeners() {
    // Every breadcrumb starts with a link back to the Overview.
    document.addEventListener('click', (e) => {
        if (!e.target.closest('[data-crumb-root]')) return;
        state.activeSubnetId = null;
        loadView('dashboard');
    });

    const brandLogoLink = document.querySelector('.brand-logo');
    if (brandLogoLink) {
        brandLogoLink.addEventListener('click', (e) => {
            e.preventDefault();
            state.activeSubnetId = null;
            loadView('dashboard');
        });
    }

    const nav = document.getElementById('main-nav');
    const menuBtn = document.getElementById('vc-menu-btn');
    const openDrawer = (open) => {
        nav.classList.toggle('open', open);
        menuBtn.setAttribute('aria-expanded', String(open));
    };
    nav.querySelectorAll('[data-view]').forEach(a => a.addEventListener('click', (e) => {
        e.preventDefault();
        openDrawer(false);
        state.activeSubnetId = null;
        loadView(a.dataset.view);
    }));
    menuBtn.addEventListener('click', () => openDrawer(!nav.classList.contains('open')));
    document.addEventListener('click', (e) => {
        if (!nav.contains(e.target) && !menuBtn.contains(e.target)) openDrawer(false);
    });

    // Collapsed: icons only, remembered per browser
    const NAV_KEY = 'roof_nav_collapsed';
    const collapseBtn = document.getElementById('nav-collapse');
    const setCollapsed = (collapsed) => {
        nav.classList.toggle('collapsed', collapsed);
        collapseBtn.title = collapsed ? 'Expand menu' : 'Collapse menu';
        collapseBtn.querySelector('i').className = `fa ${collapsed ? 'fa-angles-right' : 'fa-angles-left'} fa-fw`;
    };
    setCollapsed(localStorage.getItem(NAV_KEY) === '1');
    collapseBtn.addEventListener('click', () => {
        const collapsed = !nav.classList.contains('collapsed');
        localStorage.setItem(NAV_KEY, collapsed ? '1' : '0');
        setCollapsed(collapsed);
    });

    document.addEventListener('click', (e) => {
        const badge = e.target.closest('.tag-badge-clickable, [data-show-tag]');
        if (badge) {
            e.preventDefault();
            const tagName = badge.dataset.tagName || badge.dataset.showTag;
            if (tagName) {
                state.activeSubnetId = null;
                loadView('search', { tag: tagName });
            }
        }
    });
}
