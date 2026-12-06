package host

const (
	minFocusVisibleEdge = 64
	minFocusFallbackW   = 200
	minFocusFallbackH   = 120
)

// isWindowRectVisibleOnMonitors reports whether rect has a meaningful visible
// overlap with at least one connected monitor's work area.
func isWindowRectVisibleOnMonitors(rect WindowRect, workAreas []WindowRect) bool {
	w := rect.Right - rect.Left
	h := rect.Bottom - rect.Top
	if w <= 0 || h <= 0 || len(workAreas) == 0 {
		return false
	}
	needW := min(w, int32(minFocusVisibleEdge))
	needH := min(h, int32(minFocusVisibleEdge))
	for _, work := range workAreas {
		overlapW := min(rect.Right, work.Right) - max(rect.Left, work.Left)
		overlapH := min(rect.Bottom, work.Bottom) - max(rect.Top, work.Top)
		if overlapW >= needW && overlapH >= needH {
			return true
		}
	}
	return false
}

// rescueOffscreenWindowRect returns a visible, centered window rectangle on
// targetWork, preserving winRect's dimensions when valid and falling back to
// a standard window size when winRect is degenerate.
func rescueOffscreenWindowRect(winRect, targetWork WindowRect) WindowRect {
	w := winRect.Right - winRect.Left
	h := winRect.Bottom - winRect.Top
	if w < minFocusFallbackW || h < minFocusFallbackH {
		return computeFallbackWindowRect(targetWork)
	}
	return computeWindowedTargetRect(winRect, targetWork)
}
