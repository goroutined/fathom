// ---------- 面板 ----------
const panel = document.getElementById('panelBody');
const panelTitle = document.getElementById('panelTitle');

// showGroup 画一个模块的详情。架构页上它同时把「当前模块」设成这个模块；
// 模块视图里选中一个上下游的框时只借它的详情（asContext 传 false），当前模块不变。
function showGroup(g, asContext = true) {
  const ch = (g.packages || []).filter(p => pkgChanged(p));
  const upstream = A.edges.filter(e => e.to === g.path);
  const downstream = A.edges.filter(e => e.from === g.path);

  const editable = (field, cls, val, ph) =>
    `<div class="${cls} editable" contenteditable="true" spellcheck="false"
      data-kind="group" data-key="${esc(g.path)}" data-field="${field}"
      placeholder="${esc(ph)}" title="点这里编辑，失焦保存到仓库">${esc(val)}</div>`;

  // 头部：类型、名字（可以点开改）、路径、计数
  // 自定义分组：类型那两个字换成「自定义分组」，名字仍是可改的（改的是框的第一行显示的那个，见失焦保存处）
  const manual = !!g.manual;
  const gone = manual ? ((splitOf(g.path) || {}).missing || []) : [];
  // 头部的名字和图上的框、面包屑是同一个写法（见 displayName）；完整路径在下面那一行
  let html = panelHead('grp', editable('label', 'phead-name', displayName(g), manual ? '自定义分组的名字' : '模块名'), g.path,
    // 层号用模块在图上的那一行（第 N 层），和图左边一样；孤岛包组、未连到入口的不占层
    `${len(g.packages)} 个包 · ${layerText(g)} · 上游 ${g.inDegree} · 下游 ${g.outDegree}` +
    (gone.length ? ` · ${gone.length} 个包已不在` : ''), manual ? '自定义分组' : g.cycle ? '循环模块' : undefined, manual,
    // 含入口包的模块：类型那几个字后面带「入口」「库入口」标签，和图上框里的标记呼应
    entryMarks(g).map(m => `<span class="phead-tag${m === '库入口' ? ' lib' : ''}">${m}</span>`).join('') || undefined);
  // 自定义分组的名字（标注文件里的键）不放在头部改：头部下面单独一小格，默认收着
  if (manual) html += splitKeyBox(g);
  // 循环模块：类型那里标出来以后，用一句话说明它是什么、该先做什么
  if (g.cycle) html += '<div class="note">里面的包跨目录互相依赖，拆不开，要先解环。</div>';
  html += editable('role', 'role', g.role || '', '一句话职责，点这里填');
  html += editable('note', 'note-box', g.note || '', '详细说明（可选）：为什么这么分、有什么坑');
  // 不在它的模块视图里时，给一个入口进到图上看；已经在里面就不用了
  if (mode !== 'focus' || !currentGroup || currentGroup.path !== g.path) {
    html += `<div class="phead-go" data-go-group="${esc(g.path)}" title="在图上看这个模块和它上下的依赖">在图上看这个模块 ↗</div>`;
  }
  if (manual) html += `<div class="phead-go danger" data-del-split="${esc(g.display)}" title="删掉这个分组，它的包回到自动拆分的结果里；职责和备注一起删掉">删除这个分组</div>`;

  // 自定义分组里的包行带「移除」而不是「＋」
  const own = list => list.slice().sort().map(p => pkgRow(p, escPath(rel(p)), false, g.display)).join('');

  // 顺序：本次变更 → 已不在的包 → 这个模块的包 → 上游 → 下游
  if (ch.length) {
    // 标题平时是「本次变更」；比的是暂存区那一侧时写明「已暂存」还是「未暂存」（见 70-header.js 的 changeTitle）
    html += blk(changeTitle(), `${ch.length} 个包`, manual ? own(ch) : pkgRows(ch), true, 'file', 'group:changes');
  }
  if (gone.length) {
    let inner = '';
    gone.forEach(p => {
      inner += `<div class="row stale" title="${esc(p)}"><span class="mark del">−</span><span class="kind pkg">包</span><span class="name">${escPath(rel(p))}</span><span class="note">已不在</span><span class="rm" data-rm="${esc(g.display)}" data-pkg="${esc(p)}" title="从分组里移走这一行，移走后不再提示">移除</span></div>`;
    });
    inner += `<div class="row-gap">仓库里已经没有这些包（删除、改名、挪到别处），或者它们被写进了另一个自定义分组。</div>`;
    html += blk(`已不在的包`, `${gone.length} 个`, inner, true, 'pkg', 'split:missing');
  }
  // 这个模块的包。在模块视图里看的是一个上下游的模块时，分「和当前模块有依赖的」「没有的」两段打平列全名；
  // 其它情况（当前模块自己、架构页）按目录分组列短名
  const asSide = mode === 'focus' && currentGroup && currentGroup.path !== g.path;
  html += sec('group:pkgs', `这个模块的包`, `${len(g.packages)} 个`, asSide ? sidePkgRows(g) : (manual ? own(g.packages || []) : pkgRows(g.packages || [])), 'block important', 'pkg');

  // 上下游的模块每一行：点名字是在图上选中那个模块框（图上没有它的框就不动），点行尾的箭头进到它的视图
  const edgeBlock = (title, arr, mark, pick, side) => {
    if (!arr.length) return;
    let inner = '';
    arr.forEach(e => {
      const other = pick(e);
      const t = A.groups.find(x => x.path === other);
      const flag = e.mutual ? '<span class="note warn">互引</span>' : '';
      inner += `<div class="row grp-link${e.mutual ? ' orphan' : ''}" data-side="${side}" data-key="${esc(other)}" title="点一下在图上选中它；点箭头进到它的视图"><span class="mark">${mark}</span><span class="kind grp">模块</span><span class="name">${esc(t ? displayName(t) : other)}</span>${flag}<span class="note">${e.count}</span><span class="go" title="进到这个模块自己的视图">↗</span></div>`;
    });
    html += blk(title, `${arr.length} 个`, inner, false, 'grp', 'group:' + side);
  };
  // 两块的标题以正在看的这个模块为主语：导入它的叫上游，它导入的叫下游。原来写「被谁依赖 / 依赖谁」，
  // 没说是谁的上下游，容易读成整张图的
  edgeBlock('上游 · 谁导入了我', upstream, '↑', e => e.from, 'up');
  edgeBlock('下游 · 我导入了谁', downstream, '↓', e => e.to, 'down');

  panel.innerHTML = html;
  panelGroup = g;
  if (asContext) currentGroup = g;
}

