(function() {
    'use strict';

    const { apiFetch, toast, fmtDate, fmtRelative, fmtNum, fmtCompactNum, pad2, escHtml, escAttr, copyText, downloadText } = window.DiskMon;

    const AUTO_REFRESH_MS = 60000;

    let _disk = '';
    let _diskDisplay = '';
    let _history = [];
    let _histIdx = 0;
    let _currentData = null;
    let _currentDetail = null;
    let _rawMode = false;
    let _anomalySections = new Set();
    let _lastFocused = null;
    let _healthFilter = 'all';
    let _searchQuery = '';
    let _detailFilter = '';

    let _historyAbort = null;
    let _recordAbort = null;
    let _trendAbort = null;
    let _historySeq = 0;
    let _recordSeq = 0;
    let _trendSeq = 0;

    let _activeTrend = null;
    let _trendResizeObserver = null;

    const tbody = document.getElementById('disk-tbody');
    const tableWrap = document.getElementById('disk-table-wrap');
    const emptyState = document.getElementById('empty-state');
    const filterEmptyState = document.getElementById('filter-empty-state');
    const searchInput = document.getElementById('disk-search');
    const healthFilters = document.getElementById('health-filters');
    const collectBtn = document.getElementById('collect-btn');
    const refreshBtn = document.getElementById('refresh-btn');
    const statusMsg = document.getElementById('status-msg');
    const syncMeta = document.getElementById('sync-meta');
    const alertsList = document.getElementById('alerts-list');
    const alertsRefreshBtn = document.getElementById('alerts-refresh-btn');

    const modal = document.getElementById('details-modal');
    const modalPanel = document.getElementById('details-modal-panel');
    const modalDiskName = document.getElementById('modal-disk-name');
    const modalBody = document.getElementById('modal-body');
    const detailsContent = document.getElementById('details-content');
    const detailsTrend = document.getElementById('details-trend');
    const btnRawToggle = document.getElementById('btn-raw-toggle');
    const btnCopyJson = document.getElementById('btn-copy-json');
    const btnDownloadJson = document.getElementById('btn-download-json');
    const btnModalClose = document.getElementById('btn-modal-close');
    const histPrev = document.getElementById('hist-prev');
    const histNext = document.getElementById('hist-next');
    const histSelect = document.getElementById('hist-select');
    const histCount = document.getElementById('hist-count');
    const detailTools = document.getElementById('detail-tools');
    const detailSearch = document.getElementById('detail-search');
    const selftestBanner = document.getElementById('selftest-banner');

    function buildSparklineSVG(values) {
        if (!Array.isArray(values) || values.length < 2) {
            return '';
        }
        const w = 58;
        const h = 22;
        const pad = 2;
        let minV = Math.min(...values);
        let maxV = Math.max(...values);
        if (minV === maxV) {
            minV -= 1;
            maxV += 1;
        }
        const rng = maxV - minV;
        const pts = values.map((v, i) => {
            const x = pad + ((w - pad * 2) * i) / (values.length - 1);
            const y = pad + (h - pad * 2) - ((h - pad * 2) * (v - minV)) / rng;
            return x.toFixed(1) + ',' + y.toFixed(1);
        }).join(' ');
        return '<svg class="sparkline-svg" viewBox="0 0 ' + w + ' ' + h + '" aria-hidden="true">' +
            '<polyline class="sparkline-line" points="' + pts + '"></polyline></svg>';
    }

    function refreshRelativeTimes() {
        document.querySelectorAll('.js-rel-time[data-iso]').forEach((el) => {
            const iso = el.getAttribute('data-iso');
            if (!iso) return;
            el.textContent = fmtRelative(iso);
            el.title = fmtDate(iso);
        });
    }

    function updateKPIs(summary) {
        if (!summary) return;
        const setText = (id, val) => {
            const el = document.getElementById(id);
            if (el) el.textContent = val;
        };
        setText('kpi-total', String(summary.total || 0));
        setText('kpi-healthy', String(summary.healthy || 0));
        setText('kpi-warning', String(summary.warning || 0));
        setText('kpi-unknown', String(summary.unknown || 0));
        setText('kpi-max-temp', summary.max_temp || '—');
    }

    function renderDiskRows(disks) {
        if (!tbody) return;
        if (!disks || disks.length === 0) {
            tbody.innerHTML = '';
            tableWrap.classList.add('is-hidden');
            emptyState.classList.remove('is-hidden');
            filterEmptyState.classList.add('is-hidden');
            return;
        }
        emptyState.classList.add('is-hidden');
        tableWrap.classList.remove('is-hidden');

        tbody.innerHTML = disks.map((d) => {
            const key = d.key || d.disk;
            const health = d.health || 'Unknown';
            const badgeCls = health === 'Good' ? 'badge-good' : (health === 'Warning' ? 'badge-warn' : 'badge-unknown');
            const tempLevel = d.temp_level || 'cool';
            const subMeta = [d.protocol, d.serial_number].filter(Boolean).join(' · ');
            const flagMeta = [d.type ? '-d ' + d.type : '', d.power_mode ? '-n ' + d.power_mode : ''].filter(Boolean).join(' · ');
            const searchBlob = [d.label, key, d.disk, d.model, d.serial_number, d.protocol, d.type].filter(Boolean).join(' ');
            const spark = buildSparklineSVG(d.temp_sparkline);

            return '<tr data-health="' + escAttr(health) + '" data-search="' + escAttr(searchBlob) + '">' +
                '<td>' +
                    (d.label ? '<div class="disk-label-badge">' + escHtml(d.label) + '</div>' : '') +
                    '<div><code class="code-pill">' + escHtml(d.disk) + '</code></div>' +
                    (flagMeta ? '<span class="disk-cell-sub mono">' + escHtml(flagMeta) + '</span>' : '') +
                    (d.last_error ? '<span class="disk-err-tag" title="' + escAttr(d.last_error) + '">' + escHtml(d.last_error) + '</span>' : '') +
                '</td>' +
                '<td>' + (d.model
                    ? '<span class="model-primary">' + escHtml(d.model) + '</span>' +
                      (subMeta ? '<span class="disk-cell-sub mono">' + escHtml(subMeta) + '</span>' : '')
                    : '<span class="text-muted">—</span>') +
                '</td>' +
                '<td class="tabular">' + (d.capacity ? escHtml(d.capacity) : '<span class="text-muted">—</span>') + '</td>' +
                '<td class="tabular">' + (d.temperature
                    ? '<div class="temp-cell"><span class="temp-pill temp-' + escAttr(tempLevel) + '">' + escHtml(d.temperature) + '</span>' + spark + '</div>'
                    : '<span class="text-muted">—</span>') +
                '</td>' +
                '<td class="tabular">' + (d.power_on_display ? escHtml(d.power_on_display) : '<span class="text-muted">—</span>') + '</td>' +
                '<td><span class="badge ' + badgeCls + '">' + escHtml(health) + '</span>' +
                    (d.standby ? '<span class="badge badge-standby">Standby</span>' : '') +
                '</td>' +
                '<td class="mono">' + (d.smart_status ? escHtml(d.smart_status) : '<span class="text-muted">—</span>') + '</td>' +
                '<td>' + (d.last_updated
                    ? '<span class="js-rel-time tabular" data-iso="' + escAttr(d.last_updated) + '" title="' + escAttr(fmtDate(d.last_updated)) + '">' + escHtml(fmtRelative(d.last_updated)) + '</span>'
                    : '<span class="text-muted">Never</span>') +
                '</td>' +
                '<td><button type="button" class="btn btn-sm btn-primary" data-action="details" data-disk="' + escAttr(key) + '" data-label="' + escAttr(d.label || '') + '">Details</button></td>' +
            '</tr>';
        }).join('');

        applyTableFilters();
    }

    function applyTableFilters() {
        if (!tbody) return;
        const rows = Array.from(tbody.querySelectorAll('tr'));
        if (rows.length === 0) return;

        const q = _searchQuery.trim().toLowerCase();
        let visible = 0;
        rows.forEach((tr) => {
            const h = tr.getAttribute('data-health') || 'Unknown';
            const hay = (tr.getAttribute('data-search') || '').toLowerCase();
            const matchHealth = _healthFilter === 'all' || h === _healthFilter;
            const matchText = !q || hay.includes(q);
            const show = matchHealth && matchText;
            tr.classList.toggle('is-hidden', !show);
            if (show) visible++;
        });
        tableWrap.classList.toggle('is-hidden', visible === 0);
        filterEmptyState.classList.toggle('is-hidden', visible > 0);
    }

    async function refreshOverview(silent) {
        if (!silent && refreshBtn) {
            refreshBtn.disabled = true;
        }
        try {
            const payload = await apiFetch('/api/disks');
            const data = payload && payload.data;
            if (!data) return null;
            updateKPIs(data.summary);
            renderDiskRows(data.disks || []);
            if (syncMeta) {
                const now = new Date();
                syncMeta.textContent = 'Updated ' + pad2(now.getHours()) + ':' + pad2(now.getMinutes()) + ':' + pad2(now.getSeconds());
            }
            return data;
        } catch (err) {
            if (!silent) {
                toast(err.message || 'Failed to refresh disks', 'error');
            }
            return null;
        } finally {
            if (!silent && refreshBtn) {
                refreshBtn.disabled = false;
            }
        }
    }

    async function loadRecentAlerts() {
        if (!alertsList) return;
        try {
            const payload = await apiFetch('/api/alerts?limit=20');
            const events = (payload && payload.data && payload.data.events) || [];
            if (events.length === 0) {
                alertsList.innerHTML = '<div class="text-muted">No alert events recorded yet.</div>';
                return;
            }
            alertsList.innerHTML = events.map((ev) => {
                const sev = ['critical', 'warning', 'info'].includes(ev.severity) ? ev.severity : 'info';
                return '<div class="alert-item">' +
                    '<div class="alert-item-main">' +
                        '<span class="alert-sev alert-sev-' + sev + '">' + escHtml(ev.severity || ev.status || 'info') + '</span>' +
                        '<code class="code-pill">' + escHtml(ev.disk || '') + '</code>' +
                        '<span>' + escHtml(ev.message || '') + '</span>' +
                    '</div>' +
                    '<span class="alert-time tabular" title="' + escAttr(fmtDate(ev.created_at)) + '">' + escHtml(fmtRelative(ev.created_at)) + '</span>' +
                '</div>';
            }).join('');
        } catch (_) {
            alertsList.innerHTML = '<div class="text-error">Failed to load alert history.</div>';
        }
    }

    function setCollectStatus(text, loading) {
        if (!statusMsg) return;
        if (!text) {
            statusMsg.textContent = '';
            statusMsg.classList.add('is-hidden');
            statusMsg.classList.remove('is-loading');
            return;
        }
        statusMsg.textContent = text;
        statusMsg.classList.remove('is-hidden');
        statusMsg.classList.toggle('is-loading', Boolean(loading));
    }

    async function collectNow() {
        if (!collectBtn) return;
        collectBtn.disabled = true;
        setCollectStatus('Collecting...', true);
        try {
            await apiFetch('/api/collect', { method: 'POST' });
            toast('Collection triggered', 'info', 2400);
            let polls = 0;
            const maxPolls = 15;
            const poll = async () => {
                polls++;
                const data = await refreshOverview(true);
                if (!data) {
                    setCollectStatus('', false);
                    collectBtn.disabled = false;
                    toast('Failed to refresh disk overview', 'error');
                    return;
                }
                if (data.summary && data.summary.collecting) {
                    if (polls < maxPolls) {
                        setTimeout(poll, 1500);
                        return;
                    }
                    loadRecentAlerts();
                    setCollectStatus('', false);
                    collectBtn.disabled = false;
                    toast('Collection is still running in the background', 'info', 3000);
                    return;
                }
                loadRecentAlerts();
                setCollectStatus('', false);
                collectBtn.disabled = false;
                toast('Disk overview updated', 'success', 2200);
            };
            setTimeout(poll, 1400);
        } catch (err) {
            setCollectStatus('', false);
            collectBtn.disabled = false;
            toast(err.message || 'Collection failed', 'error');
        }
    }

    function setModalDataActionsEnabled(enabled) {
        const disabled = !enabled;
        if (btnRawToggle) btnRawToggle.disabled = disabled;
        if (btnCopyJson) btnCopyJson.disabled = disabled;
        if (btnDownloadJson) btnDownloadJson.disabled = disabled;
    }

    function resetHistoryControls() {
        if (histPrev) histPrev.disabled = true;
        if (histNext) histNext.disabled = true;
        if (histSelect) histSelect.innerHTML = '';
        if (histCount) histCount.textContent = '';
    }

    function openDetails(diskKey, label) {
        _lastFocused = document.activeElement;
        _disk = diskKey;
        _diskDisplay = label ? (label + ' · ' + diskKey) : diskKey;
        _history = [];
        _histIdx = 0;
        _currentData = null;
        _currentDetail = null;
        _rawMode = false;
        _anomalySections = new Set();
        _detailFilter = '';
        _activeTrend = null;

        resetHistoryControls();
        setModalDataActionsEnabled(false);
        if (detailSearch) detailSearch.value = '';
        if (selftestBanner) {
            selftestBanner.textContent = '';
            selftestBanner.classList.add('is-hidden');
        }
        btnRawToggle.textContent = 'Raw JSON';
        modalDiskName.textContent = _diskDisplay;
        detailsTrend.classList.add('is-hidden');
        detailsTrend.innerHTML = '';
        detailsContent.innerHTML = '<div class="loading">Loading…</div>';
        detailTools.classList.remove('is-hidden');
        modal.classList.remove('is-hidden');
        document.body.classList.add('modal-open');
        modalPanel.focus();

        loadHistory(diskKey);
    }

    function closeDetails() {
        if (_historyAbort) _historyAbort.abort();
        if (_recordAbort) _recordAbort.abort();
        if (_trendAbort) _trendAbort.abort();
        if (_trendResizeObserver) {
            _trendResizeObserver.disconnect();
            _trendResizeObserver = null;
        }
        _activeTrend = null;
        _disk = '';
        _diskDisplay = '';
        _history = [];
        _histIdx = 0;
        _currentData = null;
        _currentDetail = null;
        _anomalySections = new Set();

        resetHistoryControls();
        setModalDataActionsEnabled(false);
        modal.classList.add('is-hidden');
        document.body.classList.remove('modal-open');
        detailsTrend.classList.add('is-hidden');
        detailsTrend.innerHTML = '';
        detailsContent.innerHTML = '';

        if (_lastFocused && _lastFocused.isConnected && typeof _lastFocused.focus === 'function') {
            _lastFocused.focus();
        }
    }

    async function loadHistory(diskKey) {
        if (_historyAbort) _historyAbort.abort();
        _historyAbort = new AbortController();
        const seq = ++_historySeq;

        try {
            const d = await apiFetch('/api/smart/history?disk=' + encodeURIComponent(diskKey) + '&limit=200', {
                signal: _historyAbort.signal
            });
            if (seq !== _historySeq || _disk !== diskKey) return;
            _history = (d.data && d.data.records) || [];
            populateHistorySelect();
            updateHistoryNav();
            if (_history.length > 0) {
                loadRecord(_history[0].id);
            } else {
                detailsContent.innerHTML = '<div class="err-msg">No SMART snapshots available for this disk yet.</div>';
            }
        } catch (err) {
            if (err.name === 'AbortError' || seq !== _historySeq) return;
            resetHistoryControls();
            detailsContent.innerHTML = '<div class="err-msg">' + escHtml(err.message || 'Failed to load history.') + '</div>';
        }
    }

    function populateHistorySelect() {
        histSelect.innerHTML = '';
        _history.forEach((rec, i) => {
            const opt = document.createElement('option');
            opt.value = String(rec.id);
            opt.textContent = fmtDate(rec.collected_at) + (i === 0 ? ' (Latest)' : '');
            histSelect.appendChild(opt);
        });
    }

    function updateHistoryNav() {
        const n = _history.length;
        const idx = _histIdx;
        histPrev.disabled = idx <= 0;
        histNext.disabled = idx >= n - 1;
        histCount.textContent = n > 0 ? (idx + 1) + ' / ' + n : '0 snapshots';
        if (n > 0 && idx >= 0 && idx < n) {
            histSelect.selectedIndex = idx;
        }
    }

    function navHistory(delta) {
        const next = _histIdx + delta;
        if (next < 0 || next >= _history.length) return;
        _histIdx = next;
        updateHistoryNav();
        loadRecord(_history[_histIdx].id);
    }

    async function loadRecord(id) {
        if (_recordAbort) _recordAbort.abort();
        _recordAbort = new AbortController();
        const seq = ++_recordSeq;

        _currentData = null;
        _currentDetail = null;
        setModalDataActionsEnabled(false);
        detailsContent.innerHTML = '<div class="loading">Loading…</div>';
        try {
            const payload = await apiFetch('/api/smart/record?id=' + encodeURIComponent(id), {
                signal: _recordAbort.signal
            });
            if (seq !== _recordSeq) return;
            const data = (payload && payload.data) || {};
            _currentData = data.record !== undefined ? data.record : payload;
            _currentDetail = data.detail || null;
            setModalDataActionsEnabled(Boolean(_currentData));
            renderCurrentView();
        } catch (err) {
            if (err.name === 'AbortError' || seq !== _recordSeq) return;
            detailsContent.innerHTML = '<div class="err-msg">' + escHtml(err.message || 'Failed to load record.') + '</div>';
        }
    }

    async function triggerSelfTest(mode) {
        const targetDisk = _disk;
        const targetDisplay = _diskDisplay;
        if (!targetDisk) return;
        const confirmed = window.confirm('Start ' + mode + ' SMART self-test on ' + targetDisplay + '?');
        if (!confirmed) return;

        const stButtons = Array.from(modal.querySelectorAll('[data-selftest]'));
        stButtons.forEach((b) => { b.disabled = true; });
        if (selftestBanner) {
            selftestBanner.className = 'selftest-banner text-muted';
            selftestBanner.textContent = 'Starting ' + mode + ' SMART self-test...';
        }
        try {
            const payload = await apiFetch('/api/smart/selftest', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ disk: targetDisk, mode })
            });
            const msg = (payload && payload.data && payload.data.message) || ('Started ' + mode + ' self-test.');
            if (_disk === targetDisk && selftestBanner) {
                selftestBanner.className = 'selftest-banner text-ok';
                selftestBanner.textContent = msg;
            }
            toast(msg, 'success');
        } catch (err) {
            const msg = err.message || 'Failed to start self-test';
            if (_disk === targetDisk && selftestBanner) {
                selftestBanner.className = 'selftest-banner text-error';
                selftestBanner.textContent = msg;
            }
            toast(msg, 'error');
        } finally {
            stButtons.forEach((b) => { b.disabled = false; });
        }
    }

    function renderCurrentView() {
        if (!_currentData) return;
        detailSearch.classList.toggle('is-hidden', _rawMode);
        if (_rawMode) {
            detailsContent.innerHTML = '<pre class="raw-pre">' + escHtml(JSON.stringify(_currentData, null, 2)) + '</pre>';
        } else {
            renderDetailView(_currentDetail, _currentData);
            applyDetailFilter();
        }
    }

    function trendBtnHtml(path, label) {
        return '<button type="button" class="btn-trend" data-action="trend" data-path="' + escAttr(path) + '" title="View trend: ' + escAttr(path) + '">' + escHtml(label || 'Trend') + '</button>';
    }

    function heroToneClass(tone) {
        return ['good', 'warn', 'danger', 'info'].includes(tone) ? ('hero-' + tone) : 'hero-info';
    }

    function badgeClass(tone) {
        if (tone === 'good') return 'badge-good';
        if (tone === 'danger') return 'badge-danger';
        if (tone === 'warn') return 'badge-warn';
        return 'badge-unknown';
    }

    function pillToneClass(tone) {
        if (tone === 'good') return 'attr-status-ok';
        if (tone === 'danger') return 'attr-status-fail';
        return 'attr-status-warn';
    }

    function rowToneClass(tone) {
        if (tone === 'danger') return 'attr-row-danger';
        if (tone === 'warn') return 'attr-row-warn';
        return '';
    }

    function metricToneClass(tone) {
        if (tone === 'danger') return ' is-danger';
        if (tone === 'warn') return ' is-warn';
        return '';
    }

    function countPillClass(tone) {
        if (tone === 'danger') return 'detail-count-pill is-danger';
        if (tone === 'warn') return 'detail-count-pill is-warn';
        return 'detail-count-pill';
    }

    function renderHeroCards(cards) {
        if (!Array.isArray(cards) || cards.length === 0) return '';
        const html = cards.map((card) => {
            const valHtml = card.badge
                ? '<span class="badge ' + badgeClass(card.badge_tone) + '">' + escHtml(card.badge) + '</span>'
                : escHtml(card.value || '—');
            return '<div class="detail-hero-card ' + heroToneClass(card.tone) + '">' +
                '<div class="detail-hero-head"><span class="detail-hero-label">' + escHtml(card.label || '') + '</span>' +
                    (card.trend_path ? trendBtnHtml(card.trend_path) : '') +
                '</div>' +
                '<div class="detail-hero-value tabular">' + valHtml + '</div>' +
                (card.sub ? '<div class="detail-hero-sub tabular">' + escHtml(card.sub) + '</div>' : '') +
            '</div>';
        }).join('');
        return '<div class="detail-hero-grid">' + html + '</div>';
    }

    function renderDetailSection(sec) {
        if (!sec) return '';
        const secId = sec.id || '';
        const anomalyCount = Number(sec.anomaly_count) || 0;
        const badgeHtml = sec.badge
            ? ' <span class="' + countPillClass(sec.badge_tone) + '">' + escHtml(sec.badge) + '</span>'
            : '';
        const filterBtn = anomalyCount > 0 && secId
            ? '<button type="button" class="attr-filter-btn' + (_anomalySections.has(secId) ? ' is-active' : '') +
                '" data-action="toggle-anomalies" data-section-id="' + escAttr(secId) + '">Anomalies Only (' + anomalyCount + ')</button>'
            : '';

        let bodyHtml = '';
        if (sec.kind === 'kv_grid') {
            const items = Array.isArray(sec.items) ? sec.items : [];
            if (items.length === 0) return '';
            bodyHtml = '<div class="identity-grid">' + items.map((item) => (
                '<div class="identity-item" data-filter-row="true">' +
                    '<span class="identity-label">' + escHtml(item.label || '') + '</span>' +
                    '<span class="identity-value' + (item.mono ? ' mono' : '') + '">' + escHtml(item.value || '—') + '</span>' +
                '</div>'
            )).join('') + '</div>';
        } else if (sec.kind === 'metrics_grid') {
            const items = Array.isArray(sec.items) ? sec.items : [];
            if (items.length === 0) return '';
            bodyHtml = '<div class="metric-grid">' + items.map((item) => {
                const isAnomaly = item.tone === 'warn' || item.tone === 'danger';
                return '<div class="metric-tile' + metricToneClass(item.tone) + '" data-filter-row="true" data-anomaly="' + (isAnomaly ? 'true' : 'false') + '">' +
                    '<div class="metric-tile-info">' +
                        '<span class="metric-tile-label">' + escHtml(item.label || '') + '</span>' +
                        '<span class="metric-tile-val tabular">' + escHtml(item.value || '—') + '</span>' +
                        (item.sub ? '<span class="metric-tile-sub tabular">' + escHtml(item.sub) + '</span>' : '') +
                    '</div>' +
                    (item.trend_path ? trendBtnHtml(item.trend_path) : '') +
                '</div>';
            }).join('') + '</div>';
        } else if (sec.kind === 'table') {
            const cols = Array.isArray(sec.columns) ? sec.columns : [];
            const rows = Array.isArray(sec.rows) ? sec.rows : [];
            if (cols.length === 0 || rows.length === 0) return '';
            const headHtml = cols.map((c) => '<th>' + escHtml(c.label || '') + '</th>').join('');
            const rowsHtml = rows.map((row) => {
                const cells = Array.isArray(row.cells) ? row.cells : [];
                const cellsHtml = cols.map((col, idx) => {
                    const cell = cells[idx] || {};
                    const clsList = [];
                    if (col.mono) clsList.push('mono');
                    if (col.num) clsList.push('tabular');
                    let content = '';
                    if (cell.pill) {
                        content = '<span class="attr-status-pill ' + pillToneClass(cell.tone) + '">' + escHtml(cell.text || '—') + '</span>';
                    } else if (cell.strong) {
                        content = '<strong>' + escHtml(cell.text || '—') + '</strong>';
                    } else if (cell.text) {
                        content = escHtml(cell.text);
                    }
                    if (cell.trend_path) {
                        content += trendBtnHtml(cell.trend_path);
                    }
                    return '<td' + (clsList.length ? ' class="' + clsList.join(' ') + '"' : '') + '>' + content + '</td>';
                }).join('');
                return '<tr class="' + rowToneClass(row.tone) + '" data-filter-row="true" data-anomaly="' + (row.anomaly ? 'true' : 'false') + '">' + cellsHtml + '</tr>';
            }).join('');
            bodyHtml = '<div class="table-wrap"><table class="arr-table"><thead><tr>' + headHtml + '</tr></thead><tbody>' + rowsHtml + '</tbody></table></div>';
        } else {
            return '';
        }

        return '<section class="detail-card" data-detail-card="true" data-section-id="' + escAttr(secId) + '">' +
            '<div class="detail-card-head">' +
                '<span class="detail-card-title">' + escHtml(sec.title || '') + badgeHtml + '</span>' +
                filterBtn +
            '</div>' +
            bodyHtml +
        '</section>';
    }

    function renderAdditionalFields(data, consumedKeys) {
        if (!data || typeof data !== 'object' || Array.isArray(data)) return '';
        const consumed = new Set(Array.isArray(consumedKeys) ? consumedKeys : []);
        const extraKeys = Object.keys(data).filter((k) => !consumed.has(k));
        if (extraKeys.length === 0) return '';

        let inner = '';
        const scalars = {};
        const complex = [];
        extraKeys.forEach((k) => {
            if (isComplex(data[k])) complex.push(k);
            else scalars[k] = data[k];
        });
        if (Object.keys(scalars).length > 0) {
            inner += '<div class="extra-group" data-extra-group="true">' + renderObject(scalars, '', 1, false) + '</div>';
        }
        complex.forEach((k) => {
            const valHtml = renderValue(data[k], k, 0, false);
            const hasRow = valHtml.includes('data-filter-row="true"');
            inner += '<div class="extra-group" data-extra-group="true">' +
                '<div class="extra-group-title">' + escHtml(fmtKey(k)) + '</div>' +
                (hasRow ? valHtml : '<div class="extra-group-leaf" data-filter-row="true">' + valHtml + '</div>') +
            '</div>';
        });

        return '<section class="detail-section" data-detail-card="true">' +
            '<button type="button" class="detail-section-header" data-action="toggle-section" aria-expanded="false">' +
            '<span class="detail-section-arrow" aria-hidden="true">▸</span>' +
            'Additional Raw Fields (' + extraKeys.length + ')' +
            '</button>' +
            '<div class="detail-section-body is-hidden">' + inner + '</div>' +
        '</section>';
    }

    function renderDetailView(detail, rawData) {
        let html = '';
        if (detail && typeof detail === 'object') {
            html += renderHeroCards(detail.hero_cards);
            if (Array.isArray(detail.sections)) {
                html += detail.sections.map(renderDetailSection).join('');
            }
            html += renderAdditionalFields(rawData, detail.consumed_keys);
        } else {
            html += renderAdditionalFields(rawData, []);
        }
        if (html) {
            html += '<div id="detail-filter-empty" class="err-msg text-muted is-hidden">No matching SMART fields.</div>';
        }
        detailsContent.innerHTML = html || '<div class="err-msg">No SMART data fields.</div>';
    }

    function applyDetailFilter() {
        const q = _detailFilter.trim().toLowerCase();
        const cards = detailsContent.querySelectorAll('[data-detail-card="true"]');
        let visibleCards = 0;
        cards.forEach((card) => {
            const secId = card.getAttribute('data-section-id') || '';
            const filterAnomalies = secId !== '' && _anomalySections.has(secId);
            const rows = card.querySelectorAll('[data-filter-row="true"]');
            if (rows.length === 0) {
                if (!q) {
                    card.classList.remove('is-hidden');
                    visibleCards++;
                } else {
                    const hit = card.textContent.toLowerCase().includes(q);
                    card.classList.toggle('is-hidden', !hit);
                    if (hit) visibleCards++;
                }
                return;
            }

            let matched = 0;
            rows.forEach((row) => {
                const matchText = !q || row.textContent.toLowerCase().includes(q);
                const matchAnomaly = !filterAnomalies || row.getAttribute('data-anomaly') === 'true';
                const show = matchText && matchAnomaly;
                row.classList.toggle('is-hidden', !show);
                if (show) matched++;
            });

            card.querySelectorAll('[data-extra-group="true"]').forEach((grp) => {
                const grpRows = grp.querySelectorAll('[data-filter-row="true"]');
                if (grpRows.length === 0) return;
                const anyVisible = Array.from(grpRows).some((r) => !r.classList.contains('is-hidden'));
                grp.classList.toggle('is-hidden', !anyVisible);
            });

            if (q) {
                card.classList.toggle('is-hidden', matched === 0);
                const hdr = card.querySelector('.detail-section-header');
                if (hdr && matched > 0) setSectionOpen(hdr, true);
                if (matched > 0) visibleCards++;
            } else {
                card.classList.remove('is-hidden');
                visibleCards++;
            }
        });

        const emptyEl = document.getElementById('detail-filter-empty');
        if (emptyEl) {
            emptyEl.classList.toggle('is-hidden', !(q && visibleCards === 0));
        }
    }

    function isComplex(v) {
        return v !== null && typeof v === 'object';
    }

    function setSectionOpen(hdr, open) {
        const body = hdr.nextElementSibling;
        const arrow = hdr.querySelector('.detail-section-arrow');
        if (!body) return;
        body.classList.toggle('is-hidden', !open);
        hdr.classList.toggle('is-open', open);
        hdr.setAttribute('aria-expanded', open ? 'true' : 'false');
        if (arrow) arrow.textContent = open ? '▾' : '▸';
    }

    function renderValue(val, path, depth, inCell) {
        if (val === null || val === undefined) return '<span class="val-null">—</span>';
        if (typeof val === 'boolean') {
            return val ? '<span class="bool-true">✓ true</span>' : '<span class="bool-false">✗ false</span>';
        }
        if (typeof val === 'number') return renderNum(val, path);
        if (typeof val === 'string') return '<span class="val-str">' + escHtml(val) + '</span>';
        if (Array.isArray(val)) return renderArr(val, path, depth, inCell);
        if (typeof val === 'object') {
            if (depth >= 2) return renderCompact(val, path);
            return renderObject(val, path, depth + 1, inCell);
        }
        return escHtml(String(val));
    }

    function renderNum(val, path) {
        const btn = path ? trendBtnHtml(path) : '';
        return '<span class="val-num">' + escHtml(String(val)) + '</span>' + btn;
    }

    function renderObject(obj, pathPrefix, depth, inCell) {
        const keys = Object.keys(obj);
        if (keys.length === 0) return '<span class="val-null">{ }</span>';
        let html = '<table class="kv-table">';
        keys.forEach((k) => {
            const cp = pathPrefix ? pathPrefix + '.' + k : k;
            const rowAttr = inCell ? '' : ' data-filter-row="true"';
            html += '<tr' + rowAttr + '><td class="kv-key">' + escHtml(fmtKey(k)) + '</td><td class="kv-val">' +
                renderValue(obj[k], cp, depth, inCell) + '</td></tr>';
        });
        return html + '</table>';
    }

    function renderCompact(obj, pathPrefix) {
        const parts = Object.keys(obj).map((k) => {
            const v = obj[k];
            const cp = pathPrefix ? pathPrefix + '.' + k : k;
            let vHtml;
            if (typeof v === 'number') vHtml = renderNum(v, cp);
            else if (typeof v === 'boolean') vHtml = v ? '<span class="bool-true">✓</span>' : '<span class="bool-false">✗</span>';
            else if (v === null || v === undefined) vHtml = '<span class="val-null">—</span>';
            else if (typeof v === 'object') vHtml = '<span class="val-str mono">' + escHtml(JSON.stringify(v)) + '</span>';
            else vHtml = '<span class="val-str">' + escHtml(String(v)) + '</span>';
            return '<span class="co-key">' + escHtml(k) + ':</span> ' + vHtml;
        });
        return '<span class="compact-obj">' + parts.join(' &nbsp; ') + '</span>';
    }

    function renderArr(arr, path, depth, inCell) {
        if (arr.length === 0) return '<span class="val-null">[ ]</span>';
        if (depth < 2 && arr.some((item) => isComplex(item) && !Array.isArray(item))) {
            return renderArrTable(arr, path, depth);
        }
        if (arr.length <= 12 && arr.every((v) => !isComplex(v))) {
            return arr.map((v, i) => renderValue(v, path + '.' + i, depth, inCell)).join(', ');
        }
        return '<span class="val-null">[' + arr.length + ' items]</span>';
    }

    function renderArrTable(arr, path, depth) {
        const colSet = new Set();
        arr.forEach((item) => {
            if (item && typeof item === 'object' && !Array.isArray(item)) {
                Object.keys(item).forEach((k) => colSet.add(k));
            }
        });
        const cols = Array.from(colSet);
        if (cols.length === 0) return '<span class="val-null">[ ]</span>';
        let html = '<div class="table-wrap"><table class="arr-table"><thead><tr>';
        cols.forEach((c) => { html += '<th>' + escHtml(fmtKey(c)) + '</th>'; });
        html += '</tr></thead><tbody>';
        arr.forEach((item, i) => {
            const obj = item && typeof item === 'object' ? item : {};
            html += '<tr data-filter-row="true">';
            cols.forEach((c) => {
                const cp = path + '.' + i + '.' + c;
                html += '<td>' + renderValue(obj[c], cp, depth + 1, true) + '</td>';
            });
            html += '</tr>';
        });
        return html + '</tbody></table></div>';
    }

    async function showTrend(path) {
        if (!_disk || !path) return;
        if (_trendAbort) _trendAbort.abort();
        if (_trendResizeObserver) {
            _trendResizeObserver.disconnect();
            _trendResizeObserver = null;
        }
        _activeTrend = null;
        _trendAbort = new AbortController();
        const seq = ++_trendSeq;

        detailsTrend.classList.remove('is-hidden');
        detailsTrend.innerHTML =
            '<div class="trend-panel"><div class="trend-panel-header">' +
            '<span class="trend-title">Loading trend for <code>' + escHtml(path) + '</code>…</span>' +
            '<button type="button" class="trend-close-btn" data-action="close-trend" aria-label="Close trend">&#x2715;</button>' +
            '</div></div>';
        modalBody.scrollTop = 0;

        try {
            const payload = await apiFetch(
                '/api/smart/trend?disk=' + encodeURIComponent(_disk) +
                '&path=' + encodeURIComponent(path) + '&limit=200',
                { signal: _trendAbort.signal }
            );
            if (seq !== _trendSeq) return;
            const data = (payload && payload.data) || {};
            renderTrend(path, data.points || [], data);
        } catch (err) {
            if (err.name === 'AbortError' || seq !== _trendSeq) return;
            detailsTrend.innerHTML =
                '<div class="trend-panel"><div class="trend-panel-header">' +
                '<span class="trend-title">Trend unavailable for <code>' + escHtml(path) + '</code></span>' +
                '<button type="button" class="trend-close-btn" data-action="close-trend" aria-label="Close trend">&#x2715;</button>' +
                '</div><div class="err-msg">' + escHtml(err.message || 'Failed to load trend data.') + '</div></div>';
        }
    }

    function closeTrend() {
        if (_trendAbort) _trendAbort.abort();
        if (_trendResizeObserver) {
            _trendResizeObserver.disconnect();
            _trendResizeObserver = null;
        }
        _activeTrend = null;
        detailsTrend.classList.add('is-hidden');
        detailsTrend.innerHTML = '';
    }

    function renderTrend(path, points, meta) {
        if (points.length === 0) {
            if (_trendResizeObserver) {
                _trendResizeObserver.disconnect();
                _trendResizeObserver = null;
            }
            _activeTrend = null;
            detailsTrend.innerHTML =
                '<div class="trend-panel"><div class="trend-panel-header">' +
                '<span class="trend-title">No numeric data for <code>' + escHtml(path) + '</code></span>' +
                '<button type="button" class="trend-close-btn" data-action="close-trend" aria-label="Close trend">&#x2715;</button>' +
                '</div></div>';
            return;
        }

        const total = Number((meta && meta.total_records) || 0);
        const matched = Number((meta && meta.matched_records) || points.length);
        const nonNumeric = Number((meta && meta.non_numeric_count) || 0);
        let sub = matched + ' pts';
        if (total > 0) sub += ' / ' + total + ' records';
        if (nonNumeric > 0) sub += ' · ' + nonNumeric + ' skipped';

        const values = points.map((p) => p.value);
        const latest = points[points.length - 1];
        const minV = Math.min(...values);
        const maxV = Math.max(...values);
        const avgV = values.reduce((a, b) => a + b, 0) / values.length;
        const csvUrl = '/api/smart/trend.csv?disk=' + encodeURIComponent(_disk) + '&path=' + encodeURIComponent(path) + '&limit=200';

        detailsTrend.innerHTML =
            '<div class="trend-panel">' +
            '<div class="trend-panel-header">' +
            '<span class="trend-title">Trend <code>' + escHtml(path) + '</code>' +
            '<span class="trend-meta">(' + escHtml(sub) + ')</span></span>' +
            '<div class="trend-header-actions">' +
                '<a class="btn btn-secondary btn-sm" href="' + escAttr(csvUrl) + '">Export CSV</a>' +
                '<button type="button" class="trend-close-btn" data-action="close-trend" aria-label="Close trend">&#x2715;</button>' +
            '</div>' +
            '</div>' +
            '<div class="trend-stats tabular">' +
            '<span class="trend-stat-pill">Latest<strong>' + escHtml(fmtNum(latest.value)) + '</strong></span>' +
            '<span class="trend-stat-pill">Min<strong>' + escHtml(fmtNum(minV)) + '</strong></span>' +
            '<span class="trend-stat-pill">Max<strong>' + escHtml(fmtNum(maxV)) + '</strong></span>' +
            '<span class="trend-stat-pill">Avg<strong>' + escHtml(fmtNum(avgV)) + '</strong></span>' +
            '</div>' +
            '<div class="trend-canvas-wrap"><canvas id="trend-canvas" class="trend-canvas"></canvas></div>' +
            '</div>';

        const canvas = document.getElementById('trend-canvas');
        if (!canvas) return;
        canvas.setAttribute('role', 'img');
        canvas.setAttribute(
            'aria-label',
            'Trend chart for ' + path + '. Latest ' + fmtNum(latest.value) + ', min ' + fmtNum(minV) + ', max ' + fmtNum(maxV) + '.'
        );

        _activeTrend = { path, points, hoverIdx: -1, padL: 62, padR: 20 };
        bindTrendCanvasInteractions(canvas);
        requestAnimationFrame(() => redrawActiveTrend());

        if (_trendResizeObserver) {
            _trendResizeObserver.disconnect();
        }
        if (typeof ResizeObserver === 'function') {
            _trendResizeObserver = new ResizeObserver(() => redrawActiveTrend());
            _trendResizeObserver.observe(canvas);
        }
    }

    function bindTrendCanvasInteractions(canvas) {
        canvas.addEventListener('mousemove', (e) => {
            if (!_activeTrend || !_activeTrend.points.length) return;
            const rect = canvas.getBoundingClientRect();
            const relX = e.clientX - rect.left;
            const padL = _activeTrend.padL || 62;
            const padR = _activeTrend.padR || 20;
            const cW = Math.max(rect.width - padL - padR, 1);
            const ratio = Math.min(1, Math.max(0, (relX - padL) / cW));
            const idx = Math.round(ratio * (_activeTrend.points.length - 1));
            if (_activeTrend.hoverIdx !== idx) {
                _activeTrend.hoverIdx = idx;
                redrawActiveTrend();
            }
        });
        canvas.addEventListener('mouseleave', () => {
            if (_activeTrend && _activeTrend.hoverIdx !== -1) {
                _activeTrend.hoverIdx = -1;
                redrawActiveTrend();
            }
        });
    }

    function redrawActiveTrend() {
        const canvas = document.getElementById('trend-canvas');
        if (!canvas || !_activeTrend) return;
        drawChart(canvas, _activeTrend.points, _activeTrend.hoverIdx);
    }

    function drawChart(canvas, points, hoverIdx) {
        const dpr = Math.min(window.devicePixelRatio || 1, 2);
        const cssW = canvas.clientWidth || 760;
        const cssH = canvas.clientHeight || 220;
        const targetW = Math.round(cssW * dpr);
        const targetH = Math.round(cssH * dpr);
        if (canvas.width !== targetW || canvas.height !== targetH) {
            canvas.width = targetW;
            canvas.height = targetH;
        }

        const ctx = canvas.getContext('2d');
        ctx.save();
        ctx.scale(dpr, dpr);

        const styles = getComputedStyle(document.documentElement);
        const panelBg = styles.getPropertyValue('--panel').trim() || '#ffffff';
        const lineColor = styles.getPropertyValue('--primary').trim() || '#326ce5';
        const gridColor = styles.getPropertyValue('--line-soft').trim() || '#edf1f7';
        const axisColor = styles.getPropertyValue('--line').trim() || '#dce3ee';
        const mutedColor = styles.getPropertyValue('--muted').trim() || '#62708a';
        const textColor = styles.getPropertyValue('--text').trim() || '#151e30';

        const vals = points.map((p) => p.value);
        let minV = Math.min(...vals);
        let maxV = Math.max(...vals);
        if (minV === maxV) {
            minV -= 1;
            maxV += 1;
        } else {
            const margin = (maxV - minV) * 0.08;
            minV -= margin;
            maxV += margin;
        }
        const rng = maxV - minV;

        const yTicks = 4;
        ctx.font = '11px system-ui, -apple-system, sans-serif';
        const yLabels = [];
        let maxLabelW = 36;
        for (let i = 0; i <= yTicks; i++) {
            const v = minV + (rng * i) / yTicks;
            const lbl = fmtCompactNum(v);
            yLabels.push({ v, lbl });
            maxLabelW = Math.max(maxLabelW, ctx.measureText(lbl).width);
        }

        const W = cssW;
        const H = cssH;
        const padL = Math.ceil(maxLabelW) + 18;
        const padR = 20;
        const padT = 18;
        const padB = 42;
        if (_activeTrend) {
            _activeTrend.padL = padL;
            _activeTrend.padR = padR;
        }
        const cW = Math.max(W - padL - padR, 10);
        const cH = Math.max(H - padT - padB, 10);

        const px = (i) => padL + (points.length === 1 ? cW / 2 : (cW * i) / (points.length - 1));
        const py = (v) => padT + cH - (cH * (v - minV)) / rng;

        ctx.fillStyle = panelBg;
        ctx.fillRect(0, 0, W, H);

        ctx.textAlign = 'right';
        yLabels.forEach((tick) => {
            const y = py(tick.v);
            ctx.strokeStyle = gridColor;
            ctx.lineWidth = 1;
            ctx.beginPath();
            ctx.moveTo(padL, y);
            ctx.lineTo(padL + cW, y);
            ctx.stroke();

            ctx.fillStyle = mutedColor;
            ctx.fillText(tick.lbl, padL - 8, y + 4);
        });

        ctx.strokeStyle = axisColor;
        ctx.lineWidth = 1.25;
        ctx.beginPath();
        ctx.moveTo(padL, padT);
        ctx.lineTo(padL, padT + cH);
        ctx.lineTo(padL + cW, padT + cH);
        ctx.stroke();

        const maxTicks = Math.max(2, Math.floor(cW / 85));
        const step = Math.max(1, Math.ceil(points.length / maxTicks));
        ctx.textAlign = 'center';
        ctx.font = '10px system-ui, -apple-system, sans-serif';
        ctx.fillStyle = mutedColor;
        const drawXTick = (idx) => {
            const x = px(idx);
            const d = new Date(points[idx].collected_at);
            if (Number.isNaN(d.getTime())) return;
            ctx.fillText((d.getMonth() + 1) + '/' + d.getDate(), x, padT + cH + 16);
            ctx.fillText(pad2(d.getHours()) + ':' + pad2(d.getMinutes()), x, padT + cH + 29);
        };
        for (let j = 0; j < points.length; j += step) {
            drawXTick(j);
        }
        const last = points.length - 1;
        if (last > 0 && last % step !== 0 && px(last) - px(last - (last % step)) > 48) {
            drawXTick(last);
        }

        if (points.length > 1) {
            const isDark = document.documentElement.getAttribute('data-theme') === 'dark';
            const grad = ctx.createLinearGradient(0, padT, 0, padT + cH);
            grad.addColorStop(0, isDark ? 'rgba(91, 147, 255, 0.24)' : 'rgba(50, 108, 229, 0.22)');
            grad.addColorStop(1, isDark ? 'rgba(91, 147, 255, 0.01)' : 'rgba(50, 108, 229, 0.01)');
            ctx.fillStyle = grad;
            ctx.beginPath();
            points.forEach((p, i) => {
                if (i === 0) ctx.moveTo(px(i), py(p.value));
                else ctx.lineTo(px(i), py(p.value));
            });
            ctx.lineTo(px(last), padT + cH);
            ctx.lineTo(px(0), padT + cH);
            ctx.closePath();
            ctx.fill();
        }

        ctx.strokeStyle = lineColor;
        ctx.lineWidth = 2.2;
        ctx.lineJoin = 'round';
        ctx.beginPath();
        points.forEach((p, i) => {
            if (i === 0) ctx.moveTo(px(i), py(p.value));
            else ctx.lineTo(px(i), py(p.value));
        });
        ctx.stroke();

        ctx.fillStyle = lineColor;
        const dotStep = points.length <= 32 ? 1 : Math.ceil(points.length / 24);
        for (let k = 0; k < points.length; k++) {
            if (k % dotStep === 0 || k === last) {
                ctx.beginPath();
                ctx.arc(px(k), py(points[k].value), 2.8, 0, Math.PI * 2);
                ctx.fill();
            }
        }

        if (hoverIdx >= 0 && hoverIdx < points.length) {
            const pt = points[hoverIdx];
            const hx = px(hoverIdx);
            const hy = py(pt.value);

            ctx.save();
            ctx.strokeStyle = axisColor;
            ctx.lineWidth = 1;
            ctx.setLineDash([4, 3]);
            ctx.beginPath();
            ctx.moveTo(hx, padT);
            ctx.lineTo(hx, padT + cH);
            ctx.stroke();
            ctx.restore();

            ctx.beginPath();
            ctx.arc(hx, hy, 5.5, 0, Math.PI * 2);
            ctx.fillStyle = panelBg;
            ctx.fill();
            ctx.lineWidth = 2.5;
            ctx.strokeStyle = lineColor;
            ctx.stroke();

            const line1 = 'Value: ' + fmtNum(pt.value);
            const line2 = fmtDate(pt.collected_at);
            ctx.font = '600 11px system-ui, -apple-system, sans-serif';
            const w1 = ctx.measureText(line1).width;
            ctx.font = '10px system-ui, -apple-system, sans-serif';
            const w2 = ctx.measureText(line2).width;
            const boxW = Math.max(w1, w2) + 20;
            const boxH = 42;
            let bx = hx + 12;
            if (bx + boxW > W - 8) bx = hx - boxW - 12;
            if (bx < 8) bx = 8;
            let by = hy - boxH - 8;
            if (by < 6) by = hy + 10;

            ctx.fillStyle = panelBg;
            ctx.strokeStyle = lineColor;
            ctx.lineWidth = 1.2;
            ctx.beginPath();
            if (typeof ctx.roundRect === 'function') {
                ctx.roundRect(bx, by, boxW, boxH, 7);
            } else {
                ctx.rect(bx, by, boxW, boxH);
            }
            ctx.fill();
            ctx.stroke();

            ctx.textAlign = 'left';
            ctx.fillStyle = textColor;
            ctx.font = '600 11px system-ui, -apple-system, sans-serif';
            ctx.fillText(line1, bx + 10, by + 17);
            ctx.fillStyle = mutedColor;
            ctx.font = '10px system-ui, -apple-system, sans-serif';
            ctx.fillText(line2, bx + 10, by + 33);
        }

        ctx.restore();
    }

    function fmtKey(k) {
        return k.replace(/_/g, ' ').replace(/\b\w/g, (c) => c.toUpperCase());
    }

    if (collectBtn) {
        collectBtn.addEventListener('click', collectNow);
    }
    if (refreshBtn) {
        refreshBtn.addEventListener('click', () => {
            refreshOverview(false);
            loadRecentAlerts();
        });
    }
    if (alertsRefreshBtn) {
        alertsRefreshBtn.addEventListener('click', loadRecentAlerts);
    }
    if (searchInput) {
        searchInput.addEventListener('input', () => {
            _searchQuery = searchInput.value;
            applyTableFilters();
        });
    }
    if (healthFilters) {
        healthFilters.addEventListener('click', (e) => {
            const btn = e.target.closest('.filter-chip');
            if (!btn) return;
            _healthFilter = btn.getAttribute('data-filter') || 'all';
            healthFilters.querySelectorAll('.filter-chip').forEach((c) => {
                const active = c === btn;
                c.classList.toggle('is-active', active);
                c.setAttribute('aria-pressed', active ? 'true' : 'false');
            });
            applyTableFilters();
        });
    }
    if (tbody) {
        tbody.addEventListener('click', (e) => {
            const btn = e.target.closest('[data-action="details"]');
            if (!btn) return;
            const disk = btn.getAttribute('data-disk');
            const label = btn.getAttribute('data-label') || '';
            if (disk) openDetails(disk, label);
        });
    }

    if (modal) {
        modal.addEventListener('click', (e) => {
            if (e.target === modal) {
                closeDetails();
                return;
            }
            const stBtn = e.target.closest('[data-selftest]');
            if (stBtn) {
                triggerSelfTest(stBtn.getAttribute('data-selftest'));
            }
        });
    }
    if (btnModalClose) {
        btnModalClose.addEventListener('click', closeDetails);
    }
    if (btnRawToggle) {
        btnRawToggle.addEventListener('click', () => {
            if (!_currentData) return;
            _rawMode = !_rawMode;
            btnRawToggle.textContent = _rawMode ? 'Formatted' : 'Raw JSON';
            renderCurrentView();
        });
    }
    if (btnCopyJson) {
        btnCopyJson.addEventListener('click', async () => {
            if (!_currentData) return;
            try {
                await copyText(JSON.stringify(_currentData, null, 2));
                toast('SMART JSON copied to clipboard', 'success', 2000);
            } catch (_) {
                toast('Failed to copy JSON', 'error');
            }
        });
    }
    if (btnDownloadJson) {
        btnDownloadJson.addEventListener('click', () => {
            if (!_currentData) return;
            const safeDisk = (_disk || 'disk').replace(/[^a-zA-Z0-9._-]+/g, '_');
            const recId = _history[_histIdx] ? _history[_histIdx].id : 'latest';
            downloadText('smart-' + safeDisk + '-' + recId + '.json', JSON.stringify(_currentData, null, 2), 'application/json;charset=utf-8');
        });
    }
    if (histPrev) {
        histPrev.addEventListener('click', () => navHistory(-1));
    }
    if (histNext) {
        histNext.addEventListener('click', () => navHistory(1));
    }
    if (histSelect) {
        histSelect.addEventListener('change', () => {
            const id = parseInt(histSelect.value, 10);
            const idx = _history.findIndex((r) => r.id === id);
            if (idx < 0) return;
            _histIdx = idx;
            updateHistoryNav();
            loadRecord(id);
        });
    }
    if (detailSearch) {
        detailSearch.addEventListener('input', () => {
            _detailFilter = detailSearch.value;
            applyDetailFilter();
        });
    }

    if (detailsContent) {
        detailsContent.addEventListener('click', (e) => {
            const trendBtn = e.target.closest('[data-action="trend"]');
            if (trendBtn) {
                showTrend(trendBtn.getAttribute('data-path'));
                return;
            }
            const anomalyBtn = e.target.closest('[data-action="toggle-anomalies"]');
            if (anomalyBtn) {
                const secId = anomalyBtn.getAttribute('data-section-id') || '';
                if (!secId) return;
                if (_anomalySections.has(secId)) {
                    _anomalySections.delete(secId);
                } else {
                    _anomalySections.add(secId);
                }
                anomalyBtn.classList.toggle('is-active', _anomalySections.has(secId));
                applyDetailFilter();
                return;
            }
            const hdr = e.target.closest('[data-action="toggle-section"]');
            if (hdr) {
                const isOpen = hdr.classList.contains('is-open');
                setSectionOpen(hdr, !isOpen);
            }
        });
    }
    if (detailsTrend) {
        detailsTrend.addEventListener('click', (e) => {
            if (e.target.closest('[data-action="close-trend"]')) {
                closeTrend();
            }
        });
    }

    document.addEventListener('keydown', (e) => {
        if (!_disk) return;
        if (e.key === 'Escape') {
            e.preventDefault();
            closeDetails();
            return;
        }
        if (e.key === 'Tab') {
            const focusables = Array.from(
                modalPanel.querySelectorAll('button:not(:disabled), select:not(:disabled), input:not(:disabled), [href], [tabindex]:not([tabindex="-1"])')
            ).filter((el) => el.getClientRects().length > 0);
            if (!focusables.length) return;
            const first = focusables[0];
            const last = focusables[focusables.length - 1];
            const active = document.activeElement;
            if (!modalPanel.contains(active) || active === modalPanel) {
                (e.shiftKey ? last : first).focus();
                e.preventDefault();
                return;
            }
            if (e.shiftKey && active === first) {
                last.focus();
                e.preventDefault();
            } else if (!e.shiftKey && active === last) {
                first.focus();
                e.preventDefault();
            }
        }
    });

    document.addEventListener('click', (e) => {
        if (e.target.closest('[data-theme-toggle]') && _activeTrend) {
            requestAnimationFrame(() => redrawActiveTrend());
        }
    });

    setInterval(() => {
        if (!_disk && !document.hidden) {
            refreshOverview(true);
            loadRecentAlerts();
        }
    }, AUTO_REFRESH_MS);

    refreshRelativeTimes();
    refreshOverview(true);
    loadRecentAlerts();
})();
