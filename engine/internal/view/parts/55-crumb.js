// ---------- 面包屑（固定在页头，不跟图动）----------
// 能点的段是蓝色、悬停有底色；最后一段是当前页，加粗黑色。它跟右栏正在显示的详情走（查看态）：
// 在右栏点一行只改图上的选中，面包屑不变
const crumbEl = document.getElementById('crumb');
const groupName = g => g ? (g.label || g.display || g.path) : '…';
const CRUMB_PIN = '<svg class="crumb-pin" viewBox="0 0 16 16" aria-hidden="true"><path d="M8 1.5a4.5 4.5 0 0 0-4.5 4.5c0 3.2 4.5 8.5 4.5 8.5s4.5-5.3 4.5-8.5A4.5 4.5 0 0 0 8 1.5zm0 6.2a1.8 1.8 0 1 1 0-3.6 1.8 1.8 0 0 1 0 3.6z" fill="currentColor"/></svg>';
function renderCrumb() {
  crumbEl.innerHTML = CRUMB_PIN;
  // 点任何一段都先关掉文件窗口：窗口是盖在当前这一屏上的，换页面就不该留着
  const link = (text, tip, fn) => {
    const s = document.createElement('span');
    s.className = 'crumb-item';
    s.textContent = text;
    s.title = tip;
    s.addEventListener('click', () => { closeCode(); fn(); });
    return s;
  };
  const cur = text => { const s = document.createElement('span'); s.className = 'crumb-cur'; s.textContent = text; s.title = text; return s; };
  const sep = () => { const s = document.createElement('span'); s.className = 'crumb-sep'; s.textContent = '›'; return s; };
  const segs = [];        // 能点的段
  let last;               // 当前页
  // 面包屑的每一段对应浏览器历史里的一条：架构图，和一路进来的每个模块视图。所以它和后退键一一对应。
  // 当前这一页里选中的东西（架构页选的模块、模块视图里选的包或上下游的框）不另起一段，当作后缀写在当前段的后面：
  // 以前多起一段，点几下就有好几段，而后退键并不跟着走，点了什么效果没法预期。
  // 带后缀的当前段可以点：点了就是取消这个选中，只看这一页本身
  let suffix = '', clearSel = null;
  const deselectArch = () => { selectedGroup = null; showEmpty('点击一个模块看详情'); render(); fit(); };
  const deselectFocus = () => { selectedPkg = null; focusGroup = 'mid'; viewed.pkg = null; viewed.box = 'mid'; render(); showGroup(currentGroup, false); };
  if (mode === 'arch') {
    if (panelGroup === LOOSE) { suffix = LOOSE.label; clearSel = deselectArch; }
    else if (panelGroup) { suffix = groupName(panelGroup); clearSel = deselectArch; }
    last = '架构图';
  } else {
    segs.push(['架构图', '回到架构图', backToArch]);
    if (viewed.pkg) { suffix = rel(viewed.pkg); clearSel = deselectFocus; }
    else if (viewed.box && viewed.box !== 'mid') {
      const { key } = parseBoxId(viewed.box);
      suffix = labelOf(A.groups.find(x => x.path === key), key);
      clearSel = deselectFocus;
    }
    trail.forEach((path, i) => {
      const name = groupName(A.groups.find(x => x.path === path) || { path });
      if (i < trail.length - 1) { segs.push([name, '后退到这一步', () => history.go(-(trail.length - 1 - i))]); return; }
      last = name;
    });
    if (!trail.length) last = groupName(currentGroup);
  }
  // 文件窗口开着：它就是当前页，原来那一页退成能点的一段
  if (codePane.classList.contains('on') && code) {
    if (last) segs.push([last, '关掉文件窗口，回到这里', () => {}]);
    last = code.file.slice(code.file.lastIndexOf('/') + 1);
  }
  segs.forEach(([text, tip, fn]) => crumbEl.append(link(text, tip, fn), sep()));
  if (suffix) {
    const s = document.createElement('span');
    s.className = 'crumb-cur clickable';
    s.textContent = `${last || '…'}：${suffix}`;
    s.title = '「' + suffix + '」是这一页里选中的东西，不是另一页。点一下取消选中，只看这一页本身';
    s.addEventListener('click', () => { closeCode(); clearSel(); });
    crumbEl.appendChild(s);
  } else {
    crumbEl.appendChild(cur(last || '…'));
  }
}

