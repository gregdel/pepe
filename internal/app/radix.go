package app

import (
	"log"
	"sort"
)

// RadixNode represents a node in the compressed radix tree
type RadixNode struct {
	Label        string       // Edge label (string segment from parent to this node)
	IsTerminal   bool         // True if this node represents a complete string
	FullString   string       // The complete string if terminal
	Media        *MediaItem   // App-owned media identity for listing terminals
	SubtreeCount int          // Total number of terminal strings in subtree
	Children     []*RadixNode // Ordered by descending subtree count
}

// RadixTree is a static, compressed radix tree optimized for arrow-navigation
type RadixTree struct {
	root *RadixNode
}

// buildNode is internal helper for building the uncompressed trie
type buildNode struct {
	children   map[rune]*buildNode
	terminal   bool
	fullString string
}

// NewRadixTree constructs a compressed radix tree from a set of strings.
func NewRadixTree(strings []string) *RadixTree {
	tree := unsortedRadixTree(strings)
	orderChildren(tree.root)
	return tree
}

// Listings add empty-edge leaves before ordering the tree.
func unsortedRadixTree(strings []string) *RadixTree {
	trie := buildUncompressedTrie(deduplicateStrings(strings))
	root := &RadixNode{Children: make([]*RadixNode, 0, len(trie.children))}
	for char, child := range trie.children {
		root.Children = append(root.Children, compressNode(child, string(char)))
	}
	computeSubtreeCounts(root)
	return &RadixTree{root: root}
}

// deduplicateStrings removes duplicates and empty strings
func deduplicateStrings(strings []string) []string {
	seen := make(map[string]bool, len(strings))
	result := make([]string, 0, len(strings))

	for _, s := range strings {
		if s != "" && !seen[s] {
			seen[s] = true
			result = append(result, s)
		}
	}

	return result
}

// buildUncompressedTrie creates an uncompressed trie from strings
func buildUncompressedTrie(strings []string) *buildNode {
	root := &buildNode{}

	for _, s := range strings {
		node := root
		for _, char := range s {
			if node.children == nil {
				node.children = make(map[rune]*buildNode)
			}
			if node.children[char] == nil {
				node.children[char] = &buildNode{}
			}
			node = node.children[char]
		}
		node.terminal = true
		node.fullString = s
	}

	return root
}

// compressNode recursively compresses a trie node into a radix node
func compressNode(node *buildNode, label string) *RadixNode {
	for len(node.children) == 1 && !node.terminal {
		for char, child := range node.children {
			label += string(char)
			node = child
		}
	}

	radixNode := &RadixNode{
		Label:      label,
		IsTerminal: node.terminal,
		FullString: node.fullString,
		Children:   make([]*RadixNode, 0, len(node.children)),
	}
	for char, child := range node.children {
		radixNode.Children = append(radixNode.Children, compressNode(child, string(char)))
	}

	return radixNode
}

// computeSubtreeCounts computes subtree leaf counts for all nodes
func computeSubtreeCounts(node *RadixNode) int {
	if node == nil {
		return 0
	}

	count := 0
	if node.IsTerminal {
		count = 1
	}

	for _, child := range node.Children {
		count += computeSubtreeCounts(child)
	}

	node.SubtreeCount = count

	// Validation: non-terminal nodes with SubtreeCount=1 should not exist after compression
	if !node.IsTerminal && node.SubtreeCount == 1 && len(node.Children) > 0 {
		log.Printf("WARNING: Non-terminal node with SubtreeCount=1 detected (Label: %q). This indicates incomplete compression.", node.Label)
	}

	return count
}

// orderChildren recursively orders children by descending subtree count,
// with lexicographic tie-breaking
func orderChildren(node *RadixNode) {
	if node == nil || len(node.Children) == 0 {
		return
	}

	// Sort children
	sort.Slice(node.Children, func(i, j int) bool {
		ci, cj := node.Children[i], node.Children[j]

		// Primary: descending subtree count
		if ci.SubtreeCount != cj.SubtreeCount {
			return ci.SubtreeCount > cj.SubtreeCount
		}

		// Tie-break: ascending lexicographic
		return ci.Label < cj.Label
	})

	// Recursively order children's children
	for _, child := range node.Children {
		orderChildren(child)
	}
}

// Root returns the root node of the tree
func (t *RadixTree) Root() *RadixNode {
	return t.root
}
