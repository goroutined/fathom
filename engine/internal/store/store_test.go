package store

import (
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
