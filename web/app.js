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
    runOutcomes: Object.create(null),
    attentionRuns: Object.create(null),
    approvals: Object.create(null),
    cancelling: false,
    reconnectNotice: false,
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
    approval_not_found: 'این درخواست تأیید پیدا نشد یا قبلاً پاسخ داده شده است.',
    approval_expired: 'این درخواست تأیید دیگر معتبر نیست.',
    session_scope_forbidden: 'اجازهٔ گفتگو برای این ابزار مجاز نیست و باید یک‌بار اجازه داد.',
    reconnecting: 'ارتباط با سرور قطع شد. تلاش برای اتصال دوباره…',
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
    'approval.requested',
    'approval.resolved',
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
    state.reconnectNotice = false;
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
    els.chatEmpty.hidden = els.messages.childElementCount !== 0;
  }

  function updateComposerState() {
    var hasSession = !!sessionById(state.currentId);
    els.composer.hidden = !hasSession;
    var busy = !!state.activeRunId || state.sending;
    var disabled = !hasSession || busy;
    els.input.disabled = disabled;
    els.sendButton.disabled = disabled;
    els.cancelButton.disabled = !hasSession || !state.activeRunId || state.cancelling;
    els.cancelButton.textContent = state.cancelling ? 'در حال لغو…' : 'لغو اجرا';
    els.runStatus.hidden = !(hasSession && busy);
    if (hasSession && busy) {
      if (state.cancelling) {
        els.runStatus.textContent = 'در حال لغو اجرا…';
      } else {
        els.runStatus.textContent = state.sending && !state.activeRunId ? 'در حال ارسال…' : 'یارکار در حال پاسخ است…';
      }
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

  var LATIN_RUN = /[A-Za-z0-9][A-Za-z0-9._\/\\:@#%+\-=~,]*(?:[ \t]+[A-Za-z0-9._\/\\:@#%+\-=~,]+)*/g;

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

  /* ---------- Diff rendering (safe text only) ---------- */

  function diffLineClass(line) {
    if (line.indexOf('+++') === 0 || line.indexOf('---') === 0) {
      return 'diff-line diff-meta';
    }
    if (line.indexOf('@@') === 0) {
      return 'diff-line diff-hunk';
    }
    if (line.charAt(0) === '+') {
      return 'diff-line diff-add';
    }
    if (line.charAt(0) === '-') {
      return 'diff-line diff-del';
    }
    return 'diff-line diff-ctx';
  }

  function renderDiffInto(text, preEl) {
    preEl.textContent = '';
    var lines = String(text).replace(/\r\n?/g, '\n').split('\n');
    lines.forEach(function (line) {
      preEl.appendChild(el('span', diffLineClass(line), line));
    });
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
    if (msg.diffEl) {
      if (r.diff) {
        msg.diffEl.hidden = false;
        renderDiffInto(r.diff, msg.diffEl);
      } else {
        msg.diffEl.hidden = true;
        msg.diffEl.textContent = '';
      }
    }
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
    var diffPre = document.createElement('pre');
    diffPre.className = 'tool-diff';
    diffPre.dir = 'ltr';
    diffPre.hidden = true;
    details.appendChild(diffPre);
    article.appendChild(details);
    msg.element = article;
    msg.nameEl = name;
    msg.statusEl = status;
    msg.outputEl = pre;
    msg.diffEl = diffPre;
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
      truncated: !!data.truncated,
      diff: typeof data.diff === 'string' ? data.diff : ''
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

  function appendRunNote(text) {
    var note = el('div', 'run-note muted', text);
    els.messages.appendChild(note);
    updateChatEmpty();
    maybeScroll(false);
  }

  /* ---------- Approval cards ---------- */

  var PERMISSION_TEXT = {
    write: 'نوشتن فایل',
    execute: 'اجرای دستور',
    dangerous: 'عملیات خطرناک'
  };

  function permissionText(permission) {
    return PERMISSION_TEXT[permission] || permission || 'نیاز به تأیید';
  }

  function permissionClass(permission) {
    if (permission === 'execute' || permission === 'dangerous') {
      return 'perm-' + permission;
    }
    return 'perm-write';
  }

  function approvalScopeText(scope) {
    return scope === 'session' ? 'برای این گفتگو' : 'یک‌بار';
  }

  function isDangerousApproval(approval) {
    return !!approval && approval.permission_class === 'dangerous';
  }

  function allowsSessionScope(approval) {
    if (!approval || isDangerousApproval(approval)) {
      return false;
    }
    return approval.permission_class === 'write' || approval.permission_class === 'execute';
  }

  function updateApprovalElement(msg) {
    var a = msg.approval;
    if (!msg.element || !a) {
      return;
    }
    var pending = a.status === 'pending';
    msg.element.classList.toggle('approval-pending', pending);
    msg.element.classList.toggle('approval-resolved', a.status === 'resolved');
    msg.element.classList.toggle('approval-expired', a.status === 'expired');
    msg.actionsEl.hidden = !pending;
    msg.allowBtn.disabled = !pending || !!a.submitting;
    msg.denyBtn.disabled = !pending || !!a.submitting;
    if (msg.sessionBtn) {
      msg.sessionBtn.disabled = !pending || !!a.submitting || !!a.sessionForbidden;
    }
    var text = '';
    if (a.status === 'resolved') {
      if (a.decision === 'allow') {
        text = 'اجازه داده شد (' + approvalScopeText(a.scope) + ').';
      } else if (a.by === 'system') {
        text = 'به‌طور خودکار رد شد (اجرا لغو شد).';
      } else {
        text = 'رد شد.';
      }
    } else if (a.status === 'expired') {
      text = a.errorText || 'این درخواست تأیید دیگر معتبر نیست.';
    } else if (a.submitting) {
      text = 'در حال ثبت پاسخ…';
    } else if (a.submitError) {
      text = a.submitError;
    }
    msg.resultEl.textContent = text;
    msg.resultEl.hidden = !text;
    msg.resultEl.classList.toggle('approval-error', !!(a.submitError || a.status === 'expired'));
  }

  function buildApprovalMessage(approval) {
    var msg = {
      id: 'approval:' + approval.approval_id,
      role: 'approval',
      approval: approval,
      element: null
    };
    var article = el('article', 'msg msg-approval');
    var head = el('div', 'approval-head');
    head.appendChild(el('span', 'approval-title', 'درخواست تأیید'));
    var tool = el('code', 'approval-tool', approval.tool || '');
    tool.dir = 'ltr';
    head.appendChild(tool);
    head.appendChild(el('span', 'approval-permission ' + permissionClass(approval.permission_class), permissionText(approval.permission_class)));
    article.appendChild(head);

    if (isDangerousApproval(approval)) {
      var danger = el('p', 'approval-danger', 'هشدار: این عملیات خطرناک است. فقط می‌توان یک‌بار اجازه داد و «اجازه برای این گفتگو» برای آن ممکن نیست.');
      danger.setAttribute('role', 'note');
      article.appendChild(danger);
      article.classList.add('approval-danger-card');
    }

    if (approval.summary) {
      var summary = el('p', 'approval-summary', approval.summary);
      summary.dir = 'auto';
      article.appendChild(summary);
    }

    var preview = approval.preview || {};
    if (typeof preview.text === 'string' && preview.text !== '') {
      var previewEl = el('div', 'approval-preview');
      if (preview.kind === 'diff') {
        previewEl.appendChild(el('div', 'approval-preview-label', 'تغییرات پیشنهادی'));
        var diffPre = document.createElement('pre');
        diffPre.className = 'tool-diff';
        diffPre.dir = 'ltr';
        renderDiffInto(preview.text, diffPre);
        previewEl.appendChild(diffPre);
      } else if (preview.kind === 'command') {
        previewEl.appendChild(el('div', 'approval-preview-label', 'دستور برای اجرا'));
        var cmd = el('pre', 'approval-code', preview.text);
        cmd.dir = 'ltr';
        previewEl.appendChild(cmd);
      } else {
        previewEl.appendChild(el('div', 'approval-preview-label', preview.kind === 'path' ? 'مسیر' : 'پیش‌نمایش'));
        var path = el('pre', 'approval-code', preview.text);
        path.dir = 'ltr';
        previewEl.appendChild(path);
      }
      article.appendChild(previewEl);
    }

    var actions = el('div', 'approval-actions');
    var allowBtn = el('button', 'button primary', 'اجازه (یک‌بار)');
    allowBtn.type = 'button';
    var sessionBtn = null;
    if (allowsSessionScope(approval)) {
      sessionBtn = el('button', 'button allow-session', 'اجازه برای این گفتگو');
      sessionBtn.type = 'button';
      sessionBtn.addEventListener('click', function () {
        answerApproval(msg, 'allow', 'session');
      });
    }
    var denyBtn = el('button', 'button danger', 'رد کردن');
    denyBtn.type = 'button';
    allowBtn.addEventListener('click', function () {
      answerApproval(msg, 'allow', 'once');
    });
    denyBtn.addEventListener('click', function () {
      answerApproval(msg, 'deny', 'once');
    });
    actions.appendChild(allowBtn);
    if (sessionBtn) {
      actions.appendChild(sessionBtn);
    }
    actions.appendChild(denyBtn);
    article.appendChild(actions);

    var result = el('div', 'approval-result muted');
    result.hidden = true;
    article.appendChild(result);

    msg.element = article;
    msg.actionsEl = actions;
    msg.allowBtn = allowBtn;
    msg.sessionBtn = sessionBtn;
    msg.denyBtn = denyBtn;
    msg.resultEl = result;
    updateApprovalElement(msg);
    appendMessage(msg);
    maybeScroll(false);
  }

  async function answerApproval(msg, decision, scope) {
    var a = msg.approval;
    if (!a || a.status !== 'pending' || a.submitting) {
      return;
    }
    if (scope === 'session' && !allowsSessionScope(a)) {
      scope = 'once';
    }
    var sessionID = state.currentId;
    if (!sessionID || !sessionById(sessionID)) {
      return;
    }
    a.submitting = true;
    a.submitError = '';
    updateApprovalElement(msg);
    try {
      var resp = await api('/v1/sessions/' + encodeURIComponent(sessionID) + '/approvals/' + encodeURIComponent(a.approval_id), {
        method: 'POST',
        body: { decision: decision, scope: scope }
      });
      a.submitting = false;
      if (a.status === 'pending') {
        a.status = 'resolved';
        a.decision = resp && resp.decision ? resp.decision : decision;
        a.scope = resp && resp.scope ? resp.scope : scope;
        a.by = 'user';
      }
      showError('');
      updateApprovalElement(msg);
    } catch (err) {
      a.submitting = false;
      if (err && (err.code === 'approval_not_found' || err.code === 'approval_expired')) {
        a.status = 'expired';
        a.errorText = localizedError(err);
      } else if (err && err.code === 'session_scope_forbidden') {
        a.sessionForbidden = true;
        a.submitError = localizedError(err);
      }
      showError(localizedError(err));
      updateApprovalElement(msg);
    }
  }

  async function cancelRun() {
    if (!state.activeRunId || state.cancelling) {
      return;
    }
    var sessionID = state.currentId;
    if (!sessionID) {
      return;
    }
    state.cancelling = true;
    updateComposerState();
    try {
      await api('/v1/sessions/' + encodeURIComponent(sessionID) + '/cancel', { method: 'POST', body: {} });
      // The stream emits run.cancelled once in-flight work stops.
    } catch (err) {
      state.cancelling = false;
      updateComposerState();
      showError(localizedError(err));
    }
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
      if (state.reconnectNotice) {
        state.reconnectNotice = false;
        showError('');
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
      } else {
        showError(ERROR_TEXT.reconnecting);
        state.reconnectNotice = true;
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
          if (state.sending) {
            state.attentionRuns[data.run_id] = true;
          }
          state.cancelling = false;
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

      case 'approval.requested':
        if (typeof data.approval_id === 'string' && data.approval_id) {
          var existing = state.msgByID['approval:' + data.approval_id];
          if (existing && existing.approval) {
            existing.approval.tool = data.tool || '';
            existing.approval.permission_class = data.permission_class || '';
            existing.approval.summary = data.summary || '';
            existing.approval.preview = data.preview || {};
            updateApprovalElement(existing);
          } else {
            var approval = {
              approval_id: data.approval_id,
              call_id: data.call_id || '',
              run_id: data.run_id || '',
              tool: data.tool || '',
              permission_class: data.permission_class || '',
              summary: data.summary || '',
              preview: data.preview && typeof data.preview === 'object' ? data.preview : {},
              status: 'pending',
              submitting: false
            };
            state.approvals[data.approval_id] = approval;
            buildApprovalMessage(approval);
          }
        }
        break;

      case 'approval.resolved':
        if (typeof data.approval_id === 'string' && data.approval_id) {
          var resolvedMsg = state.msgByID['approval:' + data.approval_id];
          if (!resolvedMsg) {
            var resolvedApproval = {
              approval_id: data.approval_id,
              run_id: data.run_id || '',
              tool: '',
              permission_class: '',
              summary: '',
              preview: {},
              status: 'resolved',
              submitting: false
            };
            state.approvals[data.approval_id] = resolvedApproval;
            buildApprovalMessage(resolvedApproval);
            resolvedMsg = state.msgByID['approval:' + data.approval_id];
          }
          if (resolvedMsg && resolvedMsg.approval) {
            var ra = resolvedMsg.approval;
            ra.status = 'resolved';
            ra.decision = data.decision === 'allow' ? 'allow' : 'deny';
            ra.scope = data.scope === 'session' ? 'session' : 'once';
            ra.by = data.by === 'system' ? 'system' : 'user';
            ra.submitting = false;
            updateApprovalElement(resolvedMsg);
            maybeScroll(false);
          }
        }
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
      state.runOutcomes[runId] = outcome || {};
    }
    var ownsActive = !state.activeRunId || state.activeRunId === runId;
    if (!ownsActive) {
      return;
    }
    var wasActive = !!state.activeRunId && state.activeRunId === runId;
    var showCancelNote = outcome && outcome.cancelled && (wasActive || !!state.cancelling);
    state.activeRunId = null;
    state.cancelling = false;
    var sess = sessionById(state.currentId);
    if (sess && (!runId || sess.active_run_id === runId || !sess.active_run_id)) {
      sess.active_run_id = null;
    }
    if (outcome && outcome.error && state.attentionRuns[runId]) {
      showError(runErrorMessage(outcome.error));
    }
    if (showCancelNote) {
      appendRunNote('اجرا لغو شد.');
    }
    renderSessions();
    updateComposerState();
    if (wasActive || state.attentionRuns[runId]) {
      refreshSessionsQuiet();
    }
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
    state.runOutcomes = Object.create(null);
    state.attentionRuns = Object.create(null);
    state.approvals = Object.create(null);
    state.cancelling = false;
    state.reconnectNotice = false;
    state.activeRunId = null;
    var sess = sessionById(id);
    if (sess && sess.active_run_id) {
      state.activeRunId = sess.active_run_id;
      state.attentionRuns[sess.active_run_id] = true;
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
      if (resp && typeof resp.run_id === 'string' && resp.run_id) {
        state.attentionRuns[resp.run_id] = true;
        if (state.endedRuns[resp.run_id]) {
          // The run finished before this 202 response arrived; surface its
          // error/success state instead of re-locking the composer.
          var done = state.runOutcomes[resp.run_id];
          if (done && done.error) {
            showError(runErrorMessage(done.error));
          }
        } else {
          state.activeRunId = resp.run_id;
          markSessionActive(resp.run_id);
        }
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
    els.cancelButton = document.getElementById('cancel-button');
    els.newButton = document.getElementById('new-session');
    if (!els.list || !els.newButton || !els.chat || !els.composer) {
      return;
    }

    els.newButton.addEventListener('click', createSession);
    els.sendButton.addEventListener('click', sendMessage);
    els.cancelButton.addEventListener('click', cancelRun);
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
