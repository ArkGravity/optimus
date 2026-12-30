// The header shares its width with the sidebar, so the window width alone
// cannot tell how much room the section tabs keep. The tools give way in two
// steps as the measured header content narrows:
//
// - full tools (search box, version, labelled links) take about 480 px;
//   below 900 px that would leave the tabs under about 400 px, so the
//   version and link labels are hidden (about 300 px of tools remain);
// - below 640 px the search box also collapses to its icon (about 110 px of
//   tools), so even the 496 px header of an 800 px window with the English
//   sidebar expanded keeps about 370 px for the tabs, enough for the active
//   tab in either language.
export const COMPACT_TOOLS_BELOW = 900
export const COLLAPSE_SEARCH_BELOW = 640

export interface HeaderCompaction { compactTools: boolean; collapseSearch: boolean }

export function headerCompaction(width: number | undefined): HeaderCompaction {
  if (width === undefined) return { compactTools: false, collapseSearch: false }
  return { compactTools: width < COMPACT_TOOLS_BELOW, collapseSearch: width < COLLAPSE_SEARCH_BELOW }
}

export interface Span { left: number; right: number }

// revealDelta is the smallest change of the strip's scrollLeft that brings
// the link fully into the strip's visible span (0 when it already is). A
// link wider than the strip is aligned at its start.
export function revealDelta(strip: Span, link: Span): number {
  if (link.left < strip.left) return link.left - strip.left
  if (link.right > strip.right) return Math.min(link.right - strip.right, link.left - strip.left)
  return 0
}
