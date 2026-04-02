/**
 * DiskMon Settings Module
 * Encapsulates all settings management functionality: device table 
 * manipulation and form submission with validation and status feedback.
 */

(function() {
    'use strict';

    // ============================================================
    // Table Management
    // ============================================================

    window.addRow = function() {
        const tbody = document.querySelector('#disk-table tbody');
        const tr = document.createElement('tr');
        tr.innerHTML = '<td><input type="text" class="disk-path" placeholder="/dev/sda"></td>' +
                       '<td><input type="text" class="disk-type" placeholder="sat / nvme / scsi"></td>' +
                       '<td><button class="btn btn-danger btn-sm" onclick="removeRow(this)">Remove</button></td>';
        tbody.appendChild(tr);
    };

    window.removeRow = function(btn) {
        btn.closest('tr').remove();
    };

    // ============================================================
    // Channel Management
    // ============================================================

    function splitCSV(text) {
        return (text || '').split(',').map(s => s.trim()).filter(Boolean);
    }

    function toChannelID(name, type, index) {
        let base = (name || '').toLowerCase().trim().replace(/\s+/g, '-');
        if (!base) {
            base = (type || 'channel').toLowerCase();
        }
        return `${base}-${index + 1}`;
    }

    function ensureChannelUIState() {
        document.querySelectorAll('#channel-table .channel-row').forEach((row) => {
            const typeSelect = row.querySelector('.channel-type');
            if (!typeSelect) {
                return;
            }
            row.dataset.type = typeSelect.value || 'webhook';
        });
    }

    function updateSmartReportModeUI() {
        const mode = (document.getElementById('smart-report-mode') || {}).value || 'interval';
        const intervalGroup = document.getElementById('smart-report-interval-group');
        const cronGroup = document.getElementById('smart-report-cron-group');
        if (intervalGroup) {
            intervalGroup.style.display = mode === 'interval' ? 'block' : 'none';
        }
        if (cronGroup) {
            cronGroup.style.display = mode === 'cron' ? 'block' : 'none';
        }
    }

    window.onSmartReportModeChange = function() {
        updateSmartReportModeUI();
    };

    function formatTimeDisplay(isoTime) {
        if (!isoTime) {
            return '-';
        }
        const t = new Date(isoTime);
        if (Number.isNaN(t.getTime())) {
            return isoTime;
        }
        return t.toLocaleString();
    }

    function setReportStatusView(status) {
        const normalized = (status || '').toLowerCase();
        const statusBadge = document.getElementById('report-last-status');
        const reasonEl = document.getElementById('report-last-reason');
        const attemptEl = document.getElementById('report-last-attempt');
        const sentEl = document.getElementById('report-last-sent');
        const errorEl = document.getElementById('report-last-error');
        const errorRow = document.getElementById('report-last-error-row');
        if (!statusBadge || !reasonEl || !attemptEl || !sentEl || !errorEl || !errorRow) {
            return;
        }
        const known = ['idle', 'sent', 'failed', 'skipped'];
        const safeStatus = known.includes(normalized) ? normalized : 'idle';
        statusBadge.textContent = safeStatus;
        statusBadge.className = `report-status-badge report-status-${safeStatus}`;
    }

    function applyReportStatus(data) {
        const status = data || {};
        setReportStatusView(status.last_status || 'idle');
        const reasonEl = document.getElementById('report-last-reason');
        const attemptEl = document.getElementById('report-last-attempt');
        const sentEl = document.getElementById('report-last-sent');
        const errorEl = document.getElementById('report-last-error');
        const errorRow = document.getElementById('report-last-error-row');
        if (reasonEl) {
            reasonEl.textContent = status.last_reason || '-';
        }
        if (attemptEl) {
            attemptEl.textContent = formatTimeDisplay(status.last_attempt_at);
        }
        if (sentEl) {
            sentEl.textContent = formatTimeDisplay(status.last_sent_at);
        }
        if (errorEl) {
            errorEl.textContent = status.last_error || '-';
        }
        if (errorRow) {
            errorRow.style.display = status.last_error ? 'flex' : 'none';
        }
    }

    function loadSmartReportStatus() {
        fetch('/api/report/status')
            .then(r => r.json().then(data => {
                if (!r.ok) {
                    throw new Error((data.error && data.error.message) || 'Failed to load report status');
                }
                return data;
            }))
            .then((payload) => {
                const status = payload && payload.data && payload.data.status;
                applyReportStatus(status || {});
            })
            .catch(() => {
                applyReportStatus({
                    last_status: 'failed',
                    last_reason: '-',
                    last_error: 'Failed to load status'
                });
            });
    }

    function collectChannel(row, idx) {
        const type = row.querySelector('.channel-type').value;
        const name = row.querySelector('.channel-name').value.trim();
        const enabled = row.querySelector('.channel-enabled').checked;
        const idInput = row.querySelector('.channel-id');
        const id = (idInput && idInput.value.trim()) || toChannelID(name, type, idx);
        return {
            id,
            name: name || id,
            type,
            enabled,
            config: {
                webhook: {
                    url: row.querySelector('.channel-webhook-url').value.trim()
                },
                wecom_app: {
                    corp_id: row.querySelector('.channel-wecom-corp-id').value.trim(),
                    agent_id: parseInt(row.querySelector('.channel-wecom-agent-id').value) || 0,
                    secret: row.querySelector('.channel-wecom-secret').value.trim(),
                    to_user: row.querySelector('.channel-wecom-to-user').value.trim(),
                    to_party: row.querySelector('.channel-wecom-to-party').value.trim(),
                    to_tag: row.querySelector('.channel-wecom-to-tag').value.trim(),
                    msg_type: row.querySelector('.channel-wecom-msg-type').value,
                    safe: 0
                }
            }
        };
    }

    function collectChannels() {
        const rows = document.querySelectorAll('#channel-table tbody tr.channel-row');
        const channels = [];
        rows.forEach((row, idx) => channels.push(collectChannel(row, idx)));
        return channels;
    }

    function validateChannels(channels, setStatus) {
        for (let i = 0; i < channels.length; i++) {
            const ch = channels[i];
            if (ch.type === 'webhook' && ch.enabled && !ch.config.webhook.url) {
                setStatus(`Channel ${ch.name} requires webhook URL.`, true, false);
                return false;
            }
            if (ch.type === 'wecom_app' && ch.enabled) {
                if (!ch.config.wecom_app.corp_id || !ch.config.wecom_app.secret || !ch.config.wecom_app.agent_id) {
                    setStatus(`Channel ${ch.name} requires CorpID, Secret and AgentID.`, true, false);
                    return false;
                }
            }
        }
        return true;
    }

    window.onChannelTypeChange = function(el) {
        const row = el.closest('tr.channel-row');
        if (row) {
            row.dataset.type = el.value;
        }
    };

    window.removeChannelRow = function(btn) {
        btn.closest('tr').remove();
    };

    window.addChannelRow = function() {
        const tbody = document.querySelector('#channel-table tbody');
        const tr = document.createElement('tr');
        tr.className = 'channel-row';
        tr.dataset.type = 'webhook';
        tr.innerHTML = '<td><input type="hidden" class="channel-id" value=""><input type="text" class="channel-name" placeholder="Ops Channel"></td>' +
            '<td><select class="channel-type" onchange="onChannelTypeChange(this)"><option value="webhook" selected>Webhook</option><option value="wecom_app">WeCom App</option></select></td>' +
            '<td><input type="checkbox" class="channel-enabled" checked></td>' +
            '<td>' +
            '<div class="channel-config webhook-config"><input type="text" class="channel-webhook-url" placeholder="https://example.com/disk-alert"></div>' +
            '<div class="channel-config wecom-config">' +
            '<input type="text" class="channel-wecom-corp-id" placeholder="CorpID">' +
            '<input type="number" class="channel-wecom-agent-id" placeholder="AgentID" min="1" step="1">' +
            '<input type="text" class="channel-wecom-secret" placeholder="Secret">' +
            '<input type="text" class="channel-wecom-to-user" placeholder="ToUser, e.g. @all">' +
            '<input type="text" class="channel-wecom-to-party" placeholder="ToParty (optional)">' +
            '<input type="text" class="channel-wecom-to-tag" placeholder="ToTag (optional)">' +
            '<select class="channel-wecom-msg-type"><option value="text" selected>text</option><option value="markdown">markdown</option></select>' +
            '</div>' +
            '</td>' +
            '<td><button class="btn btn-secondary btn-sm" type="button" onclick="testChannel(this)">Test</button> <button class="btn btn-danger btn-sm" type="button" onclick="removeChannelRow(this)">Remove</button></td>';
        tbody.appendChild(tr);
    };

    window.testChannel = function(btn) {
        const status = document.getElementById('channel-test-status');
        const row = btn.closest('tr.channel-row');
        if (!row) {
            return;
        }
        const idx = Array.from(document.querySelectorAll('#channel-table tbody tr.channel-row')).indexOf(row);
        const channel = collectChannel(row, idx);
        status.style.color = '#20673b';
        status.textContent = 'Testing channel...';
        fetch('/api/notify/test', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ channel })
        })
            .then(r => r.json().then(data => {
                if (!r.ok) {
                    throw new Error((data.error && data.error.message) || 'Channel test failed');
                }
                return data;
            }))
            .then(() => {
                status.style.color = '#20673b';
                status.textContent = `Channel ${channel.name} test sent.`;
                setTimeout(() => { status.textContent = ''; }, 4000);
            })
            .catch((e) => {
                status.style.color = '#c43d3d';
                status.textContent = e.message || 'Channel test failed';
            });
    };

    // ============================================================
    // Form Submission
    // ============================================================

    function preventNumberWheelChange() {
        document.querySelectorAll('input[type="number"]').forEach((input) => {
            input.addEventListener('wheel', (e) => {
                e.preventDefault();
            }, { passive: false });
        });
    }

    window.saveSettings = function() {
        const saveBtn = document.getElementById('save-btn');
        const status = document.getElementById('save-status');

        // Collect form data
        const rows = document.querySelectorAll('#disk-table tbody tr');
        const disks = [];
        rows.forEach(tr => {
            const path = tr.querySelector('.disk-path').value.trim();
            const type = tr.querySelector('.disk-type').value.trim();
            if (path) {
                disks.push({ path, type });
            }
        });

        const interval = parseInt(document.getElementById('interval').value);
        const retention = parseInt(document.getElementById('retention').value);
        const host = document.getElementById('host').value.trim();
        const loggingPath = document.getElementById('logging-path').value.trim();
        const port = parseInt(document.getElementById('port').value);
        const username = document.getElementById('new-username').value.trim();
        const currentPwd = document.getElementById('current-password').value;
        const newPwd = document.getElementById('new-password').value;
        const smartReportEnabled = document.getElementById('smart-report-enabled').checked;
        const smartReportMode = document.getElementById('smart-report-mode').value;
        const smartReportInterval = parseInt(document.getElementById('smart-report-interval').value);
        const smartReportCronExpr = document.getElementById('smart-report-cron-expr').value.trim();
        const smartReportIncludeHealthy = document.getElementById('smart-report-include-healthy').checked;
        const smartReportSendOnStartup = document.getElementById('smart-report-send-on-startup').checked;
        const channels = collectChannels();

        // Helper to set status message
        function setStatus(message, isError, loading) {
            status.className = loading ? 'save-status-loading' : '';
            status.style.color = isError ? '#c43d3d' : '#20673b';
            status.textContent = message;
        }

        // Client-side validation
        if (!interval || interval < 60) {
            setStatus('Interval must be at least 60 seconds.', true, false);
            return;
        }
        if (!retention || retention < 10) {
            setStatus('Max records must be at least 10.', true, false);
            return;
        }
        if (!port || port < 1 || port > 65535) {
            setStatus('Port must be between 1 and 65535.', true, false);
            return;
        }
        if (!loggingPath) {
            setStatus('Log file path cannot be empty.', true, false);
            return;
        }
        if (smartReportMode === 'interval') {
            if (!smartReportInterval || smartReportInterval < 300) {
                setStatus('SMART report interval must be at least 300 seconds.', true, false);
                return;
            }
        } else if (smartReportMode === 'cron') {
            if (!smartReportCronExpr) {
                setStatus('SMART report cron expression is required.', true, false);
                return;
            }
        } else {
            setStatus('SMART report mode is invalid.', true, false);
            return;
        }
        if (currentPwd) {
            if (newPwd == '') {
                setStatus('New password is required.', true, false);
                return;
            }

            if (newPwd.length < 6) {
                setStatus('New password must be at least 6 characters.', true, false);
                return;
            }
        }
        if (!validateChannels(channels, setStatus)) {
            return;
        }
        // Show loading state
        setStatus('Saving…', false, true);
        saveBtn.disabled = true;

        // Build request payload
        const body = {
            disks,
            interval,
            port,
            host,
            logging_path: loggingPath,
            retention_count: retention,
            notify_channels: channels,
            smart_report: {
                enabled: smartReportEnabled,
                mode: smartReportMode,
                interval: smartReportInterval,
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

        // Send request
        fetch('/api/settings', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(body)
        })
            .then(r => r.json().then(data => {
                if (!r.ok) {
                    throw new Error((data.error && data.error.message) || 'Error saving settings');
                }
                return data;
            }))
            .then(data => {
                status.className = '';
                if (data.data && data.data.session_invalidated) {
                    status.style.color = '#20673b';
                    status.textContent = 'Saved! Redirecting to login…';
                    setTimeout(() => { window.location.href = '/login'; }, 1500);
                } else {
                    status.style.color = '#20673b';
                    status.textContent = 'Saved!';
                    saveBtn.disabled = false;
                    setTimeout(() => { status.textContent = ''; }, 3000);
                }
            })
            .catch(e => {
                status.className = '';
                status.style.color = '#c43d3d';
                status.textContent = e.message || 'Error saving!';
                saveBtn.disabled = false;
            });
    };

    window.sendSmartReportNow = function() {
        const status = document.getElementById('smart-report-status');
        const btn = document.getElementById('smart-report-send-btn');
        if (!status || !btn) {
            return;
        }
        btn.disabled = true;
        status.style.color = '#20673b';
        status.textContent = 'Queuing report...';
        fetch('/api/report/send-now', {
            method: 'POST'
        })
            .then(r => r.json().then(data => {
                if (!r.ok) {
                    throw new Error((data.error && data.error.message) || 'Failed to queue smart report');
                }
                return data;
            }))
            .then(() => {
                status.style.color = '#20673b';
                status.textContent = 'SMART report queued.';
                setTimeout(() => { loadSmartReportStatus(); }, 1200);
                setTimeout(() => { status.textContent = ''; }, 4000);
            })
            .catch((e) => {
                status.style.color = '#c43d3d';
                status.textContent = e.message || 'Failed to queue smart report';
            })
            .finally(() => {
                btn.disabled = false;
            });
    };

    ensureChannelUIState();
    preventNumberWheelChange();
    updateSmartReportModeUI();
    loadSmartReportStatus();

})();
