// ---------- 左侧文件树 ----------
// 这次对比里改动的全部文件，按目录列在页面最左边，所有页面都在。点文件打开文件窗口（和原来点右栏里的文件行一样），
// 点目录只是展开或收起，目录不会被选中。鼠标放在文件或目录上，图上包含它们的模块亮起来。
// 展开还是收起、哪些目录收起了、宽度，都记在 localStorage 里，不进地址栏：它们是这个人看图的习惯，不是页面状态的一部分
const treeEl = document.getElementById('tree');
const treeResize = document.getElementById('treeResize');
const TREE_PICK = 'fathom.tree.pick', TREE_W = 'fathom.tree.w';
const TREE_MIN_W = 200, TREE_MAX_W = 560;
// localStorage 在有的环境里不让用（隐私模式、直接双击打开的文件），读写失败就当没有记忆
const treeStore = {
  get(k) { try { return localStorage.getItem(k); } catch (e) { return null; } },
  set(k, v) { try { localStorage.setItem(k, v); } catch (e) { /* 记不下就算了 */ } },
  del(k) { try { localStorage.removeItem(k); } catch (e) { /* 同上 */ } },
};
// 记的不是「现在开着还是收着」，而是「用户选了和默认相反的哪一个」：没有改动文件时默认收起，有改动时默认展开；
// 点的那一下和默认值一样，就把这次点的结果记下来，再点回默认值就把记录清掉（见 setTreeOpen）。
// 目录同理：只有手动收起的目录才记，重新展开就从记录里去掉。
// 记录按「仓库 + 对比的两端」分开存，换一个项目、换一次对比就是另一条记录，互不影响；
// 同一个对比下刷新页面，用户的选择还在。窄屏（树盖在图上）用的也是这一份
const treeKey = () => repoPath + '\u0001' + (PARAMS.base || '') + '\u0001' + (PARAMS.target || '');
const treeDefault = () => fileChanges.length > 0;
let treePick = {};
try { treePick = (JSON.parse(treeStore.get(TREE_PICK) || '{}')[treeKey()]) || {}; } catch (e) { treePick = {}; }
let treeOpen = typeof treePick.open === 'boolean' ? treePick.open : treeDefault();
let treeFold = new Set(treePick.dirs || []);
function savePick() {
  let all = {};
  try { all = JSON.parse(treeStore.get(TREE_PICK) || '{}') || {}; } catch (e) { all = {}; }
  // 空的记录不留：目录一个都没收起时去掉这一项，整条都空了就把这个对比的记录删掉
  if (treePick.dirs && !treePick.dirs.length) delete treePick.dirs;
  all[treeKey()] = treePick;
  if (!Object.keys(treePick).length) delete all[treeKey()];
  treeStore.set(TREE_PICK, JSON.stringify(all));
}
// 最早的两份记录不分仓库和对比，会把一个项目的选择带到另一个项目上，不再用，清掉
treeStore.del('fathom.tree.open'); treeStore.del('fathom.tree.dirs');
// 宽度：拖过就记着，没拖过用样式表里的默认值
const storedW = +treeStore.get(TREE_W);
if (storedW >= TREE_MIN_W && storedW <= TREE_MAX_W) document.documentElement.style.setProperty('--tree-w', storedW + 'px');

// 文件树的数据：一层目录是一个节点，files 是这一层直接放着的文件，dirs 是下一层目录，n 是这个目录下（含下级）改动的文件数。
// 文件按路径归进来：不属于任何模块的文件也在树里，只是悬停时亮的是「仓库文件」那一栏
function buildTree() {
  const root = { name: '', path: '', dirs: new Map(), files: [], n: 0 };
  fileChanges.forEach(c => {
    const parts = c.path.split('/');
    let node = root;
    for (let i = 0; i < parts.length - 1; i++) {
      const name = parts[i];
      if (!node.dirs.has(name)) node.dirs.set(name, { name, path: node.path ? node.path + '/' + name : name, dirs: new Map(), files: [], n: 0 });
      node = node.dirs.get(name);
    }
    node.files.push(c);
  });
  const count = node => { node.n = node.files.length + [...node.dirs.values()].reduce((s, d) => s + count(d), 0); return node.n; };
  count(root);
  return root;
}
// 一行目录、一个文件对应的元素：标记当前模块的文件、标出正开着的文件时按路径找
const treeRow = new Map();
// 每个收起的目录（合并了只有一层子目录的那种）下面有哪些文件：悬停目录时用
const treeDirFiles = new Map();
// 树上一次是按哪批文件画的：文件换了（换了一次对比）才重画，其余时候只改标记
let treeSig = '';

