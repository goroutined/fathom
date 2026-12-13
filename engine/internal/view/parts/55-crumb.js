// ---------- 面包屑（固定在页头，不跟图动）----------
// 能点的段是蓝色、悬停有底色；最后一段是当前页，加粗黑色。它跟右栏正在显示的详情走（查看态）：
// 在右栏点一行只改图上的选中，面包屑不变
const crumbEl = document.getElementById('crumb');
// 模块的名字和图上的框、右栏的头部用的是同一个函数（见 displayName）。来路上已经不在图上的模块只剩一个路径，照原样写
const groupName = g => g ? (('path' in g) && !('display' in g) && !g.label ? g.path : displayName(g)) : '…';
const CRUMB_PIN = '<svg class="crumb-pin" viewBox="0 0 16 16" aria-hidden="true"><path d="M8 1.5a4.5 4.5 0 0 0-4.5 4.5c0 3.2 4.5 8.5 4.5 8.5s4.5-5.3 4.5-8.5A4.5 4.5 0 0 0 8 1.5zm0 6.2a1.8 1.8 0 1 1 0-3.6 1.8 1.8 0 0 1 0 3.6z" fill="currentColor"/></svg>';
// 选中项在面包屑里怎么写：模块视图是右栏正在看的包，没有包就是选中的上下游模块框；
// 架构页是选中的模块，「仓库文件」和模块一个待遇
function pickText(pkg, box, grp) {
  if (pkg) return rel(pkg);
  if (box && box !== 'mid') { const { key } = parseBoxId(box); return displayName(A.groups.find(x => x.path === key)) || key; }
  if (grp === LOOSE) return LOOSE.label;
  return grp ? groupName(grp) : '';
}
// 回到某一条历史以后选中的是什么，照那一条自己的地址算，读法和 openFromURL 恢复页面时一样：
// 有模块（m）就是模块视图，先看包（p），包不在图上就看模块框（b）；没有模块就是架构页，看选中的模块（g）
function pickOf(url) {
  if (!url) return '';
  const q = new URLSearchParams((url.split('?')[1] || '').split('#')[0]);
  const m = q.get('m');
  if (m && A.groups.find(x => x.path === m)) {
    const p = q.get('p');
    return moduleOfPkg.has(p) ? pickText(p, null, null) : pickText(null, q.get('b'), null);
  }
  const g = q.get('g');
  if (g === LOOSE.path && looseFiles.length) return pickText(null, null, LOOSE);
  return pickText(null, null, (g && A.groups.find(x => x.path === g)) || null);
}
function renderCrumb() {
  crumbEl.innerHTML = CRUMB_PIN;
  // 点任何一段都先关掉文件窗口：窗口是盖在当前这一屏上的，换页面就不该留着。
  // 能点的段写成「页面名：点下去回去以后选中的东西」，那一页没有选中就只写页面名；
  // 写全的文字同时放进 title，这一段放不下被截断了也能看到
  const link = (name, pick, tip, fn) => {
    const s = document.createElement('span');
    s.className = 'crumb-item';
    s.textContent = pick ? `${name}：${pick}` : name;
    s.title = `${s.textContent}（${tip}）`;
    // 点哪一段都只走一次历史，不先关文件窗口再退（那样是两步）。要落到的那一条自己不带窗口，落下去时窗口会关；
    // 「架构图」那一段退不回去、要新开一页时，backToArch 自己会先把窗口关掉
    s.addEventListener('click', fn);
    return s;
  };
  const cur = text => { const s = document.createElement('span'); s.className = 'crumb-cur'; s.textContent = text; s.title = text; return s; };
  const sep = () => { const s = document.createElement('span'); s.className = 'crumb-sep'; s.textContent = '›'; return s; };
  const segs = [];        // 能点的段：页面名、回去以后选中的东西、提示、点了做什么
  let last;               // 当前页
  // 面包屑的每一段对应浏览器历史里的一条：架构图，和一路进来的每个模块视图。所以它和后退键一一对应。
  // 当前这一页里选中的东西（架构页选的模块、模块视图里选的包或上下游的框）不另起一段，当作后缀写在当前段的后面：
  // 以前多起一段，点几下就有好几段，而后退键并不跟着走，点了什么效果没法预期。
  // 当前段不能点：它就是现在这一页。要取消选中，点图上的空白处
  // 能点的段也带着它那一页的选中，就是点下去会恢复的那个：看面包屑就知道每一段回去以后选中的是谁
  let suffix = '';
  if (mode === 'arch') {
    suffix = pickText(null, null, panelGroup);
    last = '架构图';
  } else {
    segs.push(['架构图', pickOf(archStop()), '回到架构图', backToArch]);
    suffix = pickText(viewed.pkg, viewed.box, null);
    // 来路上每个模块视图一段，最后一个是当前页。点中间的某一段是往回退到那一条，回去以后选中的是什么，看那一条最后的地址
    // 文件窗口自己占着一条历史时（状态里带着 file），来路上每一段都多隔一步
    const over = history.state && history.state.file ? 1 : 0;
    trail.forEach((path, i) => {
      const step = trail.length - 1 - i;    // 它在来路的倒数第几步
      const name = groupName(A.groups.find(x => x.path === path) || { path });
      if (step) {
        const back = step + over;           // 离当前这一条几步
        segs.push([name, pickOf(stopBack(back)), '后退到这一步', () => history.go(-back)]);
        return;
      }
      last = name;
    });
    if (!trail.length) last = groupName(currentGroup);
  }
  // 文件窗口开着：它就是当前页，原来那一页退成能点的一段。点它就是关窗口：
  // 这一条历史是窗口自己压的，关窗口等于后退一步；不是（直接带着文件地址打开的）就原地关
  if (codePane.classList.contains('on') && code) {
    if (last) segs.push([last, suffix, '关掉文件窗口，回到这里', () => closeCode()]);
    last = code.file.slice(code.file.lastIndexOf('/') + 1);
  }
  segs.forEach(([name, pick, tip, fn]) => crumbEl.append(link(name, pick, tip, fn), sep()));
  if (suffix) {
    const s = cur(`${last || '…'}：${suffix}`);
    s.title = `${last}：后面的「${suffix}」是这一页里选中的东西，不是另一页`;
    crumbEl.appendChild(s);
  } else {
    crumbEl.appendChild(cur(last || '…'));
  }
}

