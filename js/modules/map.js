// Network map: the devices and the cables between them in one drawing. Devices
// are arranged as a tree from the router down until somebody drags one; from
// then on the positions are kept on the server, the same for everybody.
import { state, dom } from './state.js';
import { escapeHTML } from './utils.js';
import { showToast } from './ui.js';
import { loadView } from './navigation.js';
import { TYPE_ICONS, TYPE_LABELS, deviceStatusClass, openDevicePanel } from './topology.js';

const W = 180, H = 50;              // one device
const GAP_X = 28, GAP_Y = 60, ROW = H + 16;
const RANK = ['router', 'firewall', 'switch', 'patch_panel', 'other', 'storage', 'server', 'ups'];
const STATUS_TEXT = { active: 'up', offline: 'down', reserved: 'reserved, not seen', unknown: 'no IP address linked' };

let data = null;        // { devices, links, locations }
let pos = new Map();    // device id -> { x, y }
let view = { x: 0, y: 0, k: 1 };
let ends = new Set();   // devices with a single neighbour
let place = '';         // chosen location
let busy = false;       // a drag is going on
let stale = false;      // something changed during the drag

export async function renderMap() {
    await load();
    const isAdmin = state.userRole === 'admin';
    const used = new Set(data.devices.map(d => d.location_id).filter(Boolean));
    if (!data.locations.some(l => String(l.id) === place)) place = '';
    dom.contentArea.innerHTML = `
        <div class="animate-fade-in">
            <div class="content-header">
                <div>
                    <h2 class="content-title">Network Map</h2>
                    <p class="content-subtitle" id="map-summary"></p>
                </div>
                <div class="map-tools">
                    ${used.size > 1 ? `<select id="map-location" class="form-input" aria-label="Location"><option value="">All locations</option>${locationOptions()}</select>` : ''}
                    ${isAdmin ? '<button class="btn btn-secondary" id="map-auto"><i class="fa fa-sitemap"></i> Auto arrange</button>' : ''}
                </div>
            </div>
            <div class="map-box" id="map-box">
                <div class="map-canvas" id="map-canvas"></div>
                <div class="map-zoom">
                    <button data-zoom="1.25" title="Zoom in"><i class="fa fa-plus"></i></button>
                    <button data-zoom="0.8" title="Zoom out"><i class="fa fa-minus"></i></button>
                    <button data-zoom="fit" title="Show everything"><i class="fa fa-expand"></i></button>
                </div>
                <div class="map-legend">
                    <span><i class="topo-status-dot status-active"></i> up</span>
                    <span><i class="topo-status-dot status-offline"></i> down</span>
                    <span><i class="topo-status-dot status-reserved"></i> reserved</span>
                    <span><i class="topo-status-dot"></i> no IP</span>
                </div>
            </div>
        </div>`;

    const select = document.getElementById('map-location');
    if (select) {
        select.value = place;
        select.addEventListener('change', () => { place = select.value; draw(); fit(); });
    } else {
        place = '';
    }
    document.getElementById('map-auto')?.addEventListener('click', autoArrange);
    bindPanAndZoom(document.getElementById('map-box'));
    draw();
    fit();
}

// Redraws with fresh data and keeps the zoom.
export async function refreshMap() {
    if (state.currentView !== 'map' || !document.getElementById('map-canvas')) return;
    if (busy) { stale = true; return; }
    try {
        await load();
    } catch (err) { return; } // the next event tries again
    if (busy) { stale = true; return; }
    if (state.currentView === 'map' && document.getElementById('map-canvas')) draw();
}

async function load() {
    const res = await (await fetch('api.php?action=get_map')).json();
    if (res.status !== 'success') throw new Error(res.message);
    // Numbers arrive as text.
    const numbers = (rows, ...keys) => rows.forEach(row => keys.forEach(k => { row[k] = row[k] === null ? null : Number(row[k]); }));
    numbers(res.devices, 'id', 'location_id', 'map_x', 'map_y');
    numbers(res.links, 'a', 'b');
    numbers(res.locations, 'id', 'parent_id');
    data = res;
    const near = new Map();
    res.links.forEach(({ a, b }) => [[a, b], [b, a]].forEach(([x, y]) => near.set(x, (near.get(x) || new Set()).add(y))));
    ends = new Set([...near].filter(([, others]) => others.size === 1).map(([id]) => id));
    pos = positions(res.devices, res.links);
}

