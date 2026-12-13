// ---------- 图和右栏互相指认 ----------
// ---------- 自定义分组 ----------
// 自定义分组是人定的：一组明确列出来的包，不从属于哪个目录，可以跨模块挑。
// 定义写在仓库的 .fathom/architecture.yaml 里（splits），图是服务端按它重新算的。
// 入口是包行尾的「＋」：点开一个小菜单，列着现有的分组，最下面一行新建。

// 改一处自定义分组。成功返回 true；失败只提示，页面不动
// el 是被点的那个控件（或它所在的行）：等服务端的时候它变淡、不再响应，失败时恢复
async function splitCall(body, el) {
  if (el) el.classList.add('busy');
  try {
    const res = await fetch(apiUrl('/api/annotate'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(Object.assign({ kind: 'split' }, body))
    });
    if (!res.ok) throw new Error(await res.text());
    return true;
  } catch (e) {
    if (el) el.classList.remove('busy');
    alert('保存失败：' + e.message + '\n（需要用 fathomctl serve 打开）');
    return false;
  }
}

// 破坏性的操作点两下：第一下把它换成「再点一下确认」，第二下才真做，几秒不动就恢复原样。
// 不用浏览器自带的确认框：有的内嵌浏览器面板里它根本不弹，点了就像没反应
function armConfirm(el, label, action) {
  if (el._armed) {
    el._armed = false;
    clearTimeout(el._timer);
    action();
    return;
  }
  el._armed = true;
  const old = el.textContent, oldTitle = el.title;
  el.textContent = label;
  el.title = '再点一下就删掉；几秒内不点就取消';
  el.classList.add('armed');
  el._timer = setTimeout(() => {
    if (!el.isConnected) return;
    el._armed = false;
    el.textContent = old;
    el.title = oldTitle;
    el.classList.remove('armed');
  }, 5000);
}

// 改完自定义分组，向服务端要一张新的架构图换上。不整页刷新：缩放、平移、右栏正在看的东西都还在。
// 图上引用的模块对象换成新图里同路径的那个。正在看的模块没有了（它的包被抠光了，或者就是这个分组被删了），退回架构图
async function refreshArch() {
  let na;
  try {
    // 地址里带了排法的参数（pin=1 是入口都固定在第 0 层；unpin 是它改名以前的写法）的原样带上：
    // 不带的话服务按它启动时的参数算，在另一种排法的页面上改分组，保存后图会弹回去
    const qs = new URLSearchParams(location.search);
    const q = new URLSearchParams({ repo: repoPath, base: PARAMS.base || '', target: PARAMS.target || '' });
    ['pin', 'unpin'].forEach(k => { if (qs.has(k)) q.set(k, qs.get(k)); });
    const res = await fetch('/api/arch?' + q.toString());
    if (!res.ok) throw new Error(await res.text());
    na = (await res.json()).arch;
  } catch (e) {
    alert('刷新架构图失败：' + e.message);
    return;
  }
  const oldSel = selectedPkg;
  adoptArch(na);
  buildSum();
  const same = g => g && A.groups.find(x => x.path === g.path) || null;
  currentGroup = same(currentGroup);
  panelGroup = panelGroup === LOOSE ? LOOSE : same(panelGroup);
  if (mode === 'focus' && !currentGroup) {
    mode = 'arch';
    selectedPkg = null; focusGroup = null; viewed.pkg = null; viewed.box = null; selectedGroup = null;
  } else if (mode === 'focus') {
    // 选中的包被加进了别的分组：当前模块里已经没有它，改成选中模块本身
    if (oldSel && !(currentGroup.packages || []).includes(oldSel)) {
      selectedPkg = null; focusGroup = 'mid'; viewed.pkg = null; viewed.box = 'mid';
    }
    selectedGroup = currentGroup.path;
  } else if (selectedGroup && selectedGroup !== LOOSE.path && !A.groups.some(g => g.path === selectedGroup)) {
    selectedGroup = null;
  }
  render();
  if (mode === 'arch') {
    if (panelGroup === LOOSE) showLoose();
    else if (panelGroup) showGroup(panelGroup);
    else showEmpty('点击一个模块看详情');
  } else {
    showViewed();
  }
}

