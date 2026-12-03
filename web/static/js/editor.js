// 竹林 Markdown 编辑器（渐进增强）
// 没有这个脚本时，页面上的 <textarea> 照样能写、能提交；脚本加载后把它升级成完整的编辑器：
// 工具栏、快捷键、粘贴 / 拖入 / 选择图片上传、实时预览、全屏、全屏下原文与预览左右对照并同步滚动、草稿自动保存。
// 只有发帖、编辑页会直接加载它；帖子页的评论框等到读者第一次点进输入框才加载，只看帖子的人不用下载。
(() => {
  if (window.ZLEditor) return;

  const MARKED_URL = 'https://cdn.jsdelivr.net/npm/marked@15.0.12/marked.min.js';
  // 升级 marked 版本时必须同步更新哈希，否则浏览器会拒绝加载
  const MARKED_SRI = 'sha384-948ahk4ZmxYVYOc+rxN1H2gM1EJ2Duhp7uHtZ4WSLkV4Vtx5MUqnV+l7u9B+jFv+';
  const MAX_IMAGE_BYTES = 10 * 1024 * 1024;
  const IMAGE_TYPES = ['image/jpeg', 'image/png', 'image/gif', 'image/webp'];
  // 输入框没写 data-upload-url 时（只有静态原型页）不真正上传：图片存在本页内存里，正文里照常写成 /img/xxx，预览时换回 blob 地址
  const localImages = new Map();

  const ICONS = {
    bold: '<path d="M6 12h9a4 4 0 0 1 0 8H7a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1h7a4 4 0 0 1 0 8"/>',
    italic: '<line x1="19" x2="10" y1="4" y2="4"/><line x1="14" x2="5" y1="20" y2="20"/><line x1="15" x2="9" y1="4" y2="20"/>',
    strike: '<path d="M16 4H9a3 3 0 0 0-2.83 4"/><path d="M14 12a4 4 0 0 1 0 8H6"/><line x1="4" x2="20" y1="12" y2="12"/>',
    heading: '<path d="M4 12h8"/><path d="M4 18V6"/><path d="M12 18V6"/><path d="M21 18h-4c0-4 4-3 4-6 0-1.5-2-2.5-4-1"/>',
    quote: '<path d="M16 3a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2 1 1 0 0 1 1 1v1a2 2 0 0 1-2 2 1 1 0 0 0-1 1v2a1 1 0 0 0 1 1 6 6 0 0 0 6-6V5a2 2 0 0 0-2-2z"/><path d="M5 3a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2 1 1 0 0 1 1 1v1a2 2 0 0 1-2 2 1 1 0 0 0-1 1v2a1 1 0 0 0 1 1 6 6 0 0 0 6-6V5a2 2 0 0 0-2-2z"/>',
    code: '<path d="m16 18 6-6-6-6"/><path d="m8 6-6 6 6 6"/>',
    codeblock: '<path d="M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z"/><path d="M14 2v5a1 1 0 0 0 1 1h5"/><path d="M10 12.5 8 15l2 2.5"/><path d="m14 12.5 2 2.5-2 2.5"/>',
    link: '<path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/>',
    image: '<rect width="18" height="18" x="3" y="3" rx="2" ry="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21"/>',
    list: '<path d="M3 5h.01"/><path d="M3 12h.01"/><path d="M3 19h.01"/><path d="M8 5h13"/><path d="M8 12h13"/><path d="M8 19h13"/>',
    olist: '<path d="M11 5h10"/><path d="M11 12h10"/><path d="M11 19h10"/><path d="M4 4h1v5"/><path d="M4 9h2"/><path d="M6.5 20H3.4c0-1 2.6-1.925 2.6-3.5a1.5 1.5 0 0 0-2.6-1.02"/>',
    rule: '<path d="M5 12h14"/>',
    eye: '<path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0"/><circle cx="12" cy="12" r="3"/>',
    split: '<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M12 3v18"/>',
    full: '<path d="M15 3h6v6"/><path d="m21 3-7 7"/><path d="m3 21 7-7"/><path d="M9 21H3v-6"/>',
    exitfull: '<path d="m14 10 7-7"/><path d="M20 10h-6V4"/><path d="m3 21 7-7"/><path d="M4 14h6v6"/>',
  };
  const svg = name => `<svg class="mde-ic" viewBox="0 0 24 24" aria-hidden="true">${ICONS[name]}</svg>`;
  const isMac = /Mac|iPhone|iPad/.test(navigator.platform);
  const mod = isMac ? '⌘' : 'Ctrl';

  // 和服务端渲染保持一致：goldmark 开了硬换行、不输出原始 HTML，只放行 http/https/mailto 链接
  function isSafeURL(href) {
    try { return ['http:', 'https:', 'mailto:'].includes(new URL(href, location.href).protocol); } catch (e) { return false; }
  }
  let markedPromise;
  function loadMarked() {
    if (!markedPromise) {
      markedPromise = new Promise((resolve, reject) => {
        if (window.marked) return resolve(window.marked);
        const s = document.createElement('script');
        s.src = MARKED_URL;
        s.integrity = MARKED_SRI;
        s.crossOrigin = 'anonymous';
        s.onload = () => resolve(window.marked);
        s.onerror = () => { markedPromise = null; reject(new Error('预览组件加载失败，检查网络后再点一次预览')); };
        document.head.append(s);
      }).then(marked => {
        marked.use({
          breaks: true,
          renderer: { html() { return ''; } },
          walkTokens(token) {
            if (token.type !== 'link' && token.type !== 'image') return;
            if (!isSafeURL(token.href)) { token.href = '#'; return; }
            if (token.type === 'image' && localImages.has(token.href)) token.href = localImages.get(token.href);
          },
        });
        return marked;
      });
    }
    return markedPromise;
  }

  const CSS = `
  .mde { border: 1px solid var(--rule); border-radius: 10px; background: var(--surface); position: relative; min-width: 0; max-width: 100%; }
  .mde:focus-within { border-color: var(--moss); box-shadow: 0 0 0 1px var(--moss); }
  .mde-bar { display: flex; align-items: center; gap: 8px; padding: 4px 6px; border-bottom: 1px solid var(--rule); }
  .mde-tools { display: flex; gap: 2px; overflow-x: auto; scrollbar-width: none; min-width: 0; flex: 1; }
  .mde-tools::-webkit-scrollbar { display: none; }
  .mde-views { display: flex; gap: 2px; flex: none; }
  .mde-sep { width: 1px; align-self: stretch; margin: 6px 4px; background: var(--rule); flex: none; }
  .mde button.mde-b { all: unset; box-sizing: border-box; display: inline-flex; align-items: center; justify-content: center; gap: 4px; min-width: 32px; height: 32px; padding: 0 6px; border-radius: 6px; color: var(--ink-2); cursor: pointer; font-size: 13px; flex: none; white-space: nowrap; }
  .mde button.mde-b:hover { background: var(--moss-wash); color: var(--ink); }
  .mde button.mde-b:focus-visible { outline: 2px solid var(--moss); outline-offset: 0; }
  .mde button.mde-b[aria-pressed="true"] { background: var(--moss-wash); color: var(--moss-ink); font-weight: 600; }
  .mde-ic { width: 16px; height: 16px; fill: none; stroke: currentColor; stroke-width: 2; stroke-linecap: round; stroke-linejoin: round; }
  .mde-body { position: relative; }
  .mde textarea.mde-input { display: block; width: 100%; min-height: var(--mde-min, 220px); border: 0; border-radius: 0; outline: 0; box-shadow: none; padding: 14px 16px; background: transparent; color: var(--ink); font: 15px/1.75 var(--mono); resize: none; overflow: hidden; tab-size: 4; }
  .mde-preview { min-height: var(--mde-min, 220px); padding: 14px 18px; overflow-wrap: anywhere; }
  .mde-preview > :first-child { margin-top: 0; }
  .mde-preview .mde-empty { color: var(--ink-3); font-style: italic; }
  .mde[data-mode="preview"] textarea.mde-input { display: none; }
  .mde[data-mode="write"] .mde-preview { display: none; }
  .mde-status { display: flex; justify-content: space-between; align-items: center; gap: 12px; flex-wrap: wrap; padding: 6px 12px; border-top: 1px solid var(--rule); font-size: 12px; color: var(--ink-3); }
  .mde-status .err { color: var(--red); }
  .mde-status .busy { color: var(--moss-ink); }
  .mde-status button { all: unset; cursor: pointer; color: var(--moss-ink); text-decoration: underline; text-underline-offset: 2px; margin-left: 6px; }
  .mde-meta { display: flex; gap: 12px; font-variant-numeric: tabular-nums; }
  .mde-drop { position: absolute; inset: 0; display: grid; place-items: center; border: 2px dashed var(--moss); border-radius: 10px; background: color-mix(in srgb, var(--moss-wash) 85%, transparent); color: var(--moss-ink); font-weight: 600; z-index: 3; pointer-events: none; }
  .mde-compact textarea.mde-input { font-family: var(--font); }
  /* 全屏：铺满窗口；宽屏默认左右对照，原文和预览各自滚动并按比例同步 */
  html.mde-lock, html.mde-lock body { overflow: hidden; }
  .mde.is-full { position: fixed; inset: 0; z-index: 200; border: 0; border-radius: 0; box-shadow: none; display: flex; flex-direction: column;
    padding: env(safe-area-inset-top, 0px) env(safe-area-inset-right, 0px) env(safe-area-inset-bottom, 0px) env(safe-area-inset-left, 0px); background: var(--paper); }
  .mde.is-full .mde-bar { background: var(--surface); padding-inline: max(8px, env(safe-area-inset-left, 0px)); }
  .mde.is-full .mde-body { flex: 1; min-height: 0; display: grid; }
  .mde.is-full textarea.mde-input, .mde.is-full .mde-preview { height: 100%; min-height: 0; overflow: auto; }
  .mde.is-full textarea.mde-input { padding: 24px max(16px, calc((100% - 46rem) / 2)); font-size: 15.5px; }
  .mde.is-full .mde-preview { padding: 24px max(16px, calc((100% - 44rem) / 2)); }
  .mde.is-full[data-mode="split"] .mde-body { grid-template-columns: 1fr 1fr; }
  .mde.is-full[data-mode="split"] textarea.mde-input { padding: 24px 28px; border-right: 1px solid var(--rule); }
  .mde.is-full[data-mode="split"] .mde-preview { padding: 24px 32px; }
  .mde:not(.is-full) [data-act="split"] { display: none; }
  .mde-split-label { display: none; }
  @media (max-width: 767px) {
    .mde.is-full [data-act="split"] { display: none; }
    .mde-b .mde-lbl { display: none; }
  }`;

  function injectCSS() {
    if (document.getElementById('mde-css')) return;
    const st = document.createElement('style');
    st.id = 'mde-css';
    st.textContent = CSS;
    document.head.append(st);
  }

  function button(act, icon, label, title, toggle) {
    return `<button type="button" class="mde-b" data-act="${act}" title="${title}" aria-label="${title}"${toggle ? ' aria-pressed="false"' : ''}>${svg(icon)}${label ? `<span class="mde-lbl">${label}</span>` : ''}</button>`;
  }

  const FULL_TOOLS = [
    ['bold', 'bold', `加粗（${mod}+B）`], ['italic', 'italic', `斜体（${mod}+I）`], ['strike', 'strike', '删除线'], 'sep',
    ['heading', 'heading', '标题'], ['quote', 'quote', '引用'], ['list', 'list', '无序列表'], ['olist', 'olist', '有序列表'], 'sep',
    ['code', 'code', '行内代码'], ['codeblock', 'codeblock', '代码块'], ['link', 'link', `链接（${mod}+K）`], ['image', 'image', '上传图片（也可以直接粘贴或拖进来）'], ['rule', 'rule', '分割线'],
  ];
  const COMPACT_TOOLS = [['bold', 'bold', `加粗（${mod}+B）`], ['link', 'link', `链接（${mod}+K）`], ['code', 'code', '行内代码'], ['quote', 'quote', '引用'], ['image', 'image', '上传图片（也可以直接粘贴或拖进来）']];

  function enhance(ta, opts = {}) {
    if (ta.dataset.mdeReady) return;
    ta.dataset.mdeReady = '1';
    injectCSS();
    const compact = opts.compact ?? ta.dataset.editor === 'compact';
    const tools = (compact ? COMPACT_TOOLS : FULL_TOOLS)
      .map(t => t === 'sep' ? '<span class="mde-sep" aria-hidden="true"></span>' : button(t[0], t[1], '', t[2])).join('');

    const box = document.createElement('div');
    box.className = 'mde' + (compact ? ' mde-compact' : '');
    box.dataset.mode = 'write';
    box.innerHTML = `
      <div class="mde-bar" role="toolbar" aria-label="格式工具">
        <div class="mde-tools">${tools}</div>
        <div class="mde-views">
          ${button('preview', 'eye', '预览', '预览', true)}
          ${button('split', 'split', '对照', '原文和预览左右对照', true)}
          ${button('full', 'full', '', `全屏编辑（Esc 退出）`, true)}
        </div>
      </div>
      <div class="mde-body"><div class="mde-preview prose" aria-live="polite"></div></div>
      <div class="mde-status"><span class="mde-msg"></span><span class="mde-meta"><span class="mde-draft"></span><span class="mde-count"></span></span></div>
      <input type="file" accept="${IMAGE_TYPES.join(',')}" multiple hidden>`;
    ta.before(box);
    box.querySelector('.mde-body').prepend(ta);
    ta.classList.add('mde-input');
    ta.style.setProperty('--mde-min', (compact ? 120 : 260) + 'px');
    box.style.setProperty('--mde-min', (compact ? 120 : 260) + 'px');

    const preview = box.querySelector('.mde-preview');
    const msg = box.querySelector('.mde-msg');
    const count = box.querySelector('.mde-count');
    const draftEl = box.querySelector('.mde-draft');
    const fileInput = box.querySelector('input[type=file]');
    const max = Number(ta.dataset.max) || 0;
    const hint = compact ? '支持 Markdown，可以粘贴或拖入图片' : `支持 Markdown · 粘贴或拖入图片自动上传 · ${mod}+Enter 提交`;
    let mode = 'write', full = false, scrollSource = 'input', syncFrame = 0, previewTimer = 0, lastLength = ta.value.length;
    let uploading = 0, queue = Promise.resolve(), placeholderSeq = 0;

    const setMsg = (text, cls = '') => { msg.className = 'mde-msg ' + cls; msg.textContent = text; };
    setMsg(hint);

    // ---------- 文本编辑：用 execCommand 插入，保留浏览器原生的撤销记录 ----------
    function replaceRange(start, end, text, selStart = start + text.length, selEnd = selStart) {
      ta.focus({ preventScroll: true });
      ta.setSelectionRange(start, end);
      const ok = text ? document.execCommand('insertText', false, text) : start === end || document.execCommand('delete');
      if (!ok) { ta.setRangeText(text, start, end); ta.dispatchEvent(new Event('input', { bubbles: true })); }
      ta.setSelectionRange(selStart, selEnd);
    }
    // 行内格式：包住选区；已经被同样的标记包住时再点一次就去掉
    function wrap(before, after) {
      const { selectionStart: s, selectionEnd: e, value } = ta;
      const sel = value.slice(s, e);
      if (value.slice(s - before.length, s) === before && value.slice(e, e + after.length) === after && value[s - before.length - 1] !== before[0]) {
        replaceRange(s - before.length, e + after.length, sel, s - before.length, e - before.length); return;
      }
      if (sel.length >= before.length + after.length && sel.startsWith(before) && sel.endsWith(after)) {
        const inner = sel.slice(before.length, sel.length - after.length);
        replaceRange(s, e, inner, s, s + inner.length); return;
      }
      replaceRange(s, e, before + sel + after, s + before.length, s + before.length + sel.length);
    }
    // 行首格式：作用于选区覆盖的每一行，全部已有前缀时再点一次就去掉
    function prefixLines(prefix) {
      const { selectionStart: s, selectionEnd: e, value } = ta;
      const ordered = prefix === '1. ';
      const has = line => ordered ? /^\d+\. /.test(line) : line.startsWith(prefix);
      const ls = value.lastIndexOf('\n', s - 1) + 1;
      let le = value.indexOf('\n', e > s && value[e - 1] === '\n' ? e - 1 : e);
      if (le < 0) le = value.length;
      const block = value.slice(ls, le), lines = block.split('\n');
      const filled = lines.filter(l => l.trim());
      const remove = filled.length > 0 && filled.every(has);
      let n = 0;
      const out = lines.map(l => {
        if (!l.trim() && lines.length > 1) return l;
        if (remove) return ordered ? l.replace(/^\d+\. /, '') : l.slice(prefix.length);
        return (ordered ? `${++n}. ` : prefix) + l;
      }).join('\n');
      if (s === e) { const p = Math.max(ls, s + out.length - block.length); replaceRange(ls, le, out, p, p); }
      else replaceRange(ls, le, out, ls, ls + out.length);
    }
    // 块级内容前补足空行：紧贴文字的 --- 会把上一行变成标题
    function blockPrefix(pos) {
      const before = ta.value.slice(0, pos);
      if (!before || before.endsWith('\n\n')) return '';
      return before.endsWith('\n') ? '\n' : '\n\n';
    }
    function codeBlock() {
      const { selectionStart: s, selectionEnd: e } = ta;
      const before = blockPrefix(s) + '```\n', sel = ta.value.slice(s, e);
      replaceRange(s, e, before + sel + '\n```\n', s + before.length, s + before.length + sel.length);
    }
    // 链接：选中的是网址就放进括号、光标停在文字处；否则选中 url 占位，直接粘贴即可
    function link() {
      const { selectionStart: s, selectionEnd: e, value } = ta;
      const sel = value.slice(s, e);
      if (/^https?:\/\/\S+$/.test(sel)) { replaceRange(s, e, `[](${sel})`, s + 1); return; }
      const text = `[${sel}](url)`;
      replaceRange(s, e, text, s + sel.length + 3, s + text.length - 1);
    }
    // 列表里按回车自动接上下一项；空的一项再按回车就结束列表。输入法组字时不处理
    function continueList(ev) {
      const { selectionStart: s, selectionEnd: e, value } = ta;
      if (s !== e) return;
      const ls = value.lastIndexOf('\n', s - 1) + 1;
      const m = value.slice(ls, s).match(/^(\s*)([-*+] |(\d+)\. |> )(.*)$/);
      if (!m) return;
      ev.preventDefault();
      if (!m[4].trim()) { replaceRange(ls, s, m[1]); return; }
      replaceRange(s, s, '\n' + m[1] + (m[3] ? `${Number(m[3]) + 1}. ` : m[2]));
    }

    // ---------- 高度、预览、同步滚动 ----------
    function autoResize(shrink) {
      if (full) { ta.style.height = ''; return; }
      if (!shrink) { if (ta.scrollHeight > ta.clientHeight) ta.style.height = ta.scrollHeight + 'px'; return; }
      const y = window.scrollY;
      ta.style.height = 'auto';
      ta.style.height = ta.scrollHeight + 'px';
      window.scrollTo(0, y);
    }
    async function renderPreview() {
      clearTimeout(previewTimer);
      if (mode === 'write') return;
      if (!ta.value.trim()) { preview.innerHTML = '<p class="mde-empty">开始输入后，这里会显示发布后的样子</p>'; return; }
      if (!window.marked) preview.innerHTML = '<p class="mde-empty">正在加载预览…</p>';
      try {
        const marked = await loadMarked();
        preview.innerHTML = marked.parse(ta.value);
        if (mode === 'split') syncScroll('input', true);
      } catch (err) {
        preview.innerHTML = `<p class="mde-empty">${err.message}</p>`;
      }
    }
    const schedulePreview = () => { if (mode === 'write') return; clearTimeout(previewTimer); previewTimer = setTimeout(renderPreview, 150); };
    // 只让鼠标、键盘所在的一栏带动另一栏，避免两边互相触发；每帧最多算一次。按比例同步，图片多时会有少量偏差
    function syncScroll(from, force) {
      if (mode !== 'split' || (!force && scrollSource !== from) || syncFrame) return;
      syncFrame = requestAnimationFrame(() => {
        syncFrame = 0;
        const src = from === 'input' ? ta : preview, dst = from === 'input' ? preview : ta;
        const maxScroll = src.scrollHeight - src.clientHeight;
        dst.scrollTop = maxScroll > 0 ? src.scrollTop / maxScroll * (dst.scrollHeight - dst.clientHeight) : 0;
      });
    }
    function setMode(next) {
      mode = next;
      box.dataset.mode = next;
      box.querySelector('[data-act="preview"]').setAttribute('aria-pressed', String(next === 'preview'));
      box.querySelector('[data-act="split"]').setAttribute('aria-pressed', String(next === 'split'));
      if (next !== 'write') renderPreview();
      if (next !== 'preview') requestAnimationFrame(() => { autoResize(true); if (next === 'split') { scrollSource = 'input'; syncScroll('input', true); } });
    }
    function setFull(on) {
      full = on;
      box.classList.toggle('is-full', on);
      document.documentElement.classList.toggle('mde-lock', on);
      const b = box.querySelector('[data-act="full"]');
      b.setAttribute('aria-pressed', String(on));
      b.innerHTML = svg(on ? 'exitfull' : 'full');
      b.title = on ? '退出全屏（Esc）' : '全屏编辑（Esc 退出）';
      b.setAttribute('aria-label', b.title);
      // 宽屏进入全屏默认左右对照；退出全屏时对照收起
      if (on && matchMedia('(min-width: 768px)').matches) setMode('split');
      else if (!on && mode === 'split') setMode('write');
      requestAnimationFrame(() => { autoResize(true); ta.focus({ preventScroll: true }); });
    }

    // ---------- 图片：粘贴、拖入、选择文件 ----------
    const uploadURL = ta.dataset.uploadUrl;
    async function uploadImage(file) {
      if (!uploadURL) {
        await new Promise(r => setTimeout(r, 500 + Math.random() * 600));
        const id = Math.random().toString(36).slice(2, 9);
        const ext = (file.type.split('/')[1] || 'png').replace('jpeg', 'jpg');
        const path = `/img/${id}.${ext}`;
        localImages.set(path, URL.createObjectURL(file));
        return path;
      }
      const fd = new FormData();
      fd.append('image', file);
      const res = await fetch(uploadURL, { method: 'POST', body: fd, credentials: 'same-origin' });
      if (res.redirected) throw new Error('登录已过期，请刷新页面重新登录');
      const data = await res.json().catch(() => ({}));
      if (!res.ok || !data.success) throw new Error(data.error || `服务器返回 ${res.status}`);
      return data.url;
    }
    function insertImages(files) {
      const images = [...files].filter(f => f.type.startsWith('image/'));
      if (!images.length) return;
      for (const file of images) {
        if (!IMAGE_TYPES.includes(file.type)) { setMsg('只支持 JPG、PNG、GIF、WebP 图片', 'err'); continue; }
        if (file.size > MAX_IMAGE_BYTES) { setMsg(`「${file.name}」超过 10 MB，压缩后再试`, 'err'); continue; }
        // 每张图先在光标处放一个占位，上传期间可以继续写；按顺序逐张上传，不会同时打满接口
        const ph = `![上传中…(${++placeholderSeq})]()`;
        const { selectionStart: s, selectionEnd: e } = ta;
        // 图片单独成段：紧跟在引用或列表后面会被并进去
        replaceRange(s, e, blockPrefix(s) + ph + '\n');
        uploading++;
        setMsg(`正在上传 ${uploading} 张图片…`, 'busy');
        queue = queue.then(async () => {
          try {
            const url = await uploadImage(file);
            const alt = (file.name || 'image').replace(/\.[^.]+$/, '').replace(/[[\]]/g, '') || '图片';
            replacePlaceholder(ph, `![${alt}](${url})`);
            setMsg(--uploading ? `正在上传 ${uploading} 张图片…` : '图片已上传', uploading ? 'busy' : '');
          } catch (err) {
            replacePlaceholder(ph, '');
            uploading--;
            setMsg('图片上传失败：' + (err.message || '请重试'), 'err');
          }
        });
      }
    }
    // 上传期间用户可能继续输入：替换占位符时保持用户的光标位置；焦点在别处时不抢焦点
    function replacePlaceholder(ph, text) {
      const i = ta.value.indexOf(ph);
      if (i < 0) return;
      const end = i + ph.length;
      if (document.activeElement !== ta) {
        ta.setRangeText(text, i, end, 'preserve');
        ta.dispatchEvent(new Event('input', { bubbles: true }));
        return;
      }
      const shift = p => p >= end ? p + text.length - ph.length : Math.min(p, i + text.length);
      replaceRange(i, end, text, shift(ta.selectionStart), shift(ta.selectionEnd));
    }

    // ---------- 草稿：输入停顿后存到本机，发布后清掉 ----------
    const draftKey = ta.dataset.draft ? 'zl-draft:' + ta.dataset.draft : '';
    let draftTimer = 0;
    const storage = {
      get() { try { return localStorage.getItem(draftKey); } catch (e) { return null; } },
      set(v) { try { v ? localStorage.setItem(draftKey, v) : localStorage.removeItem(draftKey); } catch (e) {} },
    };
    function saveDraft() {
      if (!draftKey) return;
      clearTimeout(draftTimer);
      draftTimer = setTimeout(() => {
        storage.set(ta.value.trim() ? ta.value : '');
        const t = new Date();
        draftEl.textContent = ta.value.trim() ? `草稿已保存 ${String(t.getHours()).padStart(2, '0')}:${String(t.getMinutes()).padStart(2, '0')}` : '';
      }, 600);
    }
    if (draftKey && !ta.value.trim()) {
      const saved = storage.get();
      if (saved) {
        ta.value = saved;
        msg.className = 'mde-msg';
        msg.innerHTML = '已恢复上次没发出去的草稿<button type="button">丢弃</button>';
        msg.querySelector('button').addEventListener('click', () => { ta.value = ''; storage.set(''); ta.dispatchEvent(new Event('input')); setMsg(hint); });
      }
    }
    function updateCount() {
      const n = [...ta.value].length;
      count.textContent = max ? `${n.toLocaleString()} / ${max.toLocaleString()} 字` : `${n.toLocaleString()} 字`;
      count.style.color = max && n > max ? 'var(--red)' : '';
    }

    // ---------- 事件 ----------
    box.querySelector('.mde-bar').addEventListener('click', e => {
      const b = e.target.closest('[data-act]');
      if (!b) return;
      ({
        bold: () => wrap('**', '**'), italic: () => wrap('*', '*'), strike: () => wrap('~~', '~~'), code: () => wrap('`', '`'),
        heading: () => prefixLines('## '), quote: () => prefixLines('> '), list: () => prefixLines('- '), olist: () => prefixLines('1. '),
        codeblock: codeBlock, link, rule: () => { const s = ta.selectionStart; replaceRange(s, s, blockPrefix(s) + '---\n\n'); },
        image: () => fileInput.click(),
        preview: () => setMode(mode === 'preview' ? 'write' : 'preview'),
        split: () => setMode(mode === 'split' ? 'write' : 'split'),
        full: () => setFull(!full),
      })[b.dataset.act]();
    });
    fileInput.addEventListener('change', () => { insertImages(fileInput.files); fileInput.value = ''; });
    ta.addEventListener('input', () => {
      const len = ta.value.length;
      autoResize(len < lastLength);
      lastLength = len;
      updateCount();
      schedulePreview();
      syncScroll('input');
      saveDraft();
    });
    ta.addEventListener('keydown', e => {
      scrollSource = 'input';
      const cmd = (e.metaKey || e.ctrlKey) && !e.altKey;
      const k = e.key.toLowerCase();
      if (cmd && !e.shiftKey && k === 'b') { e.preventDefault(); wrap('**', '**'); }
      else if (cmd && !e.shiftKey && k === 'i') { e.preventDefault(); wrap('*', '*'); }
      else if (cmd && !e.shiftKey && k === 'k') { e.preventDefault(); link(); }
      else if (cmd && k === 'enter') { e.preventDefault(); ta.form && ta.form.requestSubmit(); }
      else if (e.key === 'Escape' && full) { e.preventDefault(); setFull(false); }
      else if (e.key === 'Enter' && !e.shiftKey && !cmd && !e.isComposing && e.keyCode !== 229) continueList(e);
    });
    box.addEventListener('keydown', e => { if (e.key === 'Escape' && full) { e.preventDefault(); setFull(false); } });
    // 只有纯图片（如截图）才上传；Office 复制表格、文字时会附带一张整体截图，有文字时按文字粘贴
    ta.addEventListener('paste', e => {
      const data = e.clipboardData;
      if (!data || data.types.includes('text/plain')) return;
      if ([...data.files].some(f => f.type.startsWith('image/'))) { e.preventDefault(); insertImages(data.files); }
    });
    let dragDepth = 0, dropEl = null;
    const hasFiles = e => [...(e.dataTransfer?.types || [])].includes('Files');
    box.addEventListener('dragenter', e => {
      if (!hasFiles(e)) return;
      e.preventDefault();
      if (dragDepth++ === 0) { dropEl = document.createElement('div'); dropEl.className = 'mde-drop'; dropEl.textContent = '松开上传图片'; box.append(dropEl); }
    });
    box.addEventListener('dragover', e => { if (hasFiles(e)) e.preventDefault(); });
    const endDrag = () => { dragDepth = 0; dropEl?.remove(); dropEl = null; };
    box.addEventListener('dragleave', () => { if (--dragDepth <= 0) endDrag(); });
    box.addEventListener('drop', e => { if (!hasFiles(e)) return; e.preventDefault(); endDrag(); insertImages(e.dataTransfer.files); });
    ['mouseenter', 'touchstart', 'focus'].forEach(t => {
      ta.addEventListener(t, () => { scrollSource = 'input'; }, { passive: true });
      preview.addEventListener(t, () => { scrollSource = 'preview'; }, { passive: true });
    });
    ta.addEventListener('scroll', () => syncScroll('input'), { passive: true });
    preview.addEventListener('scroll', () => syncScroll('preview'), { passive: true });
    if (ta.form) ta.form.addEventListener('submit', e => {
      if (uploading) { e.preventDefault(); e.stopImmediatePropagation(); setMsg('图片还在上传，传完再提交', 'err'); return; }
      if (draftKey) storage.set('');
      if (full) setFull(false);
    }, true);

    updateCount();
    autoResize(true);
    // 预览组件在空闲时提前加载，第一次点预览不用等
    (window.requestIdleCallback || setTimeout)(() => loadMarked().catch(() => {}));
    return { setFull, setMode };
  }

  window.ZLEditor = { enhance };
  document.querySelectorAll('textarea[data-editor]').forEach(ta => enhance(ta));
})();
