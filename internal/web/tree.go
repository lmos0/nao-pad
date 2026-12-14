package web

import (
	"sort"
	"strings"

	"nao-pad/internal/note"
)

// TreeNode represents a folder, a note, or both when a note path also has
// nested child notes (for example, "trabalho" and "trabalho/roadmap").
type TreeNode struct {
	Name     string
	FullPath string
	Note     *note.Summary
	Children []*TreeNode
	Open     bool
}

// BuildNoteTree turns a flat list of note summaries into a hierarchical tree
// grouped by path segments without mutating the input slice.
func BuildNoteTree(summaries []note.Summary, currentPath string) []*TreeNode {
	root := &TreeNode{}

	for i := range summaries {
		insertSummaryIntoTree(root, summaries[i])
	}

	sortAndExpand(root, currentPath)
	return root.Children
}

func insertSummaryIntoTree(root *TreeNode, summary note.Summary) {
	segments := summary.Path.Segments()
	current := root
	prefix := make([]string, 0, len(segments))

	for idx, segment := range segments {
		prefix = append(prefix, segment)
		child := findOrCreateChild(current, segment, strings.Join(prefix, "/"))
		if idx == len(segments)-1 {
			summaryCopy := summary
			child.Note = &summaryCopy
		}
		current = child
	}
}

func findOrCreateChild(parent *TreeNode, name, fullPath string) *TreeNode {
	for _, existing := range parent.Children {
		if existing.Name == name {
			return existing
		}
	}
	child := &TreeNode{
		Name:     name,
		FullPath: fullPath,
	}
	parent.Children = append(parent.Children, child)
	return child
}

func sortAndExpand(node *TreeNode, currentPath string) {
	sort.Slice(node.Children, func(i, j int) bool {
		left, right := node.Children[i], node.Children[j]
		leftIsFolder := len(left.Children) > 0
		rightIsFolder := len(right.Children) > 0
		if leftIsFolder != rightIsFolder {
			return leftIsFolder
		}
		return strings.ToLower(left.Name) < strings.ToLower(right.Name)
	})

	for _, child := range node.Children {
		if len(child.Children) == 0 {
			continue
		}
		if currentPath == child.FullPath || strings.HasPrefix(currentPath, child.FullPath+"/") {
			child.Open = true
		}
		sortAndExpand(child, currentPath)
	}
}
