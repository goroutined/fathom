// ---------- 地址和历史 ----------
// 地址始终是页面当前的状态：在哪个模块视图（m）、右栏正在显示哪个包（p）或哪个模块框（b）、架构页看的是哪个模块（g）。
// 历史只在「进/换模块视图」时压一条；同一个模块里点来点去只原地改地址（replaceState），历史不多，
// 但每一条历史记的是那一屏最后的状态，后退回去就是离开时的样子，地址随时可以复制。
function locationKey() { return mode === 'focus' && currentGroup ? 'focus:' + currentGroup.path : 'arch'; }
function stateURL() {
  const q = new URLSearchParams(location.search);
  ['m', 'p', 'b', 'g', 'f', 's'].forEach(k => q.delete(k));
  if (mode === 'focus' && currentGroup) {
    q.set('m', currentGroup.path);
    if (viewed.pkg) q.set('p', viewed.pkg);
    else if (viewed.box && viewed.box !== 'mid') q.set('b', viewed.box);
  } else if (mode === 'arch' && panelGroup) q.set('g', panelGroup.path);
  // 文件窗口开着：记下最后看的文件（和看的是不是基线版本）。和包一样只原地改地址，不占历史
  if (codePane.classList.contains('on') && code) {
    q.set('f', code.file);
    if (code.side === 'old') q.set('s', 'old');
  }
  return location.pathname + '?' + q.toString() + location.hash;
}
function syncHistory() {
  const url = stateURL(), st = history.state, key = locationKey();
  if (!st || !st.fathom) {
    // 这个页面第一次打开（或者是从别的页面跳过来的）：当前这条历史就是起点
    trail = mode === 'focus' && currentGroup ? [currentGroup.path] : [];
    history.replaceState({ fathom: true, idx: 0, baseArch: mode === 'arch', trail, key }, '', url);
    return;
  }
  if (st.key !== key) {
    // 换了一屏（进了模块视图、换了个模块、或者回到架构图）：压一条历史，来路上多一个模块
    trail = mode === 'focus' && currentGroup ? st.trail.concat([currentGroup.path]) : [];
    history.pushState({ fathom: true, idx: st.idx + 1, baseArch: st.baseArch, trail, key }, '', url);
    return;
  }
  history.replaceState(Object.assign({}, st, { key }), '', url);
}
// 回架构图：来路上的每一步都是历史里的一条，能退就真的退回去（前进键还能回来）；
// 这个页面是直接打开某个模块的地址进来的，前面没有架构图那一条，才新压一条
function backToArch() {
  const st = history.state;
  if (st && st.fathom && st.idx > 0 && st.baseArch) { history.go(-st.idx); return; }
  mode = 'arch';
  selectedGroup = null;
  showEmpty('点击一个模块看详情');
  render();
  fit();
}
// 按地址里的参数把页面落到对应的状态。第一次打开和浏览器的前进/后退都走这里
function openFromURL() {
  const q = new URLSearchParams(location.search);
  // 文件窗口不是单独一页，是盖在当前这一屏上的：先关掉，等地图的状态恢复完再按地址里的 f 决定开不开
  if (codePane.classList.contains('on')) closeCode();
  const grp = q.get('m') && A.groups.find(x => x.path === q.get('m'));
  if (grp) {
    currentGroup = grp;
    selectedGroup = grp.path;
    expandedBoxes = new Set();
    mode = 'focus';
    selectedPkg = null;
    focusGroup = 'mid';
    viewed.pkg = null;
    viewed.box = 'mid';
    const p = q.get('p');
    if (p && moduleOfPkg.has(p)) { selectedPkg = p; focusGroup = null; viewed.pkg = p; viewed.box = null; }
    else if (q.get('b')) { focusGroup = q.get('b'); viewed.box = q.get('b'); }
    render();
    fitFocus();
    showViewed();
    openFileFromURL(q);
    return;
  }
  mode = 'arch';
  selectedPkg = null;
  focusGroup = null;
  const g = q.get('g') && A.groups.find(x => x.path === q.get('g'));
  // 地址里记的也可能是「仓库文件」：这类改动还在才恢复；换了一次对比它没有了，就回到什么都没选中
  if (g) { selectedGroup = g.path; showGroup(g); }
  else if (q.get('g') === LOOSE.path && looseFiles.length) { selectedGroup = LOOSE.path; showLoose(); }
  else { selectedGroup = null; showEmpty('点击一个模块看详情'); }
  render();
  fit();
  openFileFromURL(q);
}
// 地址里带着 f 就把那个文件开在窗口里；s=old 是看基线版本
function openFileFromURL(q) {
  const f = q.get('f');
  if (f) openDiff(f, 0, q.get('s') === 'old' ? 'old' : 'new');
}
// 右栏显示查看态（右栏此刻该显示的那个包或模块）
function showViewed() {
  if (viewed.pkg) showPkg(viewed.pkg);
  else if (focusGroup && focusGroup !== 'mid') {
    const { side, key } = parseBoxId(focusGroup);
    const g = key === OUTSIDE ? null : A.groups.find(x => x.path === key);
    if (g) showGroup(g, false); else showOutside(side);
  } else showGroup(currentGroup, false);
}
window.addEventListener('popstate', ev => {
  restoring = true;
  try {
    trail = (ev.state && ev.state.trail) || [];
    openFromURL();
  } finally {
    restoring = false;
  }
});

