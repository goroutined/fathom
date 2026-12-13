package store

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/goroutined/fathom/schema"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := openPath(filepath.Join(t.TempDir(), "test.db"), "go")
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func sampleGraph() *schema.Graph {
	return &schema.Graph{
		Lang:   "go",
		Root:   "/repo",
		Module: "example.com/m",
		Nodes: []schema.Node{
			{
				ID: "package:example.com/m/a", Kind: schema.KindPackage,
				Name: "a", Pkg: "example.com/m/a", External: true,
				// 分组路径必须跟着快照走：丢了它，缓存读出来的图架构分组全是「未分组」
				Group:    []string{"internal", "a"},
				Position: schema.Position{File: "a"},
			},
			{
				ID: "type:example.com/m/a.T", Kind: schema.KindType,
				Name: "T", Pkg: "example.com/m/a", Exported: true,
				Position: schema.Position{File: "a/a.go", Offset: 12, Line: 3, Column: 6},
				Attrs:    map[string]string{"go:kind": "struct"},
			},
			{
				ID: "method:example.com/m/a.T.Close", Kind: schema.KindMethod,
				Name: "Close", Pkg: "example.com/m/a", Recv: "T", Exported: true,
				Position: schema.Position{File: "a/a.go", Offset: 40, Line: 8, Column: 15},
			},
		},
		Edges: []schema.Edge{
			{From: "package:example.com/m/a", To: "type:example.com/m/a.T", Kind: schema.EdgeContains, Count: 1},
			{From: "type:example.com/m/a.T", To: "method:example.com/m/a.T.Close", Kind: schema.EdgeContains, Count: 1},
			{From: "method:example.com/m/a.T.Close", To: "type:example.com/m/a.T", Kind: schema.EdgeReferences, Count: 3},
		},
	}
}

// TestRoundTrip 锁定「存进去再读出来必须一字不差」。
// 位置、属性包、边权任何一个字段丢了，图 diff 都会给出错误结果。
func TestRoundTrip(t *testing.T) {
	s := openTest(t)
	want := sampleGraph()
	// Load 保证按 ID 有序，期望值也排一次再比
	sortGraph(want)

	if err := s.Save(KindCommit, "abc123", want); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	got, ok, err := s.Load(KindCommit, "abc123")
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if !ok {
		t.Fatal("保存后应该能加载到")
	}

	// 属性包走 JSON，反序列化后是同值的 map，用反射比才能忽略内部表示
	if !reflect.DeepEqual(got.Nodes, want.Nodes) {
		t.Errorf("节点不一致\n got=%+v\nwant=%+v", got.Nodes, want.Nodes)
	}
	if !reflect.DeepEqual(got.Edges, want.Edges) {
		t.Errorf("边不一致\n got=%+v\nwant=%+v", got.Edges, want.Edges)
	}
	if got.Root != want.Root || got.Module != want.Module || got.Lang != want.Lang {
		t.Errorf("元信息不一致: got=%+v want=%+v", got, want)
	}
}

// TestLoadMiss 保证「没命中」和「出错」是两件事，不能混。
func TestLoadMiss(t *testing.T) {
	s := openTest(t)
	g, ok, err := s.Load(KindCommit, "nope")
	if err != nil {
		t.Fatalf("未命中不该报错: %v", err)
	}
	if ok || g != nil {
		t.Errorf("未命中应返回 (nil,false)，得到 (%v,%v)", g, ok)
	}
}

// TestEntriesRoundTrip 锁定「插件声明的入口包跟着快照一起存、一起读」。
// 以前库里只存节点和边，读缓存时入口是空的，分层退回「没人导入的算入口」，
// 同一个仓库冷索引和读缓存算出来的架构不一样。
func TestEntriesRoundTrip(t *testing.T) {
	s := openTest(t)
	g := sampleGraph()
	// 顺序故意不按字典序，还带着引号、中文和一条对不上任何节点的：库里只管原样保存，不解释
	g.Entries = []string{"package:example.com/m/服务端 \"web\"", "package:example.com/m/a", "package:not/in/graph"}
	if err := s.Save(KindCommit, "e1", g); err != nil {
		t.Fatalf("存带入口包的图失败: %v", err)
	}
	got, ok, err := s.Load(KindCommit, "e1")
	if err != nil || !ok {
		t.Fatalf("加载失败: ok=%v err=%v", ok, err)
	}
	if !reflect.DeepEqual(got.Entries, g.Entries) {
		t.Errorf("入口包读出来和写进去之前不相等（要逐项、按顺序相等）:\n 得到 %q\n 应为 %q", got.Entries, g.Entries)
	}
	want := sampleGraph()
	want.Entries = g.Entries
	sortGraph(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("整张图读出来和写进去之前不相等:\n 得到 %+v\n 应为 %+v", got, want)
	}

	// 没有入口包的图读出来还是空，分层照旧走老规矩
	if err := s.Save(KindCommit, "e0", sampleGraph()); err != nil {
		t.Fatal(err)
	}
	got, ok, err = s.Load(KindCommit, "e0")
	if err != nil || !ok {
		t.Fatalf("加载失败: ok=%v err=%v", ok, err)
	}
	if got.Entries != nil {
		t.Errorf("没有入口包的图读出来应该是空，得到 %q", got.Entries)
	}
}

