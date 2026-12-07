package annotate

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// SplitKey 是一个自定义分组在标注里的键：名字前面加 #。
//
// 目录模块的键是目录路径，自动拆出来的片是「目录#编号」；自定义分组没有目录，就是「#名字」。
// 三种键不会撞：目录路径不会以 # 开头。
func SplitKey(name string) string { return "#" + name }

// IsSplitKey 判断一个模块的键是不是自定义分组。
func IsSplitKey(key string) bool { return strings.HasPrefix(key, "#") && len(key) > 1 }

// SplitNameOf 从自定义分组的键里取出名字；不是自定义分组的键返回空串。
func SplitNameOf(key string) string {
	if !IsSplitKey(key) {
		return ""
	}
	return key[1:]
}

// CheckSplitName 检查自定义分组的名字。名字会进模块路径、地址和 YAML 的键，所以不能带路径分隔符，
// 也不能带 #（那是自动拆分和自定义分组用的记号）。
func CheckSplitName(name string) error {
	if name == "" {
		return fmt.Errorf("分组的名字不能为空")
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("分组的名字前后不能带空格")
	}
	if strings.ContainsAny(name, "/#") {
		return fmt.Errorf("分组的名字里不能有 / 和 #：%q", name)
	}
	return nil
}

// AddSplitPackage 把一个包加进自定义分组；这个分组还没有，就等于新建它。
func AddSplitPackage(repo, name, pkg string) error {
	if err := CheckSplitName(name); err != nil {
		return err
	}
	pkg = strings.TrimSpace(pkg)
	if pkg == "" {
		return fmt.Errorf("没有说要加哪个包")
	}
	return editRepo(repo, func(root *yaml.Node) bool {
		seq := sequenceValue(mappingValue(root, "splits"), name)
		if seqIndexOf(seq, pkg) >= 0 {
			return false
		}
		seq.Content = append(seq.Content, valueNode(pkg, 0))
		return true
	})
}

// RemoveSplitPackage 把一个包从自定义分组里移走。
// 移走的是最后一个包时，连分组一起删掉：没有包的分组画不到图上，留着只是一个空壳。
// pkg 不在这个分组里时什么都不做。
func RemoveSplitPackage(repo, name, pkg string) error {
	return editSplit(repo, name, func(root *yaml.Node, splits *yaml.Node, i int) bool {
		seq := splits.Content[i+1]
		if seq.Kind != yaml.SequenceNode {
			return false
		}
		j := seqIndexOf(seq, pkg)
		if j < 0 {
			return false
		}
		seq.Content = append(seq.Content[:j], seq.Content[j+1:]...)
		if len(seq.Content) == 0 {
			dropSplit(root, name)
		}
		return true
	})
}

// DeleteSplit 删掉一个自定义分组，连同它的职责和备注。包回到自动拆分的结果里。
func DeleteSplit(repo, name string) error {
	return editSplit(repo, name, func(root *yaml.Node, _ *yaml.Node, _ int) bool {
		return dropSplit(root, name)
	})
}

// RenameSplit 给自定义分组改名。
//
// 名字是身份的一部分（模块路径是 #名字），所以改名要连着改三处：splits 里的键、
// 仓库级 groups 里它的职责和备注、用户级 groups 里的个人备注。注释跟着键走。
// 新名字已经被占用时报错，不动文件。
func RenameSplit(repo, old, new string) error {
	if err := CheckSplitName(new); err != nil {
		return err
	}
	if old == new {
		return nil
	}
	var dup bool
	err := editSplit(repo, old, func(root *yaml.Node, splits *yaml.Node, i int) bool {
		if indexOf(splits, new) >= 0 {
			dup = true
			return false
		}
		renameKey(splits, i, new)
		if groups, ok := mappingAt(root, "groups"); ok {
			if gi := indexOf(groups, SplitKey(old)); gi >= 0 {
				renameKey(groups, gi, SplitKey(new))
			}
		}
		return true
	})
	if err != nil {
		return err
	}
	if dup {
		return fmt.Errorf("已经有叫「%s」的自定义分组了", new)
	}
	// 个人备注里写给它的，跟着一起改；没写过就不动那个文件
	return editUser(repo, func(root *yaml.Node) bool {
		groups, ok := mappingAt(root, "groups")
		if !ok {
			return false
		}
		gi := indexOf(groups, SplitKey(old))
		if gi < 0 {
			return false
		}
		renameKey(groups, gi, SplitKey(new))
		return true
	})
}

// editSplit 在仓库级的标注文件里找到这个分组再改它。找不到时报错，不动文件。
func editSplit(repo, name string, edit func(root, splits *yaml.Node, i int) bool) error {
	var notFound bool
	err := editRepo(repo, func(root *yaml.Node) bool {
		splits, ok := mappingAt(root, "splits")
		if !ok {
			notFound = true
			return false
		}
		i := indexOf(splits, name)
		if i < 0 {
			notFound = true
			return false
		}
		return edit(root, splits, i)
	})
	if err != nil {
		return err
	}
	if notFound {
		return fmt.Errorf("没有叫「%s」的自定义分组", name)
	}
	return nil
}

// dropSplit 从 splits 里删掉这个分组，连同它在 groups 里的职责和备注。
// 哪一层映射被删空了，就把那一层的键也删掉，不留 splits: {} 这样的空壳。
// 返回是否真的删了东西。
func dropSplit(root *yaml.Node, name string) bool {
	splits, ok := mappingAt(root, "splits")
	if !ok || indexOf(splits, name) < 0 {
		return false
	}
	removeKey(splits, name)
	if len(splits.Content) == 0 {
		removeKey(root, "splits")
	}
	if groups, ok := mappingAt(root, "groups"); ok {
		removeKey(groups, SplitKey(name))
		if len(groups.Content) == 0 {
			removeKey(root, "groups")
		}
	}
	return true
}

// renameKey 换一个键的名字。键上挂的注释（这一项是干什么的）跟着新键走。
func renameKey(m *yaml.Node, i int, name string) {
	old := m.Content[i]
	n := keyNode(name)
	n.HeadComment, n.LineComment, n.FootComment = old.HeadComment, old.LineComment, old.FootComment
	m.Content[i] = n
}

// sequenceValue 取映射里 key 对应的子序列，没有就建一个。
// 手写时留下了空值（「键后面什么都没写」），换成空序列。
func sequenceValue(m *yaml.Node, key string) *yaml.Node {
	if i := indexOf(m, key); i >= 0 {
		if m.Content[i+1].Kind != yaml.SequenceNode {
			m.Content[i+1] = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		}
		return m.Content[i+1]
	}
	empty := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	m.Content = append(m.Content, keyNode(key), empty)
	return m.Content[len(m.Content)-1]
}

// seqIndexOf 在序列里找一个字符串，返回下标；没有返回 -1。
func seqIndexOf(seq *yaml.Node, value string) int {
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return -1
	}
	for i, n := range seq.Content {
		if n.Kind == yaml.ScalarNode && n.Value == value {
			return i
		}
	}
	return -1
}
