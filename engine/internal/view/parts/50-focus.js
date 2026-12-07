// ---------- 模块视图 ----------
// 一个模块一屏：中间是这个模块的全部包，两侧是上游、下游的模块框（框里列的是包），线是包级别的依赖。
// 架构图上的箭头是模块之间汇总出来的，看不到是哪几个包在依赖；这一屏就是回答这个的。
//
// 三列始终全量，不因为选中而隐藏，变的只有明暗和线，这样图上的任何东西都能随时点。
// 页面里始终有一个选中的东西：选中的是一个包，就看它自己的上下游；选中的是一个模块框，
// 就看那个模块和当前模块之间的全部依赖。
const NAME_MAX = 420;                                         // 名字单行的宽度上限，超过就折行
const SIDE_UP = '上游 · 被依赖', SIDE_DOWN = '下游 · 依赖';        // 和架构图从上到下的方向一致
const OUTSIDE = '(外部)';
const boxId = (side, key) => side + ':' + key;                 // 同一个模块既在上游又在下游时，靠方向区分
const parseBoxId = id => { const i = id.indexOf(':'); return { side: id.slice(0, i), key: id.slice(i + 1) }; };
const labelOf = (g, key) => g ? (g.label || g.display || g.path) : (key || OUTSIDE);

// 把一个名字拆成几行：放得下就是一行；放不下就在放得下的范围里找最后一个 / 或 .，在它后面断开；
// 分隔符太靠左就不用它，免得第一行只剩几个字符；实在没有分隔符才按字符硬断。
function wrapLabel(text, pkg, maxW, mo) {
  const o = mo || { bold: pkgChanged(pkg) };
  if (measureText(text, o) <= maxW) return [text];
  const lines = [];
  let rest = text;
  while (measureText(rest, o) > maxW && rest.length > 1) {
    let cut = rest.length - 1;
    while (cut > 1 && measureText(rest.slice(0, cut), o) > maxW) cut--;
    const sep = Math.max(rest.lastIndexOf('/', cut - 1), rest.lastIndexOf('.', cut - 1));
    if (sep >= cut * 0.6) cut = sep + 1;
    lines.push(rest.slice(0, cut));
    rest = rest.slice(cut);
  }
  lines.push(rest);
  return lines;
}

// 名字占的宽度：右边要写「新增」的再多留 40
const nameWidth = (pkg, bold) => measureText(rel(pkg), { bold }) + (pkgNew(pkg) ? 40 : 0);

// 造一个 SVG 矩形
const svgRect = (x, y, w, h, cls) => {
  const r = document.createElementNS(NS, 'rect');
  r.setAttribute('x', x);
  r.setAttribute('y', y);
  r.setAttribute('width', w);
  r.setAttribute('height', h);
  r.setAttribute('rx', cls === 'focus-pill-svg' || /focus-pill-svg/.test(cls) ? 4 : 5);
  if (cls) r.setAttribute('class', cls);
  return r;
};
// 造一段 SVG 文字，挂到 parent 上
const svgText = (parent, x, y, cls, str, anchor) => {
  const t = document.createElementNS(NS, 'text');
  t.setAttribute('x', x);
  t.setAttribute('y', y);
  t.setAttribute('class', cls);
  if (anchor) t.setAttribute('text-anchor', anchor);
  t.textContent = str;
  parent.appendChild(t);
  return t;
};

