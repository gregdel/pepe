package app

import (
	"fmt"
	"image"
	"math"
	"time"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

// ── Preview panel (right side of the browse screen) ───────────────────────────

func (a *App) layoutPreview(gtx C) D {
	if a.browse.nav.isAtRoot() {
		return a.previewRoot(gtx)
	}

	child := a.browse.nav.getSelectedChild()
	if child == nil {
		return a.previewMessage(gtx, "No item selected")
	}

	if child.IsTerminal && child.SubtreeCount == 1 {
		media := a.mediaForNode(child)
		if media == nil {
			return a.previewMessage(gtx, "Media details not found")
		}
		return a.previewTerminal(gtx, media)
	}

	return a.previewGroup(gtx, child)
}

func (a *App) previewMessage(gtx C, msg string) D {
	return layout.UniformInset(dp32).Layout(gtx, func(gtx C) D {
		return a.label(gtx, sp, msg, colorFg, 0)
	})
}

// ── Root: section hero ────────────────────────────────────────────────────────

func (a *App) previewRoot(gtx C) D {
	name, recent, empty := "Movies", a.browse.library.recentMovies, "No movies in the library"
	heading := "Recently added"
	if a.browse.nav.cursor == int(SectionShows) {
		name, recent, empty = "Shows", a.browse.library.recentShows, "No shows in the library"
		heading = "New episodes"
	}

	if a.loadErr != nil {
		return a.previewLoadError(gtx, name)
	}
	rows := []layout.FlexChild{
		layout.Rigid(func(gtx C) D {
			return a.label(gtx, spTitle, name, colorFg, font.Bold)
		}),
		layout.Rigid(layout.Spacer{Height: dp8}.Layout),
	}
	if len(recent) == 0 {
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return a.label(gtx, spBody, empty, colorSubtle, 0)
		}))
	} else {
		rows = append(rows,
			layout.Rigid(func(gtx C) D {
				return a.label(gtx, spBody, heading, colorSubtle, font.Medium)
			}),
			layout.Rigid(layout.Spacer{Height: dp24}.Layout),
			layout.Rigid(func(gtx C) D { return a.recentPosters(gtx, recent) }),
		)
	}
	return layout.UniformInset(dp32).Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
}

const (
	recentPosterWidth = unit.Dp(168)
	recentPosterGap   = dp24
)

// recentPosters lays out as many of the newest titles as fit in one row:
// poster, then the title on up to two lines.
func (a *App) recentPosters(gtx C, recent []*MediaItem) D {
	w, gap := gtx.Dp(recentPosterWidth), gtx.Dp(recentPosterGap)
	n := min(len(recent), max((gtx.Constraints.Max.X+gap)/(w+gap), 1))
	children := make([]layout.FlexChild, 0, 2*n)
	for i, media := range recent[:n] {
		if i > 0 {
			children = append(children, layout.Rigid(layout.Spacer{Width: recentPosterGap}.Layout))
		}
		children = append(children, layout.Rigid(func(gtx C) D {
			gtx.Constraints.Min.X, gtx.Constraints.Max.X = w, w
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					if media.Type == mediaKindShow {
						return a.showPoster(gtx, media.ID, recentPosterWidth, radiusPoster)
					}
					return a.movieThumb(gtx, media.ID, recentPosterWidth, radiusPoster)
				}),
				layout.Rigid(layout.Spacer{Height: dp12}.Layout),
				layout.Rigid(func(gtx C) D {
					return a.body(gtx, spMeta, media.Title, colorFg, 2)
				}),
			)
		}))
	}
	return layout.Flex{}.Layout(gtx, children...)
}

// loadRetryStatus counts down to the next first-load retry and schedules the
// frame that shows the next second.
func (a *App) loadRetryStatus(gtx C) string {
	if a.refreshing {
		return "Retrying now…"
	}
	if a.loadRetryAt.IsZero() {
		return "Retrying automatically."
	}
	remaining := time.Until(a.loadRetryAt)
	seconds := max(int(math.Ceil(remaining.Seconds())), 1)
	gtx.Execute(op.InvalidateCmd{At: a.loadRetryAt.Add(-time.Duration(seconds-1) * time.Second)})
	return fmt.Sprintf("Retrying in %ds", seconds)
}

// previewLoadError replaces the empty section hero until the first library
// load succeeds, so an unreachable server is not mistaken for an empty library.
func (a *App) previewLoadError(gtx C, name string) D {
	rows := []layout.FlexChild{
		layout.Rigid(func(gtx C) D { return a.label(gtx, spTitle, name, colorFg, font.Bold) }),
		layout.Rigid(layout.Spacer{Height: dp8}.Layout),
		layout.Rigid(func(gtx C) D { return a.label(gtx, spBody, "Can't reach the polochon server", colorFg, font.Medium) }),
	}
	if server := a.client.server; server != "" {
		rows = append(rows,
			layout.Rigid(layout.Spacer{Height: dp8}.Layout),
			layout.Rigid(func(gtx C) D { return a.body(gtx, spBody, server, colorSubtle, 0) }),
		)
	}
	rows = append(rows,
		layout.Rigid(layout.Spacer{Height: dp24}.Layout),
		layout.Rigid(func(gtx C) D {
			gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(proseWidth))
			return a.body(gtx, spMeta, a.loadErr.Error(), colorSubtle, 4)
		}),
		layout.Rigid(layout.Spacer{Height: dp24}.Layout),
		layout.Rigid(func(gtx C) D { return a.body(gtx, spBody, a.loadRetryStatus(gtx), colorSubtle, 0) }),
	)
	return layout.UniformInset(dp32).Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
}

