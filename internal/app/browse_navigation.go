package app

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
		a.browse.nav.returnToHome()
		return
	}
	a.browse.nav.goBack()
}

// navigateHome leaves details and restores the browse home, retaining the listing.
func (a *App) navigateHome() {
	a.popDetail()
	a.browse.closePage()
	a.browse.nav.returnToHome()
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
		a.browse.nav.returnToHome()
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
		a.browse.nav.resetToSection(section, a.sectionRoot(section))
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
	a.browse.nav.resetToSection(section, a.sectionRoot(section))
}
