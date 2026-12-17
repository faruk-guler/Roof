import { state, dom } from './state.js';
import { escapeHTML } from './utils.js';
import { showToast, openModal, closeModal } from './ui.js';
import { loadView } from './navigation.js';
import { slicePage, pagerHtml, wirePager, downloadCsv, PAGE_SIZE } from './tableui.js';

// Access Control (RBAC) view — separate from Application Settings.
// Backend: api.php actions get_users / add_user / update_user / delete_user
// (all admin-only, guarded server-side in internal/api/users.go).

// #user-form lives in index.html (static markup), so its submit handler must
// be bound once; renderUsers() may run many times per session.
let userFormBound = false;

// Account list paging + the last loaded rows (used by the CSV export button).
let userOffset = 0;
let lastUsers = [];

export async function renderUsers() {
    if (state.userRole !== 'admin') {
        dom.contentArea.innerHTML = `
            <div class="animate-fade-in" style="padding:60px 20px;text-align:center;">
                <i class="fa fa-lock fa-2x" style="color:var(--text-muted);"></i>
                <h3 style="margin-top:14px;color:var(--text-primary);">Access Control is restricted</h3>
                <p style="color:var(--text-secondary);font-size:0.9rem;margin-top:6px;">You are signed in with a Read-Only account. A Root account is required to manage users and roles.</p>
            </div>
        `;
        return;
    }

    dom.contentArea.innerHTML = `
        <div class="animate-fade-in">
            <div class="vc-crumb"><a data-crumb-root>Inventory</a> / Administration / <b>Users &amp; Roles</b></div>

            <div class="vc-objhead">
                <div>
                    <h2>Access Control</h2>
                    <div class="vc-sub">Local accounts and their roles. Root has full access, Read-Only can browse but not change anything.</div>
                </div>
                <span class="vc-pill info" id="users-pill-root">Root: &ndash;</span>
                <span class="vc-pill res" id="users-pill-readonly">Read-Only: &ndash;</span>
                <div class="vc-obj-actions">
                    <button class="btn btn-secondary" id="btn-refresh-users"><i class="fa fa-rotate"></i> Refresh</button>
                    <button class="btn" id="btn-add-user"><i class="fa fa-user-plus"></i> Add User</button>
                </div>
            </div>

            <div class="ct-table-card" style="margin-top:18px;">
                <div class="vc-toolbar">
                    <span class="vc-toolbar-label">Accounts</span>
                    <span class="vc-toolbar-sel" id="users-count">&ndash;</span>
                    <button class="btn btn-secondary" id="btn-export-users" title="Export accounts as CSV"><i class="fa fa-file-csv"></i> Export</button>
                </div>
                <table class="custom-table">
                    <thead>
                        <tr>
                            <th style="width:220px;">Username</th>
                            <th style="width:160px;">Role</th>
                            <th>Created</th>
                            <th style="width:120px;">Actions</th>
                        </tr>
                    </thead>
                    <tbody id="users-tbody">
                        <tr><td colspan="4" style="text-align:center;padding:20px;"><i class="fa fa-spinner fa-spin"></i> Loading users...</td></tr>
                    </tbody>
                </table>
                <div id="users-pager"></div>
            </div>
        </div>
    `;

    const crumbRoot = dom.contentArea.querySelector('.vc-crumb a[data-crumb-root]');
    if (crumbRoot) crumbRoot.addEventListener('click', () => {
        document.querySelectorAll('.sidebar .nav-link').forEach(l => l.classList.remove('active'));
        state.activeSubnetId = null;
        loadView('dashboard');
    });

    document.getElementById('btn-refresh-users')?.addEventListener('click', () => loadUsersTable());
    document.getElementById('btn-add-user')?.addEventListener('click', () => openUserModal(null));
    document.getElementById('btn-export-users')?.addEventListener('click', () => {
        downloadCsv('roof_users.csv', ['Username', 'Role', 'Created'],
            lastUsers.map(u => [u.username, u.role === 'admin' ? 'Root' : 'Read-Only', u.created_at]));
    });

    const userForm = document.getElementById('user-form');
    if (userForm && !userFormBound) {
        userFormBound = true;
        userForm.addEventListener('submit', async (e) => {
            e.preventDefault();
            const id = document.getElementById('user-id').value;
            const payload = {
                username: document.getElementById('user-name-input').value.trim(),
                password: document.getElementById('user-pass-input').value,
                role: document.getElementById('user-role-input').value
            };
            if (payload.password && payload.password.length < 6) {
                showToast('Password must be at least 6 characters', 'error');
                return;
            }
            if (id) payload.id = parseInt(id);
            try {
                const res = await fetch(`api.php?action=${id ? 'update_user' : 'add_user'}`, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
                    body: JSON.stringify(payload)
                });
                const d = await res.json();
                if (d.status === 'success') {
                    showToast(d.message, 'success');
                    closeModal(dom.userModal);
                    loadUsersTable();
                } else {
                    showToast(d.message, 'error');
                }
            } catch (err) {
                showToast('Operation failed', 'error');
            }
        });
    }

    await loadUsersTable();
}