// ── Prefix group ──────────────────────────────────────────────────────────────

func (a *App) previewGroup(gtx C, node *RadixNode) D {
	currentPath := a.browse.nav.getCurrentPath()
	group := node.Label
	if currentPath != "" {
		group = currentPath + node.Label
	}

	return layout.UniformInset(dp24).Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						if currentPath == "" {
							return a.label(gtx, spTitle, showSpaces(group), colorFg, font.Bold)
						}
						return a.radixLabel(gtx, spTitle, currentPath, group, false)
					}),
					layout.Rigid(func(gtx C) D {
						return a.countPill(gtx, node.SubtreeCount, false)
					}),
				)
			}),
			layout.Rigid(layout.Spacer{Height: dp16}.Layout),
			// Sample of the group's content
			layout.Flexed(1, func(gtx C) D {
				maxShow := 14
				var lines []labelLine
				for i, child := range node.Children {
					if i >= maxShow {
						lines = append(lines, labelLine{
							text:  "… and " + formatCount(len(node.Children)-maxShow) + " more",
							color: colorMuted, size: spBrowse,
						})
						break
					}
					var label string
					if child.IsTerminal && child.FullString != "" {
						label = child.FullString
					} else {
						label = showSpaces(group+child.Label) + "  ›"
					}
					lines = append(lines, labelLine{text: label, color: colorFg, size: spBrowse})
				}
				return a.renderLines(gtx, lines)
			}),
		)
	})
}

// ── Terminal: movie/show teaser ───────────────────────────────────────────────

func (a *App) previewTerminal(gtx C, media *MediaItem) D {
	if media.Type == mediaKindShow {
		return a.previewShow(gtx, media)
	}
	return a.previewMovie(gtx, media)
}

// previewShell anchors content to the bottom-left over the catalog
// backdrop's fanart. The content is measured first so the scrim, which
// layoutCatalog draws from previewTextTop, protects exactly the text block.
func (a *App) previewShell(gtx C, content layout.Widget) D {
	size := gtx.Constraints.Max
	inset := gtx.Dp(dp32)
	cgtx := gtx
	cgtx.Constraints = layout.Constraints{Max: image.Pt(max(size.X-2*inset, 0), max(size.Y-2*inset, 0))}
	macro := op.Record(gtx.Ops)
	dims := content(cgtx)
	call := macro.Stop()
	top := size.Y - inset - dims.Size.Y

	a.browse.previewTextTop = top
	defer op.Offset(image.Pt(inset, top)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return D{Size: size}
}

func (a *App) previewMovie(gtx C, media *MediaItem) D {
	movie, ok := a.client.getMovie(media.ID)
	if !ok {
		return a.previewMessage(gtx, "Movie details not available")
	}
	id := media.ID

	return a.previewShell(gtx, func(gtx C) D {
		meta := buildMetaLine(movie.Year, movie.Runtime, formatQualityBadge(movie.Quality), float64(movie.Rating), movie.Genres)
		state, pos := a.movieWatchState(id)
		return a.previewMediaContent(gtx, media, meta, state, movieWatchStatus(state, pos), func(gtx C) D {
			return a.movieThumb(gtx, id, unit.Dp(140), radiusPoster)
		})
	})
}

func (a *App) previewShow(gtx C, media *MediaItem) D {
	show, ok := a.client.getShow(media.ID)
	if !ok {
		return a.previewMessage(gtx, "Show details not available")
	}
	showID := show.ImdbID

	return a.previewShell(gtx, func(gtx C) D {
		state, watched, total := a.showWatchState(media.ID)
		status := showWatchStatus(state, watched, total)
		return a.previewMediaContent(gtx, media, buildShowSummary(show), state, status, func(gtx C) D {
			return a.showPoster(gtx, showID, unit.Dp(140), radiusPoster)
		})
	})
}

// previewMediaContent lays out the shared poster, title, metadata and watch
// status, in colorFg (colorPrimary while playing) over the preview scrim.
func (a *App) previewMediaContent(gtx C, media *MediaItem, meta string, state watchState, status string, poster layout.Widget) D {
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.End}.Layout(gtx,
		layout.Rigid(poster),
		layout.Rigid(layout.Spacer{Width: dp24}.Layout),
		layout.Flexed(1, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return a.body(gtx, spTitle, media.Title, colorFg, 2)
				}),
				layout.Rigid(func(gtx C) D {
					if media.AltTitle == "" {
						return D{}
					}
					return layout.Inset{Top: dp8}.Layout(gtx, func(gtx C) D {
						return a.body(gtx, spMeta, media.AltTitle, colorFg, 1)
					})
				}),
				layout.Rigid(layout.Spacer{Height: dp8}.Layout),
				layout.Rigid(func(gtx C) D {
					if meta == "" {
						return D{}
					}
					return a.body(gtx, spMeta, meta, colorFg, 2)
				}),
				layout.Rigid(func(gtx C) D {
					if status == "" {
						return D{}
					}
					col, weight := colorFg, font.Normal
					if state == watchStatePlaying {
						col, weight = colorPrimary, font.Medium
					}
					return layout.Inset{Top: dp8}.Layout(gtx, func(gtx C) D {
						return a.iconMark(gtx, watchStateIcon(state), spMeta, status, col, weight)
					})
				}),
			)
		}),
	)
}
