// ---------- 架构视图 ----------
const BOX_W = 182, BOX_H = 48, BOX_GAP = 26, BAND_H = 104, PAD = 40, LABEL_W = 96;
// 「仓库文件」那个框比模块框宽（第二行要写下「哪几个目录各几个文件」），它和第一层之间的间距也比模块之间的大
const LOOSE_W = 460, LOOSE_ROW = BOX_H + 44;
// 相邻两层错开多少像素
const STAGGER = 44;

// 模块第二行写「位置 · N 包」。位置太长时从左边截，保留离它最近的几级目录，后面的统计不动。
function whereLine(where, stat) {
  const max = 32;
  if (!where) return stat;
  if (where.length + stat.length + 3 <= max) return where + ' · ' + stat;
  const room = Math.max(4, max - stat.length - 4);
  return '…' + where.slice(where.length - room) + ' · ' + stat;
}

function renderArch() {
  clearCanvas();
  const K = A.bands.length;
  if (!K) return;

  A.bands.forEach(b => {
    b.groups = A.groups.filter(g => g.band === b.index).sort((x, y) => x.path.localeCompare(y.path));
  });
  const maxPerBand = Math.max(...A.bands.map(b => b.groups.length));
  // 「仓库文件」占最上面一行：框的高度加一段间距。没有这类改动时不出这一行，图和原来一模一样
  const loose = looseFiles.length > 0;
  const top = PAD + (loose ? LOOSE_ROW : 0);
  width = Math.max(760, LABEL_W + maxPerBand * BOX_W + (maxPerBand - 1) * BOX_GAP + PAD * 2);
  height = Math.max(400, K * BAND_H + PAD * 2 + (top - PAD));

  A.bands.forEach(b => {
    const n = b.groups.length;
    const total = n * BOX_W + (n - 1) * BOX_GAP;
    // 层与层左右错开一点。每一层都居中的话，只有一两个框的层会叠成一根竖柱，
    // 从上到下的线全挤在这条竖线上，看不出谁指向谁；错开以后线是斜的，彼此分得开。
    // 两头留够地方，别把框挤出画布
    const room = (width - LABEL_W - total) / 2 - 6;
    const stag = (b.index % 2 ? 1 : -1) * Math.max(0, Math.min(STAGGER, room));
    const x0 = LABEL_W + (width - LABEL_W - total) / 2 + stag;
    const y = top + b.index * BAND_H;
    b.groups.forEach((g, i) => { g.x = x0 + i * (BOX_W + BOX_GAP); g.y = y; });
  });

  // 带标签：可点，点了弹输入框改名，写回仓库
  A.bands.forEach(b => {
    const t = document.createElementNS(NS, 'text');
    t.setAttribute('x', 8);
    t.setAttribute('y', top + b.index * BAND_H + BOX_H / 2 + 4);
    t.setAttribute('class', 'band-label-svg band-edit-svg');
    t.textContent = b.label || ('第 ' + b.index + ' 层');
    t.addEventListener('click', () => editBandLabel(b, t));
    gBoxes.appendChild(t);
  });

  // 边
  const byPath = new Map(A.groups.map(g => [g.path, g]));
  // 每条线的出发点和落点不用框的正中，沿着框的边摊开：一个框连出（连入）好几条线时，
  // 按另一头的左右顺序各占一个点，线不在框的同一点上汇成一束。点太多了放不下（间距不到 14 像素）就合并成几个点
  const spread = (list, otherX) => {
    list.sort((p, q) => otherX(p) - otherX(q));
    const n = list.length, lo = BOX_W * 0.18, usable = BOX_W * 0.64;
    const pts = Math.max(1, Math.min(n, Math.floor(usable / 14) + 1));
    list.forEach((e, i) => { e._x = pts === 1 ? BOX_W / 2 : lo + usable * Math.round(i * (pts - 1) / (n - 1)) / (pts - 1); });
  };
  const outs = new Map(), ins = new Map();
  A.edges.forEach(e => {
    if (!byPath.has(e.from) || !byPath.has(e.to)) return;
    if (!outs.has(e.from)) outs.set(e.from, []);
    if (!ins.has(e.to)) ins.set(e.to, []);
    outs.get(e.from).push(e);
    ins.get(e.to).push(e);
  });
  outs.forEach((list, from) => spread(list, e => byPath.get(e.to).x));
  ins.forEach((list, to) => {
    // 落点先按出发点的位置排，再由 spread 赋值；出发点那一轮已经给 e._x 赋过值，这里要另存一个
    list.forEach(e => { e._sx = e._x; });
    spread(list, e => byPath.get(e.from).x);
    list.forEach(e => { e._inX = e._x; e._x = e._sx; });
  });
  const centerX = LABEL_W + (width - LABEL_W) / 2;
  let farCount = 0;
  A.edges.forEach(e => {
    const a = byPath.get(e.from), b = byPath.get(e.to);
    if (!a || !b) return;
    // 跨层的长线往外弯一点，不和中间各层之间的短线叠在一起。弯向离这条线的中间最近的那边；
    // 正好在画布中间的，按出发的层左右交替
    const span = b.band - a.band;
    let bulge = 0;
    if (span >= 2) {
      const midX = (a.x + b.x) / 2 + BOX_W / 2;
      const side = Math.abs(midX - centerX) < 24 ? (a.band % 2 ? 1 : -1) : Math.sign(midX - centerX);
      bulge = side * Math.min(70, (span - 1) * 8);
    }
    // 跨了 3 层以上的线默认画得很淡：一个规则下几乎每个模块都依赖最底下那几个基础模块，
    // 这种长线有几十条，全画出来中间就是一团。淡线只表示「有这层关系」，选中模块时它的长线才亮（见样式 far-svg）
    const far = span >= 3 && !e.mutual && !e.violation;
    const p = document.createElementNS(NS, 'path');
    p.setAttribute('d', curve(a.x + e._x, a.y + BOX_H, b.x + e._inX, b.y, bulge));
    p.setAttribute('class', 'dep-svg' + (far ? ' far-svg' : '') + (e.mutual ? ' mutual' : (e.violation ? ' bad' : '')));
    if (far) farCount++;
    // 粗细要写进行内样式：样式表里 .dep-svg 定了粗细，写在属性上会被样式表盖掉
    p.style.strokeWidth = Math.min(6, 1 + Math.log2(e.count + 1) * 1.1);
    p.setAttribute('marker-end', (e.mutual || e.violation) ? 'url(#ar-bad)' : 'url(#ar)');
    if (e.mutual) p.setAttribute('marker-start', 'url(#ar-bad)');
    p.dataset.from = e.from;
    p.dataset.to = e.to;
    gLinks.appendChild(p);
  });
  document.getElementById('legendFar').hidden = !farCount;

  if (loose) drawLoose(PAD);

  // 组
  // 右栏正在显示哪个模块的详情，那个框的右上角带「查看」标记（骑在框的边上）。标记画在所有框之后，
  // 框因为没被选中变暗时它不跟着暗
  const viewedG = A.groups.find(g => g === panelGroup);
  A.groups.forEach(g => {
    const el = document.createElementNS(NS, 'g');
    el.setAttribute('class', 'grp-svg' + (g.changed ? ' changed' : ''));
    el.setAttribute('transform', `translate(${g.x},${g.y})`);
    el.dataset.path = g.path;

    const box = document.createElementNS(NS, 'rect');
    box.setAttribute('width', BOX_W);
    box.setAttribute('height', BOX_H);
    box.setAttribute('rx', 6);
    el.appendChild(box);

    // 名字拆两行：第一行是别名，没起别名就是路径的最后一段；第二行一律是全路径，
    // 起了别名的人才知道它在仓库的哪里，没起别名的也不用自己把两行拼起来。
    // 自定义分组没有目录：第一行是它的名字，第二行写「自定义」
    const manual = !!g.manual;
    const fullPath = g.path || '';
    const nameText = manual ? g.display : (g.label || g.display || fullPath);
    const slash = nameText.lastIndexOf('/');
    const head = manual ? g.display : (g.label || (slash >= 0 ? nameText.slice(slash + 1) : nameText));
    // 第二行一律写全路径。原来没起别名时只写父目录（里面那些包的共同前缀），和右栏的包列表不是同一个写法
    const where = manual ? '自定义' : fullPath;

    const name = document.createElementNS(NS, 'text');
    name.setAttribute('x', 12);
    name.setAttribute('y', 19);
    name.setAttribute('class', 'grp-name-svg');
    name.textContent = head.length > 24 ? head.slice(0, 23) + '…' : head;
    el.appendChild(name);

    let stat = len(g.packages) + ' 包';
    if (g.changed) stat += ' · ' + g.changed + ' 变更';
    const gone = manual ? len((splitOf(g.path) || {}).missing) : 0;
    if (gone) stat += ' · ' + gone + ' 个包已不在';
    const sub = document.createElementNS(NS, 'text');
    sub.setAttribute('x', 12);
    sub.setAttribute('y', 36);
    sub.setAttribute('class', 'grp-sub-svg');
    sub.textContent = whereLine(where, stat);
    el.appendChild(sub);

    // 悬浮显示：起了别名的，别名和完整路径都给
    const tip = document.createElementNS(NS, 'title');
    tip.textContent = manual ? g.display + '\n自定义分组：包是手工指定的，不从属于哪个目录（标注里的键是 ' + fullPath + '）'
      : (g.label ? g.label + '\n' + fullPath : nameText);
    el.appendChild(tip);

    // 展开箭头
    if (g.path === selectedGroup) {
      const bar = document.createElementNS(NS, 'rect');
      bar.setAttribute('x', 0);
      bar.setAttribute('y', 0);
      bar.setAttribute('width', 4);
      bar.setAttribute('height', BOX_H);
      bar.setAttribute('class', 'sel-bar-svg');
      el.appendChild(bar);
    }

    const arrow = document.createElementNS(NS, 'text');
    arrow.setAttribute('x', BOX_W - 12);
    arrow.setAttribute('y', 22);
    arrow.setAttribute('text-anchor', 'end');
    arrow.setAttribute('class', 'grp-arrow-svg');
    arrow.textContent = '▸';
    el.appendChild(arrow);
    gBoxes.appendChild(el);
  });
  if (viewedG) gBoxes.appendChild(viewMark(viewedG.x + BOX_W - 24, viewedG.y - 7));

  drawOrigins(byPath);
  // 图钉画在所有框之后、单独一层：别的模块暗下去时它不暗，一眼能找到人钉过的那几个
  A.groups.forEach(g => {
    if (!g.manual) return;
    const pin = pinMark(g.x + 6, g.y - 9, 1.15);
    gBoxes.appendChild(pin);
    if (justPinned === g.path) pressPin(pin);
  });
  justPinned = null;

  applyFocusArch();
}

