// ---------- 面板宽度可拖拽 ----------
// 包名长了会出边界，让用户自己调宽度比强制折行更灵活
const panelResize = document.getElementById('panelResize');
const asideEl = document.getElementById('panel');
let resizing = null;

panelResize.addEventListener('mousedown', ev => {
  ev.preventDefault();
  resizing = { x: ev.clientX, w: asideEl.getBoundingClientRect().width };
  document.body.style.cursor = 'col-resize';
  document.body.style.userSelect = 'none';
});
window.addEventListener('mousemove', ev => {
  if (!resizing) return;
  // 往左拖变宽
  const w = Math.max(280, Math.min(720, resizing.w + (resizing.x - ev.clientX)));
  document.documentElement.style.setProperty('--panel-w', w + 'px');
});
window.addEventListener('mouseup', () => {
  if (!resizing) return;
  resizing = null;
  document.body.style.cursor = '';
  document.body.style.userSelect = '';
  fit();
});

