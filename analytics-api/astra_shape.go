package main

import (
	_ "embed"
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strings"
)

const (
	astraQualityModel   = "gpt-6.2-astra"
	astraQualityModel63 = "gpt-6.3-astra"
	astraQualityRule    = "codex-hanzi-v1"
	astraShapeCutoff    = 0.8
	astraShapeVersion   = 2
	shapeGrid           = 48
)

//go:embed quality_fixtures/astra-codex-v1.json
var astraQualityBody []byte

var astraQualityBody63 = func() []byte {
	var fixture map[string]json.RawMessage
	if err := json.Unmarshal(astraQualityBody, &fixture); err != nil {
		panic(err)
	}
	fixture["model"] = json.RawMessage(`"` + astraQualityModel63 + `"`)
	return []byte(mustJSON(fixture))
}()

//go:embed quality_fixtures/hanzi-v1.txt
var astraShapeReference string

type shapeBox struct {
	x0, x1, y0, y1, ink int
}

func (b shapeBox) width() int  { return b.x1 - b.x0 + 1 }
func (b shapeBox) height() int { return b.y1 - b.y0 + 1 }

func shapeBounds(lines []string) shapeBox {
	b := shapeBox{x0: 1 << 24, x1: -1, y0: 1 << 24, y1: -1}
	for y, line := range lines {
		for x := 0; x < len(line); x++ {
			if line[x] == '#' {
				b.x0, b.x1 = min(b.x0, x), max(b.x1, x)
				b.y0, b.y1 = min(b.y0, y), max(b.y1, y)
				b.ink++
			}
		}
	}
	return b
}

func shapeSlice(lines []string, start, stop int) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l[min(start, len(l)):min(stop, len(l))]
	}
	return out
}

type shapeMask struct {
	points [][2]int
	dist   [shapeGrid * shapeGrid]float64
}

func newShapeMask(lines []string) *shapeMask {
	b := shapeBounds(lines)
	if b.width() < 4 || b.height() < 4 || b.ink < 12 {
		return nil
	}
	m := new(shapeMask)
	for y := range shapeGrid {
		ly := b.y0 + (2*y+1)*b.height()/(2*shapeGrid)
		for x := range shapeGrid {
			lx := b.x0 + (2*x+1)*b.width()/(2*shapeGrid)
			if lx < len(lines[ly]) && lines[ly][lx] == '#' {
				m.points = append(m.points, [2]int{x, y})
			} else {
				m.dist[y*shapeGrid+x] = 10000
			}
		}
	}
	for _, scan := range []int{1, -1} {
		start := 0
		if scan < 0 {
			start = shapeGrid - 1
		}
		for y := start; y >= 0 && y < shapeGrid; y += scan {
			for x := start; x >= 0 && x < shapeGrid; x += scan {
				i := y*shapeGrid + x
				for _, d := range [][2]int{{-scan, 0}, {0, -scan}, {-1, -scan}, {1, -scan}} {
					nx, ny := x+d[0], y+d[1]
					if nx >= 0 && nx < shapeGrid && ny >= 0 && ny < shapeGrid {
						cost := 1.0
						if d[0] != 0 && d[1] != 0 {
							cost = 1.35
						}
						m.dist[i] = min(m.dist[i], m.dist[ny*shapeGrid+nx]+cost)
					}
				}
			}
		}
	}
	return m
}

var shapeKernel = func() [20000]float64 {
	var out [20000]float64
	for i := range out {
		// Rounding onto the normalized grid can shift the edges of a thin
		// stroke. Give nearby edges a sub-cell allowance that fades with
		// distance, so missing strokes still incur the full penalty.
		distance := float64(i) / 100
		allowance := .35 * min(1, max(0, (3.5-distance)/2.5))
		out[i] = math.Exp(-math.Pow(max(0, distance-allowance)/3.3, 1.17))
	}
	return out
}()

func shapeAbs(i int) int { return max(i, -i) }

func shapeAlign(a, b *shapeMask) float64 {
	if a == nil || b == nil || len(a.points) == 0 || len(b.points) == 0 {
		return 0
	}
	mean := func(src, dst *shapeMask, dx, dy int) float64 {
		var total float64
		for _, p := range src.points {
			x, y := p[0]+dx, p[1]+dy
			nx, ny := min(shapeGrid-1, max(0, x)), min(shapeGrid-1, max(0, y))
			d := float64(shapeAbs(x-nx)+shapeAbs(y-ny)) + dst.dist[ny*shapeGrid+nx]
			k := int(math.Round(d * 100))
			if k < len(shapeKernel) {
				total += shapeKernel[k]
			}
		}
		return total / float64(len(src.points))
	}
	best := 0.0
	for _, dx := range []int{-3, 0, 3} {
		for _, dy := range []int{-3, 0, 3} {
			x, y := mean(a, b, dx, dy), mean(b, a, -dx, -dy)
			if x+y > 0 {
				best = max(best, 2*x*y/(x+y))
			}
		}
	}
	return best
}