// ---------------------------------------------------------------------------
// Arranging
// ---------------------------------------------------------------------------

function positions(devices, links) {
    const saved = devices.filter(d => d.map_x !== null && d.map_y !== null);
    if (!saved.length) return arrange(devices, links);
    const out = new Map(saved.map(d => [d.id, { x: d.map_x, y: d.map_y }]));
    // New devices wait below the drawing until they get their place.
    grid(devices.filter(d => !out.has(d.id)), out);
    return out;
}

// Puts devices in rows below everything that already has a place.
function grid(devices, out) {
    const box = bounds([...out.values()]);
    const top = out.size ? box.bottom + GAP_Y : 0;
    const cols = Math.min(8, Math.max(4, Math.floor((box.right - box.left + GAP_X) / (W + GAP_X))));
    devices.forEach((d, i) => out.set(d.id, {
        x: box.left + (i % cols) * (W + GAP_X),
        y: top + Math.floor(i / cols) * ROW
    }));
}

function arrange(devices, links) {
    const out = new Map();
    const byId = new Map(devices.map(d => [d.id, d]));
    const near = new Map(devices.map(d => [d.id, new Set()]));
    links.forEach(l => { near.get(l.a)?.add(l.b); near.get(l.b)?.add(l.a); });
    // The most central device first: a router before a switch, then by cables.
    const rank = id => (RANK.indexOf(byId.get(id).type) + 1 || RANK.length) * 1000 - near.get(id).size;
    const order = ids => [...ids].sort((a, b) => rank(a) - rank(b) || byId.get(a).name.localeCompare(byId.get(b).name, undefined, { numeric: true }));

    const seen = new Set();
    let left = 0;
    for (const root of order(near.keys())) {
        if (seen.has(root) || !near.get(root).size) continue;
        const kids = new Map();
        const queue = [root];
        seen.add(root);
        for (let i = 0; i < queue.length; i++) {
            const mine = order(near.get(queue[i])).filter(id => !seen.has(id));
            mine.forEach(id => seen.add(id));
            kids.set(queue[i], mine);
            queue.push(...mine);
        }
        left += branch(root, left, 0, kids, out) + GAP_X * 3;
    }
    grid(order(near.keys()).filter(id => !seen.has(id)).map(id => byId.get(id)), out);
    return out;
}

// Places a device above everything that hangs on it; returns the width used.
// End devices are stacked in columns, so 48 servers do not make one long line.
function branch(id, x, y, kids, out) {
    const mine = kids.get(id);
    const ends = mine.filter(k => !kids.get(k).length);
    const below = y + H + GAP_Y;
    let width = 0;
    mine.filter(k => kids.get(k).length).forEach(k => { width += branch(k, x + width, below, kids, out) + GAP_X; });
    if (ends.length) {
        const cols = ends.length <= 4 ? 1 : Math.ceil(Math.sqrt(ends.length / 2));
        ends.forEach((k, i) => out.set(k, { x: x + width + (i % cols) * (W + GAP_X), y: below + Math.floor(i / cols) * ROW }));
        width += cols * (W + GAP_X);
    }
    width = Math.max(W, width - GAP_X);
    out.set(id, { x: x + (width - W) / 2, y });
    return width;
}

function bounds(points) {
    if (!points.length) return { left: 0, top: 0, right: 0, bottom: 0 };
    const xs = points.map(p => p.x), ys = points.map(p => p.y);
    return { left: Math.min(...xs), top: Math.min(...ys), right: Math.max(...xs) + W, bottom: Math.max(...ys) + H };
}

// ---------------------------------------------------------------------------
// Drawing
// ---------------------------------------------------------------------------

function locationOptions() {
    const walk = (parent, depth) => data.locations.filter(l => (l.parent_id || 0) === parent).map(l =>
        `<option value="${l.id}">${'\u00A0\u00A0'.repeat(depth)}${escapeHTML(l.name)}</option>${walk(l.id, depth + 1)}`).join('');
    return walk(0, 0);
}

