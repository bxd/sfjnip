package detect

import (
	"image"

	"fluidsnip/internal/capture"
)

// ImageBlocks scans a region of the frozen frame for picture-like rectangles:
// cells with high colour variance clustered into boxes. It is a heuristic —
// results can be coarse or miss flat UI imagery.
func ImageBlocks(frame *image.RGBA, frameBounds capture.Rect, region capture.Rect) []Element {
	// Clip region to the frame.
	r := region
	if r.X < frameBounds.X {
		r.W -= frameBounds.X - r.X
		r.X = frameBounds.X
	}
	if r.Y < frameBounds.Y {
		r.H -= frameBounds.Y - r.Y
		r.Y = frameBounds.Y
	}
	if r.X+r.W > frameBounds.X+frameBounds.W {
		r.W = frameBounds.X + frameBounds.W - r.X
	}
	if r.Y+r.H > frameBounds.Y+frameBounds.H {
		r.H = frameBounds.Y + frameBounds.H - r.Y
	}
	if r.W < 64 || r.H < 64 {
		return nil
	}

	// Work on a downscaled copy: cell = 12 physical px.
	const cell = 12
	cw, ch := r.W/cell, r.H/cell
	if cw < 4 || ch < 4 {
		return nil
	}
	busy := make([]bool, cw*ch)
	// Per-cell variance of the green channel is cheap and enough signal.
	sum := make([]int, cw*ch)
	sumSq := make([]int, cw*ch)
	for cy := 0; cy < ch; cy++ {
		for cx := 0; cx < cw; cx++ {
			for y := cy*cell + r.Y - frameBounds.Y; y < (cy+1)*cell+r.Y-frameBounds.Y; y += 2 {
				row := frame.Pix[y*frame.Stride:]
				for x := cx*cell + r.X - frameBounds.X; x < (cx+1)*cell+r.X-frameBounds.X; x += 2 {
					v := int(row[(x)*4+1])
					sum[cy*cw+cx] += v
					sumSq[cy*cw+cx] += v * v
				}
			}
		}
	}
	n := (cell / 2) * (cell / 2)
	for i := range busy {
		mean := sum[i] / n
		vari := sumSq[i]/n - mean*mean
		busy[i] = vari > 400 // strong texture/detail
	}

	// Cluster busy cells into bounding boxes, largest first (simple flood fill).
	seen := make([]bool, len(busy))
	var out []Element
	for i := range busy {
		if !busy[i] || seen[i] {
			continue
		}
		// BFS over busy cells.
		minX, minY, maxX, maxY, count := i%cw, i/cw, i%cw, i/cw, 0
		stack := []int{i}
		seen[i] = true
		for len(stack) > 0 {
			cur := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			count++
			x, y := cur%cw, cur/cw
			if x < minX {
				minX = x
			}
			if x > maxX {
				maxX = x
			}
			if y < minY {
				minY = y
			}
			if y > maxY {
				maxY = y
			}
			for _, d := range []int{-1, 1, -cw, cw} {
				nx := cur + d
				if nx < 0 || nx >= len(busy) || seen[nx] || !busy[nx] {
					continue
				}
				// Avoid horizontal wrap-around.
				if d == -1 && nx%cw == cw-1 {
					continue
				}
				if d == 1 && nx%cw == 0 {
					continue
				}
				seen[nx] = true
				stack = append(stack, nx)
			}
		}
		wCells, hCells := maxX-minX+1, maxY-minY+1
		// Meaningful picture: reasonably large and dense.
		if wCells*cell < 96 || hCells*cell < 64 {
			continue
		}
		if count*100 < wCells*hCells*40 {
			continue
		}
		out = append(out, Element{
			Rect: capture.Rect{
				X: r.X + minX*cell,
				Y: r.Y + minY*cell,
				W: wCells * cell,
				H: hCells * cell,
			},
			Kind:  ImageBlock,
			Label: "图片区域",
		})
		if len(out) >= 6 {
			break
		}
	}
	return out
}