// ---------- 查找和过滤 ----------
// 查找框里写的按正则处理（匹配整个路径）；写错了的正则当成普通文字来匹配，不分大小写。查找的内容不记忆
let treeQuery = '', treeRe = null, treeReBad = false;
// 查找的方式：keep 只留下匹配的文件，drop 把匹配的文件去掉、其余的留下。每次打开都是 keep，不记忆
let treeMode = 'keep';
function setTreeQuery(q) {
  treeQuery = q.trim();
  treeRe = null; treeReBad = false;
  if (treeQuery) {
    try { treeRe = new RegExp(treeQuery); } catch (e) { treeRe = null; treeReBad = true; }
  }
}
// 路径和查找的内容匹配不匹配（没写查找内容时算不匹配）
function treeMatch(path) {
  if (!treeQuery) return false;
  if (treeRe) return treeRe.test(path);
  return path.toLowerCase().includes(treeQuery.toLowerCase());
}
// 这个文件在树里显不显示：没写查找内容时都显示；保留匹配的时显示匹配的，去掉匹配的时显示不匹配的
function treeHit(path) {
  if (!treeQuery) return true;
  return treeMode === 'drop' ? !treeMatch(path) : treeMatch(path);
}
// 匹配的那一段落在文件名里的部分高亮。匹配的是整个路径，文件名在最后一段，取两者重叠的那一截
function treeNameHTML(path) {
  const name = baseName(path), start = path.length - name.length;
  let a = -1, b = -1;
  // 「去掉匹配的」时被匹配的文件本来就不显示，剩下的文件里没有可高亮的
  if (treeQuery) {
    if (treeMode === 'drop') return esc(name);
    if (treeRe) { const m = treeRe.exec(path); if (m) { a = m.index; b = a + m[0].length; } }
    else { const i = path.toLowerCase().indexOf(treeQuery.toLowerCase()); if (i >= 0) { a = i; b = i + treeQuery.length; } }
  }
  const lo = Math.max(a, start), hi = Math.min(b, path.length);
  if (lo >= hi) return esc(name);
  return esc(name.slice(0, lo - start)) + '<mark>' + esc(name.slice(lo - start, hi - start)) + '</mark>' + esc(name.slice(hi - start));
}
const TREE_FIND_HTML = '<div class="tree-find"><input id="treeFind" type="text" placeholder="查找改动的文件，支持正则" autocomplete="off" aria-label="查找改动的文件"><span class="tree-find-n" id="treeFindN"></span><button type="button" class="tree-find-x" id="treeFindX" title="清空查找" aria-label="清空查找">×</button></div><div class="tree-mode" role="group" aria-label="查找的方式"><button type="button" data-mode="keep" class="on" title="只留下路径匹配的文件">保留匹配的</button><button type="button" data-mode="drop" title="把路径匹配的文件去掉，其余的留下；比如输入 _test\.go 就不看测试文件">去掉匹配的</button></div><div class="tree-find-warn" id="treeFindWarn" hidden>正则写错了，现在按文字匹配</div>';

// 一行文字：文件的状态标记和增删行数，写法和右栏里原来的文件行一样（新增 +a、删除 −d、修改 +a −d，二进制）
function treeFileNum(c) {
  if (c.add < 0) return '二进制';
  return c.status === 'A' ? '+' + c.add : c.status === 'D' ? '−' + c.del : '+' + c.add + ' −' + c.del;
}
const treeFileMark = c => c.status === 'A' ? ['add', '+'] : c.status === 'D' ? ['del', '−'] : ['mod', '~'];

