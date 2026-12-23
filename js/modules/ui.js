import { escapeHTML } from './utils.js';

export function showToast(message, type = 'success', duration = 4000) {
    const container = document.getElementById('toast-container');
    if (!container) return;

    // Limit maximum visible toasts to prevent clutter. The oldest goes at once:
    // a fading one still counts as a child, and this loop would never end.
    const maxToasts = 6;
    while (container.children.length >= maxToasts) {
        container.firstElementChild.remove();
    }

    const toast = document.createElement('div');
    toast.className = `toast toast-${type}`;
    
    let icon = 'check-circle';
    if (type === 'error') icon = 'exclamation-circle';
    else if (type === 'warning') icon = 'exclamation-triangle';
    else if (type === 'info') icon = 'info-circle';
    
    toast.innerHTML = `
        <div class="toast-icon-wrap">
            <i class="fa fa-${icon}"></i>
        </div>
        <div class="toast-content">
            <span class="toast-message">${escapeHTML(message)}</span>
        </div>
        <button class="toast-close" title="Close">&times;</button>
        ${duration > 0 ? `<div class="toast-progress" style="animation-duration: ${duration}ms;"></div>` : ''}
    `;

    const closeBtn = toast.querySelector('.toast-close');
    if (closeBtn) {
        closeBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            dismissToast(toast);
        });
    }

    container.appendChild(toast);

    if (duration > 0) {
        const timer = setTimeout(() => {
            dismissToast(toast);
        }, duration);

        // Store timer reference for cleanup
        toast._dismissTimer = timer;

        toast.addEventListener('mouseenter', () => {
            const progress = toast.querySelector('.toast-progress');
            if (progress) progress.style.animationPlayState = 'paused';
        });
        toast.addEventListener('mouseleave', () => {
            const progress = toast.querySelector('.toast-progress');
            if (progress) progress.style.animationPlayState = 'running';
        });
    }
}

function dismissToast(toast) {
    if (!toast || toast.classList.contains('toast-dismissing')) return;
    // Clear auto-dismiss timer if it exists
    if (toast._dismissTimer) {
        clearTimeout(toast._dismissTimer);
        toast._dismissTimer = null;
    }
    toast.classList.add('toast-dismissing');
    toast.addEventListener('animationend', () => {
        if (toast.parentNode) {
            toast.parentNode.removeChild(toast);
        }
    });
}

export function openModal(modalElement) {
    if (modalElement) modalElement.classList.add('open');
}

// vSphere-style amber band above the top bar, for conditions that must stay
// visible until fixed (e.g. factory password). Dismiss removes it for the
// current page load only; it returns on the next reload while the condition
// still holds.
export function showGlobalAlert(message) {
    let bar = document.getElementById('vc-global-alert');
    if (!bar) {
        bar = document.createElement('div');
        bar.id = 'vc-global-alert';
        bar.className = 'vc-global-alert';
        bar.innerHTML = `<i class="fa fa-triangle-exclamation"></i><span class="vc-ga-text"></span>
            <button class="vc-ga-close" title="Dismiss">&times;</button>`;
        bar.querySelector('.vc-ga-close').addEventListener('click', () => hideGlobalAlert());
        document.body.prepend(bar);
        document.body.classList.add('has-global-alert');
    }
    bar.querySelector('.vc-ga-text').textContent = message;
}

export function hideGlobalAlert() {
    document.getElementById('vc-global-alert')?.remove();
    document.body.classList.remove('has-global-alert');
}

export function closeModal(modalElement) {
    if (modalElement) modalElement.classList.remove('open');
}

