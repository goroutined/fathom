// 面板里的点击：折叠、变更行、符号胶囊、包链接，各走各的
panel.addEventListener('click', ev => {
  const head = ev.target.closest('.sec > h2');
  if (head) {
    const box = head.parentElement;
    box.classList.toggle('folded');
    foldState.set(box.dataset.sec, box.classList.contains('folded'));
    return;
  }
  // 自定义分组的三个操作：「＋」把包加进一个分组，「移除」把它从分组里拿走，删除整个分组（点两下才真删）。
  // 删除要排在最前面：「删除这个分组」和下面的「在图上看这个模块」是同一种样式，排在了它后面就会被那一个分支接走
  const del = ev.target.closest('[data-del-split]');
  if (del) { armConfirm(del, '再点一下，确认删除', () => deleteSplit(del.dataset.delSplit, del)); return; }
  const add = ev.target.closest('.add');
  if (add) { openSplitMenu(add, dataOf(add.closest('[data-pkg]'), 'data-pkg')); return; }
  const rm = ev.target.closest('.rm');
  if (rm) { removeFromSplit(rm.dataset.rm, rm.dataset.pkg, rm.closest('.row')); return; }
  // 文件窗口开着时包详情里的文件名那一行：点当前文件是收起或展开；点别的文件是把文件窗口切换到它
  const fh = ev.target.closest('[data-file-group]');
  if (fh) {
    const f = fh.dataset.fileGroup;
    if (code && code.file === f) { if (openSymFiles.has(f)) openSymFiles.delete(f); else openSymFiles.add(f); showPkg(panelPkg); }
    else openDiff(f, 0, (fileChangeMap.get(f) || {}).status === 'D' ? 'old' : 'new');
    return;
  }
  const chip = ev.target.closest('.chip');
  if (chip) { openSrc(chip.dataset.file, +chip.dataset.line || 0); return; }
  const more = ev.target.closest('.more');
  if (more) { expandedDeps.add(more.dataset.rest); showPkg(panelPkg || selectedPkg); return; }
  // 右栏里的点击只改图上的选中，右栏自己不动：点包是在图上选中这个包，点模块是在图上选中那个模块框；
  // 要看它们的详情，到图上点。只有箭头才跳走
  // 箭头都是跳走：包的箭头进到它所在的模块，模块的箭头进到那个模块自己的视图
  const go = ev.target.closest('.go');
  if (go) {
    const r = go.closest('[data-pkg]');
    if (r) { goPkg(dataOf(r, 'data-pkg')); return; }
    const m = go.closest('.grp-link');
    if (m) goModule(A.groups.find(g => g.path === m.dataset.key));
    return;
  }
  const pick = ev.target.closest('.pkg-pick');
  if (pick) { pickPkg(dataOf(pick, 'data-pkg')); return; }
  // 模块详情开头的入口：进到这个模块自己的视图
  const enter = ev.target.closest('.phead-go');
  if (enter) { goModule(A.groups.find(g => g.path === enter.dataset.goGroup)); return; }
  // 模块详情里上游、下游的模块行：图上换成这个模块和它之间的包级依赖，右栏不动
  const grp = ev.target.closest('.grp-link');
  if (grp) pickModuleRow(grp);
});

// 进模块视图并选中一个包。架构页的包行、右栏的同组包、搜索框都走这里。
// 模块就是这个包所在的模块；外部包没有模块，留在当前模块里，只把选中换成它。
function goPkg(p) {
  const g = moduleOfPkg.get(p);
  viewed.pkg = p; viewed.box = null;
  if (!g && !currentGroup) { showPkg(p); return; }     // 连当前模块都没有：只在右栏看详情
  // 第一次进模块视图，或者换了一个模块，才重新适配画面；在同一个模块里点来点去，画面不动
  const enter = mode !== 'focus' || !currentGroup || !g || g.path !== currentGroup.path;
  if (enter) expandedBoxes = new Set();
  if (g) currentGroup = g;
  selectedPkg = p;
  focusGroup = null;
  mode = 'focus';
  render();
  if (enter) fitFocus();
  showPkg(p);
}