function shownDevices() {
    if (!place) return data.devices;
    const inside = new Set([Number(place)]);
    for (let size = 0; size !== inside.size;) {
        size = inside.size;
        data.locations.forEach(l => { if (inside.has(l.parent_id)) inside.add(l.id); });
    }
    return data.devices.filter(d => inside.has(d.location_id));
}

function draw() {
    const canvas = document.getElementById('map-canvas');
    const devices = shownDevices();
    const byId = new Map(devices.map(d => [d.id, d]));

    // Several cables between the same two devices are one line with a number.
    const lines = new Map();
    data.links.filter(l => byId.has(l.a) && byId.has(l.b)).forEach(l => {
        const key = l.a < l.b ? `${l.a}-${l.b}` : `${l.b}-${l.a}`;
        if (!lines.has(key)) lines.set(key, { a: l.a, b: l.b, cables: [], down: 0, load: 0 });
        // What the monitored switches say about the ports at both ends
        const isDown = [l.a_state, l.b_state].some(s => s && s !== 'up');
        const loads = [l.a_load, l.b_load].filter(n => n !== null).map(Number);
        lines.get(key).down += isDown;
        lines.get(key).load = Math.max(lines.get(key).load, ...loads);
        const live = isDown ? ', port down' : loads.length ? `, load ${Math.max(...loads)}%` : l.a_state || l.b_state ? ', port up' : '';
        lines.get(key).cables.push(`${byId.get(l.a).name} / ${l.a_port}  ↔  ${byId.get(l.b).name} / ${l.b_port}  (${l.cable_type}${live})`);
    });

    const down = devices.filter(d => deviceStatusClass(d) === 'offline');
    const count = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;
    document.getElementById('map-summary').innerHTML = devices.length
        ? `${count(devices.length, 'device')}, ${count([...lines.values()].reduce((n, l) => n + l.cables.length, 0), 'cable')}${down.length ? `, <b class="map-down">${down.length} down</b>` : ''}. Click a device to open it${state.userRole === 'admin' ? ', drag it to move it' : ''}.`
        : 'Devices and the cables between them.';
    if (!devices.length) {
        canvas.innerHTML = `<div class="map-empty">${data.devices.length ? 'No devices at this location.' : 'No devices yet. Add devices and connect their cables under Racks &amp; Cabling; they appear here on their own.'}</div>`;
        return;
    }

    canvas.innerHTML = `
        <svg class="map-lines" width="1" height="1">${[...lines.values()].map(l => {
            const isDown = l.down === l.cables.length || [l.a, l.b].some(id => deviceStatusClass(byId.get(id)) === 'offline');
            return `<g class="map-line ${isDown ? 'is-down' : l.down || l.load >= 90 ? 'is-weak' : ''}" data-a="${l.a}" data-b="${l.b}">
                <title>${escapeHTML(l.cables.join('\n'))}</title><path class="map-hit"/><path class="map-wire"/>
                ${l.cables.length > 1 ? `<text>×${l.cables.length}</text>` : ''}</g>`;
        }).join('')}</svg>
        ${devices.map(nodeHtml).join('')}`;
    canvas.querySelectorAll('.map-node').forEach(bindNode);
    devices.forEach(d => moveNode(d.id));
}

function nodeHtml(d) {
    const status = deviceStatusClass(d);
    const type = TYPE_LABELS[d.type] || d.type;
    const title = [
        `${d.name} (${type})`, d.model,
        d.ip ? `${d.ip}: ${STATUS_TEXT[status]}` : STATUS_TEXT.unknown,
        d.ip && d.ip_last_seen ? `last seen ${d.ip_last_seen}` : '',
        d.ip ? (Number(d.ip_watch) ? 'checked every minute' : 'checked when its subnet is scanned') : '',
        d.rack_name ? `rack ${d.rack_name}` : ''
    ].filter(Boolean).join('\n');
    return `
        <button type="button" class="map-node status-${status}" data-id="${d.id}" title="${escapeHTML(title)}">
            <i class="fa ${TYPE_ICONS[d.type] || TYPE_ICONS.other}"></i>
            <span><b>${escapeHTML(d.name)}</b><small>${escapeHTML(d.ip || type)}</small></span>
            <em class="topo-status-dot status-${status}"></em>
        </button>`;
}

