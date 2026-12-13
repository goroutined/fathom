package index

import (
	"context"
	"testing"

	"github.com/goroutined/fathom/schema"
)

// plainSource 是只实现了 Source 的插件：没有报规则版本。
type plainSource struct{}

func (plainSource) Index(context.Context, string) (*schema.Graph, error) { return &schema.Graph{}, nil }
func (plainSource) Lang() string                                         { return "x" }

// versionedSource 在 Source 之外多报一个规则版本。
type versionedSource struct {
	plainSource
	version int
}

func (s versionedSource) RuleVersion() int { return s.version }

// 插件没报规则版本时按 0 算：现在的插件一行不改也能用，旧缓存照常命中。
func TestRuleVersionDefaultsToZero(t *testing.T) {
	if got := RuleVersion(plainSource{}); got != 0 {
		t.Errorf("没实现 RuleVersioned 的插件应该按 0 算，得到 %d", got)
	}
}

func TestRuleVersionReadsFromPlugin(t *testing.T) {
	// 登记表里放的是插件实例，值和指针都可能遇到，两种都要读得到
	for _, src := range []Source{versionedSource{version: 3}, &versionedSource{version: 4}} {
		want := src.(RuleVersioned).RuleVersion()
		if got := RuleVersion(src); got != want {
			t.Errorf("%T：应该读到插件报的 %d，得到 %d", src, want, got)
		}
	}
}
