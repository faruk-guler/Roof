// Administration > Sessions — live in-memory session list with per-row revoke.
// The backend masks token ids (internal/auth Snapshot) and refuses to revoke
// the session that issued the call, so the UI simply hides that button.
import { state, dom } from './state.js';
import { escapeHTML } from './utils.js';
import { showToast } from './ui.js';
import { loadView } from './navigation.js';

export async function renderSessions() {
    if (state.userRole !== 'admin') {
        dom.contentArea.innerHTML = `
            <div class="animate-fade-in" style="padding:60px 20px;text-align:center;">
                <i class="fa fa-lock fa-2x" style="color:var(--text-muted);"></i>
                <h3 style="margin-top:14px;color:var(--text-primary);">Sessions are restricted</h3>
                <p style="color:var(--text-secondary);font-size:0.9rem;margin-top:6px;">You are signed in with a Read-Only account. A Root account is required to inspect or end sessions.</p>
            </div>
        `;
        return;
    }

    dom.contentArea.innerHTML = `
        <div class="animate-fade-in">
            <div class="vc-crumb"><a data-crumb-root>Inventory</a> / Administration / <b>Sessions</b></div>

            <div class="vc-objhead">
                <div>
                    <h2>Active Sessions</h2>
                    <div class="vc-sub">Signed-in browsers. Sessions expire on their own; revoking one signs that browser out immediately.</div>
                </div>
                <span class="vc-pill info" id="sessions-pill">Sessions: &ndash;</span>
                <div class="vc-obj-actions">
                    <button class="btn btn-secondary" id="btn-refresh-sessions"><i class="fa fa-rotate"></i> Refresh</button>
                </div>
            </div>

            <div class="ct-table-card" style="margin-top:18px;">
                <div class="vc-toolbar">
                    <span class="vc-toolbar-label">Sessions</span>
                    <span class="vc-toolbar-sel" id="sessions-count">&ndash;</span>
                </div>
                <table class="custom-table">
                    <thead>
                        <tr>
                            <th style="width:140px;">Session</th>
                            <th style="width:180px;">Username</th>
                            <th style="width:140px;">Role</th>
                            <th>Signed in</th>
                            <th style="width:120px;">Actions</th>
                        </tr>
                    </thead>
                    <tbody id="sessions-tbody">
                        <tr><td colspan="5" style="text-align:center;padding:20px;"><i class="fa fa-spinner fa-spin"></i> Loading sessions...</td></tr>
                    </tbody>
                </table>
            </div>
        </div>
    `;

    dom.contentArea.querySelector('.vc-crumb a[data-crumb-root]')?.addEventListener('click', () => {
        document.querySelectorAll('.sidebar .nav-link').forEach(l => l.classList.remove('active'));
        state.activeSubnetId = null;
        loadView('dashboard');
    });
    document.getElementById('btn-refresh-sessions')?.addEventListener('click', () => loadSessionsTable());

    await loadSessionsTable();
}

async function loadSessionsTable() {
    const tbody = document.getElementById('sessions-tbody');
    if (!tbody) return;
    try {
        const res = await fetch('api.php?action=get_sessions');
        const d = await res.json();
        if (d.status !== 'success') {
            tbody.innerHTML = `<tr><td colspan="5"><div class="vc-empty"><i class="fa fa-inbox"></i> ${escapeHTML(d.message || 'Could not load sessions')}</div></td></tr>`;
            return;
        }
        const rows = d.sessions || [];
        const pill = document.getElementById('sessions-pill');
        if (pill) pill.innerHTML = `Sessions: ${rows.length}`;
        const count = document.getElementById('sessions-count');
        if (count) count.textContent = rows.length === 0 ? 'No active sessions' : `${rows.length} active`;

        if (!rows.length) {
            tbody.innerHTML = '<tr><td colspan="5"><div class="vc-empty"><i class="fa fa-inbox"></i> No active sessions</div></td></tr>';
            return;
        }

        tbody.innerHTML = rows.map(s => `
            <tr>
                <td class="mono">${escapeHTML(s.id || '')}${s.current ? ' <span class="vc-pill ok" title="This browser">current</span>' : ''}</td>
                <td>${escapeHTML(s.username || '')}</td>
                <td>${s.role === 'admin' ? '<span class="vc-pill info">Root</span>' : '<span class="vc-pill res">Read-Only</span>'}</td>
                <td class="mono">${escapeHTML(s.created || '')}</td>
                <td>${s.current
                    ? '<span style="color:var(--text-muted);font-size:0.8rem;">&ndash;</span>'
                    : `<button class="btn btn-danger btn-sm" data-revoke="${escapeHTML(s.id)}"><i class="fa fa-sign-out-alt"></i> Revoke</button>`}</td>
            </tr>`).join('');

        tbody.querySelectorAll('[data-revoke]').forEach(btn => btn.addEventListener('click', () => revokeSession(btn.dataset.revoke)));
    } catch (err) {
        tbody.innerHTML = '<tr><td colspan="5"><div class="vc-empty"><i class="fa fa-triangle-exclamation"></i> Network error while loading sessions</div></td></tr>';
    }
}

async function revokeSession(id) {
    if (!id) return;
    if (!confirm(`End session ${id}? That browser will be signed out.`)) return;
    try {
        const res = await fetch('api.php?action=revoke_session', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
            body: JSON.stringify({ id })
        });
        const d = await res.json();
        if (d.status === 'success') {
            showToast(d.message || 'Session revoked', 'success');
        } else {
            showToast(d.message || 'Could not revoke session', 'error');
        }
        loadSessionsTable();
    } catch (err) {
        showToast('Operation failed', 'error');
    }
}
