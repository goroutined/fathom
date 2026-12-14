// ---------- 图和右栏互相指认 ----------
// 鼠标放在图上的包、线上，或者右栏的包行上，两边的对应元素一起亮，方便对照。
// 悬停一个包等于悬停它的线：包和它的线一起亮；线是合并成一条车道的，整条车道一起亮。
// 移开就恢复，不影响选中。图上的包和右栏的包行都带着 data-pkg，靠它互找。
let hoverEls = [];
function setHoverEls(els) {
  hoverEls.forEach(el => el.classList.remove('hover'));
  hoverEls = els;
  hoverEls.forEach(el => el.classList.add('hover'));
}
// SVG 元素的 dataset 在有的浏览器里读不到，统一读属性
const dataOf = (el, name) => el.getAttribute(name) || (el.dataset && el.dataset[name]) || '';
// 一个包在图上（中间的节点、两侧框里的行）和右栏里的全部元素
const pkgEls = p => [
  ...gBoxes.querySelectorAll(`g[data-pkg="${CSS.escape(p)}"]`),
  ...panel.querySelectorAll(`[data-pkg="${CSS.escape(p)}"]`),
];
// 图上亮着的线里，一头是这个包的。暗的线不算：暗的线太多，一碰就亮反而分不清
const linesOfPkg = p => [...gLinks.querySelectorAll('.dep-svg.on'), ...gBoxes.querySelectorAll('.dep-svg.on')]
  .filter(l => dataOf(l, 'data-from') === p || dataOf(l, 'data-to') === p);
// 组内的线按车道分段画（见 drawIntra）：每段带 data-lane，空格分开的几个编号表示这一段是几条车道合用的
const laneIds = line => dataOf(line, 'data-lane').split(' ').filter(Boolean);
// 这几条车道的全部段
const laneSegs = ids => [...gBoxes.querySelectorAll('.dep-svg[data-lane]')]
  .filter(s => dataOf(s, 'data-lane').split(' ').some(id => ids.includes(id)));
