package app

import "gioui.org/widget"

type ListingMode int

const (
	ListingModeDateAdded ListingMode = iota // the default listing
	ListingModeTitle
	listingModeCount
)

type browseFocus int

const (
	browseFocusContent browseFocus = iota
	browseFocusModeRail
)

type libraryView struct {
	LibrarySnapshot
	mode ListingMode
}

type browseState struct {
	library   libraryView
	nav       *NavigationState
	positions [listingModeCount][sectionCount]*savedSelection
	focus     browseFocus
	backdrop  backdropState
	// previewTextTop is where the terminal preview's text starts, set while
	// laying it out; -1 without one.
	previewTextTop int
	// selectionReach is how far past the nav list's right edge the backdrop
	// veil clears, set by layoutCatalog: the selection fades out there too.
	selectionReach int
	navMotion      listMotion
	railMotion     listMotion
	// Rail pages replace the catalog without changing its listing or navigation.
	remote   *webRemotePage
	logs     *logsPage
	settings *settingsForm
	// settingsDraft keeps a closed Settings page with unsaved changes, so
	// leaving it (Esc, Home, the mode rail) does not lose the edits.
	settingsDraft *settingsForm
}

func (b *browseState) onPage() bool { return b.remote != nil || b.logs != nil || b.settings != nil }

func (b *browseState) closePage() {
	if form := b.settings; form != nil {
		form.commitEdit()
		b.settingsDraft = nil
		if form.dirty() {
			b.settingsDraft = form
		}
	}
	b.remote, b.logs, b.settings = nil, nil, nil
}

func (a *App) sectionRoot(section Section) *RadixNode {
	if section == SectionShows {
		return a.browse.library.showRadix.Root()
	}
	return a.browse.library.movieRadix.Root()
}

func (a *App) mediaForNode(node *RadixNode) *MediaItem {
	if node == nil {
		return nil
	}
	if node.Media != nil {
		return node.Media
	}
	return a.browse.library.titleToMedia[node.FullString]
}

func (a *App) selectedBrowseMedia() *MediaItem {
	if a.browse.nav.isAtRoot() {
		return nil
	}
	child := a.browse.nav.getSelectedChild()
	if child == nil || !child.IsTerminal {
		return nil
	}
	return a.mediaForNode(child)
}

func (a *App) applyLibrarySnapshot(snapshot LibrarySnapshot) {
	a.browse.library.LibrarySnapshot = snapshot
	a.clickables = make(map[string]*widget.Clickable)
}

func (a *App) snapshotForMode(mode ListingMode) LibrarySnapshot {
	if mode == ListingModeDateAdded {
		if a.dateAddedSnapshot == nil {
			snapshot := a.client.snapshotFor(dateAddedListingBuilder{})
			a.dateAddedSnapshot = &snapshot
		}
		return *a.dateAddedSnapshot
	}
	return a.client.getSnapshot()
}

func (a *App) rememberBrowsePosition() {
	b := &a.browse
	if !b.nav.isAtRoot() {
		b.positions[b.library.mode][b.nav.section] = a.captureSelection()
	}
}

func (a *App) enterSection(section Section) {
	if sel := a.browse.positions[a.browse.library.mode][section]; sel != nil {
		a.restoreSelection(sel)
		return
	}
	a.browse.nav.resetToSection(section, a.sectionRoot(section))
}

func (a *App) leaveSection() {
	a.rememberBrowsePosition()
	a.browse.nav.returnToHome()
}

func (a *App) applyListingMode(mode ListingMode) {
	a.browse.closePage()
	nav := a.browse.nav
	a.rememberBrowsePosition()

	snapshot := a.snapshotForMode(mode)
	a.applyLibrarySnapshot(snapshot)
	a.browse.library.mode = mode
	if nav.isAtRoot() {
		a.browse.nav = newNavigationState()
		a.browse.nav.cursor = nav.cursor
	} else {
		a.enterSection(nav.section)
	}
	a.detail = nil
}

// Browse navigation keeps directional traversal and mode selection separate
// from Gio event delivery.
func (a *App) navigateVertical(delta int) {
	b := &a.browse
	switch {
	case b.focus == browseFocusModeRail:
		a.selectRailOption((a.railOption() + railEntryCount + railEntry(delta)) % railEntryCount)
		b.focus = browseFocusModeRail
	case b.remote != nil:
		b.remote.move(delta)
	case b.logs != nil:
		b.logs.scroll(delta)
	case b.nav.isAtRoot():
		b.nav.cursor = 1 - b.nav.cursor
	case delta < 0:
		b.nav.moveCursorUp(b.nav.getChildrenCount())
	default:
		b.nav.moveCursorDown(b.nav.getChildrenCount())
	}
}

func (a *App) navigateLeft() {
	if a.browse.focus == browseFocusModeRail {
		return
	}
	if a.browse.onPage() || a.browse.nav.isAtRoot() {
		a.browse.focus = browseFocusModeRail
		return
	}
	if a.browse.nav.isAtSectionRoot() {
		a.leaveSection()
		return
	}
	a.browse.nav.goBack()
}

// navigateHome leaves details and restores the browse home, retaining the listing.
func (a *App) navigateHome() {
	a.popDetail()
	a.browse.closePage()
	a.leaveSection()
	a.browse.focus = browseFocusContent
}

func (a *App) navigateEscape() {
	if a.browse.onPage() {
		a.browse.closePage()
		a.browse.focus = browseFocusModeRail
		return
	}
	if a.browse.focus == browseFocusModeRail {
		a.browse.focus = browseFocusContent
		return
	}
	if a.browse.nav.isAtSectionRoot() {
		a.leaveSection()
		return
	}
	a.browse.nav.goBack()
}

func (a *App) navigateRight() {
	if a.browse.focus == browseFocusModeRail {
		a.browse.focus = browseFocusContent
		return
	}
	a.navigateForward()
}

func (a *App) navigateForward() {
	if a.browse.onPage() {
		return
	}
	if a.browse.nav.isAtRoot() {
		section := SectionMovies
		if a.browse.nav.cursor == int(SectionShows) {
			section = SectionShows
		}
		a.enterSection(section)
		return
	}

	child := a.browse.nav.getSelectedChild()
	if child == nil {
		return
	}
	if !child.IsTerminal {
		a.browse.nav.goForward(child)
		return
	}
	media := a.mediaForNode(child)
	if media == nil {
		return
	}
	if media.Type == mediaKindShow {
		a.pushShowDetail(media)
		return
	}
	a.pushMovieDetail(media)
}

func (a *App) toggleSection() {
	a.browse.closePage()
	a.browse.focus = browseFocusContent
	section := SectionMovies
	if a.browse.nav.section == SectionMovies {
		section = SectionShows
	}
	a.rememberBrowsePosition()
	a.enterSection(section)
}
