package main

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	podBarWide, podBarNarrow = 20, 10
	resBarWide, resBarNarrow = 14, 8

	ansiReset  = "\x1b[0m"
	ansiDim    = "\x1b[2m"
	ansiBold   = "\x1b[1m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiRed    = "\x1b[31m"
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
	threshold int
}

// glyphs returns the characters to draw with. Thin and medium bars keep a gap
// between rows; thick bars touch when the terminal has no line spacing.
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
	if !s.color || text == "" {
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
	level := s.levelColor(load)
	return s.paint(level, strings.Repeat(full, filled)) +
		s.paint(ansiDim, strings.Repeat(track, width-filled)) +
		s.paint(level, fmt.Sprintf(" %3d%%", load))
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

func render(w io.Writer, snap Snapshot, s style) {
	if len(snap.Nodes) == 0 {
		fmt.Fprintln(w, "No nodes found.")
		return
	}
	full, _, warn, sep := s.glyphs()

	nameWidth := len("NODE")
	totalPods := 0
	maxPods := 0
	for _, n := range snap.Nodes {
		nameWidth = max(nameWidth, utf8.RuneCountInString(n.Name))
		totalPods += n.Running
		maxPods = max(maxPods, n.Running)
	}
	countWidth := len(fmt.Sprint(maxPods))

	podBar, resBar := podBarWide, resBarWide
	rowWidth := func() int {
		return nameWidth + 2 + podBar + 2 + countWidth + 2 + len("100%") + 2*(3+resBar+len(" 100%"))
	}
	if s.termWidth > 0 && rowWidth() > s.termWidth {
		podBar, resBar = podBarNarrow, resBarNarrow
	}
	podsWidth := podBar + 2 + countWidth + 2 + len("100%")
	resWidth := resBar + len(" 100%")
	usageKnown := snap.UsageSource != ""

	cpuTitle, memTitle := "CPU", "MEMORY"
	if !usageKnown {
		cpuTitle, memTitle = "CPU REQUESTS", "MEMORY REQUESTS"
	}
	header := fmt.Sprintf("%s  %s   %s   %s", pad("NODE", nameWidth), pad("PODS", podsWidth), pad(cpuTitle, resWidth), memTitle)
	fmt.Fprintln(w, s.paint(ansiBold, header))

	troubled := 0
	for _, n := range snap.Nodes {
		// The pod bar is relative to the fullest node and has no track: it
		// compares the nodes with each other, not a node with its capacity.
		cells := filledCells(pct(int64(n.Running), int64(maxPods)), podBar)
		line := fmt.Sprintf("%s  %s%s  %*d  %3d%%   %s   %s",
			pad(n.Name, nameWidth),
			s.paint(ansiBold, strings.Repeat(full, cells)), strings.Repeat(" ", podBar-cells),
			countWidth, n.Running, pct(int64(n.Running), int64(totalPods)),
			s.resourceCell(n.CPU, usageKnown, resBar), s.resourceCell(n.Memory, usageKnown, resBar))

		if problems := n.Problems(s.threshold); len(problems) > 0 {
			troubled++
			line += "   " + s.paint(ansiRed, warn+" "+strings.Join(problems, ", "))
		}
		if n.Cordoned {
			line += "   " + s.paint(ansiDim, "cordoned")
		}
		fmt.Fprintln(w, line)
	}

	verdict := "no node under pressure"
	verdictColor := ansiGreen
	if troubled > 0 {
		verdict = plural(troubled, "node") + " under pressure"
		verdictColor = ansiRed
	}
	fmt.Fprintf(w, "\n%s on %s %s %s\n", plural(totalPods, "pod"), plural(len(snap.Nodes), "node"), sep, s.paint(verdictColor, verdict))

	if snap.UsageSource == "kubelet" {
		fmt.Fprintln(w, s.paint(ansiDim, "usage read from the kubelets"))
	}
	if snap.UsageNote != "" {
		fmt.Fprintln(w, s.paint(ansiYellow, snap.UsageNote))
	}
}
