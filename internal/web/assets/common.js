(function() {
    'use strict';

    const THEME_STORAGE_KEY = 'diskmon-theme';
    let _redirectingToLogin = false;

    function resolveInitialTheme() {
        try {
            const saved = localStorage.getItem(THEME_STORAGE_KEY);
            if (saved === 'dark' || saved === 'light') {
                return saved;
            }
        } catch (_) {
        }
        if (window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches) {
            return 'dark';
        }
        return 'light';
    }

    function applyTheme(theme) {
        const normalized = theme === 'dark' ? 'dark' : 'light';
        document.documentElement.setAttribute('data-theme', normalized);
        document.querySelectorAll('[data-theme-toggle]').forEach((btn) => {
            const label = btn.querySelector('[data-theme-label]');
            const nextLabel = normalized === 'dark' ? 'Light' : 'Dark';
            if (label) {
                label.textContent = nextLabel;
            } else {
                btn.textContent = nextLabel;
            }
            btn.setAttribute('aria-pressed', normalized === 'dark' ? 'true' : 'false');
            btn.setAttribute('title', normalized === 'dark' ? 'Switch to light theme' : 'Switch to dark theme');
        });
    }

    function initTheme() {
        applyTheme(resolveInitialTheme());
        document.addEventListener('click', (e) => {
            const btn = e.target.closest('[data-theme-toggle]');
            if (!btn) return;
            const current = document.documentElement.getAttribute('data-theme') === 'dark' ? 'dark' : 'light';
            const next = current === 'dark' ? 'light' : 'dark';
            try {
                localStorage.setItem(THEME_STORAGE_KEY, next);
            } catch (_) {
            }
            applyTheme(next);
        });
    }

    async function apiFetch(url, options) {
        const opts = Object.assign({ credentials: 'same-origin' }, options || {});
        const res = await fetch(url, opts);
        let payload = null;
        try {
            payload = await res.json();
        } catch (_) {
            payload = null;
        }
        if (res.status === 401) {
            const errCode = payload && payload.error && payload.error.code;
            const errMsg = (payload && payload.error && payload.error.message) || 'Authentication required';
            if (!errCode || errCode === 'UNAUTHENTICATED') {
                if (!_redirectingToLogin) {
                    _redirectingToLogin = true;
                    toast('Session expired. Redirecting to login...', 'error');
                    setTimeout(() => { window.location.href = '/login'; }, 900);
                }
                throw new Error('Authentication required');
            }
            throw new Error(errMsg);
        }
        if (!payload) {
            if (!res.ok) {
                throw new Error('Request failed (HTTP ' + res.status + ')');
            }
            throw new Error('Invalid server response');
        }
        if (!res.ok) {
            const msg = (payload && payload.error && payload.error.message) || ('Request failed (HTTP ' + res.status + ')');
            throw new Error(msg);
        }
        return payload;
    }

    function ensureToastContainer() {
        let el = document.getElementById('toast-container');
        if (!el) {
            el = document.createElement('div');
            el.id = 'toast-container';
            el.className = 'toast-container';
            el.setAttribute('aria-live', 'polite');
            el.setAttribute('aria-atomic', 'false');
            document.body.appendChild(el);
        }
        return el;
    }

    function toast(message, type, durationMs) {
        if (!message) return;
        const container = ensureToastContainer();
        const item = document.createElement('div');
        const kind = type === 'error' || type === 'success' || type === 'info' ? type : 'info';
        item.className = 'toast toast-' + kind;
        item.setAttribute('role', kind === 'error' ? 'alert' : 'status');
        item.textContent = message;
        container.appendChild(item);

        const ttl = typeof durationMs === 'number' ? durationMs : 3600;
        setTimeout(() => {
            item.classList.add('is-leaving');
            setTimeout(() => item.remove(), 220);
        }, ttl);
    }

    function pad2(n) {
        return n < 10 ? '0' + n : String(n);
    }

    function fmtDate(iso) {
        if (!iso) return '-';
        const d = new Date(iso);
        if (Number.isNaN(d.getTime())) return String(iso);
        return d.getFullYear() + '-' + pad2(d.getMonth() + 1) + '-' + pad2(d.getDate()) +
            ' ' + pad2(d.getHours()) + ':' + pad2(d.getMinutes()) + ':' + pad2(d.getSeconds());
    }

    function fmtRelative(iso) {
        if (!iso) return 'Never';
        const d = new Date(iso);
        if (Number.isNaN(d.getTime())) return String(iso);
        const diffSec = Math.round((Date.now() - d.getTime()) / 1000);
        if (diffSec < 0) return 'in ' + Math.abs(diffSec) + 's';
        if (diffSec < 10) return 'just now';
        if (diffSec < 60) return diffSec + 's ago';
        const diffMin = Math.floor(diffSec / 60);
        if (diffMin < 60) return diffMin + 'm ago';
        const diffHr = Math.floor(diffMin / 60);
        if (diffHr < 24) return diffHr + 'h ago';
        const diffDay = Math.floor(diffHr / 24);
        return diffDay + 'd ago';
    }

    function fmtNum(v) {
        if (typeof v !== 'number' || Number.isNaN(v)) return String(v);
        if (Number.isInteger(v)) return v.toLocaleString();
        return v.toFixed(2);
    }

    function fmtCompactNum(v) {
        if (typeof v !== 'number' || Number.isNaN(v)) return String(v);
        const abs = Math.abs(v);
        if (abs >= 1e9) return (v / 1e9).toFixed(1).replace(/\.0$/, '') + 'G';
        if (abs >= 1e6) return (v / 1e6).toFixed(1).replace(/\.0$/, '') + 'M';
        if (abs >= 1e4) return (v / 1e3).toFixed(1).replace(/\.0$/, '') + 'K';
        if (Number.isInteger(v)) return String(v);
        return v.toFixed(1);
    }

    function escHtml(s) {
        return String(s)
            .replace(/&/g, '&amp;')
            .replace(/</g, '&lt;')
            .replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;')
            .replace(/'/g, '&#39;');
    }

    function escAttr(s) {
        return escHtml(s);
    }

    async function copyText(text) {
        if (navigator.clipboard && navigator.clipboard.writeText) {
            try {
                await navigator.clipboard.writeText(text);
                return;
            } catch (_) {
            }
        }
        const prevFocus = document.activeElement;
        const area = document.createElement('textarea');
        area.value = text;
        area.setAttribute('readonly', '');
        area.className = 'copy-fallback-textarea';
        document.body.appendChild(area);
        area.select();
        const ok = document.execCommand('copy');
        area.remove();
        if (prevFocus && prevFocus.isConnected && typeof prevFocus.focus === 'function') {
            prevFocus.focus({ preventScroll: true });
        }
        if (!ok) {
            throw new Error('Copy failed');
        }
    }

    function downloadText(filename, content, mimeType) {
        const blob = new Blob([content], { type: mimeType || 'application/json;charset=utf-8' });
        const url = URL.createObjectURL(blob);
        const a = document.createElement('a');
        a.href = url;
        a.download = filename;
        document.body.appendChild(a);
        a.click();
        a.remove();
        setTimeout(() => URL.revokeObjectURL(url), 1000);
    }

    window.DiskMon = {
        apiFetch,
        toast,
        fmtDate,
        fmtRelative,
        fmtNum,
        fmtCompactNum,
        pad2,
        escHtml,
        escAttr,
        copyText,
        downloadText
    };

    initTheme();
})();
