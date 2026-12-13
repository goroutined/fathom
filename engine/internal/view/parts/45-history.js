// ---------- 地址和历史 ----------
// 地址始终是页面当前的状态：在哪个模块视图（m）、右栏正在显示哪个包（p）或哪个模块框（b）、架构页看的是哪个模块（g）。
// 历史在「进/换模块视图」和「文件窗口从关到开」时各压一条；同一个模块里点来点去、文件窗口开着时换文件，
// 只原地改地址（replaceState），历史不多，但每一条历史记的是那一屏最后的状态，后退回去就是离开时的样子，地址随时可以复制。
// 文件窗口开着时，键的后面带上这个后缀：所以窗口从关到开键就变了，会压一条；开着的时候换文件、跳行、切换新旧版本键不变
const FILE_KEY = '|file';
function locationKey() { return (mode === 'focus' && currentGroup ? 'focus:' + currentGroup.path : 'arch') + (codePane.classList.contains('on') ? FILE_KEY : ''); }
// 这一条历史是不是「文件窗口开着」的那一条
const isFileEntry = st => !!(st && st.fathom && typeof st.key === 'string' && st.key.endsWith(FILE_KEY));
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
// ---------- 来路上每一条最后停在哪 ----------
// 浏览器只把当前这一条的地址交给页面，前面几条的拿不到；面包屑却要写出「点这一段回去，选中的是哪个」。
// 所以页面自己留一份：历史序号 → 那一条最后的地址。只留地址、不留选中项：回去是照那一条的地址恢复的，
// 选中项到画面包屑时再从地址里读（pickOf，读法和 openFromURL 一样），写出来的和真正落下去的不会各说各的。
// 这一份只在本次打开的页面里，刷新就没了；所以压新的一条历史时把它写进那一条的状态（stops），跟着历史存下来
const stopURL = {};         // 本页打开以后写到过的那些条
function stopOf(idx) {
  const kept = (history.state && history.state.stops) || {};   // 当前这一条的状态里跟着存下来的
  return stopURL[idx] || kept[idx] || '';
}
// 往回退 back 步那一条（来路上的某个模块视图）最后的地址
function stopBack(back) {
  const st = history.state;
  return st && st.fathom ? stopOf(st.idx - back) : '';
}
function syncHistory() {
  const url = stateURL(), st = history.state, key = locationKey();
  if (!st || !st.fathom) {
    // 这个页面第一次打开（或者是从别的页面跳过来的）：当前这条历史就是起点
    trail = mode === 'focus' && currentGroup ? [currentGroup.path] : [];
    history.replaceState({ fathom: true, idx: 0, baseArch: mode === 'arch', trail, key, stops: {} }, '', url);
    stopURL[0] = url;
    return;
  }
  if (st.key !== key) {
    // 文件窗口在原地关掉了：还是同一屏，只把这一条改成关着的样子，不压。走到这里的是直接带着文件地址打开的页面
    // （前面没有可退的那一条），或者正按前进后退恢复页面
    if (st.key === key + FILE_KEY) {
      history.replaceState(Object.assign({}, st, { key, file: false }), '', url);
      stopURL[st.idx] = url;
      return;
    }
    // 只是文件窗口打开了：还是同一屏，来路不变。压一条是为了让返回键能回到刚才那一页；
    // 这一条标上 file，以后关窗口（关闭按钮、Esc、面包屑上点那一页）就等价于后退一步（见 closeCode）
    const fileOpened = st.key + FILE_KEY === key;
    // 换了一屏（进了模块视图、换了个模块、或者回到架构图）：压一条历史，来路上多一个模块
    trail = fileOpened ? st.trail : (mode === 'focus' && currentGroup ? st.trail.concat([currentGroup.path]) : []);
    // 要离开的这一条，它最后的地址就是此刻地址栏里的地址。把它和来到它为止的每一条一起写进新那条的状态：
    // 本页自己记下的最新，没记到的（中间刷新过页面）沿用上一条状态里存的；序号比它大的是已经不在的前进项，不带
    stopURL[st.idx] = location.pathname + location.search + location.hash;
    const known = Object.assign({}, st.stops, stopURL), stops = {};
    Object.keys(known).forEach(i => { if (+i <= st.idx) stops[i] = known[i]; });
    history.pushState({ fathom: true, idx: st.idx + 1, baseArch: st.baseArch, trail, key, stops, file: fileOpened }, '', url);
    stopURL[st.idx + 1] = url;
    return;
  }
  history.replaceState(Object.assign({}, st, { key }), '', url);
  stopURL[st.idx] = url;
}
// 来路上有没有一条能真的退回去的架构图：从架构图一路点进来的才有；页面是直接带着模块的地址打开的没有
function hasArchStop() {
  const st = history.state;
  return !!(st && st.fathom && st.idx > 0 && st.baseArch);
}
// 回架构图：来路上的每一步都是历史里的一条，能退就真的退回去（前进键还能回来）；
// 这个页面是直接打开某个模块的地址进来的，前面没有架构图那一条，才新压一条
function backToArch() {
  if (hasArchStop()) { history.go(-history.state.idx); return; }
  // 退不回去时要新开一页架构图：文件窗口不是单独的一页，先在原地把它关掉
  if (codePane.classList.contains('on')) closeCode(true);
  // 没有可退的历史（页面是直接带着模块的地址打开的）：回到架构图时把这个模块选中，
  // 和「从架构图点进来」的那条路一样，看着是带着选中状态回去的
  mode = 'arch';
  selectedGroup = currentGroup ? currentGroup.path : null;
  if (currentGroup) showGroup(currentGroup); else showEmpty('点击一个模块看详情');
  render();
  fit();
}
// 面包屑上点「架构图」会落到哪一页的地址，给面包屑算「回去以后选中的是哪个」用（pickOf）。
// 能退回去就是来路起点那一条，看它最后的地址；退不回去时 backToArch 不落到哪一条历史，
// 而是新开一页架构图、选中当前模块，等同于一个只带着 g=当前模块 的地址
function archStop() {
  if (hasArchStop()) return stopOf(0);
  return currentGroup ? '?g=' + encodeURIComponent(currentGroup.path) : '';
}
// 按地址里的参数把页面落到对应的状态。第一次打开和浏览器的前进/后退都走这里
function openFromURL() {
  const q = new URLSearchParams(location.search);
  // 文件窗口不是单独一页，是盖在当前这一屏上的。落到的那一条不带文件窗口（地址里没有 f）才先关掉，
  // 等地图的状态恢复完再按地址里的 f 决定开不开；从带窗口的一条落到另一条带窗口的（比如在文件窗口里从右栏进了别的模块），
  // 窗口不动，只换里面的文件
  if (codePane.classList.contains('on') && !(isFileEntry(history.state) && q.get('f'))) closeCode(true);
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

