/* Yarkar web UI: vanilla JavaScript, no build step, no external requests.
 * Every dynamic string is placed with textContent/DOM APIs; no HTML injection. */
(function () {
  'use strict';

  var state = {
    sessions: [],
    currentId: null,
    creating: false
  };

  var els = {};

  var ERROR_TEXT = {
    unauthorized: 'نشست معتبر نیست. برنامه را دوباره اجرا کن و از نشانی توکن باز کن.',
    network: 'ارتباط با سرور برقرار نشد. مطمئن شو یارکار در حال اجراست.',
    not_found: 'گفتگوی انتخاب‌شده پیدا نشد.',
    session_busy: 'یک اجرا در این گفتگو در حال انجام است.',
    bad_request: 'درخواست نامعتبر بود.',
    internal_error: 'خطای داخلی سرور رخ داد.'
  };

  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) {
      node.className = className;
    }
    if (text !== undefined && text !== null) {
      node.textContent = text;
    }
    return node;
  }

  function showError(message) {
    els.error.textContent = message || '';
    els.error.hidden = !message;
  }

  function localizedError(err) {
    var code = err && err.code ? err.code : 'internal_error';
    return ERROR_TEXT[code] || (err && err.message) || ERROR_TEXT.internal_error;
  }

  async function api(path, options) {
    var opts = options || {};
    var init = {
      method: opts.method || 'GET',
      credentials: 'same-origin',
      headers: {}
    };
    if (opts.body !== undefined) {
      init.headers['Content-Type'] = 'application/json';
      init.body = JSON.stringify(opts.body);
    }
    var resp;
    try {
      resp = await fetch(path, init);
    } catch (e) {
      var netErr = new Error('network');
      netErr.code = 'network';
      throw netErr;
    }
    var data = null;
    try {
      data = await resp.json();
    } catch (e) {
      data = null;
    }
    if (!resp.ok) {
      var code = data && data.error && data.error.code ? data.error.code : 'internal_error';
      var message = data && data.error && data.error.message ? data.error.message : '';
      var err = new Error(message || code);
      err.code = code;
      err.status = resp.status;
      throw err;
    }
    return data;
  }

  function formatTime(iso) {
    var date = new Date(iso);
    if (isNaN(date.getTime())) {
      return '';
    }
    try {
      return new Intl.DateTimeFormat('fa-IR', { dateStyle: 'medium', timeStyle: 'short' }).format(date);
    } catch (e) {
      return date.toLocaleString();
    }
  }

  function sessionById(id) {
    for (var i = 0; i < state.sessions.length; i++) {
      if (state.sessions[i].id === id) {
        return state.sessions[i];
      }
    }
    return null;
  }

  function renderSessions() {
    els.list.textContent = '';
    els.empty.hidden = state.sessions.length !== 0;
    state.sessions.forEach(function (sess) {
      var item = el('button', 'session-item');
      item.type = 'button';
      item.dataset.id = sess.id;
      if (sess.id === state.currentId) {
        item.classList.add('active');
        item.setAttribute('aria-current', 'true');
      }

      var title = el('span', 'session-item-title', sess.title);
      title.dir = 'auto';
      var meta = el('span', 'session-item-meta', formatTime(sess.updated_at));
      if (sess.active_run_id) {
        meta.appendChild(el('span', 'badge', 'در حال اجرا'));
      }

      item.appendChild(title);
      item.appendChild(meta);
      item.addEventListener('click', function () {
        selectSession(sess.id);
      });
      els.list.appendChild(item);
    });
  }

  function renderMain() {
    var sess = sessionById(state.currentId);
    if (!sess) {
      els.title.textContent = 'یک گفتگو انتخاب کن';
      els.title.removeAttribute('dir');
      els.chatEmpty.textContent = 'برای شروع «گفتگوی جدید» را بزن.';
      els.chatEmpty.hidden = false;
      return;
    }
    els.title.textContent = sess.title;
    els.title.dir = 'auto';
    els.chatEmpty.textContent = 'این گفتگو هنوز پیامی ندارد.';
    els.chatEmpty.hidden = false;
  }

  function selectSession(id) {
    if (!sessionById(id)) {
      return;
    }
    state.currentId = id;
    var hash = '#' + encodeURIComponent(id);
    if (window.location.hash !== hash) {
      window.history.replaceState(null, '', hash);
    }
    renderSessions();
    renderMain();
  }

  async function loadSessions() {
    try {
      var data = await api('/v1/sessions');
      state.sessions = Array.isArray(data.sessions) ? data.sessions : [];
      var fromHash = '';
      try {
        fromHash = decodeURIComponent(window.location.hash.replace(/^#/, ''));
      } catch (e) {
        fromHash = '';
      }
      if (fromHash && sessionById(fromHash)) {
        state.currentId = fromHash;
      } else if (!state.currentId || !sessionById(state.currentId)) {
        state.currentId = state.sessions.length ? state.sessions[0].id : null;
      }
      showError('');
      renderSessions();
      renderMain();
    } catch (err) {
      showError(localizedError(err));
    }
  }

  async function createSession() {
    if (state.creating) {
      return;
    }
    state.creating = true;
    els.newButton.disabled = true;
    try {
      var sess = await api('/v1/sessions', { method: 'POST', body: {} });
      state.sessions = [sess].concat(state.sessions.filter(function (s) {
        return s.id !== sess.id;
      }));
      showError('');
      selectSession(sess.id);
    } catch (err) {
      showError(localizedError(err));
    } finally {
      state.creating = false;
      els.newButton.disabled = false;
    }
  }

  function init() {
    els.list = document.getElementById('session-list');
    els.empty = document.getElementById('session-empty');
    els.title = document.getElementById('session-title');
    els.chatEmpty = document.getElementById('chat-empty');
    els.error = document.getElementById('error-banner');
    els.newButton = document.getElementById('new-session');
    if (!els.list || !els.newButton) {
      return;
    }
    els.newButton.addEventListener('click', createSession);
    window.addEventListener('hashchange', function () {
      var id = '';
      try {
        id = decodeURIComponent(window.location.hash.replace(/^#/, ''));
      } catch (e) {
        id = '';
      }
      if (id && sessionById(id) && id !== state.currentId) {
        state.currentId = id;
        renderSessions();
        renderMain();
      }
    });
    loadSessions();
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
