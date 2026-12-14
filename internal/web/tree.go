package web

import (
	"sort"
	"strings"

	"nao-pad/internal/db"
)

// TreeNode represents either a folder, a note, or both when a note path also
// has nested child notes (e.g. "trabalho" and "trabalho/roadmap").
type TreeNode struct {
	Name     string
	FullPath string
	Note     *db.NoteSummary
	Children []*TreeNode
	Open     bool
}

// BuildNoteTree turns a flat list of notes into a hierarchical tree grouped by
// path segments. Folders along currentPath are expanded by default.
func BuildNoteTree(notes []db.NoteSummary, currentPath string) []*TreeNode {
	root := &TreeNode{}

	for i := range notes {
		n := notes[i]
		segs := strings.Split(n.Path, "/")
		curr := root
		var prefix []string
		for idx, seg := range segs {
			prefix = append(prefix, seg)
			full := strings.Join(prefix, "/")
			child := findChild(curr.Children, seg)
			if child == nil {
				child = &TreeNode{
					Name:     seg,
					FullPath: full,
				}
				curr.Children = append(curr.Children, child)
			}
			if idx == len(segs)-1 {
				noteCopy := n
				child.Note = &noteCopy
			}
			curr = child
		}
	}

	sortAndExpand(root, currentPath)
	return root.Children
}

func findChild(children []*TreeNode, name string) *TreeNode {
	for _, c := range children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func sortAndExpand(node *TreeNode, currentPath string) {
	sort.Slice(node.Children, func(i, j int) bool {
		a, b := node.Children[i], node.Children[j]
		aFolder := len(a.Children) > 0
		bFolder := len(b.Children) > 0
		if aFolder != bFolder {
			return aFolder
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})

	for _, c := range node.Children {
		if len(c.Children) > 0 {
			if currentPath == c.FullPath || strings.HasPrefix(currentPath, c.FullPath+"/") {
				c.Open = true
			}
			sortAndExpand(c, currentPath)
		}
	}
}
