import { state, dom } from './state.js';
import { showToast, closeModal, showGlobalAlert, hideGlobalAlert } from './ui.js';
import { loadView } from './navigation.js';
import { initLiveUpdates, stopLiveUpdates } from './live.js';

export async function checkAuth() {
    try {
        const res = await fetch('api.php?action=check_auth');
        const data = await res.json();
        if (data.logged_in) {
            state.csrfToken = data.csrf_token;
            state.userRole = data.role || 'admin';

            // vCenter user chip: name label (chip + session menu) and avatar initial
            const uname = data.username || 'root';
            state.username = uname;
            document.querySelectorAll('.active-username').forEach(el => { el.textContent = uname; });
            document.querySelectorAll('.active-useravatar').forEach(el => { el.textContent = uname.charAt(0); });

            // Root changes passwords on Users & Roles; only a Read-Only account,
            // which cannot open that page, needs its own Change Password item.
            const changePw = document.getElementById('btn-change-password-modal');
            if (changePw) changePw.style.display = state.userRole === 'admin' ? 'none' : '';

            if(dom.authSection) dom.authSection.style.display = 'none';
            if(dom.mainSection) dom.mainSection.style.display = 'flex';
            
            loadView('dashboard');
            initLiveUpdates();
            // vSphere amber band: a dismissible reminder while the default
            // password is in use. Changing it is optional.
            if (data.must_change_password) {
                showGlobalAlert(state.userRole === 'admin'
                    ? 'Default password in use. You can change it on the Users & Roles page.'
                    : 'Default password in use. You can change it from the session menu.');
            }
        } else {
            state.csrfToken = '';
            stopLiveUpdates();
            hideGlobalAlert();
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
            const res = await fetch('api.php?action=logout', { method: 'POST' });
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
