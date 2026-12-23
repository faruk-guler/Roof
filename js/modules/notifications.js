// Header notification centre (vCenter bell). The unread counter is derived on
// the server from the newest event id this browser has already seen, which is
// kept in localStorage so a reload does not reset it to "everything is new".
import { escapeHTML } from './utils.js';
import { loadView } from './navigation.js';

const READ_KEY = 'roof_notifications_read';

let lastReadId = Number(localStorage.getItem(READ_KEY) || 0);
let newestId = lastReadId;
let refreshTimer = null;
let wired = false;

// kind -> [icon, label]; used for the small glyph in front of each row.
const KIND_ICON = {
    task: 'fa-tasks',
    audit: 'fa-user-pen',
    alarm: 'fa-triangle-exclamation'
};

export function initNotifications() {
    const btn = document.getElementById('notif-btn');
    const menu = document.getElementById('notif-menu');
    if (!btn || !menu) return;
    // Runs again after every sign-in. A second set of listeners would open the
    // menu and close it in the same click.
    if (wired) { refreshNotifications(); return; }
    wired = true;

    btn.addEventListener('click', (e) => {
        e.stopPropagation();
        const willOpen = menu.style.display === 'none';
        closeOtherDropdowns(menu);
        menu.style.display = willOpen ? 'block' : 'none';
        if (willOpen) refreshNotifications();
    });

    document.addEventListener('click', (e) => {
        if (!menu.contains(e.target) && menu.style.display !== 'none') menu.style.display = 'none';
    });

    document.getElementById('notif-mark-read')?.addEventListener('click', markAllRead);
    document.getElementById('notif-view-all')?.addEventListener('click', (e) => {
        e.preventDefault();
        menu.style.display = 'none';
        loadView('activity');
    });

    refreshNotifications();
}

// SSE traffic can arrive several times a second during a scan; the bell only
// needs to settle once the burst is over.
export function bumpNotifications() {
    clearTimeout(refreshTimer);
    refreshTimer = setTimeout(() => refreshNotifications(), 1500);
}

async function refreshNotifications() {
    const menu = document.getElementById('notif-menu');
    if (!menu) return;
    try {
        const res = await fetch(`api.php?action=get_notifications&since=${encodeURIComponent(lastReadId)}`);
        const d = await res.json();
        if (d.status !== 'success') return;
        renderList(menu, d.events || []);
        renderBadge(d.unread || 0);
        newestId = d.newest || 0;
        // Opening the menu counts as reading it.
        if (menu.style.display !== 'none') markAllRead();
    } catch (err) {
        console.error('Notifications:', err);
    }
}

function renderBadge(unread) {
    const badge = document.getElementById('notif-count');
    if (!badge) return;
    if (unread > 0) {
        badge.textContent = unread > 99 ? '99+' : String(unread);
        badge.style.display = '';
    } else {
        badge.style.display = 'none';
    }
}

function renderList(menu, events) {
    const host = menu.querySelector('#notif-list');
    if (!host) return;
    if (!events.length) {
        host.innerHTML = '<div class="vc-empty"><i class="fa fa-bell-slash"></i> No events recorded yet</div>';
        return;
    }
    host.innerHTML = events.map(ev => {
        const icon = KIND_ICON[ev.kind] || 'fa-circle-dot';
        const sev = ev.severity === 'error' || ev.severity === 'warn' ? ` ${ev.severity}` : '';
        const who = ev.username ? ` &middot; ${escapeHTML(ev.username)}` : '';
        return `
            <div class="vc-notif-item${sev}">
                <i class="fa ${icon} vc-notif-icon"></i>
                <div class="vc-notif-body">
                    <div class="vc-notif-msg">${escapeHTML(ev.message || ev.action || '')}</div>
                    <div class="vc-notif-meta">${escapeHTML(ev.ts || '')}${who}</div>
                </div>
            </div>`;
    }).join('');
}

// id is only passed by the auto-read path; the toolbar button uses the newest
// id seen in the last fetch.
function markAllRead(id) {
    const target = (typeof id === 'number' && id > 0) ? id : newestId;
    if (target > lastReadId) {
        lastReadId = target;
        localStorage.setItem(READ_KEY, String(lastReadId));
    }
    renderBadge(0);
}

function closeOtherDropdowns(except) {
    document.querySelectorAll('.dropdown-menu').forEach(m => {
        if (m !== except) m.style.display = 'none';
    });
}