// 加一个包。保存一成功就先给反馈（那一行收起来、提示出现），再向服务端要新的架构图：
// 保存只要几毫秒，换图要过一下服务端，不能让人等换图的时候以为没点上
async function addToSplit(name, pkg) {
  const isNew = !(A.splits || []).some(s => s.name === name);
  const rows = [...panel.querySelectorAll(`.row[data-pkg="${CSS.escape(pkg)}"]`)];
  if (!(await splitCall({ action: 'add', name, pkg }, rows[0]))) return;
  rows.forEach(r => r.classList.add('gone'));
  if (isNew) justPinned = '#' + name;
  toast(`已加到「${name}」`);
  await refreshArch();
}

async function removeFromSplit(name, pkg, row) {
  if (!(await splitCall({ action: 'remove', name, pkg }, row))) return;
  if (row) row.classList.add('gone');
  toast(`已从「${name}」移走`);
  await refreshArch();
}

async function deleteSplit(name, el) {
  if (!(await splitCall({ action: 'delete', name }, el))) return;
  toast(`已删除「${name}」`);
  await refreshArch();
}

// 给自定义分组改名。名字是身份的一部分（模块路径是 #名字），所以地址里的选中、正在看的那个模块都要跟着换
// 别名和原来的名字一样的（图上看着就是没有别名），名字换了别名也跟着换：不然旧的名字会变成一条别名，留在框的第一行
async function renameSplit(grp, name) {
  const oldPath = grp.path, newPath = '#' + name;
  const follow = !!grp.label && grp.label === grp.display;
  if (!(await splitCall({ action: 'rename', name: oldPath.slice(1), to: name }))) return false;
  grp.path = newPath; grp.name = name; grp.display = name;
  if (selectedGroup === oldPath) selectedGroup = newPath;
  // 先等别名写完再换图：两样同时发的话，图可能是按旧别名算出来的
  if (follow) { grp.label = name; await saveAnno('group', newPath, name, 'label'); }
  await refreshArch();
  return true;
}

// 右栏里改自定义分组的名字（标注文件里的键）的小格子。头部和图上的气泡改的是框的第一行显示的那个：
// 起了别名是别名，没起别名才是名字。名字是身份，只在这里改。默认收着，只露一行小字；点开是一个输入框，
// 回车或者点到别处保存，Esc 还原。保存走 renameSplit：键跟着换，图上、地址里、历史里对得上
let splitKeyOpen = false;    // 这一格刚才点开了没有：右栏重画以后照旧
function splitKeyBox(g) {
  return `<details class="split-key"${splitKeyOpen ? ' open' : ''}>` +
    `<summary title="标注文件里用这个名字当键，地址、改名、删除用的也是它">分组的名字（标注文件里的键）</summary>` +
    `<input class="split-key-input" data-path="${esc(g.path)}" value="${esc(g.display)}" spellcheck="false" autocomplete="off" aria-label="分组的名字（标注文件里的键）" title="回车保存，Esc 取消"></details>`;
}
// toggle 不冒泡，只能在捕获阶段接
panel.addEventListener('toggle', ev => { const d = ev.target.closest('.split-key'); if (d) splitKeyOpen = d.open; }, true);
panel.addEventListener('keydown', ev => {
  const inp = ev.target.closest('.split-key-input');
  if (!inp || isImeKey(ev)) return;
  if (ev.key === 'Enter') { ev.preventDefault(); inp.blur(); }
  else if (ev.key === 'Escape') {
    ev.preventDefault();
    inp._cancel = true;
    inp.value = (A.groups.find(x => x.path === inp.dataset.path) || {}).display || inp.value;
    inp.blur();
  }
});
panel.addEventListener('focusout', ev => {
  const inp = ev.target.closest('.split-key-input');
  if (!inp) return;
  const g = A.groups.find(x => x.path === inp.dataset.path), v = inp.value.trim();
  // 还原（Esc）、没改动、清空：都不保存，输入框换回现在的名字
  if (inp._cancel || !g || !v || v === g.display) { inp._cancel = false; if (g) inp.value = g.display; return; }
  inp.classList.add('busy');
  renameSplit(g, v).then(ok => { splitKeyOpen = true; if (!ok) { inp.classList.remove('busy'); inp.value = g.display; } });
});

