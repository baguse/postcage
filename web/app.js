let currentMailbox = null;
let currentEmail = null;
let currentRawEmail = null;
let previewMode = 'html';
let viewportMode = 'desktop';
let activeView = 'inbox';
let logsExpanded = false;
let API_KEY = localStorage.getItem('api_key') || '';
let ws = null;
let searchTimeout = null;
let unreadCount = 0;
let notificationsEnabled = localStorage.getItem('notifications_enabled') === 'true';

// --- Utilities ---

function escapeHtml(str) {
    if (str === null || str === undefined) return '';
    return String(str)
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;');
}

function formatSize(bytes) {
    if (bytes < 1024) return bytes + ' B';
    if (bytes < 1048576) return (bytes / 1024).toFixed(1) + ' KB';
    return (bytes / 1048576).toFixed(1) + ' MB';
}

function formatRelativeTime(dateStr) {
    const diff = Math.floor((Date.now() - new Date(dateStr).getTime()) / 1000);
    if (diff < 60) return 'just now';
    if (diff < 3600) return `${Math.floor(diff / 60)}m ago`;
    if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`;
    return new Date(dateStr).toLocaleDateString();
}

function showToast(message, type = 'success') {
    const container = document.getElementById('toast-container');
    const toast = document.createElement('div');
    toast.className = `toast ${type}`;
    toast.textContent = message;
    container.appendChild(toast);
    setTimeout(() => toast.remove(), 3200);
}

function openDialog(id) {
    const dialog = document.getElementById(id);
    if (dialog && !dialog.open) dialog.showModal();
}

function closeDialog(id) {
    const dialog = document.getElementById(id);
    if (dialog && dialog.open) dialog.close();
}

function confirmDialog(title, message) {
    return new Promise((resolve) => {
        const dialog = document.getElementById('confirm-modal');
        document.getElementById('confirm-title').textContent = title;
        document.getElementById('confirm-message').textContent = message;

        const okBtn = document.getElementById('confirm-ok');
        const cancelBtn = document.getElementById('confirm-cancel');

        const cleanup = (result) => {
            okBtn.removeEventListener('click', onOk);
            cancelBtn.removeEventListener('click', onCancel);
            dialog.removeEventListener('cancel', onCancel);
            if (dialog.open) dialog.close();
            resolve(result);
        };

        const onOk = () => cleanup(true);
        const onCancel = () => cleanup(false);

        okBtn.addEventListener('click', onOk);
        cancelBtn.addEventListener('click', onCancel);
        dialog.addEventListener('cancel', onCancel);
        dialog.showModal();
    });
}

// Light-dismiss for all native <dialog> backdrops
document.querySelectorAll('dialog.modal').forEach((dialog) => {
    dialog.addEventListener('click', (e) => {
        if (e.target === dialog) dialog.close();
    });
});

// --- Theme ---

function initTheme() {
    const saved = localStorage.getItem('theme') || 'dark';
    applyTheme(saved);
}

function applyTheme(theme) {
    document.documentElement.setAttribute('data-theme', theme);
    localStorage.setItem('theme', theme);
    const btn = document.getElementById('theme-toggle');
    if (btn) btn.textContent = theme === 'dark' ? '☀️' : '🌙';
}

function toggleTheme() {
    const current = document.documentElement.getAttribute('data-theme') || 'dark';
    applyTheme(current === 'dark' ? 'light' : 'dark');
}

// --- API Helper ---

async function api(path, options = {}) {
    const resp = await fetch('/api' + path, {
        ...options,
        headers: {
            'X-API-Key': API_KEY,
            'Content-Type': 'application/json',
            ...options.headers
        }
    });
    if (!resp.ok) {
        let errMsg = `API error: ${resp.status}`;
        try {
            const body = await resp.json();
            if (body.error) errMsg = body.error;
        } catch (_) {}
        if (resp.status === 401 && API_KEY) {
            logout();
            showToast('Session expired — please sign in again', 'error');
        }
        throw new Error(errMsg);
    }
    return resp.json();
}

// --- Auth ---

function showLogin() {
    document.getElementById('tab-login').classList.add('active');
    document.getElementById('tab-register').classList.remove('active');
    document.getElementById('login-form').classList.remove('hidden');
    document.getElementById('register-form').classList.add('hidden');
    document.getElementById('auth-error').classList.add('hidden');
}

function showRegister() {
    document.getElementById('tab-register').classList.add('active');
    document.getElementById('tab-login').classList.remove('active');
    document.getElementById('register-form').classList.remove('hidden');
    document.getElementById('login-form').classList.add('hidden');
    document.getElementById('auth-error').classList.add('hidden');
}

function showAuthError(msg) {
    const el = document.getElementById('auth-error');
    el.textContent = msg;
    el.classList.remove('hidden');
}

async function login() {
    const username = document.getElementById('login-username').value.trim();
    const password = document.getElementById('login-password').value;
    if (!username || !password) {
        showAuthError('Please fill in all fields');
        return;
    }
    try {
        const resp = await fetch('/api/login', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ username, password })
        });
        const data = await resp.json();
        if (!resp.ok) {
            showAuthError(data.error || 'Login failed');
            return;
        }
        API_KEY = data.api_key;
        localStorage.setItem('api_key', API_KEY);
        localStorage.setItem('username', data.username);
        showApp();
    } catch (_) {
        showAuthError('Connection error');
    }
}

async function register() {
    const username = document.getElementById('reg-username').value.trim();
    const password = document.getElementById('reg-password').value;
    const password2 = document.getElementById('reg-password2').value;
    if (!username || !password) {
        showAuthError('Please fill in all fields');
        return;
    }
    if (password !== password2) {
        showAuthError('Passwords do not match');
        return;
    }
    try {
        const resp = await fetch('/api/register', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ username, password })
        });
        const data = await resp.json();
        if (!resp.ok) {
            showAuthError(data.error || 'Registration failed');
            return;
        }
        API_KEY = data.api_key;
        localStorage.setItem('api_key', API_KEY);
        localStorage.setItem('username', data.username);
        showApp();
    } catch (_) {
        showAuthError('Connection error');
    }
}

function logout() {
    localStorage.removeItem('api_key');
    localStorage.removeItem('username');
    API_KEY = '';
    currentMailbox = null;
    currentEmail = null;
    if (ws) {
        ws.close();
        ws = null;
    }
    document.getElementById('app-screen').classList.add('hidden');
    document.getElementById('auth-screen').classList.remove('hidden');
    showLogin();
}

function showApp() {
    document.getElementById('auth-screen').classList.add('hidden');
    document.getElementById('app-screen').classList.remove('hidden');
    const username = localStorage.getItem('username') || 'user';
    document.getElementById('current-username').textContent = username;
    document.getElementById('sandbox-addr').textContent = `${username}@localhost`;
    loadMailboxes();
    loadTTL();
    connectLogs();
}

function copySMTPAddress() {
    const addr = document.getElementById('sandbox-addr').textContent;
    navigator.clipboard?.writeText(addr).then(() => {
        showToast(`Copied ${addr}`);
    }).catch(() => {
        showToast(addr);
    });
}

function copyAPIKey() {
    if (!API_KEY) {
        showToast('No API key found', 'error');
        return;
    }
    navigator.clipboard?.writeText(API_KEY).then(() => {
        showToast('API key copied to clipboard');
    }).catch(() => {
        showToast(`API Key: ${API_KEY}`);
    });
}

async function sendTestEmail() {
    try {
        await api('/test-email', {
            method: 'POST',
            body: JSON.stringify({ mailbox_id: currentMailbox?.id || '' })
        });
        await loadMailboxes();
        if (currentMailbox) await loadEmails();
    } catch (e) {
        showToast(e.message, 'error');
    }
}

// --- Navigation ---

function switchView(view) {
    activeView = view;
    document.getElementById('nav-inbox').classList.toggle('active', view === 'inbox');
    document.getElementById('nav-webhooks').classList.toggle('active', view === 'webhooks');
    document.getElementById('inbox-view').classList.toggle('hidden', view !== 'inbox');
    document.getElementById('webhooks-view').classList.toggle('hidden', view !== 'webhooks');
    if (view === 'webhooks') {
        loadWebhooks();
    }
}

// --- TTL ---

async function loadTTL() {
    try {
        const me = await api('/me');
        if (me.ttl !== undefined) {
            document.getElementById('ttl-select').value = me.ttl;
        }
    } catch (_) {}
}

async function updateTTL() {
    try {
        const hours = parseInt(document.getElementById('ttl-select').value, 10);
        await api('/ttl', {
            method: 'PUT',
            body: JSON.stringify({ ttl_hours: hours })
        });
        showToast('Auto-delete setting updated');
    } catch (e) {
        showToast(e.message, 'error');
    }
}

// --- WebSocket Live Logs & Auto-Refresh ---

function connectLogs() {
    if (!API_KEY) return;
    if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) {
        return;
    }
    const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
    ws = new WebSocket(`${protocol}//${location.host}/api/ws?api_key=${encodeURIComponent(API_KEY)}`);

    ws.onopen = () => {
        document.getElementById('log-dot').className = 'status-dot connected';
        document.getElementById('log-status').textContent = 'connected';
    };

    ws.onmessage = (event) => {
        const entry = JSON.parse(event.data);
        addLogEntry(entry);
        if (entry.type === 'email' && API_KEY) {
            notifyNewEmail(entry);
            loadMailboxes().catch(console.error);
            if (currentMailbox && !document.getElementById('search-input').value.trim()) {
                loadEmails().catch(console.error);
            }
        }
    };

    ws.onclose = () => {
        document.getElementById('log-dot').className = 'status-dot disconnected';
        document.getElementById('log-status').textContent = 'disconnected';
        if (API_KEY) {
            setTimeout(connectLogs, 3000);
        }
    };

    ws.onerror = () => {
        ws?.close();
    };
}

