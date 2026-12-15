// ---------- 语法高亮 ----------
// 给文件挑一套规则（go / ts / java），用一个大正则按顺序切词：注释、字符串、关键字、字面量、内建、类型、数字、函数调用。
// 逐行处理，不管跨行的块注释和模板字符串——读代码够用，不值得为它引几百 K 的高亮库。
// 规则里的分组只能用 (?:...)，外层按规则顺序给每组编号，靠它知道命中的是哪一类。
const HL_RULES = {
  go: [
    ['c', /\/\*.*?\*\//], ['c', /\/\/.*/],
    ['s', /"(?:[^"\\]|\\.)*"/], ['s', /`[^`]*`/], ['s', /'(?:[^'\\]|\\.)*'/],
    ['k', /\b(?:break|case|chan|const|continue|default|defer|else|fallthrough|for|func|go|goto|if|import|interface|map|package|range|return|select|struct|switch|type|var)\b/],
    ['n', /\b(?:true|false|nil|iota)\b/],
    ['b', /\b(?:append|cap|close|complex|copy|delete|imag|len|make|new|panic|print|println|real|recover)\b/],
    ['t', /\b(?:[A-Z][A-Za-z0-9_]*|any|bool|byte|complex64|complex128|error|int|int8|int16|int32|int64|rune|string|uint|uint8|uint16|uint32|uint64|uintptr|float32|float64)\b/],
    ['n', /\b(?:0[xX][0-9a-fA-F_]+|\d[\d_]*(?:\.\d+)?(?:[eE][+-]?\d+)?i?)\b/],
    ['f', /[A-Za-z_][A-Za-z0-9_]*(?=\s*\()/],
  ],
  ts: [
    ['c', /\/\*.*?\*\//], ['c', /\/\/.*/],
    ['s', /"(?:[^"\\]|\\.)*"/], ['s', /'(?:[^'\\]|\\.)*'/], ['s', /`(?:[^`\\]|\\.)*`/],
    ['k', /\b(?:abstract|as|async|await|break|case|catch|class|const|continue|declare|default|delete|do|else|enum|export|extends|finally|for|from|function|get|if|implements|import|in|instanceof|interface|is|keyof|let|module|namespace|new|of|private|protected|public|readonly|return|satisfies|set|static|super|switch|this|throw|try|type|typeof|undefined|var|void|while|yield)\b/],
    ['n', /\b(?:true|false|null)\b/],
    ['t', /\b(?:[A-Z][A-Za-z0-9_]*|boolean|number|string|object|symbol|bigint|never|unknown)\b/],
    ['n', /\b(?:0[xX][0-9a-fA-F_]+|\d[\d_]*(?:\.\d+)?(?:[eE][+-]?\d+)?)n?\b/],
    ['f', /[A-Za-z_$][A-Za-z0-9_$]*(?=\s*\()/],
  ],
  // Java：修饰字和注解按关键字色，类型靠大写开头和基本类型认
  java: [
    ['c', /\/\*.*?\*\//], ['c', /\/\/.*/],
    ['s', /"(?:[^"\\]|\\.)*"/], ['s', /'(?:[^'\\]|\\.)*'/],
    ['k', /@[A-Za-z_][\w.]*/],
    ['k', /\b(?:abstract|assert|boolean|break|byte|case|catch|char|class|const|continue|default|do|double|else|enum|extends|final|finally|float|for|goto|if|implements|import|instanceof|int|interface|long|native|new|package|permits|private|protected|public|record|return|sealed|short|static|strictfp|super|switch|synchronized|this|throw|throws|transient|try|var|void|volatile|while|yield)\b/],
    ['n', /\b(?:true|false|null)\b/],
    ['t', /\b(?:[A-Z][A-Za-z0-9_]*|boolean|byte|char|double|float|int|long|short|void|var)\b/],
    ['n', /\b(?:0[xX][0-9a-fA-F_]+|0[bB][01_]+|\d[\d_]*(?:\.\d[\d_]*)?(?:[eE][+-]?\d+)?[lLfFdD]?)\b/],
    ['f', /[A-Za-z_][A-Za-z0-9_]*(?=\s*\()/],
  ],
};
const HL = {};
for (const lang of Object.keys(HL_RULES)) {
  HL[lang] = {
    re: new RegExp(HL_RULES[lang].map(r => '(' + r[1].source + ')').join('|'), 'g'),
    cls: HL_RULES[lang].map(r => r[0]),
  };
}
// 按文件的扩展名挑规则，不按仓库的语言。仓库里不只有插件解析的那一种代码：Go 仓库里有模板、Markdown、脚本，
// 拿 Go 的规则去高亮它们只会出一堆莫名其妙的颜色。认不出的扩展名（Makefile、Dockerfile、.md）不高亮
const EXT_LANG = { go: 'go', java: 'java', ts: 'ts', tsx: 'ts', mts: 'ts', cts: 'ts', js: 'ts', jsx: 'ts', mjs: 'ts', cjs: 'ts' };
function hlLang(file) {
  // 返回语言名，highlight 里再拿它去 HL 里取编译好的规则
  return EXT_LANG[file.slice(file.lastIndexOf('.') + 1).toLowerCase()] || '';
}
// 制表符原样留着（复制出来还是原文件的内容）。浏览器默认从整行最左边数制表符停靠位，
// 行号占了七八个字符宽，一级缩进就只剩不到一格；所以把代码单独放进一个内联块 .code，
// 停靠位就从代码的起点算，宽度在样式里定成 4 格（见 20-style-code.css 的 .code）
function codeHtml(line, lang) {
  return '<span class="code">' + highlight(line, lang) + '</span>';
}
// diff 行的第一个字符是 +、- 或空格，代码从第二个字符起；头尾的元信息行不高亮
function codePart(l, cls) {
  return (cls === 'add' || cls === 'del' || cls === 'ctx') && l.length ? esc(l[0]) + codeHtml(l.slice(1), hlLang(code && code.file)) : esc(l);
}
function highlight(line, lang) {
  const h = HL[lang];
  if (!h) return esc(line);
  let out = '', last = 0, m;
  h.re.lastIndex = 0;
  while ((m = h.re.exec(line))) {
    if (m.index > last) out += esc(line.slice(last, m.index));
    let g = 1;
    while (g < m.length && m[g] === undefined) g++;
    out += '<span class="tk-' + h.cls[g - 1] + '">' + esc(m[0]) + '</span>';
    last = m.index + m[0].length;
    if (m[0].length === 0) h.re.lastIndex++;
  }
  if (last < line.length) out += esc(line.slice(last));
  return out;
}
// ---------- 文件窗口 ----------
// 打开文件时地图让位：左边看 diff，右边是这个文件最后的样子，详情列表当目录；关掉地图原样回来。
// 有文本改动的文件分成两栏并排：左 diff 右源码。两栏长度不一样，不做滚动联动
// （短的会被长的卡住），改成点 diff 里的行，源码跳到对应行。
const codePane = document.getElementById('codePane');
const codeTitle = document.getElementById('codeTitle');
const diffCol = document.getElementById('diffCol');
const diffHead = document.getElementById('diffHead');
const diffBody = document.getElementById('diffBody');
const srcHead = document.getElementById('srcHead');
const srcBody = document.getElementById('srcBody');
const colSplit = document.getElementById('colSplit');
const fileChangeSet = new Set(fileChanges.map(c => c.path));
// code 记着当前打开的是什么：file；line 是行号；side 说行号属于哪一版；ref 非空时源码读那个版本
let code = null;
// 开窗口时所在的页面位置。窗口开着时舞台是隐藏的，期间换过包，fit 会被跳过，
// 关的时候靠它判断地图要不要重新适配。
let paneCtx = null;
// 每次打开加一。两个请求异步回来只认最新那次，快速连点不会串内容。
let codeSeq = 0;

async function openSrc(file, line, ref) {
  if (!file) return;
  code = { file, line: line || 0, side: 'new', ref: ref || '' };
  await renderFile();
}

async function openDiff(file, line, side) {
  if (!file) return;
  side = side || 'new';
  // 旧版本的行号只在基线版本里有意义，源码也跟着读基线
  code = { file, line: line || 0, side, ref: side === 'old' ? (DATA.baseRef || '') : '' };
  await renderFile();
}

// 关掉文件窗口。这一条历史是文件窗口自己压的（状态里带着 file，见 45-history.js 的 syncHistory），关窗口就等价于后退一步：
// 刚才那一页原样回来（选中的包不变），前进键还能回到文件。页面是直接带着文件地址打开的、前面没有可退的那一条，
// 才原地改地址。inPlace 为真表示正按浏览器的前进后退恢复页面，这时也只能原地关
function closeCode(inPlace) {
  if (!codePane.classList.contains('on')) return;
  const st = history.state;
  if (!inPlace && st && st.fathom && st.file) { history.back(); return; }
  codePane.classList.remove('on');
  document.body.classList.remove('viewing-code');
  // 文件窗口关了：右栏里的类型、函数回到不按文件分的样子
  syncPanelFile();
  code = null;
  markActive();
  if (paneCtx && (paneCtx.pkg !== selectedPkg || paneCtx.mode !== mode)) { render(); fit(); }
  paneCtx = null;
  // 正按前进后退恢复页面（或者第一次打开）时不写历史：这一刻页面还停在离开前的那一页，
  // 拿它的状态去算地址和键会算错，会把落到的那一条当成「换了一屏」再压一条。落到的那一条自己的地址和状态才是对的
  if (restoring) return;
  syncHistory();
  renderCrumb();
}

// ---------- 左右并排 ----------
// 文件窗口有两种看法，顶上切换：diff 对照（左边 diff、右边对照最终代码）和左右并排（左边改动之前的代码、右边改动以后的代码，逐行对齐）。
// 选哪种记在 localStorage 里，不分仓库、不分对比，也不进地址；默认是 diff 对照
const CODE_MODE_KEY = 'fathom.code.mode';
let codeMode = 'diff';
try { if (localStorage.getItem(CODE_MODE_KEY) === 'side') codeMode = 'side'; } catch (e) { /* 读不到就用默认 */ }
const codeModeEl = document.getElementById('codeMode');
const sideBody = document.getElementById('sideBody');
const sideOldVer = document.getElementById('sideOldVer');
const sideNewVer = document.getElementById('sideNewVer');
const sideView = document.getElementById('sideView');
// 当前这个文件两端的内容和 diff，换文件时清空。请求回来时填上；切换模式只换渲染，不重新请求已经拿到的数据。
// base / target / diff 没取到以前是 null，取过了就是字符串（读失败是空串，比如新增的文件没有改动之前的那一版）
let sideData = null;
function applyCodeMode() {
  codePane.classList.toggle('side-mode', codeMode === 'side');
  codeModeEl.querySelectorAll('button').forEach(b => b.classList.toggle('on', b.dataset.mode === codeMode));
  if (codeMode === 'side') { ensureSideData(); renderSide(); }
}
codeModeEl.addEventListener('click', ev => {
  const b = ev.target.closest('button[data-mode]');
  if (!b || b.dataset.mode === codeMode) return;
  codeMode = b.dataset.mode;
  try { localStorage.setItem(CODE_MODE_KEY, codeMode); } catch (e) { /* 记不下就算了 */ }
  applyCodeMode();
});
// 请求回来：记下这一份，数据齐了就画并排的那一栏
function sideGot(kind, text) {
  if (!sideData) return;
  sideData[kind] = text;
  renderSide();
}
// 并排那一栏要两端的内容。读源码的那一次请求拿到的已经是其中一端（删除的文件读的是改动之前的那一版，另一端不存在）；
// 另一端在这里补着取，只取一次
function ensureSideData() {
  const d = sideData;
  if (!code || !d || d.binary || d.pending) return;
  if (code.ref) { d.target = ''; return; }           // 看的是删除的文件：改动以后的那一版不存在
  if (d.base !== null) return;
  d.pending = true;
  // 基线没写就是最近一次提交。接口里 ref 留空会去读目标版本，所以这里要写明 HEAD
  const ref = DATA.baseRef || 'HEAD';
  fetch(apiUrl('/api/file', { path: code.file, ref }))
    .then(r => { if (!r.ok) throw new Error('HTTP ' + r.status); return r.text(); })
    .then(t => { d.pending = false; sideGot('base', t); },
          () => { d.pending = false; sideGot('base', ''); });   // 新增的文件没有改动之前的那一版，当空的
}
// 文件内容按行切开。最后一行是文件结尾的换行切出来的空串，不算一行
function sideLines(text) {
  if (text === '') return [];            // 没有这一端：新增的文件没有改动之前的那一版，删除的文件没有改动以后的那一版
  const a = text.split('\n');
  if (a.length > 1 && a[a.length - 1] === '') a.pop();
  return a;
}
// 从 unified diff 里取出各个改动块：从旧文件、新文件的第几行开始，块里每一行是删除、新增还是没改
function sideHunks(text) {
  if (!text || !text.trim()) return [];
  const hunks = [];
  text.split('\n').forEach(l => {
    const m = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(l);
    if (m) { hunks.push({ old: +m[1], neu: +m[2], lines: [] }); return; }
    const h = hunks[hunks.length - 1];
    if (!h) return;
    if (l.startsWith('-')) h.lines.push('-');
    else if (l.startsWith('+')) h.lines.push('+');
    else if (l.startsWith(' ')) h.lines.push(' ');
  });
  return hunks;
}
// 画左右并排。一行是左右两半：没改动的行左右一一对应；改动处里被删除的行只在左边、新增的行只在右边，
// 另一边留一个空的占位；一删一增挨着的按出现顺序配到同一行。
// 怎么对齐按 unified diff 算（改动块之外按行号一一对应），每一行的文字取自两端各自的文件
function renderSide() {
  const d = sideData;
  if (!code || !d || codeMode !== 'side') return;
  const baseName = sideName('base', DATA.diff ? DATA.diff.Base : (DATA.baseRef || ''));
  const targetName = sideName('target', DATA.diff ? DATA.diff.Target : '当前工作区');
  const scope = changeScope() ? '（' + changeScope() + '）' : '';
  sideOldVer.textContent = baseName;
  sideNewVer.textContent = targetName + scope;
  // 没有文本改动的文件没有 diff 可取：diff 保持 null 也算齐了
  const hasDiff = fileChangeSet.has(code.file) && !d.binary;
  if (d.base === null || d.target === null || (hasDiff && d.diff === null)) {
    sideBody.innerHTML = '<div class="side-msg">加载中…</div>';
    return;
  }
  if (d.binary) {
    sideBody.innerHTML = '<div class="side-msg">二进制文件，没有可以显示的文本，也没有文本对比。</div>';
    return;
  }
  const A = sideLines(d.base), B = sideLines(d.target);
  const rows = [];
  let oi = 0, ni = 0;          // 接下来该对上的是旧文件、新文件的第几行（从 0 数）
  let dels = [], adds = [];
  const flush = () => {
    const k = Math.max(dels.length, adds.length);
    for (let x = 0; x < k; x++) rows.push({ a: dels[x] === undefined ? null : dels[x], b: adds[x] === undefined ? null : adds[x], chg: true });
    dels = []; adds = [];
  };
  sideHunks(d.diff).forEach(h => {
    // 改动块之前的行按行号一一对应
    while (oi < h.old - 1 && ni < h.neu - 1) rows.push({ a: oi++, b: ni++, chg: false });
    oi = Math.max(oi, h.old - 1); ni = Math.max(ni, h.neu - 1);
    h.lines.forEach(t => {
      if (t === '-') dels.push(oi++);
      else if (t === '+') adds.push(ni++);
      else { flush(); rows.push({ a: oi++, b: ni++, chg: false }); }
    });
    flush();
  });
  // 最后一个改动块以后的行
  while (oi < A.length || ni < B.length) rows.push({ a: oi < A.length ? oi++ : null, b: ni < B.length ? ni++ : null, chg: false });
  const lang = hlLang(code.file);
  const cell = (side, idx, lines, r) => {
    if (idx === null) return '<span class="scell ' + side + ' gap"></span>';
    const changed = r.chg ? (side === 'old' ? ' del' : ' add') : '';
    const picked = code.line && idx + 1 === code.line && (code.ref ? side === 'old' : side === 'new');
    return '<span class="scell ' + side + changed + (picked ? ' pick' : '') + '"><span class="ln">' + (idx + 1) + '</span>' + codeHtml(lines[idx], lang) + '</span>';
  };
  sideBody.innerHTML = rows.map((r, i) => {
    // 改动块的第一行上面、最后一行下面各一条细线，块和块之间分得开
    const edge = (r.chg && !(rows[i - 1] && rows[i - 1].chg) ? ' b0' : '') + (r.chg && !(rows[i + 1] && rows[i + 1].chg) ? ' b1' : '');
    return '<div class="sr' + (r.chg ? ' chg' : '') + edge + '">' + cell('old', r.a, A, r) + cell('new', r.b, B, r) + '</div>';
  }).join('') || '<div class="side-msg">两边都是空文件。</div>';
  // 从符号跳过来时带着行号：滚到那一行，只滚这一次（后面数据陆续到齐重画时不再滚）
  if (!d.scrolled) {
    const row = sideBody.querySelector('.sr:has(.pick)');
    if (row) { d.scrolled = true; requestAnimationFrame(() => { sideView.scrollTop = row.offsetTop - 60; }); }
  }
}
applyCodeMode();


// 两个栏头：源码写的是哪个版本、停在第几行；diff 写的是哪两个版本比、改了多少行
function renderHeads(hasDiff) {
  const c = code;
  // 两端叫什么：暂存区那一端写「暂存区」，比的是暂存区时再写明是「已暂存」还是「未暂存」（见 70-header.js 的 sideName、changeScope）
  const baseName = sideName('base', DATA.diff ? DATA.diff.Base : '');
  const targetName = sideName('target', DATA.diff ? DATA.diff.Target : '当前工作区');
  const scope = changeScope() ? '（' + changeScope() + '）' : '';
  const cmp = DATA.diff ? `${baseName} → ${targetName}${scope}` : '';
  diffHead.innerHTML = hasDiff ? `<b>diff</b><span>${esc(cmp)}</span><span>${esc(changeNum(fileChanges.find(x => x.path === c.file)))}</span>` : '';
  // 右边这一栏的标题：改动以后的样子叫「对照最终代码」，后面跟着它是哪个版本；删除的文件显示的是删除之前的版本，标题写明。
  // 不叫「源码」：那样看不出它是改前还是改后
  const deleted = (fileChangeMap.get(c.file) || {}).status === 'D';
  const title = !c.ref ? '对照最终代码' : deleted ? '删除之前的代码' : '改动之前的代码';
  const ver = c.ref ? sideName('base', DATA.diff ? DATA.diff.Base : c.ref) : targetName + scope;
  srcHead.innerHTML = `<b>${title}</b><span>${esc(ver)}</span>` + (c.line ? `<span>第 ${c.line} 行</span>` : '');
}

function changeNum(c) {
  if (!c) return '';
  if (c.add < 0) return '二进制';
  return `+${c.add} −${c.del}`;
}

async function renderFile() {
  if (!codePane.classList.contains('on')) {
    paneCtx = { pkg: selectedPkg, mode };
    codePane.classList.add('on');
    document.body.classList.add('viewing-code');
  }
  // 窗口从关到开，这里压一条历史；开着的时候换文件只原地改地址，这一条记的是最后看的文件（见 45-history.js）
  // 按地址恢复出来的不算「刚打开」（见 closeCode 里同样的理由）
  if (!restoring) syncHistory();
  renderCrumb();
  const mine = ++codeSeq;
  const c = code;
  // 二进制文件（图片、字体…）没有可读的文本：源码和 diff 都不取，只说明一句
  const binary = (fileChanges.find(x => x.path === c.file) || { add: 0 }).add < 0;
  const hasDiff = fileChangeSet.has(c.file) && !binary;
  diffCol.classList.toggle('on', hasDiff);
  colSplit.classList.toggle('on', hasDiff);
  codeTitle.textContent = c.file;
  codeTitle.title = c.file;
  renderHeads(hasDiff);
  srcBody.innerHTML = binary ? '<div class="empty-diff">二进制文件，没有可以显示的文本，也没有文本对比。</div>' : '加载中…';
  if (hasDiff) diffBody.textContent = '加载中…';
  markActive();
  // 左右并排要用的数据：换文件就清空，下面几个请求回来时再填上（见 renderSide）
  // 右栏正显示着包的详情时，按现在打开的文件把类型、函数重新分组（见 60-panel.js）
  if (typeof syncPanelFile === 'function') syncPanelFile();
  sideData = { base: null, target: null, diff: null, binary, pending: false, scrolled: false };
  applyCodeMode();

  if (binary) return;
  // 出错时把服务端那句原因带出来（比如「基线里没有这个文件」）；r.text() 是个 Promise，直接拼上去只剩「[object Promise]」
  const get = url => fetch(url).then(async r => { if (!r.ok) throw new Error((await r.text()).trim() || ('HTTP ' + r.status)); return r.text(); });
  get(apiUrl('/api/file', { path: c.file, ref: c.ref, target: DATA.targetRef }))
    .then(t => { if (mine === codeSeq) { renderSrc(t); sideGot(code.ref ? 'base' : 'target', t); } },
          e => { if (mine === codeSeq) { srcBody.textContent = '读取失败：' + e.message; sideGot(code.ref ? 'base' : 'target', ''); } });
  if (hasDiff) {
    get(apiUrl('/api/diff', { path: c.file, base: DATA.baseRef, target: DATA.targetRef }))
      .then(t => { if (mine === codeSeq) { renderDiff(t); sideGot('diff', t); } },
            e => { if (mine === codeSeq) { diffBody.textContent = '读取失败：' + e.message; sideGot('diff', ''); } });
  }
}

function renderSrc(text) {
  srcBody.innerHTML = text.split('\n').map((l, i) => {
    const n = i + 1;
    return `<div class="dl${n === code.line ? ' hl' : ''}" data-line="${n}"><span class="ln">${n}</span>${codeHtml(l, hlLang(code.file))}</div>`;
  }).join('');
  const hl = srcBody.querySelector('.hl');
  // 等一帧再算：刚换完内容时容器高度还没定下来
  if (hl) requestAnimationFrame(() => { srcBody.scrollTop = hl.offsetTop - srcBody.clientHeight / 2; });
}

// 解析 unified diff：每行一个 div，带上新旧两侧的行号，用来定位和联动滚动。
function renderDiff(text) {
  if (!text.trim()) {
    diffBody.innerHTML = '<div class="empty-diff">这个文件在本次对比里没有文本改动。</div>';
    return;
  }
  const lines = text.split('\n');
  let old = 0, neu = 0, inHunk = false;
  let html = '';
  lines.forEach(l => {
    let cls = 'ctx', a = '', b = '';
    const m = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(l);
    if (m) {
      cls = 'hunk'; inHunk = true;
      old = +m[1]; neu = +m[2];
    } else if (!inHunk) {
      cls = 'meta';
    } else if (l.startsWith('+')) {
      cls = 'add'; b = String(neu++);
    } else if (l.startsWith('-')) {
      cls = 'del'; a = String(old++);
    } else if (l.startsWith('\\')) {
      cls = 'meta';
    } else {
      a = String(old++); b = String(neu++);
    }
    html += `<div class="dl ${cls}"${a ? ` data-old="${a}"` : ''}${b ? ` data-new="${b}"` : ''}><span class="ln2">${a}</span><span class="ln2">${b}</span>${codePart(l, cls)}</div>`;
  });
  diffBody.innerHTML = html;
  scrollHunk(diffBody, code.line, code.side);
}

// 找到包含目标行的 hunk 并滚过去。找不到就退而求其次：
// 目标行之后最近的那个，再不行就最后一个。符号的声明行常常在 hunk 外面，
// 真正改的是它的函数体，这种情况往下找最近的最符合直觉。
function scrollHunk(body, line, side) {
  const heads = [...body.querySelectorAll('.dl.hunk')];
  if (!heads.length) return;
  let target = heads[0];
  if (line) {
    const info = heads.map(h => {
      const m = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(h.textContent);
      const start = side === 'old' ? +m[1] : +m[3];
      const len = side === 'old' ? (m[2] === undefined ? 1 : +m[2]) : (m[4] === undefined ? 1 : +m[4]);
      return { h, start, end: start + len };
    });
    const hit = info.find(x => line >= x.start && line < x.end);
    if (hit) target = hit.h;
    else {
      const after = info.find(x => x.start > line);
      target = after ? after.h : info[info.length - 1].h;
    }
  }
  target.classList.add('target');
  requestAnimationFrame(() => { body.scrollTop = target.offsetTop - 12; });
}

// 点 diff 里的任意一行，源码跳到对应行。新增行和上下文行有新行号，直接用；
// 删除行在新版本里已经不存在，往后找最近的有新行号的行，找不到再往前找。
// 源码读的是基线版本时（删除的符号）反过来，按旧行号定位。
diffBody.addEventListener('click', ev => {
  const el = ev.target.closest('.dl');
  if (!el || !code) return;
  const key = code.ref ? 'old' : 'new';
  let n = el.dataset[key];
  if (!n) {
    for (let x = el.nextElementSibling; x && x.classList.contains('dl') && !n; x = x.nextElementSibling) n = x.dataset[key];
    for (let x = el.previousElementSibling; x && x.classList.contains('dl') && !n; x = x.previousElementSibling) n = x.dataset[key];
  }
  if (!n) return;
  diffBody.querySelectorAll('.dl.picked').forEach(x => x.classList.remove('picked'));
  el.classList.add('picked');
  gotoSrcLine(+n);
});

// 源码跳到某一行：高亮挪过去，滚到中间，栏头的行号跟着改
function gotoSrcLine(n) {
  code.line = n;
  srcBody.querySelectorAll('.dl.hl').forEach(x => x.classList.remove('hl'));
  const target = srcBody.querySelector(`.dl[data-line="${n}"]`);
  if (!target) return;
  target.classList.add('hl');
  srcBody.scrollTop = target.offsetTop - srcBody.clientHeight / 2;
  renderHeads(diffCol.classList.contains('on'));
}

// 右侧列表当目录：当前打开的符号胶囊高亮，并滚到可见；左侧文件树里正开着的文件行也标出来、滚到可见
function markActive() {
  panel.querySelectorAll('.active').forEach(el => el.classList.remove('active'));
  if (typeof markTree === 'function') markTree();
  if (!code || !codePane.classList.contains('on')) return;
  // 文件树收起时不用滚；展开着才把这一行滚进来
  const trow = treeRow.get(code.file);
  if (trow && !treeEl.classList.contains('off')) {
    const r = trow.getBoundingClientRect(), tr = treeEl.getBoundingClientRect();
    if (r.top < tr.top || r.bottom > tr.bottom - 10) trow.scrollIntoView({ block: 'nearest' });
  }
  const f = CSS.escape(code.file);
  const row = code.line && panel.querySelector(`.chip[data-file="${f}"][data-line="${code.line}"]`);
  if (!row) return;
  row.classList.add('active');
  const r = row.getBoundingClientRect(), pr = asideEl.getBoundingClientRect();
  if (r.top < pr.top + 50 || r.bottom > pr.bottom - 20) asideEl.scrollTop += r.top - pr.top - 80;
}

document.getElementById('codeClose').addEventListener('click', () => closeCode());
// 输入法正在组字时按的 Esc 是取消候选词，不是关窗口
document.addEventListener('keydown', ev => { if (ev.key === 'Escape' && !isImeKey(ev) && codePane.classList.contains('on')) closeCode(); });

// diff 和源码两栏的宽度可拖
let splitDrag = null;
colSplit.addEventListener('mousedown', ev => {
  ev.preventDefault();
  const r = colSplit.parentElement.getBoundingClientRect();
  splitDrag = { left: r.left, width: r.width };
  document.body.style.cursor = 'col-resize';
  document.body.style.userSelect = 'none';
});
window.addEventListener('mousemove', ev => {
  if (!splitDrag) return;
  // 分隔线左边是 diff、右边是源码，拖动分隔线改的是 diff 的宽度（--diff-w）
  const pct = Math.max(25, Math.min(70, (ev.clientX - splitDrag.left) / splitDrag.width * 100));
  document.documentElement.style.setProperty('--diff-w', pct + '%');
});
window.addEventListener('mouseup', () => {
  if (!splitDrag) return;
  splitDrag = null;
  document.body.style.cursor = '';
  document.body.style.userSelect = '';
});