// 画整个树。一个目录下面只有一个子目录、没有直接的文件时，两级并成一行（「src/components/」），
// 不然路径深的仓库要点好几下才看到文件。并起来的这一行按最后那一级目录的路径记收起状态
function drawTree() {
  const root = buildTree();
  treeRow.clear();
  treeDirFiles.clear();
  let html = '';
  // 正在查找时每个目录下匹配了几个文件（算上下一级）；不查找时用原来的总数
  const mcount = node => {
    if (node.mc === undefined) node.mc = node.files.filter(c => treeHit(c.path)).length + [...node.dirs.values()].reduce((s, d) => s + mcount(d), 0);
    return node.mc;
  };
  const walk = (node, depth) => {
    // 目录在前、文件在后，各按名字排
    const dirs = [...node.dirs.values()].sort((a, b) => a.name.localeCompare(b.name));
    dirs.forEach(d => {
      let cur = d, label = d.name, path = d.path;
      while (cur.dirs.size === 1 && !cur.files.length) {
        cur = [...cur.dirs.values()][0];
        label += '/' + cur.name;
        path = cur.path;
      }
      // 查找时只留有要显示的文件的目录，并且一律展开（收起的状态照旧记着，清空查找以后恢复）
      const n = treeQuery ? mcount(cur) : cur.n;
      if (!n) return;
      const open = treeQuery ? true : !treeFold.has(path);
      html += `<div class="tree-dir" data-dir="${esc(path)}" style="--d:${depth}" title="${esc(path)} · ${n} 个文件"><span class="tree-caret">${open ? '▾' : '▸'}</span><span class="tree-name">${esc(label)}/</span><span class="tree-n">${n}</span></div>`;
      if (open) walk(cur, depth + 1);
    });
    node.files.filter(c => treeHit(c.path)).sort((a, b) => a.path.localeCompare(b.path)).forEach(c => {
      const m = treeFileMark(c);
      html += `<div class="tree-file" data-file="${esc(c.path)}" style="--d:${depth}" title="${esc(c.path)} · ${c.status === 'D' ? '已删除，点开看删除之前的版本' : '点开看 diff'}"><span class="tree-caret"></span><span class="mark ${m[0]}">${m[1]}</span><span class="tree-name">${treeNameHTML(c.path)}</span><span class="tree-num">${esc(treeFileNum(c))}</span></div>`;
    });
  };
  walk(root, 0);
  const body = document.createElement('div');
  body.className = 'tree-body';
  body.innerHTML = html || `<div class="tree-empty">${treeQuery ? (treeMode === 'drop' ? '去掉以后没有剩下的文件' : '没有匹配的文件') : '这次对比没有改动的文件'}</div>`;
  // 文件行和目录行各自记下来；目录行记它下面全部的文件
  body.querySelectorAll('.tree-file').forEach(el => treeRow.set(el.dataset.file, el));
  const collect = dir => {
    const files = fileChanges.filter(c => c.path.startsWith(dir + '/') && treeHit(c.path));
    treeDirFiles.set(dir, files);
    return files.length;
  };
  body.querySelectorAll('.tree-dir').forEach(el => collect(el.dataset.dir));
  return body;
}

// 树的头部和内容。每次 render 都走一遍：文件没换就只改标记（属于当前模块的、正开着的），换了才重画
function renderTree() {
  const n = fileChanges.length;
  treeEl.classList.toggle('off', !treeOpen);
  treeResize.hidden = !treeOpen;
  const sig = fileChanges.length ? fileChanges[0].path + '\u0001' + fileChanges[fileChanges.length - 1].path + '\u0001' + n : '';
  // 查找的内容变了也要重画：并进签名里
  const full = sig + '\u0001' + treeQuery + '\u0001' + treeMode;
  let body = treeEl.querySelector('.tree-body');
  if (!body || full !== treeSig) {
    treeSig = full;
    if (body) body.remove();
    body = drawTree();
    treeEl.appendChild(body);
  }
  // 头部只在第一次画：展开、收起的按钮和标题。收起时标题在窄栏里竖着写
  if (!treeEl.querySelector('.tree-head')) treeEl.insertAdjacentHTML('afterbegin', '<div class="tree-head"><button type="button" class="tree-toggle"></button><span class="tree-title"></span></div>');
  // 头部：展开时写「改动的文件 · N」，收起时窄栏里竖着写个数；没有改动写「没有改动」
  const head = treeEl.querySelector('.tree-head');
  const title = n ? '改动的文件 <small>' + n + '</small>' : '没有改动';
  head.querySelector('.tree-title').innerHTML = title;
  const toggle = head.querySelector('.tree-toggle');
  toggle.textContent = treeOpen ? '«' : '»';
  toggle.title = treeOpen ? '收起文件树' : '展开文件树';
  toggle.setAttribute('aria-label', toggle.title);
  // 查找框只在第一次画，放在头部下面；重画列表不动它，输入的光标不会丢
  if (!treeEl.querySelector('.tree-find')) head.insertAdjacentHTML('afterend', TREE_FIND_HTML);
  // 计数按方式写：保留匹配的写「匹配 N 个，共 M 个」，去掉匹配的写「去掉 N 个，剩 M − N 个」
  const matched = fileChanges.filter(c => treeMatch(c.path)).length, shown = fileChanges.filter(c => treeHit(c.path)).length;
  document.getElementById('treeFindN').textContent = !treeQuery ? ''
    : treeMode === 'drop' ? '去掉 ' + matched + ' 个，剩 ' + (n - matched) + ' 个'
    : (shown ? '匹配 ' + shown + ' 个，共 ' + n + ' 个' : '没有匹配的文件');
  document.getElementById('treeFindX').hidden = !treeQuery;
  document.getElementById('treeFindWarn').hidden = !treeReBad;
  treeEl.querySelectorAll('.tree-mode button').forEach(b => b.classList.toggle('on', b.dataset.mode === treeMode));
  markTree();
  // 鼠标还停在树上的时候重画了（点了一个文件）：图上的高亮按新画出来的元素重来一遍
  if (treeHoverKey) treeHover(treeHoverKey);
}

