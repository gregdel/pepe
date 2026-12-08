package app

import (
	"fmt"
	"image"
	"image/color"
	"strings"

	"gioui.org/font"
	"gioui.org/layout"
	"github.com/odwrtw/polochon/lib/papi"
)

// ── Show detail page ──────────────────────────────────────────────────────────
//
// A persistent poster column anchors the show identity beside the season and
// episode controls. Focus and playback remain owned by showPage.

func (a *App) layoutShowDetail(gtx C, s *showPage, alpha float32) D {
	show, ok := a.client.getShow(s.showID)
	if !ok {
		return a.detailMessage(gtx, "Show details not available")
	}
	showID := show.ImdbID
	return a.detailShell(gtx, alpha, showPosterWidth+detailColumnGap+showDetailWidth, func(gtx C) D {
		return a.showFanart(gtx, showID)
	}, func(gtx C) D {
		contentWidth := min(gtx.Dp(showDetailWidth), max(0, gtx.Constraints.Max.X-gtx.Dp(showPosterWidth+detailColumnGap)))
		return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return detailArtwork(gtx, alpha, func(gtx C) D {
					return a.showPoster(gtx, showID, showPosterWidth, radiusPoster)
				})
			}),
			layout.Rigid(layout.Spacer{Width: detailColumnGap}.Layout),
			layout.Rigid(func(gtx C) D {
				gtx.Constraints.Min.X = contentWidth
				gtx.Constraints.Max.X = contentWidth
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return a.showHeader(gtx, s, show) }),
					layout.Rigid(layout.Spacer{Height: dp24}.Layout),
					layout.Rigid(func(gtx C) D { return a.showTabs(gtx, s) }),
					layout.Rigid(layout.Spacer{Height: dp24}.Layout),
					layout.Flexed(1, func(gtx C) D {
						return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
							layout.Flexed(0.4, func(gtx C) D { return a.showEpisodeList(gtx, s) }),
							layout.Rigid(layout.Spacer{Width: detailColumnGap}.Layout),
							layout.Flexed(0.6, func(gtx C) D { return a.showEpisodeInfo(gtx, s) }),
						)
					}),
				)
			}),
		)
	})
}

// showHeader keeps show identity above the season and episode controls.
func (a *App) showHeader(gtx C, s *showPage, show *papi.Show) D {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return a.body(gtx, spTitle, s.title, colorFg, 2)
		}),
		layout.Rigid(layout.Spacer{Height: dp8}.Layout),
		layout.Rigid(func(gtx C) D {
			return a.body(gtx, spMeta, buildShowSummary(show), colorSubtle, 2)
		}),
	)
}

func showCounts(show *papi.Show) (seasons, episodes int) {
	seasons = len(show.Seasons)
	for _, season := range show.Seasons {
		if season != nil {
			episodes += len(season.Episodes)
		}
	}
	return seasons, episodes
}

// showTabs renders the horizontal season selector.
func (a *App) showTabs(gtx C, s *showPage) D {
	return layout.Inset{Top: dp4, Bottom: dp4}.Layout(gtx, func(gtx C) D {
		return a.focusList(gtx, &s.tabsList, &s.tabsMotion, showMotionKey{showID: s.showID, version: s.version}, len(s.seasons), s.seasonCursor, s.focus == focusTabs,
			focusStyle{paint: func(gtx C, _ int, size image.Point) {
				// The tab's pill, without the gap after it.
				fillRounded(gtx, image.Pt(size.X-gtx.Dp(dp8), size.Y), radiusRow, colorSelectBg)
			}},
			func(gtx C, i int) D {
				season := s.seasons[i]
				current := i == s.seasonCursor
				focused := current && s.focus == focusTabs
				return layout.Inset{Right: dp8}.Layout(gtx, func(gtx C) D {
					return a.clickableLayout(gtx, fmt.Sprintf("season:%s:%d", s.showID, i), season.Label, func(gtx C) D {
						col, weight, bg := colorSubtle, font.Medium, color.NRGBA{}
						switch {
						case focused:
							col, weight = colorSelectFg, font.Bold
						case current:
							col, bg = colorPrimary, colorSurface2
						}
						return a.pill(gtx, focused, bg, func(gtx C) D {
							return a.label(gtx, sp, season.Label, col, weight)
						})
					}, func() {
						s.focus = focusTabs
						s.switchSeason(i - s.seasonCursor)
					})
				})
			})
	})
}

