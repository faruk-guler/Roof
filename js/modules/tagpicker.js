// Tag selection inside the forms of addresses, devices and monitors.
import { state } from './state.js';
import { escapeHTML, renderTagBadge } from './utils.js';

export function fillTagPicker(id, selected = [], disabled = false) {
    const box = document.getElementById(id);
    if (!state.tagsData.length) {
        box.innerHTML = '<small>No tags yet. Create them on the Tags page.</small>';
        return;
    }
    const chosen = new Set((selected || []).map(t => Number(t.id)));
    box.innerHTML = state.tagsData.map(t => {
        const color = /^#[0-9a-f]{6}$/i.test(t.color || '') ? t.color : '#3b82f6';
        return `<label style="--tag:${color};"><input type="checkbox" value="${Number(t.id)}" ${chosen.has(Number(t.id)) ? 'checked' : ''} ${disabled ? 'disabled' : ''}><span>${escapeHTML(t.name)}</span></label>`;
    }).join('');
}

export function pickedTags(id) {
    return [...document.querySelectorAll(`#${id} input:checked`)].map(i => Number(i.value));
}

export function tagBadges(tags) {
    return (tags || []).map(t => renderTagBadge(t.name, t.color)).join('');
}
