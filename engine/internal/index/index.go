// Package index 负责把一个仓库变成 schema.Graph。
//
// M0 只有一次性的全量索引；增量调度、快照管理在后续里程碑里加。
package index

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/goroutined/fathom/schema"
)

// Source 是一个语言插件必须提供的能力。
//
// 插件只需要实现这一个方法，不需要知道内核的存在。
type Source interface {
	// Index 解析 root 下的仓库并返回整张图。
	Index(ctx context.Context, root string) (*schema.Graph, error)
	// Lang 返回语言名，比如 "go"。快照库按语言分文件，一个仓库可以同时有两种语言的索引。
	Lang() string
}

// RuleVersioned 是插件可选提供的能力：报自己的规则版本。
//
// 规则指会改变「同一个仓库索引出什么图」的处理方式：哪些目录跳过、测试代码怎么算、
// 导入和引用怎么解析。规则变了就把版本号加一：快照库只认同一个版本下生成的快照，
// 旧缓存会自动作废、重新生成，用户不用清缓存。只是修问题、改性能而没有改产出的，不用动。
// 插件不用 import 这个包，给自己的插件类型加上同名方法就算实现了。
type RuleVersioned interface {
	// RuleVersion 返回规则版本。
	RuleVersion() int
}

// RuleVersion 返回插件的规则版本。插件没有实现 RuleVersioned 时按 0 算，行为和以前一样。
func RuleVersion(src Source) int {
	if v, ok := src.(RuleVersioned); ok {
		return v.RuleVersion()
	}
	return 0
}

// Build 用指定的语言插件索引 root。
func Build(ctx context.Context, src Source, root string) (*schema.Graph, error) {
	if src == nil {
		return nil, fmt.Errorf("未指定语言插件")
	}
	g, err := src.Index(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("索引失败: %w", err)
	}
	return g, nil
}

// Candidate 是一个能认领仓库的语言：名字加上「这个仓库是不是我的」的判断。
// 判断由插件给，内核不知道 go.mod 是什么。
type Candidate struct {
	Lang  string
	Match func(root string) bool
}

// Detect 按仓库根目录认语言：让每个候选自己看。恰好一个认领就是它；
// 没人认领或者好几个都认领（monorepo），都报错，让人在 .fathom/config.yaml 里写 lang。
// 候选按语言名排序，报错里的顺序才稳定。
func Detect(root string, cs []Candidate) (string, error) {
	sorted := append([]Candidate(nil), cs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Lang < sorted[j].Lang })
	var hits []string
	for _, c := range sorted {
		if c.Match != nil && c.Match(root) {
			hits = append(hits, c.Lang)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return "", fmt.Errorf("认不出这个仓库是什么语言：根目录没有已支持的清单文件；可以在 .fathom/config.yaml 里写 lang 指定（现有插件：%s）", strings.Join(langs(sorted), "、"))
	}
	return "", fmt.Errorf("仓库里有多个语言都能认领（%s），在 .fathom/config.yaml 里写 lang 指定一个", strings.Join(hits, "、"))
}

func langs(cs []Candidate) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Lang)
	}
	return out
}
