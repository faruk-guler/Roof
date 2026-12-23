import { state, dom } from './state.js';
import { showToast, openModal, closeModal } from './ui.js';
import { escapeHTML } from './utils.js';
import { loadInventory, loadView } from './navigation.js';
import { renderSubnetDetail } from './subnets.js';
import { fillTagPicker, pickedTags } from './tagpicker.js';

export function openSubnetModal(subnetObj = null) {
    const isEdit = !!subnetObj;
    const form = document.getElementById('subnet-form');
    if (form && !isEdit) form.reset();
    dom.subnetModal.querySelector('.modal-title').textContent = isEdit ? 'Edit Subnet' : 'Add New Subnet';
    
    const tagSelect = document.getElementById('sub-tag');
    tagSelect.innerHTML = '<option value="">-- No Tag --</option>';
    state.tagsData.forEach(t => {
        const opt = document.createElement('option');
        opt.value = t.id;
        opt.textContent = t.name;
        tagSelect.appendChild(opt);
    });
    
    const parentSelect = document.getElementById('sub-parent');
    parentSelect.innerHTML = '<option value="">-- None (Root Level) --</option>';
    state.subnets.forEach(s => {
        if (isEdit && s.id == subnetObj.id) return; 
        const opt = document.createElement('option');
        opt.value = s.id;
        opt.textContent = `${s.name} (${s.subnet}/${s.mask})`;
        parentSelect.appendChild(opt);
    });
    
    // Locations arrive flat from get_topology_tree; walk the hierarchy so the
    // dropdown reads like the inventory tree instead of an alphabetical soup.
    const locSelect = document.getElementById('sub-location');
    if (locSelect) {
        locSelect.innerHTML = '<option value="">-- Unassigned --</option>';
        const byParent = new Map();
        (state.locations || []).forEach(l => {
            const pid = l.parent_id ? Number(l.parent_id) : 0;
            if (!byParent.has(pid)) byParent.set(pid, []);
            byParent.get(pid).push(l);
        });
        const walkLocations = (pid, depth) => {
            if (depth > 6) return; // save_location blocks cycles, this is a hard stop
            (byParent.get(pid) || []).forEach(l => {
                const opt = document.createElement('option');
                opt.value = l.id;
                opt.textContent = `${'\u00A0\u00A0'.repeat(depth)}${l.name}`;
                locSelect.appendChild(opt);
                walkLocations(Number(l.id), depth + 1);
            });
        };
        walkLocations(0, 0);
    }
    
    document.getElementById('sub-id').value = isEdit ? subnetObj.id : '';
    document.getElementById('sub-address').value = isEdit ? subnetObj.subnet : '';
    document.getElementById('sub-mask').value = isEdit ? subnetObj.mask : '24';
    document.getElementById('sub-name').value = isEdit ? subnetObj.name : '';
    document.getElementById('sub-desc').value = isEdit ? subnetObj.description || '' : '';
    document.getElementById('sub-tag').value = isEdit ? subnetObj.tag_id || '' : '';
    document.getElementById('sub-parent').value = isEdit ? subnetObj.parent_id || '' : '';
    document.getElementById('sub-location').value = isEdit ? subnetObj.location_id || '' : '';
    document.getElementById('sub-vrf').value = isEdit ? subnetObj.vrf || '' : '';
    
    document.getElementById('sub-address').disabled = false;
    document.getElementById('sub-mask').disabled = false;
    
    openModal(dom.subnetModal);
}