function toggleLogsDrawer() {
    logsExpanded = !logsExpanded;
    document.getElementById('logs-list').classList.toggle('hidden', !logsExpanded);
    document.getElementById('logs-chevron').textContent = logsExpanded ? '▼' : '▲';
}

function clearLogs() {
    document.getElementById('logs-list').innerHTML = '';
}

function addLogEntry(entry) {
    const list = document.getElementById('logs-list');
    const div = document.createElement('div');
    div.className = 'log-row';
    const time = new Date(entry.timestamp).toLocaleTimeString();
    div.innerHTML = `
        <span class="log-time">${escapeHtml(time)}</span>
        <span class="log-type">[${escapeHtml((entry.type || 'info').toUpperCase())}]</span>
        <span>${escapeHtml(entry.message)}</span>
        ${entry.details ? `<div class="log-details">${escapeHtml(entry.details)}</div>` : ''}
    `;
    list.insertBefore(div, list.firstChild);
    while (list.children.length > 100) {
        list.removeChild(list.lastChild);
    }
}

// --- Mailboxes ---

async function loadMailboxes() {
    const mailboxes = await api('/mailboxes');
    const list = document.getElementById('mailboxes-list');
    if (!mailboxes || mailboxes.length === 0) {
        list.innerHTML = '<div style="padding:12px; color:var(--text-muted); font-size:12px;">No mailboxes yet</div>';
        return;
    }

    list.innerHTML = mailboxes.map(m => `
        <div class="mailbox-item ${currentMailbox?.id === m.id ? 'active' : ''}"
             onclick="selectMailbox('${escapeHtml(m.id)}', '${escapeHtml(m.name)}')">
            <span class="mailbox-name">📁 ${escapeHtml(m.name)}</span>
            <button type="button" class="mailbox-del"
                    onclick="event.stopPropagation(); deleteMailbox('${escapeHtml(m.id)}', '${escapeHtml(m.name)}')"
                    title="Delete mailbox">&times;</button>
        </div>
    `).join('');

    if (!currentMailbox && mailboxes.length > 0) {
        selectMailbox(mailboxes[0].id, mailboxes[0].name);
    }
}

