// Monitoring, in three lists: addresses and servers inside and outside the
// network, switches with their ports, and websites with certificates and domains. The server checks every
// minute and announces changes.
import { state, dom } from './state.js';
import { escapeHTML } from './utils.js';
import { showToast, openModal, closeModal } from './ui.js';
import { openIpModal } from './modals.js';
import { loadView } from './navigation.js';
import { fillTagPicker, pickedTags, tagBadges } from './tagpicker.js';

const KINDS = {
    site: { label: 'Web address', placeholder: 'e.g. example.com' },
    tls: { label: 'Host and port', placeholder: 'e.g. mail.example.com:993' },
    tcp: { label: 'Host and port', placeholder: 'e.g. 10.0.0.5:22' },
    ping: { label: 'IP address or name', placeholder: 'e.g. 10.0.0.5' },
    dns: { label: 'Name to look up', placeholder: 'e.g. erp.company.local' },
    domain: { label: 'Domain name', placeholder: 'e.g. example.com' }
};

const LISTS = {
    addresses: { title: 'IP Addresses & Servers', add: 'Add Address', edit: 'Edit Address', kinds: ['ping', 'tcp'] },
    switches: { title: 'Switch Ports' },
    sites: { title: 'Websites & Domains', add: 'Add Website or Domain', edit: 'Edit Website or Domain', kinds: ['site', 'tls', 'dns', 'domain'] }
};
const switchBad = s => s.lost || s.problems.length > 0;
const isAddress = w => LISTS.addresses.kinds.includes(w.kind);

let formBound = false;

const certBad = w => w.cert_expires && (w.cert_problem || w.cert_days <= 7);
const domainBad = w => Boolean(w.domain_expires) && w.domain_days <= 7;
const hasProblem = w => w.state === 'down' || Boolean(certBad(w)) || domainBad(w);

export async function renderMonitors() {
    const data = await (await fetch('api.php?action=get_monitors')).json();
    if (data.status !== 'success') throw new Error(data.message);
    showBadge(data);
    const isAdmin = state.userRole === 'admin';
    const rank = w => (w.state === 'down' ? 0 : hasProblem(w) ? 1 : 2);
    const byRank = rows => rows.sort((a, b) => rank(a) - rank(b));

    dom.contentArea.innerHTML = `
        <div class="animate-fade-in">
            <div class="content-header">
                <div>
                    <h2 class="content-title">Monitoring</h2>
                    <p class="content-subtitle">Checked every minute. Certificates and domains warn 30, 14, 7 and 1 day before they expire.</p>
                </div>
            </div>
            ${data.internet_lost ? '<p class="vc-note"><i class="fa fa-triangle-exclamation"></i> No internet connection. Public addresses show their state from before it was lost.</p>' : ''}
            ${listHtml('addresses', ['Name', 'Network', 'Status', 'Response', 'Last check', 'Actions'], isAdmin)}
            ${listHtml('switches', ['Device', 'Status', 'Ports up', 'Busiest port', 'Last check', 'Actions'], isAdmin)}
            ${listHtml('sites', ['Name', 'Status', 'Response', 'Certificate', 'Domain', 'Last check', 'Actions'], isAdmin)}
        </div>`;

    fillList('addresses', byRank([...data.addresses.map(ip => ({ ...ip, watched: true })), ...data.monitors.filter(isAddress)]),
        w => (w.watched ? watchedRow(w, isAdmin) : monitorRow(w, isAdmin)),
        'No address is checked yet. Add one here, or tick "Watch this address" on an IP of a subnet.');
    fillList('switches', data.switches.sort((a, b) => switchBad(b) - switchBad(a)), s => switchRow(s, isAdmin),
        'No switch is monitored yet. Tick "Monitor ports" in the form of a device under Racks &amp; Cabling.');
    const sites = data.monitors.filter(w => !isAddress(w));
    const shorts = sites.map(shortName);
    // The address in full only where the short one stands for several entries.
    sites.forEach((w, i) => { w.repeated = shorts.filter(s => s === shorts[i]).length > 1; });
    fillList('sites', byRank(sites), w => monitorRow(w, isAdmin), 'No website or domain is checked yet.');
    bindForm();
}

