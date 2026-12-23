import { state, dom } from './state.js';
import { escapeHTML, renderTagBadge } from './utils.js';
import { showToast } from './ui.js';
import { fetchTags, loadInventory, loadView } from './navigation.js';
import { openTagModal } from './modals.js';
import { checkAuth } from './auth.js';

export async function renderTags() {
    await fetchTags();
    
    let rowsHtml = '';
    if (state.tagsData.length === 0) {
        rowsHtml = '<tr><td colspan="4" style="text-align:center;padding:30px;">No Tags found.</td></tr>';
    } else {
        state.tagsData.forEach(t => {
            const used = [[t.ip_count, 'IP address', 'IP addresses'], [t.device_count, 'device', 'devices'], [t.monitor_count, 'monitor', 'monitors']]
                .filter(([n]) => n > 0)
                .map(([n, one, many]) => `<a href="#" class="vc-used" data-show-tag="${escapeHTML(t.name)}">${n} ${n === 1 ? one : many}</a>`).join(' ');
            let subnetsHtml = used ? '' : '<span style="color:var(--text-muted);font-size:0.85rem;">None</span>';
            if (t.subnets && t.subnets.length > 0) {
                subnetsHtml = t.subnets.map(s => `
                    <a href="#" class="nav-to-subnet-link" data-id="${s.id}" style="display:inline-flex;align-items:center;gap:4px;background:var(--bg-panel);padding:3px 8px;border-radius:4px;border:1px solid var(--border-color);color:var(--text-primary);text-decoration:none;font-size:0.8rem;margin:2px;" title="Click to view ${escapeHTML(s.name)}">
                        <i class="fa fa-sitemap" style="color:var(--color-primary);"></i> <strong>${escapeHTML(s.name)}</strong> <span style="opacity:0.7;">(${escapeHTML(s.subnet)}/${escapeHTML(s.mask)})</span>
                    </a>
                `).join(' ');
            }

            rowsHtml += `
            <tr>
                <td><span class="tag-badge-clickable" data-tag-name="${escapeHTML(t.name)}" style="cursor:pointer;font-weight:600;color:var(--color-primary);">${renderTagBadge(t.name, t.color)}</span></td>
                <td>${subnetsHtml} ${used}</td>
                <td>${escapeHTML(t.description || '-')}</td>
                <td>
                    ${state.userRole === 'admin' ? `
                    <button class="action-btn btn-edit-tag" data-id="${t.id}"><i class="fa-regular fa-pen-to-square"></i> Edit</button>
                    <button class="action-btn btn-delete-tag" data-id="${t.id}" style="color:var(--color-offline);"><i class="fa-regular fa-trash-can"></i></button>
                    ` : '-'}
                </td>
            </tr>
            `;
        });
    }

    dom.contentArea.innerHTML = `
    <div class="animate-fade-in">
        <div class="content-header" style="display: flex; justify-content: space-between; align-items: flex-end; border-bottom: 1px solid var(--border-color); padding-bottom: 16px; margin-bottom: 24px;">
            <div>
                <h2 class="content-title">Tag Management</h2>
                <p class="content-subtitle" style="margin-top: 4px;">Group subnets, IP addresses, devices and monitors. Click a tag to see everything that carries it.</p>
            </div>
            ${state.userRole === 'admin' ? `<div><button class="btn" id="btn-add-tag"><i class="fa fa-plus"></i> Add Tag</button></div>` : ''}
        </div>
        <div class="vc-table-card">
            <table class="custom-table">
                <thead>
                    <tr>
                        <th style="width: 160px;">Tag Name</th>
                        <th>Used by</th>
                        <th>Description</th>
                        <th style="width: 110px;">Actions</th>
                    </tr>
                </thead>
                <tbody>${rowsHtml}</tbody>
            </table>
        </div>
    </div>`;

    document.querySelectorAll('.nav-to-subnet-link').forEach(link => {
        link.addEventListener('click', (e) => {
            e.preventDefault();
            const id = link.getAttribute('data-id');
            if (id) loadView('subnet', { id });
        });
    });

    if (state.userRole === 'admin') {
        const btnAddTag = document.getElementById('btn-add-tag');
        if(btnAddTag) btnAddTag.addEventListener('click', () => openTagModal());
    }
    
    document.querySelectorAll('.btn-edit-tag').forEach(btn => {
        btn.addEventListener('click', () => {
            const id = btn.getAttribute('data-id');
            const t = state.tagsData.find(x => x.id == id);
            if (t) openTagModal(t);
        });
    });
    document.querySelectorAll('.btn-delete-tag').forEach(btn => {
        btn.addEventListener('click', async () => {
            const id = btn.getAttribute('data-id');
            if (confirm('Delete this tag? It is removed from everything that carries it.')) {
                try {
                    const res = await fetch('api.php?action=delete_tag', {
                        method: 'POST',
                        headers: {'Content-Type': 'application/json'},
                        body: JSON.stringify({id})
                    });
                    const data = await res.json();
                    if (data.status === 'success') {
                        showToast(data.message, 'success');
                        loadView('tags');
                        loadInventory();
                    } else showToast(data.message, 'error');
                } catch(e) {
                    showToast('Operation failed', 'error');
                }
            }
        });
    });
}