async function selectMailbox(id, name) {
    currentMailbox = { id, name };
    switchView('inbox');
    await loadMailboxes();
    await loadEmails();
}

function openCreateMailboxDialog() {
    document.getElementById('new-mailbox-name').value = '';
    openDialog('mailbox-modal');
    document.getElementById('new-mailbox-name').focus();
}

async function submitCreateMailbox() {
    const name = document.getElementById('new-mailbox-name').value.trim();
    if (!name) return;
    try {
        await api('/mailboxes', {
            method: 'POST',
            body: JSON.stringify({ name })
        });
        closeDialog('mailbox-modal');
        showToast(`Mailbox "${name}" created`);
        await loadMailboxes();
    } catch (e) {
        showToast(e.message, 'error');
    }
}

async function deleteMailbox(id, name) {
    const ok = await confirmDialog('Delete Mailbox', `Delete mailbox "${name}" and ALL its emails?`);
    if (!ok) return;
    try {
        await api(`/mailboxes/${id}`, { method: 'DELETE' });
        if (currentMailbox?.id === id) {
            currentMailbox = null;
            closeEmailInspector();
            document.getElementById('emails-list').innerHTML = `
                <div class="empty-state"><div><h3>No mailbox selected</h3><p>Choose a mailbox on the left.</p></div></div>
            `;
            document.getElementById('email-toolbar').classList.add('hidden');
        }
        showToast(`Mailbox "${name}" deleted`);
        await loadMailboxes();
    } catch (e) {
        showToast(e.message, 'error');
    }
}

// --- Emails ---

const EMAIL_PAGE_SIZE = 50;
let loadedEmails = [];
let emailOffset = 0;
let hasMoreEmails = false;

