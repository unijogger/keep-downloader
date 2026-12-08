//go:build ignore

// make-ico 把几张方形 PNG 拼成一个 Windows 图标: 256 像素的原样存 PNG, 更小的存成 32 位位图,
// 这是各版本 Windows 与 NSIS 都认的写法。scripts/make-icons.sh 调用它。
//
// 用法: go run scripts/make-ico.go <out.ico> <in.png>...
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "用法: go run scripts/make-ico.go <out.ico> <in.png>...")
		os.Exit(2)
	}
	var entries, data bytes.Buffer
	n := len(os.Args) - 2
	offset := 6 + 16*n
	for _, path := range os.Args[2:] {
		raw, err := os.ReadFile(path)
		check(err)
		img, err := png.Decode(bytes.NewReader(raw))
		check(err)
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		if w != h || w > 256 {
			check(fmt.Errorf("%s: 需要不超过 256 的方形图片, 实际 %dx%d", path, w, h))
		}
		body := raw
		if w < 256 {
			body = dib(img)
		}
		// 目录项里宽高写 0 表示 256。
		_ = binary.Write(&entries, binary.LittleEndian, struct {
			W, H, Colors, Reserved uint8
			Planes, Bits           uint16
			Size, Offset           uint32
		}{uint8(w % 256), uint8(h % 256), 0, 0, 1, 32, uint32(len(body)), uint32(offset + data.Len())})
		data.Write(body)
	}
	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, [3]uint16{0, 1, uint16(n)})
	out.Write(entries.Bytes())
	out.Write(data.Bytes())
	check(os.WriteFile(os.Args[1], out.Bytes(), 0o644))
}

// dib 把图片写成图标里的位图: 信息头 (高度是两倍, 含遮罩)、自下而上的 BGRA 像素、1 位遮罩。
func dib(img image.Image) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	maskRow := (w + 31) / 32 * 4
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, struct {
		Size                    uint32
		Width, Height           int32
		Planes, Bits            uint16
		Compression, ImageSize  uint32
		XPerMeter, YPerMeter    int32
		ColorsUsed, ColorsImpor uint32
	}{40, int32(w), int32(2 * h), 1, 32, 0, uint32(w*h*4 + maskRow*h), 0, 0, 0, 0})
	mask := make([]byte, maskRow*h)
	for y := h - 1; y >= 0; y-- {
		row := h - 1 - y
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			buf.Write([]byte{c.B, c.G, c.R, c.A})
			if c.A == 0 {
				mask[row*maskRow+x/8] |= 0x80 >> (x % 8)
			}
		}
	}
	buf.Write(mask)
	return buf.Bytes()
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