// TestLibEntriesRoundTrip 锁定「库入口包跟着快照一起存、一起读」，存法和入口包一样：
// 逐项、按顺序相等；没有的图读出来还是不填；两列互不串。
func TestLibEntriesRoundTrip(t *testing.T) {
	s := openTest(t)
	// 顺序故意不按字典序，还带着引号、中文和一条对不上任何节点的：库里只管原样保存，不解释
	lib := []string{"package:example.com/m/库 \"sdk\"", "package:not/in/graph", "package:example.com/m/a"}

	g := sampleGraph()
	g.Entries = []string{"package:example.com/m/a"}
	g.LibEntries = lib
	if err := s.Save(KindCommit, "l1", g); err != nil {
		t.Fatalf("存带库入口包的图失败: %v", err)
	}
	got, ok, err := s.Load(KindCommit, "l1")
	if err != nil || !ok {
		t.Fatalf("加载失败: ok=%v err=%v", ok, err)
	}
	if !reflect.DeepEqual(got.LibEntries, lib) {
		t.Errorf("库入口包读出来和写进去之前不相等（要逐项、按顺序相等）:\n 得到 %q\n 应为 %q", got.LibEntries, lib)
	}
	if !reflect.DeepEqual(got.Entries, g.Entries) {
		t.Errorf("入口包被库入口包串了: 得到 %q，应为 %q", got.Entries, g.Entries)
	}
	want := sampleGraph()
	want.Entries, want.LibEntries = g.Entries, lib
	sortGraph(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("整张图读出来和写进去之前不相等:\n 得到 %+v\n 应为 %+v", got, want)
	}

	// 只有库入口包、没有入口包：两列各存各的
	onlyLib := sampleGraph()
	onlyLib.LibEntries = []string{"package:example.com/m/a"}
	if err := s.Save(KindCommit, "l2", onlyLib); err != nil {
		t.Fatal(err)
	}
	got, ok, err = s.Load(KindCommit, "l2")
	if err != nil || !ok {
		t.Fatalf("加载失败: ok=%v err=%v", ok, err)
	}
	if got.Entries != nil || !reflect.DeepEqual(got.LibEntries, onlyLib.LibEntries) {
		t.Errorf("只有库入口包的图读串了: 入口包 %q（应为空），库入口包 %q", got.Entries, got.LibEntries)
	}

	// 都没有的图读出来都是空
	if err := s.Save(KindCommit, "l0", sampleGraph()); err != nil {
		t.Fatal(err)
	}
	got, ok, err = s.Load(KindCommit, "l0")
	if err != nil || !ok {
		t.Fatalf("加载失败: ok=%v err=%v", ok, err)
	}
	if got.Entries != nil || got.LibEntries != nil {
		t.Errorf("都没有的图读出来应该是空，得到入口包 %q、库入口包 %q", got.Entries, got.LibEntries)
	}
}

