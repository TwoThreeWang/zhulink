// 竹林前端公共脚本：不依赖任何框架。页面不开 JS 也能读、能跳转、能提交表单，这里只做增强。
// 和服务端的约定沿用原来的 HTMX 协议：请求带 HX-Request 头；响应里的 HX-Redirect / HX-Refresh 照办，
// 403/429 等返回的一句纯文本说明用提示条显示
(() => {
  const root = document.documentElement;
  const $ = (s, el = document) => el.querySelector(s);
  const $$ = (s, el = document) => [...el.querySelectorAll(s)];
  const on = (el, ev, fn, opt) => el && el.addEventListener(ev, fn, opt);
  const store = {
    get(k) { try { return localStorage.getItem(k); } catch (e) { return null; } },
    set(k, v) { try { localStorage.setItem(k, v); } catch (e) {} },
  };

  // ---------- 提示条 ----------
  const toastEl = $('#toast');
  let toastTimer;
  function toast(msg, isErr) {
    if (!toastEl) return;
    toastEl.textContent = msg;
    toastEl.classList.toggle('err', !!isErr);
    toastEl.classList.add('show');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => toastEl.classList.remove('show'), 2600);
  }
  window.zlToast = toast;

  // ---------- 请求：带上 HX-Request，处理跳转、刷新和错误提示 ----------
  async function api(url, opts = {}) {
    let res;
    try {
      res = await fetch(url, { credentials: 'same-origin', ...opts, headers: { 'HX-Request': 'true', 'HX-Current-URL': location.href, ...(opts.headers || {}) } });
    } catch (e) {
      toast('网络连接失败，请稍后再试', true);
      return null;
    }
    const redirect = res.headers.get('HX-Redirect');
    if (redirect) { location.href = redirect; return null; }
    if (res.headers.get('HX-Refresh') === 'true') { location.reload(); return null; }
    if (!res.ok) {
      const type = res.headers.get('Content-Type') || '';
      let msg = res.status === 429 ? '操作太频繁，请稍后再试' : '操作失败，请稍后再试';
      if (type.startsWith('text/plain')) {
        const t = (await res.text()).trim();
        if (t && t.length < 100) msg = t;
      } else if (type.includes('json')) {
        const j = await res.json().catch(() => ({}));
        if (j.error) msg = j.error;
      }
      toast(msg, true);
      return null;
    }
    return res;
  }
  const form = obj => { const f = new FormData(); Object.entries(obj).forEach(([k, v]) => f.append(k, v)); return f; };

  // ---------- 深浅色：没手动选过时跟随系统（<head> 里的小脚本已在绘制前设好） ----------
  $$('[data-theme-toggle]').forEach(b => on(b, 'click', () => {
    const dark = root.getAttribute('data-theme') === 'dark' || (!root.hasAttribute('data-theme') && matchMedia('(prefers-color-scheme: dark)').matches);
    root.setAttribute('data-theme', dark ? 'light' : 'dark');
    store.set('zl-theme', dark ? 'light' : 'dark');
  }));

  // 下拉菜单、分享菜单：点外面收起
  on(document, 'click', e => { $$('details.menu[open], details.share[open]').forEach(d => { if (!d.contains(e.target)) d.open = false; }); });

  // ---------- 上次来过之后的新帖：只用本地存储，不需要登录 ----------
  const rowsWithTime = $$('[data-ts]');
  if (rowsWithTime.length) {
    const now = Date.now();
    const last = Number(store.get('zl-last-visit')) || now - 24 * 3600e3;
    let fresh = 0;
    rowsWithTime.forEach(li => {
      if (Number(li.dataset.ts) * 1000 > last) { const t = $('.tag-new', li); if (t) { t.hidden = false; fresh++; } }
    });
    const since = $('.since');
    if (since && fresh) { $('b', since).textContent = fresh; since.hidden = false; }
    on(window, 'pagehide', () => store.set('zl-last-visit', String(now)));
  }

  // ---------- 投票：先在界面上生效，再以服务端返回的票数为准 ----------
  on(document, 'click', async e => {
    const b = e.target.closest('[data-vote]');
    if (!b) return;
    e.preventDefault();
    if (b.getAttribute('aria-pressed') === 'true' || b.dataset.busy) return;
    const n = $('.n', b);
    const before = n ? n.textContent : '';
    b.dataset.busy = '1';
    b.setAttribute('aria-pressed', 'true');
    if (n) n.textContent = Number(before) + 1;
    const res = await api(`/vote/${b.dataset.vote}/${b.dataset.id}${b.dataset.dir === 'down' ? '/down' : ''}`, { method: 'POST' });
    delete b.dataset.busy;
    if (!res) { b.setAttribute('aria-pressed', 'false'); if (n) n.textContent = before; return; }
    const count = (await res.text()).trim();
    if (n && /^\d+$/.test(count)) n.textContent = count;
  });

  // ---------- 收藏 ----------
  $$('[data-bookmark]').forEach(b => on(b, 'click', async () => {
    const res = await api(`/bookmark/${b.dataset.bookmark}`, { method: 'POST' });
    if (!res) return;
    const data = await res.json();
    b.setAttribute('aria-pressed', String(data.bookmarked));
    $('span', b).textContent = (data.bookmarked ? '已收藏 ' : '收藏 ') + data.count;
  }));

  // ---------- 复制标题和链接 ----------
  $$('[data-copy]').forEach(b => on(b, 'click', () => {
    const text = [b.dataset.title, b.dataset.url || location.href].filter(Boolean).join('\n');
    const done = () => toast('已复制到剪贴板');
    if (navigator.clipboard) navigator.clipboard.writeText(text).then(done, () => fallbackCopy(text, done));
    else fallbackCopy(text, done);
    const d = b.closest('details'); if (d) d.open = false;
  }));
  function fallbackCopy(text, done) {
    const t = document.createElement('textarea');
    t.value = text; t.style.position = 'fixed'; t.style.opacity = '0';
    document.body.append(t); t.select();
    try { document.execCommand('copy'); done(); } catch (e) {}
    t.remove();
  }

  // ---------- 举报：用页面里的对话框填写原因 ----------
  const reportDialog = $('#report-dialog');
  if (reportDialog) {
    const reason = $('textarea', reportDialog);
    $$('[data-report]').forEach(b => on(b, 'click', () => {
      reportDialog.dataset.target = `/report/${b.dataset.report}/${b.dataset.id}`;
      reason.value = '';
      reportDialog.showModal();
      reason.focus();
    }));
    on($('form', reportDialog), 'submit', async e => {
      e.preventDefault();
      if (e.submitter && e.submitter.value === 'cancel') { reportDialog.close(); return; }
      if (!reason.value.trim()) { reason.focus(); return; }
      const res = await api(reportDialog.dataset.target, { method: 'POST', body: form({ reason: reason.value.trim() }) });
      reportDialog.close();
      if (res) toast('举报已提交，管理员会尽快处理');
    });
  }

  // ---------- 删除：作者删自己的帖子和评论，管理员删任何内容 ----------
  on(document, 'click', async e => {
    const b = e.target.closest('[data-delete]');
    if (!b) return;
    if (!confirm(b.dataset.confirm || '确定要删除吗？')) return;
    const res = await api(b.dataset.delete, { method: 'DELETE' });
    if (!res) return;
    const item = b.closest('[data-remove-on-delete]');
    if (item) {
      // 评论是软删除：内容换成占位文字
      const body = $('.c-body', item);
      if (body) body.innerHTML = `<p class="note">${b.dataset.placeholder || '该评论已删除。'}</p>`;
      $$('[data-delete]', item).forEach(x => x.remove());
    } else if (b.dataset.after) {
      location.href = b.dataset.after;
    }
  });

  // ---------- 管理：置顶、移动节点、处罚用户、处理举报 ----------
  $$('[data-admin-top]').forEach(b => on(b, 'click', async () => {
    const res = await api(`/admin/post/${b.dataset.adminTop}/top`, { method: 'POST' });
    if (res) { b.textContent = (await res.text()).trim() || b.textContent; toast('已更新'); }
  }));
  $$('[data-admin-move]').forEach(sel => on(sel, 'change', async () => {
    if (!sel.value) return;
    if (!confirm(`确定把这篇帖子移动到「${sel.selectedOptions[0].textContent.trim()}」吗？`)) { sel.value = ''; return; }
    await api(`/admin/post/${sel.dataset.adminMove}/move`, { method: 'POST', body: form({ node_id: sel.value }) });
  }));
  $$('form[data-punish]').forEach(f => on(f, 'submit', async e => {
    e.preventDefault();
    const status = $('[name=status]', f).value;
    const label = $('[name=status]', f).selectedOptions[0].textContent.trim();
    if (!confirm(`确定要对这个用户执行「${label}」吗？`)) return;
    await api(`/admin/user/${f.dataset.punish}/punish`, { method: 'POST', body: new FormData(f) });
    if (status === '0') toast('已解除');
  }));
  $$('[data-resolve-report]').forEach(b => on(b, 'click', async () => {
    if (!confirm('确定把这条举报标记为已处理吗？')) return;
    const res = await api(`/admin/reports/${b.dataset.resolveReport}`, { method: 'DELETE' });
    if (!res) return;
    const card = b.closest('.report');
    card.classList.add('done');
    b.replaceWith(Object.assign(document.createElement('span'), { className: 'note', textContent: '已处理' }));
  }));

  // ---------- 消息：点开未读的自动标为已读；单条标记、删除 ----------
  const markRead = async li => {
    if (!li.classList.contains('unread')) return;
    li.classList.remove('unread');
    $$('.mark-read', li).forEach(x => x.remove());
    await api(`/notifications/${li.dataset.noteId}/read`, { method: 'POST' });
  };
  $$('.notes li[data-note-id]').forEach(li => {
    on(li, 'click', e => { if (!e.target.closest('[data-note-delete]')) markRead(li); });
    on($('[data-note-delete]', li), 'click', async e => {
      e.stopPropagation();
      if (await api(`/notifications/${li.dataset.noteId}`, { method: 'DELETE' })) li.remove();
    });
  });

  // ---------- 签到 ----------
  $$('[data-checkin]').forEach(b => on(b, 'click', async () => {
    b.disabled = true;
    const res = await api('/dashboard/checkin', { method: 'POST' });
    const out = $('[data-checkin-msg]');
    if (!res) { b.disabled = false; return; }
    const data = await res.json();
    b.textContent = '今天已签到';
    if (out) { out.hidden = false; out.textContent = data.message; }
    const pts = $('[data-points]');
    if (pts && data.success && data.totalPoints) pts.textContent = Number(pts.textContent) + data.totalPoints;
  }));

  // ---------- 图片查看：点击正文图片放大 ----------
  const viewer = $('#viewer');
  if (viewer) {
    const img = $('img', viewer);
    $$('.article-content img').forEach(el => on(el, 'click', () => {
      if (el.closest('a')) return;
      img.src = el.currentSrc || el.src;
      img.alt = el.alt;
      viewer.showModal();
    }));
    on(viewer, 'click', () => viewer.close());
    on(viewer, 'close', () => { img.removeAttribute('src'); });
  }

  // ---------- 目录：当前小节高亮；点击平滑滚动并更新地址栏；手机端底部抽屉 ----------
  const tocLinks = $$('[data-toc-link]');
  if (tocLinks.length) {
    const ids = [...new Set(tocLinks.map(a => a.dataset.tocId))];
    const headings = ids.map(id => document.getElementById(id)).filter(Boolean);
    const reduceMotion = matchMedia('(prefers-reduced-motion: reduce)');
    const ACTIVE_LINE = 0.3; // 标题越过视口上方 30% 这条线即视为进入该小节
    const sheet = $('#toc-sheet');
    let current = null, lockUntil = 0;
    const reveal = list => {
      const a = list && $('[aria-current="true"]', list);
      if (!a || list.scrollHeight <= list.clientHeight) return;
      const top = a.offsetTop - list.offsetTop;
      if (top < list.scrollTop || top + a.offsetHeight > list.scrollTop + list.clientHeight) list.scrollTop = top - list.clientHeight / 3;
    };
    const setActive = id => {
      if (id === current) return;
      current = id;
      tocLinks.forEach(a => { if (a.dataset.tocId === id) a.setAttribute('aria-current', 'true'); else a.removeAttribute('aria-current'); });
      $$('[data-toc-scroll]').forEach(reveal);
    };
    const update = () => {
      if (Date.now() < lockUntil) return;
      const line = innerHeight * ACTIVE_LINE;
      let active = null;
      for (const h of headings) { if (h.getBoundingClientRect().top <= line) active = h.id; else break; }
      setActive(active);
    };
    if (headings.length && 'IntersectionObserver' in window) {
      const io = new IntersectionObserver(update, { rootMargin: `0px 0px -${(1 - ACTIVE_LINE) * 100}% 0px` });
      headings.forEach(h => io.observe(h));
    }
    tocLinks.forEach(a => on(a, 'click', e => {
      const target = document.getElementById(a.dataset.tocId);
      if (!target) return;
      e.preventDefault();
      if (sheet && sheet.open) sheet.close();
      setActive(target.id);
      lockUntil = Date.now() + 1000;
      const smooth = !reduceMotion.matches;
      target.scrollIntoView({ behavior: smooth ? 'smooth' : 'auto', block: 'start' });
      history.replaceState(null, '', a.getAttribute('href'));
      const unlock = () => { lockUntil = 0; update(); };
      if (smooth && 'onscrollend' in window) on(window, 'scrollend', unlock, { once: true });
      else setTimeout(unlock, smooth ? 1000 : 0);
    }));
    const fab = $('.toc-fab');
    if (fab && sheet) {
      on(fab, 'click', () => { sheet.showModal(); reveal($('[data-toc-scroll]', sheet)); });
      on($('[data-close]', sheet), 'click', () => sheet.close());
      on(sheet, 'click', e => { if (e.target === sheet) sheet.close(); });
    }
    update();
  }

  // ---------- 回到顶部、目录按钮：往下滚一段后出现 ----------
  const floating = $$('.to-top, .toc-fab');
  if (floating.length) {
    let ticking = false;
    const sync = () => { ticking = false; const s = scrollY > 300; floating.forEach(b => b.classList.toggle('shown', s)); };
    on(window, 'scroll', () => { if (!ticking) { ticking = true; requestAnimationFrame(sync); } }, { passive: true });
    on($('.to-top'), 'click', () => scrollTo({ top: 0, behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' }));
    sync();
  }

  // ---------- 页面过渡：被点的标题和详情页 h1 共用一个过渡名 ----------
  on(document, 'click', e => { const a = e.target.closest('a[data-title]'); if (a) a.style.viewTransitionName = 'post-title'; });
  on(window, 'pageshow', () => $$('a[data-title]').forEach(a => { a.style.viewTransitionName = ''; }));

  // ---------- 快捷键：j / k 在帖子之间移动，Enter 打开，/ 搜索 ----------
  const titles = $$('a[data-title]');
  on(document, 'keydown', e => {
    if (e.metaKey || e.ctrlKey || e.altKey || e.target.closest('input, textarea, select, [contenteditable]')) return;
    if (e.key === '/') {
      const q = $$('input[type="search"]').find(i => i.offsetParent);
      if (q) { e.preventDefault(); q.focus(); }
    } else if ((e.key === 'j' || e.key === 'k') && titles.length) {
      e.preventDefault();
      let i = titles.indexOf(document.activeElement);
      i = e.key === 'j' ? Math.min(titles.length - 1, i + 1) : Math.max(0, i - 1);
      titles[i].focus();
      titles[i].closest('li').scrollIntoView({ block: 'nearest', behavior: 'smooth' });
    }
  });

  // ---------- 编辑器：发帖页直接加载；评论框等读者第一次点进来才加载 ----------
  let editorPromise;
  const loadEditor = src => editorPromise || (editorPromise = window.ZLEditor ? Promise.resolve() : new Promise((res, rej) => {
    const s = document.createElement('script');
    s.src = src;
    s.onload = res;
    s.onerror = () => { editorPromise = null; rej(); };
    document.head.append(s);
  }));
  $$('textarea[data-editor-lazy]').forEach(ta => {
    let started = false;
    const go = () => {
      if (started) return;
      started = true;
      loadEditor(ta.dataset.editorLazy).then(() => { window.ZLEditor.enhance(ta, { compact: true }); ta.focus({ preventScroll: true }); }).catch(() => { started = false; });
    };
    ['pointerdown', 'focus', 'keydown'].forEach(ev => on(ta, ev, go));
    if ('IntersectionObserver' in window) {
      const io = new IntersectionObserver(([en]) => {
        if (!en.isIntersecting) return;
        io.disconnect();
        document.head.append(Object.assign(document.createElement('link'), { rel: 'prefetch', href: ta.dataset.editorLazy }));
      }, { rootMargin: '800px 0px' });
      io.observe(ta);
    }
  });

  // ---------- 回复：写入 parent_id，评论框上方显示正在回复谁 ----------
  const hint = $('.reply-hint');
  $$('[data-reply]').forEach(b => on(b, 'click', () => {
    const [id, floor, name] = b.dataset.reply.split('|');
    const composer = $('#comment-form');
    if (!composer || !hint) return;
    $('[name=parent_id]', composer).value = id;
    $('[name=reply_floor]', composer).value = floor;
    $('span', hint).textContent = `正在回复 #${floor} @${name}`;
    hint.hidden = false;
    composer.scrollIntoView({ behavior: 'smooth', block: 'center' });
    const ta = $('textarea', composer);
    setTimeout(() => ta.focus({ preventScroll: true }), 300);
  }));
  if (hint) on($('button', hint), 'click', () => {
    hint.hidden = true;
    $('#comment-form [name=parent_id]').value = '';
    $('#comment-form [name=reply_floor]').value = '';
  });

  // ---------- 发布页：分享链接 / 写文章；粘贴链接后检查重复、自动读取标题 ----------
  const url = $('#url');
  if (url) {
    const title = $('#title'), count = $('[data-count]'), dup = $('[data-dup]'), state = $('[data-fetch]');
    const updateCount = () => { if (count) count.textContent = `${[...title.value].length} / 200`; };
    let autoTitle = '';
    on(title, 'input', updateCount);
    $$('input[name=mode]').forEach(r => on(r, 'change', () => { url.disabled = $('#mode-article').checked; }));
    let timer, seq = 0;
    on(url, 'input', () => {
      clearTimeout(timer);
      if (dup) dup.hidden = true;
      if (state) state.hidden = true;
      const v = url.value.trim();
      if (!/^https?:\/\/\S+\.\S+/.test(v)) return;
      timer = setTimeout(async () => {
        const my = ++seq;
        state.hidden = false;
        $('span', state).textContent = '正在读取标题…';
        const res = await api('/api/link-info?url=' + encodeURIComponent(v));
        if (my !== seq) return;
        if (!res) { state.hidden = true; return; }
        const info = await res.json();
        if (info.duplicate && dup) {
          $('[data-dup-link]', dup).href = '/p/' + info.duplicate.pid;
          $('[data-dup-link]', dup).textContent = info.duplicate.title;
          $('[data-dup-when]', dup).textContent = info.duplicate.ago;
          $('[data-dup-go]', dup).href = '/p/' + info.duplicate.pid + '#comments';
          dup.hidden = false;
        }
        if (info.title && (!title.value.trim() || title.value === autoTitle)) {
          title.value = autoTitle = info.title;
          updateCount();
          $('span', state).textContent = '已自动填好标题，可以修改 · ' + info.host;
        } else {
          state.hidden = !info.host;
          if (info.host) $('span', state).textContent = info.title ? '已读取到标题（你已填写，没有覆盖）· ' + info.host : '没读到这个网页的标题，请手动填写';
        }
      }, 400);
    });
    on($('[data-dup-continue]'), 'click', () => { dup.hidden = true; });
    updateCount();
  }

  // ---------- 设置：头像、字数、显示密码 ----------
  const custom = $('#avatar-custom');
  if (custom) {
    const radio = $('#avatar-custom-radio');
    const preview = $('[data-avatar-preview]');
    $$('input[name=avatar]').forEach(r => on(r, 'change', () => { if (preview) preview.textContent = r.value; }));
    on(custom, 'input', () => {
      const v = custom.value.trim();
      if (!v) return;
      radio.value = v;
      radio.checked = true;
      if (preview) preview.textContent = v;
    });
  }
  $$('[data-counter]').forEach(el => {
    const input = document.getElementById(el.dataset.counter);
    const max = Number(el.dataset.max);
    const update = () => { const n = [...input.value].length; el.textContent = `${n} / ${max}`; el.style.color = n > max ? 'var(--red)' : ''; };
    on(input, 'input', update);
    update();
  });
  $$('[data-reveal]').forEach(b => on(b, 'click', () => {
    const input = document.getElementById(b.dataset.reveal);
    const show = input.type === 'password';
    input.type = show ? 'text' : 'password';
    b.textContent = show ? '隐藏' : '显示';
    b.setAttribute('aria-pressed', String(show));
  }));

  // ---------- 广告：滚动到附近（提前 600px）才加载脚本、请求广告；被拦截或 8 秒没加载上就整块收起 ----------
  const slots = $$('.ad ins.ad-ins');
  if (slots.length && root.dataset.adClient) {
    let loaded = false;
    const load = () => {
      if (loaded) return;
      loaded = true;
      const s = document.createElement('script');
      s.async = true;
      s.crossOrigin = 'anonymous';
      s.src = 'https://pagead2.googlesyndication.com/pagead/js/adsbygoogle.js?client=' + root.dataset.adClient;
      s.onerror = () => root.classList.add('ads-off');
      document.head.append(s);
      setTimeout(() => { if (!(window.adsbygoogle && window.adsbygoogle.loaded)) root.classList.add('ads-off'); }, 8000);
    };
    const io = new IntersectionObserver(entries => entries.forEach(en => {
      if (!en.isIntersecting) return;
      io.unobserve(en.target);
      en.target.classList.add('adsbygoogle');
      load();
      (window.adsbygoogle = window.adsbygoogle || []).push({});
    }), { rootMargin: '600px 0px' });
    slots.forEach(s => io.observe(s));
  }
})();
