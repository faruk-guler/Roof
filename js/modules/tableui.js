// Shared vCenter-style table furniture: selection column, toolbar pager and CSV
// export. Every list view (IP addresses, Users & Roles) uses these
// helpers so the markup, the pager maths and the selection behaviour stay
// identical instead of being re-implemented per view.

export const PAGE_SIZE = 50;

// slicePage clamps the offset (rows can disappear between renders) and returns
// the visible window plus the real total.
export function slicePage(rows, offset, limit = PAGE_SIZE) {
    const all = Array.isArray(rows) ? rows : [];
    const safe = offset >= all.length ? 0 : Math.max(0, offset);
    return { rows: all.slice(safe, safe + limit), total: all.length, offset: safe };
}

export function pagerHtml(total, offset, limit) {
    const from = total === 0 ? 0 : offset + 1;
    const to = Math.min(total, offset + limit);
    return `
        <div class="vc-pager">
            <button class="btn btn-secondary" data-page="prev"${offset <= 0 ? ' disabled' : ''} title="Previous page"><i class="fa fa-chevron-left"></i></button>
            <button class="btn btn-secondary" data-page="next"${to >= total ? ' disabled' : ''} title="Next page"><i class="fa fa-chevron-right"></i></button>
            <span class="vc-pager-count">${from}&ndash;${to} of ${total}</span>
        </div>`;
}

// wirePager attaches the prev/next buttons; onMove receives the new offset.
export function wirePager(root, offset, limit, total, onMove) {
    const prev = root.querySelector('[data-page="prev"]');
    const next = root.querySelector('[data-page="next"]');
    if (prev) prev.addEventListener('click', () => onMove(Math.max(0, offset - limit)));
    if (next) next.addEventListener('click', () => { if (offset + limit < total) onMove(offset + limit); });
}

export function selectedIds(root) {
    return Array.from(root.querySelectorAll('.vc-check[data-id]:checked'))
        .map(box => Number(box.dataset.id))
        .filter(n => n > 0);
}

// wireSelection keeps the header checkbox in sync with the rows and reports the
// selection size so the toolbar can enable/disable bulk buttons.
export function wireSelection(root, onCount) {
    const all = root.querySelector('[data-check-all]');
    const boxes = () => Array.from(root.querySelectorAll('.vc-check[data-id]:not(:disabled)'));
    const report = () => { if (onCount) onCount(selectedIds(root).length); };

    if (all) {
        all.addEventListener('change', () => {
            boxes().forEach(box => { box.checked = all.checked; });
            report();
        });
    }
    boxes().forEach(box => box.addEventListener('change', () => {
        const list = boxes();
        if (all) all.checked = list.length > 0 && list.every(b => b.checked);
        report();
    }));
    report();
}

// downloadCsv builds the file in the browser.
export function downloadCsv(filename, headers, rows) {
    const cell = v => {
        let s = (v === null || v === undefined) ? '' : String(v);
        // A leading apostrophe keeps spreadsheets from running the value as a formula.
        if (/^[=+\-@\t\r]./.test(s)) s = `'${s}`;
        return /[",\n;]/.test(s) ? '"' + s.replace(/"/g, '""') + '"' : s;
    };
    const lines = [headers.map(cell).join(',')].concat((rows || []).map(r => r.map(cell).join(',')));
    const blob = new Blob(['\uFEFF' + lines.join('\r\n')], { type: 'text/csv;charset=utf-8;' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
}