// TestTypeOnlyEdgesRoundTrip 锁定「同一对节点的值导入边和仅类型导入边各存各的」。
// TS 插件把只为了类型的导入记成单独一条边；以前边表的唯一键不带 type_only，第二条写不进去，
// 整个索引直接失败。存进去再读出来，每一条边、每一个字段都要和写进去之前相等，顺序固定。
func TestTypeOnlyEdgesRoundTrip(t *testing.T) {
	s := openTest(t)
	value := schema.Edge{From: "package:m/a", To: "package:m/b", Kind: schema.EdgeImports, Count: 3}
	typ := schema.Edge{From: "package:m/a", To: "package:m/b", Kind: schema.EdgeImports, Count: 2, TypeOnly: true}
	external := schema.Edge{From: "package:m/a", To: "package:vite", Kind: schema.EdgeImports, Count: 4}
	externalType := schema.Edge{From: "package:m/a", To: "package:vite", Kind: schema.EdgeImports, Count: 1, TypeOnly: true}
	// 值边排在仅类型的边前面，和插件产出的顺序一致
	want := []schema.Edge{value, typ, external, externalType}

	// 故意倒着写：读出来的顺序不能取决于写进去的顺序
	for _, order := range [][]schema.Edge{
		{externalType, external, typ, value},
		{value, typ, external, externalType},
	} {
		g := &schema.Graph{Lang: "ts", Root: "/repo", Module: "m", Edges: order}
		if err := s.Save(KindCommit, "ts1", g); err != nil {
			t.Fatalf("存同一对节点两条导入边的图失败: %v", err)
		}
		got, ok, err := s.Load(KindCommit, "ts1")
		if err != nil || !ok {
			t.Fatalf("加载失败: ok=%v err=%v", ok, err)
		}
		if !reflect.DeepEqual(got.Edges, want) {
			t.Errorf("边读出来和写进去之前不相等:\n 得到 %+v\n 应为 %+v", got.Edges, want)
		}
	}
}

// TestValueOnlyEdgesLoadAsBefore 锁定「没有仅类型边的图，读出来和改前逐字节一样」：
// 顺序还是按起点、终点、边种类排，每条边的字段不变，JSON 里不出现 typeOnly。
func TestValueOnlyEdgesLoadAsBefore(t *testing.T) {
	s := openTest(t)
	g := &schema.Graph{Lang: "go", Root: "/repo", Edges: []schema.Edge{
		{From: "package:a", To: "package:c", Kind: schema.EdgeImports, Count: 1},
		{From: "package:a", To: "package:b", Kind: schema.EdgeReferences, Count: 2},
		{From: "package:a", To: "package:b", Kind: schema.EdgeCalls, Count: 5},
		{From: "package:a", To: "package:b", Kind: schema.EdgeContains, Count: 1},
	}}
	if err := s.Save(KindWorktree, "w1", g); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Load(KindWorktree, "w1")
	if err != nil || !ok {
		t.Fatalf("加载失败: ok=%v err=%v", ok, err)
	}
	want := []schema.Edge{
		{From: "package:a", To: "package:b", Kind: schema.EdgeCalls, Count: 5},
		{From: "package:a", To: "package:b", Kind: schema.EdgeContains, Count: 1},
		{From: "package:a", To: "package:b", Kind: schema.EdgeReferences, Count: 2},
		{From: "package:a", To: "package:c", Kind: schema.EdgeImports, Count: 1},
	}
	if !reflect.DeepEqual(got.Edges, want) {
		t.Errorf("边的顺序或内容和改前不一样:\n 得到 %+v\n 应为 %+v", got.Edges, want)
	}
	b, err := json.Marshal(got.Edges)
	if err != nil {
		t.Fatal(err)
	}
	// 种类按字符串排：calls 排在 contains 前面
	const wantJSON = `[{"from":"package:a","to":"package:b","kind":"calls","count":5},` +
		`{"from":"package:a","to":"package:b","kind":"contains","count":1},` +
		`{"from":"package:a","to":"package:b","kind":"references","count":2},` +
		`{"from":"package:a","to":"package:c","kind":"imports","count":1}]`
	if string(b) != wantJSON {
		t.Errorf("边的 JSON 和改前不逐字节一样:\n 得到 %s\n 应为 %s", b, wantJSON)
	}
}

