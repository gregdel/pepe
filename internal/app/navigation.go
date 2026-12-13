package app

import (
	"slices"
	"strings"
)

// savedSelection captures a browse position without retaining nodes from a
// library snapshot.
type savedSelection struct {
	section Section
	home    bool // on the Movies/Shows chooser
	cursor  int
	// prefix spells the current node and target the selected row, as
	// accumulated labels (getCurrentPath).
	prefix, target string
	// mediaID is set when the selected row is a title.
	mediaType MediaKind
	mediaID   string
}

// captureSelection records the current browse position.
func (a *App) captureSelection() *savedSelection {
	nav := a.browse.nav
	sel := &savedSelection{section: nav.section, home: nav.isAtRoot(), cursor: nav.cursor, prefix: nav.getCurrentPath()}
	if child := nav.getSelectedChild(); child != nil {
		sel.target = sel.prefix + child.Label
		if media := a.mediaForNode(child); child.IsTerminal && media != nil {
			sel.mediaType, sel.mediaID = media.Type, media.ID
		}
	}
	return sel
}

// restoreSelection restores a position in the active listing: the same title
// (preferring the original spelling), else the nearest row (restorePath).
func (a *App) restoreSelection(sel *savedSelection) {
	nav := newNavigationState()
	a.browse.nav = nav
	// Snap even if two view changes between frames return to the same node.
	a.browse.navMotion.valid = false
	nav.section = sel.section
	root := a.sectionRoot(sel.section)
	if sel.home || root == nil {
		nav.returnToHome()
		if sel.home {
			nav.cursor = sel.cursor
		}
		return
	}
	nav.restorePath(root, sel.prefix, sel.target, sel.cursor)
	if sel.mediaID != "" {
		// A title can have several radix aliases. Keep the restored row if it
		// still points to this title instead of jumping to the first alias.
		if media := a.selectedBrowseMedia(); media == nil || media.Type != sel.mediaType || media.ID != sel.mediaID {
			nav.navigateToMedia(root, sel.mediaType, sel.mediaID)
		}
	}
}

// Section represents which main section we're in
type Section int

const (
	SectionMovies Section = iota
	SectionShows
	sectionCount
)

// NavigationState tracks where we are in the navigation tree
type NavigationState struct {
	section Section      // Current section (Movies or Shows)
	path    []*RadixNode // Path from root to current position in radix tree
	cursor  int          // Current cursor position in the children list
}

func newNavigationState() *NavigationState {
	return &NavigationState{
		section: SectionMovies,
		path:    []*RadixNode{},
		cursor:  0,
	}
}

// isAtRoot returns true if we're at the root level (selecting Movies/Shows)
func (n *NavigationState) isAtRoot() bool {
	return len(n.path) == 0
}

// isAtSectionRoot returns true if we're at the root of a section (first level in tree)
func (n *NavigationState) isAtSectionRoot() bool {
	return len(n.path) == 1
}

// getCurrentNode returns the current node in the tree, or nil if at root
func (n *NavigationState) getCurrentNode() *RadixNode {
	if len(n.path) == 0 {
		return nil
	}
	return n.path[len(n.path)-1]
}

// getSelectedChild returns the currently selected child node, or nil if none
func (n *NavigationState) getSelectedChild() *RadixNode {
	current := n.getCurrentNode()
	if current == nil {
		return nil
	}

	if n.cursor >= 0 && n.cursor < len(current.Children) {
		return current.Children[n.cursor]
	}

	return nil
}

// goBack moves up one level, selecting the group just left.
func (n *NavigationState) goBack() {
	if n.isAtRoot() {
		return
	}
	child := n.getCurrentNode()
	n.path = n.path[:len(n.path)-1]
	if parent := n.getCurrentNode(); parent != nil {
		n.cursor = max(0, slices.Index(parent.Children, child))
	} else {
		n.returnToHome()
	}
}

// goForward enters the currently selected child node
func (n *NavigationState) goForward(child *RadixNode) {
	if child != nil {
		n.path = append(n.path, child)
		n.cursor = 0
	}
}

// resetToSection resets navigation to the root of the given section
func (n *NavigationState) resetToSection(section Section, rootNode *RadixNode) {
	n.section = section
	if rootNode != nil {
		n.path = []*RadixNode{rootNode}
	} else {
		n.path = []*RadixNode{}
	}
	n.cursor = 0
}