// 右栏里的一行包。点名字是在图上选中它，点行尾的「↗」才是进到它所在的模块。
// far：这个包和当前模块没有依赖（看一个上下游模块的详情时才有），整行更淡。
// rm 是一个自定义分组的名字：给了，行尾就是「移除」（把它从这个分组里拿走）；没给就是「＋」（加到一个自定义分组）
function pkgRow(p, nameHTML, far, rm) {
  const c = pkgChanged(p);
  const tail = rm
    ? `<span class="rm" data-rm="${esc(rm)}" data-pkg="${esc(p)}" title="从「${esc(rm)}」里移走">移除</span>`
    : `<span class="add" title="加到一个自定义分组（可以跨模块挑包）">＋</span>`;
  return `<div class="row pkg-pick${far ? ' far' : ''}${c ? ' orphan' : ''}${p === selectedPkg ? ' sel' : ''}" data-pkg="${esc(p)}" title="${esc(p)}"><span class="mark${c ? ' mod' : ''}">${c ? '●' : '·'}</span><span class="kind pkg">包</span><span class="name">${nameHTML}</span>${c ? badgeHTML(p) : ''}${tail}${goTag(p)}</div>`;
}
// 包列表：打平列全名，和图上的写法一致。「本次变更」和「这个模块的包」共用。
// 原来按目录分组、目录头下面放短名，和图上、和上下游模块详情里的写法都不一样
function pkgRows(packages) {
  return packages.slice().sort().map(p => pkgRow(p, escPath(rel(p)))).join('');
}
// 看的是一个上下游模块的详情时，它的包分两段打平列全名：和当前模块有依赖的在前，没有的在后（更淡），
// 和图上那个框里的顺序一样，对照着看方便
function sidePkgRows(g) {
  const mids = new Set(currentGroup.packages || []);
  const related = p => (pkgRev.get(p) || []).some(m => mids.has(m)) || (pkgDeps.get(p) || []).some(m => mids.has(m));
  const yes = [], no = [];
  (g.packages || []).slice().sort((a, b) => (pkgChanged(b) - pkgChanged(a)) || a.localeCompare(b)).forEach(p => (related(p) ? yes : no).push(p));
  return yes.map(p => pkgRow(p, escPath(rel(p)))).join('') +
    (no.length ? `<div class="row-gap">和当前模块没有依赖 · ${no.length}</div>` + no.map(p => pkgRow(p, escPath(rel(p)), true)).join('') : '');
}

