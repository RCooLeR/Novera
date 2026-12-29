// Command desktopassets stages desktop packaging inputs outside the source tree.
package main

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: desktopassets output-directory")
		os.Exit(2)
	}
	if err := stage(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func stage(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.Open("appicon.png")
	if err != nil {
		return err
	}
	src, err := png.Decode(f)
	_ = f.Close()
	if err != nil {
		return err
	}
	icon := square(src)
	if err := writePNG(filepath.Join(dir, "appicon.png"), icon); err != nil {
		return err
	}
	if err := writePNG(filepath.Join(dir, "appicon-128.png"), thumbnail(icon)); err != nil {
		return err
	}
	return stageMetadata(dir)
}

// Pad the short dimension before the platform encoders scale to square frames.
func square(src image.Image) *image.RGBA {
	b := src.Bounds()
	n := max(b.Dx(), b.Dy())
	dst := image.NewRGBA(image.Rect(0, 0, n, n))
	pos := image.Pt((n-b.Dx())/2, (n-b.Dy())/2)
	draw.Draw(dst, b.Sub(b.Min).Add(pos), src, b.Min, draw.Src)
	return dst
}

// Average premultiplied samples for the 128px hicolor entry.
func thumbnail(src *image.RGBA) *image.RGBA {
	const size = 128
	n := src.Bounds().Dx()
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			var r, g, b, a, count int
			for j := y * n / size; j < max(y*n/size+1, (y+1)*n/size); j++ {
				for i := x * n / size; i < max(x*n/size+1, (x+1)*n/size); i++ {
					c := src.RGBAAt(i, j)
					r, g, b, a = r+int(c.R), g+int(c.G), b+int(c.B), a+int(c.A)
					count++
				}
			}
			dst.SetRGBA(x, y, color.RGBA{R: uint8(r / count), G: uint8(g / count), B: uint8(b / count), A: uint8(a / count)})
		}
	}
	return dst
}

func writePNG(name string, img image.Image) error {
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(f, img), f.Close())
}

var composerIcon = regexp.MustCompile(`<key>CFBundleIconName</key>\s*<string>[^<]*</string>`)

func stageMetadata(dir string) error {
	// Use CFBundleIconFile only, even when an old Assets.car survives a local build.
	for _, name := range []string{"Info.plist", "Info.dev.plist"} {
		data, err := os.ReadFile(filepath.Join("darwin", name))
		if err != nil {
			return err
		}
		data = composerIcon.ReplaceAll(data, nil)
		if !strings.Contains(string(data), "<key>CFBundleIconFile</key>") || strings.Contains(string(data), "CFBundleIconName") {
			return fmt.Errorf("unexpected icon metadata in %s", name)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	data, err := os.ReadFile("linux/nfpm/nfpm.yaml")
	if err != nil {
		return err
	}
	const source = "./build/appicon.png"
	if strings.Count(string(data), source) != 1 {
		return errors.New("unexpected Linux icon metadata")
	}
	config := strings.Replace(string(data), source, "../bin/desktop/appicon-128.png", 1)
	return os.WriteFile(filepath.Join(dir, "nfpm.yaml"), []byte(config), 0o644)
}