function listHtml(key, headings, isAdmin) {
    return `
        <div class="panel vc-monitors">
            <div class="panel-header">
                <h3 class="panel-title">${LISTS[key].title}</h3>
                ${isAdmin && LISTS[key].add ? `<button class="btn" id="btn-add-${key}"><i class="fa fa-plus"></i> ${LISTS[key].add}</button>` : ''}
            </div>
            <div class="table-container">
                <table class="custom-table" id="${key}-table">
                    <thead><tr>${headings.map(h => `<th>${h}</th>`).join('')}</tr></thead>
                    <tbody></tbody>
                </table>
            </div>
        </div>`;
}

function fillList(key, rows, makeRow, emptyText) {
    const table = document.getElementById(`${key}-table`);
    const tbody = table.querySelector('tbody');
    if (!rows.length) tbody.innerHTML = `<tr><td colspan="${table.querySelectorAll('th').length}" class="vc-empty-td">${emptyText}</td></tr>`;
    rows.forEach(w => tbody.appendChild(makeRow(w)));
    document.getElementById(`btn-add-${key}`)?.addEventListener('click', () => openForm(null, key));
}

// An address of a subnet with "Watch this address": it is edited in its own form.
function watchedRow(ip, isAdmin) {
    const tr = document.createElement('tr');
    tr.innerHTML = `
        <td><b>${escapeHTML(ip.hostname || ip.ip)}</b><div class="vc-sub">${ip.hostname ? `${escapeHTML(ip.ip)}, ` : ''}subnet <a href="#" data-do="subnet">${escapeHTML(ip.subnet_name)}</a></div>${tagBadges(ip.tags)}</td>
        <td>${ip.network}</td>
        <td>${ip.state === 'up' ? '<span class="badge badge-active">up</span>'
            : ip.state === 'down' ? `<span class="badge badge-offline">down</span>${ip.last_seen ? `<div class="vc-sub">last seen ${escapeHTML(ip.last_seen)}</div>` : ''}`
            : '<span class="badge badge-free">not seen yet</span>'}</td>
        <td>-</td>
        <td class="vc-when">${ip.state === 'up' ? escapeHTML(ip.last_seen) : '-'}</td>
        <td>${isAdmin ? `
            <button class="action-btn" data-do="check" title="Check now"><i class="fa fa-rotate"></i></button>
            <button class="action-btn" data-do="edit" title="Edit"><i class="fa-regular fa-pen-to-square"></i></button>
            <button class="action-btn action-btn-danger" data-do="stop" title="Stop watching"><i class="fa-regular fa-eye-slash"></i></button>` : '-'}</td>`;

    tr.querySelector('[data-do=subnet]').addEventListener('click', (e) => {
        e.preventDefault();
        loadView('subnet', { id: ip.subnet_id });
    });
    tr.querySelector('[data-do=check]')?.addEventListener('click', async (e) => {
        e.currentTarget.disabled = true;
        await post(`ping_ip&ip=${encodeURIComponent(ip.ip)}&subnet_id=${ip.subnet_id}`, {});
        refreshMonitors();
    });
    tr.querySelector('[data-do=edit]')?.addEventListener('click', () => openIpModal(ip));
    tr.querySelector('[data-do=stop]')?.addEventListener('click', async () => {
        if (!confirm(`Stop watching ${ip.hostname || ip.ip}? The address stays in its subnet.`)) return;
        const { id, subnet_id, status, hostname, mac, description } = ip;
        if (await post('save_ip', { id, subnet_id, ip: ip.ip, status, hostname, mac, description, watch: false })) refreshMonitors();
    });
    return tr;
}

