export function escapeHTML(str) {
    if (str === null || str === undefined) return '';
    return String(str).replace(/[&<>"']/g, function(match) {
        return {
            '&': '&amp;',
            '<': '&lt;',
            '>': '&gt;',
            '"': '&quot;',
            "'": '&#39;'
        }[match];
    });
}

// What an address looks like to the user. "down" comes from the server and also
// covers a reserved address whose device stopped answering.
export function ipLook(ip) {
    const down = Number(ip.down) === 1;
    if (ip.status !== 'reserved') return { cls: ip.status, label: ip.status };
    if (down) return { cls: 'offline', label: 'reserved, offline' };
    if (Number(ip.reachable) === 1) return { cls: 'reserved', label: 'reserved, online' };
    return { cls: 'reserved', label: 'reserved' };
}

export function ipBadge(ip) {
    const look = ipLook(ip);
    return `<span class="badge badge-${look.cls}">${look.label}</span>${Number(ip.watch) ? ' <i class="fa fa-eye vc-watch" title="Watched: checked every minute"></i>' : ''}`;
}

// The domain in the TLS certificate of an address, if it names this server. A
// wildcard certificate ("*.example.com") is shared by many servers and says
// nothing about which one this is, so it is left out of the lists.
export function certName(ip) {
    return ip.cert_name && !ip.cert_name.startsWith('*.') ? ip.cert_name : '';
}

// The name of an address; without one, the domain in its TLS certificate.
export function ipName(ip) {
    if (ip.hostname || !certName(ip)) return escapeHTML(ip.hostname);
    return `<span class="ip-cert" title="No name in DNS. This is the domain in its TLS certificate."><i class="fa fa-lock"></i> ${escapeHTML(ip.cert_name)}</span>`;
}

export function renderTagBadge(name, color = '#3b82f6') {
    if (!name) return '-';
    // The color goes into a style attribute: accept #rrggbb only.
    if (!/^#[0-9a-f]{6}$/i.test(color || '')) color = '#3b82f6';
    return `<span class="badge tag-badge-clickable" data-tag-name="${escapeHTML(name)}" style="background-color: ${color}20; color: ${color}; border: 1px solid ${color}40; padding: 3px 8px; border-radius: 12px; font-size: 0.8rem; font-weight: 500; display: inline-flex; align-items: center; gap: 4px; cursor: pointer; margin: 2px 2px 2px 0; white-space: nowrap;" title="Show everything with this tag"><i class="fa fa-tag" style="font-size:0.75rem;"></i> ${escapeHTML(name)}</span>`;
}

export function renderSubnetTagBadges(subnet) {
    if (!subnet) return '-';
    if (subnet.all_tags && subnet.all_tags.length > 0) {
        return `<div style="display:inline-flex;flex-wrap:wrap;gap:4px;align-items:center;">` + subnet.all_tags.map(t => renderTagBadge(t.name, t.color)).join('') + `</div>`;
    }
    if (subnet.tag_name) {
        return renderTagBadge(subnet.tag_name, subnet.tag_color);
    }
    return '-';
}
