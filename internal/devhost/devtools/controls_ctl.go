package devtools

import (
	"fmt"
	"strings"
	"time"

	"ekesti.dev/etch/internal/devhost/icon"
	"ekesti.dev/etch/motion"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

const defaultVisibleCtlHistory = 10

func renderCtlActivitySection(c *ui.Ctx, st *Store, history []CtlActivityEvent) {
	showAll := ui.UseState(c, false)
	expandedSeq := ui.UseState[uint64](c, 0)

	title := "CTL ACTIVITY"
	if len(history) > 0 {
		title = fmt.Sprintf("CTL ACTIVITY · %d", len(history))
	}

	DevCard(c, title, icon.Radio, true, func() {
		ui.Row(c).Gap(4).Cross(ui.AlignCenter).Body(func() {
			if len(history) > defaultVisibleCtlHistory {
				allOn := showAll.Get(c)
				lbl := fmt.Sprintf("All (%d)", len(history))
				if allOn {
					lbl = "Recent"
				}
				DevButton(c, lbl, BtnQuiet, DevButtonOpts{
					Compact:   true,
					Active:    allOn,
					TestID:    "devtools-ctl-history-expand",
					AriaLabel: "Toggle full ctl history",
				}, func() {
					showAll.Set(!allOn)
				})
			}
			if len(history) > 0 {
				DevButton(c, "Clear", BtnQuiet, DevButtonOpts{
					Icon:      icon.Trash,
					HasIcon:   true,
					Compact:   true,
					TestID:    "devtools-ctl-history-clear",
					AriaLabel: "Clear ctl activity history",
				}, func() {
					expandedSeq.Set(0)
					st.ClearCtlHistory()
				})
			}
		})
	}, func() {
		if len(history) == 0 {
			ui.Row(c).
				W(ui.Fill).
				Gap(7).
				Cross(ui.AlignCenter).
				Access(ui.Access{
					Role:   input.RoleStatus,
					Label:  "Listening for etch ctl commands in live mode",
					TestID: "devtools-ctl-history-empty",
				}).
				Body(func() {
					ui.Box(c).Size(ui.Px(6), ui.Px(6)).Radius(3).Bg(ColEmerald.WithAlpha(0.75))
					ui.Text(c, "Listening for etch ctl commands in live mode…", StyleMonoSmall()).
						Fg(ColTextDim).Truncate(ui.TruncateEnd)
				})
			return
		}

		limit := len(history)
		if !showAll.Get(c) && limit > defaultVisibleCtlHistory {
			limit = defaultVisibleCtlHistory
		}
		expSeq := expandedSeq.Get(c)

		ui.Col(c).
			W(ui.Fill).
			Gap(4).
			Access(ui.Access{
				Role:   input.RoleList,
				Label:  "Live ctl command history",
				TestID: "devtools-ctl-history-list",
			}).
			Body(func() {
				for i := range limit {
					ev := history[i]
					isNewest := i == 0
					isExpanded := expSeq == ev.Seq
					ui.Key(c, ev.Seq, func() {
						renderCtlActivityRow(c, st, ev, isNewest, isExpanded, func() {
							st.FlashCtlHint(ev)
							if expandedSeq.Peek() == ev.Seq {
								expandedSeq.Set(0)
							} else {
								expandedSeq.Set(ev.Seq)
							}
						})
					})
				}
			})
	})
}

func renderCtlActivityRow(c *ui.Ctx, st *Store, ev CtlActivityEvent, isNewest, isExpanded bool, onActivate func()) {
	accent := ev.Accent()
	fillCol := ev.FillColor()

	// Spring-in enter animation on mount + smooth L1 FLIP position shift
	// when newer messages push existing rows downward.
	enter := ui.Spring(c, 1, ui.SpringSnappy(), 0)
	flash := ui.Spring(c, 0, motion.SpringSpec{
		Stiffness: 150,
		Damping:   24,
		Mass:      1,
	}, 1)

	borderCol := ColHairline
	if !ev.OK {
		borderCol = ColCoral.WithAlpha(0.55)
	} else if isNewest {
		borderCol = accent.WithAlpha(0.55)
	}

	detailSpec := ui.PresenceTransition(ui.TransitionSpec{
		Duration: 150 * time.Millisecond,
		Bezier:   [4]float32{0.22, 1, 0.36, 1},
	})
	detailSpec.From = ui.PresenceVisual{}.Opacity(0).TranslateY(-4)

	rowCol := ui.Col(c).
		W(ui.Fill).
		Radius(CtrlRadius).
		Bg(ColWell).
		Border(ui.Stroke(1, borderCol)).
		Clip(ui.ClipRounded).
		TransformOrigin(0.5, 0.0).
		Animate(ui.Anim{
			Props:  ui.AnimPos,
			Spring: ui.SpringSnappy(),
		}).
		Access(ui.Access{
			Role:   input.RoleListItem,
			Label:  ev.VerbLabel() + " " + ev.Summary,
			TestID: fmt.Sprintf("devtools-ctl-row-%d", ev.Seq),
		})
	rowCol.Bind().
		Opacity(enter).
		TranslateY(ui.Lerp(c, -10, 0, enter)).
		Scale(ui.Lerp(c, 0.965, 1.0, enter))
	rowCol.Body(func() {
			ui.ZStack(c).W(ui.Fill).H(ui.Hug).Body(func() {
				// Subtle animated arrival highlight veil that fades smoothly on L1.
				ui.Box(c).
					Fill().
					PassThrough().
					Bg(accent.WithAlpha(0.16)).
					Bind().Opacity(flash)

				// Accent left rail on the newest / error message.
				if isNewest || !ev.OK {
					ui.Box(c).
						Absolute().
						PassThrough().
						InsetTop(0).
						InsetBottom(0).
						InsetLeft(0).
						W(ui.Px(2.5)).
						Bg(accent)
				}

				ui.Row(c).
					W(ui.Fill).
					H(ui.Px(26)).
					PadXY(8, 0).
					Gap(6).
					Align(ui.AlignSpaceBetween, ui.AlignCenter).
					Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(ColHover), Spring: ui.SpringSnappy()}).
					Cursor(input.CursorPointer).
					OnClick(func(*ui.InputEvent) {
						if onActivate != nil {
							onActivate()
						}
					}).
					Body(func() {
						// Left cluster: category icon, verb chip, concise message summary.
						ui.Row(c).
							W(ui.Flex(1)).
							Shrink(1).
							Gap(6).
							Cross(ui.AlignCenter).
							Body(func() {
								icon.Icon(c, ev.IconDef(), icon.IconOpts{
									Size:  12,
									Color: accent,
								})
								ui.Box(c).
									H(ui.Px(16)).
									PadXY(5, 0).
									Radius(3).
									Bg(fillCol).
									Center().
									Body(func() {
										ui.Text(c, ev.VerbLabel(), StyleMonoSmall()).Fg(accent).NoWrap()
									})
								msgCol := ColTextMuted
								if !ev.OK {
									msgCol = ColCoral
								} else if isNewest {
									msgCol = ColTextStrong
								}
								msg := ev.Summary
								if !ev.OK && ev.Error != "" {
									msg = ev.Error
								}
								if msg != "" && msg != ev.VerbLabel() {
									ui.Text(c, msg, StyleMonoSmall()).Fg(msgCol).Truncate(ui.TruncateEnd)
								}
							})

						// Right cluster: spatial tag, duration, timestamp, optional jump button.
						ui.Row(c).Gap(5).Cross(ui.AlignCenter).Body(func() {
							if tag := ctlHintTag(ev.HintKind); tag != "" {
								ui.Box(c).
									H(ui.Px(14)).
									PadXY(4, 0).
									Radius(3).
									Bg(ColChrome).
									Border(ui.Stroke(1, ColHairline)).
									Center().
									Body(func() {
										ui.Text(c, tag, StyleMonoSmall()).Fg(accent).NoWrap()
									})
							}
							if dur := formatCtlActivityDuration(ev.Duration); dur != "" {
								ui.Text(c, dur, StyleMonoSmall()).Fg(ColTextDim).NoWrap()
							}
							if !ev.Timestamp.IsZero() {
								ui.Text(c, ev.Timestamp.Format("15:04:05"), StyleMonoSmall()).Fg(ColTextDim).NoWrap()
							}
							if ev.NodeID != 0 {
								nid := ev.NodeID
								DevIconButton(c, icon.ArrowRight, BtnQuiet, DevButtonOpts{
									Compact:   true,
									IconSize:  11,
									StopProp:  true,
									TestID:    fmt.Sprintf("devtools-ctl-jump-%d", ev.Seq),
									AriaLabel: fmt.Sprintf("Inspect node #%d", nid),
								}, func() {
									st.JumpToElement(nid)
								})
							}
						})
					})
			})

			// Smoothly revealed raw command + copy action on click.
			ui.Presence(c, isExpanded, detailSpec, func(c *ui.Ctx, _ ui.PresenceState) {
				ui.Col(c).
					W(ui.Fill).
					PadXY(8, 5).
					Gap(4).
					Bg(ColChrome).
					Border(ui.Stroke(1, ColHairline)).
					Body(func() {
						ui.Row(c).W(ui.Fill).Gap(6).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
							cmdTxt := "$ etch ctl " + strings.TrimSpace(ev.RawLine)
							ui.Text(c, cmdTxt, StyleMonoSmall()).Fg(ColText).Truncate(ui.TruncateEnd)
							DevButton(c, "Copy", BtnQuiet, DevButtonOpts{
								Icon:      icon.Copy,
								HasIcon:   true,
								Compact:   true,
								StopProp:  true,
								TestID:    fmt.Sprintf("devtools-ctl-copy-%d", ev.Seq),
								AriaLabel: "Copy ctl command",
							}, func() {
								if st.OnCopyText != nil {
									st.OnCopyText("etch ctl " + strings.TrimSpace(ev.RawLine))
								}
								if st.ToastMessage != nil {
									st.ToastMessage.Set("Copied ctl command")
								}
							})
						})
						if !ev.OK && ev.Error != "" {
							ui.Text(c, "error: "+ev.Error, StyleMonoSmall()).Fg(ColCoral).Truncate(ui.TruncateEnd)
						}
					})
			})
		})
}

func ctlHintTag(kind CtlHintKind) string {
	switch kind {
	case CtlHintPoint:
		return "pt"
	case CtlHintDrag:
		return "drag"
	case CtlHintRect:
		return "rect"
	case CtlHintViewport:
		return "vp"
	default:
		return ""
	}
}

func formatCtlActivityDuration(d time.Duration) string {
	us := d.Microseconds()
	if us <= 0 {
		return ""
	}
	if us < 1000 {
		return fmt.Sprintf("%dµs", us)
	}
	ms := float64(us) / 1000.0
	if ms < 10 {
		return fmt.Sprintf("%.1fms", ms)
	}
	return fmt.Sprintf("%.0fms", ms)
}
