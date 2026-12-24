package sim

import (
	"fmt"
	"strings"
)

type panel struct {
	title  string
	result Result
}

// chart draws the panels below each other as an SVG, with the same axes.
func chart(load []float64, panels []panel) string {
	const (
		width, left, right = 860.0, 44.0, 16.0
		top, height, gap   = 64.0, 150.0, 48.0
		highest            = 40.0
		ink, faint, grid   = "#191919", "#666666", "#e6e6e6"
		needed, actual     = "#257de0", "#f47230"
	)
	total := top + float64(len(panels))*(height+gap) + 12
	x := func(second int) float64 {
		return left + (width-left-right)*float64(second)/float64(len(load))
	}

	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %.0f %.0f" font-family="system-ui, sans-serif" font-size="12" role="img">`, width, total)
	line(`<title>Replicas over 45 simulated minutes: many ups and downs without a scale-down window, few with it</title>`)
	line(`<rect width="100%%" height="100%%" fill="#ffffff"/>`)
	line(`<path d="M%.0f 20h22" stroke="%s" stroke-width="2"/><text x="%.0f" y="24" fill="%s">Replicas</text>`, left, actual, left+30, ink)
	line(`<path d="M%.0f 20h22" stroke="%s" stroke-width="1.5"/><text x="%.0f" y="24" fill="%s">Replicas needed for the measured load</text>`, left+110, needed, left+140, ink)

	for i, p := range panels {
		bottom := top + float64(i)*(height+gap) + height
		y := func(replicas float64) float64 { return bottom - height*replicas/highest }
		line(`<text x="%.0f" y="%.0f" font-size="13" font-weight="600" fill="%s">%s</text>`, left, bottom-height-10, ink, p.title)
		line(`<text x="%.0f" y="%.0f" text-anchor="end" fill="%s">%d changes, %d pods started</text>`, width-right, bottom-height-10, faint, p.result.Changes, p.result.Started)
		for n := 0; n <= highest; n += 10 {
			line(`<path d="M%.0f %.1fH%.0f" stroke="%s"/><text x="%.0f" y="%.1f" text-anchor="end" fill="%s">%d</text>`, left, y(float64(n)), width-right, grid, left-8, y(float64(n))+4, faint, n)
		}
		for minute := 0; minute <= int(Length.Minutes()); minute += 5 {
			line(`<text x="%.1f" y="%.0f" text-anchor="middle" fill="%s">%d</text>`, x(minute*60), bottom+16, faint, minute)
		}

		var need, have strings.Builder
		every := int(Poll.Seconds())
		for s := every; s < len(load); s += every {
			fmt.Fprintf(&need, "%s%.1f %.1f", command(s == every), x(s), y(mean(load, s)/Target))
		}
		for s, replicas := range p.result.Replicas {
			if s == 0 || replicas != p.result.Replicas[s-1] {
				if s > 0 {
					fmt.Fprintf(&have, "H%.1f", x(s))
				}
				fmt.Fprintf(&have, "%s%.1f %.1f", command(s == 0), x(s), y(float64(replicas)))
			}
		}
		fmt.Fprintf(&have, "H%.1f", x(len(load)))
		line(`<path d="%s" fill="none" stroke="%s" stroke-width="1.5"/>`, need.String(), needed)
		line(`<path d="%s" fill="none" stroke="%s" stroke-width="2"/>`, have.String(), actual)
	}
	line(`<text x="%.0f" y="%.0f" text-anchor="end" fill="%s">Minutes (simulated)</text>`, width-right, total-8, faint)
	b.WriteString("</svg>\n")
	return b.String()
}

func command(first bool) string {
	if first {
		return "M"
	}
	return "L"
}