function showPkg(p) {
  const syms = symbolsByPkg[p] || [];
  const d = changedPkg.get(p);
  const fs = filesByPkg.get(p) || [];
  // 上游是依赖我的，下游是我依赖的；右栏的两块列表按这个顺序排
  const ins = (pkgRev.get(p) || []).slice().sort();
  const outs = (pkgDeps.get(p) || []).slice().sort();

  const badge = pkgChanged(p) ? ` · ${esc(changeLabel(p) === '新增' ? '新增' : '变更 ' + changeLabel(p))}` : '';
  let html = panelHead('pkg', esc(rel(p)), p, `${syms.length} 个符号 · 上游 ${ins.length} · 下游 ${outs.length}${badge}`);

  // 顺序：本次变更 → 类型 → 函数 → 上游 → 下游。
  // 文件级在前（git 看到的所有改动），符号级在后（结构上增删了什么）
  if (fs.length || d) html += changeBlock(fs, d);

  html += typeSection(syms);

  const funcs = syms.filter(s => s.kind === 'func');
  if (funcs.length) {
    html += sec('pkg:func', `函数`, `${funcs.length} 个`, `<div class="chips">${funcs.map(f => chip(f)).join('')}</div>`, 'plain', 'sym');
  }

  // 上游、下游没点开只列前 12 个包。按所属模块分组：名字和顺序跟中间的图一致（包多的在前），
  // 看图的时候好对照。组标题不占 12 个的数。
  const listDeps = (title, arr, mark, key) => {
    if (!arr.length) return;
    const open = expandedDeps.has(key);
    const byGroup = new Map();
    arr.forEach(x => {
      const g = moduleOfPkg.get(x);
      const k = g ? g.path : '(外部)';
      if (!byGroup.has(k)) byGroup.set(k, { g, items: [] });
      byGroup.get(k).items.push(x);
    });
    const groups = [...byGroup.entries()].sort((a, b) => b[1].items.length - a[1].items.length);
    let inner = '', shown = 0;
    for (const [k, v] of groups) {
      if (!open && shown >= 12) break;
      inner += `<div class="grp-head"><span class="tag">${v.g ? '模块' : '外部'}</span>${esc(v.g ? displayName(v.g) : k)}</div>`;
      // 改过的包在依赖列表里也要认得出来
      for (const x of v.items) {
        if (!open && shown >= 12) break;
        const c = pkgChanged(x);
        inner += `<div class="row pkg-pick${c ? ' orphan' : ''}" data-pkg="${esc(x)}" title="${esc(x)}"><span class="mark${c ? ' mod' : ''}">${c ? '●' : mark}</span><span class="kind pkg">包</span><span class="name">${escPath(rel(x))}</span>${c ? badgeHTML(x) : ''}${goTag(x)}</div>`;
        shown++;
      }
    }
    if (!open && arr.length > 12) {
      inner += `<div class="more" data-rest="${esc(key)}">…还有 ${arr.length - 12} 个，点开展开</div>`;
    }
    html += blk(title, `${arr.length} 个`, inner, false, 'pkg', 'pkg:' + key);
  };
  // 以正在看的这个包为准：导入它的包叫上游，它导入的包叫下游，和中间的图、和架构图从上到下的方向一致；
  // 标题以正在看的这个包为主语（「我」），和模块详情里的两块一个说法
  listDeps('上游 · 谁导入了我', ins, '↑', 'rev');
  listDeps('下游 · 我导入了谁', outs, '↓', 'deps');

  panel.innerHTML = html;
  markActive();
}

