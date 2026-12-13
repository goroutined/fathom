// ---------- 事件 ----------
gBoxes.addEventListener('click', ev => {
  const back = ev.target.closest('.back-btn-svg');
  if (back) return;

  // 模块视图里点两侧框中的包名：选中它
  const item = ev.target.closest('.focus-item-svg');
  // SVG 元素的 dataset 在某些浏览器里读不到，用 getAttribute 更稳
  const pkgPath = item ? item.getAttribute('data-pkg') : null;
  if (item && pkgPath) { selectFocusPkg(pkgPath); return; }

  const pkgEl = ev.target.closest('.pkg');
  if (pkgEl) { goPkg(pkgEl.dataset.pkg); return; }

  // 「仓库文件」：和点模块一个规矩，选中它并看它的详情
  if (ev.target.closest('.loose-svg')) { selectLoose(); return; }

  // 「孤岛包」：也是点模块的规矩，选中它，右栏列出它的包
  if (ev.target.closest('.island-svg')) { selectIsland(); return; }

  const grpEl = ev.target.closest('.grp-svg');
  if (grpEl) {
    // 双击进模块视图。第二次单击紧跟着第一次时先不动，不然会把刚选中的模块又取消掉，画面闪一下
    const now = performance.now();
    const again = lastGrpClick.path === grpEl.dataset.path && now - lastGrpClick.at < 320;
    lastGrpClick = { path: grpEl.dataset.path, at: now };
    if (again) return;
    // 点模块就是选中它并看它的详情，已经选中的再点一下也不变。取消选中只靠点空白处，
    // 不然「先单击选中、再双击进视图」时第一次单击会把它取消掉，右栏还会闪一下
    selectedGroup = grpEl.dataset.path;
    showGroup(A.groups.find(x => x.path === grpEl.dataset.path));
    render();
  }
});

// 架构图上双击一个模块：进到它的模块视图，选中的是这个模块本身，不选具体的包
gBoxes.addEventListener('dblclick', ev => {
  if (mode !== 'arch') return;
  // 双击「孤岛包」：进到它的视图，中间一列是这些包
  if (ev.target.closest('.island-svg')) { goModule(islandGroup()); return; }
  const grpEl = ev.target.closest('.grp-svg');
  if (grpEl) goModule(A.groups.find(g => g.path === grpEl.dataset.path));
});

// 架构图上不再做「悬停预览」：原来没选中时悬停一个模块就把右栏换成它的详情，鼠标移开右栏和图上的「查看」
// 标记却留在最后悬停的那个模块上，和点选出来的详情分不清。现在右栏只跟点击走，悬停只亮对应元素
// 平移缩放
const stage = document.getElementById('stage');
let view = { x: 0, y: 0, k: 1 };
const world = svg.querySelector('#world');
function applyView() {
  world.setAttribute('transform', `translate(${view.x},${view.y}) scale(${view.k})`);
  syncInlineEdits();
  syncGroupTools();
}
// 缩放、平移、重新适配都会挪动层名，盖在它上面的就地编辑框要跟着走
function syncInlineEdits() {
  if (!stage) return;
  stage.querySelectorAll('.inline-edit').forEach(inp => {
    const t = inp._for;
    if (!t || !t.isConnected) return;
    placeInlineEdit(inp, t);
  });
}
function placeInlineEdit(inp, textEl) {
  const r = textEl.getBoundingClientRect(), sr = stage.getBoundingClientRect();
  inp.style.left = (r.left - sr.left - 6) + 'px';
  inp.style.top = (r.top - sr.top - 4) + 'px';
}
function fit() {
  const r = stage.getBoundingClientRect();
  if (!r.width || !r.height) return;
  const k = Math.min(r.width / width, r.height / height, 1.6) * 0.95;
  view.k = k;
  view.x = (r.width - width * k) / 2;
  view.y = (r.height - height * k) / 2;
  applyView();
}
stage.addEventListener('wheel', ev => {
  ev.preventDefault();
  const r = stage.getBoundingClientRect();
  const mx = ev.clientX - r.left, my = ev.clientY - r.top;
  const oldK = view.k;
  const k = Math.max(0.06, Math.min(4, oldK * (ev.deltaY > 0 ? 0.88 : 1.14)));
  view.x = mx - (mx - view.x) * (k / oldK);
  view.y = my - (my - view.y) * (k / oldK);
  view.k = k;
  applyView();
}, { passive: false });

// 拖动和点击要分开：拖动画布不该把聚焦取消掉。
// 判据是位移超过 4px 才算拖，松手时没超过就当点击。
let drag = null;
stage.addEventListener('mousedown', ev => {
  // 层名也要排除：松手时重画会把文字元素换掉，click 就落空了
  if (ev.target.closest('.grp-svg') || ev.target.closest('.island-svg') || ev.target.closest('.pkg') || ev.target.closest('.back-btn-svg') ||
      ev.target.closest('.grp-tools') || ev.target.closest('.grp-rename') || ev.target.closest('.focus-group-svg') ||
      ev.target.closest('.band-edit-svg') || ev.target.closest('.inline-edit') || ev.target.closest('.loose-svg')) return;
  drag = { x: ev.clientX, y: ev.clientY, vx: view.x, vy: view.y, moved: false };
  stage.classList.add('dragging');
});
window.addEventListener('mousemove', ev => {
  if (!drag) return;
  const dx = ev.clientX - drag.x, dy = ev.clientY - drag.y;
  if (!drag.moved && Math.abs(dx) + Math.abs(dy) > 4) drag.moved = true;
  if (!drag.moved) return;
  view.x = drag.vx + dx;
  view.y = drag.vy + dy;
  applyView();
});
window.addEventListener('mouseup', () => {
  if (!drag) return;
  const wasClick = !drag.moved;
  drag = null;
  stage.classList.remove('dragging');
  if (!wasClick) return;
  // 只有架构图点空白才取消选中（右栏清空）。包图点空白什么都不做——
  // 要回去用页头的面包屑，误触不该丢掉当前视图。右栏先清再重画，面包屑跟着右栏走
  if (mode === 'arch') { selectedGroup = null; showEmpty('点击一个模块看详情'); render(); }
});

