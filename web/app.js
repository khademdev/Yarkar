/* Yarkar web UI: vanilla JavaScript, no build step, no external requests.
 * Every dynamic string is placed with textContent/DOM APIs; model and tool
 * output are treated as untrusted data and never parsed as HTML. */
(function () {
  'use strict';

  var state = {
    sessions: [],
    currentId: null,
    creating: false,
    sessionGen: 0,
    messages: [],
    msgByID: Object.create(null),
    lastAssistantByRun: Object.create(null),
    firstAssistantByRun: Object.create(null),
    stream: null,
    streamFirstOpen: false,
    lastSeq: 0,
    activeRunId: null,
    endedRuns: Object.create(null),
    sending: false,
    stickToBottom: true,
    usage: null,
    dirtyMessages: [],
    rafPending: false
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

  var RUN_ERROR_TEXT = {
    provider_error: 'سرویس‌دهندهٔ مدل خطا داد. کمی بعد دوباره تلاش کن.',
    provider_auth: 'کلید API پذیرفته نشد. کلید و تنظیمات مدل را بررسی کن.',
    provider_rate_limit: 'سرویس‌دهندهٔ مدل شلوغ است یا سهمیه پر شده. چند لحظه بعد دوباره تلاش کن.',
    context_overflow: 'طول گفتگو از حد زمینهٔ مدل بیشتر شد. گفتگوی جدیدی شروع کن.',
    tool_error: 'اجرای ابزار با خطا روبه‌رو شد.',
    internal_error: 'خطای داخلی رخ داد.'
  };

  var STREAM_EVENT_TYPES = [
    'user.message',
    'run.started',
    'message.delta',
    'message.completed',
    'tool.call',
    'tool.result',
    'usage',
    'run.completed',
    'run.failed',
    'run.cancelled'
  ];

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

  function runErrorMessage(error) {
    var code = error && error.code ? error.code : 'internal_error';
    return RUN_ERROR_TEXT[code] || ERROR_TEXT[code] || 'اجرا با خطا متوقف شد.';
  }

  function formatNumber(n) {
    try {
      return new Intl.NumberFormat('fa-IR').format(n);
    } catch (e) {
      return String(n);
    }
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

  /* ---------- Sidebar ---------- */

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

  function renderHeader() {
    var sess = sessionById(state.currentId);
    if (!sess) {
      els.title.textContent = 'یک گفتگو انتخاب کن';
      els.title.removeAttribute('dir');
      return;
    }
    els.title.textContent = sess.title;
    els.title.dir = 'auto';
  }

  function updateChatEmpty() {
    var sess = sessionById(state.currentId);
    if (!sess) {
      els.chatEmpty.textContent = 'برای شروع «گفتگوی جدید» را بزن.';
      els.chatEmpty.hidden = false;
      return;
    }
    els.chatEmpty.textContent = 'این گفتگو هنوز پیامی ندارد.';
    els.chatEmpty.hidden = state.messages.length !== 0;
  }

  function updateComposerState() {
    var hasSession = !!sessionById(state.currentId);
    els.composer.hidden = !hasSession;
    var busy = !!state.activeRunId || state.sending;
    var disabled = !hasSession || busy;
    els.input.disabled = disabled;
    els.sendButton.disabled = disabled;
    els.runStatus.hidden = !(hasSession && busy);
    if (hasSession && busy) {
      els.runStatus.textContent = state.sending && !state.activeRunId ? 'در حال ارسال…' : 'یارکار در حال پاسخ است…';
    }
  }

  function updateUsageInfo() {
    var sess = sessionById(state.currentId);
    var u = state.usage;
    if (!sess || !u) {
      els.usage.hidden = true;
      els.usage.textContent = '';
      return;
    }
    var parts = [];
    if (typeof u.input_tokens === 'number') {
      parts.push('ورودی ' + formatNumber(u.input_tokens));
    }
    if (typeof u.output_tokens === 'number') {
      parts.push('خروجی ' + formatNumber(u.output_tokens));
    }
    if (parts.length === 0) {
      els.usage.hidden = true;
      els.usage.textContent = '';
      return;
    }
    var text = parts.join(' · ') + ' توکن';
    if (u.estimated) {
      text += ' (تخمینی)';
    }
    els.usage.textContent = text;
    els.usage.hidden = false;
  }

  /* ---------- Markdown and bidi (safe DOM only) ---------- */

  var LATIN_RUN = /[A-Za-z0-9][A-Za-z0-9._\/\\:@#%+\-=~,]*(?:[ \t]+[A-Za-z0-9][A-Za-z0-9._\/\\:@#%+\-=~,]*)*/g;

  function appendPlainText(parent, text) {
    var re = new RegExp(LATIN_RUN.source, 'g');
    var last = 0;
    var m;
    while ((m = re.exec(text)) !== null) {
      if (m[0].length === 0) {
        re.lastIndex++;
        continue;
      }
      if (m.index > last) {
        parent.appendChild(document.createTextNode(text.slice(last, m.index)));
      }
      var bdi = document.createElement('bdi');
      bdi.dir = 'ltr';
      bdi.textContent = m[0];
      parent.appendChild(bdi);
      last = m.index + m[0].length;
    }
    if (last < text.length) {
      parent.appendChild(document.createTextNode(text.slice(last)));
    }
  }

  function isWordChar(ch) {
    return !!ch && /[A-Za-z0-9_\u0600-\u06FF]/.test(ch);
  }

  function isSafeUrl(url) {
    return /^(https?:|mailto:)/i.test(url);
  }

  function findClosingEmphasis(text, start, marker, underscoreRule) {
    var idx = start;
    while (idx < text.length) {
      idx = text.indexOf(marker, idx);
      if (idx < 0) {
        return -1;
      }
      if (marker === '*' && text[idx + 1] === '*') {
        idx += 2;
        continue;
      }
      var prev = text[idx - 1];
      var next = text[idx + 1];
      var okClose = !/\s/.test(prev || '');
      if (underscoreRule && isWordChar(next)) {
        okClose = false;
      }
      if (okClose) {
        return idx;
      }
      idx += 1;
    }
    return -1;
  }

  function renderInline(text, parent) {
    var i = 0;
    var buf = '';

    function flushPlain() {
      if (buf) {
        appendPlainText(parent, buf);
        buf = '';
      }
    }

    while (i < text.length) {
      var ch = text[i];

      if (ch === '\n') {
        flushPlain();
        parent.appendChild(document.createElement('br'));
        i++;
        continue;
      }

      if (ch === '`') {
        var tickEnd = text.indexOf('`', i + 1);
        if (tickEnd > i + 1 && text.slice(i + 1, tickEnd).indexOf('\n') < 0) {
          flushPlain();
          var code = el('code', 'inline-code', text.slice(i + 1, tickEnd));
          code.dir = 'ltr';
          parent.appendChild(code);
          i = tickEnd + 1;
          continue;
        }
      }

      if (ch === '*' && text[i + 1] === '*') {
        var boldEnd = text.indexOf('**', i + 2);
        if (boldEnd > i + 2) {
          flushPlain();
          var strong = document.createElement('strong');
          renderInline(text.slice(i + 2, boldEnd), strong);
          parent.appendChild(strong);
          i = boldEnd + 2;
          continue;
        }
      }

      if (ch === '*' && text[i + 1] !== '*') {
        var italicEnd = findClosingEmphasis(text, i + 1, '*', false);
        if (italicEnd > i + 1) {
          flushPlain();
          var em = document.createElement('em');
          renderInline(text.slice(i + 1, italicEnd), em);
          parent.appendChild(em);
          i = italicEnd + 1;
          continue;
        }
      }

      if (ch === '_' && !isWordChar(text[i - 1]) && text[i + 1] !== '_') {
        var underEnd = findClosingEmphasis(text, i + 1, '_', true);
        if (underEnd > i + 1) {
          flushPlain();
          var em2 = document.createElement('em');
          renderInline(text.slice(i + 1, underEnd), em2);
          parent.appendChild(em2);
          i = underEnd + 1;
          continue;
        }
      }

      if (ch === '[') {
        var closeBracket = text.indexOf(']', i + 1);
        if (closeBracket > i + 1 && text[closeBracket + 1] === '(') {
          var closeParen = text.indexOf(')', closeBracket + 2);
          if (closeParen > closeBracket + 2) {
            var label = text.slice(i + 1, closeBracket);
            var url = text.slice(closeBracket + 2, closeParen).trim();
            if (isSafeUrl(url)) {
              flushPlain();
              var link = document.createElement('a');
              link.href = url;
              link.target = '_blank';
              link.rel = 'noopener noreferrer';
              renderInline(label, link);
              parent.appendChild(link);
              i = closeParen + 1;
              continue;
            }
          }
        }
      }

      buf += ch;
      i++;
    }
    flushPlain();
  }

  function startsBlock(line) {
    return /^\s*```/.test(line) ||
      /^#{1,6}\s+/.test(line) ||
      /^\s*([-*_])(\s*\1){2,}\s*$/.test(line) ||
      /^\s*[-*+]\s+/.test(line) ||
      /^\s*\d+[.)]\s+/.test(line) ||
      /^\s*>\s?/.test(line);
  }

  function renderMarkdownInto(text, container) {
    container.textContent = '';
    var lines = String(text).replace(/\r\n?/g, '\n').split('\n');
    var i = 0;
    while (i < lines.length) {
      var line = lines[i];
      if (/^\s*$/.test(line)) {
        i++;
        continue;
      }

      var fence = /^\s*```\s*([A-Za-z0-9_+-]*)\s*$/.exec(line);
      if (fence) {
        i++;
        var codeLines = [];
        while (i < lines.length && !/^\s*```\s*$/.test(lines[i])) {
          codeLines.push(lines[i]);
          i++;
        }
        if (i < lines.length) {
          i++;
        }
        var block = el('div', 'code-block');
        if (fence[1]) {
          var lang = el('div', 'code-lang', fence[1]);
          lang.dir = 'ltr';
          block.appendChild(lang);
        }
        var pre = document.createElement('pre');
        pre.dir = 'ltr';
        pre.appendChild(el('code', null, codeLines.join('\n')));
        block.appendChild(pre);
        container.appendChild(block);
        continue;
      }

      var heading = /^(#{1,6})\s+(.+?)\s*#*\s*$/.exec(line);
      if (heading) {
        var level = Math.min(heading[1].length, 4);
        var h = el('h' + level, 'md-heading');
        renderInline(heading[2], h);
        container.appendChild(h);
        i++;
        continue;
      }

      if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(line)) {
        container.appendChild(document.createElement('hr'));
        i++;
        continue;
      }

      if (/^\s*[-*+]\s+/.test(line)) {
        var ul = document.createElement('ul');
        while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i])) {
          var li = document.createElement('li');
          renderInline(lines[i].replace(/^\s*[-*+]\s+/, ''), li);
          ul.appendChild(li);
          i++;
        }
        container.appendChild(ul);
        continue;
      }

      if (/^\s*\d+[.)]\s+/.test(line)) {
        var ol = document.createElement('ol');
        while (i < lines.length && /^\s*\d+[.)]\s+/.test(lines[i])) {
          var oli = document.createElement('li');
          renderInline(lines[i].replace(/^\s*\d+[.)]\s+/, ''), oli);
          ol.appendChild(oli);
          i++;
        }
        container.appendChild(ol);
        continue;
      }

      if (/^\s*>\s?/.test(line)) {
        var bq = document.createElement('blockquote');
        while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
          var qp = document.createElement('p');
          renderInline(lines[i].replace(/^\s*>\s?/, ''), qp);
          bq.appendChild(qp);
          i++;
        }
        container.appendChild(bq);
        continue;
      }

      var para = [];
      while (i < lines.length && !/^\s*$/.test(lines[i]) && !startsBlock(lines[i])) {
        para.push(lines[i]);
        i++;
      }
      if (para.length === 0) {
        para.push(lines[i]);
        i++;
      }
      var p = document.createElement('p');
      renderInline(para.join('\n'), p);
      container.appendChild(p);
    }
  }

  /* ---------- Transcript model ---------- */

  function maybeScroll(force) {
    if (!els.chat) {
      return;
    }
    if (force || state.stickToBottom) {
      els.chat.scrollTop = els.chat.scrollHeight;
    }
  }

  function resetTranscript() {
    state.messages = [];
    state.msgByID = Object.create(null);
    state.lastAssistantByRun = Object.create(null);
    state.firstAssistantByRun = Object.create(null);
    state.dirtyMessages = [];
    if (els.messages) {
      els.messages.textContent = '';
    }
    updateChatEmpty();
  }

  function appendMessage(msg) {
    state.messages.push(msg);
    if (msg.id) {
      state.msgByID[msg.id] = msg;
    }
    els.messages.appendChild(msg.element);
    updateChatEmpty();
  }

  function buildUserElement(msg) {
    var article = el('article', 'msg msg-user');
    article.appendChild(el('div', 'msg-role', 'تو'));
    var body = el('div', 'msg-body');
    body.dir = 'auto';
    body.textContent = msg.text;
    article.appendChild(body);
    msg.element = article;
    msg.bodyEl = body;
    appendMessage(msg);
  }

  function formatArguments(args) {
    if (args === undefined || args === null) {
      return '';
    }
    if (typeof args === 'string') {
      return args;
    }
    try {
      return JSON.stringify(args, null, 2);
    } catch (e) {
      return String(args);
    }
  }

  function renderToolCalls(msg) {
    if (!msg.toolsEl) {
      return;
    }
    msg.toolsEl.textContent = '';
    var calls = msg.toolCalls || [];
    if (calls.length === 0) {
      msg.toolsEl.hidden = true;
      return;
    }
    msg.toolsEl.hidden = false;
    calls.forEach(function (call) {
      var box = el('div', 'tool-call');
      var head = el('div', 'tool-call-head');
      head.appendChild(el('span', 'tool-call-label', 'فراخوانی ابزار'));
      var name = el('code', 'tool-call-name', call.name || '');
      name.dir = 'ltr';
      head.appendChild(name);
      box.appendChild(head);
      var argsText = formatArguments(call.arguments);
      if (argsText) {
        var pre = el('pre', 'tool-args', argsText);
        pre.dir = 'ltr';
        box.appendChild(pre);
      }
      msg.toolsEl.appendChild(box);
    });
  }

  function updateAssistantBody(msg) {
    if (!msg.bodyEl) {
      return;
    }
    var hasText = msg.text !== '';
    msg.bodyEl.hidden = !hasText;
    if (!hasText) {
      msg.bodyEl.textContent = '';
      return;
    }
    renderMarkdownInto(msg.text, msg.bodyEl);
  }

  function buildAssistantElement(msg) {
    var article = el('article', 'msg msg-assistant');
    article.appendChild(el('div', 'msg-role', 'یارکار'));
    var body = el('div', 'msg-body');
    body.dir = 'auto';
    var tools = el('div', 'msg-tools');
    tools.hidden = true;
    article.appendChild(body);
    article.appendChild(tools);
    msg.element = article;
    msg.bodyEl = body;
    msg.toolsEl = tools;
    updateAssistantBody(msg);
    renderToolCalls(msg);
    appendMessage(msg);
  }

  function ensureAssistant(runId, messageId) {
    var id = messageId || ('msg_stream_' + (state.lastSeq || 0));
    if (state.msgByID[id]) {
      return state.msgByID[id];
    }
    var msg = {
      id: id,
      role: 'assistant',
      text: '',
      toolCalls: [],
      run_id: runId || '',
      element: null,
      bodyEl: null,
      toolsEl: null
    };
    if (runId) {
      if (messageId) {
        state.lastAssistantByRun[runId] = id;
      }
      if (!state.firstAssistantByRun[runId]) {
        state.firstAssistantByRun[runId] = id;
      }
    }
    buildAssistantElement(msg);
    return msg;
  }

  function upsertUser(id, text) {
    var msg = state.msgByID[id];
    if (msg) {
      if (msg.text !== text && msg.bodyEl) {
        msg.text = text;
        msg.bodyEl.textContent = text;
      }
      return;
    }
    msg = { id: id, role: 'user', text: text, element: null, bodyEl: null };
    buildUserElement(msg);
    maybeScroll(false);
  }

  function toolStatusText(status) {
    if (status === 'ok') {
      return 'موفق';
    }
    if (status === 'denied') {
      return 'رد شد';
    }
    return 'خطا';
  }

  function toolStatusClass(status) {
    if (status === 'ok') {
      return 'tool-status-ok';
    }
    if (status === 'denied') {
      return 'tool-status-denied';
    }
    return 'tool-status-error';
  }

  function updateToolResultElement(msg) {
    var r = msg.toolResult;
    msg.nameEl.textContent = r.name || '';
    msg.statusEl.textContent = toolStatusText(r.status);
    msg.statusEl.className = 'tool-status ' + toolStatusClass(r.status);
    msg.outputEl.textContent = r.output || '';
  }

  function buildToolMessage(msg) {
    var article = el('article', 'msg msg-tool');
    var details = document.createElement('details');
    details.className = 'tool-result';
    var summary = document.createElement('summary');
    var name = el('code', 'tool-result-name', msg.toolResult.name || '');
    name.dir = 'ltr';
    var status = el('span', 'tool-status', toolStatusText(msg.toolResult.status));
    summary.appendChild(name);
    summary.appendChild(status);
    details.appendChild(summary);
    var pre = el('pre', 'tool-output');
    pre.dir = 'ltr';
    details.appendChild(pre);
    article.appendChild(details);
    msg.element = article;
    msg.nameEl = name;
    msg.statusEl = status;
    msg.outputEl = pre;
    updateToolResultElement(msg);
    appendMessage(msg);
  }

  function upsertToolResult(data) {
    var id = data._id || (data.call_id ? 'msg_' + data.call_id : 'msg_tool_' + (state.lastSeq || 0));
    var result = {
      call_id: data.call_id || '',
      name: data.name || '',
      status: data.status === 'ok' || data.status === 'denied' ? data.status : 'error',
      output: typeof data.output === 'string' ? data.output : '',
      truncated: !!data.truncated
    };
    var existing = state.msgByID[id];
    if (existing && existing.toolResult) {
      existing.toolResult = result;
      updateToolResultElement(existing);
      maybeScroll(false);
      return;
    }
    var msg = { id: id, role: 'tool', toolResult: result, element: null };
    buildToolMessage(msg);
    maybeScroll(false);
  }

  function scheduleBody(msg) {
    if (msg.dirtyScheduled) {
      return;
    }
    msg.dirtyScheduled = true;
    state.dirtyMessages.push(msg);
    if (state.rafPending) {
      return;
    }
    state.rafPending = true;
    window.requestAnimationFrame(flushDirtyMessages);
  }

  function flushDirtyMessages() {
    state.rafPending = false;
    var list = state.dirtyMessages;
    state.dirtyMessages = [];
    list.forEach(function (msg) {
      msg.dirtyScheduled = false;
      if (msg.bodyEl) {
        updateAssistantBody(msg);
      }
    });
    if (list.length > 0) {
      maybeScroll(false);
    }
  }

  function renderBodyNow(msg) {
    msg.dirtyScheduled = false;
    updateAssistantBody(msg);
  }

  function markSessionActive(runId) {
    var sess = sessionById(state.currentId);
    if (sess) {
      sess.active_run_id = runId || null;
      renderSessions();
    }
  }

  /* ---------- Streaming ---------- */

  function closeStream() {
    if (state.stream) {
      try {
        state.stream.close();
      } catch (e) {
        /* already closed */
      }
    }
    state.stream = null;
    state.streamFirstOpen = false;
  }

  function openStream(sessionID) {
    closeStream();
    state.lastSeq = 0;
    state.streamFirstOpen = true;
    var es = new EventSource('/v1/sessions/' + encodeURIComponent(sessionID) + '/events');
    state.stream = es;

    es.onopen = function () {
      if (state.stream !== es) {
        return;
      }
      if (state.streamFirstOpen) {
        state.streamFirstOpen = false;
        // The replay stream from seq 1 is authoritative; drop the REST
        // baseline and rebuild the transcript from events.
        resetTranscript();
      }
    };

    es.onerror = function () {
      if (state.stream !== es) {
        return;
      }
      if (es.readyState === 2) {
        showError(ERROR_TEXT.network);
      }
    };

    STREAM_EVENT_TYPES.forEach(function (type) {
      es.addEventListener(type, function (raw) {
        if (state.stream !== es || state.currentId !== sessionID) {
          return;
        }
        handleStreamEvent(type, raw);
      });
    });
  }

  function handleStreamEvent(fallbackType, raw) {
    var env;
    try {
      env = JSON.parse(raw.data);
    } catch (e) {
      return;
    }
    if (!env || typeof env !== 'object') {
      return;
    }
    var seq = typeof env.seq === 'number' && isFinite(env.seq) ? env.seq : 0;
    if (seq > 0) {
      if (seq <= state.lastSeq) {
        return;
      }
      state.lastSeq = seq;
    }
    var type = typeof env.type === 'string' && env.type ? env.type : fallbackType;
    var data = env.data && typeof env.data === 'object' ? env.data : {};
    applyEvent(type, data);
  }

  function applyEvent(type, data) {
    switch (type) {
      case 'user.message':
        if (typeof data.message_id === 'string' && data.message_id) {
          upsertUser(data.message_id, typeof data.text === 'string' ? data.text : '');
        }
        break;

      case 'run.started':
        if (typeof data.run_id === 'string' && data.run_id) {
          if (typeof data.assistant_message_id === 'string' && data.assistant_message_id) {
            state.firstAssistantByRun[data.run_id] = data.assistant_message_id;
          }
          state.activeRunId = data.run_id;
          markSessionActive(data.run_id);
          updateComposerState();
        }
        break;

      case 'message.delta':
        if (typeof data.delta === 'string' && data.delta !== '') {
          var m = ensureAssistant(data.run_id, data.message_id);
          m.text += data.delta;
          scheduleBody(m);
        }
        break;

      case 'message.completed':
        if (typeof data.run_id === 'string' && data.run_id && typeof data.message_id === 'string' && data.message_id) {
          state.lastAssistantByRun[data.run_id] = data.message_id;
          if (!state.firstAssistantByRun[data.run_id]) {
            state.firstAssistantByRun[data.run_id] = data.message_id;
          }
          var mc = state.msgByID[data.message_id];
          if (mc) {
            renderBodyNow(mc);
            maybeScroll(false);
          }
        }
        break;

      case 'tool.call':
        if (typeof data.call_id === 'string' || typeof data.name === 'string') {
          if (data.run_id) {
            // The server emits message.completed before tool.call; prefer
            // that mapping, falling back to the run's first assistant id.
            if (typeof data.message_id === 'string' && data.message_id) {
              state.lastAssistantByRun[data.run_id] = data.message_id;
            }
          }
          var targetId = data.run_id
            ? (state.lastAssistantByRun[data.run_id] || state.firstAssistantByRun[data.run_id] || '')
            : '';
          var tc = ensureAssistant(data.run_id, targetId || ('msg_call_' + (state.lastSeq || 0)));
          tc.toolCalls.push({
            call_id: data.call_id || '',
            name: data.name || '',
            arguments: data.arguments
          });
          renderToolCalls(tc);
          maybeScroll(false);
        }
        break;

      case 'tool.result':
        upsertToolResult(data);
        break;

      case 'usage':
        state.usage = data;
        updateUsageInfo();
        break;

      case 'run.completed':
        endRun(data.run_id, {});
        break;

      case 'run.failed':
        endRun(data.run_id, { error: data.error });
        break;

      case 'run.cancelled':
        endRun(data.run_id, { cancelled: true });
        break;

      default:
        // Unknown and newer event types are ignored per the protocol.
        break;
    }
  }

  function endRun(runId, outcome) {
    if (runId) {
      state.endedRuns[runId] = true;
    }
    if (!runId || !state.activeRunId || state.activeRunId === runId) {
      state.activeRunId = null;
    }
    var sess = sessionById(state.currentId);
    if (sess && (!runId || sess.active_run_id === runId || !sess.active_run_id)) {
      sess.active_run_id = null;
    }
    if (outcome && outcome.error) {
      showError(runErrorMessage(outcome.error));
    }
    renderSessions();
    updateComposerState();
    refreshSessionsQuiet();
  }

  /* ---------- REST baseline ---------- */

  function renderBaseline(messages) {
    if (!Array.isArray(messages)) {
      return;
    }
    messages.forEach(function (m) {
      if (!m || typeof m !== 'object') {
        return;
      }
      var parts = Array.isArray(m.content) ? m.content : [];
      if (m.role === 'user') {
        var text = '';
        parts.forEach(function (p) {
          if (p && p.type === 'text' && typeof p.text === 'string') {
            text += p.text;
          }
        });
        if (typeof m.id === 'string' && m.id) {
          upsertUser(m.id, text);
        }
      } else if (m.role === 'assistant') {
        if (typeof m.id !== 'string' || !m.id) {
          return;
        }
        var a = ensureAssistant(typeof m.run_id === 'string' ? m.run_id : '', m.id);
        parts.forEach(function (p) {
          if (!p || typeof p !== 'object') {
            return;
          }
          if (p.type === 'text' && typeof p.text === 'string') {
            a.text += p.text;
          } else if (p.type === 'tool_call') {
            a.toolCalls.push({
              call_id: p.call_id || '',
              name: p.name || '',
              arguments: p.arguments
            });
          }
        });
        renderBodyNow(a);
        renderToolCalls(a);
      } else if (m.role === 'tool') {
        parts.forEach(function (p) {
          if (p && p.type === 'tool_result') {
            upsertToolResult({
              _id: m.id,
              call_id: p.call_id,
              name: p.name,
              status: p.status,
              output: p.output
            });
          }
        });
      }
    });
    maybeScroll(true);
  }

  function openSession(id) {
    if (state.currentId !== id || !sessionById(id)) {
      return;
    }
    state.sessionGen += 1;
    var gen = state.sessionGen;
    closeStream();
    state.usage = null;
    state.lastSeq = 0;
    state.endedRuns = Object.create(null);
    state.activeRunId = null;
    var sess = sessionById(id);
    if (sess && sess.active_run_id) {
      state.activeRunId = sess.active_run_id;
    }
    showError('');
    resetTranscript();
    renderHeader();
    updateUsageInfo();
    updateComposerState();

    api('/v1/sessions/' + encodeURIComponent(id) + '/messages').then(function (data) {
      if (gen !== state.sessionGen || state.currentId !== id) {
        return;
      }
      // Skip if the SSE replay already replaced the baseline.
      if (!state.streamFirstOpen) {
        return;
      }
      renderBaseline(data && data.messages);
      maybeScroll(true);
    }).catch(function (err) {
      if (gen !== state.sessionGen || state.currentId !== id) {
        return;
      }
      if (err && err.code === 'not_found') {
        showError(localizedError(err));
        refreshSessionsQuiet();
        return;
      }
      showError(localizedError(err));
    });

    updateChatEmpty();
    maybeScroll(true);
    openStream(id);
  }

  function selectSession(id) {
    if (!sessionById(id)) {
      return;
    }
    state.currentId = id;
    state.stickToBottom = true;
    var hash = '#' + encodeURIComponent(id);
    if (window.location.hash !== hash) {
      window.history.replaceState(null, '', hash);
    }
    renderSessions();
    openSession(id);
  }

  /* ---------- Sessions ---------- */

  async function refreshSessionsQuiet() {
    try {
      var data = await api('/v1/sessions');
      state.sessions = Array.isArray(data.sessions) ? data.sessions : [];
      if (state.currentId && !sessionById(state.currentId)) {
        state.currentId = state.sessions.length ? state.sessions[0].id : null;
        if (state.currentId) {
          window.history.replaceState(null, '', '#' + encodeURIComponent(state.currentId));
          renderSessions();
          openSession(state.currentId);
          return;
        }
        closeStream();
        resetTranscript();
      }
      renderSessions();
      renderHeader();
      updateChatEmpty();
      updateComposerState();
      updateUsageInfo();
    } catch (err) {
      if (err && err.code === 'unauthorized') {
        showError(localizedError(err));
      }
    }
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
      if (state.currentId) {
        if (window.location.hash !== '#' + encodeURIComponent(state.currentId)) {
          window.history.replaceState(null, '', '#' + encodeURIComponent(state.currentId));
        }
        renderHeader();
        openSession(state.currentId);
      } else {
        renderHeader();
        updateChatEmpty();
        updateComposerState();
      }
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

  /* ---------- Composer ---------- */

  async function sendMessage() {
    if (state.sending || state.activeRunId) {
      return;
    }
    var sessionID = state.currentId;
    if (!sessionID || !sessionById(sessionID)) {
      return;
    }
    var text = els.input.value.trim();
    if (!text) {
      return;
    }
    state.sending = true;
    updateComposerState();
    showError('');
    state.stickToBottom = true;
    try {
      var resp = await api('/v1/sessions/' + encodeURIComponent(sessionID) + '/messages', {
        method: 'POST',
        body: { text: text }
      });
      if (state.currentId !== sessionID) {
        return;
      }
      els.input.value = '';
      if (resp && typeof resp.run_id === 'string' && resp.run_id && !state.endedRuns[resp.run_id]) {
        // The SSE run.started/run.completed events can arrive before this
        // response; never re-activate a run that already ended.
        state.activeRunId = resp.run_id;
        markSessionActive(resp.run_id);
      } else if (resp && typeof resp.message_id === 'string') {
        upsertUser(resp.message_id, text);
      }
      state.sending = false;
      updateComposerState();
    } catch (err) {
      if (err && err.code === 'session_busy') {
        refreshSessionsQuiet();
      }
      showError(localizedError(err));
    } finally {
      state.sending = false;
      updateComposerState();
    }
  }

  /* ---------- Init ---------- */

  function init() {
    els.list = document.getElementById('session-list');
    els.empty = document.getElementById('session-empty');
    els.title = document.getElementById('session-title');
    els.usage = document.getElementById('usage-info');
    els.chat = document.getElementById('chat');
    els.messages = document.getElementById('messages');
    els.chatEmpty = document.getElementById('chat-empty');
    els.error = document.getElementById('error-banner');
    els.runStatus = document.getElementById('run-status');
    els.composer = document.getElementById('composer');
    els.input = document.getElementById('message-input');
    els.sendButton = document.getElementById('send-button');
    els.newButton = document.getElementById('new-session');
    if (!els.list || !els.newButton || !els.chat || !els.composer) {
      return;
    }

    els.newButton.addEventListener('click', createSession);
    els.sendButton.addEventListener('click', sendMessage);
    els.input.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
        e.preventDefault();
        sendMessage();
      }
    });
    els.chat.addEventListener('scroll', function () {
      state.stickToBottom = els.chat.scrollHeight - els.chat.scrollTop - els.chat.clientHeight < 48;
    });
    window.addEventListener('hashchange', function () {
      var id = '';
      try {
        id = decodeURIComponent(window.location.hash.replace(/^#/, ''));
      } catch (e) {
        id = '';
      }
      if (id && sessionById(id) && id !== state.currentId) {
        selectSession(id);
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