// 符号胶囊。short 为 true 时只显示方法名，挂在类型行下面时用。
// 本次改过的符号左侧带一道橙色。
const chip = (s, short) => {
  const label = short ? s.name : (s.recv ? s.recv + '.' + s.name : s.name);
  const tip = (s.exported ? '导出 · ' : '') + (s.file || '') + (s.line ? ':' + s.line : '');
  const id = s.id || (s.kind + ':' + s.pkg + '.' + (s.recv ? s.recv + '.' : '') + s.name);
  const chg = changedSym.has(id) ? ' chg' : '';
  return `<span class="chip${s.exported ? ' exp' : ''}${chg}" data-file="${esc(s.file || '')}" data-line="${s.line || 0}" title="${esc(tip)}">${esc(label)}</span>`;
};

// 类型是天然的分组：类型一行，它的方法挂在下面。找不到所属类型的方法单独放一堆。
function typeSection(syms) {
  const types = syms.filter(s => s.kind === 'type');
  const methods = syms.filter(s => s.kind === 'method');
  if (!types.length && !methods.length) return '';
  const typeNames = new Set(types.map(t => t.name));
  let inner = '';
  types.forEach(t => {
    const ms = methods.filter(m => m.recv === t.name);
    inner += `<div class="type-row">${chip(t)}` +
      (ms.length ? `<span class="sub-head">${ms.length} 个方法</span>` : '') + `</div>`;
    if (ms.length) inner += `<div class="methods">${ms.map(m => chip(m, true)).join('')}</div>`;
  });
  const others = methods.filter(m => !typeNames.has(m.recv));
  if (others.length) {
    inner += `<div class="sub-head">其他方法 · ${others.length}</div><div class="chips">${others.map(m => chip(m)).join('')}</div>`;
  }
  return sec('pkg:type', `类型和方法`, `${types.length} 个类型 · ${methods.length} 个方法`, inner, 'plain', 'sym');
}

// 本次变更块：文件行点开看整个文件的 diff；符号行点开滚到该符号所在的 hunk。
// 删除的符号行号是旧版本的，用 side=old 去旧版本那一侧找。
function changeBlock(fs, d) {
  let inner = '';
  if (fs.length) {
    inner += `<div class="sub-head">文件 · ${fs.length}</div>`;
    fs.slice().sort((a, b) => a.path.localeCompare(b.path)).forEach(c => { inner += fileChangeRow(c); });
  }
  const rows = [];
  // Go 的空切片序列化出来是 null，不能直接 forEach
  // 包节点自己的增删不列：新包这件事由文件和符号已经说清楚了
  const push = (list, cls, mark, side) => (list || []).forEach(x => {
    if (x.Node.kind !== 'package') rows.push([cls, mark, x, side]);
  });
  push(d && d.Added, 'add', '+', 'new');
  push(d && d.Modified, 'mod', '~', 'new');
  push(d && d.Removed, 'del', '−', 'old');
  if (rows.length) {
    inner += `<div class="sub-head">符号 · ${rows.length}</div>`;
    rows.forEach(([cls, mark, x, side]) => {
      const pos = x.Node.position || {};
      inner += `<div class="row chg" data-file="${esc(pos.file || '')}" data-line="${pos.line || 0}" data-side="${side}" title="${esc(chgNote(x) || '点开看 diff')}" ><span class="mark ${cls}">${mark}</span><span class="kind sym">${esc(KIND_CN[x.Node.kind] || x.Node.kind)}</span><span class="name">${esc(x.Node.recv ? x.Node.recv + '.' + x.Node.name : x.Node.name)}</span><span class="note">${esc(chgNote(x))}</span></div>`;
    });
  }
  return blk(changeTitle(), `${fs.length} 个文件 · ${rows.length} 个符号`, inner, true, 'file', 'pkg:changes');
}