async function loadEmails(append = false) {
    if (!currentMailbox) return;
    if (!append) {
        emailOffset = 0;
        loadedEmails = [];
    }
    const batch = await api(`/mailboxes/${currentMailbox.id}/emails?limit=${EMAIL_PAGE_SIZE}&offset=${emailOffset}`);
    hasMoreEmails = batch.length === EMAIL_PAGE_SIZE;
    emailOffset += batch.length;
    loadedEmails = append ? [...loadedEmails, ...batch] : batch;

    const toolbar = document.getElementById('email-toolbar');
    toolbar.classList.toggle('hidden', loadedEmails.length === 0);
    document.getElementById('select-all').checked = false;
    updateDeleteBtn();
    renderEmailList(loadedEmails, 'No emails in this mailbox', hasMoreEmails);
}

function isEmailRead(e) {
    return Array.isArray(e?.flags) && e.flags.includes('\\Seen');
}

function renderEmailList(emails, emptyText, showLoadMore = false) {
    const list = document.getElementById('emails-list');
    if (!emails || emails.length === 0) {
        list.innerHTML = `<div class="empty-state"><div><h3>${escapeHtml(emptyText)}</h3></div></div>`;
        return;
    }
    const rowsHtml = emails.map(e => {
        const unread = !isEmailRead(e);
        return `
        <div class="email-row ${unread ? 'unread' : ''} ${currentEmail?.id === e.id ? 'active' : ''}" data-id="${escapeHtml(e.id)}" onclick="viewEmail('${escapeHtml(e.id)}')">
            <input type="checkbox" class="email-checkbox" value="${escapeHtml(e.id)}"
                   onchange="updateDeleteBtn()" onclick="event.stopPropagation()">
            <div class="email-row-body">
                <div class="email-row-top">
                    <span class="email-from">${unread ? '<span class="unread-dot"></span>' : ''}${escapeHtml(e.from)}</span>
                    <span class="email-time" title="${escapeHtml(new Date(e.received_at).toLocaleString())}">${escapeHtml(formatRelativeTime(e.received_at))}</span>
                </div>
                <div class="email-subject">${escapeHtml(e.subject || '(no subject)')}</div>
            </div>
        </div>
    `;
    }).join('');
    const loadMoreHtml = showLoadMore
        ? `<div style="padding:12px; text-align:center;"><button type="button" class="btn btn-sm btn-ghost" onclick="loadEmails(true)">Load More</button></div>`
        : '';
    list.innerHTML = rowsHtml + loadMoreHtml;
}

async function viewEmail(id) {
    try {
        currentEmail = await api(`/emails/${id}`);
        currentRawEmail = null;

        document.querySelectorAll('.email-row').forEach(el => {
            el.classList.toggle('active', el.dataset.id === id);
        });
        document.getElementById('inbox-view').classList.add('has-email');
        document.getElementById('inspector-empty').classList.add('hidden');
        document.getElementById('email-view').classList.remove('hidden');

        document.getElementById('email-subject').textContent = currentEmail.subject || '(no subject)';
        document.getElementById('email-from').textContent = currentEmail.from || '';
        document.getElementById('email-to').textContent = currentEmail.to?.map(a => a.Address || a).join(', ') || 'N/A';
        document.getElementById('email-date').textContent = new Date(currentEmail.received_at).toLocaleString();

        const hasCC = currentEmail.cc && currentEmail.cc.length > 0;
        document.querySelectorAll('.cc-row').forEach(el => el.classList.toggle('hidden', !hasCC));
        if (hasCC) {
            document.getElementById('email-cc').textContent = currentEmail.cc.map(a => a.Address || a).join(', ');
        }

        const attContainer = document.getElementById('email-attachments');
        if (currentEmail.attachments && currentEmail.attachments.length > 0) {
            attContainer.classList.remove('hidden');
            attContainer.innerHTML = currentEmail.attachments.map(a => `
                <button type="button" class="att-chip" onclick="downloadAttachment('${escapeHtml(a.id)}', '${escapeHtml(a.filename)}')">
                    <span>📎 ${escapeHtml(a.filename)}</span>
                    <span class="att-size">${escapeHtml(formatSize(a.size))}</span>
                </button>
            `).join('');
        } else {
            attContainer.classList.add('hidden');
            attContainer.innerHTML = '';
        }

        setPreviewMode(currentEmail.html_body ? 'html' : 'text');

        if (!isEmailRead(currentEmail)) {
            await setEmailRead(currentEmail.id, true);
            currentEmail.flags = [...(currentEmail.flags || []), '\\Seen'];
            const row = document.querySelector(`.email-row[data-id="${id}"]`);
            if (row) {
                row.classList.remove('unread');
                row.querySelector('.unread-dot')?.remove();
            }
        }
        updateToggleReadButton();
    } catch (e) {
        showToast(e.message, 'error');
    }
}