export function openIpModal(ipObj = null) {
    const isEdit = !!ipObj;
    const isReadOnly = state.userRole === 'readonly';
    const form = document.getElementById('ip-form');
    if (form && !isEdit) form.reset();
    
    // An existing address cannot be changed, so it is the title instead of a field.
    dom.ipModal.querySelector('.modal-title').textContent = isEdit ? ipObj.ip : 'Add IP address';
    document.getElementById('ip-address-row').hidden = isEdit;
    dom.ipModal.querySelector('.ip-fields').classList.toggle('is-new', !isEdit);
    
    document.getElementById('ip-id').value = (isEdit && ipObj.status !== 'free') ? ipObj.id : '';
    document.getElementById('ip-subnet-id').value = isEdit ? ipObj.subnet_id : state.activeSubnet.id;
    document.getElementById('ip-address').value = isEdit ? ipObj.ip : '';
    document.getElementById('ip-status').value = (isEdit && ipObj.status !== 'free') ? ipObj.status : 'active';
    document.getElementById('ip-hostname').value = (isEdit && ipObj.status !== 'free') ? ipObj.hostname || '' : '';
    document.getElementById('ip-mac').value = (isEdit && ipObj.status !== 'free') ? ipObj.mac || '' : '';
    document.getElementById('ip-desc').value = (isEdit && ipObj.status !== 'free') ? ipObj.description || '' : '';
    
    fillTagPicker('ip-tags', isEdit ? ipObj.tags : [], isReadOnly);
    document.getElementById('ip-status').disabled = isReadOnly;
    document.getElementById('ip-hostname').disabled = isReadOnly;
    document.getElementById('ip-mac').disabled = isReadOnly;
    document.getElementById('ip-desc').disabled = isReadOnly;
    document.getElementById('ip-watch').checked = isEdit && Number(ipObj.watch) === 1;
    document.getElementById('ip-watch').disabled = isReadOnly;
    document.getElementById('ip-address').disabled = isReadOnly || isEdit;
    
    const monitors = ipObj?.monitors || [];
    document.getElementById('ip-monitors-row').style.display = monitors.length ? '' : 'none';
    document.getElementById('ip-monitors').innerHTML = monitors.map(m => `
        <div class="ip-monitor"><a href="#">${escapeHTML(m.name)}</a> <span class="badge badge-${{ up: 'active', down: 'offline' }[m.state] || 'free'}">${m.state === 'new' ? 'not checked' : escapeHTML(m.state)}</span></div>`).join('');
    document.querySelectorAll('#ip-monitors a').forEach(a => a.addEventListener('click', (e) => {
        e.preventDefault();
        closeModal(dom.ipModal);
        loadView('monitors');
    }));

    const saveBtn = dom.ipModal.querySelector('button[type="submit"]');
    if (saveBtn) saveBtn.style.display = isReadOnly ? 'none' : 'inline-flex';
    
    openModal(dom.ipModal);
}

export async function openSnmpModal() {
    const form = document.getElementById('snmp-form');
    if (form) form.reset();
    document.getElementById('snmp-subnet-id').value = state.activeSubnet.id;
    const subParts = state.activeSubnet.subnet.split('.');
    if (subParts.length === 4) {
        subParts[3] = '1';
        document.getElementById('snmp-router-ip').value = subParts.join('.');
    }
    
    let defaultCommunity = '';
    try {
        const res = await fetch('api.php?action=get_settings');
        const data = await res.json();
        if (data.status === 'success' && data.settings && data.settings.snmp_version !== 'v3') { // v3 has no community
            defaultCommunity = data.settings.snmp_community || '';
        }
    } catch (e) {}
    
    document.getElementById('snmp-community').value = defaultCommunity;
    openModal(dom.snmpModal);
}

export function openTagModal(tagObj = null) {
    const isEdit = !!tagObj;
    const form = document.getElementById('tag-form');
    if (form && !isEdit) form.reset();
    document.getElementById('tag-modal-title').textContent = isEdit ? 'Edit Tag' : 'Add New Tag';
    document.getElementById('tag-id-input').value = isEdit ? tagObj.id : '';
    document.getElementById('tag-name-input').value = isEdit ? tagObj.name : '';
    document.getElementById('tag-color-input').value = isEdit && /^#[0-9a-f]{6}$/i.test(tagObj.color || '') ? tagObj.color : '#3b82f6';
    document.getElementById('tag-desc-input').value = isEdit ? (tagObj.description || '') : '';
    
    const checklist = document.getElementById('tag-subnets-checklist');
    if (checklist) {
        if (!state.subnets || state.subnets.length === 0) {
            checklist.innerHTML = '<span style="font-size:0.85rem;color:var(--text-muted);">No subnets available</span>';
        } else {
            let html = '';
            state.subnets.forEach(s => {
                let isChecked = false;
                if (isEdit) {
                    // Check many-to-many relation via all_tags array
                    if (s.all_tags && Array.isArray(s.all_tags)) {
                        isChecked = s.all_tags.some(t => t.id == tagObj.id);
                    }
                    // Fallback: check legacy single tag_id
                    if (!isChecked) {
                        isChecked = s.tag_id == tagObj.id;
                    }
                    // Fallback: check subnets array from tag data
                    if (!isChecked && tagObj.subnets && Array.isArray(tagObj.subnets)) {
                        isChecked = tagObj.subnets.some(ts => ts.id == s.id);
                    }
                }
                html += `
                    <label style="display:flex;align-items:center;gap:8px;padding:5px 0;font-size:0.85rem;cursor:pointer;color:var(--text-primary);border-bottom:1px solid var(--border-color);">
                        <input type="checkbox" class="tag-subnet-checkbox" value="${s.id}" ${isChecked ? 'checked' : ''}>
                        <span><strong>${escapeHTML(s.name)}</strong> <small style="opacity:0.7;">(${escapeHTML(s.subnet)}/${escapeHTML(s.mask)})</small></span>
                    </label>
                `;
            });
            checklist.innerHTML = html;
        }
    }
    openModal(dom.tagModal);
}