export async function renderAbout() {
    try {
        const res = await fetch('api.php?action=get_system_info');
        const data = await res.json();
        
        if (data.status !== 'success') {
            showToast('System information could not be loaded', 'error');
            return;
        }

        const dbSizeKB = Math.round((parseInt(data.db_size) || 0) / 1024);
        const isReadOnly = state.userRole === 'readonly';

        dom.contentArea.innerHTML = `
            <div class="animate-fade-in" style="max-width: 1200px;">
                <div class="content-header" style="border-bottom: 1px solid var(--border-color); padding-bottom: 16px; margin-bottom: 24px;">
                    <div>
                        <h2 class="content-title">About ROOF</h2>
                        <p class="content-subtitle" style="margin-top: 4px;">System details, network parameters and database diagnostics</p>
                    </div>
                </div>

                <div class="dashboard-row" style="grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: 24px; margin-bottom: 30px;">
                    <div class="panel" style="display: flex; flex-direction: column; height: 100%;">
                        <div class="panel-header"><h3 class="panel-title">About ROOF</h3></div>
                        <div style="display:flex;flex-direction:column;gap:14px;padding:15px 0 0 0;flex-grow:1;">
                            <div style="display:flex;justify-content:center;padding:4px 0 10px;">
                                <span class="roof-logo-plate"><span class="roof-logo lg"><img class="roof-mark" src="favicon.svg" alt="">ROOF</span></span>
                            </div>
                            <div class="vc-info-row">
                                <span>Application Name</span><span>ROOF</span>
                            </div>
                            <div class="vc-info-row">
                                <span>Software Version</span><span>v1.2.0 (Stable)</span>
                            </div>
                            <div class="vc-info-row">
                                <span>Runtime</span><span class="mono">${escapeHTML(data.runtime_version)}</span>
                            </div>
                            <div class="vc-info-row">
                                <span>SQLite Version</span><span class="mono">${escapeHTML(data.sqlite_version)}</span>
                            </div>
                            <div class="vc-info-row">
                                <span>Author</span><span>faruk-guler</span>
                            </div>
                            <div class="vc-info-row">
                                <span>Website</span><span><a href="https://www.farukguler.com" target="_blank" style="color:var(--color-primary);text-decoration:none;"><i class="fa fa-globe"></i> www.farukguler.com</a></span>
                            </div>
                            <div class="vc-info-row">
                                <span>GitHub</span><span><a href="https://github.com/faruk-guler" target="_blank" style="color:var(--color-primary);text-decoration:none;"><i class="fab fa-github"></i> github.com/faruk-guler</a></span>
                            </div>
                        </div>
                    </div>

                    <div class="panel" style="display: flex; flex-direction: column; height: 100%;">
                        <div class="panel-header"><h3 class="panel-title">Local Network Info</h3></div>
                        <div style="display:flex;flex-direction:column;gap:14px;padding:15px 0 0 0;flex-grow:1;">
                            <div id="settings-local-body">
                                <div style="text-align:center;color:var(--text-muted);padding:10px;"><i class="fa fa-spinner fa-spin"></i> Loading local IP...</div>
                            </div>
                        </div>
                    </div>

                    ${isReadOnly ? '' : `
                    <div class="panel" style="display: flex; flex-direction: column; height: 100%;">
                        <div class="panel-header"><h3 class="panel-title">Database Management</h3></div>
                        <div style="display:flex;flex-direction:column;gap:20px;padding:15px 0 0 0;flex-grow:1;justify-content:space-between;">
                            <div style="display:flex;justify-content:space-between;align-items:center;">
                                <div><span style="color:var(--text-primary);font-weight:600;font-size:0.95rem;display:block;">Database Size</span><span style="color:var(--text-muted);font-size:0.85rem;">db.sqlite file size</span></div>
                                <span style="font-weight:600;font-size:1.1rem;font-family:var(--font-mono);">${dbSizeKB} KB</span>
                            </div>
                            <div style="display:flex;flex-direction:column;gap:12px;margin-top:20px;">
                                <a href="api.php?action=backup_db" class="btn btn-secondary" style="justify-content:flex-start;width:100%;"><i class="fa fa-download"></i> Back Up Database (.sqlite)</a>
                                <button class="btn btn-secondary" id="btn-restore-db" style="justify-content:flex-start;width:100%;"><i class="fa fa-upload"></i> Restore from Backup (.sqlite)</button>
                                <input type="file" id="restore-db-file" accept=".sqlite,.db" style="display:none;">
                                <button class="btn btn-danger" id="btn-reset-db" style="justify-content:flex-start;width:100%;"><i class="fa-regular fa-trash-can"></i> Reset Database (Erase Inventory)</button>
                            </div>
                        </div>
                    </div>
                    `}
                </div>

                <div class="panel" style="margin-bottom: 30px;">
                    <div class="panel-header"><h3 class="panel-title">System Help & Info</h3></div>
                    <div style="display:flex;flex-direction:column;gap:12px;padding:15px 0 0 0;font-size:0.9rem;line-height:1.5;color:var(--text-secondary);">
                        <div style="border-left:3px solid var(--color-primary);padding-left:12px;">
                            <h4 style="font-weight:600;margin-bottom:4px;font-size:0.9rem;color:var(--text-primary);">Subnet Scanning</h4>
                            <p style="margin:0;font-size:0.85rem;">Ping sweeps scan subnets in parallel (up to 32 concurrent requests). Subnets up to <strong>/22 (1022 IPs)</strong> are scanned; split larger ones into smaller subnets.</p>
                        </div>
                        <div style="border-left:3px solid var(--color-active-border);padding-left:12px;">
                            <h4 style="font-weight:600;margin-bottom:4px;font-size:0.9rem;color:var(--text-primary);">Auto-Scan Engine</h4>
                            <p style="margin:0;font-size:0.85rem;">Set auto-scan interval in <strong>Settings</strong> page. The built-in poller runs inside the ROOF binary &mdash; no external cron job is required.</p>
                        </div>
                        <div style="border-left:3px solid var(--color-reserved-border);padding-left:12px;">
                            <h4 style="font-weight:600;margin-bottom:4px;font-size:0.9rem;color:var(--text-primary);">Interactive Search</h4>
                            <p style="margin:0;font-size:0.85rem;">Search filters subnets, IPs, hostname, MAC address, and description. Clearing the input field returns you to the main dashboard.</p>
                        </div>
                    </div>
                </div>
            </div>
        `;
        
        try {
            const connRes = await fetch('api.php?action=get_my_ip_info');
            const connData = await connRes.json();
            if (connData.status === 'success') {
                document.getElementById('settings-local-body').innerHTML = `
                    <div class="vc-info-row">
                        <span>Your Local IP</span><span class="mono">${escapeHTML(connData.ip || connData.client_ip || 'Unknown')}</span>
                    </div>
                    <div class="vc-info-row">
                        <span>Hostname</span><span>${escapeHTML(connData.hostname || '-')}</span>
                    </div>
                `;
            } else {
                document.getElementById('settings-local-body').innerHTML = `<div style="color:var(--text-muted);text-align:center;padding:10px;">Local details could not be loaded.</div>`;
            }
        } catch (err) {
            document.getElementById('settings-local-body').innerHTML = `<div style="color:var(--text-muted);text-align:center;padding:10px;">Local details could not be loaded.</div>`;
        }

        const restoreBtn = document.getElementById('btn-restore-db');
        const restoreFile = document.getElementById('restore-db-file');
        if (restoreBtn && restoreFile) {
            restoreBtn.addEventListener('click', () => restoreFile.click());
            restoreFile.addEventListener('change', async () => {
                const file = restoreFile.files[0];
                restoreFile.value = ''; // lets the same file be chosen again
                if (!file) return;
                if (!confirm(`Restore "${file.name}"?\n\nALL current data is replaced by the backup, including user accounts, passwords and settings. A copy of the current data is saved next to the database first.\n\nEveryone is signed out.`)) return;

                const label = restoreBtn.innerHTML;
                restoreBtn.disabled = true;
                restoreBtn.innerHTML = '<i class="fa fa-spinner fa-spin"></i> Restoring...';
                try {
                    const body = new FormData();
                    body.append('backup', file);
                    const res = await fetch('api.php?action=restore_db', { method: 'POST', body });
                    const rData = await res.json();
                    showToast(rData.message, rData.status === 'success' ? 'success' : 'error', 10000);
                    if (rData.status === 'success') checkAuth(); // back to the sign-in screen
                } catch (err) {
                    showToast('The backup could not be uploaded', 'error');
                } finally {
                    restoreBtn.disabled = false;
                    restoreBtn.innerHTML = label;
                }
            });
        }

        const resetBtn = document.getElementById('btn-reset-db');
        if (resetBtn) {
            resetBtn.addEventListener('click', async () => {
                if (!confirm('WARNING: This permanently deletes ALL subnets, IP addresses, tags, locations, racks, devices, cables, monitors and the event history. User accounts and settings are kept. Continue?')) return;
                if (!confirm('FINAL WARNING: This cannot be undone. Download a backup first if you may need the data. Reset now?')) return;
                
                try {
                    const res = await fetch('api.php?action=reset_db', { method: 'POST' });
                    const rData = await res.json();
                    if (rData.status === 'success') {
                        showToast(rData.message, 'success');
                        loadView('dashboard');
                    } else {
                        showToast(rData.message, 'error');
                    }
                } catch (err) {
                    showToast('An error occurred during database reset', 'error');
                }
            });
        }
    } catch (err) {
        showToast('System information could not be loaded', 'error');
    }
}
