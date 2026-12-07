package report

import (
	"fmt"
	"html"
	"math"
	"strings"
	"time"
)

var lineColors = []string{"#2f6fd6", "#e8590c", "#2b8a3e", "#ae3ec9"}

// svgChart draws a chart's panels stacked, with shared time axis and the
// incident bands shaded. It is self-contained (no script, no font files).
func svgChart(ch Chart, loc *time.Location) string {
	const w, ph, left, right, top, gap = 900.0, 70.0, 150.0, 12.0, 8.0, 14.0
	h := top + float64(len(ch.Panels))*(ph+gap) + 18
	span := float64(ch.To - ch.From)
	if span <= 0 {
		return ""
	}
	x := func(ts int64) float64 { return left + (w-left-right)*float64(ts-ch.From)/span }
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %.0f %.0f" class="chart" role="img" aria-label="%s">`,
		w, h, html.EscapeString(ch.Title))
	for _, band := range ch.Bands {
		x0, x1 := max(left, x(band[0])), min(w-right, x(band[1]))
		if x1 >= x0 {
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" class="band"/>`, x0, top, max(1.5, x1-x0), h-top-18)
		}
	}
	for i, p := range ch.Panels {
		y0 := top + float64(i)*(ph+gap)
		hi := 0.0
		for _, l := range p.Lines {
			hi = max(hi, lineMax(l))
		}
		hi = niceMax(hi)
		fmt.Fprintf(&b, `<line x1="%.0f" y1="%.1f" x2="%.0f" y2="%.1f" class="axis"/>`, left, y0+ph, w-right, y0+ph)
		fmt.Fprintf(&b, `<text x="4" y="%.1f" class="pname">%s</text>`, y0+12, html.EscapeString(p.Name))
		fmt.Fprintf(&b, `<text x="%.0f" y="%.1f" class="tick" text-anchor="end">%s</text>`, left-6, y0+10, html.EscapeString(fmtVal(hi, p.Unit)))
		fmt.Fprintf(&b, `<text x="%.0f" y="%.1f" class="tick" text-anchor="end">0</text>`, left-6, y0+ph)
		for j, l := range p.Lines {
			if len(l.V) == 0 {
				continue
			}
			var pts []string
			for k, v := range l.V {
				yy := y0 + ph - ph*math.Min(v, hi)/hi
				pts = append(pts, fmt.Sprintf("%.1f,%.1f", x(l.TS[k]), yy))
			}
			col := lineColors[j%len(lineColors)]
			if len(pts) == 1 {
				fmt.Fprintf(&b, `<circle cx="%s" r="2" fill="%s"/>`, strings.Replace(pts[0], ",", `" cy="`, 1), col)
				continue
			}
			fmt.Fprintf(&b, `<polyline fill="none" stroke="%s" stroke-width="1.3" points="%s"><title>%s</title></polyline>`,
				col, strings.Join(pts, " "), html.EscapeString(l.Label))
			if l.Label != "" && len(p.Lines) > 1 {
				fmt.Fprintf(&b, `<text x="4" y="%.1f" class="legend" fill="%s">%s</text>`, y0+24+float64(j)*11, col, html.EscapeString(l.Label))
			}
		}
	}
	// time axis: 5 ticks
	for i := 0; i <= 4; i++ {
		ts := ch.From + int64(float64(i)/4*span)
		anchor := "middle"
		if i == 0 {
			anchor = "start"
		} else if i == 4 {
			anchor = "end"
		}
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" class="tick" text-anchor="%s">%s</text>`, x(ts), h-4, anchor,
			time.UnixMilli(ts).In(loc).Format(clockFormat(ch.To-ch.From)))
	}
	b.WriteString(`</svg>`)
	return b.String()
}

func clockFormat(spanMs int64) string {
	if spanMs > 36*3600*1000 {
		return "01-02 15:04"
	}
	return "15:04:05"
}

// niceMax rounds up to 1, 2 or 5 × 10^n.
func niceMax(v float64) float64 {
	if v <= 0 {
		return 1
	}
	e := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 2, 5, 10} {
		if v <= m*e {
			return m * e
		}
	}
	return 10 * e
}