function switchRow(s, isAdmin) {
    const tr = document.createElement('tr');
    const badge = s.lost ? ['offline', 'no SNMP'] : !s.checked_at ? ['free', 'not checked'] : s.problems.length ? ['offline', `${s.problems.length} problem${s.problems.length === 1 ? '' : 's'}`] : ['active', 'ok'];
    const more = s.problems.length > 3 ? `<div class="vc-sub">and ${s.problems.length - 3} more</div>` : '';
    tr.innerHTML = `
        <td><b><a href="#" data-do="open">${escapeHTML(s.name)}</a></b><div class="vc-sub">${escapeHTML(s.ip) || 'no IP address linked'}</div></td>
        <td><span class="badge badge-${badge[0]}">${badge[1]}</span>${s.error ? `<div class="vc-sub">${escapeHTML(s.error)}</div>` : s.problems.slice(0, 3).map(p => `<div class="vc-sub">${escapeHTML(p)}</div>`).join('') + more}</td>
        <td>${s.total ? `${s.up} of ${s.total}` : '-'}</td>
        <td>${s.busiest && !s.lost ? `${s.busiest_load}%<div class="vc-sub">${escapeHTML(s.busiest)}</div>` : '-'}</td>
        <td class="vc-when">${escapeHTML(s.checked_at) || '-'}</td>
        <td><button class="action-btn" data-do="open" title="Show the ports"><i class="fa fa-table-list"></i></button>
            ${isAdmin ? '<button class="action-btn" data-do="check" title="Check now"><i class="fa fa-rotate"></i></button>' : ''}</td>`;
    tr.querySelectorAll('[data-do=open]').forEach(el => el.addEventListener('click', (e) => {
        e.preventDefault();
        loadView('ports', { id: s.id });
    }));
    tr.querySelector('[data-do=check]')?.addEventListener('click', async (e) => {
        e.currentTarget.disabled = true;
        await post('check_ports', { device_id: s.id });
        refreshMonitors();
    });
    return tr;
}