// The line of a cable. An end device is reached from the side, so the line does
// not run behind the ones stacked above it; two devices far apart in one row get
// an arc over those between them.
function wire(idA, idB) {
    let a = pos.get(idA), b = pos.get(idB);
    if (a.y > b.y) { [a, b] = [b, a]; [idA, idB] = [idB, idA]; }
    const ax = a.x + W / 2, ay = a.y + H / 2, bx = b.x + W / 2, by = b.y + H / 2;
    if (ends.has(idB) && b.y >= a.y + H + 30) {
        const side = b.x - GAP_X / 2;
        return { d: `M${ax} ${a.y + H}V${a.y + H + 18}H${side}V${by}H${b.x}`, x: side + 4, y: b.y - 2 };
    }
    if (b.y - a.y < H && Math.abs(ax - bx) > W + 2 * GAP_X) {
        const top = a.y - 24 - Math.abs(ax - bx) * 0.04;
        return { d: `M${ax} ${a.y}C${ax} ${top} ${bx} ${top} ${bx} ${b.y}`, x: (ax + bx) / 2 + 6, y: top + 8 };
    }
    return { d: `M${ax} ${ay}L${bx} ${by}`, x: (ax + bx) / 2 + 6, y: (ay + by) / 2 + 4 };
}

function moveNode(id) {
    const canvas = document.getElementById('map-canvas');
    const p = pos.get(id);
    canvas.querySelector(`.map-node[data-id="${id}"]`).style.transform = `translate(${p.x}px, ${p.y}px)`;
    canvas.querySelectorAll(`.map-line[data-a="${id}"], .map-line[data-b="${id}"]`).forEach(g => {
        const line = wire(Number(g.dataset.a), Number(g.dataset.b));
        g.querySelectorAll('path').forEach(p => p.setAttribute('d', line.d));
        const text = g.querySelector('text');
        if (text) {
            text.setAttribute('x', line.x);
            text.setAttribute('y', line.y);
        }
    });
}

// ---------------------------------------------------------------------------
// Mouse and touch
// ---------------------------------------------------------------------------

function bindNode(node) {
    const id = Number(node.dataset.id);
    let start = null, moved = false;

    // Pointing at a device brings out its cables and neighbours.
    const focus = (on) => {
        const canvas = document.getElementById('map-canvas');
        if (!canvas || busy) return;
        canvas.classList.toggle('has-focus', on);
        const near = new Set([id]);
        canvas.querySelectorAll('.map-line').forEach(g => {
            const mine = Number(g.dataset.a) === id || Number(g.dataset.b) === id;
            g.classList.toggle('focus', on && mine);
            if (mine) { near.add(Number(g.dataset.a)); near.add(Number(g.dataset.b)); }
        });
        canvas.querySelectorAll('.map-node').forEach(n => n.classList.toggle('focus', on && near.has(Number(n.dataset.id))));
    };
    node.addEventListener('mouseenter', () => focus(true));
    node.addEventListener('mouseleave', () => focus(false));

    node.addEventListener('pointerdown', (e) => {
        moved = panned = false;
        // A finger moves the map, not the device: too easy to do by accident.
        if (e.button !== 0 || e.pointerType === 'touch' || state.userRole !== 'admin') return;
        e.stopPropagation();
        start = { x: e.clientX, y: e.clientY, from: { ...pos.get(id) } };
        node.setPointerCapture(e.pointerId);
    });
    node.addEventListener('pointermove', (e) => {
        if (!start) return;
        const dx = e.clientX - start.x, dy = e.clientY - start.y;
        if (!moved && Math.hypot(dx, dy) < 5) return;
        moved = busy = true;
        node.classList.add('dragging');
        pos.set(id, { x: Math.round(start.from.x + dx / view.k), y: Math.round(start.from.y + dy / view.k) });
        moveNode(id);
    });
    const end = async (e) => {
        if (!start) return;
        const dragged = moved;
        if (e.type === 'pointercancel' && dragged) { pos.set(id, start.from); moveNode(id); }
        start = null;
        node.classList.remove('dragging');
        if (dragged && e.type === 'pointerup') {
            await post({ positions: [...pos].map(([key, p]) => ({ id: key, x: p.x, y: p.y })) }, false);
        }
        busy = false;
        if (stale) { stale = false; refreshMap(); }
    };
    node.addEventListener('pointerup', end);
    node.addEventListener('pointercancel', end);

    node.addEventListener('click', async () => {
        if (moved || panned) { moved = false; return; }
        const device = data.devices.find(d => d.id === id);
        if (device.rack_id) state.activeRackId = device.rack_id;
        await loadView('topology');
        await openDevicePanel(id);
    });
}