// TestSchema4Rebuilds 更早的表结构的库一打开就整库重建：4 的边表还没有 type_only 一列，
// 快照表也没有 entries。旧边表的唯一键存不下两条导入边，留着它没有意义，重建后重新生成。
func TestSchema4Rebuilds(t *testing.T) {
	p := filepath.Join(t.TempDir(), "test.db")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE snapshots (id INTEGER PRIMARY KEY, kind TEXT NOT NULL, key TEXT NOT NULL, rules INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE edges (snapshot_id INTEGER NOT NULL, from_id TEXT NOT NULL, to_id TEXT NOT NULL,` +
			` kind TEXT NOT NULL, count INTEGER NOT NULL, PRIMARY KEY (snapshot_id, from_id, to_id, kind))`,
		`INSERT INTO snapshots(kind, key) VALUES('commit', 'abc123')`,
		`INSERT INTO edges VALUES(1, 'package:a', 'package:b', 'imports', 3)`,
		`PRAGMA user_version=4`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("造上一版结构的库失败: %v", err)
		}
	}
	db.Close()

	s, err := openPath(p, "go")
	if err != nil {
		t.Fatalf("打开上一版结构的库失败: %v", err)
	}
	defer s.Close()
	var edges, column, version, meta int
	if err := s.db.QueryRow(`SELECT count(*) FROM edges`).Scan(&edges); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM pragma_table_info('edges') WHERE name='type_only'`).Scan(&column); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM pragma_table_info('snapshots') WHERE name IN ('rules','entries','lib_entries')`).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if edges != 0 || column != 1 || meta != 3 || version != schemaVersion {
		t.Errorf("应该重建成新表: 旧边行数 %d（应为 0），边表有 type_only 列 %d（应为 1），快照表有 rules、entries、lib_entries 列 %d（应为 3），表结构版本 %d（应为 %d）",
			edges, column, meta, version, schemaVersion)
	}
	// 重建成的新表存得下同一对节点的两条导入边
	g := &schema.Graph{Edges: []schema.Edge{
		{From: "package:a", To: "package:b", Kind: schema.EdgeImports, Count: 3},
		{From: "package:a", To: "package:b", Kind: schema.EdgeImports, Count: 1, TypeOnly: true},
	}}
	if err := s.Save(KindCommit, "abc123", g); err != nil {
		t.Fatalf("重建后的库存两条导入边失败: %v", err)
	}
	if got, ok, _ := s.Load(KindCommit, "abc123"); !ok || !reflect.DeepEqual(got.Edges, g.Edges) {
		t.Errorf("重建后的库读回来的边不对: ok=%v 得到 %+v", ok, got)
	}
}

// TestOverwrite 同一个键再存一次，必须是整份替换而不是追加。
func TestOverwrite(t *testing.T) {
	s := openTest(t)

	first := sampleGraph()
	if err := s.Save(KindCommit, "abc123", first); err != nil {
		t.Fatal(err)
	}

	second := sampleGraph()
	second.Nodes = second.Nodes[:1]
	second.Edges = nil
	if err := s.Save(KindCommit, "abc123", second); err != nil {
		t.Fatal(err)
	}

	got, ok, err := s.Load(KindCommit, "abc123")
	if err != nil || !ok {
		t.Fatalf("加载失败: ok=%v err=%v", ok, err)
	}
	if len(got.Nodes) != 1 || len(got.Edges) != 0 {
		t.Errorf("覆盖后应为 1 节点 0 边，得到 %d 节点 %d 边", len(got.Nodes), len(got.Edges))
	}

	n, err := s.Count()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("同键覆盖后应只有 1 个快照，得到 %d", n)
	}
}

// TestKeepPrunes 保证旧快照会被清掉，库不会无限长大。
func TestKeepPrunes(t *testing.T) {
	s := openTest(t)
	for _, key := range []string{"c1", "c2", "c3", "c4", "c5"} {
		if err := s.Save(KindCommit, key, sampleGraph()); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Keep(3); err != nil {
		t.Fatal(err)
	}
	n, err := s.Count()
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("保留 3 个后应有 3 个快照，得到 %d", n)
	}

	// 最早的两个应该已经没了
	for _, gone := range []string{"c1", "c2"} {
		if _, ok, _ := s.Load(KindCommit, gone); ok {
			t.Errorf("快照 %s 应该被清掉", gone)
		}
	}
}

// TestKeepStagedSeparate 暂存区的快照单算一类、单占保留数：
// 每 git add 一次就是新的一份，放进工作区那一类的话会把工作区的快照挤出去，页面一刷新又得重新索引。
func TestKeepStagedSeparately(t *testing.T) {
	s := openTest(t)
	for _, key := range []string{"w1", "w2"} {
		if err := s.Save(KindWorktree, key, sampleGraph()); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"s1", "s2", "s3"} {
		if err := s.Save(KindStaged, key, sampleGraph()); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.KeepN(8, 2); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"w1", "w2"} {
		if _, ok, _ := s.Load(KindWorktree, key); !ok {
			t.Errorf("工作区快照 %s 不该被暂存区快照挤掉", key)
		}
	}
	if _, ok, _ := s.Load(KindStaged, "s1"); ok {
		t.Error("暂存区快照只保留最近 2 个，最早的那个应该被清掉")
	}
	for _, key := range []string{"s2", "s3"} {
		if _, ok, _ := s.Load(KindStaged, key); !ok {
			t.Errorf("暂存区快照 %s 应该还在", key)
		}
	}
	if n, err := s.Count(); err != nil || n != 4 {
		t.Errorf("库里应该剩 2 份工作区加 2 份暂存区快照: n=%d err=%v", n, err)
	}
}

// TestAttrsJSON 是属性包的编解码契约：内核不解释，但要能原样往返。
func TestAttrsJSON(t *testing.T) {
	src := map[string]string{"go:tag": `json:"a,b"`, "note": "中文"}
	b, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	var dst map[string]string
	if err := json.Unmarshal(b, &dst); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(src, dst) {
		t.Errorf("属性往返不一致: %v vs %v", src, dst)
	}
}

// TestRulesIsolate 锁定「规则版本不同的快照互不可见」。插件改了规则以后，同一个键下
// 旧版本的快照必须读不到，否则拿旧图去比新图，满屏都是假改动。
// 直接用 openPath 打开，不经过 Open：这里要看两版并存时各读各的，删旧快照另有一条测试。
func TestRulesIsolate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "test.db")
	open := func(rules int) *Store {
		t.Helper()
		s, err := openPath(p, "go")
		if err != nil {
			t.Fatalf("打开测试库失败: %v", err)
		}
		s.rules = rules
		t.Cleanup(func() { s.Close() })
		return s
	}

	old := open(0)
	if err := old.Save(KindCommit, "abc123", sampleGraph()); err != nil {
		t.Fatal(err)
	}

	// 规则升到 1：同一个键下，旧版的快照读不到
	cur := open(1)
	if g, ok, _ := cur.Load(KindCommit, "abc123"); ok {
		t.Fatalf("规则 0 的快照不该被规则 1 读到，读到了 %d 个节点", len(g.Nodes))
	}
	second := sampleGraph()
	second.Nodes = second.Nodes[:1]
	second.Edges = nil
	if err := cur.Save(KindCommit, "abc123", second); err != nil {
		t.Fatal(err)
	}
	g, ok, err := cur.Load(KindCommit, "abc123")
	if err != nil || !ok {
		t.Fatalf("规则 1 存了以后应该能读到: ok=%v err=%v", ok, err)
	}
	if len(g.Nodes) != 1 {
		t.Errorf("规则 1 读到的应该是自己存的那份（1 个节点），得到 %d 个", len(g.Nodes))
	}

	// 还在用旧版规则的进程各读各的：读到的仍是它自己那份（3 个节点）
	g, ok, err = old.Load(KindCommit, "abc123")
	if err != nil || !ok || len(g.Nodes) != 3 {
		t.Errorf("规则 0 应该还能读到自己的快照: ok=%v err=%v 图=%+v", ok, err, g)
	}
	if n, err := cur.Count(); err != nil || n != 2 {
		t.Errorf("两版并存时库里应该有 2 份快照: n=%d err=%v", n, err)
	}
}

// TestOpenPrunesOlder 打开库时删掉比当前规则版本旧的快照，节点和边跟着级联删除。
// 比当前新的不动：那可能是更新版本的服务写进同一个库的。
func TestOpenPrunesOlder(t *testing.T) {
	t.Setenv("FATHOM_CACHE_DIR", t.TempDir())
	root := "/repo/prune"
	p, err := dbPath(root, "go")
	if err != nil {
		t.Fatal(err)
	}
	for v, key := range map[int]string{0: "c0", 1: "c1", 3: "c3"} {
		// 存的时候不走 Open：Open 会顺手删旧的，这里要先把三版都放进去
		s, err := openPath(p, "go")
		if err != nil {
			t.Fatalf("打开测试库失败: %v", err)
		}
		s.rules = v
		err = s.Save(KindCommit, key, sampleGraph())
		s.Close()
		if err != nil {
			t.Fatalf("存规则 %d 的快照失败: %v", v, err)
		}
	}

	s, err := Open(root, "go", 2)
	if err != nil {
		t.Fatalf("用规则 2 打开失败: %v", err)
	}
	defer s.Close()
	for _, key := range []string{"c0", "c1", "c3"} {
		if _, ok, _ := s.Load(KindCommit, key); ok {
			t.Errorf("规则 2 不该读到快照 %s", key)
		}
	}
	if n, err := s.Count(); err != nil || n != 1 {
		t.Errorf("规则 0 和 1 的快照应该被删掉，库里只剩规则 3 的那一份: n=%d err=%v", n, err)
	}
	var nodes, edges int
	if err := s.db.QueryRow(`SELECT count(*) FROM nodes`).Scan(&nodes); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM edges`).Scan(&edges); err != nil {
		t.Fatal(err)
	}
	want := sampleGraph()
	if nodes != len(want.Nodes) || edges != len(want.Edges) {
		t.Errorf("快照删掉后节点和边应该跟着删: 节点 %d（应为 %d） 边 %d（应为 %d）",
			nodes, len(want.Nodes), edges, len(want.Edges))
	}
}

