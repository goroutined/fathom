// ---------- 架构图上选中模块的气泡 ----------
// 选中的模块框右侧冒出两个圆气泡：改名、进入视图。全部直接摆出来，不收进菜单。
// 做成 HTML 浮层而不是画在 SVG 里：图缩放时它不变小；图平移缩放时按框的位置重新定位
let grpTools = null;      // 两个气泡的容器（原点在框的右边沿、竖向中点）
let grpRename = null;     // 改名的胶囊，打开时替换掉改名那个气泡
let quietTools = false;   // 这一次重建气泡不播弹出动画（改名保存后图重画，气泡跟着重建，不该再弹一遍）
const BUBBLE = 48, BUBBLE_GAP = 8;   // 气泡直径、两个气泡之间的距离
const ICON_EDIT = '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M11.3 2.7l2 2L5.6 12.4l-2.8.8.8-2.8z"/></svg>';
const ICON_GO = '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M5.5 10.5l5-5M6.5 5.5h4v4"/></svg>';
const ICON_OK = '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 8.5l3 3 6-6.5"/></svg>';
const ICON_NO = '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/></svg>';
function svgButton(cls, icon, tip, fn) {
  const b = document.createElement('button');
  b.type = 'button';
  b.className = cls;
  b.title = tip;
  b.innerHTML = icon;
  b.addEventListener('click', fn);
  return b;
}
// 气泡的位置：框右边沿外 10 像素，两个气泡竖着排在框的上下（中点上下各半个气泡多一点）
const BUBBLE_X = 10, BUBBLE_DY = 28;
// 气泡从框的边沿弹出来：出发点在框的边沿上，轨迹朝着背离框中心的方向（角度对着框的中心），
// 冲过头再弹回来。每个气泡按自己的位置算方向和距离
function popOut(el, fromX, fromY, delay) {
  const len = Math.hypot(fromX, fromY) || 1;
  const over = 0.22;   // 冲过头的比例
  el.animate([
    { transform: `translate(${fromX}px, ${fromY}px) scale(.2)`, opacity: 0, easing: 'cubic-bezier(.2,.7,.3,1)' },
    { transform: `translate(${-fromX * over}px, ${-fromY * over}px) scale(1.12)`, opacity: 1, offset: .58, easing: 'cubic-bezier(.4,0,.6,1)' },
    { transform: `translate(${fromX * 0.06}px, ${fromY * 0.06}px) scale(.97)`, offset: .8, easing: 'cubic-bezier(.4,0,.6,1)' },
    { transform: 'none', opacity: 1 },
  ], { duration: 420, delay, fill: 'backwards' });
}
function syncGroupTools() {
  // 选中的是「孤岛包」时框是 .island-svg（它不占层，不走模块框那条路），改名和进入视图两个气泡照样从它右边冒出来
  const sel = mode === 'arch' && selectedGroup ? CSS.escape(selectedGroup) : '';
  const g = sel ? document.querySelector(`.grp-svg[data-path="${sel}"], .island-svg[data-path="${sel}"]`) : null;
  if (!g) { closeGroupTools(); return; }
  // 选中的框换了（或者刚重画过）才重建，平移缩放只挪位置，不重放弹出动画
  if (!grpTools || grpTools._for !== g) {
    closeGroupTools();
    const grp = A.groups.find(x => x.path === selectedGroup);
    grpTools = document.createElement('div');
    grpTools.className = 'grp-tools';
    grpTools._for = g;
    grpTools._grp = grp;
    const edit = svgButton('tool-bubble', ICON_EDIT, '修改名字：气泡从中展开成输入框，回车保存、Esc 取消，清空恢复默认名', () => startRename(grp));
    const go = svgButton('tool-bubble', ICON_GO, '进入这个模块的视图（等于双击）', () => goModule(grp));
    edit.style.left = go.style.left = BUBBLE_X + 'px';
    edit.style.top = (-BUBBLE_DY - BUBBLE / 2) + 'px';
    go.style.top = (BUBBLE_DY - BUBBLE / 2) + 'px';
    edit._dy = -BUBBLE_DY; go._dy = BUBBLE_DY;
    grpTools.append(edit, go);
    stage.appendChild(grpTools);
    if (!quietTools) popBubbles();
    quietTools = false;
  }
  placeGroupTools(g);
  if (grpRename) placeRename(g);
}
// 容器的原点放在框的右边沿、竖向中点；气泡相对它定位
function placeGroupTools(g) {
  const r = g.getBoundingClientRect(), sr = stage.getBoundingClientRect();
  grpTools.style.left = (r.right - sr.left) + 'px';
  grpTools.style.top = (r.top - sr.top + r.height / 2) + 'px';
}
function placeRename(g) {
  const r = g.getBoundingClientRect(), sr = stage.getBoundingClientRect();
  grpRename.style.left = (r.right - sr.left + BUBBLE_X) + 'px';
  grpRename.style.top = (r.top - sr.top + r.height / 2 - BUBBLE_DY - BUBBLE / 2) + 'px';
}
// 弹出：出发点在框的右边沿上（气泡中心正好落在边沿线上）。框中心、出发点、气泡终点在同一条线上，
// 所以气泡是沿着「背离框中心」的方向飞出来的。第二个气泡晚 80 毫秒出发，有先后
function popBubbles() {
  const g = grpTools._for;
  const halfW = g.getBoundingClientRect().width / 2;
  [...grpTools.children].forEach((el, i) => {
    const dy = el._dy;                            // 气泡中心在竖向偏离框中点的量
    const dx = BUBBLE_X + BUBBLE / 2;             // 气泡中心离框右边沿的距离
    const k = halfW / (halfW + dx);               // 出发点在「框中心 → 终点」线上的比例
    popOut(el, -dx, dy * (k - 1), i * 80);
  });
}
function closeGroupTools() {
  if (grpTools) { grpTools.remove(); grpTools = null; }
  if (grpRename) { grpRename.remove(); grpRename = null; }
}
// 改名：改名那个气泡从中劈开，左半圆留在原地，向右展开成胶囊（中间输入框、右边确认和取消）
function startRename(grp) {
  // 改的是框的第一行显示的那个：自定义分组起了看得出来的别名（别名和名字不一样）就是别名，没起别名（或者别名和名字一样）
  // 就是名字——名字是身份，改它走改名，清空名字不算改。和右栏头部是同一个规矩（见 72-anno.js 的失焦保存）
  const named = grp.manual && !(grp.label && grp.label !== grp.display);
  const was = named ? grp.display : (grp.label || '');
  const g = grpTools._for;
  const edit = grpTools.querySelector('.tool-bubble');
  const pill = document.createElement('div');
  pill.className = 'grp-rename';
  const cap = document.createElement('div');
  cap.className = 'cap';
  cap.innerHTML = ICON_EDIT;
  const inp = document.createElement('input');
  inp.value = was;
  // 没起别名时输入框里空着，灰字是它默认显示的名字：和图上的框、右栏头部同一个写法（见 displayName）
  inp.placeholder = displayName(grp);
  inp.title = named ? '回车保存，Esc 取消' : '回车保存，Esc 取消；清空恢复默认名';
  let done = false;
  const finish = save => {
    if (done) return;
    done = true;
    const v = inp.value.trim();
    const changed = save && v !== was && !(named && !v);
    // 确认和取消都是把胶囊收回到那个圆气泡：收到 48 像素时正好和改名气泡一个样子，这时把它换回来。
    // 不重建气泡，也就不会再弹一遍
    const collapse = () => {
      const w = pill.getBoundingClientRect().width;
      pill.animate([{ width: w + 'px' }, { width: BUBBLE + 'px' }], { duration: 90, easing: 'cubic-bezier(.4,0,.6,1)', fill: 'forwards' })
        .onfinish = () => {
          pill.remove();
          grpRename = null;
          if (changed) {
            // 改的是自定义分组的名字：名字是身份，走改名；图重画后气泡重建，但不要再弹一遍
            if (named) { quietTools = true; renameSplit(grp, v); return; }
            grp.label = v;
            saveAnno('group', grp.path, v, 'label');
            quietTools = true;                      // 图重画时气泡跟着重建，但不要再弹
            render();
            if (panelGroup === grp) showGroup(grp);
          } else {
            edit.style.visibility = '';
          }
        };
    };
    collapse();
  };
  inp.addEventListener('keydown', ev => {
    if (isImeKey(ev)) return;
    if (ev.key === 'Enter') { ev.preventDefault(); finish(true); }
    else if (ev.key === 'Escape') { ev.preventDefault(); finish(false); }
  });
  pill.append(cap, inp,
    svgButton('', ICON_OK, '保存', () => finish(true)),
    svgButton('', ICON_NO, '取消', () => finish(false)));
  // 胶囊的宽度：放得下名字就行，但不超出画面
  const sr = stage.getBoundingClientRect();
  const left = g.getBoundingClientRect().right - sr.left + BUBBLE_X;
  const want = Math.max(300, Math.min(560, inp.value.length * 14 + 48 + 80 + 28));
  const width = Math.max(BUBBLE + 120, Math.min(want, sr.width - left - 8));
  pill.style.width = BUBBLE + 'px';
  edit.style.visibility = 'hidden';
  grpRename = pill;
  stage.appendChild(pill);
  placeRename(g);
  pill.animate([{ width: BUBBLE + 'px' }, { width: width + 'px' }], { duration: 160, easing: 'cubic-bezier(.2,.8,.2,1)', fill: 'forwards' })
    .onfinish = () => { pill.style.width = width + 'px'; };
  setTimeout(() => { inp.focus(); inp.select(); }, 80);
}