// 文件行有两种一直亮着的高亮，样式相同（整行浅色底）：
// - 选中的（mine）：图上选中的东西的改动文件，用「选中」的样子。范围见下面 markTree
// - 悬停的（hot）：鼠标放在架构图的模块框、「仓库文件」那一栏，或者模块视图的包行上时，属于它的改动文件。移开就清
// 文件窗口里正开着的文件行另外用橙色底（active），盖过高亮
let treeHot = new Set();
function markTree() {
  // 选中的范围（文件行用「选中」的样子，和图上选中的包行同一套）。
  // 模块视图：选中了一个包就是这一个包；右栏正在显示两侧的一个框，就是那个模块的包；否则是当前模块（刚进来，或者选的是中间的框）。
  // 架构图：右栏正在显示哪个模块的详情，就是那个模块；显示的是「仓库文件」时，是不属于任何模块的文件
  let picked = null;
  if (mode === 'focus' && currentGroup) {
    const p = selectedPkg || viewed.pkg;
    if (p) picked = new Set([p]);
    else if (viewed.box && viewed.box !== 'mid') {
      const { key } = parseBoxId(viewed.box);
      const g = key === OUTSIDE ? null : A.groups.find(x => x.path === key);
      picked = g ? new Set(g.packages || []) : null;
    } else picked = new Set(currentGroup.packages || []);
  } else if (panelGroup === LOOSE) picked = 'loose';
  else if (panelGroup) picked = new Set(panelGroup.packages || []);
  const inPick = c => picked === 'loose' ? !c.pkg : !!(c.pkg && picked && picked.has(c.pkg));
  const cur = codePane.classList.contains('on') && code ? code.file : '';
  treeRow.forEach((el, path) => {
    const c = fileChangeMap.get(path);
    el.classList.toggle('mine', !!c && inPick(c));
    el.classList.toggle('hot', treeHot.has(path));
    el.classList.toggle('active', path === cur);
  });
}
// 鼠标在图上指着什么，文件树里对应的文件行就亮：pred 说哪些文件算
function treeHotWhere(pred) {
  const next = new Set(fileChanges.filter(pred).map(c => c.path));
  if (next.size === treeHot.size && [...next].every(p => treeHot.has(p))) return;
  treeHot = next;
  markTree();
}

// 切换展开和收起。窗口够宽时树是占着地方的，宽度变了图要重新适配；窄窗口里树盖在图上，图不动
function setTreeOpen(open) {
  if (treeOpen === open) return;
  treeOpen = open;
  // 和默认值一样就把记录清掉，不一样才记下这次的选择
  if (open === treeDefault()) delete treePick.open; else treePick.open = open;
  savePick();
  renderTree();
  if (window.innerWidth >= 1000) { if (mode === 'focus') fitFocus(); else fit(); }
}
treeEl.addEventListener('click', ev => {
  const toggle = ev.target.closest('.tree-toggle');
  if (toggle) { setTreeOpen(!treeOpen); return; }
  // 清空查找框，回到原来的样子
  const clear = ev.target.closest('.tree-find-x');
  if (clear) { const i = document.getElementById('treeFind'); i.value = ''; setTreeQuery(''); renderTree(); i.focus(); return; }
  // 切换查找的方式：保留匹配的 / 去掉匹配的
  const modeBtn = ev.target.closest('.tree-mode button');
  if (modeBtn) { treeMode = modeBtn.dataset.mode; renderTree(); return; }
  const dir = ev.target.closest('.tree-dir');
  if (dir) {
    // 目录只会展开或收起，不会被选中
    const p = dir.dataset.dir;
    if (treeFold.has(p)) treeFold.delete(p); else treeFold.add(p);
    treePick.dirs = [...treeFold];
    savePick();
    treeSig = '';
    renderTree();
    return;
  }
  const file = ev.target.closest('.tree-file');
  if (file) {
    // 和原来点右栏里的文件行一样：删除的文件看旧版本那一侧。右栏换成这个文件所在的包（见 60-panel.js 的 showFilePkg）
    showFilePkg(file.dataset.file);
    openDiff(file.dataset.file, 0, fileChangeMap.get(file.dataset.file).status === 'D' ? 'old' : 'new');
  }
});