// returnToHome exits the current media section while keeping it selected.
func (n *NavigationState) returnToHome() {
	n.path = nil
	n.cursor = int(n.section)
}

// moveCursorUp moves the cursor up, wrapping to the last child at the top.
func (n *NavigationState) moveCursorUp(maxChildren int) {
	if maxChildren <= 0 {
		return
	}
	if n.cursor <= 0 {
		n.cursor = maxChildren - 1
		return
	}
	n.cursor--
}

// moveCursorDown moves the cursor down, wrapping to the first child at the end.
func (n *NavigationState) moveCursorDown(maxChildren int) {
	if maxChildren <= 0 {
		return
	}
	if n.cursor >= maxChildren-1 {
		n.cursor = 0
		return
	}
	n.cursor++
}

// getChildrenCount returns the number of children for the current node
func (n *NavigationState) getChildrenCount() int {
	current := n.getCurrentNode()
	if current == nil {
		return 0
	}
	return len(current.Children)
}

// getCurrentPath returns the accumulated path string (current prefix being explored)
func (n *NavigationState) getCurrentPath() string {
	if len(n.path) <= 1 {
		// At root or section root, no path to show
		return ""
	}

	// Accumulate labels from path (skip root which has empty label)
	var pathStr string
	for i := 1; i < len(n.path); i++ {
		pathStr += n.path[i].Label
	}

	return pathStr
}

// navigateToMedia walks the tree and reconstructs the path to a terminal with
// the requested stable media identity.
func (n *NavigationState) navigateToMedia(root *RadixNode, mediaType MediaKind, mediaID string) bool {
	if root == nil {
		return false
	}

	var path []*RadixNode
	var cursor int
	var walk func(*RadixNode, []*RadixNode) bool
	walk = func(node *RadixNode, ancestors []*RadixNode) bool {
		for i, child := range node.Children {
			if child.IsTerminal && child.Media != nil && child.Media.Type == mediaType && child.Media.ID == mediaID {
				path = append(append([]*RadixNode(nil), ancestors...), node)
				cursor = i
				return true
			}
			if walk(child, append(ancestors, node)) {
				return true
			}
		}
		return false
	}

	if !walk(root, nil) {
		return false
	}
	n.path = path
	n.cursor = cursor
	return true
}

// restorePath rebuilds a position in a tree that changed: it walks down the
// groups spelling prefix and selects the row spelling target. When the current
// group no longer exists, it stops at the deepest one left and selects the row
// sharing the longest prefix with target. A target group reduced to one title
// selects that title, and a target group split by a new sibling selects its
// shorter spelling. When only target is gone, it keeps cursor, clamped, so
// the selection lands on a neighbour.
func (n *NavigationState) restorePath(root *RadixNode, prefix, target string, cursor int) {
	n.path = []*RadixNode{root}
	n.cursor = 0
	node, spelled := root, ""
	for spelled != prefix {
		next := groupToward(node, spelled, prefix)
		if next == nil {
			break
		}
		node, spelled = next, spelled+next.Label
		n.path = append(n.path, node)
	}
	if target != "" {
		collapsed, split := -1, -1
		for i, child := range node.Children {
			row := spelled + child.Label
			if row == target {
				n.cursor = i
				return
			}
			if collapsed < 0 && len(target) > len(spelled) && strings.HasPrefix(row, target) {
				collapsed = i
			}
			// A sibling added since split the target group, spelling it shorter.
			if split < 0 && !child.IsTerminal && child.Label != "" && strings.HasPrefix(target, row) {
				split = i
			}
		}
		if collapsed >= 0 {
			n.cursor = collapsed
			return
		}
		if split >= 0 {
			n.cursor = split
			return
		}
	}
	if spelled == prefix {
		n.cursor = max(0, min(cursor, len(node.Children)-1))
		return
	}
	best := 0
	for i, child := range node.Children {
		// An empty label is the group's own title, not a way towards target.
		if shared := commonPrefixLen(spelled+child.Label, target); child.Label != "" && shared > best {
			best, n.cursor = shared, i
		}
	}
}

// groupToward returns the child group of node, spelled so far, on the way to s.
func groupToward(node *RadixNode, spelled, s string) *RadixNode {
	for _, child := range node.Children {
		if !child.IsTerminal && child.Label != "" && strings.HasPrefix(s, spelled+child.Label) {
			return child
		}
	}
	return nil
}

func commonPrefixLen(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}