// 架构图最上面一行：改动了、但不属于任何模块的文件。虚线框，第一行写「仓库文件 · N 个变更」，
// 第二行按顶层目录各有多少个（docs 5 · 根目录 1），一眼能看出是文档动了还是配置动了。
// 点它和点模块一样：选中，右栏换成它的详情。它没有上下游，选中时其余的模块和线全部变暗
function drawLoose(y) {
  const n = new Map();
  looseFiles.forEach(c => { const t = topDir(c.path); n.set(t, (n.get(t) || 0) + 1); });
  const tops = [...n.keys()].sort((a, b) => n.get(b) - n.get(a) || a.localeCompare(b));
  const brief = tops.slice(0, 4).map(t => `${t.length > 16 ? t.slice(0, 15) + '…' : t} ${n.get(t)}`).join(' · ') + (tops.length > 4 ? ' · …' : '');

  const el = document.createElementNS(NS, 'g');
  el.setAttribute('class', 'loose-svg' + (selectedGroup === LOOSE.path ? ' sel' : ''));
  // 和每一层的模块一样，在层区里居中（左边留给层名）
  el.setAttribute('transform', `translate(${LABEL_W + (width - LABEL_W - LOOSE_W) / 2},${y})`);
  const box = document.createElementNS(NS, 'rect');
  box.setAttribute('width', LOOSE_W);
  box.setAttribute('height', BOX_H);
  box.setAttribute('rx', 6);
  el.appendChild(box);

  if (selectedGroup === LOOSE.path) {
    const bar = document.createElementNS(NS, 'rect');
    bar.setAttribute('width', 4);
    bar.setAttribute('height', BOX_H);
    bar.setAttribute('class', 'sel-bar-svg');
    el.appendChild(bar);
  }
  svgText(el, 12, 19, 'grp-name-svg', `仓库文件 · ${looseFiles.length} 个变更`);
  svgText(el, 12, 36, 'grp-sub-svg', `不在任何模块里 · ${brief}`);
  svgText(el, LOOSE_W - 12, 22, 'grp-arrow-svg', '▸', 'end');

  const tip = document.createElementNS(NS, 'title');
  tip.textContent = '这些文件不在任何模块的目录下：README、文档、配置等，不参与代码依赖、不占层。点一下在右栏列出它们，点文件看 diff';
  el.appendChild(tip);
  gBoxes.appendChild(el);

  // 右栏正在显示它的详情：框的右上角带「查看」标记，和模块框一样
  if (panelGroup === LOOSE) el.appendChild(viewMark(LOOSE_W - 24, -7));
}