// 点模块框底的开关：展开或收起这个模块里和当前模块没有依赖的包。
//
// 三列是上下居中的，一个框变高，比它矮的列会跟着挪。让画面反向挪同样的距离，
// 被点的这个框连同它里面原有的行在屏幕上就不动，新展开的包从框底下长出来。
function toggleFarBox(id) {
  const boxY = () => {
    const g = document.querySelector(`.focus-group-svg[data-box="${CSS.escape(id)}"]`);
    return g ? +g.getAttribute('transform').match(/,(\d+)/)[1] : null;
  };
  const was = boxY();
  if (expandedBoxes.has(id)) expandedBoxes.delete(id); else expandedBoxes.add(id);
  render();
  const now = boxY();
  if (was !== null && now !== null && now !== was) { view.y -= (now - was) * view.k; applyView(); }
}

// 右栏的包行点了一下：只改图上的选中，右栏一个字都不动。
// 右栏是正在读的上下文，在里面点一行是想让图指给自己看，不是要换掉它；要看这个包的详情，到图上点它。
// 不跳页：要去它所在的模块，点它旁边的箭头。
function pickPkg(p) {
  // 架构图上没有包，右栏点包行没有东西可以选中：不动。要进它所在的模块，点行尾的箭头
  if (mode !== 'focus' || !currentGroup) return;
  // 它所在的模块框如果收着「无关包」，先点开，不然图上没有这一行可以亮
  const g = moduleOfPkg.get(p);
  if (g && g !== currentGroup) {
    ['up', 'down'].forEach(side => {
      const id = boxId(side, g.path);
      const box = document.querySelector(`.focus-group-svg[data-box="${CSS.escape(id)}"]`);
      if (box && !box.querySelector(`g[data-pkg="${CSS.escape(p)}"]`)) expandedBoxes.add(id);
    });
  }
  // 图上还是没有这一行（这个包所在的模块和当前模块没有直接依赖）：不动
  const sel = `.focus-group-svg g[data-pkg="${CSS.escape(p)}"]`;
  if (!document.querySelector(sel)) return;
  selectFocusPkg(p, true, sel);
}

// 模块视图里点一个包（中间的，或者两侧框里的）：只换选中和线，画面不挪。
// fromPanel 为真表示是右栏的包行点过来的：只换选中态，右栏不重绘，只给对应的那行加个选中底色
function selectFocusPkg(p, fromPanel, sel) {
  selectedPkg = p;
  focusGroup = null;
  mode = 'focus';
  if (!fromPanel) { viewed.pkg = p; viewed.box = null; }
  render();
  if (fromPanel) { markPanelSel(); ensureVisible(sel || `.focus-group-svg g[data-pkg="${CSS.escape(p)}"]`); return; }
  showPkg(p);
}

// 模块视图里点一个模块框的标题或空白处：看这个模块和当前模块之间的全部依赖。
// 这个页面里始终有一个选中的东西，所以已经选中它时再点一下不变，没有「取消选中」。
function selectFocusGroup(id) {
  if (focusGroup === id) return;
  viewed.pkg = null; viewed.box = id;
  // 选中的是中间这个模块本身：它对外的依赖全画出来，右栏还是这个模块的详情
  if (id === 'mid') {
    selectedPkg = null;
    focusGroup = 'mid';
    mode = 'focus';
    render();
    showGroup(currentGroup, false);
    return;
  }
  const { side, key } = parseBoxId(id);
  const g = key === OUTSIDE ? null : A.groups.find(x => x.path === key);
  if (key !== OUTSIDE && !g) return;
  selectedPkg = null;
  focusGroup = id;
  mode = 'focus';
  render();
  if (g) showGroup(g, false); else showOutside(side);
}

// 进到一个模块自己的视图，选中的是中间这个模块本身（不选具体的包），图上画出它对外的全部依赖。
// 架构图上双击一个模块、模块视图里双击一个上下游的框、右栏模块详情里的入口，都走这里。
function goModule(g) {
  if (!g) return;
  currentGroup = g;
  selectedGroup = g.path;
  expandedBoxes = new Set();
  selectedPkg = null;
  focusGroup = 'mid';
  viewed.pkg = null; viewed.box = 'mid';
  mode = 'focus';
  render();
  fitFocus();
  showGroup(g, false);
}

