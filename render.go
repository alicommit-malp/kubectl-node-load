package main

import (
	"fmt"
	"io"
	"math"
	"strings"
	"unicode/utf8"
)

const (
	ansiReset  = "\x1b[0m"
	ansiDim    = "\x1b[2m"
	ansiBold   = "\x1b[1m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiRed    = "\x1b[31m"

	// maxPercent keeps a runaway reading from widening its column.
	maxPercent = 999
)

// barSize is one set of bar lengths. A balance bar reaches the fair share
// line after fair cells and has room for over more cells beyond it; res is
// the length of a CPU, memory or disk bar.
type barSize struct{ fair, over, res int }

var (
	wideBars    = barSize{fair: 12, over: 8, res: 14}
	narrowBars  = barSize{fair: 8, over: 5, res: 8}
	minimalBars = barSize{fair: 6, over: 3, res: 5}
)

// The shortest a node name is cut down to, first to keep the other columns
// and then as a last resort.
const (
	comfortableName = 20
	shortestName    = 8
)

var barKinds = []string{"thin", "medium", "thick"}

type style struct {
	color bool
	ascii bool
	// bar is the thickness of the bars, one of barKinds. Empty means thin.
	bar string
	// termWidth is the terminal width, or 0 when the output is not a terminal.
	// Bars get shorter when the rows would not fit into it.
	termWidth int
	// maxLines is how many lines the output may take, or 0 for no limit. It is
	// set in watch mode, where a frame has to fit on the screen.
	maxLines int
	// stamp is a last line that says when the frame was drawn, for watch mode.
	stamp     string
	threshold int
}

// glyphs returns the characters to draw with. Thin and medium bars keep a gap
// between rows; thick bars touch when the terminal has no line spacing.
func (s style) fairLine() (line, pointer string) {
	if s.ascii {
		return "|", "v"
	}
	return "┃", "▾"
}

func (s style) glyphs() (full, track, warn, sep string) {
	if s.ascii {
		return "=", "-", "!", "-"
	}
	switch s.bar {
	case "medium":
		return "▄", "▁", "⚠", "·"
	case "thick":
		return "█", "░", "⚠", "·"
	default:
		return "━", "─", "⚠", "·"
	}
}

func (s style) paint(code, text string) string {
	if !s.color || text == "" || code == "" {
		return text
	}
	return code + text + ansiReset
}

func (s style) levelColor(loadPct int) string {
	switch {
	case loadPct >= s.threshold:
		return ansiRed
	case loadPct >= s.threshold*3/4:
		return ansiYellow
	default:
		return ansiGreen
	}
}

func filledCells(loadPct, width int) int {
	cells := (loadPct*width + 50) / 100
	if cells == 0 && loadPct > 0 {
		cells = 1
	}
	return min(max(cells, 0), width)
}

// resourceCell draws a bar on a track with its percent. When the cluster has
// usage readings but this node has none, the bar stays empty and the percent
// reads n/a, so requests are never shown as if they were usage.
func (s style) resourceCell(r Resource, usageKnown bool, width int) string {
	full, track, _, _ := s.glyphs()
	if usageKnown && !r.HasUsage {
		return s.paint(ansiDim, strings.Repeat(track, width)+"  n/a")
	}
	load := r.LoadPct()
	filled := filledCells(load, width)
	// Only real usage gets the traffic light colours. A bar of requests says
	// nothing about pressure.
	level := ""
	if r.HasUsage {
		level = s.levelColor(load)
	}
	return s.paint(level, strings.Repeat(full, filled)) +
		s.paint(ansiDim, strings.Repeat(track, width-filled)) +
		s.paint(level, fmt.Sprintf(" %3d%%", min(load, maxPercent)))
}

func pad(text string, width int) string {
	if n := utf8.RuneCountInString(text); n < width {
		return text + strings.Repeat(" ", width-n)
	}
	return text
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// balanceCell draws the pods of a node against its fair share: the bar is at
// the fair share line when the node runs its fair number of pods, and the part
// that crosses the line is the pods it has too many.
func (s style) balanceCell(n Node, bars barSize) string {
	full, _, _, _ := s.glyphs()
	line, _ := s.fairLine()
	cells := 0
	if n.TakesShare() {
		cells = min(int(math.Round(min(n.FairRatio(), maxFairRatio)*float64(bars.fair))), bars.fair+bars.over)
		if cells == 0 && n.Running > 0 {
			cells = 1
		}
	}
	inside, beyond := min(cells, bars.fair), max(cells-bars.fair, 0)
	overColor := ansiYellow
	if n.FairRatio() >= 1.3 {
		overColor = ansiRed
	}
	return s.paint(ansiBold, strings.Repeat(full, inside)) + strings.Repeat(" ", bars.fair-inside) +
		s.paint(ansiDim, line) +
		s.paint(overColor, strings.Repeat(full, beyond)) + strings.Repeat(" ", bars.over-beyond)
}

// overFairText is the label next to a balance bar. For a node that takes no
// share it says why.
func overFairText(n Node) string {
	switch {
	case !n.Ready:
		return "not ready"
	case n.Cordoned:
		return "cordoned"
	}
	d := n.PodsOverFair()
	if d == 0 {
		return "even"
	}
	word := "pods"
	if d == 1 || d == -1 {
		word = "pod"
	}
	return fmt.Sprintf("%+d %s", d, word)
}

// hiddenHint says in one short line what was left out. The flags to bring it
// in one by one are in the help.
func hiddenHint(h Hidden) string {
	var parts []string
	if h.ControlPlaneNodes > 0 {
		parts = append(parts, plural(h.ControlPlaneNodes, "cp node"))
	}
	if h.DaemonSetPods > 0 {
		parts = append(parts, plural(h.DaemonSetPods, "DaemonSet pod"))
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("hidden: %s (--all shows them, see --help)", strings.Join(parts, ", "))
}

// commonDomain is the domain that every node name ends in, such as
// ".eu-central-1.compute.internal", or "" when there is none.
func commonDomain(nodes []Node) string {
	if len(nodes) < 2 {
		return ""
	}
	suffix := nodes[0].Name
	for _, n := range nodes[1:] {
		for !strings.HasSuffix(n.Name, suffix) {
			suffix = suffix[1:]
		}
	}
	dot := strings.Index(suffix, ".")
	if dot < 0 {
		return ""
	}
	suffix = suffix[dot:]
	for _, n := range nodes {
		if n.Name == suffix {
			return ""
		}
	}
	return suffix
}

// shorten cuts text down to width by taking out its middle, so that both the
// start and the end of a node name stay readable.
func shorten(text string, width int, mark string) string {
	runes := []rune(text)
	if len(runes) <= width {
		return text
	}
	if width <= 1 {
		return string(runes[:max(width, 0)])
	}
	head := width / 2
	return string(runes[:head]) + mark + string(runes[len(runes)-(width-head-1):])
}

// layout is how the columns of the table are laid out for one frame.
type layout struct {
	bars       barSize
	domain     string // cut off the end of every node name
	nameWidth  int
	roleWidth  int
	overWidth  int
	countWidth int
	coresWidth int
	gibWidth   int
	showRole   bool
	showPods   bool
	showSize   bool
	showDisk   bool
	// endWidth is the room kept at the end of a row for its warning.
	endWidth int
}

func (l layout) balanceWidth() int { return l.bars.fair + 1 + l.bars.over + 2 + l.overWidth }
func (l layout) podsWidth() int    { return l.countWidth + len("  100%") }
func (l layout) sizeWidth() int    { return l.coresWidth + len("c ") + l.gibWidth + len("G") }
func (l layout) resWidth() int     { return l.bars.res + len(" 100%") }

// rowWidth is the width of a row without the text of its warnings.
func (l layout) rowWidth() int {
	width := l.nameWidth + 2 + l.balanceWidth() + 2*(3+l.resWidth())
	if l.showRole {
		width += l.roleWidth + 2
	}
	if l.showPods {
		width += 3 + l.podsWidth()
	}
	if l.showSize {
		width += 3 + l.sizeWidth()
	}
	if l.showDisk {
		width += 3 + l.resWidth()
	}
	return width + l.endWidth
}

func longestName(nodes []Node, domain string) int {
	width := len("NODE")
	for _, n := range nodes {
		width = max(width, utf8.RuneCountInString(strings.TrimSuffix(n.Name, domain)))
	}
	return width
}

// fit makes the table narrower, one step at a time, until a row fits into
// width. It gives up the least important things first and never gives up the
// balance, CPU and memory bars. Shorter bars and names without their common
// domain are given up to keep the warnings readable; after that a warning is
// cut down to its mark before anything else goes.
func (l *layout) fit(width int, nodes []Node) {
	nameTo := func(least int) func() {
		return func() {
			needed := l.nameWidth - (l.rowWidth() - width)
			l.nameWidth = max(min(least, l.nameWidth), min(l.nameWidth, needed))
		}
	}
	steps := []func(){
		func() { l.bars = narrowBars },
		func() { l.domain = commonDomain(nodes); l.nameWidth = longestName(nodes, l.domain) },
		func() { l.endWidth = min(l.endWidth, len(" !")) },
		nameTo(comfortableName),
		func() { l.showSize = false },
		func() { l.showRole = false },
		func() { l.showPods = false },
		func() { l.showDisk = false },
		func() { l.bars = minimalBars },
		nameTo(shortestName),
	}
	for _, step := range steps {
		if l.rowWidth() <= width {
			return
		}
		step()
	}
}

// rowEnd is the warning of a row, cut to the room that is left. A warning
// never disappears: at least its mark stays.
func (s style) rowEnd(problems []string, room int) string {
	if len(problems) == 0 {
		return ""
	}
	_, _, warn, _ := s.glyphs()
	warning := []rune(warn + " " + strings.Join(problems, ", "))
	if s.termWidth == 0 || len(warning)+3 <= room {
		return "   " + s.paint(ansiRed, string(warning))
	}
	if room < 2 {
		return ""
	}
	if len(warning) > room-1 {
		_, mark := s.cutMarks()
		warning = append(warning[:max(room-2, 1)], []rune(mark)...)
		if room < 3 {
			warning = warning[:1]
		}
	}
	return " " + s.paint(ansiRed, string(warning))
}

// cutMarks are the marks for a name with its middle taken out and for text
// with its end cut off.
func (s style) cutMarks() (middle, end string) {
	if s.ascii {
		return "~", "~"
	}
	return "…", "…"
}

func render(w io.Writer, snap Snapshot, s style) {
	if len(snap.Nodes) == 0 {
		fmt.Fprintln(w, "No nodes found.")
		return
	}
	_, _, _, sep := s.glyphs()
	middleMark, _ := s.cutMarks()

	l := layout{bars: wideBars, nameWidth: longestName(snap.Nodes, ""), roleWidth: len("ROLE"), showRole: true, showPods: true, showSize: true}
	totalPods, maxPods, maxCores, maxGiB, troubled, longestWarning := 0, 0, 0, 0, 0, 0
	var worst Node
	for _, n := range snap.Nodes {
		l.roleWidth = max(l.roleWidth, len(n.Role))
		totalPods += n.Running
		maxPods = max(maxPods, n.Running)
		cores, gib := n.Size()
		maxCores, maxGiB = max(maxCores, cores), max(maxGiB, gib)
		l.overWidth = max(l.overWidth, len(overFairText(n)))
		// The disk column is left out when no kubelet could be read at all.
		l.showDisk = l.showDisk || n.Disk.HasUsage
		if problems := n.Problems(s.threshold); len(problems) > 0 {
			troubled++
			longestWarning = max(longestWarning, len("   ! ")+len(strings.Join(problems, ", ")))
		}
		// The node to name is the one with the most pods too many.
		if n.TakesShare() && n.PodsOverFair() > worst.PodsOverFair() {
			worst = n
		}
	}
	l.countWidth = max(len(fmt.Sprint(maxPods)), len("PODS")-len("  100%"))
	l.coresWidth, l.gibWidth = len(fmt.Sprint(maxCores)), len(fmt.Sprint(maxGiB))
	l.endWidth = longestWarning
	fullNameWidth := l.nameWidth
	if s.termWidth > 0 {
		l.fit(s.termWidth, snap.Nodes)
	}
	usageKnown := snap.UsageSource != ""

	cpuTitle, memTitle := "CPU", "MEMORY"
	if !usageKnown {
		cpuTitle, memTitle = "CPU REQ", "MEMORY REQ"
	}
	header := pad("NODE", l.nameWidth) + "  "
	if l.showRole {
		header += pad("ROLE", l.roleWidth) + "  "
	}
	fairAt := utf8.RuneCountInString(header) + l.bars.fair
	header += pad("BALANCE", l.balanceWidth())
	if l.showPods {
		header += "   " + pad("PODS", l.podsWidth())
	}
	if l.showSize {
		header += "   " + pad("SIZE", l.sizeWidth())
	}
	header += "   " + pad(cpuTitle, l.resWidth()) + "   "
	if l.showDisk {
		header += pad(memTitle, l.resWidth()) + "   DISK"
	} else {
		header += memTitle
	}
	fmt.Fprintln(w, s.paint(ansiBold, header))
	_, pointer := s.fairLine()
	fmt.Fprintln(w, s.paint(ansiDim, fmt.Sprintf("%*s", fairAt+1, "fair share "+pointer)))

	// A frame that has to fit on the screen shows as many rows as there is
	// room for and says how many are missing.
	rows := snap.Nodes
	footer := []string{""}
	hint := hiddenHint(snap.Hidden)
	if s.maxLines > 0 {
		used := 2 + 2 + len(snap.Notes) + 1
		for _, extra := range []bool{hint != "", snap.UsageSource == "kubelet", l.nameWidth < fullNameWidth, s.stamp != ""} {
			if extra {
				used++
			}
		}
		if room := max(s.maxLines-used, 1); len(rows) > room {
			footer = []string{s.paint(ansiDim, fmt.Sprintf("%s %s not shown, narrow them down with -l", middleMark, plural(len(rows)-room, "more node"))), ""}
			rows = rows[:room]
		}
	}

	for _, n := range rows {
		line := pad(shorten(strings.TrimSuffix(n.Name, l.domain), l.nameWidth, middleMark), l.nameWidth) + "  "
		if l.showRole {
			line += s.paint(ansiDim, pad(n.Role, l.roleWidth)) + "  "
		}
		overText := fmt.Sprintf("%*s", l.overWidth, overFairText(n))
		if !n.TakesShare() || n.PodsOverFair() <= 0 {
			overText = s.paint(ansiDim, overText)
		}
		line += s.balanceCell(n, l.bars) + "  " + overText
		if l.showPods {
			line += fmt.Sprintf("   %*d  %3d%%", l.countWidth, n.Running, pct(int64(n.Running), int64(totalPods)))
		}
		if l.showSize {
			cores, gib := n.Size()
			line += fmt.Sprintf("   %*dc %*dG", l.coresWidth, cores, l.gibWidth, gib)
		}
		line += "   " + s.resourceCell(n.CPU, usageKnown, l.bars.res) + "   " + s.resourceCell(n.Memory, usageKnown, l.bars.res)
		if l.showDisk {
			line += "   " + s.resourceCell(n.Disk, true, l.bars.res)
		}
		fmt.Fprintln(w, line+s.rowEnd(n.Problems(s.threshold), s.termWidth-(l.rowWidth()-l.endWidth)))
	}
	for _, line := range footer {
		fmt.Fprintln(w, line)
	}

	balance, balanceColor := "pods balanced", ansiGreen
	if worst.FairRatio() >= unevenRatio && worst.PodsOverFair() >= unevenPods {
		balance = fmt.Sprintf("uneven: %s has %s more than its share", strings.TrimSuffix(worst.Name, l.domain), plural(worst.PodsOverFair(), "pod"))
		balanceColor = ansiYellow
	}
	verdict, verdictColor := "no node under pressure", ansiGreen
	switch {
	case troubled > 0:
		verdict, verdictColor = plural(troubled, "node")+" under pressure", ansiRed
	case !usageKnown:
		// Without usage readings a quiet table proves nothing.
		verdict, verdictColor = "usage unknown", ansiYellow
	}
	fmt.Fprintf(w, "%s on %s %s %s %s %s\n", plural(totalPods, "pod"), plural(len(snap.Nodes), "node"),
		sep, s.paint(balanceColor, balance), sep, s.paint(verdictColor, verdict))

	if hint != "" {
		fmt.Fprintln(w, s.paint(ansiDim, hint))
	}
	if l.nameWidth < fullNameWidth {
		note := "node names are shortened to fit the terminal"
		if l.domain != "" {
			note += ", all end in " + l.domain
		}
		fmt.Fprintln(w, s.paint(ansiDim, note))
	}
	if snap.UsageSource == "kubelet" {
		fmt.Fprintln(w, s.paint(ansiDim, "usage read from the kubelets"))
	}
	for _, note := range snap.Notes {
		fmt.Fprintln(w, s.paint(ansiYellow, note))
	}
	if s.stamp != "" {
		fmt.Fprintln(w, s.paint(ansiDim, s.stamp))
	}
}
