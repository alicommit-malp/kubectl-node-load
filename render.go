package main

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	podBarWidth = 8

	ansiReset  = "\x1b[0m"
	ansiDim    = "\x1b[2m"
	ansiBold   = "\x1b[1m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiRed    = "\x1b[31m"
)

type style struct {
	color bool
	ascii bool
	// barWidth is the width of a CPU or memory bar. With termWidth set, render
	// falls back to narrowBar when the rows would not fit.
	barWidth  int
	termWidth int
	threshold int
}

func (s style) glyphs() (full, empty, warn, sep string) {
	if s.ascii {
		return "#", "-", "!", "-"
	}
	return "█", "░", "⚠", "·"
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

// bar draws a load bar. With tick set, a "|" marks where tickPct sits.
func (s style) bar(loadPct, tickPct int, tick bool, width int) string {
	full, empty, _, _ := s.glyphs()
	filled := filledCells(loadPct, width)
	tickAt := -1
	if tick {
		tickAt = min(max(tickPct*width/100, 0), width-1)
		// Keep the tick from hiding the only filled cell.
		if tickAt == 0 && filled == 1 && width > 1 {
			tickAt = 1
		}
	}
	level := s.levelColor(loadPct)

	var b strings.Builder
	for i := 0; i < width; i++ {
		switch {
		case i == tickAt:
			b.WriteString(s.paint(ansiBold, "|"))
		case i < filled:
			b.WriteString(s.paint(level, full))
		default:
			b.WriteString(s.paint(ansiDim, empty))
		}
	}
	return b.String()
}

// resourceCell draws one bar with its percent. When the cluster has usage
// readings but this node has none, the bar stays empty with only the requests
// tick, so requests are never shown as if they were usage.
func (s style) resourceCell(r Resource, usageKnown bool) string {
	if usageKnown && !r.HasUsage {
		return fmt.Sprintf("%s %s", s.bar(0, r.RequestedPct(), true, s.barWidth), s.paint(ansiDim, " n/a"))
	}
	load := r.LoadPct()
	return fmt.Sprintf("%s %s", s.bar(load, r.RequestedPct(), r.HasUsage, s.barWidth), s.paint(s.levelColor(load), fmt.Sprintf("%3d%%", load)))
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
	podsWidth := countWidth + len("  100% ") + podBarWidth
	if fixed := nameWidth + podsWidth + 2*len(" 100%") + 6; s.termWidth > 0 && fixed+2*s.barWidth > s.termWidth {
		s.barWidth = narrowBar
	}
	resWidth := s.barWidth + len(" 100%")
	usageKnown := snap.UsageSource != ""

	cpuTitle, memTitle := "CPU", "MEMORY"
	if snap.UsageSource == "" {
		cpuTitle, memTitle = "CPU REQUESTS", "MEMORY REQUESTS"
	}
	header := fmt.Sprintf("%s  %s  %s  %s", pad("NODE", nameWidth), pad("PODS", podsWidth), pad(cpuTitle, resWidth), memTitle)
	fmt.Fprintln(w, s.paint(ansiBold, header))

	troubled := 0
	for _, n := range snap.Nodes {
		share := pct(int64(n.Running), int64(totalPods))
		// The pod bar is relative to the fullest node, so uneven spread shows.
		podBar := strings.Repeat(full, filledCells(pct(int64(n.Running), int64(maxPods)), podBarWidth))
		pods := fmt.Sprintf("%*d  %3d%% %s", countWidth, n.Running, share, pad(podBar, podBarWidth))

		line := fmt.Sprintf("%s  %s  %s  %s", pad(n.Name, nameWidth), pods, s.resourceCell(n.CPU, usageKnown), s.resourceCell(n.Memory, usageKnown))

		if problems := n.Problems(s.threshold); len(problems) > 0 {
			troubled++
			line += "  " + s.paint(ansiRed, warn+" "+strings.Join(problems, ", "))
		}
		if n.Cordoned {
			line += "  " + s.paint(ansiDim, "cordoned")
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

	legend := fmt.Sprintf("%s requested", full)
	if snap.UsageSource != "" {
		legend = fmt.Sprintf("%s used  | requested  (usage from %s)", full, snap.UsageSource)
	}
	fmt.Fprintln(w, s.paint(ansiDim, legend))
	if snap.UsageNote != "" {
		fmt.Fprintln(w, s.paint(ansiYellow, snap.UsageNote))
	}
}