// 空了的自定义分组：列的包都不在了，图上没有它。列出它的包，每一行可以删掉整个分组
function showEmptySplits() {
  const list = emptySplits();
  let inner = '';
  list.forEach(s => {
    inner += `<div class="sub-head">${esc(s.name)}</div>`;
    (s.missing || []).forEach(p => {
      inner += `<div class="row stale" title="${esc(p)}"><span class="mark del">−</span><span class="kind pkg">包</span><span class="name">${escPath(rel(p))}</span><span class="note">已不在</span></div>`;
    });
    inner += `<div class="row"><span class="rm wide" data-del-split="${esc(s.name)}" title="删掉这个分组和它的职责、备注">删除「${esc(s.name)}」</span></div>`;
  });
  panel.innerHTML = panelHead('grp', '空了的自定义分组', '列的包都不在了，图上没有它们', `${list.length} 个分组`, '自定义分组', true) +
    blk(`哪些包不在了`, `${list.length} 个分组`, inner, true, 'grp', 'split:empty');
  selectedGroup = null;
  panelGroup = null;
  render();
}

// 包行尾的「＋」点开的菜单。列出现有的自定义分组，最下面一行起个名字新建。
// 钉在「＋」的下方、右沿对齐（右栏在页面的右边，往左展开才不会出界）
let splitMenuEl = null;
function closeSplitMenu() {
  if (splitMenuEl) { splitMenuEl.remove(); splitMenuEl = null; }
}
function openSplitMenu(anchor, pkg) {
  closeSplitMenu();
  const m = document.createElement('div');
  m.className = 'split-menu';
  m.innerHTML = `<div class="sm-title">把 <b>${esc(baseName(pkg))}</b> 加到分组</div><div class="sm-list"></div>` +
    `<div class="sm-new"><input placeholder="新分组的名字，回车新建" maxlength="40" title="名字里不能有 / 和 #"><button type="button">新建</button></div>`;
  const existing = (A.splits || []).slice().sort((a, b) => a.name.localeCompare(b.name));
  const list = m.querySelector('.sm-list');
  existing.forEach(s => {
    const it = document.createElement('div');
    it.className = 'sm-item';
    it.innerHTML = `<span class="sm-name">${esc(s.name)}</span><span class="sm-count">${len(s.packages)} 包</span>`;
    if (!len(s.packages)) it.title = '这个分组里的包都不在了；加进来它就重新出现在图上';
    it.addEventListener('click', () => { closeSplitMenu(); addToSplit(s.name, pkg); });
    list.appendChild(it);
  });
  const inp = m.querySelector('input'), btn = m.querySelector('button');
  const create = () => {
    const name = inp.value.trim();
    if (!name) { inp.focus(); return; }
    closeSplitMenu();
    addToSplit(name, pkg);
  };
  btn.addEventListener('click', create);
  inp.addEventListener('keydown', ev => {
    if (isImeKey(ev)) return;
    if (ev.key === 'Enter') { ev.preventDefault(); create(); }
    else if (ev.key === 'Escape') { ev.preventDefault(); closeSplitMenu(); }
  });
  document.body.appendChild(m);
  const r = anchor.getBoundingClientRect();
  let left = r.right - m.offsetWidth;
  if (left < 8) left = 8;
  let top = r.bottom + 6;
  if (top + m.offsetHeight > window.innerHeight - 8) top = Math.max(8, r.top - m.offsetHeight - 6);
  m.style.left = left + 'px';
  m.style.top = top + 'px';
  splitMenuEl = m;
  inp.focus();
}
// 点到菜单外面就关掉
document.addEventListener('mousedown', ev => { if (splitMenuEl && !splitMenuEl.contains(ev.target)) closeSplitMenu(); });

// 一句操作结果的提示，出现在页面底部中间，不到两秒就淡掉
let toastTimer = 0;
function toast(msg) {
  let t = document.getElementById('toast');
  if (!t) { t = document.createElement('div'); t.id = 'toast'; document.body.appendChild(t); }
  t.textContent = msg;
  t.classList.add('on');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.classList.remove('on'), 1800);
}

