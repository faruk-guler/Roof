import { state, dom } from './state.js';
import { showToast } from './ui.js';

export function setupApiInterceptor() {
    const originalFetch = window.fetch;
    window.fetch = async function (url, options = {}) {
        if (!options.headers) options.headers = {};
        if (state.csrfToken) {
            options.headers['X-CSRF-Token'] = state.csrfToken;
        }
        const res = await originalFetch(url, options);
        if (res.status === 403) {
            // Still signed in, only this action was refused: the caller shows the
            // message. The token or the role may be outdated (another tab signed in,
            // an admin changed the role), so refresh both for the next click.
            try {
                const me = await (await originalFetch('api.php?action=check_auth')).json();
                if (me.logged_in) {
                    state.csrfToken = me.csrf_token;
                    state.userRole = me.role;
                }
            } catch (err) { /* the original answer is still returned */ }
            return res;
        }
        if (res.status === 401) {
            state.csrfToken = '';
            if (dom.authSection) dom.authSection.style.display = 'flex';
            if (dom.mainSection) dom.mainSection.style.display = 'none';
            showToast('Session expired or unauthorized request', 'error');
            throw new Error('Unauthorized');
        }
        return res;
    };
}
