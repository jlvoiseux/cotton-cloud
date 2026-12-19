package console

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/regional"
)

// Charts are drawn by the console from PromQL range queries, as inline SVG,
// so they match the console's look. Grafana remains for deep dives.

// chart is a chart a page asks for; the page loads it from /chart.
type chart struct {
	Title  string
	Query  string
	Unit   string // "", "bytes", "percent", "/s"
	Legend string // the label naming each series
}

// URL is where the page loads the chart from.
func (ch chart) URL() string {
	return "/chart?" + url.Values{"title": {ch.Title}, "q": {ch.Query}, "unit": {ch.Unit}, "legend": {ch.Legend}}.Encode()
}

var palette = []string{"#2f6fdb", "#e5793a", "#2b9a66", "#b0459e", "#c9a227", "#5b8bb0"}

const (
	chartWindow = time.Hour
	chartStep   = 30 * time.Second
	chartW      = 340.0
	chartH      = 110.0
	maxSeries   = 6
)

type series struct {
	Name   string
	Color  string
	Points []point
}

type point struct {
	T time.Time
	V float64
}

func (c *Console) chartHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ch := chart{Title: q.Get("title"), Query: q.Get("q"), Unit: q.Get("unit"), Legend: q.Get("legend")}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	ss, err := c.queryRange(r.Context(), ch.Query)
	var body template.HTML
	switch {
	case err != nil:
		body = template.HTML(`<p class="muted">` + template.HTMLEscapeString(err.Error()) + `</p>`)
	case len(ss) == 0:
		body = `<p class="muted">No data yet.</p>`
	default:
		body = drawChart(ss, ch)
	}
	fmt.Fprintf(w, `<h4>%s</h4>%s`, template.HTMLEscapeString(ch.Title), body)
}

// queryRange runs a range query over the last hour on the stack's
// Prometheus.
func (c *Console) queryRange(ctx context.Context, query string) ([]series, error) {
	prom, ok := regional.Endpoint(c.Store, "prometheus")
	if !ok {
		return nil, fmt.Errorf("Prometheus is not running")
	}
	end := time.Now()
	v := url.Values{
		"query": {query},
		"start": {strconv.FormatInt(end.Add(-chartWindow).Unix(), 10)},
		"end":   {strconv.FormatInt(end.Unix(), 10)},
		"step":  {strconv.Itoa(int(chartStep.Seconds()))},
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, prom.HostEndpoint+"/api/v1/query_range?"+v.Encode(), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query Prometheus: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			Result []struct {
				Metric map[string]string `json:"metric"`
				Values [][2]any          `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.Status != "success" {
		return nil, fmt.Errorf("query: %s", out.Error)
	}
	var ss []series
	for _, r := range out.Data.Result {
		s := series{Name: seriesName(r.Metric)}
		for _, v := range r.Values {
			ts, _ := v[0].(float64)
			str, _ := v[1].(string)
			f, err := strconv.ParseFloat(str, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				continue
			}
			s.Points = append(s.Points, point{time.Unix(int64(ts), 0), f})
		}
		ss = append(ss, s)
	}
	sort.Slice(ss, func(i, j int) bool { return ss[i].Name < ss[j].Name })
	if len(ss) > maxSeries {
		ss = ss[:maxSeries]
	}
	for i := range ss {
		ss[i].Color = palette[i%len(palette)]
	}
	return ss, nil
}

func seriesName(m map[string]string) string {
	var parts []string
	for k, v := range m {
		if k != "__name__" {
			parts = append(parts, k+"="+v)
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

// drawChart draws lines over the window, from zero to the highest value.
func drawChart(ss []series, ch chart) template.HTML {
	maxV := 0.0
	for _, s := range ss {
		for _, p := range s.Points {
			maxV = math.Max(maxV, p.V)
		}
	}
	if maxV == 0 {
		maxV = 1
	}
	end := time.Now()
	start := end.Add(-chartWindow)
	x := func(t time.Time) float64 { return float64(t.Sub(start)) / float64(chartWindow) * chartW }
	y := func(v float64) float64 { return chartH - 14 - v/maxV*(chartH-24) }

	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="0 0 %.0f %.0f" role="img">`, chartW, chartH)
	fmt.Fprintf(&b, `<line class="axis" x1="0" y1="%.1f" x2="%.0f" y2="%.1f"/>`, y(0), chartW, y(0))
	fmt.Fprintf(&b, `<line class="axis" x1="0" y1="%.1f" x2="%.0f" y2="%.1f" stroke-dasharray="2 3"/>`, y(maxV), chartW, y(maxV))
	fmt.Fprintf(&b, `<text class="label" x="2" y="%.1f">%s</text>`, y(maxV)-2, template.HTMLEscapeString(formatValue(maxV, ch.Unit)))
	fmt.Fprintf(&b, `<text class="label" x="2" y="%.0f">-1h</text><text class="label" x="%.0f" y="%.0f" text-anchor="end">now</text>`, chartH-2, chartW-2, chartH-2)
	for _, s := range ss {
		var pts []string
		for _, p := range s.Points {
			pts = append(pts, fmt.Sprintf("%.1f,%.1f", x(p.T), y(p.V)))
		}
		fmt.Fprintf(&b, `<polyline fill="none" stroke="%s" stroke-width="1.5" vector-effect="non-scaling-stroke" points="%s"><title>%s</title></polyline>`,
			s.Color, strings.Join(pts, " "), template.HTMLEscapeString(s.Name))
	}
	b.WriteString(`</svg><div class="legend">`)
	for _, s := range ss {
		name := s.Name
		if ch.Legend != "" {
			name = legendValue(s.Name, ch.Legend)
		}
		last := ""
		if n := len(s.Points); n > 0 {
			last = " " + formatValue(s.Points[n-1].V, ch.Unit)
		}
		fmt.Fprintf(&b, `<span class="swatch" style="background:%s"></span>%s%s`, s.Color, template.HTMLEscapeString(name), template.HTMLEscapeString(last))
	}
	b.WriteString(`</div>`)
	return template.HTML(b.String())
}

func legendValue(name, label string) string {
	for _, part := range strings.Split(name, ", ") {
		if v, ok := strings.CutPrefix(part, label+"="); ok {
			return v
		}
	}
	return name
}

func formatValue(v float64, unit string) string {
	switch unit {
	case "bytes":
		return humanBytes(uint64(v))
	case "percent":
		return fmt.Sprintf("%.0f%%", v)
	case "/s":
		return fmt.Sprintf("%.2g/s", v)
	default:
		if v == math.Trunc(v) {
			return strconv.FormatFloat(v, 'f', 0, 64)
		}
		return fmt.Sprintf("%.3g", v)
	}
}
