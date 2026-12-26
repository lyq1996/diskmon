(function() {
    'use strict';

    const { apiFetch, toast, fmtDate, escHtml, escAttr } = window.DiskMon;

    let _dirty = false;
    let _editVersion = 0;
    let _saveStatusTimer = null;

    const CHANNEL_CONFIG_CLASS = {
        webhook: 'webhook-config',
        wecom_app: 'wecom-config',
        telegram: 'telegram-config',
        smtp: 'smtp-config',
        dingtalk: 'dingtalk-config',
        feishu: 'feishu-config',
        bark: 'bark-config'
    };

    const settingsRoot = document.getElementById('settings-root');
    const diskTbody = document.querySelector('#disk-table tbody');
    const channelTbody = document.querySelector('#channel-table tbody');
    const addDiskBtn = document.getElementById('add-disk-btn');
    const scanDisksBtn = document.getElementById('scan-disks-btn');
    const scanStatus = document.getElementById('scan-status');
    const scanResults = document.getElementById('scan-results');
    const addChannelBtn = document.getElementById('add-channel-btn');
    const reportModeSelect = document.getElementById('smart-report-mode');
    const reportIntervalGroup = document.getElementById('smart-report-interval-group');
    const reportCronGroup = document.getElementById('smart-report-cron-group');
    const reportCronInput = document.getElementById('smart-report-cron-expr');
    const reportSendBtn = document.getElementById('smart-report-send-btn');
    const reportStatusText = document.getElementById('smart-report-status');
    const reportRefreshBtn = document.getElementById('report-status-refresh-btn');
    const channelTestStatus = document.getElementById('channel-test-status');
    const viewLogsBtn = document.getElementById('view-logs-btn');
    const closeLogsBtn = document.getElementById('close-logs-btn');
    const logViewerPanel = document.getElementById('log-viewer-panel');
    const logViewerPre = document.getElementById('log-viewer-pre');
    const saveBtn = document.getElementById('save-btn');
    const saveStatus = document.getElementById('save-status');
    const dirtyPill = document.getElementById('dirty-pill');

    function setDirty(flag) {
        _dirty = Boolean(flag);
        if (_dirty) {
            _editVersion++;
        }
        if (dirtyPill) {
            dirtyPill.classList.toggle('is-hidden', !_dirty);
        }
    }

    window.addEventListener('beforeunload', (e) => {
        if (!_dirty) return;
        e.preventDefault();
        e.returnValue = '';
    });

    const MULTI_DISK_PREFIXES = (settingsRoot && settingsRoot.getAttribute('data-multi-disk-prefixes') || '')
        .split('|')
        .map((p) => p.trim().toLowerCase())
        .filter(Boolean);

    function isMultiDiskControllerType(typ) {
        const lower = (typ || '').trim().toLowerCase();
        return MULTI_DISK_PREFIXES.some((p) => lower.startsWith(p));
    }

    function diskStorageKey(path, typ) {
        const p = (path || '').trim();
        const t = (typ || '').trim();
        return isMultiDiskControllerType(t) ? (p + '::' + t) : p;
    }

    function syncDiskEmptyState() {
        if (!diskTbody) return;
        const rows = diskTbody.querySelectorAll('tr.disk-row');
        const placeholder = diskTbody.querySelector('tr[data-empty-row="disk"]');
        if (rows.length === 0 && !placeholder) {
            const tr = document.createElement('tr');
            tr.setAttribute('data-empty-row', 'disk');
            tr.innerHTML = '<td colspan="5" class="empty-row-cell">No devices configured yet. Click "+ Add Device" or "Scan Disks" below.</td>';
            diskTbody.appendChild(tr);
        } else if (rows.length > 0 && placeholder) {
            placeholder.remove();
        }
    }

    function currentDiskKeys() {
        const keys = new Set();
        document.querySelectorAll('#disk-table tbody tr.disk-row').forEach((tr) => {
            const path = valOf(tr, '.disk-path');
            const type = valOf(tr, '.disk-type');
            if (!path) return;
            keys.add(diskStorageKey(path, type));
            if (!isMultiDiskControllerType(type)) {
                keys.add(path);
            }
        });
        return keys;
    }

    function syncScanResultButtons() {
        if (!scanResults) return;
        const keys = currentDiskKeys();
        scanResults.querySelectorAll('[data-action="add-scanned"]').forEach((btn) => {
            const path = btn.getAttribute('data-path') || '';
            const rawPath = btn.getAttribute('data-raw-path') || '';
            const type = btn.getAttribute('data-type') || '';
            const isAdded = keys.has(diskStorageKey(path, type)) ||
                (!isMultiDiskControllerType(type) && (keys.has(path) || (rawPath && keys.has(rawPath))));
            btn.disabled = isAdded;
            btn.textContent = isAdded ? 'Added' : (btn.getAttribute('data-add-label') || '+ Add');
        });
    }

    function addDiskRow(initial) {
        if (!diskTbody) return;
        const placeholder = diskTbody.querySelector('tr[data-empty-row="disk"]');
        if (placeholder) placeholder.remove();

        const init = initial || {};
        const tr = document.createElement('tr');
        tr.className = 'disk-row';
        tr.innerHTML =
            '<td data-label="Label / Bay"><input type="text" class="disk-label" value="' + escAttr(init.label || '') + '" placeholder="Bay 1"></td>' +
            '<td data-label="Device Path"><input type="text" class="disk-path mono" value="' + escAttr(init.path || '') + '" placeholder="/dev/disk/by-id/... or /dev/sda"></td>' +
            '<td data-label="Type (-d)"><input type="text" class="disk-type mono" value="' + escAttr(init.type || '') + '" placeholder="sat / nvme / megaraid,0"></td>' +
            '<td data-label="Power Mode (-n)"><select class="disk-power-mode" aria-label="Power mode">' +
                '<option value="">Always Active</option>' +
                '<option value="standby">Standby (-n standby)</option>' +
                '<option value="idle">Idle (-n idle)</option>' +
                '<option value="sleep">Sleep (-n sleep)</option>' +
            '</select></td>' +
            '<td data-label="Action"><button class="btn btn-danger btn-sm" type="button" data-action="remove-disk">Remove</button></td>';
        if (init.power_mode) {
            const sel = tr.querySelector('.disk-power-mode');
            if (sel) sel.value = init.power_mode;
        }
        diskTbody.appendChild(tr);
        if (!init.path) {
            const input = tr.querySelector('.disk-path');
            if (input) input.focus();
        }
        syncScanResultButtons();
        setDirty(true);
    }

    async function scanDisks() {
        if (!scanDisksBtn || !scanResults) return;
        scanDisksBtn.disabled = true;
        if (scanStatus) {
            scanStatus.className = 'hint-text text-muted';
            scanStatus.textContent = 'Scanning devices via smartctl...';
        }
        try {
            const payload = await apiFetch('/api/disks/scan');
            const disks = (payload && payload.data && payload.data.disks) || [];
            if (disks.length === 0) {
                scanResults.classList.remove('is-hidden');
                scanResults.innerHTML = '<div class="scan-results-head"><span>Discovered Devices (0)</span><button type="button" class="btn btn-ghost btn-sm" data-action="close-scan">Close</button></div><div class="text-muted">No SMART-capable disks found.</div>';
            } else {
                const keys = currentDiskKeys();
                const itemsHtml = disks.map((d) => {
                    const preferred = d.by_id_path || d.path;
                    const meta = [d.protocol, d.type ? '-d ' + d.type : ''].filter(Boolean).join(' · ');
                    const addLabel = '+ Add' + (d.by_id_path ? ' (by-id)' : '');
                    const inDom = keys.has(diskStorageKey(preferred, d.type || '')) ||
                        (!isMultiDiskControllerType(d.type || '') && (keys.has(d.path) || (d.by_id_path && keys.has(d.by_id_path))));
                    return '<div class="scan-disk-item">' +
                        '<div class="scan-disk-info">' +
                            '<code class="code-pill">' + escHtml(d.path) + '</code>' +
                            (d.by_id_path ? '<span class="mono text-muted">' + escHtml(d.by_id_path) + '</span>' : '') +
                            (meta ? '<span class="text-muted">' + escHtml(meta) + '</span>' : '') +
                        '</div>' +
                        '<div>' + (d.already_monitored
                            ? '<span class="text-ok">Monitored</span>'
                            : '<button type="button" class="btn btn-secondary btn-sm" data-action="add-scanned" data-path="' + escAttr(preferred) + '" data-raw-path="' + escAttr(d.path) + '" data-type="' + escAttr(d.type || '') + '" data-add-label="' + escAttr(addLabel) + '"' + (inDom ? ' disabled' : '') + '>' + escHtml(inDom ? 'Added' : addLabel) + '</button>') +
                        '</div>' +
                    '</div>';
                }).join('');
                scanResults.classList.remove('is-hidden');
                scanResults.innerHTML = '<div class="scan-results-head"><span>Discovered Devices (' + disks.length + ')</span><button type="button" class="btn btn-ghost btn-sm" data-action="close-scan">Close</button></div>' + itemsHtml;
            }
            if (scanStatus) scanStatus.textContent = '';
        } catch (err) {
            const msg = err.message || 'Scan failed';
            if (scanStatus) {
                scanStatus.className = 'hint-text text-error';
                scanStatus.textContent = msg;
            }
            toast(msg, 'error');
        } finally {
            scanDisksBtn.disabled = false;
        }
    }

    function syncChannelEmptyState() {
        if (!channelTbody) return;
        const rows = channelTbody.querySelectorAll('tr.channel-row');
        const placeholder = channelTbody.querySelector('tr[data-empty-row="channel"]');
        if (rows.length === 0 && !placeholder) {
            const tr = document.createElement('tr');
            tr.setAttribute('data-empty-row', 'channel');
            tr.innerHTML = '<td colspan="5" class="empty-row-cell">No channels configured yet. Click "+ Add Channel" to create one.</td>';
            channelTbody.appendChild(tr);
        } else if (rows.length > 0 && placeholder) {
            placeholder.remove();
        }
    }

    function toChannelID(name, type, usedIDs) {
        let base = (name || '').toLowerCase().trim().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '');
        if (!base) {
            base = (type || 'channel').toLowerCase();
        }
        let n = 1;
        let candidate = base + '-' + n;
        while (usedIDs && usedIDs.has(candidate)) {
            n++;
            candidate = base + '-' + n;
        }
        if (usedIDs) usedIDs.add(candidate);
        return candidate;
    }

    function ensureChannelUIState() {
        document.querySelectorAll('#channel-table .channel-row').forEach((row) => {
            const typeSelect = row.querySelector('.channel-type');
            if (!typeSelect) return;
            row.dataset.type = typeSelect.value || 'webhook';
        });
    }

    function addChannelRow() {
        if (!channelTbody) return;
        const placeholder = channelTbody.querySelector('tr[data-empty-row="channel"]');
        if (placeholder) placeholder.remove();

        const tr = document.createElement('tr');
        tr.className = 'channel-row';
        tr.dataset.type = 'webhook';
        tr.innerHTML =
            '<td data-label="Name"><input type="hidden" class="channel-id" value=""><input type="text" class="channel-name" placeholder="Ops Channel"></td>' +
            '<td data-label="Type"><select class="channel-type" aria-label="Channel type">' +
                '<option value="webhook" selected>Webhook</option>' +
                '<option value="wecom_app">WeCom App</option>' +
                '<option value="telegram">Telegram</option>' +
                '<option value="smtp">Email (SMTP)</option>' +
                '<option value="dingtalk">DingTalk</option>' +
                '<option value="feishu">Feishu</option>' +
                '<option value="bark">Bark</option>' +
            '</select></td>' +
            '<td data-label="Enabled"><input type="checkbox" class="channel-enabled" aria-label="Channel enabled" checked></td>' +
            '<td data-label="Configuration">' +
                '<div class="channel-config webhook-config"><input type="text" class="channel-webhook-url" placeholder="https://example.com/disk-alert"></div>' +
                '<div class="channel-config wecom-config">' +
                    '<input type="text" class="channel-wecom-corp-id" placeholder="CorpID">' +
                    '<input type="number" class="channel-wecom-agent-id" placeholder="AgentID" min="1" step="1">' +
                    '<div><div class="secret-field-wrap"><input type="password" class="channel-wecom-secret" value="" data-secret-configured="false" data-configured-placeholder="Leave blank to keep secret" data-default-placeholder="Secret" placeholder="Secret" autocomplete="new-password"><button type="button" class="secret-toggle-btn" data-action="toggle-secret" aria-label="Toggle secret visibility" aria-pressed="false">Show</button></div></div>' +
                    '<input type="text" class="channel-wecom-to-user" placeholder="ToUser, e.g. @all">' +
                    '<input type="text" class="channel-wecom-to-party" placeholder="ToParty (optional)">' +
                    '<input type="text" class="channel-wecom-to-tag" placeholder="ToTag (optional)">' +
                    '<select class="channel-wecom-msg-type" aria-label="WeCom message type"><option value="text" selected>text</option><option value="markdown">markdown</option></select>' +
                '</div>' +
                '<div class="channel-config telegram-config">' +
                    '<div><div class="secret-field-wrap"><input type="password" class="channel-tg-token" value="" data-secret-configured="false" data-configured-placeholder="Leave blank to keep bot token" data-default-placeholder="Bot Token" placeholder="Bot Token" autocomplete="new-password"><button type="button" class="secret-toggle-btn" data-action="toggle-secret" aria-label="Toggle secret visibility" aria-pressed="false">Show</button></div></div>' +
                    '<input type="text" class="channel-tg-chat-id" placeholder="Chat ID">' +
                    '<input type="text" class="channel-tg-api-base" placeholder="API Base (optional)">' +
                '</div>' +
                '<div class="channel-config smtp-config">' +
                    '<input type="text" class="channel-smtp-host" placeholder="SMTP Host">' +
                    '<input type="number" class="channel-smtp-port" placeholder="Port (587)" min="1" max="65535" step="1">' +
                    '<input type="text" class="channel-smtp-user" placeholder="Username">' +
                    '<div><div class="secret-field-wrap"><input type="password" class="channel-smtp-pass" value="" data-secret-configured="false" data-configured-placeholder="Leave blank to keep password" data-default-placeholder="Password" placeholder="Password" autocomplete="new-password"><button type="button" class="secret-toggle-btn" data-action="toggle-secret" aria-label="Toggle secret visibility" aria-pressed="false">Show</button></div></div>' +
                    '<input type="text" class="channel-smtp-from" placeholder="From Email">' +
                    '<input type="text" class="channel-smtp-to" placeholder="To Emails (comma-separated)">' +
                    '<label class="toggle-label"><input type="checkbox" class="channel-smtp-tls" checked> Use TLS / STARTTLS</label>' +
                '</div>' +
                '<div class="channel-config dingtalk-config">' +
                    '<input type="text" class="channel-dingtalk-url" placeholder="DingTalk Webhook URL">' +
                    '<div><div class="secret-field-wrap"><input type="password" class="channel-dingtalk-secret" value="" data-secret-configured="false" data-configured-placeholder="Leave blank to keep secret" data-default-placeholder="Signing Secret (optional)" placeholder="Signing Secret (optional)" autocomplete="new-password"><button type="button" class="secret-toggle-btn" data-action="toggle-secret" aria-label="Toggle secret visibility" aria-pressed="false">Show</button></div></div>' +
                '</div>' +
                '<div class="channel-config feishu-config">' +
                    '<input type="text" class="channel-feishu-url" placeholder="Feishu Webhook URL">' +
                    '<div><div class="secret-field-wrap"><input type="password" class="channel-feishu-secret" value="" data-secret-configured="false" data-configured-placeholder="Leave blank to keep secret" data-default-placeholder="Signing Secret (optional)" placeholder="Signing Secret (optional)" autocomplete="new-password"><button type="button" class="secret-toggle-btn" data-action="toggle-secret" aria-label="Toggle secret visibility" aria-pressed="false">Show</button></div></div>' +
                '</div>' +
                '<div class="channel-config bark-config">' +
                    '<input type="text" class="channel-bark-url" placeholder="Server URL (https://api.day.app)">' +
                    '<div><div class="secret-field-wrap"><input type="password" class="channel-bark-key" value="" data-secret-configured="false" data-configured-placeholder="Leave blank to keep device key" data-default-placeholder="Device Key" placeholder="Device Key" autocomplete="new-password"><button type="button" class="secret-toggle-btn" data-action="toggle-secret" aria-label="Toggle secret visibility" aria-pressed="false">Show</button></div></div>' +
                    '<input type="text" class="channel-bark-group" placeholder="Group (DiskMon)">' +
                '</div>' +
            '</td>' +
            '<td data-label="Actions"><div class="channel-action-group"><button class="btn btn-secondary btn-sm" type="button" data-action="test-channel">Test</button><button class="btn btn-danger btn-sm" type="button" data-action="remove-channel">Remove</button></div></td>';
        channelTbody.appendChild(tr);
        const nameInput = tr.querySelector('.channel-name');
        if (nameInput) nameInput.focus();
        setDirty(true);
    }

    function valOf(row, sel) {
        const el = row.querySelector(sel);
        return el ? el.value.trim() : '';
    }

    function secretConfiguredOf(row, sel) {
        const el = row.querySelector(sel);
        return Boolean(el && el.getAttribute('data-secret-configured') === 'true');
    }

    function collectChannel(row, usedIDs) {
        const type = row.querySelector('.channel-type').value;
        const name = valOf(row, '.channel-name');
        const enabled = row.querySelector('.channel-enabled').checked;
        const existingId = valOf(row, '.channel-id');
        const id = existingId || toChannelID(name, type, usedIDs);
        const smtpTls = row.querySelector('.channel-smtp-tls');
        const cfg = {};
        if (type === 'webhook') {
            cfg.webhook = { url: valOf(row, '.channel-webhook-url') };
        } else if (type === 'wecom_app') {
            const rawAgent = valOf(row, '.channel-wecom-agent-id');
            const parsedAgent = rawAgent ? parseInt(rawAgent, 10) : 0;
            cfg.wecom_app = {
                corp_id: valOf(row, '.channel-wecom-corp-id'),
                agent_id: Number.isFinite(parsedAgent) ? parsedAgent : 0,
                secret: valOf(row, '.channel-wecom-secret'),
                to_user: valOf(row, '.channel-wecom-to-user'),
                to_party: valOf(row, '.channel-wecom-to-party'),
                to_tag: valOf(row, '.channel-wecom-to-tag'),
                msg_type: valOf(row, '.channel-wecom-msg-type') || 'text',
                safe: 0
            };
        } else if (type === 'telegram') {
            cfg.telegram = {
                bot_token: valOf(row, '.channel-tg-token'),
                chat_id: valOf(row, '.channel-tg-chat-id'),
                api_base: valOf(row, '.channel-tg-api-base')
            };
        } else if (type === 'smtp') {
            const rawPort = valOf(row, '.channel-smtp-port');
            const parsedPort = rawPort ? parseInt(rawPort, 10) : 587;
            cfg.smtp = {
                host: valOf(row, '.channel-smtp-host'),
                port: Number.isFinite(parsedPort) ? parsedPort : 0,
                username: valOf(row, '.channel-smtp-user'),
                password: valOf(row, '.channel-smtp-pass'),
                from: valOf(row, '.channel-smtp-from'),
                to: valOf(row, '.channel-smtp-to'),
                use_tls: Boolean(smtpTls && smtpTls.checked)
            };
        } else if (type === 'dingtalk') {
            cfg.dingtalk = {
                webhook_url: valOf(row, '.channel-dingtalk-url'),
                secret: valOf(row, '.channel-dingtalk-secret')
            };
        } else if (type === 'feishu') {
            cfg.feishu = {
                webhook_url: valOf(row, '.channel-feishu-url'),
                secret: valOf(row, '.channel-feishu-secret')
            };
        } else if (type === 'bark') {
            cfg.bark = {
                server_url: valOf(row, '.channel-bark-url'),
                device_key: valOf(row, '.channel-bark-key'),
                group: valOf(row, '.channel-bark-group')
            };
        }

        return {
            row,
            channel: {
                id,
                name: name || id,
                type,
                enabled,
                config: cfg
            },
            secretFlags: {
                wecom: secretConfiguredOf(row, '.channel-wecom-secret'),
                telegram: secretConfiguredOf(row, '.channel-tg-token'),
                bark: secretConfiguredOf(row, '.channel-bark-key')
            }
        };
    }

    function collectChannels() {
        const rows = Array.from(document.querySelectorAll('#channel-table tbody tr.channel-row'));
        const usedIDs = new Set();
        rows.forEach((row) => {
            const existing = valOf(row, '.channel-id');
            if (existing) usedIDs.add(existing);
        });
        return rows.map((row) => collectChannel(row, usedIDs));
    }

    function validateChannels(entries, setStatus) {
        for (let i = 0; i < entries.length; i++) {
            const { channel: ch, secretFlags } = entries[i];
            if (ch.type === 'webhook' && !ch.config.webhook.url) {
                setStatus('Channel "' + ch.name + '" requires a webhook URL.', true, false);
                return false;
            }
            if (ch.type === 'wecom_app') {
                const hasSecret = Boolean(ch.config.wecom_app.secret) || secretFlags.wecom;
                const hasTarget = Boolean(ch.config.wecom_app.to_user || ch.config.wecom_app.to_party || ch.config.wecom_app.to_tag);
                if (!ch.config.wecom_app.corp_id || !ch.config.wecom_app.agent_id || ch.config.wecom_app.agent_id <= 0 || !hasSecret || !hasTarget) {
                    setStatus('Channel "' + ch.name + '" requires CorpID, positive AgentID, Secret, and at least one recipient.', true, false);
                    return false;
                }
            }
            if (ch.type === 'telegram') {
                const hasTok = Boolean(ch.config.telegram.bot_token) || secretFlags.telegram;
                if (!hasTok || !ch.config.telegram.chat_id) {
                    setStatus('Channel "' + ch.name + '" requires Bot Token and Chat ID.', true, false);
                    return false;
                }
            }
            if (ch.type === 'smtp') {
                if (!ch.config.smtp.host || !ch.config.smtp.from || !ch.config.smtp.to) {
                    setStatus('Channel "' + ch.name + '" requires Host, From, and To.', true, false);
                    return false;
                }
                if (!Number.isFinite(ch.config.smtp.port) || ch.config.smtp.port < 1 || ch.config.smtp.port > 65535) {
                    setStatus('Channel "' + ch.name + '" SMTP port must be between 1 and 65535.', true, false);
                    return false;
                }
            }
            if (ch.type === 'dingtalk' && !ch.config.dingtalk.webhook_url) {
                setStatus('Channel "' + ch.name + '" requires DingTalk Webhook URL.', true, false);
                return false;
            }
            if (ch.type === 'feishu' && !ch.config.feishu.webhook_url) {
                setStatus('Channel "' + ch.name + '" requires Feishu Webhook URL.', true, false);
                return false;
            }
            if (ch.type === 'bark') {
                const hasKey = Boolean(ch.config.bark.device_key) || secretFlags.bark;
                if (!hasKey) {
                    setStatus('Channel "' + ch.name + '" requires Bark Device Key.', true, false);
                    return false;
                }
            }
        }
        return true;
    }

    async function testChannel(btn) {
        const row = btn.closest('tr.channel-row');
        if (!row) return;
        const usedIDs = new Set();
        document.querySelectorAll('#channel-table tbody tr.channel-row').forEach((r) => {
            const existing = valOf(r, '.channel-id');
            if (existing) usedIDs.add(existing);
        });
        const { channel } = collectChannel(row, usedIDs);

        btn.disabled = true;
        if (channelTestStatus) {
            channelTestStatus.className = 'hint-text text-muted';
            channelTestStatus.textContent = 'Testing channel "' + channel.name + '"...';
        }
        try {
            await apiFetch('/api/notify/test', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ channel })
            });
            const msg = 'Channel "' + channel.name + '" test message sent.';
            if (channelTestStatus) {
                channelTestStatus.className = 'hint-text text-ok';
                channelTestStatus.textContent = msg;
            }
            toast(msg, 'success');
        } catch (err) {
            const msg = err.message || 'Channel test failed';
            if (channelTestStatus) {
                channelTestStatus.className = 'hint-text text-error';
                channelTestStatus.textContent = msg;
            }
            toast(msg, 'error');
        } finally {
            btn.disabled = false;
        }
    }

    function updateSmartReportModeUI() {
        const mode = (reportModeSelect && reportModeSelect.value) || 'interval';
        if (reportIntervalGroup) {
            reportIntervalGroup.classList.toggle('is-hidden', mode !== 'interval');
        }
        if (reportCronGroup) {
            reportCronGroup.classList.toggle('is-hidden', mode !== 'cron');
        }
    }

    function applyReportStatus(status) {
        const data = status || {};
        const tzEl = document.getElementById('report-server-tz');
        const badge = document.getElementById('report-last-status');
        const reasonEl = document.getElementById('report-last-reason');
        const nextRunEl = document.getElementById('report-next-run');
        const attemptEl = document.getElementById('report-last-attempt');
        const sentEl = document.getElementById('report-last-sent');
        const errorEl = document.getElementById('report-last-error');
        const errorRow = document.getElementById('report-last-error-row');

        if (tzEl && data.server_timezone) tzEl.textContent = data.server_timezone;
        const known = ['idle', 'sent', 'failed', 'skipped'];
        const normalized = String(data.last_status || 'idle').toLowerCase();
        const safeStatus = known.includes(normalized) ? normalized : 'idle';
        if (badge) {
            badge.textContent = safeStatus;
            badge.className = 'report-status-badge report-status-' + safeStatus;
        }
        if (reasonEl) reasonEl.textContent = data.last_reason || '-';
        if (nextRunEl) nextRunEl.textContent = data.next_run_at ? fmtDate(data.next_run_at) : '-';
        if (attemptEl) attemptEl.textContent = data.last_attempt_at ? fmtDate(data.last_attempt_at) : '-';
        if (sentEl) sentEl.textContent = data.last_sent_at ? fmtDate(data.last_sent_at) : '-';
        if (errorEl) errorEl.textContent = data.last_error || '-';
        if (errorRow) errorRow.classList.toggle('is-hidden', !data.last_error);
    }

    async function loadSmartReportStatus() {
        if (reportRefreshBtn) reportRefreshBtn.disabled = true;
        try {
            const payload = await apiFetch('/api/report/status');
            applyReportStatus(payload && payload.data && payload.data.status);
        } catch (_) {
            applyReportStatus({
                last_status: 'failed',
                last_reason: '-',
                last_error: 'Failed to load scheduler status'
            });
        } finally {
            if (reportRefreshBtn) reportRefreshBtn.disabled = false;
        }
    }

    async function sendSmartReportNow() {
        if (!reportSendBtn) return;
        reportSendBtn.disabled = true;
        if (reportStatusText) {
            reportStatusText.className = 'hint-text text-muted';
            reportStatusText.textContent = 'Queuing report...';
        }
        try {
            await apiFetch('/api/report/send-now', { method: 'POST' });
            if (reportStatusText) {
                reportStatusText.className = 'hint-text text-ok';
                reportStatusText.textContent = 'SMART report queued.';
            }
            toast('SMART report queued', 'info', 2500);
            setTimeout(loadSmartReportStatus, 1200);
            setTimeout(loadSmartReportStatus, 3200);
        } catch (err) {
            const msg = err.message || 'Failed to queue SMART report';
            if (reportStatusText) {
                reportStatusText.className = 'hint-text text-error';
                reportStatusText.textContent = msg;
            }
            toast(msg, 'error');
        } finally {
            reportSendBtn.disabled = false;
        }
    }

    async function loadRecentLogs() {
        if (!logViewerPanel || !logViewerPre) return;
        viewLogsBtn.disabled = true;
        try {
            const payload = await apiFetch('/api/logs?lines=200');
            const lines = (payload && payload.data && payload.data.lines) || [];
            logViewerPre.textContent = lines.length ? lines.join('\n') : '(log file is empty)';
            logViewerPanel.classList.remove('is-hidden');
            logViewerPre.scrollTop = logViewerPre.scrollHeight;
        } catch (err) {
            toast(err.message || 'Failed to read logs', 'error');
        } finally {
            viewLogsBtn.disabled = false;
        }
    }

    function setSaveStatus(message, isError, loading) {
        if (_saveStatusTimer) {
            clearTimeout(_saveStatusTimer);
            _saveStatusTimer = null;
        }
        if (!saveStatus) return;
        saveStatus.className = loading ? 'save-status-loading text-muted' : (isError ? 'text-error' : 'text-ok');
        saveStatus.textContent = message;
    }

    function resetSecretToggle(input) {
        input.type = 'password';
        const wrap = input.closest('.secret-field-wrap');
        const tBtn = wrap && wrap.querySelector('[data-action="toggle-secret"]');
        if (tBtn) {
            tBtn.textContent = 'Show';
            tBtn.setAttribute('aria-pressed', 'false');
        }
    }

    function setSecretBadge(input, configured) {
        const holder = input.closest('.secret-field-wrap') && input.closest('.secret-field-wrap').parentElement;
        if (!holder) return;
        let badge = holder.querySelector('.secret-saved-badge');
        if (configured) {
            if (!badge) {
                badge = document.createElement('span');
                badge.className = 'secret-saved-badge';
                badge.textContent = 'Secret configured';
                holder.appendChild(badge);
            }
        } else if (badge) {
            badge.remove();
        }
    }

    async function saveSettings() {
        const diskRows = Array.from(document.querySelectorAll('#disk-table tbody tr.disk-row'));
        const disks = [];
        const blankDiskRows = [];
        const seenKeys = new Set();
        for (const tr of diskRows) {
            const path = tr.querySelector('.disk-path').value.trim();
            const type = tr.querySelector('.disk-type').value.trim();
            const label = tr.querySelector('.disk-label').value.trim();
            const powerMode = tr.querySelector('.disk-power-mode').value.trim();
            if (!path) {
                if (type || label || powerMode) {
                    setSaveStatus('Please enter a device path for every configured row (or remove incomplete rows).', true, false);
                    return;
                }
                blankDiskRows.push(tr);
                continue;
            }
            const key = diskStorageKey(path, type);
            if (seenKeys.has(key)) {
                setSaveStatus('Duplicate disk entry: ' + key, true, false);
                return;
            }
            seenKeys.add(key);
            disks.push({ path, type, label, power_mode: powerMode });
        }

        const interval = parseInt(document.getElementById('interval').value, 10);
        const retention = parseInt(document.getElementById('retention').value, 10);
        const host = document.getElementById('host').value.trim();
        const loggingPath = document.getElementById('logging-path').value.trim();
        const loggingLevel = document.getElementById('logging-level').value.trim();
        const port = parseInt(document.getElementById('port').value, 10);
        const trustedProxiesRaw = document.getElementById('trusted-proxies').value.trim();
        const trustedProxies = trustedProxiesRaw ? trustedProxiesRaw.split(',').map((s) => s.trim()).filter(Boolean) : [];

        const alerts = {
            temp_warn_c: parseInt(document.getElementById('alert-temp-warn').value, 10),
            temp_crit_c: parseInt(document.getElementById('alert-temp-crit').value, 10),
            nvme_temp_warn_c: parseInt(document.getElementById('alert-nvme-temp-warn').value, 10),
            nvme_temp_crit_c: parseInt(document.getElementById('alert-nvme-temp-crit').value, 10),
            nvme_wear_warn_pct: parseInt(document.getElementById('alert-nvme-wear').value, 10),
            alert_on_attr_increase: document.getElementById('alert-attr-increase').checked,
            alert_on_collect_fail: document.getElementById('alert-collect-fail').checked,
            collect_fail_threshold: parseInt(document.getElementById('alert-fail-threshold').value, 10),
            cooldown_minutes: parseInt(document.getElementById('alert-cooldown').value, 10)
        };

        const metricsTokenEl = document.getElementById('metrics-token');
        const clearMetricsEl = document.getElementById('clear-metrics-token');
        const clearMetricsWrap = document.getElementById('clear-metrics-token-wrap');
        const metrics = {
            enabled: document.getElementById('metrics-enabled').checked,
            public: document.getElementById('metrics-public').checked,
            token: metricsTokenEl ? metricsTokenEl.value.trim() : ''
        };
        const clearMetricsToken = Boolean(clearMetricsEl && clearMetricsEl.checked);
        if (clearMetricsToken && metrics.token) {
            setSaveStatus('Cannot set and clear metrics token at the same time.', true, false);
            return;
        }

        const usernameEl = document.getElementById('new-username');
        const username = usernameEl.value.trim();
        const initialUsername = (usernameEl.getAttribute('data-initial') || '').trim();
        const currentPwd = document.getElementById('current-password').value;
        const newPwd = document.getElementById('new-password').value;
        const smartReportEnabled = document.getElementById('smart-report-enabled').checked;
        const smartReportMode = reportModeSelect.value;
        const smartReportInterval = parseInt(document.getElementById('smart-report-interval').value, 10);
        const smartReportCronExpr = reportCronInput.value.trim();
        const smartReportIncludeHealthy = document.getElementById('smart-report-include-healthy').checked;
        const smartReportSendOnStartup = document.getElementById('smart-report-send-on-startup').checked;
        const channelEntries = collectChannels();

        if (!Number.isFinite(interval) || interval < 60 || interval > 31536000) {
            setSaveStatus('Interval must be between 60 and 31536000 seconds.', true, false);
            return;
        }
        if (!Number.isFinite(retention) || retention < 10 || retention > 100000) {
            setSaveStatus('Max records per disk must be between 10 and 100000.', true, false);
            return;
        }
        if (!Number.isFinite(port) || port < 1 || port > 65535) {
            setSaveStatus('Port must be between 1 and 65535.', true, false);
            return;
        }
        if (!loggingPath) {
            setSaveStatus('Log file path cannot be empty.', true, false);
            return;
        }
        if (!Number.isFinite(alerts.temp_warn_c) || alerts.temp_warn_c < 20 || alerts.temp_warn_c > 120 ||
            !Number.isFinite(alerts.temp_crit_c) || alerts.temp_crit_c < alerts.temp_warn_c || alerts.temp_crit_c > 130) {
            setSaveStatus('HDD temperature thresholds must be within 20-120°C (warn) and warn-130°C (critical).', true, false);
            return;
        }
        if (!Number.isFinite(alerts.nvme_temp_warn_c) || alerts.nvme_temp_warn_c < 20 || alerts.nvme_temp_warn_c > 120 ||
            !Number.isFinite(alerts.nvme_temp_crit_c) || alerts.nvme_temp_crit_c < alerts.nvme_temp_warn_c || alerts.nvme_temp_crit_c > 130) {
            setSaveStatus('NVMe temperature thresholds must be within 20-120°C (warn) and warn-130°C (critical).', true, false);
            return;
        }
        if (!Number.isFinite(alerts.nvme_wear_warn_pct) || alerts.nvme_wear_warn_pct < 1 || alerts.nvme_wear_warn_pct > 100) {
            setSaveStatus('NVMe wear warning threshold must be between 1 and 100%.', true, false);
            return;
        }
        if (!Number.isFinite(alerts.collect_fail_threshold) || alerts.collect_fail_threshold < 1 || alerts.collect_fail_threshold > 100) {
            setSaveStatus('Collect fail threshold must be between 1 and 100.', true, false);
            return;
        }
        if (!Number.isFinite(alerts.cooldown_minutes) || alerts.cooldown_minutes < 1 || alerts.cooldown_minutes > 10080) {
            setSaveStatus('Alert cooldown must be between 1 and 10080 minutes.', true, false);
            return;
        }
        if (smartReportMode === 'interval') {
            if (!Number.isFinite(smartReportInterval) || smartReportInterval < 300 || smartReportInterval > 31536000) {
                setSaveStatus('SMART report interval must be between 300 and 31536000 seconds.', true, false);
                return;
            }
        } else if (smartReportMode === 'cron') {
            if (!smartReportCronExpr) {
                setSaveStatus('SMART report cron expression is required.', true, false);
                return;
            }
        } else {
            setSaveStatus('SMART report mode is invalid.', true, false);
            return;
        }

        const usernameChanged = username !== initialUsername;
        if ((usernameChanged || newPwd) && !currentPwd) {
            setSaveStatus('Enter your current password to update username or password.', true, false);
            return;
        }
        if (currentPwd) {
            if (!username) {
                setSaveStatus('Username cannot be empty.', true, false);
                return;
            }
            if (!usernameChanged && !newPwd) {
                setSaveStatus('Provide a new username or a new password.', true, false);
                return;
            }
            if (newPwd && newPwd.length < 6) {
                setSaveStatus('New password must be at least 6 characters.', true, false);
                return;
            }
        }
        if (!validateChannels(channelEntries, setSaveStatus)) {
            return;
        }

        setSaveStatus('Saving…', false, true);
        saveBtn.disabled = true;
        const startVersion = _editVersion;

        const body = {
            disks,
            interval,
            port,
            host,
            logging_path: loggingPath,
            logging_level: loggingLevel,
            retention_count: retention,
            trusted_proxies: trustedProxies,
            alerts,
            metrics,
            clear_metrics_token: clearMetricsToken,
            notify_channels: channelEntries.map((e) => e.channel),
            smart_report: {
                enabled: smartReportEnabled,
                mode: smartReportMode,
                interval: Number.isFinite(smartReportInterval) ? smartReportInterval : 86400,
                cron_expr: smartReportCronExpr,
                include_healthy: smartReportIncludeHealthy,
                send_on_startup: smartReportSendOnStartup
            }
        };
        if (currentPwd) {
            body.username = username;
            body.current_password = currentPwd;
            body.new_password = newPwd;
        }

        try {
            const payload = await apiFetch('/api/settings', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify(body)
            });
            blankDiskRows.forEach((tr) => tr.remove());
            syncDiskEmptyState();
            syncScanResultButtons();
            if (_editVersion === startVersion) {
                setDirty(false);
            }
            if (payload.data && payload.data.session_invalidated) {
                setDirty(false);
                setSaveStatus('Saved! Redirecting to login…', false, false);
                toast('Credentials updated. Please sign in again.', 'success');
                setTimeout(() => { window.location.href = '/login'; }, 1200);
                return;
            }
            channelEntries.forEach(({ row, channel }) => {
                if (!row || !row.isConnected) return;
                const idInput = row.querySelector('.channel-id');
                if (idInput && channel.id) {
                    idInput.value = channel.id;
                }
                const activeCls = CHANNEL_CONFIG_CLASS[channel.type] || '';
                row.querySelectorAll('.channel-config').forEach((cfgBlock) => {
                    const isActive = activeCls && cfgBlock.classList.contains(activeCls);
                    cfgBlock.querySelectorAll('input[data-secret-configured]').forEach((secretInput) => {
                        if (isActive) {
                            if (secretInput.value.trim()) {
                                secretInput.value = '';
                                resetSecretToggle(secretInput);
                                secretInput.setAttribute('data-secret-configured', 'true');
                                secretInput.placeholder = secretInput.getAttribute('data-configured-placeholder') || 'Leave blank to keep secret';
                                setSecretBadge(secretInput, true);
                            }
                        } else {
                            secretInput.value = '';
                            resetSecretToggle(secretInput);
                            secretInput.setAttribute('data-secret-configured', 'false');
                            secretInput.placeholder = secretInput.getAttribute('data-default-placeholder') || secretInput.placeholder;
                            setSecretBadge(secretInput, false);
                        }
                    });
                });
            });
            if (metricsTokenEl) {
                if (clearMetricsToken) {
                    metricsTokenEl.value = '';
                    resetSecretToggle(metricsTokenEl);
                    metricsTokenEl.setAttribute('data-secret-configured', 'false');
                    metricsTokenEl.placeholder = 'Optional bearer token for Authorization header';
                    if (clearMetricsEl) clearMetricsEl.checked = false;
                    if (clearMetricsWrap) clearMetricsWrap.classList.add('is-hidden');
                } else if (metrics.token) {
                    metricsTokenEl.value = '';
                    resetSecretToggle(metricsTokenEl);
                    metricsTokenEl.setAttribute('data-secret-configured', 'true');
                    metricsTokenEl.placeholder = 'Leave blank to keep existing token';
                    if (clearMetricsEl) clearMetricsEl.checked = false;
                    if (clearMetricsWrap) clearMetricsWrap.classList.remove('is-hidden');
                }
            }
            usernameEl.setAttribute('data-initial', username);
            setSaveStatus('Saved!', false, false);
            toast('Settings saved successfully', 'success');
            saveBtn.disabled = false;
            loadSmartReportStatus();
            _saveStatusTimer = setTimeout(() => {
                if (!_dirty) setSaveStatus('', false, false);
            }, 3500);
        } catch (err) {
            setSaveStatus(err.message || 'Error saving settings', true, false);
            toast(err.message || 'Error saving settings', 'error');
            saveBtn.disabled = false;
        }
    }

    document.addEventListener('wheel', (e) => {
        if (document.activeElement === e.target && e.target.matches && e.target.matches('input[type="number"]')) {
            e.target.blur();
        }
    }, { passive: true });

    if (settingsRoot) {
        settingsRoot.addEventListener('input', () => setDirty(true));
        settingsRoot.addEventListener('change', () => setDirty(true));
        settingsRoot.addEventListener('click', (e) => {
            const toggleBtn = e.target.closest('[data-action="toggle-secret"]');
            if (toggleBtn) {
                const wrap = toggleBtn.closest('.secret-field-wrap');
                const input = wrap && wrap.querySelector('input');
                if (!input) return;
                const isHidden = input.type === 'password';
                input.type = isHidden ? 'text' : 'password';
                toggleBtn.textContent = isHidden ? 'Hide' : 'Show';
                toggleBtn.setAttribute('aria-pressed', isHidden ? 'true' : 'false');
            }
        });
    }

    if (addDiskBtn) {
        addDiskBtn.addEventListener('click', () => addDiskRow());
    }
    if (scanDisksBtn) {
        scanDisksBtn.addEventListener('click', scanDisks);
    }
    if (scanResults) {
        scanResults.addEventListener('click', (e) => {
            if (e.target.closest('[data-action="close-scan"]')) {
                scanResults.classList.add('is-hidden');
                return;
            }
            const addBtn = e.target.closest('[data-action="add-scanned"]');
            if (addBtn) {
                addDiskRow({
                    path: addBtn.getAttribute('data-path') || '',
                    type: addBtn.getAttribute('data-type') || ''
                });
                toast('Device added. Remember to click Save Settings.', 'info', 2500);
            }
        });
    }
    if (diskTbody) {
        diskTbody.addEventListener('click', (e) => {
            const btn = e.target.closest('[data-action="remove-disk"]');
            if (!btn) return;
            const row = btn.closest('tr.disk-row');
            if (row) {
                row.remove();
                syncDiskEmptyState();
                syncScanResultButtons();
                setDirty(true);
            }
        });
    }

    if (addChannelBtn) {
        addChannelBtn.addEventListener('click', addChannelRow);
    }
    if (channelTbody) {
        channelTbody.addEventListener('change', (e) => {
            if (e.target.classList.contains('channel-type')) {
                const row = e.target.closest('tr.channel-row');
                if (row) row.dataset.type = e.target.value;
            }
        });
        channelTbody.addEventListener('click', (e) => {
            const removeBtn = e.target.closest('[data-action="remove-channel"]');
            if (removeBtn) {
                const row = removeBtn.closest('tr.channel-row');
                if (row) {
                    row.remove();
                    syncChannelEmptyState();
                    setDirty(true);
                }
                return;
            }
            const testBtn = e.target.closest('[data-action="test-channel"]');
            if (testBtn) {
                testChannel(testBtn);
            }
        });
    }

    if (reportModeSelect) {
        reportModeSelect.addEventListener('change', updateSmartReportModeUI);
    }
    document.querySelectorAll('.preset-chip[data-cron]').forEach((chip) => {
        chip.addEventListener('click', () => {
            if (!reportCronInput) return;
            reportCronInput.value = chip.getAttribute('data-cron') || '';
            setDirty(true);
        });
    });
    if (reportSendBtn) {
        reportSendBtn.addEventListener('click', sendSmartReportNow);
    }
    if (reportRefreshBtn) {
        reportRefreshBtn.addEventListener('click', loadSmartReportStatus);
    }
    if (viewLogsBtn) {
        viewLogsBtn.addEventListener('click', loadRecentLogs);
    }
    if (closeLogsBtn) {
        closeLogsBtn.addEventListener('click', () => logViewerPanel.classList.add('is-hidden'));
    }
    if (saveBtn) {
        saveBtn.addEventListener('click', saveSettings);
    }

    ensureChannelUIState();
    updateSmartReportModeUI();
    loadSmartReportStatus();
})();
