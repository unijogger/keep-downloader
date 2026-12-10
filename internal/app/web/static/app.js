'use strict';

// Keep Downloader 的界面。在应用窗口里经 Wails 事件接收变化, 在浏览器里经 Server-Sent Events。
(() => {
  const $ = (id) => document.getElementById(id);

  // 只有应用窗口里有 Wails 运行时; 在浏览器里打开时没有窗口按钮要让位。
  const inWindow = !!(window.runtime && window.runtime.EventsOn);
  if (inWindow && /Mac/i.test(navigator.platform)) document.documentElement.dataset.os = 'darwin';

  // ---- 语言 ----

  // 界面语言由页面的 lang 标出 (服务端按设置或系统语言写入), 状态里的 lang 变了时整页换一遍文字。
  const STRINGS = window.KD_STRINGS;
  let lang = document.documentElement.lang === 'en' ? 'en' : 'zh';
  const locale = () => (lang === 'en' ? 'en' : 'zh-CN');

  // t 取当前语言的文字; 函数形式的代入参数。英文缺了的用中文。
  function t(key, ...args) {
    let s = STRINGS[lang][key];
    if (s === undefined) {
      s = STRINGS.zh[key];
      if (s === undefined) return key;
      console.warn('missing string', lang, key);
    }
    return typeof s === 'function' ? s(...args) : s;
  }

  // has 判断某个键有没有文字, 用于按名称查的平台名与插件名。
  const has = (key) => STRINGS.zh[key] !== undefined;

  // translatePage 把页面里写死的文字换成当前语言: data-i18n 换文字, 其余换对应的属性。
  function translatePage() {
    document.documentElement.lang = locale();
    for (const n of document.querySelectorAll('[data-i18n]')) n.textContent = t(n.dataset.i18n);
    for (const n of document.querySelectorAll('[data-i18n-title]')) n.title = t(n.dataset.i18nTitle);
    for (const n of document.querySelectorAll('[data-i18n-aria]')) n.setAttribute('aria-label', t(n.dataset.i18nAria));
    for (const n of document.querySelectorAll('[data-i18n-placeholder]')) n.placeholder = t(n.dataset.i18nPlaceholder);
  }

  // 类型: 文章、视频、音频、图片、图集、文档, 与服务端的 contentKind 同一套。
  const KINDS = ['article', 'video', 'audio', 'image', 'gallery', 'document'];
  const isKind = (k) => KINDS.includes(k);
  const kindName = (k) => t(isKind(k) ? 'kind.' + k : 'kind.other');
  const DOC_EXT = /^\.(pdf|docx?|pptx?|xlsx?|epub|txt|md)$/i;
  const VIEW_TITLES = { found: 'viewFound', assets: 'viewAssets', saved: 'viewSaved', settings: 'viewSettings' };
  const ICONS = {
    video: '<rect x="1.75" y="3.25" width="12.5" height="9.5" rx="1.75"/><path d="M6.75 6v4l3.25-2z" fill="currentColor" stroke="none"/>',
    audio: '<path d="M2.75 7v2M5.25 5v6M7.75 2.75v10.5M10.25 5v6M12.75 7v2"/>',
    article: '<rect x="2.75" y="1.75" width="10.5" height="12.5" rx="1.75"/><path d="M5.5 5.25h5M5.5 8h5M5.5 10.75h3"/>',
    image: '<rect x="1.75" y="2.75" width="12.5" height="10.5" rx="1.75"/><circle cx="5.75" cy="6.25" r="1.25"/><path d="m2.25 12 3.75-3.5 2.5 2.25 2-1.75 3.5 3"/>',
    gallery: '<rect x="1.75" y="4.25" width="10" height="9.5" rx="1.5"/><path d="M4.25 2.25h8.5c.83 0 1.5.67 1.5 1.5v7.5"/><circle cx="5" cy="7.5" r="1"/><path d="m2.25 12.75 3-2.75 2 1.75 1.5-1.25 2.5 2.25"/>',
    document: '<path d="M4.25 1.75h5l3 3v9.5h-8z"/><path d="M9.25 1.75v3h3M6.25 8.75h3.5M6.25 11.25h3.5"/>',
    file: '<path d="M4.25 1.75h5l3 3v9.5h-8z"/><path d="M9.25 1.75v3h3"/>',
    all: '<rect x="2.25" y="2.25" width="4.5" height="4.5" rx="1.25"/><rect x="9.25" y="2.25" width="4.5" height="4.5" rx="1.25"/><rect x="2.25" y="9.25" width="4.5" height="4.5" rx="1.25"/><rect x="9.25" y="9.25" width="4.5" height="4.5" rx="1.25"/>',
    folder: '<path d="M1.75 4.5c0-.83.67-1.5 1.5-1.5h2.88c.4 0 .78.16 1.06.44l1.06 1.06h4.5c.83 0 1.5.67 1.5 1.5v5.75c0 .83-.67 1.5-1.5 1.5h-9.5c-.83 0-1.5-.67-1.5-1.5z"/>',
    settings: '<path d="M2.25 4.75h7M12.25 4.75h1.5M2.25 11.25h1.5M6.75 11.25h7"/><circle cx="10.75" cy="4.75" r="1.5"/><circle cx="5.25" cy="11.25" r="1.5"/>',
    power: '<path d="M8 1.75v5.5"/><path d="M4.6 3.9a5.25 5.25 0 1 0 6.8 0"/>',
    close: '<path d="m5 5 6 6M11 5l-6 6"/>',
    download: '<path d="M8 2.25v8M4.75 7.25 8 10.5l3.25-3.25M2.75 13.25h10.5"/>',
    search: '<circle cx="7" cy="7" r="4.25"/><path d="m10.25 10.25 3.5 3.5"/>',
    check: '<path d="m3.25 8.5 3 3 6.5-7"/>',
    alert: '<circle cx="8" cy="8" r="6.25"/><path d="M8 4.75v3.75"/><circle cx="8" cy="11" r=".5" fill="currentColor"/>',
    link: '<path d="M6.9 9.1a2.6 2.6 0 0 0 3.68 0l2.12-2.12a2.6 2.6 0 0 0-3.68-3.68l-.88.88"/><path d="M9.1 6.9a2.6 2.6 0 0 0-3.68 0L3.3 9.02a2.6 2.6 0 0 0 3.68 3.68l.88-.88"/>',
  };

  const state = {
    app: null,
    view: 'found', // found: 可下载; assets: 素材; saved: 已下载; settings: 设置
    listView: 'found', // 最近看的列表, 在设置里点类型或来源时回到它
    items: new Map(), // id → 条目
    order: [], // 新的在前
    kind: 'all',
    source: '', // 按来源筛选, 空表示不筛
    sourcesOpen: false, // 来源多时, 是否已展开全部
    scope: 'seen', // seen: 看过的; all: 全部; unseen: 没看过
    assetSize: 200, // 素材只列出长边不小于它的图片, 0 表示全部; 默认滤掉图标与小头像
    foundSort: 'time', // 可下载的排序: time、name、size、kind、source
    query: '',
    since: 0, // 代理开启的时间 (毫秒)
    busy: '', // 正在开启或关闭代理时, 按钮上显示的文字
    fresh: new Set(), // 刚出现的条目, 渲染时闪一下
    selected: new Set(), // 勾选的条目, 只会是看得见、还能下载的
    anchor: null, // 上一次勾选的条目, 按住 Shift 勾选时从它连选到这一条
    library: null, // 已下载: { dir, items }
    libVersion: 0, // 每读一次已下载加一, 列表据此判断要不要重建
    sort: { key: 'saved', desc: true },
  };
  const rows = new Map(); // id → { key, node, thumb, cover }

  // ---- 工具 ----

  async function api(path, body) {
    const init = body === undefined ? {} : {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Keep-Downloader': '1' },
      body: JSON.stringify(body),
    };
    const resp = await fetch(path, init);
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) {
      const err = new Error(data.error || t('requestFailed', resp.status));
      err.status = resp.status;
      err.data = data;
      throw err;
    }
    return data;
  }

  function el(tag, props, ...children) {
    const node = document.createElement(tag);
    for (const [k, v] of Object.entries(props || {})) {
      if (v === undefined || v === null || v === false) continue;
      if (k === 'class') node.className = v;
      else if (k === 'text') node.textContent = v;
      else if (k.startsWith('on')) node.addEventListener(k.slice(2), v);
      else node.setAttribute(k, v === true ? '' : v);
    }
    for (const c of children) if (c !== null && c !== undefined && c !== false && c !== '') node.append(c);
    return node;
  }

  function icon(name) {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('viewBox', '0 0 16 16');
    svg.setAttribute('class', 'icon');
    svg.setAttribute('aria-hidden', 'true');
    svg.innerHTML = ICONS[name];
    return svg;
  }

  function button(text, onclick, cls, glyph) {
    return el('button', { class: 'btn' + (cls ? ' ' + cls : ''), type: 'button', onclick }, glyph && icon(glyph), text);
  }

  function toast(text) {
    const node = el('div', { class: 'toast', role: 'status', text });
    $('toasts').append(node);
    setTimeout(() => node.remove(), 6000);
  }

  function ask(title, text, okText) {
    $('confirmTitle').textContent = title;
    $('confirmText').textContent = text;
    $('confirmOk').textContent = okText;
    const d = $('confirm');
    d.returnValue = '';
    d.showModal();
    return new Promise((resolve) => d.addEventListener('close', () => resolve(d.returnValue === 'ok'), { once: true }));
  }

  function openURL(url) {
    if (window.runtime && window.runtime.BrowserOpenURL) window.runtime.BrowserOpenURL(url);
    else window.open(url, '_blank', 'noopener');
  }

  // titleOf 是条目的标题: 平台给的标题、说明文字的第一行、地址里的文件名, 都没有时写「无标题」。
  // 与服务端的 entryTitle 同一套先后。
  function titleOf(m) {
    if (m.Title && m.Title.trim()) return m.Title.trim();
    const first = (m.Description || '').trim().split('\n')[0].trim();
    return first || urlName(m.Url) || urlName(m.CanonicalURL) || t('untitled');
  }

  // urlName 是地址路径的最后一段, 已解码。
  function urlName(raw) {
    try {
      const last = new URL(raw).pathname.split('/').filter(Boolean).pop() || '';
      try {
        return decodeURIComponent(last).trim();
      } catch {
        return last;
      }
    } catch {
      return '';
    }
  }

  // linkOf 是条目的地址: 稳定的分享链接, 没有时用下载用的地址。
  function linkOf(m) {
    return m.CanonicalURL || m.Url || '';
  }

  // sourceName 是来源的显示名: 认得的平台按当前语言, 网站的域名原样。
  function sourceName(s) {
    return has('source.' + s) ? t('source.' + s) : s || '';
  }

  // foundSource 是条目来自哪里: 平台名, 没有时用网站的域名。
  function foundSource(m) {
    return m.SourcePlatform || m.Domain || '';
  }

  // kindOf 是条目的类型。视频号的图集报成 article, 单列为图集; 文档按扩展名认。
  function kindOf(m) {
    if (m.OtherData && m.OtherData.media_kind === 'gallery') return 'gallery';
    if (isKind(m.Classify)) return m.Classify;
    if (DOC_EXT.test(m.Suffix || '')) return 'document';
    return m.Classify || '';
  }

  // excerptOf 是文章说明文字里标题之外的第一行: 文章常常没有封面, 靠它认出是哪一篇。
  function excerptOf(m, title) {
    const kind = kindOf(m);
    if (kind !== 'article' && kind !== 'document') return '';
    const lines = (m.Description || '').split('\n').map((x) => x.trim()).filter((x) => x && x !== title);
    return lines[0] || '';
  }

  function duration(sec) {
    sec = Math.round(sec);
    const h = Math.floor(sec / 3600), m = Math.floor(sec / 60) % 60, s = sec % 60;
    const mm = h ? String(m).padStart(2, '0') : String(m);
    return (h ? h + ':' : '') + mm + ':' + String(s).padStart(2, '0');
  }

  // fileSize 按 B、KB、MB、GB 写出大小。
  function fileSize(bytes) {
    const units = ['B', 'KB', 'MB', 'GB'];
    let n = bytes, i = 0;
    while (n >= 1024 && i < units.length - 1) {
      n /= 1024;
      i++;
    }
    const digits = i === 0 || n >= 100 ? 0 : 1;
    return n.toFixed(digits) + ' ' + units[i];
  }

  // extTag 是扩展名的标签: 去掉点, 转成大写。
  function extTag(suffix) {
    return (suffix || '').replace(/^\./, '').toUpperCase();
  }

  // addedAt 是条目报出的时间 (毫秒)。服务端给的时间带纳秒, 只留到毫秒再解析, 各家内核都认得。
  function addedAt(it) {
    const ms = Date.parse(String(it.added || '').replace(/(\.\d{3})\d+/, '$1'));
    return Number.isNaN(ms) ? 0 : ms;
  }

  function clock(ms) {
    const d = new Date(ms);
    return String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
  }

  function fullTime(ms) {
    return new Date(ms).toLocaleString(locale(), lang === 'en' ? {} : { hour12: false });
  }

  // shortDate 是列表里的下载时间: 今天、昨天带时刻, 更早的只写日期。
  // grouped 表示列表已按今天、昨天分组, 这两组里只写时刻。
  function shortDate(ms, grouped) {
    const d = new Date(ms), now = new Date();
    const day = (x) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
    const days = Math.round((day(now) - day(d)) / 86400000);
    const hm = lang === 'en'
      ? d.toLocaleTimeString('en', { hour: 'numeric', minute: '2-digit' })
      : String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
    if (days <= 1 && grouped) return hm;
    if (days === 0) return t('today') + ' ' + hm;
    if (days === 1) return t('yesterday') + ' ' + hm;
    const sameYear = d.getFullYear() === now.getFullYear();
    if (lang === 'en') return d.toLocaleDateString('en', sameYear ? { month: 'short', day: 'numeric' } : { year: 'numeric', month: 'short', day: 'numeric' });
    if (sameYear) return `${d.getMonth() + 1}月${d.getDate()}日`;
    return `${d.getFullYear()}年${d.getMonth() + 1}月${d.getDate()}日`;
  }

  // dateGroup 是已下载列表里的分组: 今天、昨天、过去 7 天、过去 30 天, 更早的按月份。
  function dateGroup(ms) {
    const d = new Date(ms), now = new Date();
    const day = (x) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
    const days = Math.round((day(now) - day(d)) / 86400000);
    if (days <= 0) return t('today');
    if (days === 1) return t('yesterday');
    if (days < 7) return t('last7');
    if (days < 30) return t('last30');
    const sameYear = d.getFullYear() === now.getFullYear();
    if (lang === 'en') return d.toLocaleDateString('en', sameYear ? { month: 'long' } : { year: 'numeric', month: 'long' });
    if (sameYear) return `${d.getMonth() + 1}月`;
    return `${d.getFullYear()}年${d.getMonth() + 1}月`;
  }

  // shortPath 只留路径的最后两段, 完整路径放在提示里。
  function shortPath(p) {
    const sep = p.includes('\\') ? '\\' : '/';
    const parts = p.split(/[\\/]+/).filter(Boolean);
    return parts.length <= 2 ? p : '…' + sep + parts.slice(-2).join(sep);
  }

  function matchesQuery(...fields) {
    if (!state.query) return true;
    return fields.join('\n').toLowerCase().includes(state.query.toLowerCase());
  }

  // ---- 状态 ----

  async function loadState() {
    applyState(await api('/api/state'));
  }

  function applyState(s) {
    if (s.lang && s.lang !== lang) setLang(s.lang);
    const was = state.app && state.app.capturing;
    const oldDir = state.app && state.app.settings.save_dir;
    state.app = s;
    if (!s.capturing) state.since = 0;
    else if (s.capture_since) state.since = s.capture_since;
    else if (!was || !state.since) state.since = Date.now();
    renderChrome();
    render();
    requestAnimationFrame(() => document.documentElement.classList.remove('preload'));
    if (oldDir !== undefined && oldDir !== s.settings.save_dir) loadLibrary();
  }

  let ticker = 0;

  function renderChrome() {
    const s = state.app;
    if (inWindow) document.documentElement.dataset.os = s.os || '';
    $('app').classList.toggle('proxy-on', s.capturing);
    $('deckLabel').textContent = t(s.capturing ? 'proxyOn' : 'proxyOff');
    setProxyButton($('proxyBtn'));
    renderAutoSkip(s);
    renderWeChatNote(s);
    $('timecode').hidden = !s.capturing;
    clearInterval(ticker);
    if (s.capturing) {
      renderTimecode();
      ticker = setInterval(renderTimecode, 1000);
    }
    const mod = s.os === 'darwin' ? '⌘' : 'Ctrl+';
    $('searchKey').textContent = mod + 'F';
    const keys = { found: '1', assets: '2', saved: '3', settings: ',' };
    for (const b of document.querySelectorAll('[data-view]')) b.title = mod + keys[b.dataset.view];
    $('updateBtn').hidden = !s.update;
    if (s.update) $('updateVersion').textContent = s.update.version;
  }

  // renderAutoSkip 在侧栏说明启动时为什么没有自动开启代理; 代理开着或用户自己开关过后不显示。
  function renderAutoSkip(s) {
    const skip = s.auto_skip;
    $('deckNote').hidden = !skip;
    if (skip) $('deckNote').textContent = t('autoSkip.' + (skip.reason === 'untrusted' || skip.reason === 'other' ? skip.reason : 'error'), skip.detail || '');
  }

  // renderWeChatNote 在侧栏说明改了微信的设置、要重启微信, 或者没改成的原因。
  // 与代理开没开无关, 用户关掉或程序退出前一直显示。
  function renderWeChatNote(s) {
    const note = s.wechat_note;
    $('wechatNote').hidden = !note;
    if (!note) return;
    const failed = note.kind === 'failed';
    $('wechatNote').classList.toggle('failed', failed);
    $('wechatNoteText').textContent = failed ? t('wechatNote.failed', note.detail || '') : t('wechatNote.changed');
  }

  function renderTimecode() {
    const sec = Math.max(0, Math.floor((Date.now() - state.since) / 1000));
    const parts = [Math.floor(sec / 3600), Math.floor(sec / 60) % 60, sec % 60];
    $('timecode').textContent = parts.map((n) => String(n).padStart(2, '0')).join(':');
  }

  // setProxyButton 让侧栏的按钮显示代理的开或关。开着时按钮退成普通按钮, 颜色留给上面的指示灯。
  function setProxyButton(btn) {
    const on = state.app.capturing;
    btn.className = 'btn block' + (on ? '' : ' primary');
    btn.replaceChildren(icon('power'), state.busy || t(on ? 'turnOff' : 'turnOn'));
    btn.disabled = !!state.busy;
  }

  function setBusy(text) {
    state.busy = text;
    renderChrome();
    render();
  }

  // toggleProxy 开启或关闭代理。根证书还没被信任时先装证书: 不装的话, 经过本程序的 HTTPS 网站打不开。
  async function toggleProxy() {
    if (state.busy) return;
    const starting = !state.app.capturing;
    try {
      if (starting && !state.app.trusted) {
        setBusy(t('installingCert'));
        if (!(await installCert())) return;
      }
      setBusy(t(starting ? 'turningOn' : 'turningOff'));
      applyState(await api('/api/capture', { on: starting }));
    } catch (e) {
      if (e.status === 409 && e.data.other) {
        setBusy('');
        const ok = await ask(t('takeoverTitle'), t('takeoverText', e.data.other), t('takeover'));
        if (ok) {
          try {
            setBusy(t('turningOn'));
            applyState(await api('/api/capture', { on: true, use_upstream: true }));
          } catch (e2) {
            toast(e2.message);
          }
        }
      } else {
        toast(e.message);
      }
    } finally {
      setBusy('');
    }
  }

  // installCert 把根证书交给系统信任, 系统会弹出确认窗口。返回证书现在是否被信任。
  async function installCert() {
    try {
      const r = await api('/api/cert/install', {});
      await loadState();
      if (r.note) toast(r.note);
    } catch (e) {
      await loadState().catch(() => {});
      toast(t('certNotInstalled') + e.message);
      return false;
    }
    if (!state.app.trusted) toast(t('certNotTrustedYet'));
    return state.app.trusted;
  }

  async function checkCert() {
    try {
      applyState(await api('/api/cert/check', {}));
      if (!state.app.trusted) toast(t('certStillUntrusted'));
    } catch (e) {
      toast(e.message);
    }
  }

  // ---- 渲染 ----

  function render() {
    if (!state.app) return;
    renderSide();
    const v = state.view;
    $('viewTitle').textContent = t(VIEW_TITLES[v]);
    $('searchBox').hidden = v === 'settings';
    $('savedFolderBtn').hidden = v !== 'saved';
    $('foundPanel').hidden = v !== 'found' && v !== 'assets';
    $('savedPanel').hidden = v !== 'saved';
    $('settingsView').hidden = v !== 'settings';
    $('banner').hidden = v === 'settings' || !state.app.capturing || state.app.trusted;
    renderFilters();
    if (v === 'found' || v === 'assets') renderFound();
    else if (v === 'saved') renderSaved();
    else {
      $('viewCount').textContent = '';
      renderSettings();
    }
  }

  let renderQueued = false;
  function scheduleRender() {
    if (renderQueued) return;
    renderQueued = true;
    requestAnimationFrame(() => {
      renderQueued = false;
      render();
    });
  }

  // facetRows 是当前列表 (可下载、素材或已下载) 里每一条的类型与来源, 侧栏据此计数。
  function facetRows() {
    if (state.listView === 'saved') {
      return (state.library ? state.library.items : []).map((x) => ({ kind: x.kind, source: x.source || '' }));
    }
    return listed(state.listView).map((it) => ({ kind: kindOf(it.media), source: foundSource(it.media) }));
  }

  // renderSide 更新侧栏的计数。类型的计数只按来源筛, 来源的计数只按类型筛:
  // 选了一个来源, 仍看得出它下面各类型有几条, 反过来也一样。
  function renderSide() {
    for (const node of document.querySelectorAll('[data-vcount]')) {
      const v = node.dataset.vcount;
      const n = v === 'saved' ? (state.library ? state.library.items.length : 0) : listed(v).length;
      node.textContent = n ? String(n) : '';
    }
    // 素材只有图片, 不按类型筛; 可下载里没有单张的图片。
    $('kindNav').hidden = state.listView === 'assets';
    document.querySelector('[data-kind="image"]').hidden = state.listView !== 'saved';
    const facets = facetRows();
    const counts = { all: 0 };
    for (const f of facets) {
      if (state.source && f.source !== state.source) continue;
      counts.all++;
      counts[f.kind] = (counts[f.kind] || 0) + 1;
    }
    for (const node of document.querySelectorAll('[data-count]')) node.textContent = counts[node.dataset.count] || '';
    renderSources(facets);
  }

  // 来源按条数从多到少排, 先列 SOURCE_TOP 个, 其余的收在「更多」里。
  // 列表里有哪些来源就列哪些, 不随类型筛选增减, 免得点一个类型, 来源跟着塌掉。
  const SOURCE_TOP = 5; // 默认窗口里, 类型与五个来源加上「更多」正好排得下, 不被底部的设置挡住
  let sourcesKey = '';
  function renderSources(facets) {
    const total = new Map(), shown = new Map();
    for (const f of facets) {
      if (!f.source) continue;
      total.set(f.source, (total.get(f.source) || 0) + 1);
      if (state.kind === 'all' || f.kind === state.kind) shown.set(f.source, (shown.get(f.source) || 0) + 1);
    }
    const list = [...total.keys()].sort((a, b) => total.get(b) - total.get(a) || sourceName(a).localeCompare(sourceName(b), locale()));
    if (state.source && !total.has(state.source)) list.unshift(state.source);
    const fold = !state.sourcesOpen && list.length > SOURCE_TOP + 1; // 只多出一个时直接列出, 不为它折叠
    const visible = fold ? list.slice(0, SOURCE_TOP) : list;
    if (fold && state.source && !visible.includes(state.source)) visible.push(state.source);
    const rest = list.length - visible.length;
    const key = [visible.map((x) => x + ':' + (shown.get(x) || 0)).join(','), state.source, rest].join('\u0001');
    $('sourceNav').hidden = list.length === 0;
    if (key === sourcesKey) return;
    sourcesKey = key;
    const items = visible.map((src) => {
      const on = src === state.source;
      const name = sourceName(src);
      return el('button', {
        class: 'nav-item' + (on ? ' active' : ''), type: 'button', 'aria-current': on ? 'true' : null,
        title: on ? t('sourceActiveTitle') : null, onclick: () => setSource(on ? '' : src),
      },
      el('span', { class: 'source-dot', 'aria-hidden': 'true', text: name.slice(0, 1).toUpperCase() }),
      el('span', { class: 'nav-label', text: name }),
      el('span', { class: 'count num', text: shown.get(src) ? String(shown.get(src)) : '' }));
    });
    if (rest > 0) {
      items.push(el('button', { class: 'source-more', type: 'button', text: t('moreSources', rest), onclick: () => {
        state.sourcesOpen = true;
        render();
      } }));
    }
    $('sourceList').replaceChildren(...items);
  }

  // renderFilters 在标题旁列出生效中的筛选, 点叉清掉那一项。
  function renderFilters() {
    const box = $('filters');
    const on = state.view !== 'settings';
    const kind = on && state.kind !== 'all' ? state.kind : '';
    const source = on ? state.source : '';
    const key = kind + '\u0001' + source;
    if (box.dataset.key === key) return;
    box.dataset.key = key;
    const chip = (text, title, clear) => el('button', { class: 'filter', type: 'button', title, onclick: clear }, text, icon('close'));
    box.replaceChildren(...[
      kind && chip(t('kinds.' + kind), t('clearKindFilter'), () => setKind('all')),
      source && chip(sourceName(source), t('clearSourceFilter'), () => setSource('')),
    ].filter(Boolean));
  }

  // ---- 空列表 ----

  // emptyState 是列表空着时面板中间的说明: 图标、一句标题、怎么做, 以及能直接点的按钮。
  function emptyState({ glyph, live, title, text, actions }) {
    return el('div', { class: 'empty-box' },
      el('div', { class: 'empty-icon' + (live ? ' live' : '') }, icon(glyph)),
      el('h2', { text: title }),
      text && el('p', {}, ...[].concat(text)),
      actions && el('div', { class: 'empty-actions' }, ...actions));
  }

  // showEmpty 显示或隐藏一个面板的空列表说明; key 没变时不重建, 免得按钮丢掉焦点。
  function showEmpty(id, empty) {
    const box = $(id);
    box.hidden = !empty;
    if (!empty) {
      box.dataset.key = '';
      return;
    }
    if (box.dataset.key === empty.key) return;
    box.dataset.key = empty.key;
    box.replaceChildren(empty.build());
  }

  function searchEmpty() {
    return {
      key: 'query\u0001' + state.query,
      build: () => emptyState({
        glyph: 'search', title: t('noResults', state.query), text: t('noResultsText'),
        actions: [button(t('clearSearch'), clearSearch)],
      }),
    };
  }

  // filterEmpty 是筛选后什么都不剩时的说明; done 表示是已下载的列表。
  function filterEmpty(done) {
    const what = t('kindsInText.' + (isKind(state.kind) ? state.kind : 'all'));
    const title = state.source ? t('emptyFromSource', what, sourceName(state.source), done) : t('emptyKind', what, done);
    return {
      key: 'filter\u0001' + title,
      build: () => emptyState({
        glyph: state.kind === 'all' ? 'all' : state.kind, title,
        actions: [button(t('showAll'), clearFilters)],
      }),
    };
  }

  function foundEmpty(all) {
    if (state.query) return searchEmpty();
    if (state.view === 'assets') return assetsEmpty(all);
    if (all.length) {
      if (state.scope === 'seen' && !all.some(inScope)) {
        return {
          key: 'preloaded\u0001' + all.length,
          build: () => emptyState({
            glyph: 'download', title: t('noneOpened'), text: t('preloaded', all.length),
            actions: [button(t('viewAll'), () => setScope('all'))],
          }),
        };
      }
      if (state.scope === 'unseen' && !all.some(inScope)) {
        return {
          key: 'allOpened',
          build: () => emptyState({
            glyph: 'check', title: t('allOpened'),
            actions: [button(t('viewAll'), () => setScope('all'))],
          }),
        };
      }
      return filterEmpty(false);
    }
    if (!state.app.capturing) {
      return {
        key: 'idle',
        build: () => emptyState({
          glyph: 'power', title: t('proxyOff'),
          text: [t('idleText')[0], el('br'), t('idleText')[1]],
        }),
      };
    }
    return {
      key: 'waiting',
      build: () => emptyState({
        glyph: 'download', live: true, title: t('waiting'),
        text: t('waitingText'),
      }),
    };
  }

  function assetsEmpty(all) {
    if (all.length) {
      if (listed('assets').length) return filterEmpty(false);
      return {
        key: 'small\u0001' + state.assetSize + '\u0001' + all.length,
        build: () => emptyState({
          glyph: 'image', title: t('assetsTooSmall', state.assetSize), text: t('assetsTooSmallText', all.length),
          actions: [button(t('showAnySize'), () => setAssetSize(0))],
        }),
      };
    }
    if (!state.app.capturing) {
      return {
        key: 'assetsIdle',
        build: () => emptyState({
          glyph: 'power', title: t('proxyOff'),
          text: [t('assetsIdleText')[0], el('br'), t('assetsIdleText')[1]],
        }),
      };
    }
    return {
      key: 'assetsWaiting',
      build: () => emptyState({ glyph: 'image', live: true, title: t('assetsWaiting'), text: t('assetsWaitingText') }),
    };
  }

  // ---- 可下载与素材 ----

  // 两个列表共用一个面板: 勾选、下载与清空一样, 可下载是一行一条, 素材是图片的网格。

  async function loadItems() {
    const list = await api('/api/items');
    state.items = new Map();
    state.order = [];
    for (const it of list) {
      state.items.set(it.media.Id, it);
      state.order.push(it.media.Id);
    }
    render();
  }

  // itemsIn 是一个列表 (found 或 assets) 的全部条目; listed 再按范围或尺寸筛过。
  function itemsIn(view) {
    return state.order.map((id) => state.items.get(id)).filter((it) => !!it.asset === (view === 'assets'));
  }

  function listed(view) {
    return itemsIn(view).filter(view === 'assets' ? bigEnough : inScope);
  }

  // bigEnough 按长边筛图片: 网页里的照片常是 250 × 187 这样的, 按短边会滤掉。
  // 读不出尺寸的不筛掉, 只有 SVG 例外: 它没有固定的尺寸, 多半是图标。
  function bigEnough(it) {
    const m = it.media;
    if (!state.assetSize) return true;
    if (!m.Width || !m.Height) return m.Suffix !== '.svg';
    return Math.max(m.Width, m.Height) >= state.assetSize;
  }

  // inScope 按范围筛: 看过的、全部、没看过。看没看过由报出条目的适配器判断。
  function inScope(it) {
    if (state.scope === 'all') return true;
    return state.scope === 'unseen' ? !it.played : it.played;
  }

  function matches(it) {
    const m = it.media;
    if (state.kind !== 'all' && kindOf(m) !== state.kind) return false;
    if (state.source && foundSource(m) !== state.source) return false;
    return matchesQuery(titleOf(m), m.Author || '', sourceName(foundSource(m)), m.Url || '', m.CanonicalURL || '');
  }

  // canSave 表示条目可以勾选来下载: 还没下载, 或上次下载失败。
  function canSave(it) {
    return it.state === '' || it.state === 'error';
  }

  // 可下载的排序。时间就是列表本来的先后 (新的在前, 刚浏览的图集在最前); 其余排序相同的
  // 条目仍按时间, 因为数组的 sort 是稳定的。
  const FOUND_SORTS = {
    name: (a, b) => titleOf(a.media).localeCompare(titleOf(b.media), locale()),
    size: (a, b) => (b.media.Size || 0) - (a.media.Size || 0),
    kind: (a, b) => kindRank(a.media) - kindRank(b.media),
    source: (a, b) => sourceName(foundSource(a.media)).localeCompare(sourceName(foundSource(b.media)), locale()),
  };

  function kindRank(m) {
    const i = KINDS.indexOf(kindOf(m));
    return i < 0 ? KINDS.length : i;
  }

  function shownFound() {
    const shown = listed(state.listView).filter(matches);
    const cmp = state.listView === 'found' && FOUND_SORTS[state.foundSort];
    return cmp ? shown.sort(cmp) : shown;
  }

  function renderFound() {
    const assets = state.view === 'assets';
    const all = itemsIn(state.view);
    const shown = shownFound();
    // 勾选只留在看得见、还能下载的条目上: 筛选后看不见的不会被一起下载。
    const pickable = shown.filter(canSave).map((it) => it.media.Id);
    const keep = new Set(pickable);
    for (const id of state.selected) if (!keep.has(id)) state.selected.delete(id);
    renderPickHead(pickable.length);
    $('viewCount').textContent = shown.length ? String(shown.length) : '';
    $('foundPanel').classList.toggle('assets', assets);
    // 列表完全是空的时候, 范围、勾选、排序和清空都没有用处, 收起来; 网页宽松仍在, 可以先打开再浏览。
    $('foundHead').classList.toggle('bare', all.length === 0);
    renderListSwitches();

    const list = $('list');
    if (!shown.length) {
      list.hidden = true;
      list.replaceChildren();
      showEmpty('foundEmpty', foundEmpty(all));
      state.fresh.clear();
      return;
    }
    showEmpty('foundEmpty', null);
    list.hidden = false;
    // 只移动和替换变了的行, 不动的行留在原处: 封面不重新加载, 按钮也不丢焦点。
    const nodes = shown.map(row); // 变了的行在这里就地替换, 之后再取第一行
    let cur = list.firstChild;
    for (const node of nodes) {
      if (node === cur) cur = cur.nextSibling;
      else list.insertBefore(node, cur);
    }
    while (cur) {
      const next = cur.nextSibling;
      cur.remove();
      cur = next;
    }
    state.fresh.clear();
    for (const id of rows.keys()) if (!state.items.has(id)) rows.delete(id);
  }

  function renderPickHead(pickable) {
    const n = state.selected.size;
    const all = $('pickAll');
    all.classList.toggle('off', pickable === 0);
    all.disabled = pickable === 0;
    all.checked = n > 0 && n === pickable;
    all.indeterminate = n > 0 && n < pickable;
    $('pickActions').hidden = n === 0;
    // 勾选时右边的开关、排序与清空让出位置给「下载 N 条」。
    $('foundHead').classList.toggle('picking', n > 0);
    const assets = state.view === 'assets';
    $('pickCount').textContent = t(assets ? 'selectedImages' : 'selected', n);
    $('downloadSelected').replaceChildren(icon('download'), t(assets ? 'downloadImages' : 'downloadN', n));
  }

  function rowKey(it) {
    const m = it.media;
    return [it.state, it.queued, it.progress, it.error, it.path, m.Title, m.Description, m.Author,
      m.Duration, m.CoverUrl, kindOf(m), foundSource(m), m.Size, m.Width, m.Height, m.Suffix, m.Url, m.CanonicalURL, it.added,
      (m.OtherData || {}).sections, it.just_viewed, it.preview, state.scope === 'all' ? it.played : ''].join('\u0001');
  }

  // thumbKey 变了才重建封面: 封面地址, 或者有没有截下的图片。
  function thumbKey(it) {
    return (it.media.CoverUrl || '') + '\u0001' + (it.preview ? 1 : 0);
  }

  function row(it) {
    const id = it.media.Id;
    const key = rowKey(it);
    const old = rows.get(id);
    let node;
    if (old && old.key === key) {
      node = old.node;
    } else {
      const thumb = old && old.cover === thumbKey(it) ? old.thumb : buildThumb(it);
      node = it.asset ? buildAsset(it, thumb) : buildRow(it, thumb);
      if (old && old.node.parentNode) old.node.replaceWith(node);
      rows.set(id, { key, node, thumb, cover: thumbKey(it) });
    }
    const picked = state.selected.has(id);
    node.classList.toggle('selected', picked);
    const box = node.firstChild;
    if (box.type === 'checkbox') box.checked = picked;
    if (state.fresh.has(id)) {
      node.classList.remove('fresh');
      void node.offsetWidth; // 让动画重新开始
      node.classList.add('fresh');
    }
    return node;
  }

  // buildThumb 是条目左边的一块。有封面就放封面, 网页图片用截下的那张; 都没有或加载
  // 不出来时 (文章多半没有), 同样大小的一块写上类型和来自哪个网站, 行仍然对齐。
  // 截下的图片点一下放大预览。
  function buildThumb(it) {
    const m = it.media;
    const kind = kindOf(m);
    const box = el('div', { class: 'thumb' });
    const dur = m.Duration > 0 ? [el('span', { class: 'thumb-dur', text: duration(m.Duration) })] : [];
    const asTile = () => {
      box.className = 'thumb tile';
      for (const a of ['role', 'tabindex', 'aria-label']) box.removeAttribute(a);
      box.onclick = box.onkeydown = null;
      box.replaceChildren(icon(isKind(kind) ? kind : 'file'),
        el('span', { class: 'tile-site', text: sourceName(foundSource(m)) || kindName(kind) }), ...dur);
    };
    const cover = /^https?:\/\//i.test(m.CoverUrl || '') ? m.CoverUrl : '';
    const src = cover || (it.preview ? previewURL(m.Id) : '');
    if (src) {
      const img = el('img', { src, alt: '', loading: 'lazy', decoding: 'async', referrerpolicy: 'no-referrer' });
      img.addEventListener('error', asTile, { once: true });
      box.append(img, ...dur);
      if (!cover) {
        const title = titleOf(m);
        box.classList.add('zoom');
        box.setAttribute('role', 'button');
        box.setAttribute('tabindex', '0');
        box.setAttribute('aria-label', t('enlarge', title));
        box.onclick = () => openPreview(m.Id, title);
        box.onkeydown = (e) => {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault();
            openPreview(m.Id, title);
          }
        };
      }
    } else {
      asTile();
    }
    return box;
  }

  function previewURL(id) {
    return '/api/items/' + encodeURIComponent(id) + '/preview';
  }

  // openPreview 在窗口中间放大显示截下的图片; 点一下或按 Esc 关闭。
  function openPreview(id, title) {
    $('lightboxImg').src = previewURL(id);
    $('lightboxImg').alt = title;
    $('lightbox').showModal();
  }

  function buildRow(it, thumb) {
    const m = it.media;
    const id = m.Id;
    const title = titleOf(m);
    const excerpt = excerptOf(m, title);
    const link = linkOf(m);
    const added = addedAt(it);
    // 信息行: 类型、扩展名、来源、是不是通用解析兜底的、作者、大小、报出的时刻; 范围是「全部」时再标出看没看过。
    const meta = el('div', { class: 'item-meta' },
      el('span', { class: 'kind-tag', text: kindName(kindOf(m)) }),
      extTag(m.Suffix) && el('span', { class: 'ext-tag', text: extTag(m.Suffix) }),
      sourceName(foundSource(m)) && el('span', { text: sourceName(foundSource(m)) }),
      m.OtherData && m.OtherData.fallback && el('span', { class: 'fallback-mark', title: t('fallbackHint'), text: t('fallbackMark') }),
      m.Author && el('span', { text: m.Author }),
      m.Size > 0 && el('span', { class: 'num', text: fileSize(m.Size) }),
      added > 0 && el('span', { class: 'num', title: fullTime(added), text: clock(added) }),
      state.scope === 'all' && el('span', { class: it.played ? 'seen-mark' : 'unseen-mark', text: t(it.played ? 'seenMark' : 'unseenMark') }));
    // 标题悬停时显示完整标题与地址。
    const titleRow = el('div', { class: 'item-title', title: link ? title + '\n' + link : title },
      it.just_viewed && el('span', { class: 'just-viewed', text: t('justViewed') }), title);
    const main = el('div', { class: 'item-main' }, titleRow,
      excerpt && el('div', { class: 'item-excerpt', title: excerpt, text: excerpt }), meta);
    // LinkedIn 主页的栏目在滚动时才陆续读到, 写明现在有哪些。
    const sections = (m.OtherData || {}).sections;
    if (sections !== undefined) main.append(el('div', { class: 'item-sections', text: sections ? t('sectionsRead', sections) : t('sectionsNone') }));
    if (it.state === 'saving' && !it.queued) {
      const pct = /^(\d{1,3})%$/.exec(it.progress || '');
      const fill = el('i');
      if (pct) fill.style.width = Math.min(100, Number(pct[1])) + '%';
      main.append(el('div', { class: 'item-progress' + (pct ? '' : ' indeterminate') }, fill));
    }
    if (it.error) main.append(el('div', { class: 'item-error', text: it.error }));
    const pick = canSave(it)
      ? el('input', { type: 'checkbox', class: 'pick', 'aria-label': t('selectItem', title), onclick: (e) => togglePick(id, e) })
      : el('span', { class: 'pick' });
    return el('li', { class: 'item' }, pick, thumb, main, actions(it));
  }

  // buildAsset 是素材网格里的一张图: 上面是图片, 点一下放大; 下面是尺寸、格式与大小, 右边是下载。
  // 勾选框在图片左上角; 完整的文件名、来源与地址在提示里。
  function buildAsset(it, thumb) {
    const m = it.media;
    const id = m.Id;
    const title = titleOf(m);
    const pick = canSave(it)
      ? el('input', { type: 'checkbox', class: 'pick', 'aria-label': t('selectItem', title), onclick: (e) => togglePick(id, e) })
      : el('span', { class: 'pick' });
    const iconButton = (glyph, text, onclick, cls) => el('button', {
      class: 'btn small icon-only ' + cls, type: 'button', title: text, 'aria-label': text, onclick,
    }, icon(glyph));
    const size = m.Width > 0 && m.Height > 0 ? `${m.Width} × ${m.Height}` : '';
    const file = [extTag(m.Suffix), m.Size > 0 && fileSize(m.Size)].filter(Boolean).join(' · ');
    let status = null;
    const acts = [];
    if (it.state === 'saving') {
      status = el('span', { class: 'asset-status', text: it.queued ? t('queued') : (it.progress || t('preparing')) });
      acts.push(iconButton('close', t('cancel'), () => act('/api/items/cancel', id), 'ghost'));
    } else if (it.state === 'saved') {
      status = el('span', { class: 'asset-status saved-mark' }, icon('check'), t('downloaded'));
      acts.push(iconButton('folder', t('showInFolder'), () => act('/api/items/reveal', id), 'ghost'));
    } else {
      if (it.state === 'error') status = el('span', { class: 'asset-status failed', title: it.error, text: t('downloadFailed') });
      acts.push(iconButton('link', t('copyLink'), () => copyLink(linkOf(m)), 'ghost copy-link'),
        iconButton('download', t(it.state === 'error' ? 'retry' : 'download'), () => act('/api/items/save', id), 'tonal'));
    }
    return el('li', { class: 'asset' }, pick, thumb,
      el('div', { class: 'asset-foot' },
        el('div', { class: 'asset-info', title: [title, sourceName(foundSource(m)), linkOf(m)].filter(Boolean).join('\n') },
          el('div', { class: 'asset-size num', text: size || file }),
          status || (size && el('div', { class: 'asset-file num', text: file }))),
        ...acts));
  }

  function actions(it) {
    const id = it.media.Id;
    const box = el('div', { class: 'item-actions' });
    const link = linkOf(it.media);
    if (link) {
      box.append(el('button', {
        class: 'btn ghost small icon-only copy-link', type: 'button', title: t('copyLink'), 'aria-label': t('copyLink'),
        onclick: () => copyLink(link),
      }, icon('link')));
    }
    if (it.state === 'saving') {
      box.append(el('span', { class: 'progress-text', text: it.queued ? t('queued') : (it.progress || t('preparing')) }),
        button(t('cancel'), () => act('/api/items/cancel', id), 'ghost'));
    } else if (it.state === 'saved') {
      box.append(el('span', { class: 'saved-mark' }, icon('check'), t('downloaded')),
        button(t('open'), () => act('/api/items/open', id)),
        button(t('showInFolder'), () => act('/api/items/reveal', id), 'ghost'));
    } else {
      box.append(button(t(it.state === 'error' ? 'retry' : 'download'), () => act('/api/items/save', id), 'tonal', 'download'));
    }
    return box;
  }

  async function act(path, id) {
    try {
      await api(path, { id });
    } catch (e) {
      toast(e.message);
    }
  }

  // copyLink 把条目的地址放进剪贴板。窗口里用 Wails 的剪贴板, 浏览器里用网页的剪贴板接口。
  async function copyLink(link) {
    try {
      if (window.runtime && window.runtime.ClipboardSetText) {
        if (!(await window.runtime.ClipboardSetText(link))) throw new Error('clipboard');
      } else if (navigator.clipboard && navigator.clipboard.writeText) {
        await navigator.clipboard.writeText(link);
      } else {
        const area = el('textarea', { readonly: true, class: 'offscreen' });
        area.value = link;
        document.body.append(area);
        area.select();
        const ok = document.execCommand('copy');
        area.remove();
        if (!ok) throw new Error('clipboard');
      }
      toast(t('linkCopied'));
    } catch {
      toast(t('copyFailed'));
    }
  }

  // ---- 勾选与批量下载 ----

  function togglePick(id, e) {
    const on = e.target.checked;
    const set = (x) => (on ? state.selected.add(x) : state.selected.delete(x));
    if (e.shiftKey && state.anchor && state.anchor !== id) {
      const ids = shownFound().filter(canSave).map((it) => it.media.Id);
      const i = ids.indexOf(state.anchor), j = ids.indexOf(id);
      if (i >= 0 && j >= 0) ids.slice(Math.min(i, j), Math.max(i, j) + 1).forEach(set);
    }
    set(id);
    state.anchor = id;
    render();
  }

  function pickAll() {
    const ids = shownFound().filter(canSave).map((it) => it.media.Id);
    const allOn = ids.length > 0 && ids.every((id) => state.selected.has(id));
    state.selected = new Set(allOn ? [] : ids);
    state.anchor = null;
    render();
  }

  function clearPick() {
    state.selected.clear();
    state.anchor = null;
    render();
  }

  // downloadSelected 按列表里的先后下载勾选的条目。程序同时只下载几条, 其余的显示「排队中」。
  async function downloadSelected() {
    const ids = shownFound().map((it) => it.media.Id).filter((id) => state.selected.has(id));
    const started = state.view === 'assets' ? 'imagesStarted' : 'batchStarted';
    clearPick();
    try {
      const r = await api('/api/items/save-many', { ids });
      // 告诉用户开始了几条、跳过了几条 (勾选后才下载完或开始下载的)。
      if (r.started || r.skipped) toast(t(started, r.started || 0, r.skipped || 0));
    } catch (e) {
      toast(e.message);
    }
  }

  // ---- 已下载 ----

  let libRequest = null;
  // loadLibrary 重新读已下载的列表; 正在读时不重复发请求, 读完再读一次。
  function loadLibrary() {
    if (libRequest) {
      libRequest.again = true;
      return;
    }
    libRequest = { again: false };
    api('/api/library')
      .then((lib) => {
        state.library = lib;
        state.libVersion++;
        render();
      })
      .catch((e) => toast(e.message))
      .finally(() => {
        const again = libRequest.again;
        libRequest = null;
        if (again) loadLibrary();
      });
  }

  let libTimer = 0;
  function loadLibrarySoon() {
    clearTimeout(libTimer);
    libTimer = setTimeout(loadLibrary, 400);
  }

  const SORTS = {
    title: { text: true, get: (x) => x.title },
    source: { text: true, get: (x) => sourceName(x.source) },
    author: { text: true, get: (x) => x.author || '' },
    duration: { get: (x) => x.duration || 0 },
    size: { get: (x) => x.size || 0 },
    saved: { get: (x) => x.saved },
  };

  function sortedLibrary() {
    const lib = state.library;
    const items = lib.items.filter((x) => (state.kind === 'all' || x.kind === state.kind)
      && (!state.source || x.source === state.source)
      && matchesQuery(x.title, x.author || '', sourceName(x.source), x.file, x.url || ''));
    const { key, desc } = state.sort;
    const s = SORTS[key];
    const cmp = s.text
      ? (a, b) => s.get(a).localeCompare(s.get(b), locale()) || b.saved - a.saved
      : (a, b) => s.get(a) - s.get(b) || b.saved - a.saved;
    return items.sort((a, b) => (desc ? cmp(b, a) : cmp(a, b)));
  }

  function savedEmpty(lib) {
    if (state.query) return searchEmpty();
    if (lib.items.length) return filterEmpty(true);
    return {
      key: 'none\u0001' + lib.dir + '\u0001' + lang,
      build: () => emptyState({
        glyph: 'folder', title: t('nothingSaved'),
        text: t('nothingSavedText', el('span', { class: 'nobr', title: lib.dir, text: shortPath(lib.dir) })),
        actions: [button(t('goToFound'), () => setView('found'))],
      }),
    };
  }

  let savedSig = '';
  function renderSaved() {
    const lib = state.library;
    for (const b of document.querySelectorAll('[data-sort]')) {
      if (b.dataset.sort === state.sort.key) b.dataset.dir = state.sort.desc ? 'desc' : 'asc';
      else delete b.dataset.dir;
    }
    if (!lib) {
      $('viewCount').textContent = '';
      $('savedTable').hidden = true;
      showEmpty('savedEmpty', null);
      return;
    }
    const items = sortedLibrary();
    $('viewCount').textContent = items.length ? String(items.length) : '';
    if (!items.length) {
      $('savedTable').hidden = true;
      savedSig = '';
      showEmpty('savedEmpty', savedEmpty(lib));
      return;
    }
    showEmpty('savedEmpty', null);
    $('savedTable').hidden = false;
    // 可下载里有新条目时也会重新渲染; 已下载的列表没变就不重建, 免得行在指针下闪动。
    const sig = [state.libVersion, state.kind, state.source, state.query, state.sort.key, state.sort.desc].join('\u0001');
    if (sig === savedSig) return;
    savedSig = sig;
    if (state.sort.key !== 'saved') {
      $('savedRows').replaceChildren(...items.map((it) => savedRow(it, false)));
      return;
    }
    // 按下载时间排序时分组, 条目多了也容易找到某一段时间下载的。
    const nodes = [];
    let group = null;
    for (const it of items) {
      const name = dateGroup(it.saved);
      if (!group || group.name !== name) {
        group = { name, n: 0, count: el('span', { class: 'num' }) };
        nodes.push(el('li', { class: 'sgroup', role: 'presentation' }, name, group.count));
      }
      group.n++;
      group.count.textContent = String(group.n);
      nodes.push(savedRow(it, true));
    }
    $('savedRows').replaceChildren(...nodes);
  }

  function savedRow(it, grouped) {
    const open = () => libAct('/api/library/open', it.id);
    return el('li', {
      class: 'srow',
      tabindex: '0',
      ondblclick: (e) => { if (!e.target.closest('button')) open(); },
      onkeydown: (e) => { if (e.key === 'Enter' && e.target === e.currentTarget) open(); },
    },
    el('span', { class: 'sicon' }, icon(isKind(it.kind) ? it.kind : 'file')),
    el('span', { class: 'stitle', title: `${it.title}\n${it.file}`, text: it.title }),
    el('span', { class: 'scell c-src', text: sourceName(it.source) }),
    el('span', { class: 'scell c-author', title: it.author || null, text: it.author || '' }),
    el('span', { class: 'scell c-dur num', text: it.duration > 0 ? duration(it.duration) : '' }),
    el('span', { class: 'scell c-size num', text: it.size > 0 ? fileSize(it.size) : '' }),
    el('span', { class: 'scell c-date', title: new Date(it.saved).toLocaleString(locale(), lang === 'en' ? {} : { hour12: false }), text: shortDate(it.saved, grouped) }),
    el('span', { class: 'srow-actions' },
      button(t('open'), open, 'small'),
      button(t('showInFolder'), () => libAct('/api/library/reveal', it.id), 'ghost small'),
      it.url && button(t('originalPage'), () => openURL(it.url), 'ghost small')));
  }

  async function libAct(path, id) {
    try {
      await api(path, { id });
    } catch (e) {
      toast(e.message);
      loadLibrary(); // 文件可能被移走了, 重新读一次
    }
  }

  function setSort(key) {
    if (state.sort.key === key) state.sort.desc = !state.sort.desc;
    else state.sort = { key, desc: !SORTS[key].text };
    render();
  }

  // ---- 设置 ----

  // renderSettings 把设置填进设置页。正在输入的框和没保存成功的框不改, 免得冲掉用户写的内容。
  function renderSettings() {
    const s = state.app;
    const cfg = s.settings;
    const active = document.activeElement;
    const fill = (input, value) => {
      if (input !== active && input.getAttribute('aria-invalid') !== 'true') input.value = value;
    };
    // 应用窗口里用系统的选择文件夹窗口; 在浏览器里打开时直接填写路径。
    $('saveDirText').hidden = !s.choose_dir;
    $('chooseDirBtn').hidden = !s.choose_dir;
    $('saveDir').hidden = s.choose_dir;
    $('saveDirHint').hidden = s.choose_dir;
    $('saveDirText').textContent = cfg.save_dir || '';
    fill($('saveDir'), cfg.save_dir || '');
    if ($('quality') !== active) $('quality').value = String(cfg.quality || 0);
    fill($('upstream'), cfg.upstream_proxy || '');
    $('downloadProxy').checked = !!cfg.download_proxy;
    if ($('language') !== active) $('language').value = cfg.lang || '';
    renderMoreSettings(s, fill);
    renderPlugins();
    $('certStatus').replaceChildren(s.trusted
      ? el('span', { class: 'cert-ok' }, icon('check'), t('certTrusted'))
      : el('span', { class: 'cert-bad' }, icon('alert'), t('certUntrusted')));
    $('certInstall').hidden = s.trusted;
    $('aboutVersion').textContent = s.version === 'dev' ? t('devBuild') : 'v' + s.version;
    $('aboutUpdate').hidden = !s.update;
    if (s.update) $('aboutUpdate').textContent = t('downloadVersion', s.update.version);
    $('aboutAddr').textContent = s.listen && s.listen !== s.addr ? t('addrListening', s.addr, s.listen) : s.addr;
  }

  // renderMoreSettings 填写启动时开启代理、上游代理的开关、下载选项、监听地址与解密规则。
  function renderMoreSettings(s, fill) {
    const cfg = s.settings;
    $('autoCapture').checked = !!cfg.auto_capture;
    $('upstreamOn').checked = !!cfg.upstream_enabled;
    fill($('filenameLen'), String(cfg.filename_len || 80));
    $('filenameTime').checked = !!cfg.filename_time;
    $('transcodeHevc').checked = !!cfg.transcode_hevc;
    $('subtitles').checked = !!cfg.subtitles;
    fill($('segments'), String(cfg.segments || 4));
    fill($('userAgent'), cfg.user_agent || '');
    fill($('useHeaders'), cfg.use_headers || '');
    fill($('listenHost'), cfg.listen_host || '');
    fill($('listenPort'), String(cfg.port || ''));
    fill($('mitmRules'), cfg.mitm_rules || '');
    $('restartNote').hidden = !s.restart_needed;
    if (s.restart_needed) {
      const host = cfg.listen_host.includes(':') ? '[' + cfg.listen_host + ']' : cfg.listen_host;
      $('restartNote').textContent = t('restartNote', host + ':' + cfg.port);
    }
  }

  // renderPlugins 列出专用插件与各自能下载的内容。没有翻译的插件用程序报的名称。
  let pluginsSig = '';
  function renderPlugins() {
    const list = state.app.adapters || [];
    const sig = lang + '\u0001' + list.map((a) => a.name).join(',');
    if (sig === pluginsSig) return;
    pluginsSig = sig;
    $('plugins').replaceChildren(...list.map((a) => {
      const key = 'plugin.' + a.name;
      return el('div', { class: 'setting' }, el('div', { class: 'setting-text' },
        el('div', { class: 'setting-label', text: has(key) ? t(key) : a.title }),
        has(key + '.desc') && el('div', { class: 'setting-hint', text: t(key + '.desc') })));
    }));
  }

  // saveSettings 保存一项设置。接口只改给出的项, 其余保持原样。
  async function saveSettings(patch, input, errId) {
    try {
      const s = await api('/api/settings', patch);
      if (input) input.removeAttribute('aria-invalid');
      if (errId) $(errId).textContent = '';
      applyState(s);
    } catch (e) {
      if (input) input.setAttribute('aria-invalid', 'true');
      if (errId) $(errId).textContent = e.message;
      else toast(e.message);
      render();
    }
  }

  // bindMoreSettings 绑定 renderMoreSettings 填写的那些设置。数字框写的不是整数时原样交给服务端, 由它报错。
  function bindMoreSettings() {
    const num = (id) => {
      const v = $(id).value.trim();
      return /^\d+$/.test(v) ? Number(v) : -1;
    };
    const onChange = (id, patch, errId) => $(id).addEventListener('change', () => saveSettings(patch(), errId ? $(id) : null, errId));
    onChange('autoCapture', () => ({ auto_capture: $('autoCapture').checked }));
    onChange('upstreamOn', () => ({ upstream_enabled: $('upstreamOn').checked }));
    onChange('filenameLen', () => ({ filename_len: num('filenameLen') }), 'filenameLenErr');
    onChange('filenameTime', () => ({ filename_time: $('filenameTime').checked }));
    onChange('transcodeHevc', () => ({ transcode_hevc: $('transcodeHevc').checked }));
    onChange('subtitles', () => ({ subtitles: $('subtitles').checked }));
    onChange('segments', () => ({ segments: num('segments') }), 'segmentsErr');
    onChange('userAgent', () => ({ user_agent: $('userAgent').value }), 'userAgentErr');
    onChange('useHeaders', () => ({ use_headers: $('useHeaders').value }), 'useHeadersErr');
    onChange('listenHost', () => ({ listen_host: $('listenHost').value }), 'listenHostErr');
    onChange('listenPort', () => ({ port: num('listenPort') }), 'listenPortErr');
    onChange('mitmRules', () => ({ mitm_rules: $('mitmRules').value }), 'mitmRulesErr');
    $('mitmReset').addEventListener('click', () => {
      $('mitmRules').value = state.app.default_mitm_rules;
      saveSettings({ mitm_rules: $('mitmRules').value }, $('mitmRules'), 'mitmRulesErr');
    });
  }

  // setLang 换界面语言: 页面里写死的文字换一遍, 缓存的行与说明作废, 整页重新绘制。
  function setLang(next) {
    lang = next === 'en' ? 'en' : 'zh';
    translatePage();
    rows.clear();
    sourcesKey = '';
    pluginsSig = '';
    savedSig = '';
    $('filters').dataset.key = '';
    $('foundEmpty').dataset.key = '';
    $('savedEmpty').dataset.key = '';
  }

  async function chooseDir() {
    try {
      const r = await api('/api/folder/choose', {});
      if (r.path) await saveSettings({ save_dir: r.path }, null, 'saveDirErr');
    } catch (e) {
      $('saveDirErr').textContent = e.message;
    }
  }

  // ---- 切换 ----

  function setView(view) {
    if (state.view === view) return;
    state.view = view;
    if (view !== 'settings' && view !== state.listView) {
      // 素材的来源是各个网站, 与另外两个列表对不上, 进出素材时取消筛选; 可下载里没有图片这一类。
      if (view === 'assets' || state.listView === 'assets') state.source = '';
      if (view === 'assets' || (view === 'found' && state.kind === 'image')) markKind('all');
      state.listView = view;
      $('list').replaceChildren();
    }
    state.selected.clear();
    state.anchor = null;
    for (const b of document.querySelectorAll('[data-view]')) {
      const on = b.dataset.view === view;
      b.classList.toggle('active', on);
      if (on) b.setAttribute('aria-current', 'true');
      else b.removeAttribute('aria-current');
    }
    if (view === 'saved') loadLibrary();
    render();
  }

  function setScope(scope) {
    state.scope = scope;
    for (const b of document.querySelectorAll('[data-scope]')) b.setAttribute('aria-selected', String(b.dataset.scope === scope));
    render();
  }

  // ---- 「可下载」列表上方的开关与排序 ----

  // renderListSwitches 让网页宽松的开关与程序的状态一致。
  function renderListSwitches() {
    const s = state.app;
    if (!s) return;
    $('relaxWebpage').checked = !!(s.settings && s.settings.relax_webpage);
  }

  // setRelaxWebpage 打开或关闭网页宽松; 失败时拨回原处。
  async function setRelaxWebpage(input) {
    const on = input.checked;
    try {
      applyState(await api('/api/relax-webpage', { on }));
      if (on) toast(t('relaxWebpageOn'));
    } catch (e) {
      input.checked = !on;
      toast(e.message);
    }
  }

  function setFoundSort(sort) {
    state.foundSort = sort;
    render();
  }

  function setAssetSize(px) {
    state.assetSize = px;
    $('assetSize').value = String(px);
    render();
  }

  // markKind 记下选中的类型, 不重新绘制。
  function markKind(kind) {
    state.kind = kind;
    for (const b of document.querySelectorAll('[data-kind]')) {
      const on = b.dataset.kind === kind;
      b.classList.toggle('active', on);
      if (on) b.setAttribute('aria-current', 'true');
      else b.removeAttribute('aria-current');
    }
  }

  function setKind(kind) {
    markKind(kind);
    if (state.view === 'settings') setView(state.listView);
    else render();
  }

  function setSource(source) {
    state.source = source;
    if (state.view === 'settings') setView(state.listView);
    else render();
  }

  function clearFilters() {
    state.source = '';
    setKind('all');
  }

  function clearSearch() {
    $('search').value = '';
    state.query = '';
    render();
  }

  // ---- 实时更新 ----

  function onEvent(ev) {
    if (ev.type === 'entry' || ev.type === 'viewed') {
      const id = ev.data.media.Id;
      const prev = state.items.get(id);
      if (!prev) {
        state.order.unshift(id);
        state.fresh.add(id);
      } else if (ev.type === 'viewed') {
        // 刚浏览的图集移到最前面, 与服务端列表的先后一致。
        state.order = [id, ...state.order.filter((x) => x !== id)];
        state.fresh.add(id);
      }
      state.items.set(id, ev.data);
      if (ev.data.state === 'saved' && (!prev || prev.state !== 'saved')) loadLibrarySoon();
      scheduleRender();
    } else if (ev.type === 'cleared') {
      rows.clear();
      loadItems().catch((e) => toast(e.message));
    } else if (ev.type === 'state') {
      loadState().catch((e) => toast(e.message));
    }
  }

  function subscribe() {
    const ready = () => loadState().then(loadItems).then(loadLibrary).catch((e) => toast(e.message));
    if (inWindow) {
      window.runtime.EventsOn('kd:event', onEvent);
      ready();
      return;
    }
    const es = new EventSource('/api/events');
    es.onopen = ready;
    es.onmessage = (msg) => {
      try {
        onEvent(JSON.parse(msg.data));
      } catch (e) {
        console.error(e);
      }
    };
  }

  // ---- 绑定 ----

  translatePage();
  for (const node of document.querySelectorAll('[data-icon]')) node.prepend(icon(node.dataset.icon));

  const openFolder = () => api('/api/folder/open', {}).catch((e) => toast(e.message));
  const openUpdate = () => state.app && state.app.update && openURL(state.app.update.page);

  $('proxyBtn').addEventListener('click', toggleProxy);
  $('wechatNoteClose').addEventListener('click', () => api('/api/wechat-note/dismiss', {}).then(applyState).catch((e) => toast(e.message)));
  $('bannerInstall').addEventListener('click', installCert);
  $('bannerCheck').addEventListener('click', checkCert);
  $('certInstall').addEventListener('click', installCert);
  $('confirmOk').addEventListener('click', () => $('confirm').close('ok'));
  $('confirmCancel').addEventListener('click', () => $('confirm').close('cancel'));
  $('savedFolderBtn').addEventListener('click', openFolder);
  $('openDirBtn').addEventListener('click', openFolder);
  $('chooseDirBtn').addEventListener('click', chooseDir);
  $('updateBtn').addEventListener('click', openUpdate);
  $('aboutUpdate').addEventListener('click', openUpdate);
  $('saveDir').addEventListener('change', () => saveSettings({ save_dir: $('saveDir').value }, $('saveDir'), 'saveDirErr'));
  // 第一次填上游代理地址时顺带启用它: 与没有「启用」这一项时一样, 填了就用。
  $('upstream').addEventListener('change', () => {
    const v = $('upstream').value, cfg = state.app.settings;
    const turnOn = !cfg.upstream_proxy && v.trim() !== '' && !cfg.upstream_enabled;
    saveSettings(turnOn ? { upstream_proxy: v, upstream_enabled: true } : { upstream_proxy: v }, $('upstream'), 'upstreamErr');
  });
  $('quality').addEventListener('change', () => saveSettings({ quality: Number($('quality').value) }));
  $('language').addEventListener('change', () => saveSettings({ lang: $('language').value }));
  $('projectLink').addEventListener('click', () => openURL($('projectLink').dataset.url));
  $('downloadProxy').addEventListener('change', () => saveSettings({ download_proxy: $('downloadProxy').checked }));
  bindMoreSettings();
  // 清空只移除列表里的条目，已下载的文件不受影响，重新打开网页内容会再出现，所以不再先问一句。
  $('clearBtn').addEventListener('click', () => {
    api('/api/items/clear', { assets: state.view === 'assets' }).catch((e) => toast(e.message));
  });
  $('relaxWebpage').addEventListener('change', (e) => setRelaxWebpage(e.target));
  $('assetSize').addEventListener('change', (e) => setAssetSize(Number(e.target.value)));
  $('foundSort').addEventListener('change', (e) => setFoundSort(e.target.value));
  $('lightbox').addEventListener('click', () => $('lightbox').close());
  $('lightbox').addEventListener('close', () => $('lightboxImg').removeAttribute('src'));
  $('pickAll').addEventListener('click', pickAll);
  $('downloadSelected').addEventListener('click', downloadSelected);
  $('clearPick').addEventListener('click', clearPick);
  for (const b of document.querySelectorAll('[data-view]')) b.addEventListener('click', () => setView(b.dataset.view));
  for (const b of document.querySelectorAll('[data-scope]')) b.addEventListener('click', () => setScope(b.dataset.scope));
  for (const b of document.querySelectorAll('[data-kind]')) b.addEventListener('click', () => setKind(b.dataset.kind));
  for (const b of document.querySelectorAll('[data-sort]')) b.addEventListener('click', () => setSort(b.dataset.sort));
  for (const b of document.querySelectorAll('[data-reveal]')) {
    b.addEventListener('click', () => api('/api/reveal', { what: b.dataset.reveal }).catch((e) => toast(e.message)));
  }
  $('search').addEventListener('input', (e) => {
    state.query = e.target.value.trim();
    render();
  });
  $('search').addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && $('search').value) {
      e.preventDefault();
      e.stopPropagation();
      clearSearch();
    }
  });

  const typing = (t) => t instanceof HTMLElement && (t.isContentEditable || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT'
    || (t.tagName === 'INPUT' && !['checkbox', 'radio', 'button'].includes(t.type)));

  document.addEventListener('keydown', (e) => {
    if ($('confirm').open || $('lightbox').open) return;
    if (e.key === 'Escape' && state.selected.size) {
      clearPick();
      return;
    }
    if (!(e.metaKey || e.ctrlKey) || e.altKey) return;
    const k = e.key.toLowerCase();
    if (k === 'f') {
      e.preventDefault();
      if (state.view === 'settings') setView(state.listView);
      $('search').focus();
      $('search').select();
    } else if (k === ',') {
      e.preventDefault();
      setView('settings');
    } else if (k === '1' || k === '2' || k === '3') {
      e.preventDefault();
      setView({ 1: 'found', 2: 'assets', 3: 'saved' }[k]);
    } else if (k === 'a' && (state.view === 'found' || state.view === 'assets') && !typing(e.target)) {
      e.preventDefault();
      const ids = shownFound().filter(canSave).map((it) => it.media.Id);
      state.selected = new Set(ids);
      render();
    }
  });
  // 回到窗口时重读已下载: 文件可能在文件夹里被移走或删除了。
  window.addEventListener('focus', () => {
    if (state.view === 'saved') loadLibrary();
  });

  subscribe();
})();