export function setupModals() {
    // Generic close: covers all current and future modal overlays
    document.querySelectorAll('.modal-close, .btn-close-modal').forEach(btn => {
        btn.addEventListener('click', () => {
            closeModal(btn.closest('.modal-overlay'));
        });
    });

    window.addEventListener('click', (e) => {
        if (e.target.classList && e.target.classList.contains('modal-overlay')) {
            closeModal(e.target);
        }
    });

    const userMenuBtn = document.getElementById('header-user-menu-btn');
    const userDropdown = document.getElementById('user-dropdown-menu');
    if (userMenuBtn && userDropdown) {
        userMenuBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            userDropdown.style.display = userDropdown.style.display === 'none' ? 'block' : 'none';
        });
        window.addEventListener('click', () => {
            userDropdown.style.display = 'none';
        });
    }

    const changePasswordBtn = document.getElementById('btn-change-password-modal');
    if (changePasswordBtn) {
        changePasswordBtn.addEventListener('click', (e) => {
            e.preventDefault();
            document.getElementById('old-pass-modal').value = '';
            document.getElementById('new-pass-modal').value = '';
            openModal(dom.passwordModal);
        });
    }

    const tagForm = document.getElementById('tag-form');
    if (tagForm) {
        tagForm.addEventListener('submit', async (e) => {
            e.preventDefault();
            const id = document.getElementById('tag-id-input').value;
            const checkedSubnets = Array.from(document.querySelectorAll('.tag-subnet-checkbox:checked')).map(cb => parseInt(cb.value));
            const payload = {
                id,
                name: document.getElementById('tag-name-input').value,
                description: document.getElementById('tag-desc-input').value,
                color: document.getElementById('tag-color-input').value,
                subnet_ids: checkedSubnets
            };
            const action = id ? 'edit_tag' : 'add_tag';
            try {
                const res = await fetch(`api.php?action=${action}`, {
                    method: 'POST',
                    headers: {
                        'Content-Type': 'application/json',
                        'X-CSRF-Token': state.csrfToken
                    },
                    body: JSON.stringify(payload)
                });
                const data = await res.json();
                if (data.status === 'success') {
                    showToast(data.message, 'success');
                    closeModal(dom.tagModal);
                    loadView('tags');
                    loadInventory();
                } else {
                    showToast(data.message, 'error');
                }
            } catch(e) {
                showToast('Operation failed', 'error');
            }
        });
    }

    const subnetForm = document.getElementById('subnet-form');
    if (subnetForm) {
        subnetForm.addEventListener('submit', async (e) => {
            e.preventDefault();
            const payload = {
                id: document.getElementById('sub-id').value,
                subnet: document.getElementById('sub-address').value,
                mask: document.getElementById('sub-mask').value,
                name: document.getElementById('sub-name').value,
                description: document.getElementById('sub-desc').value,
                tag_id: document.getElementById('sub-tag').value,
                parent_id: document.getElementById('sub-parent').value,
                location_id: document.getElementById('sub-location').value,
                vrf: document.getElementById('sub-vrf').value
            };
            const action = payload.id ? 'edit_subnet' : 'add_subnet';
            const send = async () => {
                const res = await fetch(`api.php?action=${action}`, {
                    method: 'POST',
                    headers: {
                        'Content-Type': 'application/json',
                        'X-CSRF-Token': state.csrfToken
                    },
                    body: JSON.stringify(payload)
                });
                return res.json();
            };
            try {
                let data = await send();
                // Shrinking a subnet deletes the addresses left outside: ask first.
                if (data.needs_confirm) {
                    if (!confirm(`${data.message} This cannot be undone. Continue?`)) return;
                    payload.confirm_remove_ips = data.remove_count;
                    data = await send();
                }
                if (data.status === 'success') {
                    showToast(data.message, 'success');
                    closeModal(dom.subnetModal);
                    // The subnet page reads its trail and child list from this data.
                    await loadInventory();
                    if (state.currentView === 'dashboard') {
                        loadView('dashboard');
                    } else if (state.currentView === 'subnet' && state.activeSubnetId == payload.id) {
                        renderSubnetDetail(payload.id);
                    } else if (state.currentView === 'search') {
                        loadView('search', state.lastSearch);
                    }
                } else {
                    showToast(data.message, 'error');
                }
            } catch (err) {
                showToast('Save error', 'error');
            }
        });
    }

    const ipForm = document.getElementById('ip-form');
    if (ipForm) {
        ipForm.addEventListener('submit', async (e) => {
            e.preventDefault();
            if (state.userRole === 'readonly') {
                showToast('Unauthorized operation (Read-Only account)', 'error');
                closeModal(dom.ipModal);
                return;
            }
            const macVal = document.getElementById('ip-mac').value.trim().toUpperCase();
            if (macVal !== '' && !/^([0-9A-F]{2}[:-]){5}([0-9A-F]{2})$/.test(macVal)) {
                showToast('Invalid MAC Address format.', 'error');
                return;
            }
            const subnet_id = document.getElementById('ip-subnet-id').value;
            const payload = {
                id: document.getElementById('ip-id').value || null,
                subnet_id,
                ip: document.getElementById('ip-address').value,
                status: document.getElementById('ip-status').value,
                hostname: document.getElementById('ip-hostname').value,
                mac: macVal,
                description: document.getElementById('ip-desc').value,
                watch: document.getElementById('ip-watch').checked,
                tag_ids: pickedTags('ip-tags')
            };
            try {
                const res = await fetch('api.php?action=save_ip', {
                    method: 'POST',
                    headers: {
                        'Content-Type': 'application/json',
                        'X-CSRF-Token': state.csrfToken
                    },
                    body: JSON.stringify(payload)
                });
                const data = await res.json();
                if (data.status === 'success') {
                    showToast(data.message, 'success');
                    closeModal(dom.ipModal);
                    if (state.currentView === 'subnet') {
                        renderSubnetDetail(subnet_id);
                    } else if (state.currentView === 'dashboard') {
                        loadView('dashboard');
                    } else if (state.currentView === 'search') {
                        loadView('search', state.lastSearch);
                    } else if (state.currentView === 'monitors') {
                        loadView('monitors');
                    }
                } else {
                    showToast(data.message, 'error');
                }
            } catch (err) {
                showToast('Save error', 'error');
            }
        });
    }
    
    const snmpForm = document.getElementById('snmp-form');
    if (snmpForm) {
        snmpForm.addEventListener('submit', async (e) => {
            e.preventDefault();
            const subnetId = document.getElementById('snmp-subnet-id').value;
            const routerIp = document.getElementById('snmp-router-ip').value;
            const community = document.getElementById('snmp-community').value;
            
            const btn = e.target.querySelector('button[type="submit"]');
            const oldText = btn.innerHTML;
            btn.disabled = true;
            btn.innerHTML = '<i class="fa fa-spinner fa-spin"></i> Discovering...';
            
            try {
                const res = await fetch(`api.php?action=snmp_discover&subnet_id=${encodeURIComponent(subnetId)}&router_ip=${encodeURIComponent(routerIp)}`, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
                    body: JSON.stringify({ community })
                });
                const data = await res.json();
                if (data.status === 'success') {
                    showToast(data.message, 'success');
                    closeModal(dom.snmpModal);
                    renderSubnetDetail(subnetId);
                } else {
                    showToast(data.message, 'error');
                }
            } catch (err) {
                showToast('SNMP discovery failed', 'error');
            } finally {
                btn.disabled = false;
                btn.innerHTML = oldText;
            }
        });
    }
}