// 「本次变更」里的一行文件：点开看整个文件的 diff。包的详情和「仓库文件」共用。
// 删除的文件带着 side=old：新版本里它已经没有了，源码那一栏读基线版本
// name 不给就是文件名；「仓库文件」里同一个目录下会有同名文件，那里给的是去掉目录头以后的路径
function fileChangeRow(c, name) {
  const mark = c.status === 'A' ? ['add', '+'] : c.status === 'D' ? ['del', '−'] : ['mod', '~'];
  const num = c.add < 0 ? '二进制'
    : c.status === 'A' ? `+${c.add}`
    : c.status === 'D' ? `−${c.del}`
    : `+${c.add} −${c.del}`;
  const tip = c.status === 'D' ? '点开看 diff，源码显示的是删除之前的版本' : '点开看 diff';
  return `<div class="row chg" data-file="${esc(c.path)}"${c.status === 'D' ? ' data-side="old"' : ''} title="${esc(c.path)} · ${tip}"><span class="mark ${mark[0]}">${mark[1]}</span><span class="kind file">文件</span><span class="name">${name || esc(baseName(c.path))}</span><span class="note">${num}</span></div>`;
}

// 「仓库文件」的详情：归不到任何模块的改动，按顶层目录分组，文件多的目录排前面。点一行开 diff。
// 它不是模块：没有上下游、名字不可改、没有模块视图，所以头部只有名字和一句说明
function showLoose() {
  const byTop = new Map();
  looseFiles.forEach(c => {
    const t = topDir(c.path);
    if (!byTop.has(t)) byTop.set(t, []);
    byTop.get(t).push(c);
  });
  const tops = [...byTop.keys()].sort((a, b) => byTop.get(b).length - byTop.get(a).length || a.localeCompare(b));
  let inner = '';
  tops.forEach(t => {
    inner += `<div class="sub-head">${esc(t)} · ${byTop.get(t).length}</div>`;
    byTop.get(t).forEach(c => { inner += fileChangeRow(c, escPath(t === '根目录' ? c.path : c.path.slice(t.length + 1))); });
  });
  panel.innerHTML = panelHead('out', '仓库文件', '不属于任何模块', `${looseFiles.length} 个文件有改动 · 不参与代码依赖，不占层`, '文件') +
    blk(changeTitle(), `${looseFiles.length} 个文件`, inner, true, 'file', 'loose:changes');
  panelGroup = LOOSE;
  markActive();
}

// 架构图上点「仓库文件」：和点模块一个规矩，选中它，右栏换成它的详情
function selectLoose() {
  selectedGroup = LOOSE.path;
  showLoose();
  render();
}

// 架构图上点「孤岛包」：和点模块一个规矩，选中它，右栏换成它的详情（列出它的包）
function selectIsland() {
  const g = islandGroup();
  if (!g) return;
  // 已经选中、右栏正显示着它：再点一下不变，和点模块一个规矩。这样双击的第二下不会重画，
  // 框还是原来那个元素，紧跟着到来的双击才找得到它、进得了视图
  if (selectedGroup === g.path && panelGroup === g) return;
  selectedGroup = g.path;
  showGroup(g);
  render();
}

function chgNote(x) {
  if (x.Change === 'removed') return '旧版本';
  const notes = [];
  if (x.Change === 'modified') {
    (x.Changed || []).forEach(f => notes.push({ exported: '导出属性变化', file: '换文件', recv: '接收者变化', attrs: '属性变化' }[f] || f));
  } else if (x.Node.exported) {
    notes.push('导出');
  }
  return notes.join('、');
}

function baseName(p) {
  const i = p.lastIndexOf('/');
  return i >= 0 ? p.slice(i + 1) : p;
}

function showEmpty(msg) {
  panel.innerHTML = `<div class="empty">${msg}</div>`;
  panelGroup = null;
}