// 一条车道是一个整体：它的全部段，加上箭头指的包和每一段横线的来源包，一起亮
const hoverLane = ids => {
  const segs = laneSegs(ids), pkgs = new Set();
  segs.forEach(s => ['data-from', 'data-to'].forEach(k => { const v = dataOf(s, k); if (v) pkgs.add(v); }));
  setHoverEls([...[...pkgs].flatMap(pkgEls), ...segs]);
};
// 悬停一个包：包自己、它的线、这些线另一头的包都亮。它的线里属于合并车道的，整条车道一起亮；
// 同一条车道里别的来源包不亮。默认状态下 quiet 的线靠 lit 提亮（见 quietHover），这里不加 hover
const hoverPkg = p => {
  const own = linesOfPkg(p), ids = new Set(), pkgs = new Set([p]);
  own.forEach(l => {
    laneIds(l).forEach(id => ids.add(id));
    ['data-from', 'data-to'].forEach(k => { const v = dataOf(l, k); if (v) pkgs.add(v); });
  });
  const quiet = svg.classList.contains('quiet-links');
  // 它的线 = 车道的全部段（有合并车道的话）+ 它自己那些不在车道里的线
  const lines = new Set(ids.size ? laneSegs([...ids]) : []);
  own.forEach(l => lines.add(l));
  setHoverEls([...[...pkgs].flatMap(pkgEls), ...[...lines].filter(l => !quiet || !l.classList.contains('quiet'))]);
};
const hoverGraph = ev => {
  // 反过来的指认：鼠标在图上指着架构图的模块框、「仓库文件」那一栏，或者模块视图的包行，
  // 左侧文件树里属于它的改动文件行一起亮（和「悬停文件亮模块」是同一种文件行样式，见 79-tree.js）。
  // 孤岛包的框不在内；指着的不是这些东西（线、空白）就清掉
  {
    const box = ev.target.closest ? ev.target.closest('.grp-svg, .loose-svg') : null;
    const row = ev.target.closest ? ev.target.closest('g[data-pkg]') : null;
    const g = box && !box.classList.contains('loose-svg') ? A.groups.find(x => x.path === box.dataset.path) : null;
    if (mode !== 'focus' && box) treeHotWhere(c => !g ? !c.pkg : (g.packages || []).includes(c.pkg));
    else treeHotWhere(c => !!(mode === 'focus' && row && c.pkg === dataOf(row, 'data-pkg')));
  }
  if (mode !== 'focus') return;
  const line = ev.target.closest('.dep-svg');
  if (line && line.classList.contains('modlink')) {
    // 模块之间的汇总线：亮它自己和它连的两个框（data-from 是发起依赖的，data-to 是被依赖的）
    const ends = ['data-from', 'data-to'].map(k => gBoxes.querySelector(`.focus-group-svg[data-box="${CSS.escape(dataOf(line, k))}"]`));
    setHoverEls([line, ...new Set(ends.filter(Boolean))]);
    return;
  }
  if (line) {
    // 只有亮着的线才响应悬停：暗的线太多，一碰就亮反而分不清。暗的线在样式里已经不接收鼠标
    if (!line.classList.contains('on')) { setHoverEls([]); return; }
    // 组内的线：放在这条车道的任何一段上，整条车道和它连着的包一起亮
    if (laneIds(line).length) { hoverLane(laneIds(line)); return; }
    // 线：它自己和两头的包
    setHoverEls([...pkgEls(dataOf(line, 'data-from')), ...pkgEls(dataOf(line, 'data-to')), line]);
    return;
  }
  const g = ev.target.closest('g[data-pkg]');
  if (g) hoverPkg(dataOf(g, 'data-pkg')); else setHoverEls([]);
};
// 包行的高亮需要一块底色和左侧一条色条，行的里面没有现成的图形可以用：这里给每个包行补两个矩形，垫在行的最底下。
// 平时是透明的，行带上 hover 类时才由样式填上颜色（见 18-style-focus.css）。只补图形，不改哪一行该亮的逻辑
function paintRowBg() {
  gBoxes.querySelectorAll('.focus-group-svg g[data-pkg]').forEach(row => {
    if (row.querySelector('.focus-rowbg-svg')) return;
    const texts = [...row.querySelectorAll('.focus-item-svg')];
    if (!texts.length) return;
    let y0 = Infinity, y1 = -Infinity, x = Infinity;
    texts.forEach(t => { const b = t.getBBox(); y0 = Math.min(y0, b.y); y1 = Math.max(y1, b.y + b.height); x = Math.min(x, b.x); });
    // 舞台藏着时量不到文字的位置（宽高是 0），等下一次重画再补
    if (!(y1 > y0)) return;
    const box = row.closest('.focus-group-svg').querySelector('rect');
    const w = box ? +box.getAttribute('width') : 0;
    const mk = (cls, width) => {
      const r = document.createElementNS(NS, 'rect');
      r.setAttribute('x', x - 5); r.setAttribute('y', y0 - 2); r.setAttribute('width', width); r.setAttribute('height', y1 - y0 + 4);
      r.setAttribute('rx', 3); r.setAttribute('class', cls);
      return r;
    };
    row.insertBefore(mk('focus-rowbar-svg', 4), row.firstChild);
    row.insertBefore(mk('focus-rowbg-svg', Math.max(20, w - x - 1)), row.firstChild);
  });
}
// 图每重画一次都会换一批行，盯着框这一组：有新行画上去就补
new MutationObserver(paintRowBg).observe(gBoxes, { childList: true, subtree: true });
paintRowBg();

gBoxes.addEventListener('mouseover', hoverGraph);
gLinks.addEventListener('mouseover', hoverGraph);
// 从包或线上移到舞台的空白处：线组和框组收不到这次移入，由舞台来清掉
stage.addEventListener('mouseover', hoverGraph);
stage.addEventListener('mouseleave', () => { setHoverEls([]); treeHotWhere(() => false); });
panel.addEventListener('mouseover', ev => {
  const r = ev.target.closest('[data-pkg]');
  // 右栏的包行和图上的包同一个办法；默认状态下它的线也提亮
  if (r) { const p = dataOf(r, 'data-pkg'); hoverPkg(p); quietPkgHover(p); } else { setHoverEls([]); quietHover(null); }
});
panel.addEventListener('mouseleave', () => { setHoverEls([]); quietHover(null); });

// 第一次打开也是「按地址把页面落到对应的状态」，和浏览器的前进后退一样对待：恢复的中途不往历史里写，
// 恢复完了当前这条历史才是起点。不然按地址开着的文件窗口会被当成「刚打开窗口」，多压一条历史
restoring = true;
try {
  openFromURL();
} finally {
  restoring = false;
}
syncHistory();
renderCrumb();
window.addEventListener('resize', () => { if (mode === 'focus') fitFocus(); else fit(); });
// 舞台只变高不变宽（页头换行、面板折行），说明页头占了更多或更少的地方：把图反向挪同样的距离，
// 它在屏幕上的位置就不动，不会「跳」一下。宽也变了的是窗口在拖，那归上面的 resize 管，这里不动
let stageSize = null;
new ResizeObserver(() => {
  const w = stage.clientWidth, h = stage.clientHeight;
  const prev = stageSize;
  stageSize = w && h ? { w, h } : null;
  if (!prev || !stageSize || prev.w !== w || prev.h === h) return;
  view.y += prev.h - h;
  applyView();
}).observe(stage);
