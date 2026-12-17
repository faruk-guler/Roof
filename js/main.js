import { setupApiInterceptor } from './modules/api.js';
import { checkAuth, setupAuthListeners } from './modules/auth.js';
import { setupNavigationListeners, loadView } from './modules/navigation.js';
import { setupModals } from './modules/modals.js';
import { setupTopologyForms } from './modules/topology.js';
import { setupInventoryExtras } from './modules/inventory.js';
import { initTheme } from './modules/theme.js';
import { dom, state } from './modules/state.js';

document.addEventListener('DOMContentLoaded', () => {
    initTheme();
    setupApiInterceptor();
    setupAuthListeners();
    setupNavigationListeners();
    setupInventoryExtras();
    setupModals();
    setupTopologyForms();

    let searchTimeout = null;
    if(dom.searchInput) {
        dom.searchInput.addEventListener('input', () => {
            clearTimeout(searchTimeout);
            const query = dom.searchInput.value.trim();
            if (query.length >= 2) {
                searchTimeout = setTimeout(() => {
                    loadView('search', { query });
                }, 350);
            } else {
                if (state.currentView === 'search') {
                    loadView('dashboard');
                }
            }
        });
    }

    checkAuth();
});