// showMotionKey identifies the contents of a show page list, so switching
// season or refreshing the seasons (version) snaps.
type showMotionKey struct {
	showID  string
	version int
	season  *DynamicNode // the episode list's season; nil for the tabs
}

// showEpisodeList shares the page's reading surface with the episode synopsis.
func (a *App) showEpisodeList(gtx C, s *showPage) D {
	return layout.Inset{Top: dp8, Bottom: dp8}.Layout(gtx, func(gtx C) D {
		season := s.currentSeason()
		if season == nil || len(season.Children) == 0 {
			return layout.UniformInset(dp16).Layout(gtx, func(gtx C) D {
				return a.label(gtx, sp, "No episodes", colorFg, 0)
			})
		}

		episodes := season.Children
		playing := a.playingMediaKey()
		key := showMotionKey{showID: s.showID, version: s.version, season: season}
		return a.focusList(gtx, &s.epList, &s.epMotion, key, len(episodes), s.epCursor, s.focus == focusEpisodes, rowFocus,
			func(gtx C, i int) D {
				node := episodes[i]
				selected := i == s.epCursor && s.focus == focusEpisodes
				// The episode Down enters, shown while the season tabs have focus.
				current := i == s.epCursor && s.focus == focusTabs

				code, title := episodeDisplayParts(node)
				return a.clickableLayout(gtx, fmt.Sprintf("episode:%s:%d:%d", s.showID, s.seasonCursor, i), strings.TrimSpace("Play "+code+" "+title), func(gtx C) D {
					return a.focusRowShell(gtx, selected, current, browseRowHeight, func(gtx C) D {
						titleCol := colorFg
						subCol := colorSubtle
						switch {
						case selected:
							titleCol = colorSelectFg
							subCol = colorSelectFg
						case current:
							titleCol = colorPrimary
						}
						weight := font.Normal
						if selected {
							weight = font.Bold
						}

						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx C) D {
								return layout.Inset{Right: dp16}.Layout(gtx, func(gtx C) D {
									return a.label(gtx, sp, code, titleCol, font.Medium)
								})
							}),
							layout.Flexed(1, func(gtx C) D {
								return a.label(gtx, sp, title, titleCol, weight)
							}),
							layout.Rigid(func(gtx C) D {
								if node.Episode == nil {
									return D{}
								}
								key := episodeMediaKey(node.ShowID, node.Episode.Season, node.Episode.Episode)
								if key == playing {
									col := colorPrimary
									if selected {
										col = colorSelectFg
									}
									return layout.Inset{Left: dp12}.Layout(gtx, func(gtx C) D {
										return a.nowPlayingMark(gtx, spTiny, "", col)
									})
								}
								if !a.progress.watched(key) {
									return D{}
								}
								return layout.Inset{Left: dp12}.Layout(gtx, func(gtx C) D {
									return a.watchedMark(gtx, spTiny, "", subCol)
								})
							}),
							layout.Rigid(func(gtx C) D {
								if node.Episode == nil || node.Episode.Runtime <= 0 {
									return D{}
								}
								return layout.Inset{Left: dp12}.Layout(gtx, func(gtx C) D {
									return a.label(gtx, spTiny, fmt.Sprintf("%d min", node.Episode.Runtime), subCol, 0)
								})
							}),
						)
					})
				}, func() {
					s.focus = focusEpisodes
					s.epCursor = i
					a.launchEpisode(node)
				})
			})
	})
}

