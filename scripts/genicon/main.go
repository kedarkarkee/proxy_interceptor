// genicon renders build/appicon.png (1024x1024), which Wails turns into the
// macOS .icns and Windows .ico. Run: go run ./scripts/genicon
package main

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"os"

	"golang.org/x/image/vector"
)

const size = 1024

func main() {
	img := image.NewRGBA(image.Rect(0, 0, size, size))

	// Rounded-square background with a vertical blue gradient (macOS-style margins).
	bg := vector.NewRasterizer(size, size)
	roundedRect(bg, 100, 100, 924, 924, 190)
	grad := image.NewRGBA(img.Bounds())
	for y := 0; y < size; y++ {
		t := float64(y) / size
		c := color.RGBA{R: uint8(26 + t*10), G: uint8(115 - t*45), B: uint8(232 - t*60), A: 255}
		for x := 0; x < size; x++ {
			grad.SetRGBA(x, y, c)
		}
	}
	bg.Draw(img, img.Bounds(), grad, image.Point{})

	white := image.NewUniform(color.RGBA{255, 255, 255, 255})
	blue := image.NewUniform(color.RGBA{24, 90, 190, 255})

	// Shield.
	sh := vector.NewRasterizer(size, size)
	sh.MoveTo(512, 230)
	sh.LineTo(760, 330)
	sh.CubeTo(760, 560, 680, 720, 512, 800)
	sh.CubeTo(344, 720, 264, 560, 264, 330)
	sh.ClosePath()
	sh.Draw(img, img.Bounds(), white, image.Point{})

	// Two arrows (request/response) inside the shield.
	arrow := func(y float32, right bool) {
		r := vector.NewRasterizer(size, size)
		x0, x1 := float32(380), float32(644)
		h := float32(26)
		if right {
			r.MoveTo(x0, y-h)
			r.LineTo(x1-60, y-h)
			r.LineTo(x1-60, y-h-40)
			r.LineTo(x1, y)
			r.LineTo(x1-60, y+h+40)
			r.LineTo(x1-60, y+h)
			r.LineTo(x0, y+h)
		} else {
			r.MoveTo(x1, y-h)
			r.LineTo(x0+60, y-h)
			r.LineTo(x0+60, y-h-40)
			r.LineTo(x0, y)
			r.LineTo(x0+60, y+h+40)
			r.LineTo(x0+60, y+h)
			r.LineTo(x1, y+h)
		}
		r.ClosePath()
		r.Draw(img, img.Bounds(), blue, image.Point{})
	}
	arrow(440, true)
	arrow(590, false)

	out := image.NewRGBA(img.Bounds())
	draw.Draw(out, out.Bounds(), img, image.Point{}, draw.Src)
	f, err := os.Create("build/appicon.png")
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, out); err != nil {
		log.Fatal(err)
	}
}

func roundedRect(r *vector.Rasterizer, x0, y0, x1, y1, rad float32) {
	const k = 0.5523 // cubic approximation of a quarter circle
	r.MoveTo(x0+rad, y0)
	r.LineTo(x1-rad, y0)
	r.CubeTo(x1-rad+rad*k, y0, x1, y0+rad-rad*k, x1, y0+rad)
	r.LineTo(x1, y1-rad)
	r.CubeTo(x1, y1-rad+rad*k, x1-rad+rad*k, y1, x1-rad, y1)
	r.LineTo(x0+rad, y1)
	r.CubeTo(x0+rad-rad*k, y1, x0, y1-rad+rad*k, x0, y1-rad)
	r.LineTo(x0, y0+rad)
	r.CubeTo(x0, y0+rad-rad*k, x0+rad-rad*k, y0, x0+rad, y0)
	r.ClosePath()
}
