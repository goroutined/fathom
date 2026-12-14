// ---------- 架构视图 ----------
const BOX_W = 182, BOX_H = 48, BOX_GAP = 26, BAND_H = 104, PAD = 40, LABEL_W = 96;
// 「仓库文件」那个框比模块框宽（第二行要写下「哪几个目录各几个文件」），它和第一层之间的间距也比模块之间的大
const LOOSE_W = 460, LOOSE_ROW = BOX_H + 44;
// 最上面一行里，「孤岛包」那个框的宽度：第二行要写下头几个包的名字，比模块框宽
const ISLAND_W = 300;
// 「未连到入口」那一块（见 renderArch）：上面一行小标题，下面每行放模块框；行与行之间、和第 0 层之间各留一段
const LOST_HEAD = 24, LOST_GAP = 14;
// 有线往上指进「未连到入口」那一块时（从下面的模块，或者从这一块里更靠下的一行），它的各行之间、它和第 0 层之间
// 再多留这么一段，留够一个普通的层间空隙那么高：往上指的线要在这段空隙里横着挪进目标框的底边（见 upPath），
// LOST_GAP 那一点只够画一条贴着框的横线。没有这样的线时不留，图和原来一模一样
const LOST_UP_GAP = 42;
// 往上指的线（见 upPath）从每一行模块之间的空档里穿过。空档两头要给模块留出至少 UP_CLEAR 像素：
// 量的是模块这一整块（框和里面的字）实际占的地方，线再粗一点也压不到框边。留不出这么多的小空档不算，
// 宁可选横着挪得远一点的空档；一行里连一个小空档都没有时，才退回只留 UP_CLEAR_MIN 的贴边走法。
// 线的两头贴着框先直着走一小截（UP_STUB）：箭头长 12 像素，这一段得是直的，箭头才不歪
const UP_CLEAR = 6, UP_CLEAR_MIN = 1, UP_STUB = 10;
// 竖着穿过一行的那一段，在行的上下各多直着走这么多像素再拐弯（和 UP_CLEAR 一样长）：
// 不然刚出框的那一点就开始斜着挪，会凑到旁边模块的角上，离它不到 UP_CLEAR
const UP_EXT = 6;
// 同一层的两个模块之间的线（见 sameLane 和 renderArch 里的车道）：横着走的那一段在这一层下面的空隙里，
// 第一条车道离框底 SAME_TOP；空隙的最底下 SAME_KEEP 不占（留给下一层框顶上的标记和箭头）
const SAME_TOP = 20, SAME_KEEP = 14;
// 含入口包的模块框上的入口标记（「入口」「库入口」）：画在第二行的靠右，小字、只描边不填色（见 renderArch）。
// 一个标记的宽度是字数乘 10 再加左右各一点空；两个标记之间隔 MARK_GAP
const ENTRY_TAG_H = 14, MARK_PAD = 8, MARK_GAP = 4;
// 架构图上有几样东西的数目，页头的概览和图例据此决定写不写、显示不显示。renderArch 每次重画时重算
let lostN = 0, cycleN = 0, typeN = 0, entryN = 0, libEntryN = 0;
// 相邻两层错开多少像素
const STAGGER = 44;

// 模块第二行写「位置 · N 包」。位置太长时从左边截，保留离它最近的几级目录，后面的统计不动。
// max 是这一行最多写几个字，默认 32；含入口的模块右边要给「入口」标记让位，上限更小（见 fitLine）
function whereLine(where, stat, max = 32) {
  if (!where) return stat;
  if (where.length + stat.length + 3 <= max) return where + ' · ' + stat;
  const room = Math.max(4, max - stat.length - 4);
  return '…' + where.slice(where.length - room) + ' · ' + stat;
}

// 含入口的模块的第二行：右边留出标记的地方以后还剩 room 像素。逐个试字数上限，
// 取放得下的最大的那个；截法还是 whereLine 的（从左边截，保留离它最近的几级目录）
function fitLine(where, stat, room) {
  const w = s => measureText(s, { size: 10, mono: false });
  for (let max = 32; max >= 10; max--) {
    const s = whereLine(where, stat, max);
    if (w(s) <= room) return s;
  }
  return whereLine(where, stat, 10);
}

// 同一层的两个模块之间的线：从出发框的底边下来，在这一层下面的空隙里横着走，再往上进目标框的底边，
// 箭头落在底边、朝上；拐角是圆角，两头都露在框的外面。
// 原来它和跨层的线用同一条曲线：出发在底边、落在顶边，同一层时曲线的中段正好和框一样高，
// 被两头的框盖住，只剩下中间一截横线，起点和箭头都看不见
function sameLane(sx, sy, tx, ly) {
  const r = Math.min(8, Math.abs(tx - sx) / 2), d = tx >= sx ? r : -r;
  return `M ${sx} ${sy} L ${sx} ${ly - r} Q ${sx} ${ly} ${sx + d} ${ly} L ${tx - d} ${ly} Q ${tx} ${ly} ${tx} ${ly - r} L ${tx} ${sy}`;
}