// showEpisodeInfo renders the focused episode's editorial information first and
// demotes file details to one secondary line after the synopsis.
func (a *App) showEpisodeInfo(gtx C, s *showPage) D {
	node := s.currentEpisode()
	if node == nil || node.Episode == nil {
		return D{}
	}
	ep := node.Episode
	code, title := episodeDisplayParts(node)

	var sections []func(C) D
	sections = append(sections, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return a.label(gtx, spTiny, code, colorPrimary, font.Bold)
			}),
			layout.Rigid(layout.Spacer{Height: dp4}.Layout),
			layout.Rigid(func(gtx C) D {
				return a.body(gtx, spBrowse, title, colorFg, 2)
			}),
		)
	})

	key := episodeMediaKey(node.ShowID, ep.Season, ep.Episode)
	if a.progress.watched(key) {
		sections = append(sections, spacerFn(dp12))
		sections = append(sections, func(gtx C) D {
			return a.watchedMark(gtx, spMeta, "Watched", colorSubtle)
		})
	}

	// The resume position replaces the Play button's label: Enter resumes,
	// so it gets its own line rather than being clamped off the meta line.
	// While the episode plays, the saved position is stale and Enter does
	// nothing, so the line says it is playing instead.
	if key == a.playingMediaKey() {
		sections = append(sections, spacerFn(dp12))
		sections = append(sections, func(gtx C) D {
			return a.nowPlayingMark(gtx, spMeta, "Now playing", colorPrimary)
		})
	} else if reason := a.playerErrorFor(key); reason != "" {
		sections = append(sections, spacerFn(dp12), func(gtx C) D {
			return a.playbackError(gtx, reason)
		})
	} else if pos := a.progress.position(key); pos > 0 {
		resume := "Resume from " + formatResumePos(pos)
		sections = append(sections, spacerFn(dp12))
		sections = append(sections, func(gtx C) D {
			return a.body(gtx, spMeta, resume, colorFg, 1)
		})
	}

	if meta := buildEpisodeMetaLine(ep); meta != "" {
		sections = append(sections, spacerFn(dp12))
		sections = append(sections, func(gtx C) D {
			return a.body(gtx, spMeta, meta, colorSubtle, 2)
		})
	}

	if ep.Plot != "" {
		plot := ep.Plot
		sections = append(sections, spacerFn(dp16))
		sections = append(sections, func(gtx C) D {
			return a.prose(gtx, plot)
		})
	}

	if technical := formatTechnicalMetadata(ep.Size, ep.Quality, ep.VideoCodec, ep.AudioCodec, ep.Container, ep.ReleaseGroup); technical != "" {
		sections = append(sections, spacerFn(dp16))
		sections = append(sections, func(gtx C) D {
			return a.body(gtx, spMeta, technical, colorSubtle, 1)
		})
	}

	gtx.Constraints.Min = image.Point{}
	return layout.Inset{Top: dp8, Bottom: dp8}.Layout(gtx, func(gtx C) D {
		return s.infoList.Layout(gtx, len(sections), func(gtx C, i int) D {
			return sections[i](gtx)
		})
	})
}

func episodeDisplayParts(node *DynamicNode) (code, title string) {
	if node == nil {
		return "", ""
	}
	if node.Episode == nil {
		return node.Label, ""
	}
	return fmt.Sprintf("S%02dE%02d", node.Episode.Season, node.Episode.Episode), node.Episode.Title
}

// buildEpisodeMetaLine returns user-facing editorial facts. File release data is
// kept in the separate technical metadata line.
func buildEpisodeMetaLine(ep *papi.Episode) string {
	var parts []string
	if aired := formatAiredDate(ep.Aired); aired != "" {
		parts = append(parts, "Aired "+aired)
	}
	if ep.Runtime > 0 {
		parts = append(parts, fmt.Sprintf("%d min", ep.Runtime))
	}
	if ep.Rating > 0 {
		parts = append(parts, formatRating(float64(ep.Rating)))
	}
	return strings.Join(parts, "  ·  ")
}

func buildShowSummary(show *papi.Show) string {
	seasons, episodes := showCounts(show)
	parts := []string{plural(seasons, "season"), plural(episodes, "episode")}
	if meta := buildShowMetaLine(show.Year, float64(show.Rating)); meta != "" {
		parts = append([]string{meta}, parts...)
	}
	return strings.Join(parts, "  ·  ")
}

func buildShowMetaLine(year int, rating float64) string {
	var parts []string
	if year > 0 {
		parts = append(parts, fmt.Sprintf("%d", year))
	}
	if rating > 0 {
		parts = append(parts, formatRating(rating))
	}
	return strings.Join(parts, "  ·  ")
}