function updateToggleReadButton() {
    const btn = document.getElementById('toggle-read-btn');
    if (!btn || !currentEmail) return;
    btn.textContent = isEmailRead(currentEmail) ? 'Mark Unread' : 'Mark Read';
}

async function setEmailRead(id, read) {
    const res = await api(`/emails/${id}/read`, {
        method: 'PUT',
        body: JSON.stringify({ read })
    });
    return res.flags || [];
}

async function toggleCurrentEmailRead() {
    if (!currentEmail) return;
    const nextRead = !isEmailRead(currentEmail);
    try {
        currentEmail.flags = await setEmailRead(currentEmail.id, nextRead);
        updateToggleReadButton();
        const row = document.querySelector(`.email-row[data-id="${currentEmail.id}"]`);
        if (row) {
            row.classList.toggle('unread', !nextRead);
            if (!nextRead && !row.querySelector('.unread-dot')) {
                const fromEl = row.querySelector('.email-from');
                if (fromEl) fromEl.insertAdjacentHTML('afterbegin', '<span class="unread-dot"></span>');
            } else if (nextRead) {
                row.querySelector('.unread-dot')?.remove();
            }
        }
        showToast(nextRead ? 'Marked as read' : 'Marked as unread');
    } catch (e) {
        showToast(e.message, 'error');
    }
}

function closeEmailInspector() {
    currentEmail = null;
    currentRawEmail = null;
    document.getElementById('inbox-view').classList.remove('has-email');
    document.getElementById('email-view').classList.add('hidden');
    document.getElementById('inspector-empty').classList.remove('hidden');
    document.querySelectorAll('.email-row').forEach(el => el.classList.remove('active'));
}

async function setPreviewMode(mode) {
    previewMode = mode;
    document.getElementById('mode-html').classList.toggle('active', mode === 'html');
    document.getElementById('mode-text').classList.toggle('active', mode === 'text');
    document.getElementById('mode-raw').classList.toggle('active', mode === 'raw');
    document.getElementById('mode-inspect').classList.toggle('active', mode === 'inspect');
    document.getElementById('viewport-toggle').classList.toggle('hidden', mode !== 'html');

    if (!currentEmail) return;
    const bodyContainer = document.getElementById('email-body');
    bodyContainer.innerHTML = '';

    if (mode === 'html') {
        if (!currentEmail.html_body) {
            bodyContainer.innerHTML = '<div class="empty-state"><div><h3>No HTML body</h3><p>Switch to Text or Raw to inspect this email.</p></div></div>';
            return;
        }
        const iframe = document.createElement('iframe');
        iframe.className = `email-iframe ${viewportMode === 'mobile' ? 'mobile' : ''}`;
        iframe.setAttribute('sandbox', 'allow-same-origin');
        bodyContainer.appendChild(iframe);

        const doc = iframe.contentDocument || iframe.contentWindow.document;
        doc.open();
        doc.write(`<!DOCTYPE html>
<html><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1.0">
<style>body{margin:0;padding:16px;font-family:Arial,sans-serif;}</style></head><body>
${currentEmail.html_body}
</body></html>`);
        doc.close();
    } else if (mode === 'text') {
        const pre = document.createElement('pre');
        pre.className = 'email-pre';
        pre.textContent = currentEmail.text_body || '(no plain text body)';
        bodyContainer.appendChild(pre);
    } else if (mode === 'raw') {
        if (currentRawEmail === null) {
            currentRawEmail = await fetch(`/api/emails/${currentEmail.id}/raw`, {
                headers: { 'X-API-Key': API_KEY }
            }).then(r => r.text());
        }
        const pre = document.createElement('pre');
        pre.className = 'email-pre';
        pre.textContent = currentRawEmail;
        bodyContainer.appendChild(pre);
    } else if (mode === 'inspect') {
        renderEmailInspect(bodyContainer);
    }
}