// 来源线：自定义分组 → 它的包原来所在的模块。平时不画，选中那个自定义分组时才出现（见 applyFocusArch）。
// 它不是依赖，没有箭头；不走依赖线的锚点（框底正中），往右错开一点，和同时亮着的依赖线并行，不叠在一起
function drawOrigins(byPath) {
  (A.splits || []).forEach(sp => {
    const from = byPath.get(sp.path);
    if (!from) return;
    // 和它同一层的来源可能有好几个，几根横线上下错开，不叠成一根
    const row = (sp.origins || []).filter(o => { const t = byPath.get(o); return t && t.y === from.y; }).sort();
    (sp.origins || []).forEach(o => {
      const to = byPath.get(o);
      if (!to) return;
      const fx = from.x + BOX_W / 2 + 22, tx = to.x + BOX_W / 2 + 22;
      let d;
      if (to.y >= from.y + BOX_H) d = curve(fx, from.y + BOX_H, tx, to.y);          // 来源在下面
      else if (to.y + BOX_H <= from.y) d = curve(fx, from.y, tx, to.y + BOX_H);     // 来源在上面
      else {                                                                        // 同一层：横着连
        const dy = (row.indexOf(o) - (row.length - 1) / 2) * 12;
        const fy = from.y + BOX_H / 2 + dy, ty = to.y + BOX_H / 2 + dy;
        d = to.x >= from.x
          ? `M ${from.x + BOX_W} ${fy} C ${from.x + BOX_W + 40} ${fy}, ${to.x - 40} ${ty}, ${to.x} ${ty}`
          : `M ${from.x} ${fy} C ${from.x - 40} ${fy}, ${to.x + BOX_W + 40} ${ty}, ${to.x + BOX_W} ${ty}`;
      }
      const p = document.createElementNS(NS, 'path');
      p.setAttribute('d', d);
      p.setAttribute('class', 'origin-svg');
      p.setAttribute('data-from', sp.path);
      p.setAttribute('data-to', o);
      gLinks.appendChild(p);
    });
  });
}