let panned = false; // the last press moved the map, so it was no click

function bindPanAndZoom(box) {
    let start = null;
    box.addEventListener('pointerdown', (e) => {
        panned = false;
        if (e.button !== 0 || e.target.closest('.map-zoom')) return;
        start = { id: e.pointerId, x: e.clientX - view.x, y: e.clientY - view.y, px: e.clientX, py: e.clientY };
    });
    box.addEventListener('pointermove', (e) => {
        if (!start || e.pointerId !== start.id) return;
        if (!panned) {
            if (Math.hypot(e.clientX - start.px, e.clientY - start.py) < 5) return;
            panned = true;
            box.setPointerCapture(e.pointerId);
            box.classList.add('panning');
        }
        view.x = e.clientX - start.x;
        view.y = e.clientY - start.y;
        applyView();
    });
    const end = () => { start = null; box.classList.remove('panning'); };
    box.addEventListener('pointerup', end);
    box.addEventListener('pointercancel', end);

    box.addEventListener('wheel', (e) => {
        e.preventDefault();
        const r = box.getBoundingClientRect();
        zoom(e.deltaY < 0 ? 1.12 : 1 / 1.12, e.clientX - r.left, e.clientY - r.top);
    }, { passive: false });
    box.querySelectorAll('[data-zoom]').forEach(b => b.addEventListener('click', () => {
        if (b.dataset.zoom === 'fit') fit();
        else zoom(Number(b.dataset.zoom), box.clientWidth / 2, box.clientHeight / 2);
    }));
}

function zoom(factor, x, y) {
    const k = Math.min(2.5, Math.max(0.1, view.k * factor));
    view = { k, x: x - (x - view.x) * k / view.k, y: y - (y - view.y) * k / view.k };
    applyView();
}

function fit() {
    const box = document.getElementById('map-box');
    const shown = shownDevices();
    if (!shown.length) { view = { x: 0, y: 0, k: 1 }; applyView(); return; }
    const b = bounds(shown.map(d => pos.get(d.id)));
    const w = b.right - b.left, h = b.bottom - b.top;
    const k = Math.min(1.1, Math.max(0.1, Math.min((box.clientWidth - 48) / w, (box.clientHeight - 90) / h)));
    view = { k, x: (box.clientWidth - w * k) / 2 - b.left * k, y: Math.max(24, (box.clientHeight - 40 - h * k) / 2) - b.top * k };
    applyView();
}

function applyView() {
    document.getElementById('map-canvas').style.transform = `translate(${view.x}px, ${view.y}px) scale(${view.k})`;
}

// ---------------------------------------------------------------------------
// Saving
// ---------------------------------------------------------------------------

async function autoArrange() {
    if (data.devices.some(d => d.map_x !== null) && !confirm('Arrange the map automatically? The positions set by hand are lost.')) return;
    if (!await post({ reset: true }, true)) return;
    await refreshMap();
    fit();
}

async function post(payload, announce) {
    let res;
    try {
        res = await (await fetch('api.php?action=save_map', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(payload)
        })).json();
    } catch (err) {
        res = { status: 'error', message: 'The map could not be saved' };
    }
    const ok = res.status === 'success';
    if (ok && payload.positions) {
        payload.positions.forEach(p => {
            const d = data.devices.find(x => x.id === p.id);
            if (d) { d.map_x = p.x; d.map_y = p.y; }
        });
    }
    if (!ok || announce) showToast(res.message, ok ? 'success' : 'error');
    return ok;
}