var (
	shapeFence = regexp.MustCompile("(?s)```[^\n]*\n(.*?)```")
	shapeLeft  = newShapeMask(shapeSlice(strings.Split(astraShapeReference, "\n"), 0, 26))
	shapeRight = newShapeMask(shapeSlice(strings.Split(astraShapeReference, "\n"), 26, 80))
)

type shapeEvidence struct {
	Score     float64 `json:"score"`
	Left      float64 `json:"left"`
	Right     float64 `json:"right"`
	OnlyHash  bool    `json:"only_hash"`
	Threshold float64 `json:"threshold"`
	Version   int     `json:"version,omitempty"`
	Art       string  `json:"-"`
}

// Normalize each glyph independently. Keep the original leading whitespace in
// the display evidence; neither the scorer nor the UI uses pixel equality.
func scoreAstraShape(text string) shapeEvidence {
	out := shapeEvidence{OnlyHash: true, Threshold: astraShapeCutoff, Version: astraShapeVersion}
	drawing := text
	if blocks := shapeFence.FindAllStringSubmatch(text, -1); len(blocks) > 0 {
		var collected []string
		for _, match := range blocks {
			collected = append(collected, match[1])
		}
		drawing = strings.Join(collected, "\n")
	}
	lines := strings.Split(strings.NewReplacer("\r", "", "\t", "    ").Replace(drawing), "\n")
	var display []string
	for i, line := range lines {
		if !strings.Contains(line, "#") {
			lines[i] = ""
		}
		if strings.Trim(lines[i], " #") != "" {
			out.OnlyHash = false
		}
		// Never persist arbitrary upstream text or echoed headers as evidence.
		if strings.Trim(lines[i], " #.") == "" {
			display = append(display, strings.TrimRight(lines[i], " "))
		} else {
			display = append(display, "")
		}
	}
	out.Art = strings.Trim(strings.Join(display, "\n"), "\n")
	b := shapeBounds(lines)
	if b.ink == 0 || b.height() >= 130 {
		return out
	}
	test := func(l, r []string, penalty float64) {
		left, right := newShapeMask(l), newShapeMask(r)
		x, y := shapeAlign(left, shapeLeft), shapeAlign(right, shapeRight)
		combined := (.42*min(x, y) + .58*(x+y)/2) * (1 - penalty)
		// The references have shared strokes. A nearly identical drawing on
		// each side is still only one glyph, even if both match their targets.
		if roundShape(combined) >= astraShapeCutoff && shapeAlign(left, right) >= .87 {
			leftMatchesLeft := x >= shapeAlign(left, shapeRight)
			rightMatchesRight := y >= shapeAlign(right, shapeLeft)
			if leftMatchesLeft != rightMatchesRight {
				return
			}
		}
		if combined > out.Score {
			out.Score, out.Left, out.Right = combined, x, y
		}
	}
	type split struct{ at, hits int }
	if b.width() >= 10 && b.width() < 180 {
		lo := b.x0 + int(math.Ceil(float64(b.width())*.26))
		hi := b.x0 + int(math.Floor(float64(b.width())*.68))
		cuts := make([]split, 0, b.width())
		for x := lo; x <= hi; x++ {
			hits := 0
			for _, l := range lines {
				if x < len(l) && l[x-1] == '#' && l[x] == '#' {
					hits++
				}
			}
			cuts = append(cuts, split{x, hits})
		}
		sort.SliceStable(cuts, func(i, j int) bool {
			if cuts[i].hits != cuts[j].hits {
				return cuts[i].hits < cuts[j].hits
			}
			return shapeAbs(2*cuts[i].at-lo-hi) < shapeAbs(2*cuts[j].at-lo-hi)
		})
		for _, c := range cuts[:min(10, len(cuts))] {
			test(shapeSlice(lines, 0, c.at), shapeSlice(lines, c.at, b.x1+1), min(.24, float64(c.hits)/float64(b.height())*.55))
		}
	}
	if b.height() >= 12 {
		lo := b.y0 + int(math.Ceil(float64(b.height())*.30))
		hi := b.y0 + int(math.Floor(float64(b.height())*.73))
		cuts := make([]split, 0, b.height())
		for y := lo; y <= hi; y++ {
			hits := 0
			for _, l := range []string{lines[y-1], lines[y]} {
				if strings.Contains(l, "#") {
					hits++
				}
			}
			cuts = append(cuts, split{y, hits})
		}
		sort.SliceStable(cuts, func(i, j int) bool {
			if cuts[i].hits != cuts[j].hits {
				return cuts[i].hits < cuts[j].hits
			}
			return shapeAbs(2*cuts[i].at-lo-hi) < shapeAbs(2*cuts[j].at-lo-hi)
		})
		for _, c := range cuts[:min(6, len(cuts))] {
			test(lines[:c.at], lines[c.at:], float64(c.hits)*.045)
		}
	}
	out.Score, out.Left, out.Right = roundShape(out.Score), roundShape(out.Left), roundShape(out.Right)
	return out
}

func roundShape(x float64) float64 { return math.Round(x*1000) / 1000 }