function renderArch() {
  clearCanvas();
  const K = A.bands.length, isl = islandGroup();
  // 从入口走不到的模块：不占层（层号是 -1），单独一块放在最上面（见下面）
  const lost = A.groups.filter(g => g.unreachable);
  lostN = lost.length;
  cycleN = A.groups.filter(g => g.cycle).length;
  entryN = A.groups.filter(g => !g.island && hasEntry(g)).length;
  libEntryN = A.groups.filter(g => !g.island && hasLibEntry(g)).length;
  typeN = 0;                 // 画边的时候数（见下面）
  // 一层都没有、也没有孤岛包和未连到入口的模块时没什么可画的。仓库里的包全是孤岛包时一层都没有，但要把孤岛包那一行画出来
  if (!K && !isl && !lost.length) return;

  A.bands.forEach(b => {
    b.groups = A.groups.filter(g => g.band === b.index).sort((x, y) => x.path.localeCompare(y.path));
  });
  const maxPerBand = Math.max(...A.bands.map(b => b.groups.length));
  // 最上面一行放两样不占层的东西：「仓库文件」（改动了、不属于任何模块的文件）和「孤岛包」。
  // 这一行是一个框的高度加一段间距；两样都没有时不出这一行，图和原来一模一样
  const loose = looseFiles.length > 0;
  const top1 = PAD + (loose || isl ? LOOSE_ROW : 0);
  width = Math.max(760, LABEL_W + maxPerBand * BOX_W + (maxPerBand - 1) * BOX_GAP + PAD * 2);
  // 两个框并排（仓库文件在左），整体在这一行里居中。画布窄到放不下这一排时加宽到刚好放下：
  // 只有模块很少的小仓库、又两样都有时才会这样，这时各层的模块跟着整体居中，层里模块之间的相对位置不变
  const rowW = (loose ? LOOSE_W : 0) + (isl ? ISLAND_W : 0) + (loose && isl ? BOX_GAP : 0);
  if (loose && isl) width = Math.max(width, LABEL_W + rowW + PAD * 2);
  const rowX = LABEL_W + (width - LABEL_W - rowW) / 2;
  // 未连到入口的模块放在最上面两样的下面、第 0 层的上面，单独一块：一行小标题，下面一行放不下就换行。
  // 画布不加宽，各层模块不动；这一块有多高，下面各层就整体往下挪多少
  const perRow = Math.max(1, Math.floor((width - LABEL_W - PAD + BOX_GAP) / (BOX_W + BOX_GAP)));
  const lostRows = Math.ceil(lost.length / perRow);
  // 有线往上指进这一块时，块里各行之间、它和第 0 层之间多留一段（见 LOST_UP_GAP）。没有这样的线时和原来一模一样
  const lostRow = new Map(lost.map((g, i) => [g.path, Math.floor(i / perRow)]));
  const lostUp = A.edges.some(e => {
    if (!lostRow.has(e.to)) return false;
    const r = lostRow.get(e.from);
    return r === undefined || lostRow.get(e.to) < r;       // 出发的不是这一块里的模块，或者在块里更靠下的一行
  });
  const lostGap = LOST_GAP + (lostUp ? LOST_UP_GAP : 0);
  lost.forEach((g, i) => {
    const r = Math.floor(i / perRow), n = Math.min(perRow, lost.length - r * perRow);
    const total = n * BOX_W + (n - 1) * BOX_GAP;
    // 每一行都在层区里居中，和每一层的模块一样（左边留给层名）
    g.x = LABEL_W + (width - LABEL_W - total) / 2 + (i - r * perRow) * (BOX_W + BOX_GAP);
    g.y = top1 + LOST_HEAD + r * (BOX_H + lostGap);
  });
  const lostH = lost.length ? LOST_HEAD + lostRows * BOX_H + (lostRows - 1) * lostGap + lostGap : 0;
  const top = top1 + lostH;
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
  // 「未连到入口」那一块的小标题，写在块的开头
  if (lost.length) svgText(gBoxes, LABEL_W + 8, top1 + 15, 'lost-title-svg', `未连到入口 · ${lost.length} 个模块`);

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
  // 往上指的线：目标框在出发框上面。一种是互相依赖里反过来指的那个方向，一种是目标是「未连到入口」那一块里的框。
  // 它不从出发框的底边出、也不落进目标框的顶边（那样会被出发框自己和中间各行里的框盖住），两头另行摊开（见下面）
  const isUp = e => { const a = byPath.get(e.from), b = byPath.get(e.to); return !!(a && b && b.y < a.y); };
  const outs = new Map(), ins = new Map();
  A.edges.forEach(e => {
    if (!byPath.has(e.from) || !byPath.has(e.to)) return;
    if (isUp(e)) return;
    if (!outs.has(e.from)) outs.set(e.from, []);
    if (!ins.has(e.to)) ins.set(e.to, []);
    outs.get(e.from).push(e);
    ins.get(e.to).push(e);
  });
  outs.forEach((list, from) => spread(list, e => byPath.get(e.to).x));
  // 同一层的两个模块之间的线不走 curve（见 sameLane）：它落进目标框的底边，而往下指的线也从这条底边出来。
  // 两样落在同一个点上时，箭头看着像那条往下指的线开头也带了一个，所以同一层的落点要躲开这一框底边上已有的出发点。
  // 「未连到入口」那一块里的模块层号都是 -1，行与行之间只留了一点缝，不算同一层，照旧走 curve
  const isSame = e => {
    const a = byPath.get(e.from), b = byPath.get(e.to);
    return !!(a && b && a.band >= 0 && a.band === b.band);
  };
  // 先找离着 12 像素（箭头宽 12，正好不搭在一起）的位置，找不到再一步步放宽；两头各留 12 像素不落点
  const dodge = (x, taken) => {
    for (const gap of [12, 9, 7, 6]) {
      for (let d = 0; d <= 60; d += 0.5) {
        for (const v of d ? [x - d, x + d] : [x]) {
          if (v >= 12 && v <= BOX_W - 12 && taken.every(o => Math.abs(o - v) >= gap)) return v;
        }
      }
    }
    return x;
  };
  ins.forEach((list, to) => {
    // 落点先按出发点的位置排，再由 spread 赋值；出发点那一轮已经给 e._x 赋过值，这里要另存一个
    list.forEach(e => { e._sx = e._x; });
    spread(list, e => byPath.get(e.from).x);
    list.forEach(e => { e._inX = e._x; e._x = e._sx; });
    const used = (outs.get(to) || []).map(e => e._x);
    list.forEach(e => {
      if (!isSame(e)) return;
      e._inX = dodge(e._inX, used);
      used.push(e._inX);
    });
  });
  // ---------- 往上指的线（见 isUp）----------
  // 原来它和往下指的线共用 curve：从出发框的底边出来、落进目标框的顶边。目标在上面时，线先被出发框自己盖住，
  // 再被中间各行里的框盖住，只剩下几截。现在两头换个边：从出发框的顶边出来，落进目标框的底边，箭头朝上落在底边上。
  // 出发点（e._ox）在出发框的顶边，落点（e._ix）在目标框的底边
  const ups = A.edges.filter(isUp);
  // 往下指的线按「出发 › 落点」存一份：往上的这条是 B -> A 时，和它互相依赖的是 A -> B 那条
  const back = new Map(A.edges.filter(e => !isUp(e)).map(r => [r.from + '\u0001' + r.to, r]));
  const mate = e => back.get(e.to + '\u0001' + e.from);          // 和它互相依赖的、往下指的那条线
  const upOut = new Map(), upIn = new Map();
  ups.forEach(e => {
    if (!upOut.has(e.from)) upOut.set(e.from, []);
    if (!upIn.has(e.to)) upIn.set(e.to, []);
    upOut.get(e.from).push(e);
    upIn.get(e.to).push(e);
  });

  // 穿过中间各行：图上每一行里模块各占了哪些横向区间，模块之间、两头还剩哪些空档（rowSpans）。
  // 往上指的线从空档里竖着穿过一行，在两行之间的空隙里横着挪到下一行的空档，不压在任何一个模块上。
  // 模块这一整块实际占的地方要等模块画好才量得到，所以 rowSpans 在 finishUpLines 里算（见下面「组」那一段的末尾）
  let rowSpans = [];
  // 一条线从出发框顶边的 (sx, 出发框顶) 走到目标框底边的 (tx, 目标框底)，中间每一行从哪个空档里过，记在 e._pts（从下往上）。
  // 挑空档看一共要横着挪多少，挪得最少的走法（动态规划，从出发框往上一行一行算）；一样少的，取靠左的那个。
  // 定下来以后，上一行的位置落在这一行的空档里就不用挪
  const routeUp = (e, sx, tx) => {
    const a = byPath.get(e.from), b = byPath.get(e.to);
    // 从下往上排：mid[0] 是出发框上面紧挨着的那一行
    const mid = rowSpans.filter(r => r.y < a.y && r.y > b.y && r.free.length).reverse();
    e._pts = [];
    if (!mid.length) return;
    const far = (x, iv) => Math.max(0, iv[0] - x, x - iv[1]);              // 一个点到一个空档的横向距离
    const between = (p, q) => Math.max(0, q[0] - p[1], p[0] - q[1]);       // 两个空档之间的横向距离
    let cost = mid[0].free.map(iv => far(sx, iv));
    const come = [mid[0].free.map(() => -1)];
    for (let i = 1; i < mid.length; i++) {
      const c1 = mid[i].free.map(() => Infinity), f1 = mid[i].free.map(() => -1);
      mid[i].free.forEach((iv, j) => cost.forEach((c, k) => {
        const v = c + between(mid[i - 1].free[k], iv);
        if (v < c1[j]) { c1[j] = v; f1[j] = k; }
      }));
      cost = c1; come.push(f1);
    }
    // 加上最后一段（从最上面那行的空档到落点），取总共挪得最少的
    cost = cost.map((c, k) => c + far(tx, mid[mid.length - 1].free[k]));
    let at = 0;
    cost.forEach((c, k) => { if (c < cost[at]) at = k; });
    const pick = [];
    for (let i = mid.length - 1; i >= 0; i--) { pick[i] = at; at = come[i][at]; }
    let x = sx;
    mid.forEach((r, i) => {
      const iv = r.free[pick[i]];
      x = Math.max(iv[0], Math.min(iv[1], x));
      e._pts.push({ y: r.y, x, iv });
    });
  };
  // 有往上指的线的框，那一条边上的点连它一起重新摊开（见 reEdge），摊的规矩同上：按另一头的左右顺序。
  // 互相依赖的两条挨着：往上的那条排在往下那条的右边，两头都是。两条线连的是同样两个框、朝同一个方向走，
  // 一头在右、另一头也在右，就并排走，不会交叉
  // 摊开的做法和 spread 一样，只是间距下限可以收紧（minGap）。有往上指的线的边收到 10 像素：
  // 多了它这一个点，还按 14 排就要并点，并了点两条线又叠在一起
  const spreadAll = (users, minGap) => {
    users.sort((p, q) => p.other - q.other || p.order - q.order);
    const n = users.length, lo = BOX_W * 0.18, usable = BOX_W * 0.64;
    const pts = Math.max(1, Math.min(n, Math.floor(usable / minGap) + 1));
    users.forEach((u, i) => u.set(pts === 1 ? BOX_W / 2 : lo + usable * Math.round(i * (pts - 1) / (n - 1)) / (pts - 1)));
  };
  // 摆在 x 旁边：先右后左，离别的点至少 gap 像素；都摆不下退回 dodge
  const beside = (x, taken) => {
    for (const gap of [12, 9, 7]) for (const v of [x + gap, x - gap]) {
      if (v >= 12 && v <= BOX_W - 12 && taken.every(o => Math.abs(o - v) >= gap)) return v;
    }
    return dodge(x, taken);
  };
  // 一条边上的点一起摊开，再把往上指的那些查一遍：并了点（离别的点不到 9 像素）就挪开，
  // 互相依赖的那条贴着往下那条摆。先摆互引的那一对，再摆其余的
  const user = (e, other, order, spot) => ({ e, other, order, get: () => e[spot], set: v => { e[spot] = v; } });
  const reEdge = users => {
    spreadAll(users, 10);
    users.filter(u => isUp(u.e)).sort((p, q) => (mate(p.e) ? 0 : 1) - (mate(q.e) ? 0 : 1)).forEach(u => {
      const own = users.find(w => w.e === mate(u.e));
      const others = users.filter(w => w !== u).map(w => w.get());
      if (others.every(o => Math.abs(o - u.get()) >= 9)) return;
      u.set(own ? beside(own.get(), others.filter(o => o !== own.get())) : dodge(u.get(), others));
    });
  };
  upOut.forEach((list, from) => {
    // 顶边：落在上面的往下指的落点，加上往上指的出发点。另一头位置相同的，往下的排在前（1）、往上的排在后（2）
    reEdge((ins.get(from) || []).filter(e => !isSame(e)).map(e => user(e, byPath.get(e.from).x, 1, '_inX'))
      .concat(list.map(e => user(e, byPath.get(e.to).x, 2, '_ox'))));
  });
  upIn.forEach((list, to) => {
    // 底边：往下指的出发点、同一层的线的出发点和落点，加上往上指的落点
    const users = (outs.get(to) || []).map(e => user(e, byPath.get(e.to).x, 1, '_x'))
      .concat((ins.get(to) || []).filter(isSame).map(e => user(e, byPath.get(e.from).x, 1, '_inX')))
      .concat(list.map(e => user(e, byPath.get(e.from).x, 2, '_ix')));
    reEdge(users);
    // 同一层的线落进底边的点照旧躲开这一框底边上别的点（理由见上）
    users.filter(u => isSame(u.e)).forEach(u => u.set(dodge(u.get(), users.filter(w => !isSame(w.e)).map(w => w.get()))));
  });
  // 线本身：两头先贴着框直走一小截（见 UP_STUB），中间每横挪一次是一条 S 形，和跨层的线一个画法（两头竖直进出）
  const leg = (x1, y1, x2, y2, dy) => { const my = (y1 + y2) / 2 + (dy || 0); return `C ${x1} ${my}, ${x2} ${my}, ${x2} ${y2}`; };
  const upPath = e => {
    const a = byPath.get(e.from), b = byPath.get(e.to);
    const sx = a.x + e._ox, sy = a.y, tx = b.x + e._ix, ty = b.y + BOX_H;
    // 互相依赖、中间又没有别的行的：这条线和往下那条连的是同样两个框，并排走才看得清是两条。
    // 两头的点已经摆在它右边；中间那一段的控制点再竖着挪开 10 像素——两个框离得远时线很平，
    // 光横着挪，两条线在最平的那一段上下只差零点几像素，看着还是一条。往哪边挪看往下那条线往哪边走：
    // 往右下走的，这条挪到它上面；往左下走的，挪到它下面（在浏览器里量过：反过来挪两条会交叉）。
    // 两个框离得特别远（比空隙高几十倍）时两头总有一头要交叉一下，这个躲不开
    const m0 = mate(e);
    const s0 = m0 ? e._ox - m0._inX : 0, s1 = m0 ? e._ix - m0._x : 0;      // 两头各在往下那条线的右边多远
    // 往下那条线中间往左走还是往右走（没有互引的那条就不挪）
    const side = m0 ? Math.sign(byPath.get(e.from).x + m0._inX - byPath.get(e.to).x - m0._x) || 1 : 0;
    const lift = !(e._pts || []).length && s0 * s1 > 0 ? -10 * side * Math.sign(s0) : 0;
    let x = sx, y = sy - UP_STUB, d = `M ${sx} ${sy} L ${x} ${y}`;
    (e._pts || []).forEach(p => {
      const yb = p.y + BOX_H + UP_EXT;            // 这一行的底边再往下一点：到了这里才拐弯
      d += x === p.x ? ` L ${x} ${yb}` : ` ${leg(x, y, p.x, yb)}`;
      x = p.x; y = p.y - UP_EXT;                  // 竖着穿过这一行，到顶边再往上一点
      d += ` L ${x} ${y}`;
    });
    const ye = ty + UP_STUB;
    return d + (x === tx ? ` L ${x} ${ye}` : ` ${leg(x, y, tx, ye, lift)}`) + ` L ${tx} ${ty}`;
  };
  // 模块都画好以后调一次（见下面「组」那一段的末尾）：量每一块实际占的地方，定往上指的线怎么走，再把线画出来。
  // 要躲开的是模块这一整块，不只是那个矩形：名字长了会伸出框的右边，只按矩形算，线会贴着字走
  const upLate = [];         // 往上指的线：元素已经建好，等这里定下走向再写 d
  const finishUpLines = () => {
    const spans = new Map();        // 行的纵坐标 → 这一行每个模块占的 [左, 右]
    gBoxes.querySelectorAll('.grp-svg').forEach(el => {
      const g = byPath.get(el.dataset.path), bb = el.getBBox();
      // 图藏着的时候（文件窗口开着）量不出尺寸，按框的矩形算
      const x0 = bb.width ? g.x + bb.x : g.x, x1 = bb.width ? g.x + bb.x + bb.width : g.x + BOX_W;
      if (!spans.has(g.y)) spans.set(g.y, []);
      spans.get(g.y).push([Math.min(x0, g.x), Math.max(x1, g.x + BOX_W)]);
    });
    // margin 是空档两头给模块留的像素
    const withGap = margin => [...spans.entries()].sort((p, q) => p[0] - q[0]).map(([y, boxes]) => {
      boxes.sort((p, q) => p[0] - q[0]);
      const free = [];
      let at = LABEL_W + margin;
      boxes.forEach(([l, r]) => { if (l - margin >= at) free.push([at, l - margin]); at = r + margin; });
      if (at <= width - margin) free.push([at, width - margin]);
      return free;
    });
    const wide = withGap(UP_CLEAR), tight = withGap(UP_CLEAR_MIN);
    rowSpans = [...spans.keys()].sort((p, q) => p - q).map((y, i) => ({ y, free: wide[i].length ? wide[i] : tight[i] }));
    // 两头的点定下来了，按它们走一遍；好几条线从同一行的同一个空档里过时并排分开，不叠在一起
    ups.forEach(e => routeUp(e, byPath.get(e.from).x + e._ox, byPath.get(e.to).x + e._ix));
    const lanes = new Map();
    ups.forEach(e => (e._pts || []).forEach(p => {
      if (!lanes.has(p.iv)) lanes.set(p.iv, []);
      lanes.get(p.iv).push(p);
    }));
    lanes.forEach(list => list.forEach((p, i) => {
      p.x = Math.max(p.iv[0], Math.min(p.iv[1], p.x + (i - (list.length - 1) / 2) * 7));
    }));
    upLate.forEach(([p, e]) => p.setAttribute('d', upPath(e)));
  };
  // 同一层的线横着走的那一段在这一层下面的空隙里，分几条「车道」。短的先挑近的车道，近的放不下
  // （和已有的横线左右重叠，连竖头占的地方一起算）就往下再让一条：
  // 长的放远处、短的放近处，长的两个竖头只有一个会穿过短的，反过来两个都穿。
  const laneRows = new Map();        // 层号 → 每条车道上的线
  // 同一层的线各有多粗：淡的细线是 1，违规和互引的照旧按包数算（和画线时的行内粗细是同一个式子）
  const thick = e => ((e.typeCount > 0 && !e.count) || (!e.mutual && !e.violation)) ? 1 : Math.min(6, 1 + Math.log2(e.count + 1) * 1.1);
  const laneSpan = e => Math.abs(byPath.get(e.to).x + e._inX - byPath.get(e.from).x - e._x);
  const sameEdges = A.edges.filter(isSame).sort((p, q) => laneSpan(p) - laneSpan(q));
  sameEdges.forEach(e => {
    const band = byPath.get(e.from).band;
    const sx = byPath.get(e.from).x + e._x, tx = byPath.get(e.to).x + e._inX;
    const lo = Math.min(sx, tx) - 4, hi = Math.max(sx, tx) + 4;
    const rows = laneRows.get(band) || [];
    let i = rows.findIndex(r => r.every(x => hi < x.lo || lo > x.hi));
    if (i < 0) { i = rows.length; rows.push([]); }
    rows[i].push({ lo, hi, t: thick(e), e });
    laneRows.set(band, rows);
    e._lane = i;
  });
  const centerX = LABEL_W + (width - LABEL_W) / 2;
  // 每条车道离前一条：两条线粗细的一半再加一点空。第一条离框底 SAME_TOP（上面那段竖头要放得下箭头）；
  // 最底下留 SAME_KEEP 不占：下一层的框顶上骑着「查看」标记、图钉，往下指的线的箭头也从那里进去。
  // 车道多到空隙里放不下时把车距按比例收小
  laneRows.forEach((rows, band) => {
    const y0 = byPath.get(sameEdges.find(e => byPath.get(e.from).band === band).from).y + BOX_H;
    const floor = band < K - 1 ? top + (band + 1) * BAND_H : height;
    const room = Math.max(4, floor - y0 - SAME_TOP - SAME_KEEP);
    const widest = rows.map(r => Math.max(...r.map(x => x.t)));
    const gaps = widest.slice(1).map((t, i) => (t + widest[i]) / 2 + 3);
    const total = gaps.reduce((s, g) => s + g, 0), squeeze = total > room ? room / total : 1;
    let y = y0 + SAME_TOP;
    const laneY = [y];
    gaps.forEach(g => { y += g * squeeze; laneY.push(y); });
    rows.forEach((r, i) => r.forEach(x => { x.e._ly = laneY[i]; }));
  });
  const samePaths = [];
  let farCount = 0;
  A.edges.forEach(e => {
    const a = byPath.get(e.from), b = byPath.get(e.to);
    if (!a || !b) return;
    const same = isSame(e);
    const up = !same && isUp(e);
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
    // 连着「未连到入口」模块的线画得很淡，不抢主线
    const lostLine = !!(a.unreachable || b.unreachable);
    // 仅类型的依赖（import type 这种，编译后不存在）。count 数的是运行时的依赖，typeCount 另外数仅类型的，两者不相交：
    // 一条边里只有仅类型的，画成细虚线、很淡；一部分是仅类型的照旧画实线，鼠标悬停时在提示里写出来
    const types = e.typeCount || 0;
    const typeOnly = types > 0 && !e.count;
    const p = document.createElementNS(NS, 'path');
    // 往上指的线怎么走要等模块画好才定（见 finishUpLines），这里先把元素建好
    p.setAttribute('d', same ? sameLane(a.x + e._x, a.y + BOX_H, b.x + e._inX, e._ly) : up ? '' : curve(a.x + e._x, a.y + BOX_H, b.x + e._inX, b.y, bulge));
    if (up) upLate.push([p, e]);
    p.setAttribute('class', 'dep-svg' + (same ? ' same' : '') + (far ? ' far-svg' : '') + (lostLine ? ' lost-svg' : '') + (typeOnly ? ' typeonly' : '') + (e.mutual ? ' mutual' : (e.violation ? ' bad' : '')));
    if (far) farCount++;
    if (types) typeN++;
    if (types) {
      const tip = document.createElementNS(NS, 'title');
      tip.textContent = `${displayName(a)} → ${displayName(b)}：共 ${e.count + types} 条包依赖` +
        (typeOnly ? '，全部是仅类型的（编译后不存在）' : `，其中 ${types} 条仅类型（编译后不存在）`);
      p.appendChild(tip);
    }
    // 粗细要写进行内样式：样式表里 .dep-svg 定了粗细，写在属性上会被样式表盖掉
    // 同一层的线是单独的一种细线（见样式 same），不用粗细表示包数；违规和互引的线照旧
    p.style.strokeWidth = typeOnly || (same && !e.mutual && !e.violation) ? 1 : Math.min(6, 1 + Math.log2(e.count + 1) * 1.1);
    p.setAttribute('marker-end', (e.mutual || e.violation) ? 'url(#ar-bad)' : 'url(#ar)');
    if (e.mutual) p.setAttribute('marker-start', 'url(#ar-bad)');
    p.dataset.from = e.from;
    p.dataset.to = e.to;
    if (same) samePaths.push(p); else gLinks.appendChild(p);
  });
  // 同一层的线压在最底下：往下指的线、往上指的线和违规的线经过同一道空隙时，都画在它上面
  if (samePaths.length) gLinks.prepend(...samePaths);
  document.getElementById('legendFar').hidden = !farCount;

  if (loose) drawLoose(rowX);
  if (isl) drawIsland(rowX + (loose ? LOOSE_W + BOX_GAP : 0));

  // 组
  // 右栏正在显示哪个模块的详情，那个框的右上角带「查看」标记（骑在框的边上）。标记画在所有框之后，
  // 框因为没被选中变暗时它不跟着暗
  // 孤岛包组不占层、没有坐标，它的「查看」标记在自己的框里画（见 drawIsland）
  const viewedG = A.groups.find(g => g === panelGroup && !g.island);
  A.groups.forEach(g => {
    // 孤岛包组不在这条路上画：它没有层的坐标，画出来也是一个显示不出来的框，选中后气泡还会找到它、冒到舞台角上
    if (g.island) return;
    const el = document.createElementNS(NS, 'g');
    // 未连到入口的模块（灰色虚线框）和循环模块（红色虚线框）各带一个类，样式见样式表
    el.setAttribute('class', 'grp-svg' + (g.changed ? ' changed' : '') + (g.unreachable ? ' lost' : '') + (g.cycle ? ' cycle' : ''));
    el.setAttribute('transform', `translate(${g.x},${g.y})`);
    el.dataset.path = g.path;

    const box = document.createElementNS(NS, 'rect');
    box.setAttribute('width', BOX_W);
    box.setAttribute('height', BOX_H);
    box.setAttribute('rx', 6);
    el.appendChild(box);

    // 名字拆两行：第一行是别名，没起别名就是路径的最后一段；第二行一律是全路径，
    // 起了别名的人才知道它在仓库的哪里，没起别名的也不用自己把两行拼起来。
    // 自定义分组没有目录：第一行是它的名字（起了别名就是别名），第二行写「自定义」
    const manual = !!g.manual;
    const fullPath = g.path || '';
    // 自定义分组起了别名，第一行就是别名；别名和它的名字不一样时，第二行把名字也写出来：
    // 地址、标注里的键、改名和删除用的都是名字。右栏、面包屑、模块视图里都是有别名用别名，图上原来写死了名字，和它们对不上
    const nameText = g.label || g.display || fullPath;
    // 第一行的名字和右栏、面包屑用的是同一个函数（见 displayName）：有别名是别名，不然是路径的最后一段，重名的补上一级目录
    const head = displayName(g);
    // 第二行一律写全路径。原来没起别名时只写父目录（里面那些包的共同前缀），和右栏的包列表不是同一个写法
    const where = manual ? (g.label && g.label !== g.display ? g.display + ' · 自定义' : '自定义') : fullPath;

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
    // 含入口包的模块：第二行靠右是入口标记（「入口」是程序入口，「库入口」是库对外的入口，两个都有就都画）。
    // 第二行写不下时截短，给标记让位
    const marks = entryMarks(g);
    const marksW = marks.reduce((s, t) => s + MARK_PAD + t.length * 10, 0) + Math.max(0, marks.length - 1) * MARK_GAP;
    sub.textContent = marks.length ? fitLine(where, stat, BOX_W - 12 - 6 - marksW - 12) : whereLine(where, stat);
    el.appendChild(sub);
    // 标记从右往左排：最右边是「入口」，「库入口」在它左边
    let mx = BOX_W - 12;
    marks.forEach(text => {
      const w = MARK_PAD + text.length * 10;
      mx -= w;
      const tag = document.createElementNS(NS, 'rect');
      tag.setAttribute('x', mx);
      tag.setAttribute('y', 36 - ENTRY_TAG_H / 2);
      tag.setAttribute('width', w);
      tag.setAttribute('height', ENTRY_TAG_H);
      tag.setAttribute('rx', 3);
      // 库入口的框是虚线边，和「入口」的实线边分得开
      tag.setAttribute('class', 'entry-tag-svg' + (text === '库入口' ? ' lib' : ''));
      el.appendChild(tag);
      svgText(el, mx + w / 2, 36 + 3.5, 'entry-tag-text-svg', text, 'middle');
      mx -= MARK_GAP;
    });

    // 悬浮显示：起了别名的，别名和完整路径都给
    const tip = document.createElementNS(NS, 'title');
    // 未连到入口的模块和循环模块：悬停提示的第一行先说它是什么（含入口的模块只加标记，悬停提示不动）
    const kind = g.cycle ? '循环模块：里面的包跨目录互相依赖，拆不开'
      : g.unreachable ? '未连到入口：从程序的入口一路走不到这里'
      : '';
    tip.textContent = manual ? [g.label && g.label !== g.display ? g.label : '', g.display, '自定义分组：包是手工指定的，不从属于哪个目录（标注里的键是 ' + fullPath + '）'].filter(Boolean).join('\n')
      : (kind ? kind + '\n' : '') + (g.label ? g.label + '\n' + fullPath : nameText);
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
  // 模块都画好了，量它们实际占的地方，定往上指的线怎么走
  finishUpLines();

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
function drawLoose(x) {
  const n = new Map();
  looseFiles.forEach(c => { const t = topDir(c.path); n.set(t, (n.get(t) || 0) + 1); });
  const tops = [...n.keys()].sort((a, b) => n.get(b) - n.get(a) || a.localeCompare(b));
  const brief = tops.slice(0, 4).map(t => `${t.length > 16 ? t.slice(0, 15) + '…' : t} ${n.get(t)}`).join(' · ') + (tops.length > 4 ? ' · …' : '');

  const el = document.createElementNS(NS, 'g');
  el.setAttribute('class', 'loose-svg' + (selectedGroup === LOOSE.path ? ' sel' : ''));
  // 在最上面一行里（左边留给层名）；旁边有孤岛包时两个框一起居中，位置在 renderArch 里算好
  el.setAttribute('transform', `translate(${x},${PAD})`);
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
  tip.textContent = '这些文件不在任何模块的目录下：README、文档、配置等，不参与代码依赖、不占层。点一下在右栏看它们分布在哪些目录；文件在左侧的文件树里，点文件看 diff';
  el.appendChild(tip);
  gBoxes.appendChild(el);

  // 右栏正在显示它的详情：框的右上角带「查看」标记，和模块框一样
  if (panelGroup === LOOSE) el.appendChild(viewMark(LOOSE_W - 24, -7));
}

// 最上面一行、「仓库文件」旁边：孤岛包。既不导入别的包、也没人导入它的包并成的一组（见 islandGroup）。
// 它不占层，不在任何一层里，所以像「仓库文件」那样固定摆在最上面。虚线框的形状照「仓库文件」，
// 颜色用模块框的灰：橙色在这张图上表示「有变更」，孤岛包不一定改过。
// 第一行写名字和包数，第二行列头几个包；点它和点模块一样：选中，右栏列出它的全部包；双击进它的视图
function drawIsland(x) {
  const g = islandGroup();
  const el = document.createElementNS(NS, 'g');
  el.setAttribute('class', 'island-svg' + (selectedGroup === g.path ? ' sel' : ''));
  el.dataset.path = g.path;
  el.setAttribute('transform', `translate(${x},${PAD})`);
  const box = document.createElementNS(NS, 'rect');
  box.setAttribute('width', ISLAND_W);
  box.setAttribute('height', BOX_H);
  box.setAttribute('rx', 6);
  el.appendChild(box);

  if (selectedGroup === g.path) {
    const bar = document.createElementNS(NS, 'rect');
    bar.setAttribute('width', 4);
    bar.setAttribute('height', BOX_H);
    bar.setAttribute('class', 'sel-bar-svg');
    el.appendChild(bar);
  }
  svgText(el, 12, 19, 'grp-name-svg', `${g.label || g.display || g.path} · ${len(g.packages)} 个包`);
  svgText(el, 12, 36, 'grp-sub-svg', islandBrief(g));
  svgText(el, ISLAND_W - 12, 22, 'grp-arrow-svg', '▸', 'end');

  const tip = document.createElementNS(NS, 'title');
  tip.textContent = '既不导入别的包、也没有别的包导入它的包，不占层，单独放在这里。点一下在右栏列出它们，双击进它们的视图';
  el.appendChild(tip);
  gBoxes.appendChild(el);

  // 右栏正在显示它的详情：框的右上角带「查看」标记，和别的框一样
  if (panelGroup === g) el.appendChild(viewMark(ISLAND_W - 24, -7));
}

// 「孤岛包」框的第二行：从头往下写包的名字，放得下几个写几个（最多三个）；
// 还有没写下的，末尾补一句「还有 N 个」。包很多时不可能都写进去，全部的包在右栏里
function islandBrief(g) {
  const names = (g.packages || []).slice(0, 3).map(rel), n = len(g.packages);
  const room = ISLAND_W - 24;
  const tail = k => (n > k ? ` · 还有 ${n - k} 个` : '');
  // 按这一行实际的字体量（.grp-sub-svg：10 像素的系统字体）
  const w = s => measureText(s, { size: 10, mono: false });
  for (let k = names.length; k >= 1; k--) {
    const s = names.slice(0, k).join(' · ') + tail(k);
    if (w(s) <= room) return s;
  }
  // 连第一个包的全名都放不下：只留名字的结尾，前面用省略号
  let name = names[0];
  while (name.length > 1 && w('…' + name + tail(1)) > room) name = name.slice(1);
  return '…' + name + tail(1);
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
  // 图例只留这一页上说得通的（条目在 22-body.html 里）。
  // 架构图上画的是模块、没有「新增」这种画法，所以第一项写「模块」、「新增」不显示；
  // 「线越粗」只在模块视图用汇总线时才成立：MODULE_PKG_LINES 开着时组页里画的是包级别的线，一样粗。
  // 架构图上的线粗细也有意义，但页头这一行放不下，这里不显示；
  // 长线和来源线只在架构图上画，模块视图里不解释它们
  const arch = mode === 'arch';
  document.getElementById('legend').classList.toggle('on-arch', arch);
  document.getElementById('legendNodeName').textContent = arch ? '模块' : '包';
  document.getElementById('legendNew').hidden = arch;
  document.getElementById('legendThick').hidden = arch || MODULE_PKG_LINES;
  if (!arch) document.getElementById('legendFar').hidden = true;
  // 未连到入口的框、循环模块的框、仅类型的线：架构图上有才显示，模块视图里不解释它们
  document.getElementById('legendLost').hidden = !arch || !lostN;
  document.getElementById('legendCycle').hidden = !arch || !cycleN;
  document.getElementById('legendType').hidden = !arch || !typeN;
  // 含入口包的模块带「入口」「库入口」标记：架构图上有才解释它，模块视图里不解释
  document.getElementById('legendEntry').hidden = !arch || !entryN;
  document.getElementById('legendLibEntry').hidden = !arch || !libEntryN;
  // 有自定义分组时才解释图钉；「点线是它的包的来源」只对架构图成立
  document.getElementById('legendPin').hidden = !(A.groups || []).some(g => g.manual);
  document.getElementById('legendPinText').textContent = arch ? '自定义分组 · 点线是它的包的来源' : '自定义分组';
  // 操作说明跟页面走：两个页面能点的东西不一样（架构图双击进模块视图；模块视图双击上下游的框进它的视图，箭头跳走）
  // 只改文字那一格：这一行的最右边挂着说明书的问号，不能整行重写
  document.getElementById('hintText').textContent = (mode === 'focus'
    ? '操作：单击选中 · 双击上下游的框进它的视图 · ↗ 跳到对应模块'
    : '操作：单击选中模块 · 双击进它的视图 · 点空白取消选中') + ' · 滚轮缩放 · 拖拽平移 · 左侧点文件、右侧点符号看代码 · 详情里点 ＋ 把包加进分组';
  // 先同步历史再画面包屑：来路是同步历史时才算出来的
  if (!restoring) syncHistory();
  renderCrumb();
  renderSummary();
  syncGroupTools();
  // 左侧文件树：换页面、重画图以后，树上属于当前模块的标记和图上的悬停高亮要跟着重算
  renderTree();
}