// The bare domain: without https://, www. and the usual port.
function shortName(w) {
    let text = w.target;
    if (w.kind === 'dns') text = text.split('@')[0];
    if (w.kind === 'tls') text = text.replace(/:443$/, '');
    if (w.kind === 'site') text = text.replace(/^https?:\/\//, '');
    return text.replace(/^www\./, '');
}

function siteName(w, detail) {
    const short = escapeHTML(shortName(w));
    const title = escapeHTML(w.name === w.target ? w.target : `${w.name}: ${w.target.replace('@', ', DNS server ')}`);
    return `<b title="${title}">${w.kind === 'site' ? `<a href="${escapeHTML(w.target)}" target="_blank" rel="noopener noreferrer">${short}</a>` : short}</b>
        ${w.repeated ? `<div class="vc-sub">${detail}</div>` : ''}`;
}

function monitorRow(w, isAdmin) {
    const tr = document.createElement('tr');
    const [dnsName, dnsServer] = w.target.split('@');
    const link = w.kind === 'site'
        ? `<a href="${escapeHTML(w.target)}" target="_blank" rel="noopener noreferrer">${escapeHTML(w.target)}</a>`
        : w.kind === 'dns' ? `${escapeHTML(dnsName)} (DNS server ${escapeHTML(dnsServer)})`
        : `${escapeHTML(w.target)} (${{ tls: 'certificate', tcp: 'port', ping: 'ping', domain: 'domain' }[w.kind]})`;
    tr.innerHTML = `
        <td>${isAddress(w) ? `<b>${escapeHTML(w.name)}</b><div class="vc-sub">${link}</div>` : siteName(w, link)}${tagBadges(w.tags)}</td>
        ${isAddress(w) ? `<td>${w.network || '-'}</td>` : ''}
        <td>${stateHtml(w)}</td>
        <td style="white-space:nowrap;">${w.state === 'up' ? `${escapeHTML(w.response_ms)} ms` : '-'}</td>
        ${isAddress(w) ? '' : `<td>${certHtml(w)}</td><td>${domainHtml(w)}</td>`}
        <td class="vc-when">${escapeHTML(w.checked_at) || '-'}</td>
        <td>${isAdmin ? `
            <button class="action-btn" data-do="check" title="Check now"><i class="fa fa-rotate"></i></button>
            <button class="action-btn" data-do="edit" title="Edit"><i class="fa-regular fa-pen-to-square"></i></button>
            <button class="action-btn action-btn-danger" data-do="delete" title="Delete"><i class="fa-regular fa-trash-can"></i></button>` : '-'}</td>`;

    tr.querySelector('[data-do=check]')?.addEventListener('click', async (e) => {
        e.currentTarget.disabled = true;
        if (await post('check_monitor', { id: w.id })) refreshMonitors();
    });
    tr.querySelectorAll('[data-host]').forEach(a => a.addEventListener('click', (e) => {
        e.preventDefault();
        openIpModal(w.hosts[a.dataset.host].record);
    }));
    tr.querySelector('[data-do=edit]')?.addEventListener('click', () => openForm(w));
    tr.querySelector('[data-do=delete]')?.addEventListener('click', async () => {
        if (confirm(`Stop checking ${w.name} and remove it from the list?`) && await post('delete_monitor', { id: w.id })) refreshMonitors();
    });
    return tr;
}

// The addresses behind the entry. Those in the inventory open their record.
function hostsHtml(w) {
    if (w.kind === 'dns' && w.state === 'down') return ''; // the error names them
    const parts = (w.hosts || []).map((h, i) => {
        if (!h.record) return w.answer ? escapeHTML(h.ip) : ''; // typed in as an address: it is in the first column
        const name = h.record.device_name || h.record.hostname;
        return `<a href="#" data-host="${i}" title="Open the record in subnet ${escapeHTML(h.record.subnet_name)}">${escapeHTML(h.ip)}</a>${name ? ` (${escapeHTML(name)})` : ''}`;
    }).filter(Boolean);
    return parts.length ? `<div class="vc-sub">${parts.join(', ')}</div>` : '';
}

function stateHtml(w) {
    if (w.kind === 'domain') return '-';
    if (w.state === 'new') return '<span class="badge badge-free">not checked</span>';
    const domain = isAddress(w) && domainBad(w) ? `<div class="vc-sub vc-bad">its domain ${w.domain_days < 0 ? 'has expired' : `expires in ${w.domain_days} day(s)`}</div>` : '';
    const since = `<div class="vc-sub">since ${escapeHTML(w.changed_at)}</div>${domain}`;
    return w.state === 'up'
        ? `<span class="badge badge-active">up</span>${hostsHtml(w)}${since}`
        : `<span class="badge badge-offline">down</span><div class="vc-sub">${escapeHTML(w.error)}</div>${hostsHtml(w)}${since}`;
}

function certHtml(w) {
    if (!w.cert_expires) return '-';
    return expiryHtml(w.cert_days, w.cert_expires, certBad(w), w.cert_issuer,
        w.cert_problem !== 'Expired' ? w.cert_problem : '');
}

function domainHtml(w) {
    if (!w.domain) return '-'; // an IP address or an internal name
    if (w.domain_error && w.domain_manual && w.domain_expires.startsWith(w.domain_manual)) {
        return expiryHtml(w.domain_days, w.domain_expires, domainBad(w), 'entered by hand', '');
    }
    if (w.domain_expires) return expiryHtml(w.domain_days, w.domain_expires, domainBad(w), w.domain_registrar, w.domain_error);
    return `<span class="vc-pill">${w.domain_error ? 'unknown' : 'asking...'}</span>
        <div class="vc-sub">${escapeHTML(w.domain_error)}</div>`;
}

function expiryHtml(daysLeft, expires, bad, by, problem) {
    const days = Number(daysLeft);
    const tone = bad ? 'off' : days <= 30 ? 'res' : '';
    const text = days < 0 ? 'expired' : `${days} day${days === 1 ? '' : 's'} left`;
    return `<span class="vc-pill ${tone}">${text}</span>
        <div class="vc-date" title="${days < 0 ? 'Expired on' : 'Valid until'} this day">${escapeHTML(expires.slice(0, 10).split('-').reverse().join('.'))}</div>
        ${by ? `<div class="vc-sub">${escapeHTML(by)}</div>` : ''}
        ${problem ? `<div class="vc-sub vc-bad">${escapeHTML(problem)}</div>` : ''}`;
}

// Number next to the menu entry: entries that are down or whose certificate or
// domain needs attention.
function showBadge({ monitors, addresses, switches }) {
    const badge = document.getElementById('nav-monitors-count');
    const n = [...monitors, ...addresses].filter(hasProblem).length + switches.filter(switchBad).length;
    badge.textContent = n;
    badge.hidden = n === 0;
}

export async function refreshMonitors() {
    if (state.currentView === 'monitors') {
        await renderMonitors();
        return;
    }
    try {
        const data = await (await fetch('api.php?action=get_monitors')).json();
        if (data.status === 'success') showBadge(data);
    } catch (err) { /* the next event tries again */ }
}

function openForm(w, key = isAddress(w) ? 'addresses' : 'sites') {
    const list = LISTS[key];
    document.getElementById('monitor-modal-title').textContent = w ? list.edit : list.add;
    for (const option of document.getElementById('monitor-kind').options) {
        option.hidden = option.disabled = !list.kinds.includes(option.value);
    }
    document.getElementById('monitor-id').value = w ? w.id : '';
    document.getElementById('monitor-kind').value = w ? w.kind : list.kinds[0];
    const [target, dnsServer] = w && w.kind === 'dns' ? w.target.split('@') : [w ? w.target : '', ''];
    document.getElementById('monitor-target').value = target;
    document.getElementById('monitor-dns-server').value = dnsServer;
    document.getElementById('monitor-expected').value = w ? w.expected : '';
    document.getElementById('monitor-name').value = w ? w.name : '';
    document.getElementById('monitor-domain-expires').value = (w && w.domain_manual) || '';
    fillTagPicker('monitor-tags', w ? w.tags : []);
    showKind();
    openModal(document.getElementById('monitor-modal'));
    document.getElementById('monitor-target').focus();
}

const hasDomainDate = kind => kind === 'site' || kind === 'tls' || kind === 'domain';

function showKind() {
    const value = document.getElementById('monitor-kind').value;
    const kind = KINDS[value];
    document.getElementById('monitor-dns-group').style.display = value === 'dns' ? '' : 'none';
    document.getElementById('monitor-dns-server').required = value === 'dns';
    document.getElementById('monitor-domain-group').style.display = hasDomainDate(value) ? '' : 'none';
    document.getElementById('monitor-target-label').textContent = kind.label;
    document.getElementById('monitor-target').placeholder = kind.placeholder;
}

// Names such as "çiçek.com" travel as "xn--..."; the browser knows how.
function asciiTarget(kind, text) {
    const value = text.trim();
    if (/^[\x20-\x7e]*$/.test(value)) return value;
    try {
        const url = new URL(value.includes('://') ? value : `https://${value}`);
        return kind === 'site' ? url.href : url.host;
    } catch (err) {
        return value;
    }
}

function bindForm() {
    if (formBound) return;
    formBound = true;
    document.getElementById('monitor-kind').addEventListener('change', showKind);
    document.getElementById('monitor-form').addEventListener('submit', async (e) => {
        e.preventDefault();
        const button = e.target.querySelector('button[type=submit]');
        const label = button.textContent;
        const kind = document.getElementById('monitor-kind').value;
        button.disabled = true;
        button.textContent = 'Checking...';
        const saved = await post('save_monitor', {
            id: document.getElementById('monitor-id').value,
            kind,
            target: asciiTarget(kind, document.getElementById('monitor-target').value),
            dns_server: document.getElementById('monitor-dns-server').value,
            expected: document.getElementById('monitor-expected').value,
            name: document.getElementById('monitor-name').value,
            ...(hasDomainDate(kind) ? { domain_expires: document.getElementById('monitor-domain-expires').value } : {}),
            tag_ids: pickedTags('monitor-tags')
        });
        button.disabled = false;
        button.textContent = label;
        if (!saved) return;
        closeModal(document.getElementById('monitor-modal'));
        refreshMonitors();
    });
}

async function post(action, payload) {
    try {
        const res = await fetch(`api.php?action=${action}`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(payload)
        });
        const data = await res.json();
        showToast(data.message, data.status === 'success' ? 'success' : 'error');
        return data.status === 'success';
    } catch (err) {
        showToast('Operation failed', 'error');
        return false;
    }
}