function renderFocus() {
  clearCanvas();
  const mod = currentGroup;
  // 没有模块可展示就回架构图
  if (!mod) { mode = 'arch'; renderArch(); return; }

  // 中间这一列按层号排：层号大的靠近入口，排在上面。默认规则下一个模块的包多半在同一层；
  // 从入口往下数时它们散在好几层（模块只有一个框，放在它被用到的最深处），组里的上下关系就在这里看
  const mids = (mod.packages || []).slice().sort((a, b) =>
    ((PKG_LAYER[b] || 0) - (PKG_LAYER[a] || 0)) || (pkgChanged(b) - pkgChanged(a)) || a.localeCompare(b));
  const inMod = new Set(mids);
  // 组内的上下游：中间这一列里，一个包依赖同列的另一个包
  const intra = [];
  const seenIntra = new Set();
  mids.forEach(a => (pkgDeps.get(a) || []).forEach(b => {
    if (inMod.has(b) && !seenIntra.has(a + '|' + b)) {
      seenIntra.add(a + '|' + b);
      intra.push({ from: a, to: b });
    }
  }));

  // 这个模块和外界之间的包级依赖：mid 是中间的包，pkg 是外面那个包。同一个包对只记一次。
  const upPairs = [], downPairs = [], seen = new Set();
  const addPair = (list, mid, pkg) => {
    if (inMod.has(pkg)) return;
    const k = list === upPairs ? 'u|' : 'd|';
    if (seen.has(k + mid + '|' + pkg)) return;
    seen.add(k + mid + '|' + pkg);
    list.push({ mid, pkg });
  };
  mids.forEach(m => {
    (pkgRev.get(m) || []).forEach(s => addPair(upPairs, m, s));
    (pkgDeps.get(m) || []).forEach(d => addPair(downPairs, m, d));
  });
  // 每条依赖记上它属于哪个框
  const tag = (pairs, side) => pairs.forEach(l => {
    const sg = moduleOfPkg.get(l.pkg);
    l.key = sg ? sg.path : OUTSIDE;
    l.id = boxId(side, l.key);
    l.side = side;
  });
  tag(upPairs, 'up');
  tag(downPairs, 'down');

  // 两侧按模块分框。框里列的是那个模块里和我有依赖关系的包。
  const sideBoxes = side => {
    const m = new Map();
    (side === 'up' ? upPairs : downPairs).forEach(l => {
      if (!m.has(l.key)) m.set(l.key, { id: l.id, side, key: l.key, g: A.groups.find(x => x.path === l.key), mids: new Map() });
      const b = m.get(l.key);
      if (!b.mids.has(l.pkg)) b.mids.set(l.pkg, new Set());
      b.mids.get(l.pkg).add(l.mid);
    });
    return [...m.values()].map(b => {
      // 有改动的包排前面：review 时先看它们
      b.list = [...b.mids.keys()].sort((x, y) => (pkgChanged(y) - pkgChanged(x)) || x.localeCompare(y));
      b.midSet = new Set([...b.mids.values()].flatMap(s => [...s]));
      b.midCount = b.midSet.size;
      return b;
    }).sort((a, b) => b.list.length - a.list.length || a.key.localeCompare(b.key));
  };
  const left = sideBoxes('up'), right = sideBoxes('down');
  const boxes = [...left, ...right];
  // 模块里其余的包和当前模块没有依赖，默认不列；想看那个模块的全貌时，用框底的开关把它们展开
  boxes.forEach(b => {
    b.far = b.g ? (b.g.packages || []).filter(x => !b.mids.has(x)).sort((x, y) => (pkgChanged(y) - pkgChanged(x)) || x.localeCompare(y)) : [];
    b.open = expandedBoxes.has(b.id);
  });

  // 宽度跟着名字走：名字写全，超过上限的折行。两侧每行的右边还有下钻的箭头，多留 16
  // 右侧多留的 18 是「查看」标记的位置（标题里数字的左边、每一行箭头的左边）
  const headW = g => measureText(labelOf(g, g ? g.path : ''), { bold: true, size: 13.5 }) + 62;
  const widest = Math.max(0,
    ...boxes.flatMap(b => b.list.map(p => nameWidth(p, pkgChanged(p)) + 34)),
    ...boxes.map(b => headW(b.g)));
  const boxW = Math.max(210, Math.min(NAME_MAX + 46, Math.ceil(widest) + 28));
  const midW = Math.max(180, Math.min(NAME_MAX + 46, Math.ceil(Math.max(0, ...mids.map(m => nameWidth(m, true) + 18), headW(mod))) + 28));
  const rowsOf = (list, width, bold, go) => list.map(pkg => {
    const lines = wrapLabel(rel(pkg), pkg, width - 20 - (pkgNew(pkg) ? 40 : 0) - (go ? 16 : 0) - 18, bold ? { bold: true } : undefined);
    return { pkg, lines, h: 15 * lines.length + 3 };
  });
  boxes.forEach(b => { b.rows = rowsOf(b.list, boxW, false, true); b.farRows = rowsOf(b.far, boxW, false, true); });
  const midRows = rowsOf(mids, midW, true, false);
  // 层级：层号相同的包是同一级，从上往下编 0、1、2…。只有一级时不画分隔线
  const levelOf = {};
  let levelCount = 0;
  midRows.forEach(r => {
    const l = PKG_LAYER[r.pkg];
    if (!(l in levelOf)) levelOf[l] = levelCount++;
    r.level = levelOf[l];
  });

  // 竖向排。位置只和模块有关，和选中无关，点选时画面不跳。
  const TOP = PAD + 64;      // 上面留给状态行和三列的标题（面包屑在页头，不占图的地方）
  const placeBoxes = list => {
    let y = TOP;
    list.forEach(b => {
      b.y = y;
      let ry = y + 26;
      b.rows.forEach(r => { r.y = ry; ry += r.h; });
      b.gapY = 0;
      if (b.open && b.farRows.length) {
        b.gapY = ry;
        ry += 20;
        b.farRows.forEach(r => { r.y = ry; ry += r.h; });
      }
      b.toggleY = b.farRows.length ? ry : 0;
      b.h = (ry - y) + (b.farRows.length ? 20 : 0) + 8;
      y += b.h + 10;
    });
    return y;
  };
  const leftBottom = placeBoxes(left), rightBottom = placeBoxes(right);
  // 中间这一列也是一个模块框，和两侧一个样子：标题是当前模块，下面是它的全部包
  const mid = { id: 'mid', side: 'mid', key: mod.path, g: mod, list: mids, rows: midRows, farRows: [], open: false };
  focusMid = mid;
  mid.y = TOP;
  let ry = TOP + 26;
  let prevLevel = -1;
  midRows.forEach(r => {
    // 换了一级：先留一道缝，缝里画分隔线
    if (prevLevel >= 0 && r.level !== prevLevel) ry += 12;
    r.sepY = prevLevel >= 0 && r.level !== prevLevel ? ry - 6 : 0;
    prevLevel = r.level;
    r.y = ry;
    ry += r.h;
  });
  mid.h = ry - TOP + 8;
  const midBottom = ry + 8;
  // 三列上下居中，不从顶上对齐：两侧的框一多就全挤在上面，线也跟着挤成一团
  const tallest = Math.max(leftBottom, rightBottom, midBottom);
  const centerCol = (list, bottom) => {
    const off = (tallest - bottom) / 2;
    list.forEach(b => {
      b.y += off;
      b.rows.concat(b.farRows).forEach(r => { r.y += off; });
      if (b.gapY) b.gapY += off;
      if (b.toggleY) b.toggleY += off;
    });
  };
  centerCol(left, leftBottom);
  centerCol(right, rightBottom);
  const midOff = (tallest - midBottom) / 2;
  mid.y += midOff;
  midRows.forEach(r => { r.y += midOff; if (r.sepY) r.sepY += midOff; });
  height = Math.max(320, tallest + PAD + 8);
  // 两侧留出画线的距离；总宽不到 760 时把间距撑开
  const GAP = Math.max(90, (760 - 2 * PAD - 2 * boxW - midW) / 2);
  const leftX = PAD, midX = PAD + boxW + GAP, rightX = midX + midW + GAP;
  width = rightX + boxW + PAD;
  focusLayout = midRows;

  // 选中决定了什么亮、什么暗、哪些线亮。选中的是中间这个模块时，它对外的依赖全画出来。
  const midSel = focusGroup === 'mid';
  const selBox = focusGroup && !midSel ? boxes.find(b => b.id === focusGroup) : null;
  const near = new Set();       // 选中的是一个包时，和它直接相连的包
  if (!selBox && !midSel && selectedPkg) {
    (pkgRev.get(selectedPkg) || []).forEach(x => near.add(x));
    (pkgDeps.get(selectedPkg) || []).forEach(x => near.add(x));
  }
  const midOn = r => midSel ? true : selBox ? selBox.midSet.has(r.pkg) : (r.pkg === selectedPkg || near.has(r.pkg));
  const rowOn = r => (midSel || selBox) ? true : (r.pkg === selectedPkg || near.has(r.pkg));
  const boxOn = b => midSel ? true : selBox ? b.id === selBox.id : b.rows.some(rowOn);
  const allPairs = [...upPairs, ...downPairs];
  const lineOn = l => midSel ? true : selBox ? l.id === selBox.id : (l.mid === selectedPkg || l.pkg === selectedPkg);
  // 选中的是整个模块时，包级别的线动辄上百条，全画出来会糊成一条实心的带子。
  // 这时改画模块之间的汇总线：一个模块框一条，粗细按包级依赖的条数来，和架构图的箭头一个思路。
  // 点了一个模块框或一个包以后，才换成包级别的线。
  gLinks.classList.toggle('modlink-on', midSel);

  // 顶部：一句状态，说清图上选中的是什么（右栏显示的是另一个状态，不在这里说）；三列各自的标题
  let status = '';
  if (midSel) {
    status = `选中：本模块 ${mids.length} 个包 · 上游 ${upPairs.length} 条，下游 ${downPairs.length} 条`;
  } else if (selBox) {
    const n = (selBox.side === 'up' ? upPairs : downPairs).filter(l => l.id === selBox.id).length;
    status = selBox.side === 'up'
      ? `选中：「${labelOf(selBox.g, selBox.key)}」有 ${selBox.list.length} 个包依赖本模块的 ${selBox.midCount} 个包，共 ${n} 条`
      : `选中：本模块有 ${selBox.midCount} 个包依赖「${labelOf(selBox.g, selBox.key)}」的 ${selBox.list.length} 个包，共 ${n} 条`;
  } else if (selectedPkg) {
    const up = upPairs.filter(l => l.mid === selectedPkg || l.pkg === selectedPkg).length;
    const down = downPairs.filter(l => l.mid === selectedPkg || l.pkg === selectedPkg).length;
    status = (up + down === 0 && !inMod.has(selectedPkg))
      ? `选中：${rel(selectedPkg)} · 和当前模块没有依赖`
      : `选中：${rel(selectedPkg)} · 被依赖 ${up} 条，依赖 ${down} 条`;
  }
  if (status) svgText(gBoxes, width / 2, PAD + 20, 'focus-status-svg', status, 'middle');
  svgText(gBoxes, leftX, PAD + 42, 'focus-side-svg', SIDE_UP + (left.length ? '' : '（无）'));
  svgText(gBoxes, midX, PAD + 42, 'focus-side-svg', `当前模块 · ${mids.length} 个包` + (levelCount > 1 ? ` · 分 ${levelCount} 级，上靠近入口` : '') + (intra.length ? ` · 组内依赖 ${intra.length} 条` : ''));
  svgText(gBoxes, rightX, PAD + 42, 'focus-side-svg', SIDE_DOWN + (right.length ? '' : '（无）'));

  // 线：暗的先画，亮的盖在上面
  // 方向全页一个规则：线从「发起依赖的一方」画到「被依赖的一方」，被依赖的那端带箭头。
  // 上游的线从上游框画到当前模块，下游的线从当前模块画到下游框，和架构图从上到下的方向一致。
  // 两头都有接点（小圆点加一小截伸进框里的线），一眼看得出这条线连的是哪两个包；被依赖的那头在线和接点之间再落一个箭头。
  // 所以线不画到框边上，停在接点前面 JOIN_GAP 处，箭头落下来，再是圆点和那一小截
  const JOIN_GAP = 10;
  const midPos = new Map(midRows.map(r => [r.pkg, r]));
  const rowPos = new Map();
  boxes.forEach(b => b.rows.forEach(r => rowPos.set(b.id + '|' + r.pkg, { x: b.side === 'up' ? leftX + boxW : rightX, y: r.y + r.h / 2 })));
  // 模块视图是左右走向的，线两头都要水平进出框：离开出发的行时是水平的，落到目标的行上时也是水平的，
  // 箭头才是指着框进去的。架构图那条 curve 两头是竖直的，用在这里箭头会顺着框的边竖着指
  const hcurve = (x1, y1, x2, y2) => {
    const mx = (x1 + x2) / 2;
    return `M ${x1} ${y1} C ${mx} ${y1}, ${mx} ${y2}, ${x2} ${y2}`;
  };
  const drawLine = l => {
    if (midSel) return;
    const m = midPos.get(l.mid), to = rowPos.get(l.id + '|' + l.pkg);
    if (!m || !to) return;
    const from = { x: l.side === 'up' ? midX : midX + midW, y: m.y + m.h / 2 };
    const p = document.createElementNS(NS, 'path');
    p.setAttribute('d', l.side === 'up' ? hcurve(to.x, to.y, from.x - JOIN_GAP, from.y) : hcurve(from.x, from.y, to.x - JOIN_GAP, to.y));
    p.setAttribute('class', 'dep-svg ' + (lineOn(l) ? 'on' : 'off'));
    if (lineOn(l)) p.setAttribute('marker-end', 'url(#ar-on)');
    // data-from 是发起依赖的包，data-to 是被依赖的包
    p.dataset.from = l.side === 'up' ? l.pkg : l.mid;
    p.dataset.to = l.side === 'up' ? l.mid : l.pkg;
    gLinks.appendChild(p);
  };
  allPairs.filter(l => !lineOn(l)).forEach(drawLine);
  allPairs.filter(lineOn).forEach(drawLine);
  // 模块之间的汇总线：一个模块框一条。左边（上游）发起依赖，落到当前模块框上；右边由当前模块发起，落到下游框上。
  // 落在当前模块框上的那头按对方框的上下位置摊开，不然十几条线全挤在标题的一个点上，糊成一团。
  // 粗细跟着框标题右边那个数字走：对方模块里涉及的包越多越粗。悬停提示里再给条数。
  // 汇总线的接点画在框上面（框画完再画），不然伸进框里的那一小截被框的底色盖住
  const modJoins = [];
  const joinSeen = new Set();
  // 「查看」标记最后画在所有框的上面：它标的是右栏正在显示的那个，框或行因为没被选中变暗时它也不该跟着暗
  const viewMarks = [];
  if (midSel) {
    const modLink = (b, x1, y1, x2, y2, from, to) => {
      const pairs = allPairs.filter(l => l.id === b.id).length;
      if (!pairs) return;
      const path = document.createElementNS(NS, 'path');
      path.setAttribute('d', hcurve(x1, y1, x2 - JOIN_GAP, y2));
      path.setAttribute('class', 'dep-svg modlink');
      path.style.strokeWidth = Math.min(5.2, 2 + Math.log2(b.list.length + 1) * 0.6).toFixed(1);
      path.setAttribute('marker-end', 'url(#ar-on)');
      path.dataset.from = from;
      path.dataset.to = to;
      const tip = document.createElementNS(NS, 'title');
      tip.textContent = `${b.list.length} 个包，${pairs} 条依赖`;
      path.appendChild(tip);
      gLinks.appendChild(path);
      // 两头的接点：发起的那头在 x1，落点在 x2。dir 是那一小截伸进框里的方向。
      // 同一个点上只画一个（不摊开时所有线共用一个点）
      const addJoin = (x, y, dir) => {
        const k = x + '|' + y + '|' + dir;
        if (joinSeen.has(k)) return;
        joinSeen.add(k);
        modJoins.push([x, y, dir]);
      };
      addJoin(x1, y1, -1);
      addJoin(x2, y2, 1);
    };
    // 当前模块框这一头的落点：从标题下面到底部上面，按对方框的上下顺序均分。
    // 框太矮、摊不开（间距不到 14 像素）时不摊：全部从标题中线上的同一个点进出，只画一个接点。
    // 不然一排圆点和伸进框里的短线叠在一起，成了一道梳子
    const spreadY = list => {
      const n = list.length, usable = mid.h - 23;
      if (n > 1 && usable / (n - 1) >= 14) return list.map((_, i) => mid.y + 13 + usable * i / (n - 1));
      return list.map(() => mid.y + 13);
    };
    const ys = spreadY(left), yd = spreadY(right);
    left.forEach((b, i) => modLink(b, leftX + boxW, b.y + 13, midX, ys[i], b.id, 'mid'));
    right.forEach((b, i) => modLink(b, midX + midW, yd[i], rightX, b.y + 13, 'mid', b.id));
  }
  // 亮着的线连到了哪些包：在这些行的连线边上画一个接点（一个小圆点加一小截线），
  // 线多的时候一眼能看出线连的是哪几个包。两头都画：上游的框在行尾，下游的框在行首；当前模块的框两边都会有。
  // 被依赖的那一端，线停在接点前面，箭头落在接点外边。
  // 选中的是整个模块时不画包级别的线，行上也就不画接点
  const joined = new Set(midSel ? [] : allPairs.filter(lineOn).map(l => l.id + '|' + l.pkg));
  const joinedUp = new Set(midSel ? [] : upPairs.filter(lineOn).map(l => l.mid));
  const joinedDown = new Set(midSel ? [] : downPairs.filter(lineOn).map(l => l.mid));

  // 组内的上下游画在中间那个框的右侧内沿：从发起依赖的那一行出发，向右出来一点，竖着走，再回到被依赖的那一行，
  // 箭头指着那一行进去。两侧外沿留给对外的线（左边接上游，右边接下游），互不打架。
  // 选中的是整个模块时画级别之间的汇总线（一条线的粗细是条数）；点了包或点了两侧的框，换成包级别的线
  const drawIntra = (g2, w) => {
    const rowOf = new Map(midRows.map(r => [r.pkg, r]));
    const arc = (a, b, k, cls, width, tip) => {
      const ra = rowOf.get(a), rb = rowOf.get(b);
      if (!ra || !rb) return;
      const x0 = w - 24, x1 = midSel ? w - 12 : w - 20 + 4 * (k % 3);
      const ya = ra.y - mid.y + ra.h / 2, yb = rb.y - mid.y + rb.h / 2;
      if (Math.abs(ya - yb) < 4) return;
      const path = document.createElementNS(NS, 'path');
      path.setAttribute('d', `M ${x0} ${ya} H ${x1} V ${yb} H ${x0 + 2}`);
      path.setAttribute('class', cls);
      if (width) path.style.strokeWidth = width;
      path.setAttribute('marker-end', 'url(#ar-on)');
      path.dataset.from = a;
      path.dataset.to = b;
      if (tip) {
        const t = document.createElementNS(NS, 'title');
        t.textContent = tip;
        path.appendChild(t);
      }
      g2.appendChild(path);
      const dot = document.createElementNS(NS, 'circle');
      dot.setAttribute('cx', x0);
      dot.setAttribute('cy', ya);
      dot.setAttribute('r', 2.5);
      dot.setAttribute('class', 'focus-join-svg');
      g2.appendChild(dot);
    };
    if (midSel) {
      // 级别之间的汇总线：从上面那一级的最后一行出发，落到下面那一级的第一行
      const firstOf = {}, lastOf = {};
      midRows.forEach(r => { if (!(r.level in firstOf)) firstOf[r.level] = r.pkg; lastOf[r.level] = r.pkg; });
      const count = {};
      intra.forEach(e => { const a = rowOf.get(e.from), b = rowOf.get(e.to); if (!a || !b) return; const k = a.level + '>' + b.level; count[k] = (count[k] || 0) + 1; });
      Object.keys(count).forEach(k => {
        const [i, j] = k.split('>').map(Number);
        const n = count[k];
        arc(lastOf[i], firstOf[j], 0, 'dep-svg intra-sum', Math.min(5.2, 1.6 + Math.log2(n + 1) * 0.9).toFixed(1), `组内依赖 ${n} 条：第 ${i + 1} 级 → 第 ${j + 1} 级`);
      });
      return;
    }
    const on = e => e.from === selectedPkg || e.to === selectedPkg ||
      (selBox && (selBox.midSet.has(e.from) || selBox.midSet.has(e.to)));
    intra.filter(e => !on(e)).forEach((e, i) => arc(e.from, e.to, i, 'dep-svg off'));
    intra.filter(on).forEach((e, i) => arc(e.from, e.to, i, 'dep-svg on'));
  };

  // 画一个模块框。三列用的是同一种框：标题是模块，下面是包。isMid 表示这是中间那个当前模块
  const drawBox = (b, x, isMid) => {
    const w = isMid ? midW : boxW;
    const g2 = document.createElementNS(NS, 'g');
    const pickedBox = midSel ? isMid : (selBox && b.id === selBox.id);
    g2.setAttribute('class', 'focus-group-svg' + (isMid ? ' mid' : '') + (pickedBox ? ' sel' : '') +
      (!isMid && !boxOn(b) ? ' off' : ''));
    g2.setAttribute('transform', `translate(${x},${b.y})`);
    g2.dataset.box = b.id;
    g2.appendChild(svgRect(0, 0, w, b.h, ''));
    g2.appendChild(svgRect(0, 0, w, 26, 'focus-ghead-svg'));
    // 整个框是一块点击区，垫在文字下面：点标题或空白处就是选中这个模块
    const hit = svgRect(0, 0, w, b.h, 'focus-boxhit-svg');
    hit.addEventListener('click', ev => { ev.stopPropagation(); selectFocusGroup(b.id); });
    // 双击一个上下游的模块：进到那个模块自己的视图
    hit.addEventListener('dblclick', ev => { ev.stopPropagation(); if (!isMid && b.g) goModule(b.g); });
    g2.appendChild(hit);
    // 模块名字太长时截断加省略号，全名放悬停提示里
    const full = labelOf(b.g, b.key);
    let label = full;
    // 自定义分组的框标题带图钉，名字往右让一截
    const pinned = !!(b.g && b.g.manual);
    const lx = pinned ? 25 : 10;
    if (measureText(label, { bold: true, size: 13.5 }) > w - 68 - (pinned ? 15 : 0)) {
      while (label.length > 1 && measureText(label + '…', { bold: true, size: 13.5 }) > w - 68 - (pinned ? 15 : 0)) label = label.slice(0, -1);
      label += '…';
      const tip = document.createElementNS(NS, 'title');
      tip.textContent = full;
      g2.appendChild(tip);
    }
    if (pinned) g2.appendChild(pinMark(6, 4, 1));
    svgText(g2, lx, 18, 'focus-gname-svg', label).setAttribute('pointer-events', 'none');
    svgText(g2, w - 10, 18, 'focus-gcount-svg', String(b.list.length)).setAttribute('pointer-events', 'none');
    // 右栏正在显示这个模块框的详情：标题里数字的左边带「查看」标记
    if (viewed.box === b.id) viewMarks.push([x + w - 10 - measureText(String(b.list.length), {}) - 19, b.y + 7]);
    // 接点：小圆点在框的边上，一小截线伸进框里，和连过来的线接上
    const drawJoin = (parent, edge, cy, dir) => {
      const stub = document.createElementNS(NS, 'line');
      stub.setAttribute('x1', edge);
      stub.setAttribute('y1', cy);
      stub.setAttribute('x2', edge + dir * 9);
      stub.setAttribute('y2', cy);
      stub.setAttribute('class', 'focus-join-svg');
      parent.appendChild(stub);
      const dot = document.createElementNS(NS, 'circle');
      dot.setAttribute('cx', edge - dir * 3);
      dot.setAttribute('cy', cy);
      dot.setAttribute('r', 3.5);
      dot.setAttribute('class', 'focus-join-svg');
      parent.appendChild(dot);
    };
    // 画一行。far 表示这个包和当前模块没有依赖：整行更淡，也没有线
    const drawRow = (r, far) => {
      const top = r.y - b.y, changed = pkgChanged(r.pkg), isNew = pkgNew(r.pkg);
      const row = document.createElementNS(NS, 'g');
      row.dataset.pkg = r.pkg;
      // off 只用在中间这一列：选中的是别的模块时，和它没关系的包单独变暗
      row.setAttribute('class', [far && 'far', r.pkg === selectedPkg && 'sel', isMid && !midOn(r) && 'off'].filter(Boolean).join(' '));
      g2.appendChild(row);
      // 选中的就是这一行：蓝底加边框加粗。选中的样式盖过改动的胶囊
      const picked = r.pkg === selectedPkg;
      if (picked) {
        const sel = svgRect(3, top - 1, w - 6, r.h + 2, 'focus-rowsel-svg');
        sel.setAttribute('pointer-events', 'none');
        row.appendChild(sel);
      } else if (changed) {
        const tw = Math.max(...r.lines.map(l => measureText(l, { bold: true })));
        const pill = svgRect(4, top, Math.min(tw + 12, w - (isNew ? 70 : 30)), r.h, 'focus-pill-svg' + (isNew ? ' new' : ''));
        pill.setAttribute('pointer-events', 'none');
        row.appendChild(pill);
      }
      r.lines.forEach((line, i) => {
        const t = svgText(row, 10, top + 13 + i * 15, 'focus-item-svg' + (picked ? ' sel' : changed ? (isNew ? ' new' : ' changed') : ''), line);
        t.setAttribute('data-pkg', r.pkg);
        t.addEventListener('click', ev => { ev.stopPropagation(); selectFocusPkg(r.pkg); });
      });
      if (isNew) svgText(row, isMid ? w - 48 : w - 62, top + 13, 'focus-new-svg', '新增', 'end');
      const cy = top + r.h / 2;
      if (!far && isMid) {
        // 中间这一列两边都会连线：左边接上游，右边接下游
        if (joinedUp.has(r.pkg)) drawJoin(row, 0, cy, 1);
        if (joinedDown.has(r.pkg)) drawJoin(row, w, cy, -1);
      } else if (!far && joined.has(b.id + '|' + r.pkg)) {
        drawJoin(row, b.side === 'up' ? w : 0, cy, b.side === 'up' ? -1 : 1);
      }
      // 右栏正在显示这个包的详情：行尾带「查看」标记（两侧的框在箭头左边）
      if (viewed.pkg === r.pkg) viewMarks.push([x + (isMid ? w - 24 : w - 44), r.y + (r.h - 12) / 2]);
      if (isMid) return;
      // 右边的箭头是下钻：进到这个包所在的模块并选中它。点名字只是看关系。热区比箭头本身大
      const go = svgRect(w - 28, top, 28, r.h, 'focus-go-svg');
      go.addEventListener('click', ev => { ev.stopPropagation(); goPkg(r.pkg); });
      row.appendChild(go);
      svgText(row, w - 10, top + 13, 'focus-go-glyph-svg', '↗', 'end');
    };
    if (isMid) b.rows.forEach(r => {
      if (!r.sepY) return;
      const line = document.createElementNS(NS, 'line');
      line.setAttribute('x1', 10);
      line.setAttribute('x2', w - 10);
      line.setAttribute('y1', r.sepY - b.y);
      line.setAttribute('y2', r.sepY - b.y);
      line.setAttribute('class', 'focus-sep-svg');
      g2.appendChild(line);
    });
    b.rows.forEach(r => drawRow(r, false));
    if (isMid) drawIntra(g2, w);
    if (!isMid && b.open && b.farRows.length) {
      svgText(g2, 10, b.gapY - b.y + 13, 'focus-gap-svg', `和当前模块没有依赖 · ${b.farRows.length}`);
      b.farRows.forEach(r => drawRow(r, true));
    }
    if (!isMid && b.farRows.length) {
      // 框底的开关：展开或收起这个模块里和当前模块没有依赖的包
      const more = svgText(g2, 10, b.toggleY - b.y + 13, 'focus-more-svg', b.open ? '收起无关包 ▴' : `展开无关包（${b.farRows.length}）▾`);
      more.addEventListener('click', ev => { ev.stopPropagation(); toggleFarBox(b.id); });
    }
    gBoxes.appendChild(g2);
  };
  left.forEach(b => drawBox(b, leftX, false));
  drawBox(mid, midX, true);
  right.forEach(b => drawBox(b, rightX, false));
  // 汇总线的接点：框都画完以后再画，压在框的上面
  modJoins.forEach(([x, y, dir]) => {
    const g = document.createElementNS(NS, 'g');
    const stub = document.createElementNS(NS, 'line');
    stub.setAttribute('x1', x);
    stub.setAttribute('y1', y);
    stub.setAttribute('x2', x + dir * 9);
    stub.setAttribute('y2', y);
    stub.setAttribute('class', 'focus-join-svg');
    g.appendChild(stub);
    const dot = document.createElementNS(NS, 'circle');
    dot.setAttribute('cx', x - dir * 3);
    dot.setAttribute('cy', y);
    dot.setAttribute('r', 4);
    dot.setAttribute('class', 'focus-join-svg');
    g.appendChild(dot);
    gBoxes.appendChild(g);
  });
  viewMarks.forEach(([mx, my]) => gBoxes.appendChild(viewMark(mx, my)));
}

// 量一段文字的像素宽度，不依赖布局时机：舞台隐藏时 getComputedTextLength 拿到的是 0。
let measureCtx = null;
function measureText(text, o) {
  if (!measureCtx) measureCtx = document.createElement('canvas').getContext('2d');
  o = o || {};
  const family = o.mono === false
    ? '-apple-system, "PingFang SC", system-ui, sans-serif'
    : 'ui-monospace, "SF Mono", Menlo, monospace';
  measureCtx.font = (o.bold ? '600 ' : '') + (o.size || 12.5) + 'px ' + family;
  return measureCtx.measureText(text).width;
}