function renderEmailInspect(container) {
    const html = currentEmail.html_body || '';
    const hasText = Boolean(currentEmail.text_body && currentEmail.text_body.trim());
    const doc = new DOMParser().parseFromString(html, 'text/html');
    const links = Array.from(doc.querySelectorAll('a'));
    const imgs = Array.from(doc.querySelectorAll('img'));
    const scripts = doc.querySelectorAll('script').length;
    const missingAlt = imgs.filter(img => !img.hasAttribute('alt') || img.getAttribute('alt').trim() === '').length;

    const checks = [
        { label: 'Plain-text fallback', ok: hasText, detail: hasText ? 'Present' : 'Missing (recommended for deliverability)' },
        { label: 'HTML payload size', ok: html.length < 102400, detail: formatSize(html.length) + (html.length >= 102400 ? ' (may be clipped by Gmail)' : '') },
        { label: 'Inline <script> tags', ok: scripts === 0, detail: scripts === 0 ? 'None' : `${scripts} found (stripped by email clients)` },
        { label: 'Image alt attributes', ok: missingAlt === 0, detail: imgs.length === 0 ? 'No images' : `${imgs.length - missingAlt}/${imgs.length} have alt text` }
    ];

    const linksHtml = links.length === 0
        ? '<p style="color:var(--text-muted); font-size:12px;">No links found.</p>'
        : `<ul class="inspect-list">${links.map(a => {
            const href = (a.getAttribute('href') || '').trim();
            const text = (a.textContent || '').trim() || '(no text)';
            let badgeClass = 'badge-active';
            let status = 'HTTPS';
            if (!href || href === '#') {
                badgeClass = 'badge-fail';
                status = 'Empty';
            } else if (href.toLowerCase().startsWith('javascript:')) {
                badgeClass = 'badge-fail';
                status = 'Unsafe JS';
            } else if (href.toLowerCase().startsWith('http://')) {
                badgeClass = 'badge-paused';
                status = 'HTTP';
            } else if (!href.toLowerCase().startsWith('https://')) {
                badgeClass = 'badge-paused';
                status = 'Other';
            }
            return `<li><span><strong>${escapeHtml(text)}</strong> → ${escapeHtml(href || '(none)')}</span><span class="badge ${badgeClass}">${status}</span></li>`;
        }).join('')}</ul>`;

    container.innerHTML = `
        <div class="inspect-panel">
            <div class="inspect-card">
                <h4>HTML & Deliverability Checks</h4>
                <ul class="inspect-list">
                    ${checks.map(c => `<li><span>${escapeHtml(c.label)}</span><span class="badge ${c.ok ? 'badge-active' : 'badge-fail'}">${escapeHtml(c.detail)}</span></li>`).join('')}
                </ul>
            </div>
            <div class="inspect-card">
                <h4>Links (${links.length})</h4>
                ${linksHtml}
            </div>
        </div>
    `;
}

function setViewport(vp) {
    viewportMode = vp;
    document.getElementById('vp-desktop').classList.toggle('active', vp === 'desktop');
    document.getElementById('vp-mobile').classList.toggle('active', vp === 'mobile');
    const iframe = document.querySelector('#email-body .email-iframe');
    if (iframe) {
        iframe.classList.toggle('mobile', vp === 'mobile');
    }
}

async function downloadAttachment(id, filename) {
    try {
        const resp = await fetch(`/api/attachments/${id}`, {
            headers: { 'X-API-Key': API_KEY }
        });
        if (!resp.ok) throw new Error('Failed to download attachment');
        const blob = await resp.blob();
        const url = URL.createObjectURL(blob);
        const a = document.createElement('a');
        a.href = url;
        a.download = filename;
        a.click();
        URL.revokeObjectURL(url);
    } catch (e) {
        showToast(e.message, 'error');
    }
}

async function deleteCurrentEmail() {
    if (!currentEmail) return;
    const ok = await confirmDialog('Delete Email', 'Delete this email permanently?');
    if (!ok) return;
    try {
        await api(`/emails/${currentEmail.id}`, { method: 'DELETE' });
        closeEmailInspector();
        showToast('Email deleted');
        await loadEmails();
    } catch (e) {
        showToast(e.message, 'error');
    }
}

async function deleteAllEmails() {
    if (!currentMailbox) return;
    const ok = await confirmDialog('Purge Mailbox', `Delete ALL emails in "${currentMailbox.name}"? This cannot be undone.`);
    if (!ok) return;
    try {
        const result = await api(`/mailboxes/${currentMailbox.id}/emails`, { method: 'DELETE' });
        closeEmailInspector();
        showToast(`Deleted ${result.deleted} email(s)`);
        await loadEmails();
    } catch (e) {
        showToast(e.message, 'error');
    }
}

// --- Selection ---

function toggleSelectAll() {
    const checked = document.getElementById('select-all').checked;
    document.querySelectorAll('.email-checkbox').forEach(cb => { cb.checked = checked; });
    updateDeleteBtn();
}

function updateDeleteBtn() {
    const count = document.querySelectorAll('.email-checkbox:checked').length;
    document.getElementById('selected-count').textContent = count;
    document.getElementById('delete-selected-btn').classList.toggle('hidden', count === 0);
}