// 右栏模块详情里的上游、下游模块行：只改图上的选中，不跳到别的图上。当前图上有这个模块的框就选中它；
// 没有（它和当前模块没有直接依赖）就不动。要进它的视图，点行尾的箭头。
function pickModuleRow(el) {
  const key = el.dataset.key;
  if (mode === 'focus') {
    const id = boxId(el.dataset.side, key);
    const sel = `.focus-group-svg[data-box="${CSS.escape(id)}"]`;
    if (!document.querySelector(sel)) return;
    selectedPkg = null;
    focusGroup = id;
    render();
    markPanelSel();
    ensureVisible(sel);
    return;
  }
  // 架构图：每个模块都有框，选中它就行；右栏不动
  if (!A.groups.some(g => g.path === key)) return;
  selectedGroup = key;
  render();
  markPanelSel();
}
// 右栏不重绘的时候，图上选中的东西在右栏里也要看得出：对应的那一行加选中底色，其余行去掉
function markPanelSel() {
  const selPkg = mode === 'focus' ? selectedPkg : null;
  const selKey = mode === 'arch' ? selectedGroup : (focusGroup && focusGroup !== 'mid' ? parseBoxId(focusGroup).key : null);
  panel.querySelectorAll('.row[data-pkg]').forEach(r => r.classList.toggle('sel', !!selPkg && r.dataset.pkg === selPkg));
  panel.querySelectorAll('.grp-link').forEach(r => r.classList.toggle('sel', !!selKey && r.dataset.key === selKey));
}

// 右栏点过来时，图上选中的东西可能在画面外（列很长）：只平移、不缩放，把它挪进画面。已经在画面里就一点不动
function ensureVisible(sel) {
  const els = [...document.querySelectorAll(sel)];
  if (!els.length) return;
  const st = stage.getBoundingClientRect();
  const inView = els.some(el => { const r = el.getBoundingClientRect(); return r.top >= st.top + 40 && r.bottom <= st.bottom - 8; });
  if (inView) return;
  const r = els[0].getBoundingClientRect();
  if (r.top < st.top + 40) view.y += st.top + 60 - r.top;
  else view.y -= r.bottom + 20 - st.bottom;
  applyView();
}

// 选中的是「(外部)」框：它不是模块，没有详情可展示，就列出这些外部包，点了可以看包的详情。
function showOutside(side) {
  const list = new Set();
  (currentGroup.packages || []).forEach(m => {
    const arr = side === 'up' ? (pkgRev.get(m) || []) : (pkgDeps.get(m) || []);
    arr.forEach(x => { if (!moduleOfPkg.get(x)) list.add(x); });
  });
  const arr = [...list].sort((a, b) => (pkgChanged(b) - pkgChanged(a)) || a.localeCompare(b));
  let inner = '';
  arr.forEach(x => {
    const c = pkgChanged(x);
    inner += `<div class="row pkg-pick${x === selectedPkg ? ' sel' : ''}" data-pkg="${esc(x)}" title="${esc(x)}"><span class="mark${c ? ' mod' : ''}">${c ? '●' : '·'}</span><span class="kind pkg">包</span><span class="name">${escPath(rel(x))}</span>${c ? badgeHTML(x) : ''}</div>`;
  });
  panel.innerHTML = panelHead('out', '外部依赖', currentGroup.path, `仓库之外、被本模块引用的包，共 ${arr.length} 个`) +
    blk(`仓库之外`, `${arr.length} 个`, inner, false, 'pkg', 'outside:pkgs');
  markActive();
}

// 模块视图只按宽度适配，不按高度：模块一长，整张缩下去字就看不清了，上下滚动更合适。
// 进入时把选中的那个包竖向居中；刚进来选中的是整个模块，就把当前模块框竖向居中。
// 中间这一列是按最高的一列居中的，两侧的框一多它就在画面很靠下的地方，从头顶开始看要滚很久。
function fitFocus() {
  const r = stage.getBoundingClientRect();
  if (!r.width || !r.height) return;
  let k = Math.min(r.width / width, 1.6) * 0.95;
  // 图很长时别放得太大：放得越大，一屏能看到的框越少，要上下滚动很久
  if (height * k > r.height + 160) k = Math.min(k, 1.1);
  view.k = k;
  view.x = (r.width - width * k) / 2;
  const sel = selectedPkg && (focusLayout || []).find(x => x.pkg === selectedPkg);
  const center = sel ? sel.y + sel.h / 2
    : (focusGroup === 'mid' && focusMid ? focusMid.y + focusMid.h / 2 : null);
  view.y = center !== null ? r.height / 2 - center * k : 16;
  // 图差不多放得下时，别让顶上的面包屑、状态行和三列的标题被顶出画面，把它们钉在看得见的位置。
  // 图很长时就以选中的包居中为准，那种情况指望标题没有意义，上下滚动看。
  if (height * k <= r.height + 160) view.y = Math.max(view.y, 8 - 56 * k);
  applyView();
}