// 查找框：输入即过滤。回车和上下方向键在这里没有用处，也不交给页面上的别的按键处理
treeEl.addEventListener('input', ev => {
  if (!ev.target.closest('#treeFind')) return;
  setTreeQuery(ev.target.value);
  renderTree();
});
treeEl.addEventListener('keydown', ev => {
  if (!ev.target.closest('#treeFind')) return;
  if (ev.key === 'Enter' || ev.key === 'ArrowUp' || ev.key === 'ArrowDown') { ev.preventDefault(); ev.stopPropagation(); }
});

// ---------- 悬停：图上对应的模块亮起来 ----------
// 记着现在悬停的是哪个文件或目录（重画以后要重来一遍）
let treeHoverKey = null;
// 图上和这些文件有关的元素：架构图上是包含它们的模块框（不属于任何模块的文件是「仓库文件」那一栏），模块视图里是包行
function treeHover(key) {
  treeHoverKey = key;
  gBoxes.querySelectorAll('.tree-hot').forEach(el => el.classList.remove('tree-hot'));
  if (!key) { if (mode === 'focus') setHoverEls([]); return; }
  const files = key.dir ? (treeDirFiles.get(key.dir) || []) : [fileChangeMap.get(key.file)].filter(Boolean);
  if (mode === 'focus') {
    // 模块视图：图上（三列里）属于这些文件的包行亮
    const pkgs = new Set(files.map(c => c.pkg).filter(Boolean));
    const els = [];
    pkgs.forEach(p => gBoxes.querySelectorAll(`g[data-pkg="${CSS.escape(p)}"]`).forEach(el => els.push(el)));
    setHoverEls(els);
    return;
  }
  const paths = new Set();
  let loose = false;
  files.forEach(c => {
    const g = moduleOfPkg.get(c.pkg);
    if (g) paths.add(g.path); else loose = true;
  });
  paths.forEach(p => {
    const el = gBoxes.querySelector(`[data-path="${CSS.escape(p)}"]`);
    if (el) el.classList.add('tree-hot');
  });
  if (loose) { const el = gBoxes.querySelector('.loose-svg'); if (el) el.classList.add('tree-hot'); }
}
const treeKeyOf = el => el.classList.contains('tree-dir') ? { dir: el.dataset.dir } : { file: el.dataset.file };
treeEl.addEventListener('mouseover', ev => {
  const el = ev.target.closest('.tree-file, .tree-dir');
  treeHover(el ? treeKeyOf(el) : null);
});
treeEl.addEventListener('mouseleave', () => treeHover(null));

// ---------- 宽度可以拖，做法和右栏一样 ----------
let treeDrag = null;
treeResize.addEventListener('mousedown', ev => {
  ev.preventDefault();
  treeDrag = { x: ev.clientX, w: treeEl.getBoundingClientRect().width };
  document.body.style.cursor = 'col-resize';
  document.body.style.userSelect = 'none';
});
window.addEventListener('mousemove', ev => {
  if (!treeDrag) return;
  // 往右拖变宽
  const w = Math.max(TREE_MIN_W, Math.min(TREE_MAX_W, treeDrag.w + (ev.clientX - treeDrag.x)));
  document.documentElement.style.setProperty('--tree-w', w + 'px');
});
window.addEventListener('mouseup', () => {
  if (!treeDrag) return;
  treeDrag = null;
  document.body.style.cursor = '';
  document.body.style.userSelect = '';
  treeStore.set(TREE_W, String(Math.round(treeEl.getBoundingClientRect().width)));
  if (window.innerWidth >= 1000) { if (mode === 'focus') fitFocus(); else fit(); }
});