function applyFocusArch() {
  const keep = new Set();
  if (selectedGroup) {
    keep.add(selectedGroup);
    A.edges.forEach(e => {
      if (e.from === selectedGroup) keep.add(e.to);
      if (e.to === selectedGroup) keep.add(e.from);
    });
  }
  gBoxes.querySelectorAll('.grp-svg').forEach(el => {
    el.classList.toggle('dim', selectedGroup && !keep.has(el.dataset.path));
    el.classList.toggle('sel', el.dataset.path === selectedGroup);
  });
  gLinks.querySelectorAll('.dep-svg').forEach(el => {
    const bad = el.classList.contains('bad') || el.classList.contains('mutual');
    // 选中一个模块：和它直接相连的边变蓝，箭头也换成蓝的；其余的变淡
    const hot = !!selectedGroup && (el.dataset.from === selectedGroup || el.dataset.to === selectedGroup);
    el.classList.toggle('hot', hot);
    el.classList.toggle('dim', !!selectedGroup && !hot);
    el.setAttribute('marker-end', bad ? 'url(#ar-bad)' : hot ? 'url(#ar-on)' : 'url(#ar)');
  });

  // 来源线只在选中那个自定义分组时出现；选中的是别的模块时，图上的绿点线全部收起来
  gLinks.querySelectorAll('.origin-svg').forEach(el => el.classList.toggle('on', !!selectedGroup && dataOf(el, 'data-from') === selectedGroup));
}

// render 只重画内容，不动视图。
// 之前每次 render 都 fit()，点一下模块就跳回中心，用户拖过缩过全白费。
// 需要重新适配的地方（初次加载、窗口变化、切换视图）自己调 fit。
function render() {
  if (mode === 'arch') renderArch();
  else renderFocus();
  // 「线越粗」只在没有汇总线的架构页上说不通，只在模块视图里显示
  document.getElementById('legendThick').hidden = mode !== 'focus';
  // 有自定义分组时才解释图钉和来源线
  document.getElementById('legendPin').hidden = !(A.groups || []).some(g => g.manual);
  // 操作说明跟页面走：两个页面能点的东西不一样（架构图双击进模块视图；模块视图双击上下游的框进它的视图，箭头跳走）
  document.getElementById('hint').textContent = (mode === 'focus'
    ? '操作：单击选中 · 双击上下游的框进它的视图 · ↗ 跳到对应模块'
    : '操作：单击选中模块 · 双击进它的视图 · 点空白取消选中') + ' · 滚轮缩放 · 拖拽平移 · 右侧点文件或符号看代码 · 详情里点 ＋ 把包加进分组';
  // 先同步历史再画面包屑：来路是同步历史时才算出来的
  if (!restoring) syncHistory();
  renderCrumb();
  renderSummary();
  syncGroupTools();
}

