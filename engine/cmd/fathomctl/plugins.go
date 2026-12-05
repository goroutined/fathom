package main

// 插件登记处。命令行是唯一同时认识内核和所有插件的地方，所以登记表放在这里：
// 内核不 import 任何插件，插件也不 import 内核，编译器守着这条线。
//
// 登记的是工厂而不是实例：以后 TS 插件是常驻进程，工厂返回的就是进程壳，这里不用改。

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/goroutined/fathom/engine/internal/annotate"
	"github.com/goroutined/fathom/engine/internal/index"
	"github.com/goroutined/fathom/engine/internal/snapshot"
	"github.com/goroutined/fathom/plugins/go"
	"github.com/goroutined/fathom/plugins/java"
	"github.com/goroutined/fathom/plugins/ts"
	"github.com/goroutined/fathom/schema"
)

var registry = map[string]func() index.Source{
	"go":   func() index.Source { return goplugin.New() },
	"java": func() index.Source { return javaplugin.New() },
	"ts":   func() index.Source { return tsplugin.New() },
}

// detector 是插件可选提供的能力：看一眼仓库根目录，说「这个归我管」。
type detector interface{ Match(root string) bool }

// timingPlugin 是插件可选提供的诊断能力：-profile 用。目前只有 Go 插件有。
type timingPlugin interface {
	IndexWithTiming(ctx context.Context, root string) (*schema.Graph, goplugin.Timing, error)
}

// pickPlugin 给仓库挑插件：配置里写了具体语言就听配置，
// 写的是 auto 或者没写，就让每个插件自己认领。页面上选什么都会写进配置，所以没有第二种入口。
func pickPlugin(root string) (index.Source, error) {
	if lang := annotate.ConfigLang(root); lang != "" && lang != "auto" {
		f, ok := registry[lang]
		if !ok {
			return nil, fmt.Errorf("配置 .fathom/config.yaml 里的 lang: %s 没有对应插件（现有：%s）", lang, strings.Join(registered(), "、"))
		}
		return f(), nil
	}
	lang, err := index.Detect(root, candidates())
	if err != nil {
		return nil, err
	}
	return registry[lang](), nil
}

// candidates 把登记表里能认领仓库的插件列出来，交给内核的 Detect 去问。
func candidates() []index.Candidate {
	var cs []index.Candidate
	for lang, f := range registry {
		if d, ok := f().(detector); ok {
			cs = append(cs, index.Candidate{Lang: lang, Match: d.Match})
		}
	}
	return cs
}

// pickPluginAuto 不管配置，只按自动认领。页面要显示「自动识别 → go」，
// 配置里写了别的语言时也得能算出来，所以单独给一个。
func pickPluginAuto(root string) (index.Source, error) {
	lang, err := index.Detect(root, candidates())
	if err != nil {
		return nil, err
	}
	return registry[lang](), nil
}

func registered() []string {
	out := make([]string, 0, len(registry))
	for lang := range registry {
		out = append(out, lang)
	}
	sort.Strings(out)
	return out
}

// newLoader 给 CLI 用：一次性挑好插件，建一个加载器。
func newLoader(root string) (*snapshot.Loader, index.Source, error) {
	src, err := pickPlugin(root)
	if err != nil {
		return nil, nil, err
	}
	return snapshot.New(src), src, nil
}