async function deleteSelected() {
    const ids = Array.from(document.querySelectorAll('.email-checkbox:checked')).map(cb => cb.value);
    if (ids.length === 0) return;
    const ok = await confirmDialog('Delete Selected', `Delete ${ids.length} selected email(s)?`);
    if (!ok) return;
    try {
        const res = await api('/emails/batch-delete', {
            method: 'POST',
            body: JSON.stringify({ ids })
        });
        if (currentEmail && ids.includes(currentEmail.id)) closeEmailInspector();
        showToast(`Deleted ${res.deleted} email(s)`);
        await loadEmails();
    } catch (e) {
        showToast(e.message, 'error');
    }
}

// --- Search ---

function handleSearch(e) {
    clearTimeout(searchTimeout);
    const q = e.target.value.trim();
    const meta = document.getElementById('search-results');
    if (!q) {
        meta.classList.add('hidden');
        if (currentMailbox) loadEmails();
        return;
    }
    searchTimeout = setTimeout(() => searchEmails(q), 250);
}

async function searchEmails(q) {
    try {
        const results = await api(`/search?q=${encodeURIComponent(q)}`);
        const meta = document.getElementById('search-results');
        meta.classList.remove('hidden');
        meta.textContent = `${results.length} result(s) for "${q}"`;
        document.getElementById('email-toolbar').classList.add('hidden');
        renderEmailList(results, 'No matching emails found');
    } catch (e) {
        showToast(e.message, 'error');
    }
}

// --- Forward ---

function showForwardModal() {
    if (!currentEmail) return;
    document.getElementById('forward-to').value = '';
    openDialog('forward-modal');
    document.getElementById('forward-to').focus();
}

async function forwardEmail() {
    if (!currentEmail) return;
    const toInput = document.getElementById('forward-to').value.trim();
    const to = toInput.split(',').map(s => s.trim()).filter(Boolean);
    if (to.length === 0) {
        showToast('Enter at least one recipient', 'error');
        return;
    }
    try {
        await api(`/emails/${currentEmail.id}/forward`, {
            method: 'POST',
            body: JSON.stringify({ to })
        });
        closeDialog('forward-modal');
        showToast('Email forwarded');
        await loadEmails();
    } catch (e) {
        showToast(e.message, 'error');
    }
}

// --- Webhooks ---

async function loadWebhooks() {
    try {
        const webhooks = await api('/webhooks');
        const list = document.getElementById('webhooks-list');
        if (!webhooks || webhooks.length === 0) {
            list.innerHTML = '<div class="empty-state"><div><h3>No webhooks configured</h3><p>Add a webhook to receive HTTP POST callbacks when emails arrive.</p></div></div>';
            return;
        }
        list.innerHTML = webhooks.map(w => `
            <div class="webhook-card">
                <div class="webhook-info">
                    <div class="webhook-url">${escapeHtml(w.url)}</div>
                    <div class="webhook-meta">
                        <span class="badge ${w.active ? 'badge-active' : 'badge-paused'}">${w.active ? 'Active' : 'Paused'}</span>
                        <span>Event: ${escapeHtml(w.events || 'email.received')}</span>
                        ${w.has_secret ? '<span>• Signed (HMAC-SHA256)</span>' : ''}
                    </div>
                </div>
                <div class="webhook-actions">
                    <button type="button" class="btn btn-sm btn-ghost" onclick="testWebhook('${escapeHtml(w.id)}')">Test</button>
                    <button type="button" class="btn btn-sm btn-ghost" onclick="toggleWebhook('${escapeHtml(w.id)}')">${w.active ? 'Pause' : 'Enable'}</button>
                    <button type="button" class="btn btn-sm btn-ghost" onclick="viewWebhookLogs('${escapeHtml(w.id)}')">Logs</button>
                    <button type="button" class="btn btn-sm btn-danger" onclick="deleteWebhook('${escapeHtml(w.id)}')">Delete</button>
                </div>
            </div>
        `).join('');
    } catch (e) {
        showToast(e.message, 'error');
    }
}

function openCreateWebhookModal() {
    document.getElementById('wh-url').value = '';
    document.getElementById('wh-secret').value = '';
    openDialog('webhook-modal');
    document.getElementById('wh-url').focus();
}

async function submitCreateWebhook() {
    const url = document.getElementById('wh-url').value.trim();
    const secret = document.getElementById('wh-secret').value;
    if (!url) return;
    try {
        await api('/webhooks', {
            method: 'POST',
            body: JSON.stringify({ url, secret, events: 'email.received' })
        });
        closeDialog('webhook-modal');
        showToast('Webhook created');
        await loadWebhooks();
    } catch (e) {
        showToast(e.message, 'error');
    }
}

async function testWebhook(id) {
    try {
        const res = await api(`/webhooks/${id}/test`, { method: 'POST' });
        if (res.success) {
            showToast(`Test webhook succeeded (HTTP ${res.status_code})`);
        } else {
            showToast(`Test webhook failed (HTTP ${res.status_code || 'ERR'}): ${res.response || ''}`, 'error');
        }
    } catch (e) {
        showToast(e.message, 'error');
    }
}