// The pager only appears once there is more than one page of accounts.
function renderUsersPager(total, offset) {
    const host = document.getElementById('users-pager');
    if (!host) return;
    host.innerHTML = total > PAGE_SIZE ? pagerHtml(total, offset, PAGE_SIZE) : '';
    wirePager(host, offset, PAGE_SIZE, total, next => {
        userOffset = next;
        loadUsersTable();
    });
}

async function loadUsersTable() {
    const tbody = document.getElementById('users-tbody');
    if (!tbody) return;
    try {
        const res = await fetch('api.php?action=get_users');
        const data = await res.json();
        if (data.status !== 'success') {
            tbody.innerHTML = `<tr><td colspan="4" style="text-align:center;padding:20px;">${escapeHTML(data.message || 'Could not load users')}</td></tr>`;
            return;
        }
        const users = data.users || [];
        lastUsers = users;
        updateRolePills(users);
        const countEl = document.getElementById('users-count');
        if (countEl) countEl.textContent = `${users.length} account${users.length === 1 ? '' : 's'}`;
        const page = slicePage(users, userOffset, PAGE_SIZE);
        userOffset = page.offset;
        renderUsersPager(page.total, page.offset);
        if (users.length === 0) {
            tbody.innerHTML = '<tr><td colspan="4" style="text-align:center;padding:20px;">No users found.</td></tr>';
            return;
        }
        tbody.innerHTML = page.rows.map(u => `
            <tr>
                <td><strong>${escapeHTML(u.username)}</strong></td>
                <td>${u.role === 'admin' ? '<span style="color:var(--color-primary);font-weight:600;">Root</span>' : '<span style="color:var(--text-secondary);">Read-Only</span>'}</td>
                <td style="color:var(--text-muted);font-size:0.85rem;">${escapeHTML(u.created_at || '-')}</td>
                <td style="white-space:nowrap;text-align:right;">
                    <button class="action-btn btn-edit-user" data-id="${u.id}" title="Edit role / reset password"><i class="fa-regular fa-pen-to-square"></i></button>
                    <button class="action-btn btn-del-user" data-id="${u.id}" style="color:var(--color-offline);" title="Delete user"><i class="fa-regular fa-trash-can"></i></button>
                </td>
            </tr>`).join('');

        document.querySelectorAll('.btn-edit-user').forEach(btn => {
            btn.addEventListener('click', () => {
                const u = users.find(x => x.id == btn.dataset.id);
                if (u) openUserModal(u);
            });
        });
        document.querySelectorAll('.btn-del-user').forEach(btn => {
            btn.addEventListener('click', async () => {
                if (!confirm('Delete this user? They will lose access immediately.')) return;
                try {
                    const res = await fetch('api.php?action=delete_user', {
                        method: 'POST',
                        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
                        body: JSON.stringify({ id: parseInt(btn.dataset.id) })
                    });
                    const d = await res.json();
                    showToast(d.message, d.status === 'success' ? 'success' : 'error');
                    if (d.status === 'success') loadUsersTable();
                } catch (err) {
                    showToast('Operation failed', 'error');
                }
            });
        });
    } catch (err) {
        tbody.innerHTML = '<tr><td colspan="4" style="text-align:center;padding:20px;">Could not load users.</td></tr>';
    }
}

function updateRolePills(users) {
    const root = users.filter(u => u.role === 'admin').length;
    const ro = users.filter(u => u.role !== 'admin').length;
    const rootPill = document.getElementById('users-pill-root');
    const roPill = document.getElementById('users-pill-readonly');
    if (rootPill) rootPill.innerHTML = `Root: ${root}`;
    if (roPill) roPill.innerHTML = `Read-Only: ${ro}`;
}

function openUserModal(user) {
    const title = document.getElementById('user-modal-title');
    const nameInput = document.getElementById('user-name-input');
    const passInput = document.getElementById('user-pass-input');
    const hint = document.getElementById('user-pass-hint');
    if (user) {
        title.textContent = 'Edit User';
        document.getElementById('user-id').value = user.id;
        nameInput.value = user.username;
        nameInput.disabled = true;
        passInput.required = false;
        hint.style.display = '';
        document.getElementById('user-role-input').value = user.role;
    } else {
        title.textContent = 'Add User';
        document.getElementById('user-id').value = '';
        nameInput.value = '';
        nameInput.disabled = false;
        passInput.required = true;
        hint.style.display = 'none';
        document.getElementById('user-role-input').value = 'readonly';
    }
    passInput.value = '';
    openModal(dom.userModal);
}
