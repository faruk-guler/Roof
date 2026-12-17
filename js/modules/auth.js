import { state, dom } from './state.js';
import { showToast, openModal, closeModal, showGlobalAlert, hideGlobalAlert } from './ui.js';
import { initTaskTray } from './tasktray.js';
import { loadView, loadSubnetsSidebar } from './navigation.js';
import { initLiveUpdates, stopLiveUpdates } from './live.js';

export async function checkAuth() {
    try {
        const res = await fetch('api.php?action=check_auth');
        const data = await res.json();
        if (data.logged_in) {
            state.isAuthed = true;
            state.csrfToken = data.csrf_token;
            state.userRole = data.role || 'admin';

            // vCenter user chip: name label (chip + session menu) and avatar initial
            const uname = data.username || 'root';
            document.querySelectorAll('.active-username').forEach(el => { el.textContent = uname; });
            document.querySelectorAll('.active-useravatar').forEach(el => { el.textContent = uname.charAt(0); });

            // RBAC: the Administration group (Users & Roles, Settings) is admin-only.
            // Use '' so each element falls back to its own stylesheet display value.
            document.querySelectorAll('.sidebar .admin-only').forEach(el => {
                el.style.display = (state.userRole === 'readonly') ? 'none' : '';
            });

            if(dom.authSection) dom.authSection.style.display = 'none';
            if(dom.mainSection) dom.mainSection.style.display = 'flex';
            
            loadView('dashboard');
            loadSubnetsSidebar();
            initLiveUpdates();
            initTaskTray();
            // vSphere amber band: a factory credential stays visible until it
            // is changed (dismissing only hides it for this page load).
            if (data.must_change_password) {
                showGlobalAlert('Factory password in use - open the session menu and change it now.');
            }
        } else {
            state.isAuthed = false;
            state.csrfToken = '';
            stopLiveUpdates();
            if(dom.authSection) dom.authSection.style.display = 'flex';
            if(dom.mainSection) dom.mainSection.style.display = 'none';
        }
    } catch (err) {
        showToast('Connection error', 'error');
        if(dom.authSection) dom.authSection.style.display = 'flex';
        if(dom.mainSection) dom.mainSection.style.display = 'none';
    } finally {
        const loader = document.getElementById('app-loader');
        if (loader) loader.style.display = 'none';
    }
}

export function setupAuthListeners() {
    const loginForm = document.getElementById('login-form');
    if(loginForm) {
        loginForm.addEventListener('submit', async (e) => {
            e.preventDefault();
            const usernameInput = document.getElementById('username-input');
            const passwordInput = document.getElementById('password-input');
            const username = usernameInput ? usernameInput.value.trim() : '';
            const password = passwordInput ? passwordInput.value : '';
            if (!username) {
                showToast('Username cannot be empty', 'error');
                return;
            }

            try {
                const res = await fetch('api.php?action=login', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ username, password })
                });
                
                const text = await res.text();
                let data;
                try {
                    data = JSON.parse(text);
                } catch (parseErr) {
                    console.error('Login response was not valid JSON:', text);
                    const cleanText = text.replace(/<[^>]*>/g, ' ').trim();
                    showToast('Server Error: ' + (cleanText.substring(0, 100) || 'Invalid server response'), 'error');
                    return;
                }

                if (data.status === 'success') {
                    if (passwordInput) passwordInput.value = '';
                    state.csrfToken = data.csrf_token;
                    state.userRole = data.role || 'admin';
                    showToast(data.message, 'success');
                    checkAuth();
                    if (data.must_change_password) {
                        // Signed in with a factory credential (root/admin or
                        // readonly/readonly). A toast alone is easy to miss, so
                        // the password dialog is opened once the app has rendered.
                        showToast('Default password in use - change it now', 'error');
                        setTimeout(() => document.getElementById('btn-change-password-modal')?.click(), 800);
                    }
                } else {
                    showToast(data.message || 'Incorrect password', 'error');
                }
            } catch (err) {
                console.error('Login error:', err);
                showToast(err.message || 'Login failed', 'error');
            }
        });
    }

    const runLogout = async () => {
        try {
            const res = await fetch('api.php?action=logout');
            const data = await res.json();
            if (data.status === 'success') {
                state.csrfToken = '';
                showToast(data.message, 'info');
                checkAuth();
            }
        } catch (err) {
            showToast('Logout failed', 'error');
        }
    };

    if (dom.logoutBtn) dom.logoutBtn.addEventListener('click', runLogout);
    
    const headerLogout = document.getElementById('btn-logout-header');
    if (headerLogout) {
        headerLogout.addEventListener('click', (e) => {
            e.preventDefault();
            runLogout();
        });
    }

    const passForm = document.getElementById('modal-password-form');
    if (passForm) {
        passForm.addEventListener('submit', async (e) => {
            e.preventDefault();
            const old_password = document.getElementById('old-pass-modal').value;
            const new_password = document.getElementById('new-pass-modal').value;
            
            try {
                const res = await fetch('api.php?action=change_password', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ old_password, new_password })
                });
                const data = await res.json();
                if (data.status === 'success') {
                    showToast(data.message, 'success');
                    closeModal(dom.passwordModal);
                    hideGlobalAlert();
                } else {
                    showToast(data.message, 'error');
                }
            } catch (err) {
                showToast('Password update failed', 'error');
            }
        });
    }
}