// TestOldSchemaRebuilds 旧表结构的库一打开就整库重建。这次给快照加了规则版本一列，
// 升级前生成的缓存没有这一列：不能读成 0，那样旧图会被当成「规则 0 生成的」接着用。
func TestOldSchemaRebuilds(t *testing.T) {
	p := filepath.Join(t.TempDir(), "test.db")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE snapshots (id INTEGER PRIMARY KEY, kind TEXT NOT NULL, key TEXT NOT NULL)`,
		`INSERT INTO snapshots(kind, key) VALUES('commit', 'abc123')`,
		`PRAGMA user_version=3`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("造旧结构的库失败: %v", err)
		}
	}
	db.Close()

	s, err := openPath(p, "go")
	if err != nil {
		t.Fatalf("打开旧结构的库失败: %v", err)
	}
	defer s.Close()
	if n, err := s.Count(); err != nil || n != 0 {
		t.Errorf("旧结构里的快照应该被清掉: n=%d err=%v", n, err)
	}
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Errorf("表结构版本应该写成 %d: 得到 %d, err=%v", schemaVersion, version, err)
	}
}

// TestSnapshotsAt 是 cache list 读的那一份：数得清两类快照，也列得出规则版本。
// 它只读：旧结构的库列一遍之后必须原样还在，不能被顺手重建；读不出规则版本时只报数量。
func TestSnapshotsAt(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "go.db")
	isEmpty := func(s SnapshotStat) bool { return s.Commit == 0 && s.Worktree == 0 && len(s.Rules) == 0 }
	if got := SnapshotsAt(filepath.Join(dir, "missing.db")); !isEmpty(got) {
		t.Errorf("库文件不存在时应该全是零值，得到 %+v", got)
	}

	seed := func(rules int, saves ...[2]string) {
		t.Helper()
		s, err := openPath(p, "go")
		if err != nil {
			t.Fatalf("打开测试库失败: %v", err)
		}
		s.rules = rules
		for _, k := range saves {
			if err := s.Save(k[0], k[1], sampleGraph()); err != nil {
				t.Fatal(err)
			}
		}
		s.Close()
	}
	// 两个版本的快照并存：规则升过之后，旧版本的服务还在往同一个库里写
	seed(5, [2]string{KindCommit, "c3"})
	seed(2, [2]string{KindCommit, "c1"}, [2]string{KindCommit, "c2"}, [2]string{KindWorktree, "w1"}, [2]string{KindStaged, "s1"})

	want := SnapshotStat{Commit: 3, Worktree: 1, Staged: 1, Rules: []int{2, 5}}
	if got := SnapshotsAt(p); !reflect.DeepEqual(got, want) {
		t.Errorf("cache list 读到的概况不对:\n 得到 %+v\n 应为 %+v", got, want)
	}

	// 旧结构的库：没有规则版本这一列，只报数量；库本身不会被被动
	old := filepath.Join(dir, "old.db")
	db, err := sql.Open("sqlite", old)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE snapshots (id INTEGER PRIMARY KEY, kind TEXT NOT NULL, key TEXT NOT NULL)`,
		`INSERT INTO snapshots(kind, key) VALUES('commit', 'abc123')`,
		`PRAGMA user_version=3`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("造旧结构的库失败: %v", err)
		}
	}
	db.Close()
	if got, want := SnapshotsAt(old), (SnapshotStat{Commit: 1}); !reflect.DeepEqual(got, want) {
		t.Errorf("旧结构的库应该只报数量、不报规则版本:\n 得到 %+v\n 应为 %+v", got, want)
	}
	db, err = sql.Open("sqlite", old)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var rows, version int
	if err := db.QueryRow(`SELECT count(*) FROM snapshots`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if rows != 1 || version != 3 {
		t.Errorf("cache list 不该动旧结构的库: 快照行数 %d（应为 1），表结构版本 %d（应为 3）", rows, version)
	}
}
