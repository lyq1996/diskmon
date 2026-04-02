/**
 * DiskMon Dashboard Module
 * Encapsulates all dashboard functionality: collection, modal management, 
 * history navigation, SMART rendering, and trend visualization.
 */

(function() {
    'use strict';

    // Private state
    let _disk = '';
    let _history = [];
    let _histIdx = 0;
    let _currentData = null;
    let _rawMode = false;
    let _lastFocused = null;
    let _modalKeyHandler = null;

    // ============================================================
    // Collection API
    // ============================================================

    window.collectNow = function() {
        const msg = document.getElementById('status-msg');
        const btn = document.getElementById('collect-btn');
        msg.className = 'is-loading';
        msg.textContent = 'Collecting...';
        msg.style.display = 'inline';
        btn.disabled = true;

        fetch('/api/collect', { method: 'POST' })
            .then(r => r.json())
            .then(() => {
                msg.className = '';
                msg.textContent = 'Collection started. Refreshing shortly...';
                setTimeout(() => { location.reload(); }, 1800);
            })
            .catch(() => {
                msg.className = '';
                msg.textContent = 'Collection failed';
                btn.disabled = false;
            });
    };

    // Auto-reload every 60s, but skip if details modal is open
    setInterval(() => {
        if (!_disk) location.reload();
    }, 60000);

    // ============================================================
    // Modal Management
    // ============================================================

    window.showDetails = function(disk) {
        _lastFocused = document.activeElement;
        _disk = disk;
        _history = [];
        _histIdx = 0;
        _currentData = null;
        _rawMode = false;

        document.getElementById('btn-raw-toggle').textContent = 'Raw JSON';
        document.getElementById('modal-disk-name').textContent = disk;
        document.getElementById('details-modal').style.display = 'flex';
        document.getElementById('details-trend').style.display = 'none';
        document.getElementById('details-content').innerHTML = '<div class="loading">Loading…</div>';
        document.body.style.overflow = 'hidden';
        document.getElementById('details-modal-panel').focus();

        if (!_modalKeyHandler) {
            _modalKeyHandler = e => {
                if (_disk && e.key === 'Escape') {
                    e.preventDefault();
                    closeDetails();
                    return;
                }
                if (_disk && e.key === 'Tab') {
                    const panel = document.getElementById('details-modal-panel');
                    const focusables = panel.querySelectorAll('button, select, [href], [tabindex]:not([tabindex="-1"])');
                    if (!focusables.length) return;
                    const first = focusables[0];
                    const last = focusables[focusables.length - 1];
                    if (e.shiftKey && document.activeElement === first) {
                        last.focus();
                        e.preventDefault();
                    } else if (!e.shiftKey && document.activeElement === last) {
                        first.focus();
                        e.preventDefault();
                    }
                }
            };
            document.addEventListener('keydown', _modalKeyHandler);
        }

        fetch('/api/smart/history?disk=' + encodeURIComponent(disk) + '&limit=200')
            .then(r => r.json())
            .then(d => {
                _history = (d.data && d.data.records) || [];
                updateHistoryNav();
                if (_history.length > 0) {
                    loadRecord(_history[0].id);
                } else {
                    document.getElementById('details-content').innerHTML = '<div class="err-msg">No data available for this disk.</div>';
                }
            })
            .catch(() => {
                document.getElementById('details-content').innerHTML = '<div class="err-msg">Failed to load history.</div>';
            });
    };

    window.closeDetails = function() {
        document.getElementById('details-modal').style.display = 'none';
        document.body.style.overflow = '';
        _disk = '';
        document.getElementById('details-trend').innerHTML = '';
        document.getElementById('details-content').innerHTML = '';
        document.getElementById('collect-btn').disabled = false;
        if (_lastFocused && typeof _lastFocused.focus === 'function') {
            _lastFocused.focus();
        }
    };

    window.overlayClick = function(e) {
        if (e.target === document.getElementById('details-modal')) closeDetails();
    };

    // ============================================================
    // History Navigation
    // ============================================================

    function updateHistoryNav() {
        const n = _history.length;
        const idx = _histIdx;
        document.getElementById('hist-prev').disabled = (idx <= 0);
        document.getElementById('hist-next').disabled = (idx >= n - 1);
        document.getElementById('hist-count').textContent = n > 0 
            ? (idx + 1) + ' / ' + n + ' snapshots' 
            : 'No snapshots';

        const sel = document.getElementById('hist-select');
        sel.innerHTML = '';
        _history.forEach((rec, i) => {
            const opt = document.createElement('option');
            opt.value = rec.id;
            opt.textContent = fmtDate(rec.collected_at) + (i === 0 ? '  (Latest)' : '');
            opt.selected = (i === idx);
            sel.appendChild(opt);
        });
    }

    window.navHistory = function(delta) {
        const next = _histIdx + delta;
        if (next < 0 || next >= _history.length) return;
        _histIdx = next;
        updateHistoryNav();
        loadRecord(_history[_histIdx].id);
    };

    window.selectHistory = function() {
        const id = parseInt(document.getElementById('hist-select').value, 10);
        const idx = _history.findIndex(r => r.id === id);
        if (idx < 0) return;
        _histIdx = idx;
        updateHistoryNav();
        loadRecord(id);
    };

    function loadRecord(id) {
        document.getElementById('details-content').innerHTML = '<div class="loading">Loading…</div>';
        document.getElementById('details-trend').style.display = 'none';
        fetch('/api/smart/record?id=' + id)
            .then(r => {
                if (!r.ok) throw new Error('HTTP ' + r.status);
                return r.json();
            })
            .then(data => {
                _currentData = (data && data.data && data.data.record) ? data.data.record : data;
                _rawMode ? showRaw() : renderSMART(_currentData);
            })
            .catch(() => {
                document.getElementById('details-content').innerHTML = '<div class="err-msg">Failed to load record.</div>';
            });
    }

    window.toggleRawView = function() {
        _rawMode = !_rawMode;
        document.getElementById('btn-raw-toggle').textContent = _rawMode ? 'Formatted' : 'Raw JSON';
        if (!_currentData) return;
        if (_rawMode) {
            showRaw();
        } else {
            renderSMART(_currentData);
        }
    };

    function showRaw() {
        document.getElementById('details-content').innerHTML =
            '<pre class="raw-pre">' + escHtml(JSON.stringify(_currentData, null, 2)) + '</pre>';
    }

    // ============================================================
    // SMART Renderer
    // ============================================================

    function renderSMART(data) {
        let html = '';
        const scalarKeys = [], complexKeys = [];
        Object.keys(data).forEach(k => {
            (isComplex(data[k]) ? complexKeys : scalarKeys).push(k);
        });

        if (scalarKeys.length > 0) {
            const scalarObj = {};
            scalarKeys.forEach(k => { scalarObj[k] = data[k]; });
            html += makeSection('Overview', renderObject(scalarObj, '', 1), true);
        }
        complexKeys.forEach(k => {
            html += makeSection(fmtKey(k), renderValue(data[k], k, 0), false);
        });
        document.getElementById('details-content').innerHTML = html || '<div class="err-msg">No data.</div>';
    }

    function isComplex(v) { 
        return v !== null && typeof v === 'object'; 
    }

    function makeSection(title, bodyHtml, openByDefault) {
        const open = openByDefault !== false;
        return '<div class="detail-section">' +
            '<div class="detail-section-header' + (open ? ' is-open' : '') + '" onclick="toggleSection(this)">' +
            '<span class="detail-section-arrow">' + (open ? '▾' : '▸') + '</span>' +
            escHtml(title) +
            '</div>' +
            '<div class="detail-section-body" style="' + (open ? '' : 'display:none') + '">' +
            bodyHtml +
            '</div>' +
            '</div>';
    }

    window.toggleSection = function(hdr) {
        const body = hdr.nextElementSibling;
        const arrow = hdr.querySelector('.detail-section-arrow');
        const open = body.style.display !== 'none';
        body.style.display = open ? 'none' : '';
        arrow.innerHTML = open ? '▸' : '▾';
        hdr.classList.toggle('is-open', !open);
    };

    function renderValue(val, path, depth) {
        if (val === null || val === undefined) return '<span class="val-null">—</span>';
        if (typeof val === 'boolean') return val
            ? '<span class="bool-true">✓ true</span>'
            : '<span class="bool-false">✗ false</span>';
        if (typeof val === 'number') return renderNum(val, path);
        if (typeof val === 'string') return '<span class="val-str">' + escHtml(val) + '</span>';
        if (Array.isArray(val)) return renderArr(val, path, depth);
        if (typeof val === 'object') {
            if (depth >= 2) return renderCompact(val, path);
            return renderObject(val, path, depth + 1);
        }
        return escHtml(String(val));
    }

    function renderNum(val, path) {
        const btn = isTrendablePath(path)
            ? ' <button class="btn-trend" data-path="' + escAttr(path) + '" onclick="onTrendClick(this)" title="View trend: ' + escAttr(path) + '">📈</button>'
            : '';
        return '<span class="val-num">' + val + '</span>' + btn;
    }

    function isTrendablePath(path) {
        if (!path) return false;
        if (/^ata_smart_attributes\.table\.\d+\./.test(path)) return true;
        if (path.startsWith('nvme_smart_health_information_log.')) return true;
        if (path.startsWith('scsi_error_counter_log.')) return true;
        if (path.startsWith('scsi_grown_defect_list')) return true;
        if (path === 'temperature.current') return true;
        if (path === 'power_on_time.hours') return true;
        if (path === 'power_cycle_count') return true;
        if (path === 'rotation_rate') return true;
        return false;
    }

    function renderObject(obj, pathPrefix, depth) {
        const keys = Object.keys(obj);
        if (keys.length === 0) return '<span class="val-null">{ }</span>';
        let html = '<table class="kv-table">';
        keys.forEach(k => {
            const cp = pathPrefix ? pathPrefix + '.' + k : k;
            html += '<tr><td class="kv-key">' + escHtml(k) + '</td><td class="kv-val">' +
                renderValue(obj[k], cp, depth) + '</td></tr>';
        });
        return html + '</table>';
    }

    function renderCompact(obj, pathPrefix) {
        const parts = Object.keys(obj).map(k => {
            const v = obj[k];
            const cp = pathPrefix ? pathPrefix + '.' + k : k;
            let vHtml;
            if (typeof v === 'number')  vHtml = renderNum(v, cp);
            else if (typeof v === 'boolean') vHtml = v ? '<span class="bool-true">✓</span>' : '<span class="bool-false">✗</span>';
            else if (v === null)         vHtml = '<span class="val-null">—</span>';
            else                         vHtml = '<span class="val-str">' + escHtml(String(v)) + '</span>';
            return '<span class="co-key">' + escHtml(k) + ':</span> ' + vHtml;
        });
        return '<span class="compact-obj">' + parts.join('&nbsp;&nbsp;') + '</span>';
    }

    function renderArr(arr, path, depth) {
        if (arr.length === 0) return '<span class="val-null">[ ]</span>';
        if (depth < 2 && isComplex(arr[0]) && !Array.isArray(arr[0])) {
            return renderArrTable(arr, path, depth);
        }
        if (arr.length <= 12 && arr.every(v => !isComplex(v))) {
            return arr.map((v, i) => renderValue(v, path + '.' + i, depth)).join(', ');
        }
        return '<span class="val-null">[' + arr.length + ' items]</span>';
    }

    function renderArrTable(arr, path, depth) {
        const cols = Object.keys(arr[0]);
        let html = '<div class="table-wrap"><table class="arr-table"><thead><tr>';
        cols.forEach(c => { html += '<th>' + escHtml(c) + '</th>'; });
        html += '</tr></thead><tbody>';
        arr.forEach((item, i) => {
            html += '<tr>';
            cols.forEach(c => {
                const cp = path + '.' + i + '.' + c;
                html += '<td>' + renderValue(item[c], cp, depth + 1) + '</td>';
            });
            html += '</tr>';
        });
        return html + '</tbody></table></div>';
    }

    // ============================================================
    // Trend Chart
    // ============================================================

    window.onTrendClick = function(btn) {
        showTrend(btn.getAttribute('data-path'));
    };

    function showTrend(path) {
        const tDiv = document.getElementById('details-trend');
        tDiv.style.display = 'block';
        tDiv.innerHTML = '<div class="trend-panel"><div class="trend-panel-header">' +
            '<span class="trend-title">📈 Loading trend…</span>' +
            '<button class="trend-close-btn" onclick="document.getElementById(\'details-trend\').style.display=\'none\'">✕</button>' +
            '</div></div>';
        document.getElementById('modal-body').scrollTop = 0;

        fetch('/api/smart/trend?disk=' + encodeURIComponent(_disk) +
              '&path=' + encodeURIComponent(path) + '&limit=200')
            .then(r => r.json())
            .then(d => { 
                renderTrend(tDiv, path, ((d.data && d.data.points) || []), (d.data || {})); 
            })
            .catch(() => {
                tDiv.innerHTML = '<div class="err-msg">Failed to load trend data.</div>';
            });
    }

    function renderTrend(container, path, points, meta) {
        if (points.length === 0) {
            container.innerHTML = '<div class="trend-panel"><div class="trend-panel-header">' +
                '<span class="trend-title">📈 No numeric data for <code>' + escHtml(path) + '</code></span>' +
                '<button class="trend-close-btn" onclick="document.getElementById(\'details-trend\').style.display=\'none\'">✕</button>' +
                '</div></div>';
            return;
        }
        const total = Number(meta && meta.total_records || 0);
        const matched = Number(meta && meta.matched_records || points.length);
        const nonNumeric = Number(meta && meta.non_numeric_count || 0);
        let sub = matched + ' points';
        if (total > 0) sub += ' / ' + total + ' records';
        if (nonNumeric > 0) sub += ', ' + nonNumeric + ' non-numeric skipped';
        const latest = points[points.length - 1];
        const values = points.map(point => point.value);
        const minV = Math.min(...values);
        const maxV = Math.max(...values);

        container.innerHTML =
            '<div class="trend-panel">' +
            '<div class="trend-panel-header">' +
            '<span class="trend-title">📈 Trend: <code>' + escHtml(path) + '</code>' +
            ' <span style="font-weight:400;color:#4a70b8;font-size:.78rem">(' + escHtml(sub) + ')</span></span>' +
            '<button class="trend-close-btn" onclick="document.getElementById(\'details-trend\').style.display=\'none\'">✕</button>' +
            '</div>' +
            '<p class="trend-summary">Latest ' + escHtml(fmtNum(latest.value)) + ' at ' + escHtml(fmtDate(latest.collected_at)) + '. Range ' + escHtml(fmtNum(minV)) + ' to ' + escHtml(fmtNum(maxV)) + '.</p>' +
            '<div class="trend-canvas-wrap"><canvas id="trend-canvas" height="200" style="width:100%;display:block"></canvas></div>' +
            '</div>';
        
        requestAnimationFrame(() => {
            const c = document.getElementById('trend-canvas');
            if (c) {
                c.width = c.offsetWidth || 800;
                c.setAttribute('role', 'img');
                c.setAttribute('aria-label', 'Trend chart for ' + path + '. Latest value ' + fmtNum(latest.value) + ', range ' + fmtNum(minV) + ' to ' + fmtNum(maxV) + ', ' + points.length + ' points.');
                drawChart(c, points);
            }
        });
    }

    function drawChart(canvas, points) {
        const ctx = canvas.getContext('2d');
        const W = canvas.width, H = canvas.height;
        const padL = 56, padR = 18, padT = 18, padB = 44;
        const cW = W - padL - padR, cH = H - padT - padB;
        const vals = points.map(p => p.value);
        let minV = Math.min(...vals), maxV = Math.max(...vals);
        if (minV === maxV) { minV -= 1; maxV += 1; }
        const rng = maxV - minV;

        const px = (i) => padL + cW * i / Math.max(points.length - 1, 1);
        const py = (v) => padT + cH - cH * (v - minV) / rng;

        ctx.clearRect(0, 0, W, H);

        // Background
        ctx.fillStyle = '#fff';
        ctx.fillRect(0, 0, W, H);

        // Grid lines + Y labels
        const yTicks = 5;
        ctx.textAlign = 'right';
        ctx.font = '11px system-ui,sans-serif';
        for (let i = 0; i <= yTicks; i++) {
            const v = minV + rng * i / yTicks;
            const y = py(v);
            ctx.strokeStyle = '#eaecef';
            ctx.lineWidth = 1;
            ctx.beginPath(); ctx.moveTo(padL, y); ctx.lineTo(padL + cW, y); ctx.stroke();
            ctx.fillStyle = '#999';
            ctx.fillText(fmtNum(v), padL - 6, y + 4);
        }

        // Axes
        ctx.strokeStyle = '#d0d4da';
        ctx.lineWidth = 1.5;
        ctx.beginPath();
        ctx.moveTo(padL, padT); ctx.lineTo(padL, padT + cH); ctx.lineTo(padL + cW, padT + cH);
        ctx.stroke();

        // X labels
        const step = Math.max(1, Math.ceil(points.length / 8));
        ctx.textAlign = 'center';
        ctx.font = '10px system-ui,sans-serif';
        ctx.fillStyle = '#aaa';
        for (let j = 0; j < points.length; j += step) {
            const x = px(j);
            const d = new Date(points[j].collected_at);
            const lbl = (d.getMonth() + 1) + '/' + d.getDate() + '\n' +
                pad2(d.getHours()) + ':' + pad2(d.getMinutes());
            const parts = lbl.split('\n');
            ctx.fillText(parts[0], x, padT + cH + 16);
            ctx.fillText(parts[1], x, padT + cH + 28);
        }
        const last = points.length - 1;
        if (last % step !== 0) {
            const xl = px(last);
            const dl = new Date(points[last].collected_at);
            ctx.fillText((dl.getMonth() + 1) + '/' + dl.getDate(), xl, padT + cH + 16);
            ctx.fillText(pad2(dl.getHours()) + ':' + pad2(dl.getMinutes()), xl, padT + cH + 28);
        }

        // Area fill
        ctx.fillStyle = 'rgba(79,142,247,0.08)';
        ctx.beginPath();
        points.forEach((p, i) => {
            i === 0 ? ctx.moveTo(px(i), py(p.value)) : ctx.lineTo(px(i), py(p.value));
        });
        ctx.lineTo(px(last), padT + cH);
        ctx.lineTo(padL, padT + cH);
        ctx.closePath();
        ctx.fill();

        // Line
        ctx.strokeStyle = '#4f8ef7';
        ctx.lineWidth = 2;
        ctx.lineJoin = 'round';
        ctx.beginPath();
        points.forEach((p, i) => {
            i === 0 ? ctx.moveTo(px(i), py(p.value)) : ctx.lineTo(px(i), py(p.value));
        });
        ctx.stroke();

        // Dots
        ctx.fillStyle = '#4f8ef7';
        const dotStep = points.length <= 30 ? 1 : Math.ceil(points.length / 20);
        for (let k = 0; k < points.length; k++) {
            if (k % dotStep === 0 || k === last) {
                ctx.beginPath();
                ctx.arc(px(k), py(points[k].value), 3, 0, Math.PI * 2);
                ctx.fill();
            }
        }
    }

    // ============================================================
    // Utilities
    // ============================================================

    function fmtKey(k) {
        return k.replace(/_/g, ' ').replace(/\b\w/g, c => c.toUpperCase());
    }

    function fmtDate(iso) {
        const d = new Date(iso);
        return d.getFullYear() + '-' + pad2(d.getMonth() + 1) + '-' + pad2(d.getDate()) +
            ' ' + pad2(d.getHours()) + ':' + pad2(d.getMinutes()) + ':' + pad2(d.getSeconds());
    }

    function fmtNum(v) {
        return v % 1 === 0 ? String(v) : v.toFixed(2);
    }

    function pad2(n) { 
        return n < 10 ? '0' + n : String(n); 
    }

    function escHtml(s) {
        return String(s)
            .replace(/&/g, '&amp;')
            .replace(/</g, '&lt;')
            .replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;');
    }

    function escAttr(s) {
        return String(s)
            .replace(/&/g, '&amp;')
            .replace(/"/g, '&quot;')
            .replace(/'/g, '&#39;');
    }

})();