async function toggleWebhook(id) {
    try {
        await api(`/webhooks/${id}/toggle`, { method: 'PUT' });
        await loadWebhooks();
    } catch (e) {
        showToast(e.message, 'error');
    }
}

async function deleteWebhook(id) {
    const ok = await confirmDialog('Delete Webhook', 'Remove this webhook endpoint?');
    if (!ok) return;
    try {
        await api(`/webhooks/${id}`, { method: 'DELETE' });
        showToast('Webhook deleted');
        await loadWebhooks();
    } catch (e) {
        showToast(e.message, 'error');
    }
}

async function viewWebhookLogs(id) {
    try {
        const logs = await api(`/webhooks/${id}/logs`);
        const body = document.getElementById('webhook-logs-body');
        if (!logs || logs.length === 0) {
            body.innerHTML = '<p style="color:var(--text-muted); text-align:center; padding:24px;">No delivery logs yet.</p>';
        } else {
            body.innerHTML = logs.map(l => `
                <div class="log-row">
                    <span class="badge ${l.success ? 'badge-active' : 'badge-fail'}">${l.status_code || 'ERR'}</span>
                    <span class="log-time">${escapeHtml(new Date(l.created_at).toLocaleString())}</span>
                    <span>Email: ${escapeHtml(l.email_id)}</span>
                    ${l.response ? `<div class="log-details">${escapeHtml(l.response)}</div>` : ''}
                </div>
            `).join('');
        }
        openDialog('webhook-logs-modal');
    } catch (e) {
        showToast(e.message, 'error');
    }
}

// --- Keyboard Shortcuts ---

document.addEventListener('keydown', (e) => {
    if (e.key === '/' && !['INPUT', 'TEXTAREA', 'SELECT'].includes(document.activeElement?.tagName)) {
        if (!document.getElementById('app-screen').classList.contains('hidden')) {
            e.preventDefault();
            switchView('inbox');
            document.getElementById('search-input').focus();
        }
    }
});

// --- Notifications ---

function updateNotifButton() {
    const btn = document.getElementById('notif-toggle');
    if (!btn) return;
    const supported = 'Notification' in window;
    const active = supported && Notification.permission === 'granted' && notificationsEnabled;
    btn.textContent = active ? '🔔' : '🔕';
    btn.title = !supported
        ? 'Desktop notifications unsupported'
        : active
            ? 'Desktop notifications enabled (click to disable)'
            : 'Enable desktop notifications';
}

async function toggleNotifications() {
    if (!('Notification' in window)) {
        showToast('Browser notifications are not supported', 'error');
        return;
    }

    if (notificationsEnabled && Notification.permission === 'granted') {
        notificationsEnabled = false;
        localStorage.setItem('notifications_enabled', 'false');
        updateNotifButton();
        showToast('Desktop notifications disabled');
        return;
    }

    if (Notification.permission === 'denied') {
        showToast('Notifications blocked in browser settings', 'error');
        return;
    }

    const perm = Notification.permission === 'granted'
        ? 'granted'
        : await Notification.requestPermission();

    if (perm === 'granted') {
        notificationsEnabled = true;
        localStorage.setItem('notifications_enabled', 'true');
        updateNotifButton();
        showToast('Desktop notifications enabled');
    } else {
        showToast('Notification permission denied', 'error');
    }
}

function notifyNewEmail(entry) {
    let from = '';
    let subject = '';
    if (entry.details) {
        for (const line of entry.details.split('\n')) {
            if (line.startsWith('From:')) from = line.slice(5).trim();
            if (line.startsWith('Subject:')) subject = line.slice(8).trim();
        }
    }

    showToast(subject ? `New email: ${subject}` : 'New email received');

    if (document.hidden) {
        unreadCount += 1;
        document.title = `(${unreadCount}) Postcage`;
    }

    if (notificationsEnabled && 'Notification' in window && Notification.permission === 'granted') {
        const n = new Notification(subject || 'New Email Received', {
            body: from ? `From: ${from}` : entry.message,
            tag: 'postcage-new'
        });
        n.onclick = () => {
            window.focus();
            n.close();
        };
    }
}

document.addEventListener('visibilitychange', () => {
    if (!document.hidden && unreadCount > 0) {
        unreadCount = 0;
        document.title = 'Postcage';
    }
});

// --- Init ---

initTheme();
updateNotifButton();
if (API_KEY) {
    showApp();
    if (window.location.hash.startsWith('#email=')) {
        const emailId = window.location.hash.substring(7);
        viewEmail(emailId);
    }
} else {
    showLogin();
}
