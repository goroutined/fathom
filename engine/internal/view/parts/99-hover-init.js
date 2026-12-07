// ---------- 图和右栏互相指认 ----------
// 鼠标放在图上的包、线上，或者右栏的包行上，两边的对应元素一起亮，方便对照。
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
const hoverPkg = p => setHoverEls(pkgEls(p));
const hoverGraph = ev => {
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
    // 线：它自己和两头的包
    setHoverEls([...pkgEls(dataOf(line, 'data-from')), ...pkgEls(dataOf(line, 'data-to')), line]);
    return;
  }
  const g = ev.target.closest('g[data-pkg]');
  if (g) hoverPkg(dataOf(g, 'data-pkg')); else setHoverEls([]);
};
gBoxes.addEventListener('mouseover', hoverGraph);
gLinks.addEventListener('mouseover', hoverGraph);
stage.addEventListener('mouseleave', () => setHoverEls([]));
panel.addEventListener('mouseover', ev => {
  const r = ev.target.closest('[data-pkg]');
  if (r) hoverPkg(dataOf(r, 'data-pkg')); else setHoverEls([]);
});
panel.addEventListener('mouseleave', () => setHoverEls([]));

openFromURL();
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
